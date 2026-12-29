// SPDX-License-Identifier: GPL-3.0-or-later
#include "input_queue.h"
#include <assert.h>
int main(void) {
  assert(!repeatable_key(44) && !repeatable_key(46));
  assert(!repeatable_key(262) && !repeatable_key(263));
  assert(repeatable_key(45) && repeatable_key(61));
  assert(!repeatable_key(32) && !repeatable_key(70));
  // A key counts as held after a moment, until it or the window's focus goes.
  track_held(44, 1, 1, 10);
  assert(held_event(10.1) == 0 && held_event(10.4) == (44 | 0x10000));
  assert(held_event(10.41) == 0); // Not faster than can be seen.
  track_held(340, 0, 0, 10.5); track_held(65, 0, 0, 10.5); track_held(44, 2, 0, 10.5);
  assert(held_event(10.6) == (44 | 0x10000)); // Letting go of Shift or another key.
  track_held(44, 0, 0, 10.7);
  assert(held_event(11) == 0);
  track_held(44, 1, 0, 12); track_held(65, 1, 0, 12.2); track_held(44, 0, 0, 12.3);
  assert(held_event(12.4) == 0 && held_event(12.6) == 65); // The newest one.
  track_held(65, 0, 0, 13);
  assert(key_head == key_tail); // Holding queues nothing.
  // A shift tap has ended before dispatch; queued events preserve press mods.
  enqueue_key(44, 1); enqueue_key(46, 0); enqueue_key(263, 3);
  enqueue_key(262, 2); enqueue_key(60, 0);
  assert(dequeue_key() == (44 | 0x10000));
  assert(dequeue_key() == 46);
  assert(dequeue_key() == (263 | 0x10000));
  assert(dequeue_key() == 262); assert(dequeue_key() == 60);
  assert(dequeue_key() == 0);
  // Alt+digit is never a plain digit; Alt with another key changes nothing.
  for (int d=0; d<10; d++) {
    enqueue_key(48+d, 4); assert(dequeue_key() == ALT_DIGIT+d);
    enqueue_key(48+d, 0); assert(dequeue_key() == 48+d);
  }
  enqueue_key(32, 4); assert(dequeue_key() == 32);
  enqueue_key(257, 4); assert(dequeue_key() == ALT_DIGIT+4);
  enqueue_key(257, 0); assert(dequeue_key() == 257);
  enqueue_key(70, 4); assert(dequeue_key() == ALT_DIGIT+70);
  enqueue_key(72, 5); assert(dequeue_key() == ((ALT_DIGIT+72) | 0x10000));
  // The release of the slash key is none of the other codes.
  enqueue_key(HELP_UP, 0); assert(dequeue_key() == HELP_UP && HELP_UP > ALT_DIGIT + 348);
  enqueue_key(71, 4); assert(dequeue_key() == 71);
  for (int i=0; i<1000; i++) { enqueue_key(46, i%2); assert(dequeue_key() == (46 | ((i%2)<<16))); }
  // Undo, redo and the form, by the letter: 90 is Z, 89 is Y and 66 is B; 1 is Shift, 2 Ctrl, 4 Alt.
  assert(ctrl_key(90, 2) == UNDO && ctrl_key(90, 3) == REDO && ctrl_key(89, 2) == REDO);
  assert(!ctrl_key(90, 0) && !ctrl_key(90, 1) && !ctrl_key(89, 0) && !ctrl_key(89, 1) && !ctrl_key(89, 3));
  assert(!ctrl_key(90, 6) && !ctrl_key(89, 6) && !ctrl_key(88, 2));
  assert(ctrl_key(66, 2) == BUILD && !ctrl_key(66, 0) && !ctrl_key(66, 3) && !ctrl_key(66, 6));
  // Bursts queue all press modifiers before any control is dispatched. Repeat
  // across ring wrap; unlike the single-event loop this exercises backlog.
  for (int burst=0; burst<12; burst++) {
    const int keys[] = {44, 46, 263, 262};
    for (int i=0; i<200; i++) enqueue_key(keys[i%4], (i%2) | 2);
    for (int i=0; i<200; i++)
      assert(dequeue_key() == (keys[i%4] | ((i%2)<<16)));
    assert(dequeue_key() == 0);
  }
  // Capacity is 255; newest overflow events are dropped without corruption.
  for (int round=0;round<4;round++) {
    for (int i=0;i<1024;i++) enqueue_key(44+i%3,i%2);
    for (int i=0;i<255;i++) assert(dequeue_key()==((44+i%3)|((i%2)<<16)));
    assert(dequeue_key()==0);
  }
  return 0;
}
