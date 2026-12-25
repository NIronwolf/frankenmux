// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

// Passive brightness measurement (issue 87, docs/design/auto-alignment.md 3.1): a
// picture already rendered for playback is averaged down to 16x9 blocks and read
// back through a ring of pixel-pack buffers. Render-owner thread only. Nothing here
// waits for the GPU: a full ring refuses the picture, and fences are polled with
// timeout 0. The panel's texture is only read, never written.
//
// The reduction has two passes because one fragment per block is a very long
// fragment: spike S1 measured 11.9 ms of GPU time at 4K for one pass and 0.1 ms
// for two (docs/spikes/scan-readback.md).

#define GLFW_INCLUDE_NONE
#include <GL/glcorearb.h>
#include <GLFW/glfw3.h>
#include <stdio.h>
#include <string.h>
#include "brightness.h"

// Every entry point is loaded, so the file builds the same on Windows, whose
// opengl32 exports only GL 1.1.
#define GL_FUNCTIONS(X)                                                        \
  X(PFNGLGENBUFFERSPROC, glGenBuffers)                                         \
  X(PFNGLDELETEBUFFERSPROC, glDeleteBuffers)                                   \
  X(PFNGLBINDBUFFERPROC, glBindBuffer)                                         \
  X(PFNGLBUFFERDATAPROC, glBufferData)                                         \
  X(PFNGLMAPBUFFERRANGEPROC, glMapBufferRange)                                 \
  X(PFNGLUNMAPBUFFERPROC, glUnmapBuffer)                                       \
  X(PFNGLFENCESYNCPROC, glFenceSync)                                           \
  X(PFNGLCLIENTWAITSYNCPROC, glClientWaitSync)                                 \
  X(PFNGLDELETESYNCPROC, glDeleteSync)                                         \
  X(PFNGLREADPIXELSPROC, glReadPixels)                                         \
  X(PFNGLGENTEXTURESPROC, glGenTextures)                                       \
  X(PFNGLDELETETEXTURESPROC, glDeleteTextures)                                 \
  X(PFNGLBINDTEXTUREPROC, glBindTexture)                                       \
  X(PFNGLTEXIMAGE2DPROC, glTexImage2D)                                         \
  X(PFNGLTEXPARAMETERIPROC, glTexParameteri)                                   \
  X(PFNGLACTIVETEXTUREPROC, glActiveTexture)                                   \
  X(PFNGLGENFRAMEBUFFERSPROC, glGenFramebuffers)                               \
  X(PFNGLDELETEFRAMEBUFFERSPROC, glDeleteFramebuffers)                         \
  X(PFNGLBINDFRAMEBUFFERPROC, glBindFramebuffer)                               \
  X(PFNGLFRAMEBUFFERTEXTURE2DPROC, glFramebufferTexture2D)                     \
  X(PFNGLCHECKFRAMEBUFFERSTATUSPROC, glCheckFramebufferStatus)                 \
  X(PFNGLCREATESHADERPROC, glCreateShader)                                     \
  X(PFNGLSHADERSOURCEPROC, glShaderSource)                                     \
  X(PFNGLCOMPILESHADERPROC, glCompileShader)                                   \
  X(PFNGLDELETESHADERPROC, glDeleteShader)                                     \
  X(PFNGLCREATEPROGRAMPROC, glCreateProgram)                                   \
  X(PFNGLATTACHSHADERPROC, glAttachShader)                                     \
  X(PFNGLLINKPROGRAMPROC, glLinkProgram)                                       \
  X(PFNGLGETPROGRAMIVPROC, glGetProgramiv)                                     \
  X(PFNGLGETPROGRAMINFOLOGPROC, glGetProgramInfoLog)                           \
  X(PFNGLDELETEPROGRAMPROC, glDeleteProgram)                                   \
  X(PFNGLUSEPROGRAMPROC, glUseProgram)                                         \
  X(PFNGLGETUNIFORMLOCATIONPROC, glGetUniformLocation)                         \
  X(PFNGLUNIFORM1IPROC, glUniform1i)                                           \
  X(PFNGLUNIFORM2IPROC, glUniform2i)                                           \
  X(PFNGLGENVERTEXARRAYSPROC, glGenVertexArrays)                               \
  X(PFNGLDELETEVERTEXARRAYSPROC, glDeleteVertexArrays)                         \
  X(PFNGLBINDVERTEXARRAYPROC, glBindVertexArray)                               \
  X(PFNGLDRAWARRAYSPROC, glDrawArrays)                                         \
  X(PFNGLVIEWPORTPROC, glViewport)                                             \
  X(PFNGLDISABLEPROC, glDisable)                                               \
  X(PFNGLGETERRORPROC, glGetError)                                             \
  X(PFNGLGETINTEGERVPROC, glGetIntegerv)
#define DECLARE(T, n) static T p_##n;
GL_FUNCTIONS(DECLARE)
static PFNGLBUFFERSTORAGEPROC p_glBufferStorage; // NULL before GL 4.4 without the extension.
static int load(void) {
#define LOAD(T, n)                                                             \
  if (!(p_##n = (T)glfwGetProcAddress(#n))) return -1;
  GL_FUNCTIONS(LOAD)
  int major = 0, minor = 0;
  p_glGetIntegerv(GL_MAJOR_VERSION, &major);
  p_glGetIntegerv(GL_MINOR_VERSION, &minor);
  p_glBufferStorage = NULL;
  if (major > 4 || (major == 4 && minor >= 4) || glfwExtensionSupported("GL_ARB_buffer_storage"))
    p_glBufferStorage = (PFNGLBUFFERSTORAGEPROC)glfwGetProcAddress("glBufferStorage");
  return 0;
}

enum { ring_size = 4, tiles = 8 }; // Pass 1 writes tiles x tiles means per block.
typedef struct {
  unsigned pbo;
  const void *map; // Persistent mapping, or NULL: map the buffer for each read.
  GLsync fence;
  int polled;
  long serial;
} slot;
typedef struct {
  slot s[ring_size];
  int head, count; // Pending slots, oldest at head.
} ring;
static ring rings[2];
static unsigned vao, tile_program, block_program, tile_tex, tile_fbo, block_tex, block_fbo;
static int tile_size;
static double spent; // Owner time since the last bright_cost.

static unsigned build(const char *fragment) {
  const char *vertex = "#version 330\nvoid main(){vec2 p=vec2((gl_VertexID<<1)&2,gl_VertexID&2);gl_Position=vec4(p*2.-1.,0,1);}";
  unsigned v = p_glCreateShader(GL_VERTEX_SHADER), f = p_glCreateShader(GL_FRAGMENT_SHADER);
  p_glShaderSource(v, 1, &vertex, 0);
  p_glCompileShader(v);
  p_glShaderSource(f, 1, &fragment, 0);
  p_glCompileShader(f);
  unsigned program = p_glCreateProgram();
  p_glAttachShader(program, v);
  p_glAttachShader(program, f);
  p_glLinkProgram(program);
  p_glDeleteShader(v);
  p_glDeleteShader(f);
  int ok;
  p_glGetProgramiv(program, GL_LINK_STATUS, &ok);
  if (ok) return program;
  char log[1024] = "";
  p_glGetProgramInfoLog(program, sizeof(log), NULL, log);
  fprintf(stderr, "brightness shader: %s\n", log);
  p_glDeleteProgram(program);
  return 0;
}

static int target(unsigned *tex, unsigned *fbo, int format, int w, int h, int type) {
  p_glGenTextures(1, tex);
  p_glBindTexture(GL_TEXTURE_2D, *tex);
  p_glTexImage2D(GL_TEXTURE_2D, 0, format, w, h, 0, GL_RGBA, type, 0);
  p_glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
  p_glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
  p_glBindTexture(GL_TEXTURE_2D, 0);
  p_glGenFramebuffers(1, fbo);
  p_glBindFramebuffer(GL_FRAMEBUFFER, *fbo);
  p_glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, *tex, 0);
  int ok = p_glCheckFramebufferStatus(GL_FRAMEBUFFER) == GL_FRAMEBUFFER_COMPLETE;
  p_glBindFramebuffer(GL_FRAMEBUFFER, 0);
  return ok;
}

// reduce averages p's picture into blocks and starts the copy into pbo. It leaves the
// bindings at their defaults, as the callers of mpv and composite expect.
static void reduce(panel *p, unsigned pbo) {
  p_glDisable(GL_SCISSOR_TEST);
  p_glDisable(GL_BLEND);
  p_glDisable(GL_DEPTH_TEST);
  p_glDisable(GL_FRAMEBUFFER_SRGB);
  p_glActiveTexture(GL_TEXTURE0);
  p_glBindVertexArray(vao);
  p_glBindFramebuffer(GL_FRAMEBUFFER, tile_fbo);
  p_glViewport(0, 0, bright_x * tiles, bright_y * tiles);
  p_glUseProgram(tile_program);
  p_glBindTexture(GL_TEXTURE_2D, p->tex);
  p_glUniform2i(tile_size, p->w, p->h);
  p_glDrawArrays(GL_TRIANGLES, 0, 3);
  p_glBindFramebuffer(GL_FRAMEBUFFER, block_fbo);
  p_glViewport(0, 0, bright_x, bright_y);
  p_glUseProgram(block_program);
  p_glBindTexture(GL_TEXTURE_2D, tile_tex);
  p_glDrawArrays(GL_TRIANGLES, 0, 3);
  p_glBindBuffer(GL_PIXEL_PACK_BUFFER, pbo);
  p_glReadPixels(0, 0, bright_x, bright_y, GL_RGBA, GL_UNSIGNED_BYTE, 0);
  p_glBindBuffer(GL_PIXEL_PACK_BUFFER, 0);
  p_glBindTexture(GL_TEXTURE_2D, 0);
  p_glUseProgram(0);
  p_glBindVertexArray(0);
  p_glBindFramebuffer(GL_FRAMEBUFFER, 0);
}

// buffer creates a slot's readback buffer. Mapping a buffer for each read can stall
// for milliseconds (measured on a GTX 1070), so it stays mapped where GL allows.
// The mapping is coherent: once the fence after the copy has signalled, the data is
// visible without a memory barrier.
static void buffer(slot *s) {
  p_glGenBuffers(1, &s->pbo);
  p_glBindBuffer(GL_PIXEL_PACK_BUFFER, s->pbo);
  if (p_glBufferStorage) {
    unsigned flags = GL_MAP_READ_BIT | GL_MAP_PERSISTENT_BIT | GL_MAP_COHERENT_BIT;
    p_glBufferStorage(GL_PIXEL_PACK_BUFFER, bright_bytes, NULL, flags);
    s->map = p_glMapBufferRange(GL_PIXEL_PACK_BUFFER, 0, bright_bytes, flags);
    if (s->map) return;
    // Refused: start again with an ordinary buffer.
    while (p_glGetError()) {}
    p_glDeleteBuffers(1, &s->pbo);
    p_glGenBuffers(1, &s->pbo);
    p_glBindBuffer(GL_PIXEL_PACK_BUFFER, s->pbo);
  }
  p_glBufferData(GL_PIXEL_PACK_BUFFER, bright_bytes, NULL, GL_STREAM_READ);
}

// bright_open creates everything and runs one reduction of p, so that shader
// warm-up and any GL error happen here and not during playback (glGetError can
// make the driver synchronise, so it is not called per picture).
int bright_open(panel *p) {
  if (load()) return -1;
  while (p_glGetError()) {}
  // The panel's texture and the blocks both have the top of the picture in row 0.
  tile_program = build(
    "#version 330\n"
    "uniform sampler2D src;uniform ivec2 size;out vec4 color;\n"
    "void main(){\n"
    " ivec2 t=ivec2(gl_FragCoord.xy),b=t/8,s=t%8,grid=ivec2(16,9);\n"
    " ivec2 first=b*size/grid,span=(b+1)*size/grid-first;\n"
    " ivec2 lo=first+s*span/8,hi=first+(s+1)*span/8;\n"
    " vec3 sum=vec3(0);float n=0.;\n"
    " for(int y=lo.y;y<hi.y;y++)for(int x=lo.x;x<hi.x;x++){sum+=texelFetch(src,ivec2(x,y),0).rgb;n+=1.;}\n"
    " color=vec4(n>0.?sum/n:vec3(0),n);}\n"); // The pixel count weighs pass 2.
  block_program = build(
    "#version 330\n"
    "uniform sampler2D src;out vec4 color;\n"
    "void main(){\n"
    " ivec2 b=ivec2(gl_FragCoord.xy);vec3 sum=vec3(0);float n=0.;\n"
    " for(int y=0;y<8;y++)for(int x=0;x<8;x++){vec4 v=texelFetch(src,b*8+ivec2(x,y),0);sum+=v.rgb*v.a;n+=v.a;}\n"
    " color=vec4(sum/n,1);}\n");
  p_glGenVertexArrays(1, &vao);
  int ok = tile_program && block_program;
  ok = target(&tile_tex, &tile_fbo, GL_RGBA32F, bright_x * tiles, bright_y * tiles, GL_FLOAT) && ok;
  ok = target(&block_tex, &block_fbo, GL_RGBA8, bright_x, bright_y, GL_UNSIGNED_BYTE) && ok;
  memset(rings, 0, sizeof(rings));
  for (int side = 0; side < 2; side++)
    for (int i = 0; i < ring_size; i++) buffer(&rings[side].s[i]);
  p_glBindBuffer(GL_PIXEL_PACK_BUFFER, 0);
  if (ok) {
    tile_size = p_glGetUniformLocation(tile_program, "size");
    p_glUseProgram(tile_program);
    p_glUniform1i(p_glGetUniformLocation(tile_program, "src"), 0);
    p_glUseProgram(block_program);
    p_glUniform1i(p_glGetUniformLocation(block_program, "src"), 0);
    reduce(p, rings[0].s[0].pbo);
  }
  unsigned e = p_glGetError();
  spent = 0;
  if (ok && !e) {
    fprintf(stderr, "brightness readback: %s\n", rings[0].s[0].map ? "persistent mapping" : "mapped per read");
    return 0;
  }
  fprintf(stderr, "brightness setup failed: GL error 0x%x\n", e);
  bright_close();
  return -2;
}

void bright_close(void) {
  for (int side = 0; side < 2; side++)
    for (int i = 0; i < ring_size; i++) {
      if (rings[side].s[i].fence) p_glDeleteSync(rings[side].s[i].fence);
      p_glDeleteBuffers(1, &rings[side].s[i].pbo);
    }
  memset(rings, 0, sizeof(rings));
  p_glDeleteFramebuffers(1, &tile_fbo);
  p_glDeleteFramebuffers(1, &block_fbo);
  p_glDeleteTextures(1, &tile_tex);
  p_glDeleteTextures(1, &block_tex);
  p_glDeleteVertexArrays(1, &vao);
  if (tile_program) p_glDeleteProgram(tile_program);
  if (block_program) p_glDeleteProgram(block_program);
  tile_program = block_program = tile_fbo = block_fbo = tile_tex = block_tex = vao = 0;
}

// bright_issue starts measuring p's picture. 0 means the ring is full: the picture
// is skipped.
int bright_issue(int side, panel *p, long serial) {
  ring *r = &rings[side & 1];
  if (r->count == ring_size) return 0;
  double t = glfwGetTime();
  slot *s = &r->s[(r->head + r->count) % ring_size];
  reduce(p, s->pbo);
  s->fence = p_glFenceSync(GL_SYNC_GPU_COMMANDS_COMPLETE, 0);
  s->polled = 0;
  s->serial = serial;
  r->count++;
  spent += glfwGetTime() - t;
  return 1;
}

// bright_poll copies out the oldest finished measurement of a side: 1 with out
// filled, 0 when none is ready, below 0 when readback has failed for good.
int bright_poll(int side, bright_sample *out) {
  ring *r = &rings[side & 1];
  if (!r->count) return 0;
  double t = glfwGetTime();
  int result = -1;
  slot *s = &r->s[r->head];
  unsigned w = s->fence ? p_glClientWaitSync(s->fence, s->polled ? 0 : GL_SYNC_FLUSH_COMMANDS_BIT, 0) : GL_WAIT_FAILED;
  s->polled = 1;
  if (w == GL_TIMEOUT_EXPIRED) {
    result = 0;
  } else if (w != GL_WAIT_FAILED) {
    out->serial = s->serial;
    if (s->map) {
      memcpy(out->rgba, s->map, bright_bytes);
      result = 1;
    } else {
      p_glBindBuffer(GL_PIXEL_PACK_BUFFER, s->pbo);
      void *m = p_glMapBufferRange(GL_PIXEL_PACK_BUFFER, 0, bright_bytes, GL_MAP_READ_BIT);
      if (m) {
        memcpy(out->rgba, m, bright_bytes);
        if (p_glUnmapBuffer(GL_PIXEL_PACK_BUFFER)) result = 1;
      }
      p_glBindBuffer(GL_PIXEL_PACK_BUFFER, 0);
    }
    p_glDeleteSync(s->fence);
    s->fence = NULL;
    r->head = (r->head + 1) % ring_size;
    r->count--;
  }
  spent += glfwGetTime() - t;
  return result;
}

// bright_cost is the owner time spent here since the last call, in seconds.
double bright_cost(void) {
  double v = spent;
  spent = 0;
  return v;
}
