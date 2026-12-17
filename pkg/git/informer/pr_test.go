package informer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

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

// fakePR renders a pull request that both providers can decode: each one ignores the
// other's fields.
func fakePR(number int, sha string, createdAt, updatedAt time.Time) map[string]any {
	return map[string]any{
		"number": number, "head": map[string]any{"sha": sha}, "base": map[string]any{"ref": "main"},
		"iid": number, "sha": sha, "target_branch": "main",
		"state": "open", "created_at": createdAt, "updated_at": updatedAt,
	}
}

// TestCheckPullRequests_OpenedOnlyForNewPullRequests covers pull requests that are older
// than the trigger: activity on one of them must never be reported as "opened".
func TestCheckPullRequests_OpenedOnlyForNewPullRequests(t *testing.T) {
	const key = "v1:default/test-trigger"
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-90 * 24 * time.Hour)

	for _, uri := range []string{"https://github.com/owner/repo", gitlabTestURI} {
		// setup returns the list the server serves, newest first, and a poll that
		// returns the action and number that fired, or empty values.
		setup := func(t *testing.T) (prs *[]map[string]any, poll func() (string, string)) {
			prs = &[]map[string]any{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
				start, end := min((page-1)*size, len(*prs)), min(page*size, len(*prs))
				_ = json.NewEncoder(w).Encode((*prs)[start:end])
			}))
			t.Cleanup(server.Close)

			inf := &Informer{
				commits:       map[string]string{},
				prAPIBaseFunc: func(string) string { return server.URL },
			}
			return prs, func() (string, string) {
				result, err := inf.checkPullRequests(context.Background(), key, buildPRTrigger(uri, nil), newReconcileCache())
				require.NoError(t, err)
				return result.metadata[GitMetaKeyPRAction], result.metadata[GitMetaKeyPRNumber]
			}
		}

		t.Run(uri+"/unseen old pull request is recorded, then tracked", func(t *testing.T) {
			prs, poll := setup(t)
			*prs = []map[string]any{fakePR(2, "a", old, now)}
			action, _ := poll()
			require.Empty(t, action)

			*prs = []map[string]any{fakePR(1, "a", old, now.Add(time.Minute)), fakePR(2, "a", old, now)}
			action, _ = poll()
			require.Empty(t, action, "an old pull request that resurfaces was not opened")

			*prs = []map[string]any{fakePR(1, "b", old, now.Add(2*time.Minute)), fakePR(2, "a", old, now)}
			action, number := poll()
			assert.Equal(t, prActionSynchronize, action)
			assert.Equal(t, "1", number)
		})

		t.Run(uri+"/first pass records pull requests older than the lookback", func(t *testing.T) {
			prs, poll := setup(t)
			for n := 250; n > 0; n-- {
				*prs = append(*prs, fakePR(n, "a", old, old.Add(time.Duration(n)*time.Minute)))
			}
			action, _ := poll()
			require.Empty(t, action)

			*prs = append([]map[string]any{fakePR(1, "b", old, now)}, (*prs)[:249]...)
			action, number := poll()
			assert.Equal(t, prActionSynchronize, action, "the first commit after the trigger starts must not be missed")
			assert.Equal(t, "1", number)
		})

		t.Run(uri+"/pull request created after the first pass is opened", func(t *testing.T) {
			prs, poll := setup(t)
			*prs = []map[string]any{fakePR(1, "a", old, now)}
			action, _ := poll()
			require.Empty(t, action)

			// Provider timestamps have one-second precision, so a new pull request can
			// share the timestamp of the last activity the first pass saw.
			*prs = append([]map[string]any{fakePR(2, "a", now, now)}, *prs...)
			action, number := poll()
			assert.Equal(t, prActionOpened, action)
			assert.Equal(t, "2", number)
		})

		t.Run(uri+"/first pull request of an empty repository is opened", func(t *testing.T) {
			prs, poll := setup(t)
			action, _ := poll()
			require.Empty(t, action)

			*prs = []map[string]any{fakePR(1, "a", now, now)}
			action, _ = poll()
			assert.Equal(t, prActionOpened, action)
		})

		t.Run(uri+"/head commit missing during the first pass still opens", func(t *testing.T) {
			prs, poll := setup(t)
			*prs = []map[string]any{fakePR(2, "", now, now.Add(time.Second)), fakePR(1, "a", old, old)}
			action, _ := poll()
			require.Empty(t, action)

			(*prs)[0] = fakePR(2, "a", now, now.Add(2*time.Second))
			action, number := poll()
			assert.Equal(t, prActionOpened, action)
			assert.Equal(t, "2", number)
		})
	}
}
