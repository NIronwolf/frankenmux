// SPDX-License-Identifier: GPL-3.0-or-later
#ifndef FRANKENMUX_DEFER_POLICY_H
#define FRANKENMUX_DEFER_POLICY_H
#include <stdint.h>
// Windows steady-playback hold: a presentable frame stays pending until its
// mpv target time is within defer_min_ns, so the shared render owner is not
// parked in mpv's BLOCK_FOR_TARGET_TIME wait. The arithmetic assumes libmpv's
// frame-info target_time is on the mpv_get_time_ns() clock (nanoseconds). If a
// libmpv change altered that unit, every target would fall outside the window and
// the owner would silently go back to blocking, so the first samples are
// classified and reported (see defer_probe_record).
#define defer_min_ns 1000000LL        /* exclusive: at or below, the frame renders now */
#define defer_max_ns 250000000LL      /* inclusive: beyond, the unchanged blocking path runs */
#define defer_skew_ns 60000000000LL   /* |ahead| beyond this is a clock-unit mismatch */
#define defer_probe_warn_after 120    /* eligible samples without a hold before warning */
enum {
  defer_hold = 1,  // within (min, max]: keep the update pending
  defer_late = 2,  // ahead <= min (including a target already in the past): render now
  defer_far = 3,   // ahead > max: blocking path
  defer_skew = 4   // |ahead| > skew: target_time is not on the ns clock
};
static inline int defer_classify(int64_t target_ns, int64_t now_ns) {
  int64_t ahead = target_ns - now_ns;
  if (ahead > defer_skew_ns || ahead < -defer_skew_ns) return defer_skew;
  if (ahead > defer_min_ns && ahead <= defer_max_ns) return defer_hold;
  if (ahead > defer_max_ns) return defer_far;
  return defer_late;
}
// Field names avoid `far`/`near`: <windows.h> defines both as empty macros.
// Counters for eligible samples (steady playback, frame present, target > 0).
typedef struct {
  long hold, late, beyond, skew, total;
  int64_t first_ahead_ns;
  int reported_first, reported_hold, warned;
} defer_probe;
enum {
  defer_probe_none = 0,
  defer_probe_first = 1,  // first eligible sample seen
  defer_probe_active = 2, // first sample inside the hold window: path verified
  defer_probe_stuck = 3   // many samples, none held: assumption likely wrong
};
// Records one eligible sample and returns the one-shot log event, if any.
static inline int defer_probe_record(defer_probe *s, int cls, int64_t ahead_ns) {
  s->total++;
  if (cls == defer_hold) s->hold++;
  else if (cls == defer_late) s->late++;
  else if (cls == defer_far) s->beyond++;
  else s->skew++;
  int ev = defer_probe_none;
  if (!s->reported_first) {
    s->reported_first = 1;
    s->first_ahead_ns = ahead_ns;
    ev = defer_probe_first;
  }
  if (cls == defer_hold && !s->reported_hold) {
    s->reported_hold = 1;
    ev = defer_probe_active; // supersedes "first" when both happen on one sample
  } else if (!s->reported_hold && !s->warned && s->total >= defer_probe_warn_after) {
    s->warned = 1;
    ev = defer_probe_stuck;
  }
  return ev;
}
#endif
