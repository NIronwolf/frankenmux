// SPDX-License-Identifier: GPL-3.0-or-later
// Diagnostic executable: exercise the production compositor in a hidden desktop
// window, intercepting only swap to read the backbuffer before presentation.
#define _GNU_SOURCE
#define GL_GLEXT_PROTOTYPES
#define GLFW_INCLUDE_NONE
#include <GL/glcorearb.h>
#include <GLFW/glfw3.h>
#include <stdio.h>
#include <stdlib.h>
static unsigned char back[256*64*4];
static void capture(GLFWwindow *w) {
  glReadPixels(0, 0, 256, 64, GL_RGBA, GL_UNSIGNED_BYTE, back);
  glfwSwapBuffers(w);
}
#define glfwSwapBuffers capture
#include "../native.c"
void refresh_frame(void) {}
static void check(int e) {
  if (e < 0) { fprintf(stderr, "%s\n", mpv_error_string(e)); exit(1); }
}
static void save(const char *prefix, const char *suffix, const void *data) {
  char path[4096];
  snprintf(path, sizeof(path), "%s-%s.rgba", prefix, suffix);
  FILE *f = fopen(path, "wb");
  if (!f || fwrite(data, 1, sizeof(back), f) != sizeof(back)) exit(1);
  fclose(f);
}
int main(int argc, char **argv) {
  bind_startup_thread();
  // fixture, output prefix, dirty-sRGB flag, then actual app option pairs.
  if (argc < 4 || (argc-4)%2) return 2;
  if (window_open(256, 64, 0) < 0) return 3;
  panel p = {0};
  p.mpv = mpv_create();
  if (!p.mpv) return 4;
  for (int i = 4; i < argc; i += 2)
    check(mpv_set_option_string(p.mpv, argv[i], argv[i+1]));
  check(mpv_initialize(p.mpv));
  const char *keys[]={"hwdec-current","current-tracks/video/decoder-desc","video-params/pixelformat"};
  for (int i=0;i<3;i++) check(mpv_observe_property(p.mpv,i,keys[i],MPV_FORMAT_STRING));
  check(panel_open(&p, 256, 64));
  const char *cmd[] = {"loadfile", argv[1], NULL};
  check(mpv_command_async(p.mpv, 1, cmd));
  int loaded = 0, requested_status = 0, status_replies = 0;
  double deadline = glfwGetTime()+5, settled = deadline;
  while (glfwGetTime() < deadline) {
    glfwPollEvents();
    mpv_event *e = mpv_wait_event(p.mpv, 0);
    if (e->event_id == MPV_EVENT_PROPERTY_CHANGE) {
      mpv_event_property *v=e->data;
      fprintf(stderr,"%s=%s\n",v->name,v->data?*(char **)v->data:"unavailable");
    }
    if (e->event_id == MPV_EVENT_GET_PROPERTY_REPLY) {
      mpv_event_property *v=e->data;
      fprintf(stderr,"actual %s=%s\n",v->name,v->data?*(char **)v->data:"unavailable");
      status_replies++;
    }
    if (e->event_id == MPV_EVENT_COMMAND_REPLY) check(e->error);
    if (e->event_id == MPV_EVENT_FILE_LOADED) { loaded = 1; settled = glfwGetTime()+.2; }
    check(panel_draw(&p));
    if (loaded && p.revision && glfwGetTime() >= settled && !requested_status) {
      for (int i=0;i<3;i++) check(mpv_get_property_async(p.mpv,10+i,keys[i],MPV_FORMAT_STRING));
      requested_status=1;
    }
    if (status_replies==3) break;
  }
  if (!loaded || !p.revision || status_replies!=3) return 5;
  unsigned char raw[sizeof(back)];
  glBindFramebuffer(GL_FRAMEBUFFER, p.fbo);
  glReadPixels(0, 0, 256, 64, GL_RGBA, GL_UNSIGNED_BYTE, raw);
  fprintf(stderr, "libmpv=%s platform=%s post-render-sRGB=%d\n",
          library_path(), platform(), glIsEnabled(GL_FRAMEBUFFER_SRGB));
  panel_commit(&p);
  if (atoi(argv[3])) glEnable(GL_FRAMEBUFFER_SRGB);
  composite(&p, &p);
  if (glIsEnabled(GL_FRAMEBUFFER_SRGB)) return 7;
  save(argv[2], "fbo", raw);
  save(argv[2], "composite", back);
  if (glGetError() != GL_NO_ERROR) return 6;
  panel_close(&p);
  mpv_terminate_destroy(p.mpv);
  graphics_close();
  window_close();
  return 0;
}
