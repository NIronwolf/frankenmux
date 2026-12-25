// SPDX-License-Identifier: GPL-3.0-or-later
#ifndef FRANKENMUX_INPUT_QUEUE_H
#define FRANKENMUX_INPUT_QUEUE_H
// The volume keys - and = repeat. While manual sync mode is on, its step keys A, D, J
// and L do too.
static int manual_keys;
static int repeatable_key(int key) {
  return key == 44 || key == 46 || key == 45 || key == 61 || key == 262 || key == 263 ||
         (manual_keys && (key == 65 || key == 68 || key == 74 || key == 76));
}
// Alt+digit has codes of its own, past every GLFW key: a plain digit jumps through
// the film. So have Alt+F and Alt+H (70 and 72), the finest nudge of a sound track.
// 4 is GLFW_MOD_ALT, 48 to 57 are the digits.
// HELP_UP is the release of the slash key: holding it shows the shortcuts.
enum { ALT_DIGIT = 1000, HELP_UP = 1400 };
static int key_queue[256], key_head, key_tail;
static void enqueue_key(int key, int mods) {
  if ((mods & 4) && key >= 48 && key <= 57) key += ALT_DIGIT - 48;
  if ((mods & 4) && (key == 70 || key == 72)) key += ALT_DIGIT;
  int next = (key_tail + 1) % 256;
  if (next != key_head) {
    key_queue[key_tail] = key | ((mods & 1) ? 0x10000 : 0);
    key_tail = next;
  }
}
static int dequeue_key(void) {
  if (key_head == key_tail) return 0;
  int result = key_queue[key_head];
  key_head = (key_head + 1) % 256;
  return result;
}
#endif
