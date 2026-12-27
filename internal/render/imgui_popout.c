// SPDX-License-Identifier: GPL-3.0-or-later
//go:build cgo && mpvgl && imgui && !imguispike

// The GLFW side of the panel's own window (imgui_popout.go).
#define GL_GLEXT_PROTOTYPES
#define GLFW_INCLUDE_NONE
#include <GLFW/glfw3.h>
#include <GL/glcorearb.h>
#include <stdint.h>
#include "imgui_platform.h"
#include "imgui_popout.h"

extern void popout_key(int key, int scancode, int action, int mods); // native.c
extern void popout_focus(int focused);
extern void film_with_panel(int out, void *panel);
extern int char_is_text(void);
extern void frankenmuxOverlayEvent(uintptr_t, int, int, int, int, double, double);
extern void frankenmuxDrop(int count, char **paths, int side);
extern void frankenmuxPopoutEvent(int kind, int a, int b, int mods, double x, double y);
extern void frankenmuxPopoutChanged(void);

// The keys and what they type are the main window's, so they do the same from here.
static void on_key(GLFWwindow *w, int key, int scan, int action, int mods) { (void)w; popout_key(key, scan, action, mods); }
static void on_char(GLFWwindow *w, unsigned c) {
  (void)w;
  if (char_is_text()) frankenmuxOverlayEvent(1, ov_char, (int)c, 0, 0, 0, 0);
}
static void on_focus(GLFWwindow *w, int focused) { (void)w; popout_focus(focused); }
static void on_drop(GLFWwindow *w, int count, const char **paths) { (void)w; frankenmuxDrop(count, (char **)paths, -1); }

static void on_point(GLFWwindow *w, double x, double y) { (void)w; frankenmuxPopoutEvent(pop_cursor, 0, 0, 0, x, y); }
static void on_button(GLFWwindow *w, int b, int action, int mods) {
  // Where the press is, also if the mouse has not moved since the window came up under it.
  double x, y;
  glfwGetCursorPos(w, &x, &y);
  on_point(w, x, y);
  frankenmuxPopoutEvent(pop_button, b, action == GLFW_PRESS, mods, 0, 0);
}
static void on_scroll(GLFWwindow *w, double x, double y) { (void)w; frankenmuxPopoutEvent(pop_scroll, 0, 0, 0, x, y); }
static void on_enter(GLFWwindow *w, int in) { (void)w; if (!in) frankenmuxPopoutEvent(pop_leave, 0, 0, 0, 0, 0); }

static void on_change(GLFWwindow *w) { (void)w; frankenmuxPopoutChanged(); }
static void on_place(GLFWwindow *w, int x, int y) { (void)x; (void)y; on_change(w); }
static void on_scale(GLFWwindow *w, float x, float y) { (void)x; (void)y; on_change(w); }

void *popout_open(int w, int h, int placed, int x, int y) {
  glfwDefaultWindowHints();
  glfwWindowHint(GLFW_CONTEXT_VERSION_MAJOR, 3);
  glfwWindowHint(GLFW_CONTEXT_VERSION_MINOR, 3);
  glfwWindowHint(GLFW_OPENGL_PROFILE, GLFW_OPENGL_CORE_PROFILE);
  glfwWindowHint(GLFW_SCALE_TO_MONITOR, GLFW_TRUE);
#ifdef GLFW_WAYLAND_APP_ID
  glfwWindowHintString(GLFW_WAYLAND_APP_ID, "frankenmux");
#endif
  glfwWindowHintString(GLFW_X11_CLASS_NAME, "frankenmux");
  glfwWindowHintString(GLFW_X11_INSTANCE_NAME, "frankenmux");
  if (placed) {
    glfwWindowHint(GLFW_POSITION_X, x);
    glfwWindowHint(GLFW_POSITION_Y, y);
  }
  // It shares nothing with the main window, as ImGui makes its own font texture here. So
  // that one's context can stay current on the render owner meanwhile; Windows would not
  // allow that with sharing.
  film_with_panel(1, NULL); // Before the new window takes the focus.
  GLFWwindow *p = glfwCreateWindow(w, h, "frankenmux - panel", NULL, NULL);
  glfwDefaultWindowHints();
  if (!p) { film_with_panel(0, NULL); return NULL; }
  film_with_panel(1, p);
  glfwSetKeyCallback(p, on_key);
  glfwSetCharCallback(p, on_char);
  glfwSetWindowFocusCallback(p, on_focus);
  glfwSetDropCallback(p, on_drop);
  glfwSetCursorPosCallback(p, on_point);
  glfwSetMouseButtonCallback(p, on_button);
  glfwSetScrollCallback(p, on_scroll);
  glfwSetCursorEnterCallback(p, on_enter);
  glfwSetFramebufferSizeCallback(p, on_place);
  glfwSetWindowPosCallback(p, on_place);
  glfwSetWindowContentScaleCallback(p, on_scale);
  glfwSetWindowRefreshCallback(p, on_change);
  return p;
}
void popout_read(void *p, popout_state *s) {
  glfwGetWindowSize(p, &s->w, &s->h);
  glfwGetFramebufferSize(p, &s->fw, &s->fh);
  glfwGetWindowContentScale(p, &s->scale, NULL);
  s->plain = !glfwGetWindowAttrib(p, GLFW_ICONIFIED) && !glfwGetWindowAttrib(p, GLFW_MAXIMIZED);
  s->x = s->y = 0;
  s->placed = glfwGetPlatform() != GLFW_PLATFORM_WAYLAND; // It does not say where a window is.
  if (s->placed) glfwGetWindowPos(p, &s->x, &s->y);
}
int popout_asked_to_close(void *p) {
  if (!glfwWindowShouldClose(p)) return 0;
  glfwSetWindowShouldClose(p, GLFW_FALSE);
  return 1;
}
void popout_destroy(void *p) {
  // Let go of the keys that are held here, as GLFW does when the focus is lost. It does not when
  // the window is destroyed, and the main window ignores the release of a key pressed here.
  for (int key = GLFW_KEY_SPACE; key <= GLFW_KEY_LAST; key++)
    if (glfwGetKey(p, key) == GLFW_PRESS) popout_key(key, glfwGetKeyScancode(key), GLFW_RELEASE, 0);
  glfwDestroyWindow(p);
  film_with_panel(0, NULL);
}
int popout_attribute(void *p, int which) { return glfwGetWindowAttrib(p, which); }
void popout_pointer(void *p, double *x, double *y) { glfwGetCursorPos(p, x, y); }
int popout_displays(int *areas, float *scales, int most) {
  if (glfwGetPlatform() == GLFW_PLATFORM_WAYLAND) return 0; // It decides on its own.
  int n;
  GLFWmonitor **all = glfwGetMonitors(&n);
  if (n > most) n = most;
  for (int i = 0; i < n; i++) {
    glfwGetMonitorWorkarea(all[i], areas + 4*i, areas + 4*i + 1, areas + 4*i + 2, areas + 4*i + 3);
    glfwGetMonitorContentScale(all[i], scales + i, NULL);
  }
  return n;
}

void popout_begin(void *p, int first) {
  glfwMakeContextCurrent(p);
  // Never wait for the display here: the swap of the picture may, and one owner must not
  // wait twice for one refresh.
  if (first) glfwSwapInterval(0);
}
void popout_clear(int w, int h) {
  glViewport(0, 0, w, h);
  glDisable(GL_SCISSOR_TEST);
  glClearColor(.145f, .145f, .145f, 1); // panelBack
  glClear(GL_COLOR_BUFFER_BIT);
}
void popout_swap(void *p) { glfwSwapBuffers(p); }
