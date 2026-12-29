// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include <mpv/client.h>
#include <mpv/render_gl.h>
#include "defer_policy.h"
typedef struct {
  unsigned tex, fbo, front_tex;
  unsigned long front_revision;
  unsigned long revision;
  int w, h, pending, new_frame, unpaced;
  int defer_paced; // Windows only: steady playback may defer target-time waits
  int deferred;    // Windows only: a presentable frame is being held back
  mpv_handle *mpv;
  mpv_render_context *render;
  double drawn; // when it was rendered last
} panel;
int window_open(int, int, int);
void window_close(void);
int input(void);
int poll_events(void);
void pump_events(void);
void wake_main(void); // Windows only; does nothing elsewhere
float split(void);
int split_held(void);     // a click holds the split where it is
void split_start(void); // window thread: held in the middle, as a title starts
void loupe_state(int open, int shown); // render owner: whether it is on, and in sight, where it stands for the pointer
void loupe_dirty(void);                // any thread: what it shows or where has changed
int shift_down(void);                  // whether Shift is held; any thread
int ctrl_down(void);
// render owner, while the layer is drawn: the texture, size x size pixels, with a part of the picture of a side, each
// of its pixels in a square. x and y are the first pixel and that after the last one, and where the two are in the texture.
// own_x and own_y are the same for the picture of loupe_raw, which goes over it; NULL without that.
unsigned still_texture(unsigned tex, int w, int h, const unsigned char *rgba);
unsigned loupe_fill(int side, int size, const int *x, const int *y, const int *own_x, const int *own_y);
// render owner, while the layer is drawn: from now on raw_render has the picture of a side w x h large too; without a size
// that of none. Whether that of the picture in the window is there.
int loupe_raw(int side, int w, int h);
int raw_render(panel *); // render owner, only while no other picture can come, see there
void canvas_size(int *w, int *h);
void frame_read(unsigned char *rgba, int w, int h); // for GUI tests: what is drawn of the frame so far, lowest line first
float split_line(void);   // how much of the line at the split shows, 0 to 1
void film_move(double x, double y); // window thread: the mouse, in window coordinates
void film_button(int pressed);      // and its left button
int film_side(double x, double y);  // window thread: the half of the film at a place, 0 left, 1 right, -1 for neither
int edge_press(double x, double y); // a press at the window's edge that resizes it, and is nothing else
void show_single(int on); // the left picture alone
void title(const char *);
void fullscreen(void);
void dump_options(mpv_handle *, int);
const char *platform(void);
const char *library_path(void);
int panel_open(panel *, int, int);
void panel_close(panel *);
int panel_draw(panel *);
// Windows steady-playback hold diagnostics; always 0 elsewhere.
typedef struct { long hold, late, beyond, skew, total; long long first_ahead_ns; } defer_probe_report;
int defer_probe_take(defer_probe_report *);
int panel_ready(panel *);
void panel_read(panel *, unsigned char *);
void composite(panel *, panel *);
void status_readout(const char *);
void picture_readout(const char *); // one line over the picture, "" for none
int strip_pixels(int lines);
// Where the panel is, and where everything lies in the window, in pixels from its upper left corner.
enum { place_none, place_bottom, place_right, place_left, place_top };
typedef struct { int x, y, w, h; } rect;
typedef struct {
  int w, h, strip; // strip is what the diagnostics take at the bottom.
  int place, full;
  int over;        // The controls come and go over the film.
  int margin;      // Around the film, inside its room.
  float scale, k;  // The display scaling, and the size of things against 100%, in pixels.
  rect film, room, bar, panel;
} layout;
// Sizes at 100%, in a window of 1920x1080. The controls are the ruler, the buttons and the help line.
enum { ruler_units = 40, buttons_units = 45, help_units = 26, controls_units = ruler_units + buttons_units + help_units + 10,
       panel_bottom_units = 256, panel_top_units = 264, panel_side_units = 460, film_margin = 11 };
void show_panel(int on);  // window thread: room for the panel
void panel_at(int side);  // any thread: on which side, one of the places above
int panel_place(void);
void show_row(void);      // window thread: room for the row of controls under the picture
layout layout_now(void); // without the film
void film_room(int w, int h, int over, int *fw, int *fh); // what a window of w x h has for the film
void row_over_at(int h);  // window thread: in a window h high it comes and goes over the picture; 0 for never
int row_over(void);       // whether it does, there or in full screen
void force_redraw(void);  // the next composite draws, whatever it thinks has changed
void panel_resize(panel *, int, int);
double process_cpu(void);
long peak_memory_kib(void);

void enable_refresh(void);
void resize_window(int, int);
void set_natural_size(int, int);
void window_room(int *, int *);
void size_window(int, int, int);
void show_window(void);
double picture_percent(void);
int window_full(void);
void framebuffer_size(int *, int *);

void set_measurement(int);

void profile_reset(void);
void profile_report(void);

void panel_commit(panel *);

int composed_identity(int);
void set_readback_period(int);
void set_vsync(int, int); // mode: 0 off, 1 on, 2 adaptive, 3 auto; source: 0 default, 1 setting, 2 flag; before window_open
unsigned long readback_sequence(void);

void measurement_key(int key, int action, int mods);

void measurement_physical_key(int key, int action, int mods);
const char *measurement_input_state(void);

void context_attach(void);
void context_detach(void);
void graphics_close(void);
void dispatch_report(void);

typedef struct { unsigned long generation; int down, side; double elapsed, release_age; unsigned long dispatched; } forward_state;
forward_state forward_read(void);
void measurement_focus(int focused);

void set_test_input(int);
void ask_before_quit(int on); // Q and closing the window become ASK_QUIT
void quit_now(void);
void set_typing(int on);      // any thread: the keys are the buttons' layer's, for text
uintptr_t window_handle(void); // window thread: the one of Windows, 0 elsewhere
int input_held(void); // the key event held down for longer than a tap, 0 for none
int input_down(void); // the one that is down at all; from any thread

int forward_play(mpv_handle *, unsigned long);
void forward_detach(void);

int forward_take_error(void);

void bind_startup_thread(void);
int on_startup_thread(void);

#ifdef FRANKENMUX_IMGUI
void overlay_state(int frames, int kb, int mouse);
void overlay_want(int frames);   // render owner: more frames are needed: 1 at 60 a second, 2 at 24
void overlay_grab(int what);     // startup thread: the mouse is on the overlay: 1 on something in it, 2 on an open area
void overlay_dirty(void);
void overlay_key(int key, int action, int mods); // startup thread: a step key by mouse
#endif
