// SPDX-License-Identifier: GPL-3.0-or-later
// Throwaway spike code for issue #5. Not product code.
#pragma once
#include <stdint.h>
#include <mpv/client.h>
#include <mpv/render_gl.h>

typedef struct {
	unsigned fbo, tex;
	int w, h;
} fm_target;

int fm_init(int w, int h, int visible);
void fm_shutdown(void);
int fm_target_new(fm_target *t, int w, int h, int fp16);
void fm_target_free(fm_target *t);
void fm_read(fm_target *t, int y0, int rows, uint8_t *buf);
// mode 0 = vertical wipe at x (0..1) between two targets,
// mode 1 = wipe inside ONE stacked target (left half A, right half B).
void fm_composite(fm_target *a, fm_target *b, fm_target *out, float wipe, int mode);
void fm_present(fm_target *out);
void fm_finish(void);
int fm_should_close(void);
void fm_poll(void);
// GPU timer: begin/end returns nanoseconds of the enclosed GL work (blocking).
void fm_gpu_begin(void);
uint64_t fm_gpu_end(void);

mpv_render_context *fm_mpv_render_create(mpv_handle *h, int *err);
int fm_mpv_render(mpv_render_context *r, fm_target *t);
