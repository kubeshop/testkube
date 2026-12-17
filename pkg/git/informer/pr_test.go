package informer

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPRProviders_RejectOversizedResponses covers a git host that tries to exhaust the
// API server's memory, which a trigger author can arrange by pointing a trigger at it.
func TestPRProviders_RejectOversizedResponses(t *testing.T) {
	calls := map[string]func(url string) error{
		"github list": func(url string) error {
			_, err := newGitHubProvider(url, "owner", "repo", "").list(context.Background(), testPRCutoff())
			return err
		},
		"github changed files": func(url string) error {
			_, _, err := newGitHubProvider(url, "owner", "repo", "").changedFiles(context.Background(), 1)
			return err
		},
		"gitlab list": func(url string) error {
			_, err := newGitLabProvider(url, "group/project", "").list(context.Background(), testPRCutoff())
			return err
		},
		"gitlab changed files": func(url string) error {
			_, _, err := newGitLabProvider(url, "group/project", "").changedFiles(context.Background(), 1)
			return err
		},
	}
	bodies := map[string]struct {
		write   func(w io.Writer)
		wantErr string
	}{
		"too many bytes": {
			write: func(w io.Writer) {
				_, _ = io.WriteString(w, `[{"ignored":"`)
				chunk := strings.Repeat("a", 1<<20)
				for written := 0; written <= prMaxResponseBytes; written += len(chunk) {
					if _, err := io.WriteString(w, chunk); err != nil {
						return
					}
				}
				_, _ = io.WriteString(w, `"}]`)
			},
			wantErr: "response is larger than",
		},
		// Small on the wire, but each entry costs far more once decoded.
		"too many entries": {
			write: func(w io.Writer) {
				_, _ = io.WriteString(w, "[{}"+strings.Repeat(",{}", 100)+"]")
			},
			wantErr: "more than the",
		},
	}

	for callName, call := range calls {
		for bodyName, body := range bodies {
			t.Run(callName+"/"+bodyName, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					body.write(w)
				}))
				defer server.Close()

				err := call(server.URL)
				require.Error(t, err)
				assert.Contains(t, err.Error(), body.wantErr)
			})
		}
	}
}

func TestDecodePRPage(t *testing.T) {
	tests := map[string]struct {
		body    string
		want    []int
		wantErr bool
	}{
		"empty page":                {body: `[]`},
		"null page":                 {body: `null`},
		"exactly the maximum":       {body: `[1,2]`, want: []int{1, 2}},
		"over the maximum":          {body: `[1,2,3]`, wantErr: true},
		"not an array":              {body: `{"message":"nope"}`, wantErr: true},
		"cut off between entries":   {body: `[1`, wantErr: true},
		"entry with the wrong type": {body: `["a"]`, wantErr: true},
		"empty body":                {body: ``, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := decodePRPage[int](strings.NewReader(tt.body), 2)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
