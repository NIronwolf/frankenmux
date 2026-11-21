// SPDX-License-Identifier: GPL-3.0-or-later
// S1 spike (#66). Included only by scanspike.c and scanspike.go (build tag scanspike).
#ifndef FRANKENMUX_SCANSPIKE_H
#define FRANKENMUX_SCANSPIKE_H
#include "native.h"
#define SCAN_BLOCKS_X 16
#define SCAN_BLOCKS_Y 9
typedef struct {
  unsigned long gen;
  long serial;
  int side;
  double issued_at;
} scan_tag;
typedef struct {
  unsigned char rgba[SCAN_BLOCKS_X * SCAN_BLOCKS_Y * 4];
  scan_tag tag;
  double drained_at, gpu_ns;
  int valid; // 0: the unmap reported the buffer contents lost
} scan_sample;
int scan_init(int k, int use_query);
void scan_close(void);
int scan_pending(int side);
int scan_error(void);
int scan_reset(int side);
int scan_issue(int side, panel *p, unsigned long gen, long serial, int stride, int twopass);
int scan_poll(int side, int max, scan_sample *out);
int scan_read_full(panel *p, unsigned char *b);
double scan_now(void);
#endif
