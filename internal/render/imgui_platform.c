// SPDX-License-Identifier: GPL-3.0-or-later
//go:build cgo && mpvgl && imgui

#define GL_GLEXT_PROTOTYPES
#define GLFW_INCLUDE_NONE
#include <GLFW/glfw3.h>
#include <GL/glcorearb.h>
#include <assert.h>
#include <stdbool.h>
#include <stddef.h>
#include "imgui_platform.h"

extern void frankenmuxOverlayEvent(uintptr_t, int, int, int, int, double, double);
extern void frankenmuxOverlayGeometry(uintptr_t);
extern char *frankenmuxClipboardText(void);
extern void frankenmuxCopy(char *);
extern int on_startup_thread(void);
extern int edge_press(double x, double y);
extern int char_is_text(void);
extern bool frankenmuxOverlayPlatform(void *, int, float *, float *, char *);

static uintptr_t window_id(GLFWwindow *w) {
  return (uintptr_t)glfwGetWindowUserPointer(w);
}
static void key(GLFWwindow *w, int k, int scan, int action, int mods) {
  (void)scan;
  if (action != GLFW_REPEAT)
    frankenmuxOverlayEvent(window_id(w), ov_key, k, action, mods, 0, 0);
}
static void character(GLFWwindow *w, unsigned c) {
  if (window_id(w) == 1 && !char_is_text()) return;
  frankenmuxOverlayEvent(window_id(w), ov_char, c, 0, 0, 0, 0);
}
static void point(GLFWwindow *w, double x, double y) {
  frankenmuxOverlayEvent(window_id(w), ov_cursor, 0, 0, 0, x, y);
}
static void button(GLFWwindow *w, int b, int action, int mods) {
  // Where the press is, also if the pointer has not moved since something was drawn there.
  double x, y;
  glfwGetCursorPos(w, &x, &y);
  point(w, x, y);
  if (window_id(w) == 1 && b == GLFW_MOUSE_BUTTON_LEFT && action == GLFW_PRESS && edge_press(x, y)) return;
  frankenmuxOverlayEvent(window_id(w), ov_button, b, action, mods, 0, 0);
}
static void enter(GLFWwindow *w, int entered) {
  if (entered) {
    double x, y;
    glfwGetCursorPos(w, &x, &y);
    point(w, x, y);
  } else {
    frankenmuxOverlayEvent(window_id(w), ov_leave, 0, 0, 0, 0, 0);
  }
}
static void scroll(GLFWwindow *w, double x, double y) {
  frankenmuxOverlayEvent(window_id(w), ov_scroll, 0, 0, 0, x, y);
}
static void refresh(GLFWwindow *w) {
  frankenmuxOverlayGeometry(window_id(w));
}
static void focus(GLFWwindow *w, int focused) {
  (void)focused;
  refresh(w);
}
static void geometry(GLFWwindow *w, int x, int y) {
  (void)x; (void)y;
  refresh(w);
}
static void scale(GLFWwindow *w, float x, float y) {
  (void)x; (void)y;
  refresh(w);
}
static void iconify(GLFWwindow *w, int value) {
  (void)value;
  refresh(w);
}
void overlay_install_callbacks(void *handle, uintptr_t id) {
  GLFWwindow *w = handle;
  glfwSetWindowUserPointer(w, (void *)id);
  glfwSetCharCallback(w, character);
  glfwSetMouseButtonCallback(w, button);
  glfwSetCursorPosCallback(w, point);
  glfwSetCursorEnterCallback(w, enter);
  glfwSetScrollCallback(w, scroll);
  glfwSetWindowPosCallback(w, geometry);
  glfwSetWindowSizeCallback(w, geometry);
  glfwSetWindowContentScaleCallback(w, scale);
  glfwSetWindowIconifyCallback(w, iconify);
  if (id != 1) {
    glfwSetKeyCallback(w, key);
    glfwSetWindowFocusCallback(w, focus);
    glfwSetFramebufferSizeCallback(w, geometry);
    glfwSetWindowRefreshCallback(w, refresh);
    glfwSetWindowCloseCallback(w, refresh);
  }
}

int overlay_viewports_supported(void) {
  return glfwGetPlatform() != GLFW_PLATFORM_WAYLAND;
}

void overlay_geometry_read(void *handle, overlay_geometry *out) {
  assert(on_startup_thread());
  GLFWwindow *w = handle;
  float yscale;
  if (overlay_viewports_supported()) glfwGetWindowPos(w, &out->x, &out->y);
  glfwGetWindowSize(w, &out->width, &out->height);
  glfwGetFramebufferSize(w, &out->fb_width, &out->fb_height);
  glfwGetWindowContentScale(w, &out->scale, &yscale);
  out->focused = glfwGetWindowAttrib(w, GLFW_FOCUSED);
  out->minimized = glfwGetWindowAttrib(w, GLFW_ICONIFIED);
  out->closed = glfwWindowShouldClose(w);
}

void *overlay_create_window(uintptr_t id, void *share, int x, int y, int width,
                            int height, int decorated, int topmost, int focus_on_show) {
  assert(on_startup_thread());
  glfwDefaultWindowHints();
  glfwWindowHint(GLFW_CONTEXT_VERSION_MAJOR, 3);
  glfwWindowHint(GLFW_CONTEXT_VERSION_MINOR, 3);
  glfwWindowHint(GLFW_OPENGL_PROFILE, GLFW_OPENGL_CORE_PROFILE);
  glfwWindowHint(GLFW_VISIBLE, GLFW_FALSE);
  glfwWindowHint(GLFW_FOCUSED, GLFW_FALSE);
  glfwWindowHint(GLFW_FOCUS_ON_SHOW, focus_on_show);
  glfwWindowHint(GLFW_DECORATED, decorated);
  glfwWindowHint(GLFW_FLOATING, topmost);
  glfwWindowHint(GLFW_POSITION_X, x);
  glfwWindowHint(GLFW_POSITION_Y, y);
  GLFWwindow *w = glfwCreateWindow(width, height, "", NULL, share);
  // The hidden share anchor (id 0) receives no input and is never drawn.
  if (w && id != 0) overlay_install_callbacks(w, id);
  return w;
}
void overlay_destroy_window(void *w) {
  assert(on_startup_thread());
  glfwDestroyWindow(w);
}
void overlay_window_command(void *handle, int request, double x, double y,
                            const char *title) {
  assert(on_startup_thread());
  GLFWwindow *w = handle;
  switch (request) {
  case ov_show: glfwShowWindow(w); break;
  case ov_pos: glfwSetWindowPos(w, (int)x, (int)y); break;
  case ov_size: glfwSetWindowSize(w, (int)x, (int)y); break;
  case ov_focus_window: glfwFocusWindow(w); break;
  case ov_title: glfwSetWindowTitle(w, title); break;
  case ov_alpha: glfwSetWindowOpacity(w, (float)x); break;
  case ov_clipboard: glfwSetClipboardString(w, title); break;
  }
}
int overlay_begin_secondary(void *w, int first) {
  assert(!on_startup_thread());
  glfwMakeContextCurrent(w);
  if (glfwGetCurrentContext() != w) return 0;
  if (first) glfwSwapInterval(0);
  glDisable(GL_SCISSOR_TEST);
  glClearColor(0, 0, 0, 1);
  glClear(GL_COLOR_BUFFER_BIT);
  return 1;
}
void overlay_swap_secondary(void *w) { glfwSwapBuffers(w); }

int overlay_monitor_count(void) {
  int count;
  glfwGetMonitors(&count);
  return count;
}
void overlay_monitor_bounds(int index, float *bounds) {
  int count, x, y, w, h;
  GLFWmonitor **monitors = glfwGetMonitors(&count);
  if (index >= count) return;
  GLFWmonitor *m = monitors[index];
  const GLFWvidmode *mode = glfwGetVideoMode(m);
  if (!mode) return;
  glfwGetMonitorPos(m, &x, &y);
  bounds[0] = x; bounds[1] = y;
  bounds[2] = mode->width; bounds[3] = mode->height;
  glfwGetMonitorWorkarea(m, &x, &y, &w, &h);
  bounds[4] = x; bounds[5] = y; bounds[6] = w; bounds[7] = h;
  glfwGetMonitorContentScale(m, &bounds[8], &bounds[9]);
}

// PlatformIO prefix from cimgui-go v1.6.1's cwrappers/cimgui.h (MIT).
// See THIRD_PARTY.md for the upstream notices and license. The Go bindings
// do not expose these callback slots. Keep this prefix in sync on upgrades.
// Only pointers to opaque viewport/context objects cross this bridge.
typedef struct ImGuiViewport ImGuiViewport;
typedef struct ImGuiContext ImGuiContext;
typedef struct ImGuiPlatformImeData ImGuiPlatformImeData;
typedef struct ImGuiPlatformIO ImGuiPlatformIO;
typedef struct ImGuiPlatformMonitor ImGuiPlatformMonitor;
typedef struct ImDrawList ImDrawList;
typedef struct ImDrawCmd ImDrawCmd;
typedef struct { float x, y; } ImVec2_c;
typedef struct { float x, y, z, w; } ImVec4_c;
typedef uint32_t ImWchar;
typedef uint64_t ImU64;
typedef void (*ImDrawCallback)(const ImDrawList *, const ImDrawCmd *);
typedef struct { int Size, Capacity; ImGuiPlatformMonitor *Data; } ImVector_ImGuiPlatformMonitor;
struct ImGuiPlatformIO
{
    const char* (*Platform_GetClipboardTextFn)(ImGuiContext* ctx);
    void (*Platform_SetClipboardTextFn)(ImGuiContext* ctx, const char* text);
    void* Platform_ClipboardUserData;
    bool (*Platform_OpenInShellFn)(ImGuiContext* ctx, const char* path);
    void* Platform_OpenInShellUserData;
    void (*Platform_SetImeDataFn)(ImGuiContext* ctx, ImGuiViewport* viewport, ImGuiPlatformImeData* data);
    void* Platform_ImeUserData;
    ImWchar Platform_LocaleDecimalPoint;
    int Platform_SessionDate;
    int Renderer_TextureMaxWidth;
    int Renderer_TextureMaxHeight;
    void* Renderer_RenderState;
    ImDrawCallback DrawCallback_ResetRenderState;
    ImDrawCallback DrawCallback_SetSamplerLinear;
    ImDrawCallback DrawCallback_SetSamplerNearest;
    void (*Platform_CreateWindow)(ImGuiViewport* vp);
    void (*Platform_DestroyWindow)(ImGuiViewport* vp);
    void (*Platform_ShowWindow)(ImGuiViewport* vp);
    void (*Platform_SetWindowPos)(ImGuiViewport* vp, ImVec2_c pos);
    ImVec2_c (*Platform_GetWindowPos)(ImGuiViewport* vp);
    void (*Platform_SetWindowSize)(ImGuiViewport* vp, ImVec2_c size);
    ImVec2_c (*Platform_GetWindowSize)(ImGuiViewport* vp);
    ImVec2_c (*Platform_GetWindowFramebufferScale)(ImGuiViewport* vp);
    void (*Platform_SetWindowFocus)(ImGuiViewport* vp);
    bool (*Platform_GetWindowFocus)(ImGuiViewport* vp);
    bool (*Platform_GetWindowMinimized)(ImGuiViewport* vp);
    void (*Platform_SetWindowTitle)(ImGuiViewport* vp, const char* str);
    void (*Platform_SetWindowAlpha)(ImGuiViewport* vp, float alpha);
    void (*Platform_UpdateWindow)(ImGuiViewport* vp);
    void (*Platform_RenderWindow)(ImGuiViewport* vp, void* render_arg);
    void (*Platform_SwapBuffers)(ImGuiViewport* vp, void* render_arg);
    float (*Platform_GetWindowDpiScale)(ImGuiViewport* vp);
    void (*Platform_OnChangedViewport)(ImGuiViewport* vp);
    ImVec4_c (*Platform_GetWindowWorkAreaInsets)(ImGuiViewport* vp);
    int (*Platform_CreateVkSurface)(ImGuiViewport* vp, ImU64 vk_inst, const void* vk_allocators, ImU64* out_vk_surface);
    void (*Renderer_CreateWindow)(ImGuiViewport* vp);
    void (*Renderer_DestroyWindow)(ImGuiViewport* vp);
    void (*Renderer_SetWindowSize)(ImGuiViewport* vp, ImVec2_c size);
    void (*Renderer_RenderWindow)(ImGuiViewport* vp, void* render_arg);
    void (*Renderer_SwapBuffers)(ImGuiViewport* vp, void* render_arg);
    ImVector_ImGuiPlatformMonitor Monitors;
};
struct ImGuiPlatformMonitor
{
    ImVec2_c MainPos, MainSize;
    ImVec2_c WorkPos, WorkSize;
    float DpiScale;
    void* PlatformHandle;
};
extern ImGuiPlatformIO *igGetPlatformIO_Nil(void);
extern void *igMemAlloc(size_t size);
extern void igMemFree(void *p);

#define ACTION(name, request)                                                  \
  static void name(ImGuiViewport *v) {                                         \
    frankenmuxOverlayPlatform(v, request, NULL, NULL, NULL);                   \
  }
#define SET_VECTOR(name, request)                                              \
  static void name(ImGuiViewport *v, ImVec2_c value) {                           \
    frankenmuxOverlayPlatform(v, request, &value.x, &value.y, NULL);            \
  }
#define GET_VECTOR(name, request)                                              \
  static ImVec2_c name(ImGuiViewport *v) {                                      \
    ImVec2_c value = {0};                                                       \
    frankenmuxOverlayPlatform(v, request, &value.x, &value.y, NULL);            \
    return value;                                                             \
  }
#define GET_BOOL(name, request)                                                \
  static bool name(ImGuiViewport *v) {                                         \
    return frankenmuxOverlayPlatform(v, request, NULL, NULL, NULL);            \
  }
ACTION(create, ov_create)
ACTION(destroy, ov_destroy)
ACTION(show, ov_show)
ACTION(focus_window, ov_focus_window)
SET_VECTOR(set_pos, ov_pos)
SET_VECTOR(set_size, ov_size)
GET_VECTOR(get_pos, ov_get_pos)
GET_VECTOR(get_size, ov_get_size)
GET_VECTOR(get_scale, ov_scale)
GET_BOOL(get_focus, ov_focused)
GET_BOOL(get_minimized, ov_minimized)
static void set_title(ImGuiViewport *v, const char *title) {
  frankenmuxOverlayPlatform(v, ov_title, NULL, NULL, (char *)title);
}
static void set_alpha(ImGuiViewport *v, float alpha) {
  frankenmuxOverlayPlatform(v, ov_alpha, &alpha, NULL, NULL);
}
static float get_dpi(ImGuiViewport *v) {
  float dpi = 1;
  frankenmuxOverlayPlatform(v, ov_dpi, &dpi, NULL, NULL);
  return dpi;
}
static const char *get_clipboard(ImGuiContext *c) { (void)c; return frankenmuxClipboardText(); }
static void set_clipboard(ImGuiContext *c, const char *text) { (void)c; frankenmuxCopy((char *)text); }
void overlay_clipboard_install(void) {
  ImGuiPlatformIO *p = igGetPlatformIO_Nil();
  p->Platform_GetClipboardTextFn = get_clipboard;
  p->Platform_SetClipboardTextFn = set_clipboard;
}
void overlay_platform_install(void) {
  ImGuiPlatformIO *p = igGetPlatformIO_Nil();
  p->Platform_CreateWindow = create;
  p->Platform_DestroyWindow = destroy;
  p->Platform_ShowWindow = show;
  p->Platform_SetWindowPos = set_pos;
  p->Platform_GetWindowPos = get_pos;
  p->Platform_SetWindowSize = set_size;
  p->Platform_GetWindowSize = get_size;
  p->Platform_GetWindowFramebufferScale = get_scale;
  p->Platform_SetWindowFocus = focus_window;
  p->Platform_GetWindowFocus = get_focus;
  p->Platform_GetWindowMinimized = get_minimized;
  p->Platform_SetWindowTitle = set_title;
  p->Platform_SetWindowAlpha = set_alpha;
  p->Platform_GetWindowDpiScale = get_dpi;
}
void overlay_platform_monitors(const float *bounds, int count) {
  ImVector_ImGuiPlatformMonitor *monitors = &igGetPlatformIO_Nil()->Monitors;
  igMemFree(monitors->Data);
  monitors->Size = monitors->Capacity = count;
  monitors->Data = igMemAlloc(count * sizeof(*monitors->Data));
  for (int i = 0; i < count; ++i, bounds += 10) {
    monitors->Data[i] = (ImGuiPlatformMonitor){
      {bounds[0], bounds[1]}, {bounds[2], bounds[3]},
      {bounds[4], bounds[5]}, {bounds[6], bounds[7]}, bounds[8], NULL,
    };
  }
}
