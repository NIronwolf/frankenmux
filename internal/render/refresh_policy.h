// SPDX-License-Identifier: GPL-3.0-or-later
#ifndef FRANKENMUX_REFRESH_POLICY_H
#define FRANKENMUX_REFRESH_POLICY_H
// Only the locked GLFW thread accesses this state. Dirty is level-triggered:
// skipped notifications remain pending until composite consumes the latest size.
typedef struct { int busy; } refresh_policy;
static inline void refresh_notify(refresh_policy *s, int *dirty,
                                  void (*draw)(void)) {
  *dirty = 1;
  (void)s; (void)draw;
}
#endif
