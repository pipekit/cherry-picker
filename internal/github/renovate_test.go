package github

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckRenovateRebaseBox(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		expected string
		wantErr  bool
	}{
		{
			name:     "unticked checkbox gets ticked",
			body:     "This PR contains updates.\n\n---\n\n - [ ] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
			expected: "This PR contains updates.\n\n---\n\n - [x] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
		},
		{
			name:     "already ticked checkbox is unchanged",
			body:     " - [x] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
			expected: " - [x] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
		},
		{
			name:    "no renovate checkbox",
			body:    "A hand-written PR body with a - [ ] task list but no marker",
			wantErr: true,
		},
		{
			name:    "empty body",
			body:    "",
			wantErr: true,
		},
		{
			name:     "only the rebase checkbox is ticked",
			body:     "- [ ] some other task\n - [ ] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
			expected: "- [ ] some other task\n - [x] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := checkRenovateRebaseBox(tt.body)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, result)
		})
	}
}
