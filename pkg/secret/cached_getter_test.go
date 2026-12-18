package secret

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeGetter struct {
	calls  int
	values map[string]string
	err    error
}

func (f *fakeGetter) Get(string, ...string) (map[string]string, error) {
	f.calls++
	return f.values, f.err
}

func TestCachedGetter_Get(t *testing.T) {
	tests := map[string]struct {
		reads     [][]string
		inner     *fakeGetter
		wantCalls int
		wantErr   bool
	}{
		"a repeated read hits the inner getter once": {
			reads:     [][]string{nil, nil},
			inner:     &fakeGetter{values: map[string]string{"key": "value"}},
			wantCalls: 1,
		},
		"a read with the default namespace shares the entry of a read without one": {
			reads:     [][]string{nil, {"testkube"}},
			inner:     &fakeGetter{values: map[string]string{"key": "value"}},
			wantCalls: 1,
		},
		"a read with another namespace has its own entry": {
			reads:     [][]string{nil, {"other"}},
			inner:     &fakeGetter{values: map[string]string{"key": "value"}},
			wantCalls: 2,
		},
		"an error is not cached": {
			reads:     [][]string{nil, nil},
			inner:     &fakeGetter{err: errors.New("not reachable")},
			wantCalls: 2,
			wantErr:   true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			getter := NewCachedGetter(tt.inner, "testkube", time.Minute)

			for _, namespace := range tt.reads {
				values, err := getter.Get("secret", namespace...)
				if tt.wantErr {
					require.Error(t, err)
					continue
				}
				require.NoError(t, err)
				assert.Equal(t, map[string]string{"key": "value"}, values)
			}

			assert.Equal(t, tt.wantCalls, tt.inner.calls)
		})
	}
}

func TestCachedGetter_GetReturnsACopy(t *testing.T) {
	inner := &fakeGetter{values: map[string]string{"key": "value"}}
	getter := NewCachedGetter(inner, "testkube", time.Minute)

	first, err := getter.Get("secret")
	require.NoError(t, err)
	first["key"] = "changed"

	second, err := getter.Get("secret")
	require.NoError(t, err)
	assert.Equal(t, "value", second["key"])
}

func TestNewCachedGetter_DisabledWithoutTTL(t *testing.T) {
	inner := &fakeGetter{values: map[string]string{"key": "value"}}

	assert.Same(t, inner, NewCachedGetter(inner, "testkube", 0))
}
