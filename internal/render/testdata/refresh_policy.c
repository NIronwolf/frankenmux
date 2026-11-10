// SPDX-License-Identifier: GPL-3.0-or-later
#include <assert.h>
#include "refresh_policy.h"
static refresh_policy state;
static int dirty, draws;
static void draw(void) {
  draws++;
  dirty = 0;
  // Exercise callbacks caused by presentation itself.
  refresh_notify(&state, &dirty, draw);
}
int main(void) {
  // Burst of size/expose events without allowing the main loop to run.
  for (int i = 0; i < 100000; i++) {
    refresh_notify(&state, &dirty, draw);
    refresh_notify(&state, &dirty, draw);
  }
  assert(draws == 0);
  assert(dirty); // Linux notification or guarded recursive Windows notification.
  dirty = 0; // Simulate main-loop composite consuming latest geometry once.
  assert(!dirty);
  return 0;
}
