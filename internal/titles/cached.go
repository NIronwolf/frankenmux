// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"context"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// WithCache has the media read through the cache that the rest of the program uses. With
// c nil they are read directly.
func WithCache(c *cache.Cache, o Options) Options {
	o.Probe = media.Probe
	o.Look = func(ctx context.Context, path string) (string, error) {
		s, _, err := cache.ComputeFingerprint(ctx, path, cache.AlgoPartial)
		return s, err
	}
	if c != nil {
		o.Probe = func(ctx context.Context, path string) (media.Source, error) {
			r, err := c.Get(ctx, path, cache.UseCache)
			return r.Source, err
		}
		o.Look = func(ctx context.Context, path string) (string, error) {
			fp, err := c.Fingerprint(ctx, path, cache.AlgoPartial)
			return fp.Value, err
		}
	}
	return o
}
