package secret

import (
	"maps"
	"time"

	"github.com/jellydator/ttlcache/v3"
	"golang.org/x/sync/singleflight"
)

// Getter reads the values of one secret.
type Getter interface {
	Get(id string, namespace ...string) (map[string]string, error)
}

// cachedGetter keeps the values of a secret for a short time. Concurrent reads of one secret share
// a single read of the inner getter.
type cachedGetter struct {
	inner     Getter
	namespace string
	values    *ttlcache.Cache[string, map[string]string]
	reads     singleflight.Group
}

// NewCachedGetter wraps inner with a cache for the secret values. A zero or negative ttl returns
// inner unchanged. The namespace is the one that inner uses when a read has none, so a read with
// that namespace and a read without a namespace share one entry.
func NewCachedGetter(inner Getter, namespace string, ttl time.Duration) Getter {
	if ttl <= 0 {
		return inner
	}
	return &cachedGetter{
		inner:     inner,
		namespace: namespace,
		values: ttlcache.New(
			ttlcache.WithTTL[string, map[string]string](ttl),
			// A read must not extend the life of an entry, or a busy secret never refreshes.
			ttlcache.WithDisableTouchOnHit[string, map[string]string](),
		),
	}
}

func (g *cachedGetter) Get(id string, namespace ...string) (map[string]string, error) {
	ns := g.namespace
	if len(namespace) != 0 {
		ns = namespace[0]
	}

	var readErr error
	load := ttlcache.NewSuppressedLoader(ttlcache.LoaderFunc[string, map[string]string](
		func(c *ttlcache.Cache[string, map[string]string], key string) *ttlcache.Item[string, map[string]string] {
			values, err := g.inner.Get(id, namespace...)
			if err != nil {
				readErr = err
				return nil
			}
			return c.Set(key, values, ttlcache.DefaultTTL)
		}), &g.reads)

	item := g.values.Get(ns+"/"+id, ttlcache.WithLoader[string, map[string]string](load))
	if item == nil {
		if readErr != nil {
			return nil, readErr
		}
		// Another caller shared its read with this one and the read failed, so read again.
		return g.inner.Get(id, namespace...)
	}

	// The copy keeps a caller from changing the cached map.
	return maps.Clone(item.Value()), nil
}
