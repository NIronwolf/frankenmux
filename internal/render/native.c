// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

#define _GNU_SOURCE
#define GL_GLEXT_PROTOTYPES
#define GLFW_INCLUDE_NONE
#include <GL/glcorearb.h>
#include <GLFW/glfw3.h>
#include <math.h>
#include <stdlib.h>
#include <stdatomic.h>
#include <stdio.h>
#include <string.h>
#ifndef _WIN32
#include <dlfcn.h>
#else
#include <windows.h>
#include <dwmapi.h>
#include <psapi.h>
#define GLFW_EXPOSE_NATIVE_WIN32
#include <GLFW/glfw3native.h>
#endif
#include "native.h"
#ifdef _WIN32
#define glActiveTexture                                                        \
  ((PFNGLACTIVETEXTUREPROC)glfwGetProcAddress("glActiveTexture"))
#define glAttachShader                                                         \
  ((PFNGLATTACHSHADERPROC)glfwGetProcAddress("glAttachShader"))
#define glBeginQuery ((PFNGLBEGINQUERYPROC)glfwGetProcAddress("glBeginQuery"))
#define glBindFramebuffer                                                      \
  ((PFNGLBINDFRAMEBUFFERPROC)glfwGetProcAddress("glBindFramebuffer"))
#define glBlitFramebuffer                                                      \
  ((PFNGLBLITFRAMEBUFFERPROC)glfwGetProcAddress("glBlitFramebuffer"))
#define glBindTexture                                                          \
  ((PFNGLBINDTEXTUREPROC)glfwGetProcAddress("glBindTexture"))
#define glBindVertexArray                                                      \
  ((PFNGLBINDVERTEXARRAYPROC)glfwGetProcAddress("glBindVertexArray"))
#define glCheckFramebufferStatus                                               \
  ((PFNGLCHECKFRAMEBUFFERSTATUSPROC)glfwGetProcAddress(                        \
      "glCheckFramebufferStatus"))
#define glCompileShader                                                        \
  ((PFNGLCOMPILESHADERPROC)glfwGetProcAddress("glCompileShader"))
#define glCreateProgram                                                        \
  ((PFNGLCREATEPROGRAMPROC)glfwGetProcAddress("glCreateProgram"))
#define glCreateShader                                                         \
  ((PFNGLCREATESHADERPROC)glfwGetProcAddress("glCreateShader"))
#define glDeleteFramebuffers                                                   \
  ((PFNGLDELETEFRAMEBUFFERSPROC)glfwGetProcAddress("glDeleteFramebuffers"))
#define glDeleteProgram                                                        \
  ((PFNGLDELETEPROGRAMPROC)glfwGetProcAddress("glDeleteProgram"))
#define glDeleteQueries                                                        \
  ((PFNGLDELETEQUERIESPROC)glfwGetProcAddress("glDeleteQueries"))
#define glDeleteShader                                                         \
  ((PFNGLDELETESHADERPROC)glfwGetProcAddress("glDeleteShader"))
#define glDeleteTextures                                                       \
  ((PFNGLDELETETEXTURESPROC)glfwGetProcAddress("glDeleteTextures"))
#define glDeleteVertexArrays                                                   \
  ((PFNGLDELETEVERTEXARRAYSPROC)glfwGetProcAddress("glDeleteVertexArrays"))
#define glDrawArrays ((PFNGLDRAWARRAYSPROC)glfwGetProcAddress("glDrawArrays"))
#define glEndQuery ((PFNGLENDQUERYPROC)glfwGetProcAddress("glEndQuery"))
#define glFramebufferTexture2D                                                 \
  ((PFNGLFRAMEBUFFERTEXTURE2DPROC)glfwGetProcAddress("glFramebufferTexture2"   \
                                                     "D"))
#define glGenFramebuffers                                                      \
  ((PFNGLGENFRAMEBUFFERSPROC)glfwGetProcAddress("glGenFramebuffers"))
#define glGenQueries ((PFNGLGENQUERIESPROC)glfwGetProcAddress("glGenQueries"))
#define glGenTextures                                                          \
  ((PFNGLGENTEXTURESPROC)glfwGetProcAddress("glGenTextures"))
#define glGenVertexArrays                                                      \
  ((PFNGLGENVERTEXARRAYSPROC)glfwGetProcAddress("glGenVertexArrays"))
#define glGetProgramiv                                                         \
  ((PFNGLGETPROGRAMIVPROC)glfwGetProcAddress("glGetProgramiv"))
#define glGetProgramInfoLog                                                    \
  ((PFNGLGETPROGRAMINFOLOGPROC)glfwGetProcAddress("glGetProgramInfoLog"))
#define glGetShaderInfoLog                                                     \
  ((PFNGLGETSHADERINFOLOGPROC)glfwGetProcAddress("glGetShaderInfoLog"))
#define glGetQueryObjectui64v                                                  \
  ((PFNGLGETQUERYOBJECTUI64VPROC)glfwGetProcAddress("glGetQueryObjectui64v"))
#define glGetShaderiv                                                          \
  ((PFNGLGETSHADERIVPROC)glfwGetProcAddress("glGetShaderiv"))
#define glGetUniformLocation                                                   \
  ((PFNGLGETUNIFORMLOCATIONPROC)glfwGetProcAddress("glGetUniformLocation"))
#define glLinkProgram                                                          \
  ((PFNGLLINKPROGRAMPROC)glfwGetProcAddress("glLinkProgram"))
#define glReadPixels ((PFNGLREADPIXELSPROC)glfwGetProcAddress("glReadPixels"))
#define glShaderSource                                                         \
  ((PFNGLSHADERSOURCEPROC)glfwGetProcAddress("glShaderSource"))
#define glTexImage2D ((PFNGLTEXIMAGE2DPROC)glfwGetProcAddress("glTexImage2D"))
#define glTexParameteri                                                        \
  ((PFNGLTEXPARAMETERIPROC)glfwGetProcAddress("glTexParameteri"))
#define glUniform1f ((PFNGLUNIFORM1FPROC)glfwGetProcAddress("glUniform1f"))
#define glUniform1i ((PFNGLUNIFORM1IPROC)glfwGetProcAddress("glUniform1i"))
#define glUniform2f ((PFNGLUNIFORM2FPROC)glfwGetProcAddress("glUniform2f"))
#define glUseProgram ((PFNGLUSEPROGRAMPROC)glfwGetProcAddress("glUseProgram"))
#define glViewport ((PFNGLVIEWPORTPROC)glfwGetProcAddress("glViewport"))
#endif

static _Thread_local int startup_thread;
void bind_startup_thread(void) {startup_thread=1;}
int on_startup_thread(void) {return startup_thread;}
static GLFWwindow *window;
#ifdef FRANKENMUX_IMGUI
#include "imgui_platform.h"
extern void frankenmuxOverlayFrame(layout *);
extern int frankenmuxOverlayTaken(double x, double y);
extern void frankenmuxOverlayShutdown(void);
extern void frankenmuxOverlayEvent(uintptr_t, int, int, int, int, double, double);
extern void frankenmuxClipboard(char *);
extern void frankenmuxOverlayGeometry(uintptr_t);
static _Atomic int overlay_frames, overlay_kb, overlay_mouse, overlay_input;
static double overlay_last;
void overlay_state(int frames, int kb, int mouse) { overlay_frames = frames; overlay_kb = kb; overlay_mouse = mouse; }
void overlay_want(int frames) { overlay_frames = frames; }
void overlay_grab(int what) { overlay_mouse = what; }
void overlay_touch(void) { overlay_input = 1; }
void overlay_make_main_current(void) { glfwMakeContextCurrent(window); }
#endif
static unsigned program, vao;
static int measuring, injecting_key, test_input;
void set_test_input(int enabled) {test_input=enabled;}
void set_measurement(int enabled) { measuring = enabled; }
static _Atomic float wipe = .5;
// The left picture alone, over the whole width. The split stays where it was.
static _Atomic int single;
static _Atomic int redraw = 1;
void show_single(int on) { single = on; atomic_store(&redraw, 1); }
void force_redraw(void) { atomic_store(&redraw, 1); }
#ifdef FRANKENMUX_IMGUI
void overlay_dirty(void) { atomic_store(&redraw, 1); }
#endif
// The loupe (issue 196): whether it is on, whether it is in sight, and whether it has to be
// drawn anew. mods_down has a bit for each Shift and Ctrl key that is down.
static _Atomic int loupe_open, loupe_shown, loupe_moved, mods_down;
void loupe_state(int open, int shown) { loupe_open = open; loupe_shown = shown; }
void loupe_dirty(void) { loupe_moved = 1; }
int shift_down(void) { return (mods_down & 0x11) != 0; }
int ctrl_down(void) { return (mods_down & 0x22) != 0; }
static void track_mods(int key, int action) { // GLFW has them from 340 on: Shift and Ctrl left, and right from 344.
  if (key != 340 && key != 341 && key != 344 && key != 345) return;
  if (action == 1) mods_down |= 1 << (key - 340);
  if (action == 0) mods_down &= ~(1 << (key - 340));
  if (loupe_open) loupe_moved = 1;
}
// The framebuffer's size and whether it fills a screen, in one value: the picture's
// place depends on all three, so the render owner must never see half a change.
static _Atomic unsigned long long geometry;
// The display scaling, 1 for 100%.
static _Atomic float ui_scale = 1;
static void set_geometry(int w, int h) {
  float scale = 1;
  glfwGetWindowContentScale(window, &scale, NULL);
  ui_scale = scale > 0 ? scale : 1;
  atomic_store(&geometry, (unsigned long long)(glfwGetWindowMonitor(window) != NULL) << 62 |
                              (unsigned long long)w << 31 | (unsigned long long)h);
}
static int geometry_full(unsigned long long g) { return (int)(g >> 62); }
static int geometry_w(unsigned long long g) { return (int)(g >> 31 & 0x7fffffff); }
static int geometry_h(unsigned long long g) { return (int)(g & 0x7fffffff); }
// The panel, whether it is shown and on which side of the film, and the controls under the
// film, which have their room at all times, but in full screen: there they come and go over it.
static _Atomic int panel_on, panel_side, usual_side = place_bottom, row_on, strip_height; // panel_side is 0 until the person has said it.
void show_panel(int on) { panel_on = on; atomic_store(&redraw, 1); }
void panel_at(int side) { panel_side = side; atomic_store(&redraw, 1); }
int panel_place(void) { return panel_side ? panel_side : usual_side; }
void show_row(void) { row_on = 1; atomic_store(&redraw, 1); }
// The height of a window that was made for a picture that needs all of it. While the window
// has that height the controls come and go over the picture, as in full screen. A window
// of any other height, because it was resized or the desktop refused, has them below.
static _Atomic int over_height;
void row_over_at(int h) { over_height = h; atomic_store(&redraw, 1); }
// layout_in is where everything in a window of w x h pixels is. It depends on nothing but
// that, the display, and where the panel is: never on what is shown there, so that nothing moves
// when that changes. Sizes are for a window of 1920x1080 and follow its size, a little less than in proportion.
static layout layout_in(int w, int h, int full, int over) {
  const float scale = ui_scale;
  const double wide = w / (1920. * scale), high = h / (1080. * scale);
  double k = pow(fmax(fmin(wide, high), 1e-3), .6);
  if (k < .66) k = .66;
  k = fmin(k, 1.7 * high); // A low window keeps a third of itself for the film.
  layout l = {.w = w, .h = h, .strip = full ? 0 : strip_height, .full = full, .scale = scale, .k = (float)(fmax(k, .1) * scale)};
  const int bar = row_on ? (int)(controls_units * l.k + .5f) : 0;
  l.place = panel_on && !full ? panel_place() : place_none;
  l.over = full || (over && row_on && l.place != place_bottom && l.place != place_top);
  int x = 0, y = 0, fw = w, fh = h - l.strip > 1 ? h - l.strip : 1;
  if (l.place == place_left || l.place == place_right) {
    int side = (int)(panel_side_units * l.k + .5f);
    if (side > w / 3) side = w / 3;
    l.panel = (rect){l.place == place_left ? 0 : w - side, 0, side, fh};
    if (l.place == place_left) x = side;
    fw = w - side > 1 ? w - side : 1;
  } else if (l.place != place_none) {
    int tall = (int)((l.place == place_top ? panel_top_units : panel_bottom_units) * l.k + .5f);
    l.panel = (rect){0, l.place == place_top ? 0 : fh - tall, w, tall};
    if (l.place == place_top) y = tall;
    fh = fh - tall > 1 ? fh - tall : 1;
  }
  l.bar = (rect){x, y + fh - bar, fw, bar};
  if (!l.over) fh = fh - bar > 1 ? fh - bar : 1;
  l.room = (rect){x, y, fw, fh};
  l.margin = l.over ? 0 : (int)(film_margin * l.k + .5f);
  if (l.margin > fw / 4) l.margin = fw / 4;
  if (l.margin > fh / 4) l.margin = fh / 4;
  return l;
}
static layout layout_of(unsigned long long g) {
  const int h = geometry_h(g);
  return layout_in(geometry_w(g), h, geometry_full(g), over_height && abs(h - over_height) <= 2);
}
layout layout_now(void) { return layout_of(geometry); }
void film_room(int w, int h, int over, int *fw, int *fh) {
  layout l = layout_in(w, h, 0, over);
  *fw = l.room.w - 2 * l.margin;
  *fh = l.room.h - 2 * l.margin;
}
int row_over(void) { return layout_now().over; }
static int composed_ids[2] = {-1, -1};
// Measurement readback cadence: 1 reads every composed present. Larger values
// sample every Nth present so synchronous readbacks do not starve the owner.
static int readback_period = 1;
static unsigned long readback_tick, readback_seq;
// Presentation synchronization. The render owner also services both libmpv
// contexts and every control, so a blocking swap is a stall candidate: vsync is
// configured at startup and its cost is profiled (see profile_report).
enum { vsync_off, vsync_on, vsync_adaptive, vsync_auto };
static const char *const vsync_name[] = {"off", "on", "adaptive", "auto"};
static int vsync_mode = vsync_auto, vsync_interval;
// Where the mode came from, for the startup line: the default, the user's
// comparison.vsync setting, or the --vsync flag (see cmd/frankenmux).
static const char *const vsync_source_name[] = {"default", "setting", "flag"};
static int vsync_source;
void set_vsync(int mode, int source) {
  vsync_mode = mode >= vsync_off && mode <= vsync_auto ? mode : vsync_auto;
  vsync_source = source >= 0 && source <= 2 ? source : 0;
}
void set_readback_period(int n) { readback_period = n < 1 ? 1 : n; readback_tick = 0; }
unsigned long readback_sequence(void) { return readback_seq; }

// In-window diagnostics use a fixed bitmap strip outside the media viewport.
// No font library, synchronous mpv query, callback work or media-texture writes.
static char status_text[512];
// Each status line is 14 pixels tall at 2x; with its 4-pixel gap two lines fill
// the original 40-pixel strip, and every further line adds 18.
int strip_pixels(int lines) { return lines ? 4 + 18 * lines : 0; }
static int status_lines(void) {
  int lines = status_text[0] ? 1 : 0;
  for (const char *c = status_text; *c; c++) if (*c == '\n') lines++;
  return lines;
}
void status_readout(const char *text) {
  if (strncmp(status_text, text, sizeof(status_text)-1) == 0) return;
  snprintf(status_text, sizeof(status_text), "%s", text);
  strip_height = strip_pixels(status_lines());
  redraw = 1;
}
// One short line drawn over the picture, "" for none.
static char picture_text[128];
void picture_readout(const char *text) {
  if (strncmp(picture_text, text, sizeof(picture_text)-1) == 0) return;
  snprintf(picture_text, sizeof(picture_text), "%s", text);
  redraw = 1;
}
static const char status_chars[] = "0123456789ABCDEFILMNOPRSTX?.- KWHxGYUQV()=:Z%J";
static const unsigned char status_glyphs[][7] = {
  {14,17,19,21,25,17,14}, // 0
  {4,12,4,4,4,4,14}, // 1
  {14,17,1,2,4,8,31}, // 2
  {30,1,1,14,1,1,30}, // 3
  {2,6,10,18,31,2,2}, // 4
  {31,16,16,30,1,1,30}, // 5
  {14,16,16,30,17,17,14}, // 6
  {31,1,2,4,8,8,8}, // 7
  {14,17,17,14,17,17,14}, // 8
  {14,17,17,15,1,1,14}, // 9
  {14,17,17,31,17,17,17}, // A
  {30,17,17,30,17,17,30}, // B
  {15,16,16,16,16,16,15}, // C
  {30,17,17,17,17,17,30}, // D
  {31,16,16,30,16,16,31}, // E
  {31,16,16,30,16,16,16}, // F
  {14,4,4,4,4,4,14}, // I
  {16,16,16,16,16,16,31}, // L
  {17,27,21,21,17,17,17}, // M
  {17,25,21,19,17,17,17}, // N
  {14,17,17,17,17,17,14}, // O
  {30,17,17,30,16,16,16}, // P
  {30,17,17,30,20,18,17}, // R
  {15,16,16,14,1,1,30}, // S
  {31,4,4,4,4,4,4}, // T
  {17,17,10,4,10,17,17}, // X
  {14,17,1,2,4,0,4}, // ?
  {0,0,0,0,0,4,4}, // .
  {0,0,0,31,0,0,0}, // -
  {0,0,0,0,0,0,0}, // space
  {17,18,20,24,20,18,17}, // K
  {17,17,17,21,21,21,10}, // W
  {17,17,17,31,17,17,17}, // H
  {0,0,17,10,4,10,17}, // x
  {14,17,16,23,17,17,15}, // G
  {17,17,10,4,4,4,4}, // Y
  {17,17,17,17,17,17,14}, // U
  {14,17,17,17,21,18,13}, // Q
  {17,17,17,17,17,10,4}, // V
  {2,4,8,8,8,4,2}, // (
  {8,4,2,2,2,4,8}, // )
  {0,0,31,0,31,0,0}, // =
  {0,4,4,0,4,4,0}, // :
  {31,1,2,4,8,16,31}, // Z
  {25,25,2,4,8,19,19}, // %
  {7,2,2,2,2,18,12}, // J
};
// draw_text draws lines of text from the left edge x, the first at height y, up to
// the right edge w.
static void draw_text(const char *text, int x, int y, int pixel, int w) {
  const int left = x;
  glEnable(GL_SCISSOR_TEST);
  glClearColor(.85f,.85f,.85f,1);
  for (const char *c = text; *c; c++) {
    if (*c == '\n') { x = left; y -= 9*pixel; continue; }
    const char *found = strchr(status_chars, *c);
    if (!found) found = strchr(status_chars, '?');
    const unsigned char *rows = status_glyphs[found-status_chars];
    if (x+5*pixel <= w) {
      for (int row = 0; row < 7; row++) {
        for (int col = 0; col < 5; col++) {
          if (!(rows[row] & (1 << (4-col)))) continue;
          int start = col;
          while (col+1 < 5 && (rows[row] & (1 << (3-col)))) col++;
          glScissor(x+start*pixel, y+(6-row)*pixel, (col-start+1)*pixel, pixel);
          glClear(GL_COLOR_BUFFER_BIT);
        }
      }
    }
    x += 6*pixel;
  }
  glDisable(GL_SCISSOR_TEST);
}

static _Atomic int canvas_w, canvas_h;
// Size of the comparison canvas in the window when A is shown at 100%.
static _Atomic int natural_w, natural_h;
void set_natural_size(int w, int h) { natural_w = w; natural_h = h; }
// picture_rect is where the picture goes, in GL's coordinates: as large as fits in its room, not stretched,
// centered. Window sizes come in whole units of the desktop, which under
// display scaling can miss the size asked for by a pixel or two; the exact 50, 100
// and 200% win then, so that no pixel is doubled or left out.
static rect picture_rect(unsigned long long g) {
  const layout l = layout_of(g);
  int w = l.room.w - 2 * l.margin, h = l.room.h - 2 * l.margin;
  if (w < 1) w = 1;
  if (h < 1) h = 1;
  double scale = (double)w / canvas_w;
  if ((double)h / canvas_h < scale) scale = (double)h / canvas_h;
  rect r = {0, 0, (int)(canvas_w * scale + .5), (int)(canvas_h * scale + .5)};
  for (double k = .5; k <= 2; k *= 2) {
    int ew = (int)(natural_w * k + .5), eh = (int)(natural_h * k + .5);
    if (ew <= w && eh <= h && abs(ew - r.w) <= 2 && abs(eh - r.h) <= 2) { r.w = ew; r.h = eh; }
  }
  r.x = l.room.x + l.margin + (w - r.w) / 2;
  r.y = l.h - l.room.y - l.margin - h + (h - r.h) / 2;
  return r;
}
double picture_percent(void) { return natural_w ? 100. * picture_rect(geometry).w / natural_w : 0; }
void framebuffer_size(int *w, int *h) { *w = geometry_w(geometry); *h = geometry_h(geometry); }
int window_full(void) { return geometry_full(geometry); }
// The line over the picture, near its top, on a black bar so it reads on anything.
static void draw_picture_text(rect r, int w) {
  int n = (int)strlen(picture_text), pixel = r.h / 270 < 2 ? 2 : r.h / 270;
  while (pixel > 1 && (6*n + 7) * pixel > r.w) pixel--;
  int x = r.x + (r.w - (6*n - 1) * pixel) / 2, y = r.y + r.h - 19 * pixel;
  glEnable(GL_SCISSOR_TEST);
  glScissor(x - 4*pixel, y - 4*pixel, (6*n + 7) * pixel, 15 * pixel);
  glClearColor(0, 0, 0, 1);
  glClear(GL_COLOR_BUFFER_BIT);
  draw_text(picture_text, x, y, pixel, w);
}

// The mouse on the film (window thread). The split follows it there and stays where it
// was elsewhere. A click, which is a press let go in place, holds the split; another one
// lets it follow again. A press that moves on is a drag and moves the window, which has no
// title bar; two clicks maximize or restore it. Both work from anywhere the layer does
// not take the press.
enum { click_units = 4 };
static const double double_click = .4; // seconds
static double mouse_x, mouse_y, press_x, press_y;
static int film_pressed, film_dragged, split_hold;
// The last click, and the split before it. After it the split waits for the mouse to
// move away or for the time of a second click to pass, so a double click never moves it.
static double click_x, click_y, click_at = -1e9, click_wipe;
static int click_hold;
static int just_clicked(void) {
  return glfwGetTime() - click_at < double_click && fabs(mouse_x - click_x) <= click_units && fabs(mouse_y - click_y) <= click_units;
}
static _Atomic double split_shown = -1e9; // When the mouse last moved on the film.
static int on_film(double *at) {
  int w, h;
  unsigned long long g = geometry;
  rect r = picture_rect(g);
  glfwGetWindowSize(window, &w, &h);
  if (measuring || w <= 0 || h <= 0 || r.w <= 0) return 0;
#ifdef FRANKENMUX_IMGUI
  if (overlay_mouse) return 0;
#endif
  double x = mouse_x * geometry_w(g) / w - r.x, y = mouse_y * geometry_h(g) / h - (geometry_h(g) - r.y - r.h);
  if (x < 0 || x > r.w || y < 0 || y > r.h) return 0;
  *at = x / r.w;
  return 1;
}
int film_side(double x, double y) {
  int w, h;
  unsigned long long g = geometry;
  rect r = picture_rect(g);
  glfwGetWindowSize(window, &w, &h);
  if (w <= 0 || h <= 0) return -1;
  x = x * geometry_w(g) / w - r.x; y = y * geometry_h(g) / h - (geometry_h(g) - r.y - r.h);
  if (x < 0 || x >= r.w || y < 0 || y >= r.h) return -1;
  return x >= r.w / 2.;
}
static void split_follow(void) {
  double at;
  if (single || !on_film(&at)) return;
  split_shown = glfwGetTime();
  if (!split_hold) wipe = at;
}
// A title starts with the split held in the middle; a click lets it follow the mouse.
void split_start(void) { wipe = .5; split_hold = 1; split_shown = click_at = -1e9; }
static int on_wayland(void);
extern void frankenmuxDrop(int count, char **paths, int side);
// On Wayland only the desktop moves and resizes windows, and the official GLFW has no
// call to ask it to. Ours does (third_party/glfw/drag.patch, which make app builds in);
// with the system's this is NULL, and Meta + drag is what remains.
#ifdef __linux__
extern void glfwDragWaylandWindow(GLFWwindow *, int edges) __attribute__((weak));
#endif
// drag_window moves the window along with the mouse. Not a full screen, and not for a
// press that a test made up.
static void drag_window(void) {
  if (glfwGetWindowMonitor(window) || glfwGetMouseButton(window, GLFW_MOUSE_BUTTON_LEFT) != GLFW_PRESS) return;
#ifdef __linux__
  if (on_wayland()) {
    // The desktop also takes the release, so GLFW reports one from in there.
    film_pressed = 0;
    if (glfwDragWaylandWindow) glfwDragWaylandWindow(window, 0);
    return;
  }
#endif
#ifdef _WIN32
  // Windows does the rest, with snapping, as for a press on a title bar. It also takes
  // the release, so GLFW gets one now. Posted, not sent: its loop must not run in here.
  HWND w = glfwGetWin32Window(window);
  POINT p;
  GetCursorPos(&p);
  LPARAM at = MAKELPARAM(p.x, p.y);
  film_pressed = 0;
  ScreenToClient(w, &p);
  SendMessageW(w, WM_LBUTTONUP, 0, MAKELPARAM(p.x, p.y));
  PostMessageW(w, WM_NCLBUTTONDOWN, HTCAPTION, at);
#else
  // Both places as they are now: the event's own can be from before the last move.
  int wx, wy;
  double x, y;
  glfwGetWindowPos(window, &wx, &wy);
  glfwGetCursorPos(window, &x, &y);
  glfwSetWindowPos(window, wx + (int)(x - press_x), wy + (int)(y - press_y));
#endif
}
// Something to press comes before the band that resizes the window, but not before its corners.
static int taken_at(double x, double y) {
#ifdef FRANKENMUX_IMGUI
  return frankenmuxOverlayTaken(x, y);
#else
  (void)x; (void)y;
  return 0;
#endif
}
// The band inside the window's edges that resizes it on Wayland, as on_window_message has
// it for Windows. window_edge says which edges a place is at, in the numbers of
// glfwDragWaylandWindow: top 1, bottom 2, left 4, right 8, and sums for the corners.
#ifdef __linux__
static int edge_shown; // What the cursor shows now.
static GLFWcursor *edge_cursors[11];
static int window_edge(double x, double y) {
  if (!on_wayland() || !glfwDragWaylandWindow || glfwGetWindowMonitor(window) || glfwGetWindowAttrib(window, GLFW_MAXIMIZED)) return 0;
  enum { edge = 10, corner = 24 };
  int w, h;
  glfwGetWindowSize(window, &w, &h);
  if (x < 0 || y < 0 || x >= w || y >= h || (x >= edge && y >= edge && x < w - edge && y < h - edge)) return 0;
  int vertical = y < corner ? 1 : y >= h - corner ? 2 : 0, across = x < corner ? 4 : x >= w - corner ? 8 : 0;
  if (vertical && across) return vertical + across;
  if (taken_at(x, y)) return 0;
  return y < edge || y >= h - edge ? vertical : across;
}
// edge_cursor shows by the cursor's shape that the mouse is at an edge.
static void edge_cursor(double x, double y) {
  int edge = window_edge(x, y);
  if (edge == edge_shown || glfwGetMouseButton(window, GLFW_MOUSE_BUTTON_LEFT) == GLFW_PRESS) return;
  edge_shown = edge;
  if (edge && !edge_cursors[edge])
    edge_cursors[edge] = glfwCreateStandardCursor(edge < 3 ? GLFW_RESIZE_NS_CURSOR : edge == 4 || edge == 8 ? GLFW_RESIZE_EW_CURSOR
                                                  : edge == 5 || edge == 10 ? GLFW_RESIZE_NWSE_CURSOR : GLFW_RESIZE_NESW_CURSOR);
  glfwSetCursor(window, edge ? edge_cursors[edge] : NULL);
}
int edge_press(double x, double y) {
  int edge = window_edge(x, y);
  if (edge) glfwDragWaylandWindow(window, edge);
  return edge != 0;
}
#else
static void edge_cursor(double x, double y) { (void)x; (void)y; }
int edge_press(double x, double y) { (void)x; (void)y; return 0; }
#endif
// Files dropped on the window. The official GLFW does not know where on Wayland.
static void on_drop(GLFWwindow *w, int count, const char **paths) {
  double x, y;
  if (measuring) return;
  glfwGetCursorPos(w, &x, &y);
  int side = film_side(x, y);
#ifdef __linux__
  if (on_wayland() && !glfwDragWaylandWindow) side = -1;
#endif
  frankenmuxDrop(count, (char **)paths, side);
}
void film_move(double x, double y) {
  edge_cursor(x, y);
  // While the window goes along, the mouse can be at the same place in it each time.
  if (x == mouse_x && y == mouse_y && !(film_pressed && film_dragged)) return;
  mouse_x = x; mouse_y = y;
  if (!film_pressed) {
    if (just_clicked()) return;
    click_at = -1e9;
    split_follow();
    return;
  }
  if (fabs(x - press_x) > click_units || fabs(y - press_y) > click_units) film_dragged = 1;
  if (film_dragged) drag_window();
}
void film_button(int pressed) {
  double at;
  if (pressed) {
    film_pressed = !measuring; film_dragged = 0;
#ifdef FRANKENMUX_IMGUI
    if (overlay_mouse == 1) film_pressed = 0;
#endif
    press_x = mouse_x; press_y = mouse_y;
    return;
  }
  int click = film_pressed && !film_dragged;
  film_pressed = 0;
  if (!click) return;
  if (just_clicked()) {
    wipe = click_wipe; split_hold = click_hold;
    click_at = -1e9;
    if (glfwGetWindowMonitor(window)) return;
    if (glfwGetWindowAttrib(window, GLFW_MAXIMIZED)) glfwRestoreWindow(window);
    else glfwMaximizeWindow(window);
    return;
  }
  click_x = mouse_x; click_y = mouse_y; click_at = glfwGetTime();
  click_wipe = wipe; click_hold = split_hold;
  if (single || !on_film(&at)) return;
  split_follow(); // Held where it is clicked. Let go, it stays until the mouse moves.
  split_hold = !split_hold;
}
#ifndef FRANKENMUX_IMGUI
static void on_cursor(GLFWwindow *w, double x, double y) { (void)w; film_move(x, y); }
static void on_button(GLFWwindow *w, int button, int action, int mods) {
  (void)w; (void)mods;
  if (button != GLFW_MOUSE_BUTTON_LEFT || (action == GLFW_PRESS && edge_press(mouse_x, mouse_y))) return;
  film_button(action == GLFW_PRESS);
}
#endif
// split_line is how much of the white line at the split shows: all of it while the mouse
// moves, and none a good second after that.
float split_line(void) {
  double left = 1.3 - (glfwGetTime() - split_shown);
  return single || left <= 0 ? 0 : left >= .3 ? 1 : (float)(left / .3);
}

static int uniform_mark, uniform_mark_wide;
static int uniform_a, uniform_b, uniform_wipe, uniform_size, uniform_origin, uniform_view;
static _Atomic int perf_enabled;
static double profile_draw, profile_swap, profile_swap_max, profile_panel, profile_panel_max;
// Every swap duration of a profiled run, kept for percentiles (bounded; a
// 15-minute run at 120 swaps/s fits). Past the cap, swaps still feed the totals,
// the maximum and the threshold counts; only percentiles stop (see swap_stats.h).
#include "swap_stats.h"
enum { swap_sample_cap = 1 << 17 };
static float swap_sample_buf[swap_sample_cap];
static swap_stats swap = SWAP_STATS_INIT(swap_sample_buf, swap_sample_cap);
static unsigned long profile_presents, profile_renders;
#ifdef FRANKENMUX_IMGUI
static double profile_panel_overlay, profile_panel_overlay_max;
static unsigned long profile_overlays;
#endif
static double profile_poll_last, profile_poll_max, profile_resize_max;
static _Atomic double profile_resize_at;
static unsigned long profile_polls, profile_poll_over16, profile_resizes;
// Bounded asynchronous GPU timers: never wait for a query result.
typedef struct { unsigned id; int pending, kind; } gpu_query;
static gpu_query queries[32];
static double gpu_ms[2], gpu_max[2], commit_submit;
static unsigned long gpu_samples[2], gpu_skipped, commit_count;
static unsigned long long commit_bytes;
static void gpu_resolve(void) {
  for (int i=0; i<32; i++) if (queries[i].pending) {
    GLuint64 available=0, ns=0;
    glGetQueryObjectui64v(queries[i].id, GL_QUERY_RESULT_AVAILABLE, &available);
    if (!available) continue;
    glGetQueryObjectui64v(queries[i].id, GL_QUERY_RESULT, &ns);
    int k=queries[i].kind;
    double ms=ns/1e6;
    gpu_ms[k]+=ms; if (ms>gpu_max[k]) gpu_max[k]=ms;
    gpu_samples[k]++; queries[i].pending=0;
  }
}
static int gpu_begin(int kind) {
  if (!perf_enabled && !measuring) return -1;
  gpu_resolve();
  for (int i=0; i<32; i++) if (!queries[i].pending) {
    queries[i].kind=kind;
    glBeginQuery(GL_TIME_ELAPSED,queries[i].id);
    return i;
  }
  gpu_skipped++; return -1;
}
static void gpu_end(int i) {
  if (i<0) return;
  glEndQuery(GL_TIME_ELAPSED); queries[i].pending=1;
}
static void profile_dispatch(void) {
  if (!perf_enabled) return;
  double now = glfwGetTime();
  if (profile_poll_last) {
    double gap = now - profile_poll_last;
    if (gap > profile_poll_max) profile_poll_max = gap;
    if (gap > .016) profile_poll_over16++;
  }
  profile_poll_last = now;
  profile_polls++;
}
void profile_reset(void) {
  perf_enabled = 1;
  gpu_resolve();
  memset(gpu_ms,0,sizeof(gpu_ms)); memset(gpu_max,0,sizeof(gpu_max));
  memset(gpu_samples,0,sizeof(gpu_samples));
  gpu_skipped=commit_count=commit_bytes=0; commit_submit=0;
  profile_draw = profile_swap = profile_swap_max = profile_panel = 0;
  swap_stats_reset(&swap);
  profile_presents = profile_renders = 0; profile_panel_max=0;
#ifdef FRANKENMUX_IMGUI
  profile_panel_overlay = profile_panel_overlay_max = 0; profile_overlays = 0;
#endif
  profile_resize_at = profile_resize_max = 0;
  profile_resizes = 0;
}
// Swap durations as the render owner experiences them. A blocking swap parks the
// owner (it also services both mpv contexts and every control), so the tail
// matters more than the mean. Percentiles are nearest-rank over the stored
// samples; swap_over* count every swap.
static void swap_report(void) {
  if (!swap.count) {
    printf("profile swap_samples=0 swap_overflow=%lu vsync_mode=%s interval=%d\n", swap.overflow, vsync_name[vsync_mode], vsync_interval);
    return;
  }
  swap_stats_sort(&swap);
  printf("profile swap_samples=%lu swap_overflow=%lu swap_p50_ms=%.3f swap_p95_ms=%.3f swap_p99_ms=%.3f swap_over4ms=%lu swap_over8_5ms=%lu swap_over16_9ms=%lu swap_over33_4ms=%lu vsync_mode=%s interval=%d\n",
         swap.count, swap.overflow, swap_stats_percentile(&swap, 50) * 1000.0,
         swap_stats_percentile(&swap, 95) * 1000.0, swap_stats_percentile(&swap, 99) * 1000.0,
         swap.over[0], swap.over[1], swap.over[2], swap.over[3], vsync_name[vsync_mode], vsync_interval);
}
void profile_report(void) {
  gpu_resolve();
  unsigned pending=0;
  for (int i=0; i<32; i++) pending+=queries[i].pending;
  printf("profile commit_count=%lu commit_bytes=%llu commit_submit_ms=%.3f copy_gpu_ms=%.3f copy_gpu_max_ms=%.3f copy_gpu_samples=%lu compose_gpu_ms=%.3f compose_gpu_max_ms=%.3f compose_gpu_samples=%lu query_pending=%u query_skipped=%lu texture_bytes=%llu\n",
   commit_count,commit_bytes,commit_submit*1000,gpu_ms[0],gpu_max[0],gpu_samples[0],
   gpu_ms[1],gpu_max[1],gpu_samples[1],pending,gpu_skipped,
   (unsigned long long)canvas_w*canvas_h*16);

  printf("profile presents=%lu native_renders=%lu panel_ms=%.3f panel_max_ms=%.3f compose_submit_ms=%.3f swap_ms=%.3f swap_max_ms=%.3f\n",
         profile_presents, profile_renders, profile_panel * 1000, profile_panel_max*1000,
         profile_draw * 1000, profile_swap * 1000, profile_swap_max * 1000);
  swap_report();
#ifdef FRANKENMUX_IMGUI
  printf("profile overlay_frames=%lu overlay_ms=%.3f overlay_max_ms=%.3f\n", profile_overlays, profile_panel_overlay * 1000, profile_panel_overlay_max * 1000);
#endif
  fflush(stdout);
}
#include "input_queue.h"
int input_held(void) { return held_event(glfwGetTime()); }
int input_down(void) { return held_code; }
#include "hold_intent.h"
static mpv_handle *held_client;
static int forward_error;
int forward_take_error(void) {int e=forward_error;if(!e && forward_overflow) e=MPV_ERROR_EVENT_QUEUE_FULL;forward_error=forward_overflow=0;return e;}
// Only explicitly render-safe asynchronous submission occurs in callbacks.
// Main serializes this gate with RELEASE, so no queued/stale play can cross it.
static void forward_pause(void) {
 if (held_client) {int e=mpv_set_property_async(held_client,1001,"pause",MPV_FORMAT_FLAG,&(int){1});if(e<0 && !forward_error) forward_error=e;}
 held_client=NULL; forward_clear();forward_hold.released=glfwGetTime();
}
int forward_play(mpv_handle *client,unsigned long generation) {
 if (!forward_hold.down || forward_hold.generation!=generation || forward_dispatched!=generation) return 1;
 int e=mpv_set_property_async(client,1001,"pause",MPV_FORMAT_FLAG,&(int){0});
 if(e>=0) held_client=client;return e;
}
void forward_detach(void) {forward_pause();}
forward_state forward_read(void) {return (forward_state){forward_hold.generation,forward_hold.down,forward_hold.side,glfwGetTime()-forward_hold.pressed,glfwGetTime()-forward_hold.released,forward_dispatched};}
static void apply_focus(int focused) {if (!focused) {forward_pause(); held_key = held_code = 0;}}
// Scripted runs own their inputs, as for keys: a physical focus change (another window
// taking focus on a shared desktop) must not cancel a scripted hold. Focus loss is
// injected explicitly through measurement_focus.
static void on_focus(GLFWwindow *w,int focused) {
  (void)w;
#ifdef FRANKENMUX_IMGUI
  frankenmuxOverlayGeometry(1);
#endif
  if (measuring || test_input) return;
  apply_focus(focused);
}
void measurement_focus(int focused) {if(measuring || test_input) apply_focus(focused);}
static _Atomic int typing;
void set_typing(int on) { typing = on; }
// Whether the characters that come now were typed as text. Windows brings the one of a key
// press later, when the press, as a shortcut, may have begun the typing.
static int char_text = 1;
int char_is_text(void) { return char_text; }
uintptr_t window_handle(void) {
#ifdef _WIN32
  return (uintptr_t)glfwGetWin32Window(window);
#else
  return 0;
#endif
}
// The letter on the key, for Ctrl+A and the like: keyboards differ in where it is.
// Injected keys have no scancode, and without a keyboard GLFW must not be asked.
static int letter_key(int key, int scancode) {
  const char *name = key < GLFW_KEY_ESCAPE && scancode > 0 ? glfwGetKeyName(key, scancode) : NULL;
  if (name && name[0] >= 'a' && name[0] <= 'z' && !name[1]) return name[0] - 'a' + GLFW_KEY_A;
  return key;
}
static int last_key, last_action, last_mods, last_injected;
const char *measurement_input_state(void) {
  static char state[256];
  snprintf(state, sizeof(state), "queue_head=%d tail=%d count=%d next=%d last_callback={key=%d action=%d mods=%d injected=%d} close=%d", key_head, key_tail, (key_tail-key_head+256)%256, key_head == key_tail ? 0 : key_queue[key_head], last_key, last_action, last_mods, last_injected, glfwWindowShouldClose(window));
  return state;
}
// While quit_asks is set, quitting is only a key for the playback loop, which asks first.
static int quit_asks;
void ask_before_quit(int on) { quit_asks = on; }
void quit_now(void) { quit_asks = 0; glfwSetWindowShouldClose(window, GLFW_TRUE); }
static void on_close(GLFWwindow *w) {
  if (!quit_asks) return;
  forward_pause(); // The question takes the keys, also the release of this one.
  glfwSetWindowShouldClose(w, GLFW_FALSE);
  enqueue_key(ASK_QUIT, 0);
}
static void on_key(GLFWwindow *w, int key, int scancode, int action, int mods) {
  last_key = key; last_action = action; last_mods = mods; last_injected = injecting_key;
  if (action != GLFW_REPEAT) char_text = typing || action == GLFW_RELEASE;
  if (measuring && !injecting_key) fprintf(stderr, "measurement ignores physical callback: key=%d scancode=%d action=%d mods=%d queue=%d/%d\n", key, scancode, action, mods, key_head, key_tail);
  (void)scancode;
#ifdef FRANKENMUX_IMGUI_SPIKE
  if (!injecting_key && action != GLFW_REPEAT)
    frankenmuxOverlayEvent(1, ov_key, key, action, mods, 0, 0);
  if (overlay_kb && !measuring) return; // a focused widget owns the keyboard
#endif
  // Automated measurements own their inputs. Physical events still poll for
  // window/configure responsiveness but cannot alter the scripted queue.
  if (measuring && !injecting_key) return;
  track_mods(key, action);
#if defined(FRANKENMUX_IMGUI) && !defined(FRANKENMUX_IMGUI_SPIKE)
  // A release goes there too when the typing has ended with the press.
  if (action == GLFW_RELEASE || (typing && action == GLFW_PRESS)) {
    int letter = letter_key(key, scancode);
    if (action == GLFW_PRESS && ((letter == GLFW_KEY_V && (mods & GLFW_MOD_CONTROL)) || key == GLFW_KEY_INSERT)) {
      const char *s = glfwGetClipboardString(window);
      frankenmuxClipboard((char *)(s ? s : ""));
    }
    frankenmuxOverlayEvent(1, ov_key, letter, action, mods, 0, 0);
  }
#endif
  if (typing) {
    if (action == GLFW_RELEASE) track_held(key, action, mods, glfwGetTime());
    if (action == GLFW_PRESS && key == GLFW_KEY_F11) enqueue_key(key, mods);
    return;
  }
  track_held(key, action, mods, glfwGetTime());
  if (key==GLFW_KEY_PERIOD) {forward_event(action,mods,glfwGetTime());if(action==GLFW_RELEASE) {int head=forward_head,tail=forward_tail;forward_pause();forward_head=head;forward_tail=tail;}return;}
  if (key == GLFW_KEY_SLASH && action == GLFW_RELEASE) { enqueue_key(HELP_UP, 0); return; }
  if (action != GLFW_PRESS &&
      !(action == GLFW_REPEAT && repeatable_key(key))) return;
  if (key == GLFW_KEY_Q) {
    forward_pause();
    glfwSetWindowShouldClose(w, GLFW_TRUE);
    on_close(w);
    return;
  }
  int with_ctrl = ctrl_key(letter_key(key, scancode), mods);
  enqueue_key(with_ctrl ? with_ctrl : key, with_ctrl ? 0 : mods);
}
#ifdef FRANKENMUX_IMGUI
// A step button is its key, held down for as long as it is pressed.
// Like the other buttons it works in measurements too, where real keys do nothing.
void overlay_key(int key, int action, int mods) {
  injecting_key = 1;
  on_key(window, key, 0, action, mods);
  injecting_key = 0;
}
// A key or the focus of the panel's own window (imgui_popout.c). All goes on as if it came from
// the main one, which is also the window that Q closes.
void popout_key(int key, int scancode, int action, int mods) { on_key(window, key, scancode, action, mods); }
void *main_window(void) { return window; }
void popout_focus(int focused) { if (!measuring && !test_input) apply_focus(focused); }
#endif
// Measurement harness drives the same GLFW callback as physical key events.
void measurement_key(int key, int action, int mods) {
  if (!measuring && !test_input) return;
  injecting_key = 1;
  if ((key_tail-key_head+256)%256 < 12) fprintf(stderr, "measurement inject: key=%d action=%d mods=%d queue=%d/%d\n", key, action, mods, key_head, key_tail);
  on_key(window, key, -1, action, mods);
  injecting_key = 0;
}
void measurement_physical_key(int key, int action, int mods) {
  if (measuring) on_key(window, key, 0, action, mods);
}
// Windows runs its own message loop inside glfwPollEvents for as long as the
// window is dragged or resized. The playback loop waits for its window-thread tasks, so
// those must still run meanwhile: onMain posts a message to this hidden window,
// which Windows' loop dispatches like any other (issue #98).
#ifdef _WIN32
extern void frankenmuxMainTask(void);
static _Atomic(HWND) task_window;
static LRESULT CALLBACK on_task_message(HWND w, UINT msg, WPARAM wp, LPARAM lp) {
  if (msg != WM_APP) return DefWindowProcW(w, msg, wp, lp);
  frankenmuxMainTask();
  return 0;
}
// A press on a title bar makes Windows wait about half a second, dispatching
// nothing, for the pointer to move. A move message at the same place ends that
// wait. The thread hook sees the press for every window of ours, panels included.
static HHOOK press_hook;
static LRESULT CALLBACK on_thread_message(int code, WPARAM removed, LPARAM lp) {
  const MSG *m = (const MSG *)lp;
  if (code == HC_ACTION && removed == PM_REMOVE && m->message == WM_NCLBUTTONDOWN && m->wParam == HTCAPTION) {
    POINT p = m->pt;
    ScreenToClient(m->hwnd, &p);
    PostMessageW(m->hwnd, WM_MOUSEMOVE, 0, MAKELPARAM(p.x, p.y));
  }
  return CallNextHookEx(NULL, code, removed, lp);
}
static int task_window_open(void) {
  press_hook = SetWindowsHookExW(WH_GETMESSAGE, on_thread_message, NULL, GetCurrentThreadId());
  WNDCLASSW c = {.lpfnWndProc = on_task_message, .hInstance = GetModuleHandleW(NULL), .lpszClassName = L"frankenmux-tasks"};
  RegisterClassW(&c); // fails harmlessly when a second session registers it again
  task_window = CreateWindowExW(0, c.lpszClassName, L"", 0, 0, 0, 0, 0, HWND_MESSAGE, NULL, c.hInstance, NULL);
  return task_window != NULL;
}
static void task_window_close(void) {
  HWND w = atomic_exchange(&task_window, NULL);
  if (w) DestroyWindow(w);
  if (press_hook) UnhookWindowsHookEx(press_hook);
  press_hook = NULL;
}
// The window has no border, but Windows only snaps and maximizes one with the styles
// of a border. So it gets those, and all of it is content: nothing of them shows. A
// narrow band inside each edge resizes; the corners reach further.
static WNDPROC glfw_proc;
static LRESULT CALLBACK on_window_message(HWND w, UINT msg, WPARAM wp, LPARAM lp) {
  if (msg == WM_NCCALCSIZE) return 0;
  if (msg == WM_NCHITTEST && !IsZoomed(w) && !glfwGetWindowMonitor(window)) {
    RECT r;
    float scale = 1;
    GetWindowRect(w, &r);
    glfwGetWindowContentScale(window, &scale, NULL);
    int x = (short)LOWORD(lp), y = (short)HIWORD(lp), edge = (int)(10 * scale), corner = (int)(24 * scale);
    int left = x - r.left, right = r.right - 1 - x, top = y - r.top, bottom = r.bottom - 1 - y;
    if (left < edge || right < edge || top < edge || bottom < edge) {
      if (top < corner && left < corner) return HTTOPLEFT;
      if (top < corner && right < corner) return HTTOPRIGHT;
      if (bottom < corner && left < corner) return HTBOTTOMLEFT;
      if (bottom < corner && right < corner) return HTBOTTOMRIGHT;
      if (!taken_at(left, top)) return left < edge ? HTLEFT : right < edge ? HTRIGHT : top < edge ? HTTOP : HTBOTTOM;
    }
  }
  return CallWindowProcW(glfw_proc, w, msg, wp, lp);
}
static void borderless(void) {
  HWND w = glfwGetWin32Window(window);
  glfw_proc = (WNDPROC)SetWindowLongPtrW(w, GWLP_WNDPROC, (LONG_PTR)on_window_message);
  SetWindowLongPtrW(w, GWL_STYLE, GetWindowLongPtrW(w, GWL_STYLE) | WS_THICKFRAME | WS_MAXIMIZEBOX);
  SetWindowPos(w, NULL, 0, 0, 0, 0, SWP_FRAMECHANGED | SWP_NOMOVE | SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE);
  // Windows 11 would round the corners off the picture and draw a line around it.
  // Numbers, as older headers lack the names; Windows 10 refuses both, which is fine.
  DWORD square = 1, no_line = 0xFFFFFFFE; // DWMWCP_DONOTROUND, DWMWA_COLOR_NONE
  DwmSetWindowAttribute(w, 33, &square, sizeof(square)); // DWMWA_WINDOW_CORNER_PREFERENCE
  DwmSetWindowAttribute(w, 34, &no_line, sizeof(no_line)); // DWMWA_BORDER_COLOR
}
void wake_main(void) {
  HWND w = task_window;
  if (w) PostMessageW(w, WM_APP, 0, 0);
}
#else
void wake_main(void) {}
#endif
static void size_when_restored(void);
// The loupe stands for the pointer, which would cover its middle. At an edge that resizes
// the window the pointer says so.
static int cursor_hidden;
static void loupe_cursor(void) {
  int hide = loupe_shown;
#ifdef __linux__
  hide = hide && !edge_shown;
#endif
  if (hide == cursor_hidden) return;
  cursor_hidden = hide;
  glfwSetInputMode(window, GLFW_CURSOR, hide ? GLFW_CURSOR_HIDDEN : GLFW_CURSOR_NORMAL);
}
// pump_events dispatches window events. It is the only call that may enter
// Windows' move/size loop, so on Windows only the idle window thread makes it.
void pump_events(void) {
  profile_dispatch();
#ifdef FRANKENMUX_IMGUI
  overlay_main_pump();
#endif
  glfwPollEvents();
  loupe_cursor();
  size_when_restored();
  if (glfwWindowShouldClose(window) && forward_hold.down) forward_pause();
}
// poll_events is the playback loop's poll, which it waits for. On Windows it only
// reads what Main's own 1 ms pump has already dispatched.
int poll_events(void) {
#ifndef _WIN32
  pump_events();
#endif
  return glfwWindowShouldClose(window);
}

void dispatch_report(void) {
 printf("profile event_polls=%lu dispatch_gap_max_ms=%.3f dispatch_gaps_over16ms=%lu\n",profile_polls,profile_poll_max*1000,profile_poll_over16);
 profile_poll_last=profile_poll_max=0; profile_polls=profile_poll_over16=0;
 fflush(stdout);
}
static int saved_x, saved_y, saved_w, saved_h, saved_maximized;
static unsigned compile(unsigned type, const char *src) {
  unsigned s = glCreateShader(type);
  glShaderSource(s, 1, &src, 0);
  glCompileShader(s);
  int ok;
  glGetShaderiv(s, GL_COMPILE_STATUS, &ok);
  if (!ok) {
    char log[4096]; glGetShaderInfoLog(s,sizeof(log),NULL,log);
    fprintf(stderr,"shader compile: %s\n",log);
    glDeleteShader(s);
    return 0;
  }
  return s;
}
static void glfw_error(int code, const char *description) {
 fprintf(stderr,"GLFW error %d: %s\n",code,description);
}
extern void refresh_frame(void);
#include "refresh_policy.h"
static refresh_policy refresh_state;
static void on_refresh(GLFWwindow *w) {
 (void)w;
 // Main only marks dirty. The independent renderer composites the latest
 // geometry, including while Win32 remains inside modal dispatch.
 atomic_store(&redraw, 1);
}
static void on_size(GLFWwindow *w, int width, int height) {
 set_geometry(width, height);
 if (perf_enabled && !profile_resize_at) profile_resize_at = glfwGetTime();
#ifdef FRANKENMUX_IMGUI
 frankenmuxOverlayGeometry(1);
#endif
 on_refresh(w);
}
void enable_refresh(void) {
 refresh_state = (refresh_policy){0};
 glfwSetWindowRefreshCallback(window,on_refresh);
 glfwSetFramebufferSizeCallback(window,on_size);
}
void resize_window(int w,int h) { glfwSetWindowSize(window,w,h); }
// Interval 1 waits for a vertical blank (WGL/GLX/EGL). Adaptive (-1) presents a
// late frame immediately, tearing instead of waiting a whole refresh, but exists
// only where the swap-control-tear extension does (WGL/GLX): elsewhere it is
// interval 1. Note GLFW's WGL backend already waits in DwmFlush with DWM active.
// Auto: interval 1 on Windows, where windowed OpenGL tears; 0 elsewhere. Wayland
// compositors present each committed buffer atomically, so a client cannot tear,
// and interval 1 there only parks the render owner (measured: ~20 ms per swap on
// NVIDIA EGL Wayland and under XWayland, see docs/vsync.md).
static void apply_vsync(void) {
  int interval = 0;
  if (vsync_mode == vsync_auto)
#ifdef _WIN32
    interval = 1;
#else
    interval = 0;
#endif
  else if (vsync_mode == vsync_on) interval = 1;
  else if (vsync_mode == vsync_adaptive)
    interval = glfwExtensionSupported("WGL_EXT_swap_control_tear") ||
               glfwExtensionSupported("GLX_EXT_swap_control_tear") ? -1 : 1;
  glfwSwapInterval(interval);
  vsync_interval = interval;
  fprintf(stderr, "vsync: mode=%s source=%s swap_interval=%d\n", vsync_name[vsync_mode], vsync_source_name[vsync_source], interval);
}
static int on_wayland(void) {
#if GLFW_VERSION_MAJOR == 3 && GLFW_VERSION_MINOR >= 4
  return glfwGetPlatform() == GLFW_PLATFORM_WAYLAND;
#else
  return 0;
#endif
}
// Wayland does not tell a program how much of the display panels leave free. It does
// size a maximized window, though, before that window is first drawn: ask with one
// that never is, so nothing shows. Framebuffer pixels.
static int wayland_room_w, wayland_room_h;
static void ask_wayland_room(void) {
  wayland_room_w = wayland_room_h = 0;
  glfwDefaultWindowHints();
  glfwWindowHint(GLFW_CLIENT_API, GLFW_NO_API);
  glfwWindowHint(GLFW_MAXIMIZED, GLFW_TRUE);
  glfwWindowHint(GLFW_DECORATED, GLFW_FALSE);
  glfwWindowHint(GLFW_FOCUSED, GLFW_FALSE);
  GLFWwindow *w = glfwCreateWindow(640, 360, "frankenmux", NULL, NULL);
  glfwDefaultWindowHints();
  if (!w) return;
  for (double end = glfwGetTime() + .25; glfwGetTime() < end; glfwWaitEventsTimeout(.01)) {
    int cw, ch;
    float scale;
    glfwGetWindowSize(w, &cw, &ch);
    glfwGetWindowContentScale(w, &scale, NULL);
    if (!glfwGetWindowAttrib(w, GLFW_MAXIMIZED) || (cw == 640 && ch == 360)) continue;
    wayland_room_w = (int)(cw * scale);
    wayland_room_h = (int)(ch * scale);
    break;
  }
  glfwDestroyWindow(w);
}
// The display that shows most of the window. Wayland does not say; there it is the
// first one. For full screen our GLFW then lets the desktop choose (drag.patch).
static GLFWmonitor *window_monitor(void) {
  GLFWmonitor *best = glfwGetPrimaryMonitor();
  if (on_wayland()) return best;
  int n, x, y, w, h, most = 0;
  GLFWmonitor **all = glfwGetMonitors(&n);
  glfwGetWindowPos(window, &x, &y);
  glfwGetWindowSize(window, &w, &h);
  for (int i = 0; i < n; i++) {
    int mx, my;
    const GLFWvidmode *m = glfwGetVideoMode(all[i]);
    glfwGetMonitorPos(all[i], &mx, &my);
    if (!m) continue;
    int right = x+w < mx+m->width ? x+w : mx+m->width, bottom = y+h < my+m->height ? y+h : my+m->height;
    int cw = right - (x > mx ? x : mx), ch = bottom - (y > my ? y : my);
    if (cw > 0 && ch > 0 && cw * ch > most) { most = cw * ch; best = all[i]; }
  }
  return best;
}
// window_room is the usable part of the display, in framebuffer pixels.
void window_room(int *w, int *h) {
  if (on_wayland() && wayland_room_w) { *w = wayland_room_w; *h = wayland_room_h; return; }
  int x, y;
  glfwGetMonitorWorkarea(window_monitor(), &x, &y, w, h);
}
static int restored_w, restored_h; // size to take once Wayland has un-maximized the window
// size_window gives the content w x h framebuffer pixels and keeps all of the window
// in the usable area, centered there or near where it was. Not for a full screen.
void size_window(int w, int h, int center) {
  if (glfwGetWindowMonitor(window)) return;
  int maximized = glfwGetWindowAttrib(window, GLFW_MAXIMIZED);
  if (maximized) glfwRestoreWindow(window);
  if (on_wayland()) {
    if (maximized) { restored_w = w; restored_h = h; return; }
    // Its window sizes are before display scaling, and only it places windows.
    float scale = 1;
    glfwGetWindowContentScale(window, &scale, NULL);
    int uw = (int)(w / scale), uh = (int)(h / scale);
    glfwSetWindowSize(window, uw * scale < w - .01 ? uw + 1 : uw, uh * scale < h - .01 ? uh + 1 : uh);
    return;
  }
  int ax, ay, aw, ah, x, y;
  glfwGetMonitorWorkarea(window_monitor(), &ax, &ay, &aw, &ah);
  glfwGetWindowPos(window, &x, &y);
  int maxx = ax + aw - w, maxy = ay + ah - h;
  if (center) { x = (ax + maxx) / 2; y = (ay + maxy) / 2; }
  if (x > maxx) x = maxx;
  if (x < ax) x = ax;
  if (y > maxy) y = maxy;
  if (y < ay) y = ay;
  glfwSetWindowMonitor(window, NULL, x, y, w, h, 0); // position and size in one step
}
static void size_when_restored(void) {
  if (!restored_w || glfwGetWindowAttrib(window, GLFW_MAXIMIZED)) return;
  int w = restored_w;
  restored_w = 0;
  size_window(w, restored_h, 0);
}
void show_window(void) { if (!glfwGetWindowAttrib(window, GLFW_VISIBLE)) glfwShowWindow(window); }
// window_open with w = 0 is for a window that size_window and show_window follow.
int window_open(int w, int h, int visible) {
  if (!on_startup_thread()) return -4;
  redraw = 1;
  single = 0;
  perf_enabled = 0;
 glfwSetErrorCallback(glfw_error);
#if defined(__linux__) && defined(GLFW_WAYLAND_LIBDECOR)
  // The window has no border, so nothing needs libdecor. Its synchronous commits
  // block dispatch during resize on some Wayland desktops, even with paused video
  // (see issue6-resize-followup), so it stays out.
  // GLFW before 3.4 has no libdecor integration or corresponding init hint.
  glfwInitHint(GLFW_WAYLAND_LIBDECOR, GLFW_WAYLAND_DISABLE_LIBDECOR);
#endif
#ifdef FRANKENMUX_IMGUI_SPIKE
  {
    const char *p = getenv("FRANKENMUX_IMGUI_PLATFORM");
    if (p && !strcmp(p, "x11")) glfwInitHint(GLFW_PLATFORM, GLFW_PLATFORM_X11);
    else if (p && !strcmp(p, "wayland")) glfwInitHint(GLFW_PLATFORM, GLFW_PLATFORM_WAYLAND);
  }
#endif
  if (!glfwInit())
    return -1;
  restored_w = 0;
  if (visible && !measuring && on_wayland()) ask_wayland_room();
  if (!w) {
    w = 1280; h = 720;
    // Not at a place and size it is about to leave. On Wayland it only appears with
    // its first picture anyway.
    if (!on_wayland()) visible = 0;
  }
  // The desktop finds the name and icon of the program by these, in the menu entry of the
  // same name (packaging/frankenmux.desktop). Without them GNOME took it for another one.
#ifdef GLFW_WAYLAND_APP_ID
  glfwWindowHintString(GLFW_WAYLAND_APP_ID, "frankenmux");
#endif
  glfwWindowHintString(GLFW_X11_CLASS_NAME, "frankenmux");
  glfwWindowHintString(GLFW_X11_INSTANCE_NAME, "frankenmux");
  glfwWindowHint(GLFW_CONTEXT_VERSION_MAJOR, 3);
  glfwWindowHint(GLFW_CONTEXT_VERSION_MINOR, 3);
  glfwWindowHint(GLFW_OPENGL_PROFILE, GLFW_OPENGL_CORE_PROFILE);
  // A hidden Wayland window still needs a valid initial xdg configure.
  // Keep its surface modest; source-sized FBOs are independent.
  glfwWindowHint(GLFW_VISIBLE, visible);
  glfwWindowHint(GLFW_RESIZABLE, GLFW_TRUE);
  glfwWindowHint(GLFW_DECORATED, GLFW_FALSE); // As in mpv: only the picture and the controls.
  canvas_w = w; canvas_h = h;
  window = glfwCreateWindow(w, h, "frankenmux", 0, 0);
  if (!window) {
    glfwTerminate();
    return -2;
  }
  key_head = key_tail = held_key = held_code = 0;
  forward_hold=(hold_intent){0};forward_head=forward_tail=forward_overflow=forward_error=0;forward_dispatched=0;
  glfwSetWindowFocusCallback(window,on_focus);
  redraw = 1;
  composed_ids[0] = composed_ids[1] = -1;
  readback_period = 1; readback_tick = 0;
  glfwSetKeyCallback(window, on_key);
  glfwSetDropCallback(window, on_drop);
  glfwSetWindowCloseCallback(window, on_close);
  quit_asks = 0;
  loupe_open = loupe_shown = loupe_moved = mods_down = cursor_hidden = 0;
  mouse_x = mouse_y = -1; film_pressed = 0;
  split_start();
#ifdef __linux__
  edge_shown = 0;
  memset(edge_cursors, 0, sizeof(edge_cursors)); // glfwTerminate has destroyed them.
#endif
#ifndef FRANKENMUX_IMGUI
  glfwSetCursorPosCallback(window, on_cursor);
  glfwSetMouseButtonCallback(window, on_button);
#endif
  glfwGetFramebufferSize(window, &w, &h);
  set_geometry(w, h);
  // Below the film, or at its right on a very wide display. It stays there when the window changes.
  int room_w = 0, room_h = 0;
  window_room(&room_w, &room_h);
  usual_side = room_w > 2.1 * room_h ? place_right : place_bottom;
  status_text[0] = picture_text[0] = 0; strip_height = row_on = over_height = 0;
  glfwMakeContextCurrent(window);
  fprintf(stderr, "GL renderer: %s\n", glGetString(GL_RENDERER));
  apply_vsync();
  unsigned v =
      compile(GL_VERTEX_SHADER, "#version 330\nvoid main(){vec2 "
                                "p=vec2((gl_VertexID<<1)&2,gl_VertexID&2);gl_"
                                "Position=vec4(p*2.-1.,0,1);}");
  unsigned f =
      compile(GL_FRAGMENT_SHADER,
              "#version 330\nuniform sampler2D a,b;uniform float wipe,mark,mark_wide;uniform "
              "vec2 size,origin,view;out vec4 color;void main(){ivec2 "
              "p=clamp(ivec2((gl_FragCoord.xy-origin)/view*size),ivec2(0),ivec2(size)-1);p.y=int(size.y)-1-p.y;color=p.x<int("
              "size.x*wipe)?texelFetch(a,p,0):texelFetch(b,p,0);"
              "if(abs(gl_FragCoord.x-origin.x-view.x*wipe)<mark_wide/2.)color=mix(color,vec4(1),mark);}");
  program = glCreateProgram();
  glAttachShader(program, v);
  glAttachShader(program, f);
  glLinkProgram(program);
  glDeleteShader(v);
  glDeleteShader(f);
  int ok;
  glGetProgramiv(program, GL_LINK_STATUS, &ok);
  if (!ok) {
    char log[4096]; glGetProgramInfoLog(program,sizeof(log),NULL,log);
    fprintf(stderr,"shader link: %s\n",log);
    glDeleteProgram(program); program = 0;
    glfwDestroyWindow(window); window = NULL;
    glfwTerminate(); return -3;
  }
  uniform_a = glGetUniformLocation(program, "a");
  uniform_b = glGetUniformLocation(program, "b");
  uniform_wipe = glGetUniformLocation(program, "wipe");
  uniform_mark = glGetUniformLocation(program, "mark");
  uniform_mark_wide = glGetUniformLocation(program, "mark_wide");
  uniform_size = glGetUniformLocation(program, "size");
  uniform_origin = glGetUniformLocation(program, "origin");
  uniform_view = glGetUniformLocation(program, "view");
  glGenVertexArrays(1, &vao);
  for (int i=0; i<32; i++) { queries[i]=(gpu_query){0}; glGenQueries(1,&queries[i].id); }
#ifdef FRANKENMUX_IMGUI
  overlay_main_open(window);
#endif
#ifdef _WIN32
  borderless();
  if (!task_window_open()) fprintf(stderr, "task window creation failed: video will pause while a window is dragged\n");
#endif
  return 0;
}
static unsigned loupe_tex, loupe_fbo[2], film_tex[2];
static int loupe_size;
// Whose pictures film_tex are, and which.
static mpv_render_context *film_render[2];
static unsigned long film_revision[2];
// The picture of one side in the size that its file has (issue 207), for the loupe while
// the film is paused. Render owner only. want is what the loupe asks for; tex[0] is rendered in, and tex[1] is of the picture in the window.
static struct {
  mpv_render_context *want, *of[2];
  int want_w, want_h, w, h;
  unsigned tex[2], fbo;
  unsigned long revision[2];
} raw;
static void raw_forget(panel *p) {
  if (raw.want == p->render) raw.want = NULL;
  for (int i = 0; i < 2; i++) if (raw.of[i] == p->render) raw.of[i] = NULL;
}
static int raw_wanted(const panel *p) { return raw.want && raw.want == p->render; }
void context_attach(void) { glfwMakeContextCurrent(window); }
void context_detach(void) { glfwMakeContextCurrent(NULL); }
void graphics_close(void) {
#ifdef FRANKENMUX_IMGUI
  frankenmuxOverlayShutdown();
#endif
  for (int i=0; i<32; i++) glDeleteQueries(1,&queries[i].id);
  glDeleteVertexArrays(1, &vao);
  glDeleteTextures(1, &loupe_tex);
  glDeleteFramebuffers(2, loupe_fbo);
  loupe_tex = loupe_fbo[0] = loupe_fbo[1] = loupe_size = 0;
  glDeleteTextures(2, raw.tex);
  glDeleteFramebuffers(1, &raw.fbo);
  memset(&raw, 0, sizeof raw);
  glDeleteProgram(program);
}
void window_close(void) {
#ifdef _WIN32
  task_window_close();
#endif
#ifdef FRANKENMUX_IMGUI
  overlay_main_close();
#endif
  glfwDestroyWindow(window); window = NULL;
  glfwTerminate();
}
int input(void) {
  if (poll_events()) return GLFW_KEY_Q;
  int result = 0;
  result=forward_dequeue();if (!result) result=dequeue_key();
  if (measuring && result) fprintf(stderr, "key_dequeue encoded=%d queue=%d/%d\n", result, key_head, key_tail);
  return result;
}
float split(void) { return wipe; }
int split_held(void) { return split_hold; }
void title(const char *s) { glfwSetWindowTitle(window, s); }
// While the panel has a window of its own, a film in full screen stays when that takes the
// focus: GLFW would minimize it. GLFW also puts it above all windows on Windows. That goes too,
// or Alt+Tab would bring other programs up behind the film. The panel's window belongs to this
// one (imgui_popout.c), so Windows gives it the same place, in front of the film.
// Without the panel's window all is as GLFW does it.
static int panel_out;
static void stack_film(void) {
#ifdef _WIN32
  if (!glfwGetWindowMonitor(window)) return;
  SetWindowPos(glfwGetWin32Window(window), panel_out ? HWND_NOTOPMOST : HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE);
#endif
}
void film_with_panel(int out) {
  panel_out = out;
  glfwSetWindowAttrib(window, GLFW_AUTO_ICONIFY, !out);
  stack_film();
}
void fullscreen(void) {
  if (glfwGetWindowMonitor(window)) {
    glfwSetWindowMonitor(window, NULL, saved_x, saved_y, saved_w, saved_h, 0);
    if (saved_maximized) glfwMaximizeWindow(window);
  } else {
    saved_x = saved_y = 0;
#if GLFW_VERSION_MAJOR == 3 && GLFW_VERSION_MINOR >= 4
    if (glfwGetPlatform() != GLFW_PLATFORM_WAYLAND)
#endif
      glfwGetWindowPos(window, &saved_x, &saved_y);
    glfwGetWindowSize(window, &saved_w, &saved_h);
    saved_maximized = glfwGetWindowAttrib(window, GLFW_MAXIMIZED);
    GLFWmonitor *monitor = window_monitor();
    const GLFWvidmode *mode = glfwGetVideoMode(monitor);
    restored_w = 0;
    glfwSetWindowMonitor(window, monitor, 0, 0, mode->width, mode->height, mode->refreshRate);
    stack_film();
  }
#ifdef _WIN32
  // The size has changed by now and on_size has seen it, unless it stayed the same.
  // Elsewhere the desktop does it later and on_size follows; until then the window is
  // drawn as it was.
  int w, h;
  glfwGetFramebufferSize(window, &w, &h);
  set_geometry(w, h);
#endif
}
void dump_options(mpv_handle *mpv, int core) {
  mpv_node names;
  if (mpv_get_property(mpv, "options", MPV_FORMAT_NODE, &names) < 0) return;
  printf("effective mpv options core=%d\n", core);
  if (names.format == MPV_FORMAT_NODE_ARRAY) {
    for (int i=0; i<names.u.list->num; i++) {
      const char *name = names.u.list->values[i].u.string;
      char key[512]; snprintf(key, sizeof(key), "options/%s", name);
      char *value = NULL;
      int e = mpv_get_property(mpv, key, MPV_FORMAT_OSD_STRING, &value);
      printf("%s=%s\n", name, e < 0 ? mpv_error_string(e) : value);
      mpv_free(value);
    }
  }
  mpv_free_node_contents(&names);
  fflush(stdout);
}
const char *platform(void) {
#if GLFW_VERSION_MAJOR == 3 && GLFW_VERSION_MINOR >= 4
  return glfwGetPlatform() == GLFW_PLATFORM_WAYLAND ? "Wayland" : "X11/Win32";
#else
  return "GLFW platform unqueried";
#endif
}
const char *library_path(void) {
#ifndef _WIN32
  Dl_info info;
  if (dladdr((void *)mpv_client_api_version, &info))
    return info.dli_fname;
#else
  static char path[4096];
  HMODULE h;
  if (GetModuleHandleExA(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS |
                             GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                         (const char *)mpv_client_api_version, &h) &&
      GetModuleFileNameA(h, path, sizeof(path)))
    return path;
#endif
  return "unknown";
}
static void *resolve(void *ctx, const char *n) {
  (void)ctx;
  return (void *)glfwGetProcAddress(n);
}
int panel_open(panel *p, int w, int h) {
  canvas_w = w; canvas_h = h;
  p->w = w;
  p->h = h;
  glGenTextures(1, &p->tex);
  glBindTexture(GL_TEXTURE_2D, p->tex);
  glTexImage2D(GL_TEXTURE_2D, 0, GL_RGBA8, w, h, 0, GL_RGBA, GL_UNSIGNED_BYTE,
               0);
  glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
  glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
  glGenTextures(1, &p->front_tex);
  glBindTexture(GL_TEXTURE_2D, p->front_tex);
  glTexImage2D(GL_TEXTURE_2D, 0, GL_RGBA8, w, h, 0, GL_RGBA, GL_UNSIGNED_BYTE, 0);
  glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
  glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
  glGenFramebuffers(1, &p->fbo);
  glBindFramebuffer(GL_FRAMEBUFFER, p->fbo);
  glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D,
                         p->tex, 0);
  if (glCheckFramebufferStatus(GL_FRAMEBUFFER) != GL_FRAMEBUFFER_COMPLETE)
    return -1;
  mpv_opengl_init_params init = {.get_proc_address = resolve};
  mpv_render_param args[] = {
      {MPV_RENDER_PARAM_API_TYPE, MPV_RENDER_API_TYPE_OPENGL},
      {MPV_RENDER_PARAM_OPENGL_INIT_PARAMS, &init},
      {0}};
  return mpv_render_context_create(&p->render, p->mpv, args);
}
// panel_resize gives both of p's pictures another size. They are empty until p has
// drawn again, which it does at once, and the new picture is committed.
void panel_resize(panel *p, int w, int h) {
  canvas_w = p->w = w; canvas_h = p->h = h;
  const unsigned textures[] = {p->tex, p->front_tex};
  for (int i = 0; i < 2; i++) {
    glBindTexture(GL_TEXTURE_2D, textures[i]);
    glTexImage2D(GL_TEXTURE_2D, 0, GL_RGBA8, w, h, 0, GL_RGBA, GL_UNSIGNED_BYTE, 0);
  }
  p->pending = 1;
  raw_forget(p);
}
void panel_close(panel *p) {
  raw_forget(p);
  if (p->render)
    mpv_render_context_free(p->render);
  p->render = NULL;
  glDeleteFramebuffers(1, &p->fbo);
  glDeleteTextures(1, &p->tex);
  glDeleteTextures(1, &p->front_tex);
}
int panel_ready(panel *p) {
  p->pending |= !!(mpv_render_context_update(p->render) & MPV_RENDER_UPDATE_FRAME);
  if (!p->pending) return 0;
  return 1;
}
#ifdef _WIN32
// Render-owner thread only (panel_draw and defer_probe_take both run there).
static defer_probe deferral;
static int deferral_event;
#endif
int defer_probe_take(defer_probe_report *r) {
#ifdef _WIN32
  int ev = deferral_event;
  deferral_event = 0;
  r->hold = deferral.hold; r->late = deferral.late; r->beyond = deferral.beyond;
  r->skew = deferral.skew; r->total = deferral.total;
  r->first_ahead_ns = deferral.first_ahead_ns;
  return ev;
#else
  (void)r;
  return 0;
#endif
}
static double decoded; // How long the render of one side's picture takes, on average.
int panel_draw(panel *p) {
  if (!panel_ready(p)) return 0;
  mpv_render_frame_info info = {0};
  mpv_render_param query = {MPV_RENDER_PARAM_NEXT_FRAME_INFO, &info};
  mpv_render_context_get_info(p->render, query);
#ifdef _WIN32
  // One render owner services both panels and every control task. On Windows,
  // parking it in mpv's target-time wait (up to video-timing-offset per panel)
  // starved those tasks. Keep the update pending until the target is near; the
  // blocking render below then waits at most about one owner tick.
  // Only a playing core defers, outside controls (Go sets defer_paced per core,
  // see deferPaced): a frame still queued
  // when a pause/control/repair starts must render promptly, as before, or it
  // surfaces later as a new picture after that control has settled. Go's
  // settle also waits while `deferred` reports such a held frame.
  // libmpv 2.6 reports target_time on the mpv_get_time_ns clock (observed
  // despite the header's microsecond wording). defer_policy.h holds the
  // window arithmetic and its tests; values outside it take the unchanged
  // blocking path, and the first samples are reported (defer_probe_take).
  if (p->defer_paced && !p->unpaced &&
      (info.flags & MPV_RENDER_FRAME_INFO_PRESENT) && info.target_time > 0) {
    int64_t now = mpv_get_time_ns(p->mpv);
    int cls = defer_classify(info.target_time, now);
    int ev = defer_probe_record(&deferral, cls, info.target_time - now);
    if (ev > deferral_event) deferral_event = ev;
    if (cls == defer_hold) { p->deferred = 1; return 0; }
  }
  p->deferred = 0;
#endif
  p->new_frame = (info.flags & MPV_RENDER_FRAME_INFO_PRESENT) &&
    !(info.flags & (MPV_RENDER_FRAME_INFO_REDRAW | MPV_RENDER_FRAME_INFO_REPEAT));
  p->pending = 0;
  mpv_opengl_fbo f = {(int)p->fbo, p->w, p->h, 0};
  // A repair owns paused clocks; do not wait for an obsolete target time.
  int flip = 0, block = !p->unpaced;
  mpv_render_param a[] = {{MPV_RENDER_PARAM_OPENGL_FBO, &f},
                          {MPV_RENDER_PARAM_FLIP_Y, &flip},
                          {MPV_RENDER_PARAM_BLOCK_FOR_TARGET_TIME, &block},
                          {0}};
  double t = glfwGetTime();
  int e = mpv_render_context_render(p->render, a);
  if (e >= 0) p->revision++;
  p->drawn = glfwGetTime();
  decoded += (fmin(p->drawn - t, .05) - decoded) / 8;
  if (perf_enabled) {
    double elapsed=glfwGetTime()-t;
    profile_panel += elapsed;
    if (elapsed>profile_panel_max) profile_panel_max=elapsed;
    profile_renders++;
  }
  return e < 0 ? e : 1;
}
static int render_to(panel *p, unsigned fbo, int w, int h) {
  mpv_opengl_fbo f = {(int)fbo, w, h, 0};
  int flip = 0, block = 0;
  mpv_render_param a[] = {{MPV_RENDER_PARAM_OPENGL_FBO, &f},
                          {MPV_RENDER_PARAM_FLIP_Y, &flip},
                          {MPV_RENDER_PARAM_BLOCK_FOR_TARGET_TIME, &block},
                          {0}};
  return mpv_render_context_render(p->render, a);
}
// raw_render renders the picture that p has once more, in the size of its file, if the loupe wants that. mpv repeats
// the last picture then, but if another one has come it takes that, and nobody would know. So the caller must be sure
// that none can come: p is paused, and nothing is under way or can be asked of mpv during the call. What may be left
// from before the pause has come within raw_rest. mpv may still draw the same picture anew, for the subtitles; so the
// one of the canvas is rendered last and has whatever the other has taken.
static const double raw_rest = .25;
int raw_render(panel *p) {
  if (!raw_wanted(p) || (raw.of[0] == p->render && raw.revision[0] == p->revision && raw.w == raw.want_w && raw.h == raw.want_h)) return 0;
  if (glfwGetTime() - p->drawn < raw_rest || panel_ready(p)) return 0;
  if (!raw.fbo) {
    glGenTextures(2, raw.tex);
    glGenFramebuffers(1, &raw.fbo);
  }
  raw.of[0] = NULL;
  if (raw.w != raw.want_w || raw.h != raw.want_h) {
    raw.w = raw.want_w; raw.h = raw.want_h;
    raw.of[1] = NULL;
    for (int i = 0; i < 2; i++) {
      glBindTexture(GL_TEXTURE_2D, raw.tex[i]);
      glTexImage2D(GL_TEXTURE_2D, 0, GL_RGBA8, raw.w, raw.h, 0, GL_RGBA, GL_UNSIGNED_BYTE, 0);
      glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
      glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
    }
    glBindTexture(GL_TEXTURE_2D, 0);
    glBindFramebuffer(GL_FRAMEBUFFER, raw.fbo);
    glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, raw.tex[0], 0);
    glBindFramebuffer(GL_FRAMEBUFFER, 0);
  }
  int e = render_to(p, raw.fbo, raw.w, raw.h);
  if (e >= 0) e = render_to(p, p->fbo, p->w, p->h);
  if (e < 0) return e;
  raw.of[0] = p->render;
  raw.revision[0] = ++p->revision;
  return 0;
}
// Frame code layout, matching internal/testmedia (CodeCells, CodeBits and
// CodeHeight): one band of 40 cells, on/off guards, 18 bits, the 18 bits
// again, on/off guards. Each half carries a complete identity.
enum { code_bits = 18, code_cells = 2 * code_bits + 4, code_min_contrast = 3 * 16 };
static int code_height(int h) { int c = h / 64 / 16 * 16; return c < 16 ? 16 : c; }
void panel_read(panel *p, unsigned char *b) {
  glBindFramebuffer(GL_FRAMEBUFFER, p->fbo);
  // Only the code band center row is needed by DecodeFrameIndex. Retain the
  // full image coordinates/stride so the same decoder validates it.
  int y = code_height(p->h) / 2;
  glReadPixels(0, y, p->w, 1, GL_RGBA, GL_UNSIGNED_BYTE, b + y * p->w * 4);
  glBindFramebuffer(GL_FRAMEBUFFER, 0);
}
// Publish pixels only after the application validates the pair. Keeping a
// separate display texture also lets resize/expose redraw the last valid pair
// while either decoder progresses or a control/repair is in flight.
void panel_commit(panel *p) {
  if (p->front_revision == p->revision) return;
  double started=perf_enabled ? glfwGetTime() : 0;
  int q=gpu_begin(0);
  glBindFramebuffer(GL_FRAMEBUFFER, p->fbo);
  glBindTexture(GL_TEXTURE_2D, p->front_tex);
  glCopyTexSubImage2D(GL_TEXTURE_2D, 0, 0, 0, 0, 0, p->w, p->h);
  if (raw_wanted(p) && raw.of[0] == p->render && raw.revision[0] == p->revision) {
    glBindFramebuffer(GL_FRAMEBUFFER, raw.fbo);
    glBindTexture(GL_TEXTURE_2D, raw.tex[1]);
    glCopyTexSubImage2D(GL_TEXTURE_2D, 0, 0, 0, 0, 0, raw.w, raw.h);
    raw.of[1] = p->render;
    raw.revision[1] = p->revision;
  }
  glBindFramebuffer(GL_FRAMEBUFFER, 0);
  gpu_end(q);
  if (perf_enabled) { commit_count++; commit_bytes+=(unsigned long long)p->w*p->h*4; commit_submit+=glfwGetTime()-started; }
  p->front_revision = p->revision;
}
int loupe_raw(int side, int w, int h) {
  raw.want = w > 0 && h > 0 ? film_render[side] : NULL;
  raw.want_w = w; raw.want_h = h;
  return raw.want && raw.of[1] == raw.want && raw.revision[1] == film_revision[side] && raw.w == w && raw.h == h;
}
// The pixels are those that the split shows, in the size of the canvas and so as large as
// the larger file has them, and with own_x and own_y over them those of the side's own file. They are copied as they are.
unsigned loupe_fill(int side, int size, const int *x, const int *y, const int *own_x, const int *own_y) {
  if (!loupe_tex) {
    glGenTextures(1, &loupe_tex);
    glGenFramebuffers(2, loupe_fbo);
  }
  if (size != loupe_size) {
    glBindTexture(GL_TEXTURE_2D, loupe_tex);
    glTexImage2D(GL_TEXTURE_2D, 0, GL_RGBA8, size, size, 0, GL_RGBA, GL_UNSIGNED_BYTE, 0);
    glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
    glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
    glBindTexture(GL_TEXTURE_2D, 0);
    loupe_size = size;
  }
  glBindFramebuffer(GL_READ_FRAMEBUFFER, loupe_fbo[0]);
  glFramebufferTexture2D(GL_READ_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, film_tex[side], 0);
  glBindFramebuffer(GL_DRAW_FRAMEBUFFER, loupe_fbo[1]);
  glFramebufferTexture2D(GL_DRAW_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, loupe_tex, 0);
  glDisable(GL_SCISSOR_TEST);
  glClearColor(0, 0, 0, 1); // Outside of the picture.
  glClear(GL_COLOR_BUFFER_BIT);
  if (x[0] < x[1] && y[0] < y[1])
    glBlitFramebuffer(x[0], y[0], x[1], y[1], x[2], y[2], x[3], y[3], GL_COLOR_BUFFER_BIT, GL_NEAREST);
  if (own_x && own_x[0] < own_x[1] && own_y[0] < own_y[1]) {
    glFramebufferTexture2D(GL_READ_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, raw.tex[1], 0);
    glBlitFramebuffer(own_x[0], own_y[0], own_x[1], own_y[1], own_x[2], own_y[2], own_x[3], own_y[3], GL_COLOR_BUFFER_BIT, GL_NEAREST);
  }
  glColorMask(GL_FALSE, GL_FALSE, GL_FALSE, GL_TRUE); // Nothing shines through.
  glClear(GL_COLOR_BUFFER_BIT);
  // Attached, the film's texture would outlive the title.
  glFramebufferTexture2D(GL_READ_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, 0, 0);
  glColorMask(GL_TRUE, GL_TRUE, GL_TRUE, GL_TRUE);
  glBindFramebuffer(GL_FRAMEBUFFER, 0);
  return loupe_tex;
}
// still_texture puts a small picture into the texture tex, or into a new one if that is 0.
unsigned still_texture(unsigned tex, int w, int h, const unsigned char *rgba) {
  if (!tex) glGenTextures(1, &tex);
  glBindTexture(GL_TEXTURE_2D, tex);
  glPixelStorei(GL_UNPACK_ALIGNMENT, 4);
  glTexImage2D(GL_TEXTURE_2D, 0, GL_RGBA8, w, h, 0, GL_RGBA, GL_UNSIGNED_BYTE, rgba);
  glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_LINEAR);
  glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_LINEAR);
  glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_WRAP_S, GL_CLAMP_TO_EDGE);
  glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_WRAP_T, GL_CLAMP_TO_EDGE);
  glBindTexture(GL_TEXTURE_2D, 0);
  return tex;
}
void canvas_size(int *w, int *h) { *w = canvas_w; *h = canvas_h; }
void frame_read(unsigned char *rgba, int w, int h) { glReadPixels(0, 0, w, h, GL_RGBA, GL_UNSIGNED_BYTE, rgba); }
int composed_identity(int i) { return composed_ids[i]; }
void composite(panel *a, panel *b) {
  int w, h;
  const unsigned long long g = geometry;
  w = geometry_w(g); h = geometry_h(g);
  if (w <= 0 || h <= 0) return;
  static unsigned long long last_g;
  static unsigned long last_a, last_b;
  static float last_wipe, last_line;
  static double last_drawn, last_picture, cost; // cost is how long a frame takes, on average.
  const double now = glfwGetTime();
  const int picture = a->front_revision != last_a || b->front_revision != last_b;
  // between is the time from picture to picture, on average, and mouse_cost what a frame for the
  // mouse alone takes: the longest one, forgotten slowly. The wait for the display is most of it.
  static double between, mouse_cost;
  const int plays = now - last_picture < .1;
  if (picture) {
    if (plays) between += (now - last_picture - between) / 8;
    mouse_cost *= .99;
    last_picture = now;
  }
  // While the film plays, what the mouse moves gets at most a third of the time: on a
  // slow GPU a frame for every move would take the time that the pictures need.
  const double pace = plays ? 3 * cost : 0;
  // And it gets none that would not be done when the next picture is due to be rendered: it
  // would hold that up. The split and the loupe then follow the mouse with the pictures.
  const int room = !plays || now + mouse_cost < last_picture + between - 2 * decoded;
  // The line fades at 60 steps a second at most.
  const float line = split_line();
  if (line != last_line && now - last_drawn >= fmax(1.0 / 60, pace)) redraw = 1;
#ifdef FRANKENMUX_IMGUI
  // The overlay asks for frames while it is active or has input, capped near 60 Hz so
  // neither a busy UI nor a moving mouse can spin the owner.
  // The film of a build that runs has 24 a second, so that it takes little from the build.
  if ((overlay_frames || overlay_input) && glfwGetTime() - overlay_last >= (overlay_frames == 2 && !overlay_input ? 1.0 / 24 : 1.0 / 60)) redraw = 1;
#endif
  // Retain the front buffer until video, split, geometry or an expose changes.
  if (!redraw && g == last_g && !picture && ((wipe == last_wipe && !loupe_moved) || now - last_drawn < pace || !room)) return;
  const int for_mouse = !redraw && g == last_g && !picture;
  redraw = loupe_moved = 0;
  film_tex[0] = a->front_tex; film_tex[1] = b->front_tex;
  film_render[0] = a->render; film_render[1] = b->render;
  film_revision[0] = a->front_revision; film_revision[1] = b->front_revision;
  last_a = a->front_revision;
  last_b = b->front_revision;
  last_wipe = wipe;
  last_line = line;
  last_drawn = now;
  if (g != last_g) {
    fprintf(stderr,"framebuffer=%dx%d canvas=%dx%d\n",w,h,a->w,a->h);
    last_g = g;
  }
  double started = perf_enabled ? glfwGetTime() : 0;
  const rect r = picture_rect(g);
  const int x = r.x, y = r.y, vw = r.w, vh = r.h;
  int q=gpu_begin(1);
  glBindFramebuffer(GL_FRAMEBUFFER, 0);
  // libmpv already encodes the display values stored in our RGBA8 textures.
  // Composite those values verbatim; an sRGB framebuffer conversion would
  // encode them a second time. Establish this state on every composite.
  glDisable(GL_FRAMEBUFFER_SRGB);
  glDisable(GL_SCISSOR_TEST);
  glDisable(GL_BLEND);
  glDisable(GL_DEPTH_TEST);
  glViewport(0, 0, w, h);
  glClearColor(0,0,0,1);
  glClear(GL_COLOR_BUFFER_BIT);
  glViewport(x, y, vw, vh);
  glUseProgram(program);
  glActiveTexture(GL_TEXTURE0);
  glBindTexture(GL_TEXTURE_2D, a->front_tex);
  glActiveTexture(GL_TEXTURE1);
  glBindTexture(GL_TEXTURE_2D, b->front_tex);
  glUniform1i(uniform_a, 0);
  glUniform1i(uniform_b, 1);
  glUniform1f(uniform_wipe, single ? 1 : last_wipe);
  glUniform1f(uniform_mark, line);
  glUniform1f(uniform_mark_wide, floorf(1.5f * ui_scale + .5f)); // 2 pixels, more on a scaled display.
  glUniform2f(uniform_size, a->w, a->h);
  glUniform2f(uniform_origin, x, y);
  glUniform2f(uniform_view, vw, vh);
  glBindVertexArray(vao);
  glDrawArrays(GL_TRIANGLES, 0, 3);
  glUseProgram(0);
  glActiveTexture(GL_TEXTURE0);
  gpu_end(q);
  if (perf_enabled) profile_draw += glfwGetTime() - started;
  if (measuring && (readback_period <= 1 || ++readback_tick % readback_period == 0)) {
    readback_seq++;
    // Read the actual composed backbuffer, before submitting it. Each half of
    // the fixture's code band carries the complete identity, thresholded
    // halfway between that half's own guards (grey, limited range, PQ alike).
    // This verifies shader input selection as well as publication bookkeeping.
    int sy = code_height(a->h) / 2, cw = a->w / code_cells;
    for (int side = 0; side < 2; side++) {
      int level[code_cells / 2];
      for (int cell = 0; cell < code_cells / 2; cell++) {
        int sx = (side * code_cells / 2 + cell) * cw + cw / 2;
        unsigned char rgba[4];
        glReadPixels(x + (int)((double)sx * vw / a->w),
                     y + (int)((double)(a->h - 1 - sy) * vh / a->h),
                     1, 1, GL_RGBA, GL_UNSIGNED_BYTE, rgba);
        level[cell] = rgba[0] + rgba[1] + rgba[2];
      }
      // Left half: guards, then bits. Right half: bits, then guards.
      int on = side ? level[code_bits] : level[0];
      int off = side ? level[code_bits + 1] : level[1];
      int first = side ? 0 : 2, id = 0;
      int valid = wipe == 0.5f && on - off >= code_min_contrast;
      for (int n = 0; n < code_bits; n++)
        id |= (level[first + n] > (on + off) / 2) << n;
      composed_ids[side] = valid ? id : -1;
    }
  }
  if (status_text[0] && !geometry_full(g)) draw_text(status_text, 8, 6 + 18 * (status_lines() - 1), 2, w);
#ifdef FRANKENMUX_IMGUI
  {
    double overlay_start = perf_enabled ? glfwGetTime() : 0;
    overlay_last = glfwGetTime();
    overlay_input = 0;
    layout l = layout_of(g);
    l.film = (rect){r.x, h - r.y - r.h, r.w, r.h};
    frankenmuxOverlayFrame(&l);
#ifdef FRANKENMUX_IMGUI_SPIKE
    glfwMakeContextCurrent(window);
#endif
    if (perf_enabled) { double d = glfwGetTime() - overlay_start; profile_panel_overlay += d; if (d > profile_panel_overlay_max) profile_panel_overlay_max = d; profile_overlays++; }
  }
#endif
  if (picture_text[0]) draw_picture_text(r, w); // Over what the layer shows there.
  // Drawn for a size the window no longer has: do not show it, draw again.
  if (geometry != g) { redraw = 1; return; }
  double swap_start = perf_enabled ? glfwGetTime() : 0;
  glfwSwapBuffers(window);
  if (perf_enabled) {
    double elapsed = glfwGetTime() - swap_start;
    profile_swap += elapsed;
    if (elapsed > profile_swap_max) profile_swap_max = elapsed;
    swap_stats_add(&swap, elapsed);
    profile_presents++;
    if (profile_resize_at) {
      double latency = glfwGetTime() - profile_resize_at;
      if (latency > profile_resize_max) profile_resize_max = latency;
      profile_resizes++;
      profile_resize_at = 0;
    }
  }
  // GPU results are reported later, never synchronously returned.
  const double took = fmin(glfwGetTime() - now, .05);
  cost += (took - cost) / 8; // One slow frame does not count for much.
  if (for_mouse) mouse_cost = fmax(mouse_cost, took);
}
#include <time.h>
#ifndef _WIN32
#include <sys/resource.h>
#endif
double process_cpu(void) {
#ifdef _WIN32
  FILETIME created, exited, kernel, user;
  if (GetProcessTimes(GetCurrentProcess(), &created, &exited, &kernel, &user)) {
    ULARGE_INTEGER k, u;
    k.LowPart = kernel.dwLowDateTime; k.HighPart = kernel.dwHighDateTime;
    u.LowPart = user.dwLowDateTime; u.HighPart = user.dwHighDateTime;
    return (k.QuadPart + u.QuadPart) / 1e7;
  }
  return -1;
#else
  return (double)clock() / CLOCKS_PER_SEC;
#endif
}
long peak_memory_kib(void) {
#ifdef _WIN32
  PROCESS_MEMORY_COUNTERS counters;
  if (GetProcessMemoryInfo(GetCurrentProcess(), &counters, sizeof(counters)))
    return (long)(counters.PeakWorkingSetSize / 1024);
#endif
#ifndef _WIN32
  struct rusage r;
  if (!getrusage(RUSAGE_SELF, &r))
    return r.ru_maxrss;
#endif
  return -1;
}
#ifdef FRANKENMUX_IMGUI_SPIKE
// Spike evidence: dump the back buffer (video, status strip and overlay, before the
// swap) as a binary PPM. Rows are flipped to top-down order.
int overlay_screenshot(const char *path, int w, int h) {
  unsigned char *px = malloc((size_t)w * h * 3);
  if (!px) return -1;
  // Leave the pack alignment and read buffer as found: the readback must not change
  // what the normal path does next.
  GLint pack = 4, readbuf = GL_BACK;
  glGetIntegerv(GL_PACK_ALIGNMENT, &pack);
  glGetIntegerv(GL_READ_BUFFER, &readbuf);
  glPixelStorei(GL_PACK_ALIGNMENT, 1);
  glReadBuffer(GL_BACK);
  glReadPixels(0, 0, w, h, GL_RGB, GL_UNSIGNED_BYTE, px);
  glPixelStorei(GL_PACK_ALIGNMENT, pack);
  glReadBuffer((GLenum)readbuf);
  FILE *f = fopen(path, "wb");
  if (!f) { free(px); return -2; }
  fprintf(f, "P6\n%d %d\n255\n", w, h);
  for (int y = h - 1; y >= 0; y--) fwrite(px + (size_t)y * w * 3, 1, (size_t)w * 3, f);
  fclose(f);
  free(px);
  return 0;
}
#endif
