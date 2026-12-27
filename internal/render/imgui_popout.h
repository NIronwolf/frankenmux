// SPDX-License-Identifier: GPL-3.0-or-later
#ifndef FRANKENMUX_IMGUI_POPOUT_H
#define FRANKENMUX_IMGUI_POPOUT_H
enum { pop_cursor, pop_button, pop_scroll, pop_leave };
typedef struct {
  int w, h, fw, fh; // Of the content: in the desktop's units, and in pixels.
  float scale;
  int x, y, placed; // Where it is, if the desktop tells.
  int plain;        // Neither maximized nor minimized, so its size and place are worth keeping.
} popout_state;
// Startup thread. The size is for 100% scaling. placed says that x and y count.
void *popout_open(int w, int h, int placed, int x, int y);
void popout_read(void *p, popout_state *s);
int popout_asked_to_close(void *p); // once for each time
void popout_destroy(void *p);
int popout_displays(int *areas, float *scales, int most); // x, y, w, h of each, and its scaling; the main one first
int popout_stays_in_front(void); // Whether it belongs to the main window; for GUI tests.
int popout_attribute(void *p, int which);
void popout_pointer(void *p, double *x, double *y);
// Render owner.
void popout_begin(void *p, int first);
void popout_clear(int w, int h, float r, float g, float b);
void popout_swap(void *p);
#endif
