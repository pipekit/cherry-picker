package github

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// etagServer is a stand-in GitHub: handle answers each request, and seen
// keeps the If-None-Match header of every request it got, in order.
type etagServer struct {
	mu   sync.Mutex
	seen []string
}

func (s *etagServer) ifNoneMatch() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

// newETagClient returns a client made by NewClient, so with its real
// transports, talking to a test server that answers with handle.
func newETagClient(t *testing.T, handle http.HandlerFunc) (*Client, *etagServer) {
	t.Helper()
	s := &etagServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.seen = append(s.seen, r.Header.Get("If-None-Match"))
		s.mu.Unlock()
		handle(w, r)
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL + "/")
	require.NoError(t, err)
	c := NewClient(t.Context(), "token").WithRepository("o", "r")
	c.client.BaseURL = u
	return c, s
}

// serveETag answers with body under etag, or with an empty 304 when the
// request already holds that etag, as GitHub does.
func serveETag(w http.ResponseWriter, r *http.Request, etag string, body any) {
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("ETag", etag)
	reply(w, body)
}

func labelNames(t *testing.T, c *Client) []string {
	t.Helper()
	labels, err := c.ListLabels(t.Context())
	require.NoError(t, err)
	var names []string
	for _, l := range labels {
		names = append(names, l.GetName())
	}
	return names
}

// TestUnchangedResponseIsReplayed: asking again for something that hasn't
// changed sends its ETag, and the empty 304 GitHub answers with (which costs
// no rate limit) still gives the caller the data.
func TestUnchangedResponseIsReplayed(t *testing.T) {
	c, srv := newETagClient(t, func(w http.ResponseWriter, r *http.Request) {
		serveETag(w, r, `"v1"`, []any{map[string]any{"name": "bug"}})
	})

	assert.Equal(t, []string{"bug"}, labelNames(t, c))
	assert.Equal(t, []string{"bug"}, labelNames(t, c))
	assert.Equal(t, []string{"", `"v1"`}, srv.ifNoneMatch())
}

// TestChangedResponseReplacesTheCachedOne: when the data changes the caller
// gets the new data, and it's the new ETag that is sent from then on.
func TestChangedResponseReplacesTheCachedOne(t *testing.T) {
	var mu sync.Mutex
	version := 1
	c, srv := newETagClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		v := version
		mu.Unlock()
		serveETag(w, r, fmt.Sprintf(`"v%d"`, v), []any{map[string]any{"name": fmt.Sprintf("label-%d", v)}})
	})

	assert.Equal(t, []string{"label-1"}, labelNames(t, c))
	mu.Lock()
	version = 2
	mu.Unlock()
	assert.Equal(t, []string{"label-2"}, labelNames(t, c))
	assert.Equal(t, []string{"label-2"}, labelNames(t, c))
	assert.Equal(t, []string{"", `"v1"`, `"v2"`}, srv.ifNoneMatch())
}

// TestReplayedResponseKeepsItsPagination: a 304 need not repeat the Link
// header, so a replayed first page must still lead to the second.
func TestReplayedResponseKeepsItsPagination(t *testing.T) {
	c, _ := newETagClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			serveETag(w, r, `"page2"`, []any{map[string]any{"name": "second"}})
			return
		}
		if r.Header.Get("If-None-Match") != `"page1"` {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s/repos/o/r/labels?page=2>; rel="next"`, r.Host))
		}
		serveETag(w, r, `"page1"`, []any{map[string]any{"name": "first"}})
	})

	assert.Equal(t, []string{"first", "second"}, labelNames(t, c))
	assert.Equal(t, []string{"first", "second"}, labelNames(t, c))
}

// TestResponseWithoutETagIsNotCached: nothing is sent, or replayed, for a
// response that came with no ETag.
func TestResponseWithoutETagIsNotCached(t *testing.T) {
	c, srv := newETagClient(t, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, []any{map[string]any{"name": "bug"}})
	})

	assert.Equal(t, []string{"bug"}, labelNames(t, c))
	assert.Equal(t, []string{"bug"}, labelNames(t, c))
	assert.Equal(t, []string{"", ""}, srv.ifNoneMatch())
}

// TestNotModifiedAnswersAreCounted: the client says how many of its requests
// GitHub answered with a 304, the ones that cost no rate limit.
func TestNotModifiedAnswersAreCounted(t *testing.T) {
	c, _ := newETagClient(t, func(w http.ResponseWriter, r *http.Request) {
		serveETag(w, r, `"v1"`, []any{map[string]any{"name": "bug"}})
	})

	labelNames(t, c)
	assert.Equal(t, int64(0), c.NotModified())
	labelNames(t, c)
	labelNames(t, c)
	assert.Equal(t, int64(2), c.NotModified())
	assert.Equal(t, int64(3), c.Requests())
}

// get fetches target through transport and returns the answer's status,
// headers and body.
func get(t *testing.T, transport http.RoundTripper, target string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	require.NoError(t, err)
	resp, err := (&http.Client{Transport: transport}).Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, resp.Header, string(body)
}

// TestReplayedResponseTakesHeadersFromThe304: the 304 carries the rate limit
// as it is now, which go-github acts on; the kept answer's is out of date.
func TestReplayedResponseTakesHeadersFromThe304(t *testing.T) {
	remaining := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remaining++
		w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
		w.Header().Set("Content-Type", "application/json")
		serveETag(w, r, `"v1"`, "body")
	}))
	t.Cleanup(srv.Close)
	transport := newETagTransport(http.DefaultTransport, 1<<20, new(atomic.Int64))

	get(t, transport, srv.URL)
	status, header, body := get(t, transport, srv.URL)

	assert.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `"body"`, body)
	assert.Equal(t, "2", header.Get("X-RateLimit-Remaining"))
	assert.Equal(t, `"v1"`, header.Get("ETag"))
}

// TestLeastRecentlyUsedAnswerIsDropped: kept answers are bounded, so a
// long-running daemon doesn't hold every head commit's checks for ever. The
// one asked for longest ago goes first.
func TestLeastRecentlyUsedAnswerIsDropped(t *testing.T) {
	var mu sync.Mutex
	conditional := map[string]bool{} // path -> the last request for it had an ETag
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conditional[r.URL.Path] = r.Header.Get("If-None-Match") != ""
		mu.Unlock()
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write(make([]byte, 100))
	}))
	t.Cleanup(srv.Close)
	// Room for two 100-byte answers, not three.
	transport := newETagTransport(http.DefaultTransport, 250, new(atomic.Int64))

	get(t, transport, srv.URL+"/a")
	get(t, transport, srv.URL+"/b")
	get(t, transport, srv.URL+"/a") // /b is now the one used longest ago
	get(t, transport, srv.URL+"/c") // no room for three: /b goes
	get(t, transport, srv.URL+"/b")
	get(t, transport, srv.URL+"/c")

	assert.Equal(t, map[string]bool{"/a": true, "/b": false, "/c": true}, conditional)
}
