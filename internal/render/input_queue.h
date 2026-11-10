// SPDX-License-Identifier: GPL-3.0-or-later
#ifndef FRANKENMUX_INPUT_QUEUE_H
#define FRANKENMUX_INPUT_QUEUE_H
static int repeatable_key(int key) {
  return key == 44 || key == 46 || key == 262 || key == 263;
}
static int key_queue[256], key_head, key_tail;
static void enqueue_key(int key, int mods) {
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
