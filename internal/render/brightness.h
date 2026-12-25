// SPDX-License-Identifier: GPL-3.0-or-later
// Passive brightness measurement (brightness.c). Render-owner thread only.
#ifndef FRANKENMUX_BRIGHTNESS_H
#define FRANKENMUX_BRIGHTNESS_H
#include "native.h"
enum { bright_x = 16, bright_y = 9, bright_bytes = bright_x * bright_y * 4 };
typedef struct {
  unsigned char rgba[bright_bytes]; // Mean R, G, B per block, top row first.
  long serial;
} bright_sample;
int bright_open(panel *);
void bright_close(void);
int bright_issue(int side, panel *, long serial);
int bright_poll(int side, bright_sample *out);
double bright_cost(void);
#endif
