// SPDX-License-Identifier: GPL-3.0-or-later
#ifndef FRANKENMUX_IMGUI_PLATFORM_H
#define FRANKENMUX_IMGUI_PLATFORM_H
#include <stdint.h>

enum overlay_event_kind {
  ov_key, ov_char, ov_button, ov_cursor, ov_leave, ov_scroll,
};

enum overlay_request { ov_create, ov_destroy, ov_show, ov_pos, ov_size,
                       ov_scale, ov_focus_window, ov_focused, ov_minimized,
                       ov_title, ov_alpha, ov_dpi, ov_get_pos, ov_get_size, ov_clipboard };

typedef struct {
  int x, y, width, height, fb_width, fb_height;
  int focused, minimized, closed;
  float scale;
} overlay_geometry;

void overlay_main_open(void *window);
void overlay_main_pump(void);
void overlay_main_close(void);
void overlay_geometry_read(void *window, overlay_geometry *out);
int overlay_viewports_supported(void);
void *overlay_create_window(uintptr_t id, void *share, int x, int y, int width,
                            int height, int decorated, int topmost, int focus);
void overlay_destroy_window(void *window);
void overlay_window_command(void *window, int request, double x, double y,
                            const char *title);
int overlay_begin_secondary(void *window, int first);
void overlay_swap_secondary(void *window);
void overlay_platform_install(void);
void overlay_clipboard_install(void);
void overlay_platform_monitors(const float *bounds, int count);
int overlay_monitor_count(void);
void overlay_monitor_bounds(int index, float *bounds);
void overlay_install_callbacks(void *window, uintptr_t id);
int overlay_screenshot(const char *path, int w, int h);
void overlay_make_main_current(void);
#endif
