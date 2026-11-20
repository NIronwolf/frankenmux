// SPDX-License-Identifier: GPL-3.0-or-later
// Swap-duration statistics for --profile. Pure C99 so it is unit tested without a
// GL context (testdata/swap_stats.c).
#ifndef FRANKENMUX_SWAP_STATS_H
#define FRANKENMUX_SWAP_STATS_H
#include <stdlib.h>

// Thresholds in seconds, compared strictly (a swap of exactly the threshold is
// not over it): ~half a 60 Hz refresh, one 120 Hz refresh, one 60 Hz refresh and
// two 60 Hz refreshes, each with a little slack.
enum { swap_threshold_count = 4 };
static const double swap_thresholds[swap_threshold_count] = {.004, .0085, .0169, .0334};

typedef struct {
  float *samples;           // caller storage, capacity floats
  unsigned long capacity;
  unsigned long count;      // samples stored (the first `capacity` swaps)
  unsigned long overflow;   // swaps after that: counted and thresholded, not in percentiles
  unsigned long over[swap_threshold_count]; // over every swap, overflow included
} swap_stats;

#define SWAP_STATS_INIT(buf, cap) {(buf), (cap), 0, 0, {0}}

static inline void swap_stats_reset(swap_stats *s) {
  s->count = s->overflow = 0;
  for (int i = 0; i < swap_threshold_count; i++) s->over[i] = 0;
}

static inline void swap_stats_add(swap_stats *s, double seconds) {
  if (s->count < s->capacity) s->samples[s->count++] = (float)seconds;
  else s->overflow++;
  for (int i = 0; i < swap_threshold_count; i++) s->over[i] += seconds > swap_thresholds[i];
}

static int swap_stats_cmp(const void *a, const void *b) {
  float x = *(const float *)a, y = *(const float *)b;
  return (x > y) - (x < y);
}

// Nearest-rank percentile of the stored samples, in seconds: the value at
// 1-based rank ceil(pct/100 * n). pct is an integer 1..100; n must be > 0 and
// the samples sorted ascending (swap_stats_sort).
static inline double swap_stats_percentile(const swap_stats *s, unsigned pct) {
  unsigned long rank = ((unsigned long)pct * s->count + 99) / 100;
  if (rank < 1) rank = 1;
  if (rank > s->count) rank = s->count;
  return s->samples[rank - 1];
}

static inline void swap_stats_sort(swap_stats *s) {
  if (s->count) qsort(s->samples, s->count, sizeof(float), swap_stats_cmp);
}
#endif
