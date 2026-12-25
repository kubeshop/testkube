package minio

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/minio/minio-go/v7/pkg/lifecycle"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/kubeshop/testkube/pkg/archive"
	"github.com/kubeshop/testkube/pkg/storage"
)

func TestGetBucketName(t *testing.T) {

	tests := []struct {
		name         string
		parentName   string
		parentType   string
		expectedName string
	}{
		{
			name:         "bucket name is less than 63 chars",
			parentName:   "testName",
			parentType:   "test",
			expectedName: "test-testName",
		},
		{
			name:         "bucket name is 63 chars",
			parentName:   "O7s7A6qyDqtHO6kBDPOjQms0Mgom5P7IQx2W68BAET2Sox00EwMTeJVs1V",
			parentType:   "test",
			expectedName: "test-O7s7A6qyDqtHO6kBDPOjQms0Mgom5P7IQx2W68BAET2Sox00EwMTeJVs1V",
		},
		{
			name: "bucket name is over 63 chars",
			parentName: "O7s7A6qyDqtHO6kBDPOjQms0Mgom5P7IQx2W68BAET2Sox00EwMTeJVs1V" +
				"O7s7A6qyDqtHO6kBDPOjQms0Mgom5P7IQx2W68BAET2Sox00EwMTeJVs1V",
			parentType:   "test",
			expectedName: "test-O7s7A6qyDqtHO6kBDPOjQms0Mgom5P7IQx2W68BAET2Sox0-3877779712",
		},
	}
	var c Client
	for i := range tests {
		tt := tests[i]
		t.Run(tt.name, func(t *testing.T) {
			actualName := c.GetValidBucketName(tt.parentType, tt.parentName)
			assert.Equal(t, tt.expectedName, actualName)
			assert.LessOrEqual(t, len(actualName), 63)
		})
	}
}

// TestVirtualHostedStyleURLConstruction verifies that enabling VirtualHostedStyle causes
// the MinIO client to place the bucket name in the request Host header (DNS-style) rather
// than in the URL path (path-style).
func TestVirtualHostedStyleURLConstruction(t *testing.T) {
	t.Parallel()

	const bucket = "my-bucket"

	tests := []struct {
		name                  string
		useVirtualHostedStyle bool
		// When virtual-hosted-style is used, the bucket name appears in the Host header.
		// When path-style is used (default), the bucket name appears in the URL path.
		expectBucketInHost bool
	}{
		{
			name:                  "virtual hosted style enabled - bucket in host",
			useVirtualHostedStyle: true,
			expectBucketInHost:    true,
		},
		{
			name:                  "virtual hosted style disabled - bucket in path",
			useVirtualHostedStyle: false,
			expectBucketInHost:    false,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var requestHost, requestPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requestHost = r.Host
				requestPath = r.URL.Path
				// Return minimal error so minio-go doesn't retry or panic.
				w.WriteHeader(http.StatusForbidden)
			}))
			defer srv.Close()

			// Strip "http://" to get just host:port for the minio endpoint.
			serverAddr := strings.TrimPrefix(srv.URL, "http://")

			var opts []Option
			if tt.useVirtualHostedStyle {
				opts = append(opts, VirtualHostedStyle())
			}

			// Use a custom transport that rewrites the target host to our test server
			// while preserving the original Host header so we can assert on it.
			opts = append(opts, withTransport(&rewritingTransport{target: serverAddr}))

			connecter := NewConnecter(
				serverAddr,
				"access-key",
				"secret-key",
				"us-east-1",
				"",
				bucket,
				zap.NewNop().Sugar(),
				opts...,
			)

			client, err := connecter.GetClient()
			require.NoError(t, err)

			// Trigger a request (BucketExists is lightweight and always issues one request).
			_, _ = client.BucketExists(context.Background(), bucket)

			if tt.expectBucketInHost {
				assert.True(t, strings.HasPrefix(requestHost, bucket+"."),
					"expected bucket %q in Host header, got: %q", bucket, requestHost)
				assert.False(t, strings.Contains(requestPath, bucket),
					"expected bucket %q NOT in path for virtual-hosted-style, got path: %q", bucket, requestPath)
			} else {
				assert.False(t, strings.HasPrefix(requestHost, bucket+"."),
					"expected bucket %q NOT in Host header for path-style, got: %q", bucket, requestHost)
				assert.True(t, strings.HasPrefix(requestPath, "/"+bucket),
					"expected bucket %q in path for path-style, got path: %q", bucket, requestPath)
			}
		})
	}
}

// withTransport returns a Connecter Option that replaces the transport used by the minio client.
// This allows tests to intercept or redirect requests.
func withTransport(transport http.RoundTripper) Option {
	return func(o *Connecter) error {
		o.customTransport = transport
		return nil
	}
}

// rewritingTransport rewrites the host:port of each outgoing request to the given target
// while preserving the original Host header (which carries the virtual-hosted-style bucket prefix).
type rewritingTransport struct {
	target string
}

func (t *rewritingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	// Clone so we don't mutate the original.
	r2 := r.Clone(r.Context())
	// Preserve the original URL.Host as the explicit Host header so the test server
	// receives the bucket-prefixed hostname (e.g. "my-bucket.127.0.0.1:PORT") that
	// minio builds for virtual-hosted-style. Without this, Go's transport falls back
	// to the rewritten URL.Host and the assertion on r.Host in the handler fails.
	if r2.Host == "" {
		r2.Host = r.URL.Host
	}
	// Redirect the actual TCP connection to the test server.
	r2.URL.Host = t.target
	resp, err := http.DefaultTransport.RoundTrip(r2)
	if err != nil {
		// If the server is down, return an empty 403 so the test can check the captured host.
		return &http.Response{
			StatusCode: http.StatusForbidden,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     make(http.Header),
			Request:    r,
		}, nil
	}
	return resp, nil
}

func TestBuildLifecycleRules(t *testing.T) {
	t.Run("no policy leaves the bucket alone", func(t *testing.T) {
		// An empty rule set means SetExpirationPolicies makes no call at all, so a
		// lifecycle an operator configured by hand is not cleared.
		assert.Empty(t, buildLifecycleRules(ExpirationPolicy{}))
		assert.Empty(t, buildLifecycleRules(ExpirationPolicy{CachePrefix: ".tkcache/v1"}))
	})

	t.Run("bucket expiration only", func(t *testing.T) {
		rules := buildLifecycleRules(ExpirationPolicy{Days: 30})

		require.Len(t, rules, 1)
		assert.Equal(t, "expiration_policy", rules[0].ID)
		assert.Equal(t, "Enabled", rules[0].Status)
		assert.Equal(t, 30, int(rules[0].Expiration.Days))
		// Unfiltered, so it still covers the whole bucket as it always did.
		assert.Empty(t, rules[0].RuleFilter.Prefix)
	})

	t.Run("cache expiration only", func(t *testing.T) {
		rules := buildLifecycleRules(ExpirationPolicy{CachePrefix: ".tkcache/v1", CacheDays: 7})

		require.Len(t, rules, 1)
		assert.Equal(t, "cache_expiration_policy", rules[0].ID)
		assert.Equal(t, ".tkcache/v1", rules[0].RuleFilter.Prefix)
		assert.Equal(t, 7, int(rules[0].Expiration.Days))
	})

	t.Run("cache expiration needs a prefix", func(t *testing.T) {
		// Without one the rule would expire the entire bucket on the cache schedule.
		assert.Empty(t, buildLifecycleRules(ExpirationPolicy{CacheDays: 7}))
	})

	t.Run("both rules travel together", func(t *testing.T) {
		// SetBucketLifecycle replaces the configuration wholesale, so the bucket-wide
		// rule has to be present in the same call or setting a cache TTL would drop it.
		rules := buildLifecycleRules(ExpirationPolicy{Days: 30, CachePrefix: ".tkcache/v1", CacheDays: 7})

		require.Len(t, rules, 2)
		assert.Equal(t, "expiration_policy", rules[0].ID)
		assert.Equal(t, "cache_expiration_policy", rules[1].ID)
	})
}

// TestMergeLifecycleRules covers what makes a default cache expiration safe to ship.
//
// SetBucketLifecycle replaces a bucket's configuration wholesale. Testkube writes one
// on startup, so without this merge every installation that manages its bucket
// lifecycle elsewhere would lose those rules on upgrade - a change in how long their
// objects live, caused by nothing they did.
func TestMergeLifecycleRules(t *testing.T) {
	foreign := lifecycle.Rule{
		ID:     "customer-glacier-transition",
		Status: "Enabled",
		Expiration: lifecycle.Expiration{
			Days: lifecycle.ExpirationDays(365),
		},
	}

	t.Run("a rule Testkube does not own is carried through", func(t *testing.T) {
		owned := buildLifecycleRules(ExpirationPolicy{CachePrefix: ".tkcache/v1", CacheDays: 1})
		require.Len(t, owned, 1)

		merged := mergeLifecycleRules([]lifecycle.Rule{foreign}, owned)

		require.Len(t, merged, 2)
		assert.Equal(t, foreign.ID, merged[0].ID, "the foreign rule has to survive, and keep its place")
		assert.Equal(t, cacheExpirationPolicyRuleID, merged[1].ID)
	})

	t.Run("a rule Testkube owns is replaced, not duplicated", func(t *testing.T) {
		stale := lifecycle.Rule{
			ID:         cacheExpirationPolicyRuleID,
			Status:     "Enabled",
			Expiration: lifecycle.Expiration{Days: lifecycle.ExpirationDays(30)},
		}
		owned := buildLifecycleRules(ExpirationPolicy{CachePrefix: ".tkcache/v1", CacheDays: 1})

		merged := mergeLifecycleRules([]lifecycle.Rule{foreign, stale}, owned)

		require.Len(t, merged, 2)
		assert.Equal(t, foreign.ID, merged[0].ID)
		assert.Equal(t, cacheExpirationPolicyRuleID, merged[1].ID)
		assert.Equal(t, 1, int(merged[1].Expiration.Days), "the new value has to win over the stored one")
	})

	t.Run("turning an expiration off withdraws its rule", func(t *testing.T) {
		stale := lifecycle.Rule{
			ID:         cacheExpirationPolicyRuleID,
			Status:     "Enabled",
			Expiration: lifecycle.Expiration{Days: lifecycle.ExpirationDays(30)},
		}

		// Nothing configured, so nothing is owned - and the rule from a previous run
		// has to go, or setting the expiration to 0 would leave it deleting caches.
		merged := mergeLifecycleRules([]lifecycle.Rule{foreign, stale}, buildLifecycleRules(ExpirationPolicy{}))

		require.Len(t, merged, 1)
		assert.Equal(t, foreign.ID, merged[0].ID)
	})

	t.Run("both owned rules are recognised", func(t *testing.T) {
		assert.True(t, isOwnedLifecycleRule(expirationPolicyRuleID))
		assert.True(t, isOwnedLifecycleRule(cacheExpirationPolicyRuleID))
		assert.False(t, isOwnedLifecycleRule("customer-glacier-transition"))
		assert.False(t, isOwnedLifecycleRule(""), "an unnamed rule belongs to whoever wrote it, not to us")
	})
}

// TestPresignCreateFileToBucketReturnsExactlyTheSignedHeaders pins the invariant that
// keeps a conditional grant usable: the headers handed back are the headers the
// signature covers, no more and no less.
//
// Both directions matter. A header that is signed but not returned leaves the caller
// building an upload the store refuses with a 403 - which reads as a permissions problem
// rather than a missing header, and is exactly how the commercial plane's two sets
// drifted apart. A header returned but not signed is dead weight the caller sends for
// nothing.
//
// V4 records the names it signed in the URL, so this needs no object store: signing is
// local, and the comparison is against X-Amz-SignedHeaders.
func TestPresignCreateFileToBucketReturnsExactlyTheSignedHeaders(t *testing.T) {
	client := NewClient("localhost:9000", "minio99", "minio123", "us-east-1", "", "bucket")
	require.NoError(t, client.Connect())

	signed, required, err := client.PresignCreateFileToBucket(
		context.Background(), "bucket", "", "caches/entry.tar.gz", 15*time.Minute)
	require.NoError(t, err)
	require.NotEmpty(t, required, "a conditional grant has to carry at least its condition")

	parsed, err := url.Parse(signed)
	require.NoError(t, err)

	got := strings.Split(parsed.Query().Get("X-Amz-SignedHeaders"), ";")

	// "host" is always signed and is not something a caller supplies, so it is the one
	// name expected on top of the returned set.
	want := []string{"host"}
	for name := range required {
		want = append(want, strings.ToLower(name))
	}

	assert.ElementsMatch(t, want, got,
		"the signed headers and the returned headers have to be the same set")

	// And the condition itself is among them, so the grant is actually conditional
	// rather than merely symmetric.
	assert.Equal(t, "*", required[ifNoneMatchHeader])
	assert.Contains(t, got, strings.ToLower(ifNoneMatchHeader))
}

// TestProbeConditionalWrite covers the three answers the probe can give, and why the
// third exists.
//
// A store that ignores the condition returns 200 and overwrites - no error, no 412, and
// nothing in a log to tell "no races happened" apart from "the condition was never
// applied". That is the whole reason to ask directly. But an unreachable or unwritable
// bucket looks nothing like a verdict, and reporting "not supported" on that basis would
// be a worse lie than saying nothing, so it is a third outcome rather than folded into
// the second.
//
// Driven against an HTTP server rather than a store: the presigned URL points at
// whatever endpoint the client was built with, so the probe can be answered by hand.
func TestProbeConditionalWrite(t *testing.T) {
	for _, tc := range []struct {
		name       string
		second     int
		want       ConditionalWriteSupport
		wantErr    bool
		firstFails bool
	}{
		{name: "refused with 412 is enforced", second: http.StatusPreconditionFailed, want: ConditionalWriteEnforced},
		{name: "refused with 409 is enforced", second: http.StatusConflict, want: ConditionalWriteEnforced},
		{name: "accepted means the condition was ignored", second: http.StatusOK, want: ConditionalWriteIgnored},
		{name: "a refusal for some other reason is not a verdict", second: http.StatusForbidden, want: ConditionalWriteUnknown, wantErr: true},
		{name: "an unwritable bucket is not a verdict", firstFails: true, want: ConditionalWriteUnknown, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var puts int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				puts++
				switch {
				case tc.firstFails:
					w.WriteHeader(http.StatusForbidden)
				case puts == 1:
					w.WriteHeader(http.StatusOK)
				default:
					w.WriteHeader(tc.second)
				}
			}))
			defer server.Close()

			client := NewClient(strings.TrimPrefix(server.URL, "http://"), "minio99", "minio123", "us-east-1", "", "bucket")
			got, err := client.ProbeConditionalWrite(context.Background(), "bucket", ".tkcache/v1")

			assert.Equal(t, tc.want, got)
			if tc.wantErr {
				assert.Error(t, err, "a non-verdict has to carry the reason it could not decide")
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// objectStoreTransport answers the requests of the S3 API from memory.
type objectStoreTransport struct {
	objects map[string]string
	missing string
	// release blocks each object request until the test closes the channel. Nil blocks no request.
	release chan struct{}

	mu       sync.Mutex
	inFlight int
	peak     int
}

func (s *objectStoreTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	key := strings.TrimPrefix(strings.TrimPrefix(req.URL.Path, "/bucket"), "/")
	if key == "" {
		return s.respond(req, http.StatusOK, s.list()), nil
	}

	s.mu.Lock()
	s.inFlight++
	s.peak = max(s.peak, s.inFlight)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.inFlight--
		s.mu.Unlock()
	}()

	if s.release != nil {
		select {
		case <-s.release:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	if key == s.missing {
		return s.respond(req, http.StatusNotFound, ""), nil
	}
	return s.respond(req, http.StatusOK, s.objects[key]), nil
}

func (s *objectStoreTransport) list() string {
	var contents strings.Builder
	for _, key := range slices.Sorted(maps.Keys(s.objects)) {
		fmt.Fprintf(&contents, "<Contents><Key>%s</Key><Size>%d</Size><LastModified>2026-01-01T00:00:00.000Z</LastModified></Contents>", key, len(s.objects[key]))
	}
	return "<ListBucketResult><Name>bucket</Name><IsTruncated>false</IsTruncated>" + contents.String() + "</ListBucketResult>"
}

func (s *objectStoreTransport) respond(req *http.Request, status int, content string) *http.Response {
	body := content
	if req.Method == http.MethodHead {
		body = ""
	}
	return &http.Response{
		StatusCode: status,
		Header: http.Header{
			"Content-Length": {strconv.Itoa(len(content))},
			"Last-Modified":  {"Thu, 01 Jan 2026 00:00:00 GMT"},
			"Etag":           {`"etag"`},
		},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(content)),
		Request:       req,
	}
}

func (s *objectStoreTransport) counts() (inFlight, peak int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inFlight, s.peak
}

func newObjectStoreClient(transport http.RoundTripper) *Client {
	return NewClient("localhost:9000", "minio99", "minio123", "us-east-1", "", "bucket", withTransport(transport))
}

func testObjects(count int) map[string]string {
	objects := make(map[string]string, count)
	for i := range count {
		objects[fmt.Sprintf("file-%03d.txt", i)] = fmt.Sprintf("content of file %d", i)
	}
	return objects
}

func TestClient_DownloadArchiveFromBucket(t *testing.T) {
	objects := testObjects(3 * storage.MaxConcurrentDownloads)

	tests := []struct {
		name    string
		masks   []string
		missing string
		want    map[string]string
		wantErr string
	}{
		{
			name: "each file has its own content",
			want: objects,
		},
		{
			name:  "a mask selects the files",
			masks: []string{"file-001,file-002"},
			want:  map[string]string{"file-001.txt": objects["file-001.txt"], "file-002.txt": objects["file-002.txt"]},
		},
		{
			name:    "the error of one file stops the archive",
			missing: "file-005.txt",
			wantErr: "The specified key does not exist",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newObjectStoreClient(&objectStoreTransport{objects: objects, missing: tt.missing})

			reader, err := client.DownloadArchiveFromBucket(t.Context(), "bucket", "", tt.masks)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)

			files, err := archive.NewTarballService().Extract(reader)
			require.NoError(t, err)
			got := make(map[string]string, len(files))
			for _, file := range files {
				got[file.Name] = file.Data.String()
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestClient_DownloadArchiveFromBucket_Concurrency(t *testing.T) {
	tests := []struct {
		name string
		// finish ends the requests that the transport blocks.
		finish  func(release chan struct{}, cancel context.CancelFunc)
		wantErr error
	}{
		{
			name:   "all files download within the limit",
			finish: func(release chan struct{}, _ context.CancelFunc) { close(release) },
		},
		{
			name:    "a canceled context stops the download",
			finish:  func(_ chan struct{}, cancel context.CancelFunc) { cancel() },
			wantErr: context.Canceled,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				transport := &objectStoreTransport{
					objects: testObjects(3 * storage.MaxConcurrentDownloads),
					release: make(chan struct{}),
				}
				client := newObjectStoreClient(transport)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				done := make(chan error, 1)
				go func() {
					_, err := client.DownloadArchiveFromBucket(ctx, "bucket", "", nil)
					done <- err
				}()

				// Each goroutine is blocked now, so no more requests can start.
				synctest.Wait()
				inFlight, _ := transport.counts()
				assert.Equal(t, storage.MaxConcurrentDownloads, inFlight)

				tt.finish(transport.release, cancel)
				assert.ErrorIs(t, <-done, tt.wantErr)

				_, peak := transport.counts()
				assert.Equal(t, storage.MaxConcurrentDownloads, peak)
			})
		})
	}
}
