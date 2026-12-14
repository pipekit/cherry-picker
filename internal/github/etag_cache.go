package github

import (
	"bytes"
	"container/list"
	"io"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
)

// etagCacheBytes bounds the answers a client keeps for replay. One refresh
// of argo-workflows reads about 10 MiB (some 230 KiB a pull request, most of
// it check runs), so this holds several refreshes' worth before the answers
// for head commits that have since moved on are pushed out.
const etagCacheBytes = 64 << 20

// etagTransport makes every GET conditional on the ETag of the last answer
// to it. GitHub answers an unchanged resource with an empty 304, which costs
// no primary rate limit, and the transport replays the answer it kept, so
// callers see an ordinary 200. Every request still goes to GitHub: nothing
// is served without asking, so nothing read through it is stale.
type etagTransport struct {
	base        http.RoundTripper
	maxBytes    int
	notModified *atomic.Int64 // 304s replayed

	mu      sync.Mutex
	entries map[string]*list.Element // of *etagEntry, by key
	recent  *list.List               // most recently used first
	bytes   int                      // bodies held
}

// etagEntry is a 200 answer kept for replay. It is never changed once kept.
type etagEntry struct {
	key    string
	etag   string
	header http.Header
	body   []byte
}

// newETagTransport keeps up to maxBytes of answers from base, and counts the
// 304s it replays in notModified.
func newETagTransport(base http.RoundTripper, maxBytes int, notModified *atomic.Int64) *etagTransport {
	return &etagTransport{
		base:        base,
		maxBytes:    maxBytes,
		notModified: notModified,
		entries:     map[string]*list.Element{},
		recent:      list.New(),
	}
}

// RoundTrip sends r, conditionally if an answer to it is kept, and replays
// that answer when GitHub says it still holds.
func (t *etagTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet || r.Header.Get("If-None-Match") != "" {
		return t.base.RoundTrip(r)
	}

	// The representation, and so the ETag, depends on the media type asked for.
	key := r.URL.String() + "\n" + r.Header.Get("Accept")
	kept := t.lookup(key)
	if kept != nil {
		// A RoundTripper must not change the request it was given.
		r = r.Clone(r.Context())
		r.Header.Set("If-None-Match", kept.etag)
	}

	resp, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}

	switch {
	case kept != nil && resp.StatusCode == http.StatusNotModified:
		_ = resp.Body.Close()
		t.notModified.Add(1)
		kept.replayInto(resp)
	case resp.StatusCode == http.StatusOK && resp.Header.Get("ETag") != "":
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		t.keep(&etagEntry{key: key, etag: resp.Header.Get("ETag"), header: resp.Header.Clone(), body: body})
		resp.Body = io.NopCloser(bytes.NewReader(body))
	}
	return resp, nil
}

// replayInto turns resp, a 304, into the 200 that was kept. Headers the 304
// sent win: it carries the rate limit as it is now, which go-github acts on.
func (e *etagEntry) replayInto(resp *http.Response) {
	header := e.header.Clone()
	for name, values := range resp.Header {
		// Content-Length describes the body, and a 304 has none.
		if name != "Content-Length" {
			header[name] = values
		}
	}
	resp.StatusCode = http.StatusOK
	resp.Status = strconv.Itoa(http.StatusOK) + " " + http.StatusText(http.StatusOK)
	resp.Header = header
	resp.Body = io.NopCloser(bytes.NewReader(e.body))
	resp.ContentLength = int64(len(e.body))
}

// lookup returns the answer kept under key, or nil, marking it just used.
func (t *etagTransport) lookup(key string) *etagEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	el, ok := t.entries[key]
	if !ok {
		return nil
	}
	t.recent.MoveToFront(el)
	return el.Value.(*etagEntry)
}

// keep stores e, replacing any answer under the same key, then drops the
// answers used longest ago until what is held fits.
func (t *etagTransport) keep(e *etagEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if el, ok := t.entries[e.key]; ok {
		t.drop(el)
	}
	t.entries[e.key] = t.recent.PushFront(e)
	t.bytes += len(e.body)
	for t.bytes > t.maxBytes && t.recent.Len() > 0 {
		t.drop(t.recent.Back())
	}
}

func (t *etagTransport) drop(el *list.Element) {
	e := t.recent.Remove(el).(*etagEntry)
	delete(t.entries, e.key)
	t.bytes -= len(e.body)
}
