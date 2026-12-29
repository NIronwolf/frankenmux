// SPDX-License-Identifier: GPL-3.0-or-later
#ifndef FRANKENMUX_INPUT_QUEUE_H
#define FRANKENMUX_INPUT_QUEUE_H
#include <stdatomic.h>
// The volume keys - and = repeat. The step keys and the arrows Left and Right do not: the
// playback loop asks for them with held_event.
static int repeatable_key(int key) {
  return key == 45 || key == 61;
}
// Alt+digit has codes of its own, past every GLFW key: a plain digit jumps through
// the film. So have Alt+F and Alt+H (70 and 72), the finest nudge of a sound track.
// 4 is GLFW_MOD_ALT, 48 to 57 are the digits.
// HELP_UP is the release of the slash key: holding it shows the shortcuts.
// ASK_QUIT stands for quitting while the program first has something to ask.
// UNDO, REDO and BUILD go by the letter on the key: see on_key.
enum { ALT_DIGIT = 1000, HELP_UP = 1400, UNDO = 1404, REDO = 1405, ASK_QUIT = 1420, BUILD = 1430 };
// ctrl_key is what Ctrl+Z, Ctrl+Shift+Z, Ctrl+Y and Ctrl+B ask for, 0 for any other key. 1 is GLFW_MOD_SHIFT and 2 GLFW_MOD_CONTROL.
static int ctrl_key(int letter, int mods) {
  if (!(mods & 2) || (mods & 4)) return 0;
  if (letter == 90) return mods & 1 ? REDO : UNDO;
  if (mods & 1) return 0;
  return letter == 89 ? REDO : letter == 66 ? BUILD : 0;
}
static int key_queue[256], key_head, key_tail;
static int encode_key(int key, int mods) {
  if ((mods & 4) && key >= 48 && key <= 57) key += ALT_DIGIT - 48;
  if ((mods & 4) && (key == 70 || key == 72)) key += ALT_DIGIT;
  if ((mods & 4) && (key == 257 || key == 335)) key = ALT_DIGIT + 4; // Alt+Enter is Alt+4.
  return key | ((mods & 1) ? 0x10000 : 0);
}
static void enqueue_key(int key, int mods) {
  int next = (key_tail + 1) % 256;
  if (next != key_head) {
    key_queue[key_tail] = encode_key(key, mods);
    key_tail = next;
  }
}
static int dequeue_key(void) {
  if (key_head == key_tail) return 0;
  int result = key_queue[key_head];
  key_head = (key_head + 1) % 256;
  return result;
}
// The key pressed last, for as long as it is down, with the Shift of its press. Shift
// and the other modifiers (340 to 347) do not count.
static int held_key;
static _Atomic int held_code; // Read by the playback loop too.
static double held_next;
static void track_held(int key, int action, int mods, double now) {
  if (key >= 340 && key <= 347) return;
  if (action == 1) { held_key = key; held_code = encode_key(key, mods); held_next = now + .3; }
  if (action == 0 && key == held_key) held_key = held_code = 0;
}
// held_event gives it again at most 30 times a second, so that each picture can be seen.
static int held_event(double now) {
  if (!held_code || now < held_next) return 0;
  held_next = now + 1. / 30;
  return held_code;
}
#endif
