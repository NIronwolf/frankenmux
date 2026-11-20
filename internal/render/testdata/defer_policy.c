// SPDX-License-Identifier: GPL-3.0-or-later
#include <assert.h>
#include <string.h>
#include "defer_policy.h"
#define MS 1000000LL
int main(void) {
  const int64_t now = 5000000000000LL; // an arbitrary nanosecond clock reading
  // Lower bound is exclusive, upper bound inclusive.
  assert(defer_classify(now + MS, now) == defer_late);
  assert(defer_classify(now + MS + 1, now) == defer_hold);
  assert(defer_classify(now + 250 * MS, now) == defer_hold);
  assert(defer_classify(now + 250 * MS + 1, now) == defer_far);
  // Past and equal targets render immediately.
  assert(defer_classify(now, now) == defer_late);
  assert(defer_classify(now - 1, now) == defer_late);
  assert(defer_classify(now - 10 * MS, now) == defer_late);
  // A zero or negative raw target is not a pacing value at all: the caller
  // excludes target <= 0, and if it ever reached here it must not hold.
  assert(defer_classify(0, now) != defer_hold);
  assert(defer_classify(-5, now) != defer_hold);
  // Unit mismatch: the same wall-clock instant expressed in microseconds, or
  // milliseconds, against a nanosecond now must never look like a hold window.
  int64_t us = (now + 10 * MS) / 1000;
  int64_t msv = (now + 10 * MS) / 1000000;
  assert(defer_classify(us, now) == defer_skew);
  assert(defer_classify(msv, now) == defer_skew);
  // The reverse mismatch (a nanosecond target against a microsecond clock).
  assert(defer_classify(now + 10 * MS, now / 1000) == defer_skew);
  // Probe: first sample reports once, a hold verifies once.
  defer_probe p;
  memset(&p, 0, sizeof p);
  assert(defer_probe_record(&p, defer_late, -MS) == defer_probe_first);
  assert(p.first_ahead_ns == -MS);
  assert(defer_probe_record(&p, defer_late, 0) == defer_probe_none);
  assert(defer_probe_record(&p, defer_hold, 5 * MS) == defer_probe_active);
  for (int i = 0; i < 1000; i++) assert(defer_probe_record(&p, defer_far, 300 * MS) == defer_probe_none);
  assert(p.hold == 1 && p.late == 2 && p.beyond == 1000 && p.skew == 0 && p.total == 1003);
  // First sample that is already a hold reports "active" directly.
  memset(&p, 0, sizeof p);
  assert(defer_probe_record(&p, defer_hold, 5 * MS) == defer_probe_active);
  // A unit mismatch never verifies; it warns once after enough samples.
  memset(&p, 0, sizeof p);
  assert(defer_probe_record(&p, defer_skew, -now) == defer_probe_first);
  int warnings = 0, other = 0;
  for (int i = 1; i < 1000; i++) {
    int ev = defer_probe_record(&p, defer_skew, -now);
    if (ev == defer_probe_stuck) { warnings++; assert(p.total == defer_probe_warn_after); }
    else if (ev != defer_probe_none) other++;
  }
  assert(warnings == 1 && other == 0 && !p.reported_hold);
  return 0;
}
