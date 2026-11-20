// SPDX-License-Identifier: GPL-3.0-or-later
#include <assert.h>
#include <math.h>
#include "swap_stats.h"
#define MS .001
static void add_all(swap_stats *s, const double *v, int n) {
  for (int i = 0; i < n; i++) swap_stats_add(s, v[i]);
  swap_stats_sort(s);
}
int main(void) {
  float buf[8];
  swap_stats s = SWAP_STATS_INIT(buf, 8);

  // Nearest rank, two samples: p50 is the lower one (rank ceil(.5*2)=1), p95/p99
  // the upper (rank 2). Rounding p*(n-1) would have reported 20 ms for p50.
  double two[] = {20 * MS, 1 * MS};
  add_all(&s, two, 2);
  assert(fabs(swap_stats_percentile(&s, 50) - 1 * MS) < 1e-6);
  assert(fabs(swap_stats_percentile(&s, 95) - 20 * MS) < 1e-6);
  assert(fabs(swap_stats_percentile(&s, 99) - 20 * MS) < 1e-6);

  // One sample: every percentile is that sample.
  swap_stats_reset(&s);
  swap_stats_add(&s, 7 * MS);
  swap_stats_sort(&s);
  assert(fabs(swap_stats_percentile(&s, 1) - 7 * MS) < 1e-6);
  assert(fabs(swap_stats_percentile(&s, 100) - 7 * MS) < 1e-6);

  // Ten sorted samples 1..10 ms: p50 = rank 5, p90 = rank 9, p95 = rank 10
  // (ceil(9.5)), p99 = rank 10, p10 = rank 1.
  double ten[] = {10 * MS, 3 * MS, 1 * MS, 7 * MS, 5 * MS, 9 * MS, 2 * MS, 8 * MS, 6 * MS, 4 * MS};
  float big[16];
  swap_stats b = SWAP_STATS_INIT(big, 16);
  add_all(&b, ten, 10);
  assert(b.count == 10 && b.overflow == 0);
  assert(fabs(swap_stats_percentile(&b, 10) - 1 * MS) < 1e-6);
  assert(fabs(swap_stats_percentile(&b, 50) - 5 * MS) < 1e-6);
  assert(fabs(swap_stats_percentile(&b, 90) - 9 * MS) < 1e-6);
  assert(fabs(swap_stats_percentile(&b, 95) - 10 * MS) < 1e-6);
  assert(fabs(swap_stats_percentile(&b, 99) - 10 * MS) < 1e-6);

  // Threshold boundaries are strict: exactly the threshold is not over it, a hair
  // above is. Each swap is also over every lower threshold.
  for (int t = 0; t < swap_threshold_count; t++) {
    swap_stats_reset(&s);
    swap_stats_add(&s, swap_thresholds[t]);
    for (int i = 0; i < swap_threshold_count; i++) assert(s.over[i] == (i < t ? 1UL : 0UL));
    swap_stats_add(&s, swap_thresholds[t] + 1e-9);
    for (int i = 0; i < swap_threshold_count; i++) assert(s.over[i] == (i <= t ? (i < t ? 2UL : 1UL) : 0UL));
  }
  swap_stats_reset(&s);
  swap_stats_add(&s, 0); // a zero-length swap is over nothing
  for (int i = 0; i < swap_threshold_count; i++) assert(s.over[i] == 0);

  // Overflow: percentiles cover the first `capacity` swaps, thresholds cover all.
  swap_stats_reset(&s);
  for (int i = 0; i < 8; i++) swap_stats_add(&s, 1 * MS);
  assert(s.count == 8 && s.overflow == 0);
  swap_stats_add(&s, 50 * MS);
  swap_stats_add(&s, 50 * MS);
  assert(s.count == 8 && s.overflow == 2);
  assert(s.over[0] == 2 && s.over[3] == 2);
  swap_stats_sort(&s);
  assert(fabs(swap_stats_percentile(&s, 99) - 1 * MS) < 1e-6); // overflow excluded
  // Reset clears everything.
  swap_stats_reset(&s);
  assert(s.count == 0 && s.overflow == 0 && s.over[0] == 0 && s.over[3] == 0);
  return 0;
}
