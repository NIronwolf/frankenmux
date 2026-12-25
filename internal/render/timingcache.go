// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
)

// NewCacheTimings stores timing records in c's timing table.
func NewCacheTimings(c *cache.Cache) TimingStore { return cacheTimings{c} }

type cacheTimings struct{ c *cache.Cache }

func (s cacheTimings) Entry(ctx context.Context, path string) (TimingEntry, error) {
	k, err := s.c.TimingKey(ctx, path)
	if err != nil {
		return nil, err
	}
	return cacheEntry{ctx, s.c, k}, nil
}

func (s cacheTimings) Pair(ctx context.Context, paths [2]string) (TimingEntry, error) {
	var k [2]cache.TimingKey
	for i, p := range paths {
		var err error
		if k[i], err = s.c.TimingKey(ctx, p); err != nil {
			return nil, err
		}
	}
	return cacheEntry{ctx, s.c, cache.PairKey(k[0], k[1])}, nil
}

type cacheEntry struct {
	ctx context.Context
	c   *cache.Cache
	k   cache.TimingKey
}

func (e cacheEntry) Load(level int) ([]byte, bool) {
	b, ok, err := e.c.GetTiming(e.ctx, e.k, level, timingSchema)
	return b, ok && err == nil
}

func (e cacheEntry) Save(level int, payload []byte) error {
	return e.c.PutTiming(e.ctx, e.k, level, timingSchema, payload)
}
