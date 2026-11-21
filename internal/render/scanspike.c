// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && scanspike

// S1 spike (#66): GL reduction of a panel FBO to a 16x9 block signature, read back
// through a fence-polled ring of pixel-pack buffers. Render-owner thread only. This
// file is compiled only with the scanspike tag and is not product code.
//
// Every GL entry point is loaded through glfwGetProcAddress so the same file builds
// on Windows (opengl32 exports only GL 1.1). Nothing here waits on the GPU: the only
// synchronous calls are the explicit verification helpers, which the timed runs do
// not use.

#define GLFW_INCLUDE_NONE
#include <GL/glcorearb.h>
#include <GLFW/glfw3.h>
#include <stdio.h>
#include <string.h>
#include <stdlib.h>
#include "scanspike.h"

#define LOAD(T, n) static T n##_fn
#define GET(n) n##_fn = (void *)glfwGetProcAddress(#n)
LOAD(PFNGLGENBUFFERSPROC, glGenBuffers);
LOAD(PFNGLDELETEBUFFERSPROC, glDeleteBuffers);
LOAD(PFNGLBINDBUFFERPROC, glBindBuffer);
LOAD(PFNGLBUFFERDATAPROC, glBufferData);
LOAD(PFNGLMAPBUFFERRANGEPROC, glMapBufferRange);
LOAD(PFNGLUNMAPBUFFERPROC, glUnmapBuffer);
LOAD(PFNGLFENCESYNCPROC, glFenceSync);
LOAD(PFNGLCLIENTWAITSYNCPROC, glClientWaitSync);
LOAD(PFNGLDELETESYNCPROC, glDeleteSync);
LOAD(PFNGLREADPIXELSPROC, glReadPixels);
LOAD(PFNGLGENTEXTURESPROC, glGenTextures);
LOAD(PFNGLDELETETEXTURESPROC, glDeleteTextures);
LOAD(PFNGLBINDTEXTUREPROC, glBindTexture);
LOAD(PFNGLTEXIMAGE2DPROC, glTexImage2D);
LOAD(PFNGLTEXPARAMETERIPROC, glTexParameteri);
LOAD(PFNGLACTIVETEXTUREPROC, glActiveTexture);
LOAD(PFNGLGENFRAMEBUFFERSPROC, glGenFramebuffers);
LOAD(PFNGLDELETEFRAMEBUFFERSPROC, glDeleteFramebuffers);
LOAD(PFNGLBINDFRAMEBUFFERPROC, glBindFramebuffer);
LOAD(PFNGLFRAMEBUFFERTEXTURE2DPROC, glFramebufferTexture2D);
LOAD(PFNGLCHECKFRAMEBUFFERSTATUSPROC, glCheckFramebufferStatus);
LOAD(PFNGLCREATESHADERPROC, glCreateShader);
LOAD(PFNGLSHADERSOURCEPROC, glShaderSource);
LOAD(PFNGLCOMPILESHADERPROC, glCompileShader);
LOAD(PFNGLGETSHADERIVPROC, glGetShaderiv);
LOAD(PFNGLGETSHADERINFOLOGPROC, glGetShaderInfoLog);
LOAD(PFNGLDELETESHADERPROC, glDeleteShader);
LOAD(PFNGLCREATEPROGRAMPROC, glCreateProgram);
LOAD(PFNGLATTACHSHADERPROC, glAttachShader);
LOAD(PFNGLLINKPROGRAMPROC, glLinkProgram);
LOAD(PFNGLGETPROGRAMIVPROC, glGetProgramiv);
LOAD(PFNGLGETPROGRAMINFOLOGPROC, glGetProgramInfoLog);
LOAD(PFNGLDELETEPROGRAMPROC, glDeleteProgram);
LOAD(PFNGLUSEPROGRAMPROC, glUseProgram);
LOAD(PFNGLGETUNIFORMLOCATIONPROC, glGetUniformLocation);
LOAD(PFNGLUNIFORM1IPROC, glUniform1i);
LOAD(PFNGLUNIFORM2IPROC, glUniform2i);
LOAD(PFNGLGENVERTEXARRAYSPROC, glGenVertexArrays);
LOAD(PFNGLDELETEVERTEXARRAYSPROC, glDeleteVertexArrays);
LOAD(PFNGLBINDVERTEXARRAYPROC, glBindVertexArray);
LOAD(PFNGLDRAWARRAYSPROC, glDrawArrays);
LOAD(PFNGLVIEWPORTPROC, glViewport);
LOAD(PFNGLDISABLEPROC, glDisable);
LOAD(PFNGLGENQUERIESPROC, glGenQueries);
LOAD(PFNGLDELETEQUERIESPROC, glDeleteQueries);
LOAD(PFNGLBEGINQUERYPROC, glBeginQuery);
LOAD(PFNGLENDQUERYPROC, glEndQuery);
LOAD(PFNGLGETQUERYOBJECTUI64VPROC, glGetQueryObjectui64v);
LOAD(PFNGLGETERRORPROC, glGetError);

#ifdef _WIN32
#include <windows.h>
static double now(void) {
  static LARGE_INTEGER f;
  LARGE_INTEGER c;
  if (!f.QuadPart) QueryPerformanceFrequency(&f);
  QueryPerformanceCounter(&c);
  return (double)c.QuadPart / (double)f.QuadPart;
}
#else
#include <time.h>
static double now(void) {
  struct timespec t;
  clock_gettime(CLOCK_MONOTONIC, &t);
  return t.tv_sec + t.tv_nsec * 1e-9;
}
#endif

enum { max_k = 8, bytes = SCAN_BLOCKS_X * SCAN_BLOCKS_Y * 4 };

typedef struct {
  unsigned pbo, query;
  void *fence;
  int polled; // the first poll of a fence flushes, later polls never do
  scan_tag tag;
} slot;
typedef struct {
  slot s[max_k];
  int head, count; // FIFO of pending slots: oldest at head
} ring;

static ring rings[2];
static int ring_k = 4;
static unsigned program, vao, target_tex, target_fbo;
static unsigned program2a, program2b, mid_tex, mid_fbo; // two-pass variant
static int loc2a_size, loc2a_src, loc2b_src;
static int loc_size, loc_stride, loc_src;
static int ready;
// Sticky and terminal: once any GL call in the issue or poll path fails, every later
// scan_issue is refused (-2) and scan_error reports why, so a failure can never leave
// the ring and the caller's accounting disagreeing. Cleared only by scan_close.
static int scan_failed;
int scan_error(void) { return scan_failed; }
static int scan_use_query = 1;

static unsigned compile(unsigned type, const char *src) {
  unsigned s = glCreateShader_fn(type);
  glShaderSource_fn(s, 1, &src, 0);
  glCompileShader_fn(s);
  int ok;
  glGetShaderiv_fn(s, GL_COMPILE_STATUS, &ok);
  if (!ok) {
    char log[4096];
    glGetShaderInfoLog_fn(s, sizeof(log), NULL, log);
    fprintf(stderr, "scanspike shader: %s\n", log);
    glDeleteShader_fn(s);
    return 0;
  }
  return s;
}

int scan_init(int k, int use_query) {
  if (ready) return -10;
  GET(glGenBuffers); GET(glDeleteBuffers); GET(glBindBuffer); GET(glBufferData);
  GET(glMapBufferRange); GET(glUnmapBuffer); GET(glFenceSync); GET(glClientWaitSync);
  GET(glDeleteSync); GET(glReadPixels); GET(glGenTextures); GET(glDeleteTextures);
  GET(glBindTexture); GET(glTexImage2D); GET(glTexParameteri); GET(glActiveTexture);
  GET(glGenFramebuffers); GET(glDeleteFramebuffers); GET(glBindFramebuffer);
  GET(glFramebufferTexture2D); GET(glCheckFramebufferStatus); GET(glCreateShader);
  GET(glShaderSource); GET(glCompileShader); GET(glGetShaderiv); GET(glGetShaderInfoLog);
  GET(glDeleteShader); GET(glCreateProgram); GET(glAttachShader); GET(glLinkProgram);
  GET(glGetProgramiv); GET(glGetProgramInfoLog); GET(glDeleteProgram); GET(glUseProgram);
  GET(glGetUniformLocation); GET(glUniform1i); GET(glUniform2i); GET(glGenVertexArrays);
  GET(glDeleteVertexArrays); GET(glBindVertexArray); GET(glDrawArrays); GET(glViewport);
  GET(glDisable); GET(glGenQueries); GET(glDeleteQueries); GET(glBeginQuery);
  GET(glEndQuery); GET(glGetQueryObjectui64v); GET(glGetError);
  if (k < 1 || k > max_k) return -11;
  ring_k = k;
  scan_use_query = use_query;
  unsigned v = compile(GL_VERTEX_SHADER, "#version 330\nvoid main(){vec2 p=vec2((gl_VertexID<<1)&2,gl_VertexID&2);gl_Position=vec4(p*2.-1.,0,1);}");
  // One fragment per block. Mean of the stored display codes (R, G, B) over the
  // block's pixels, and luma (BT.709 weights) of that mean in alpha. stride 1 reads
  // every pixel of the block; a larger stride is the sparse-tap fallback of design
  // note 3.1 (every stride-th pixel in each direction). Row 0 is the TOP of the picture
  // (mpv's FBO is bottom-up here, so the source row is flipped).
  unsigned f = compile(GL_FRAGMENT_SHADER,
    "#version 330\n"
    "uniform sampler2D src;uniform ivec2 size;uniform int stride;out vec4 color;\n"
    "void main(){\n"
    " ivec2 b=ivec2(gl_FragCoord.xy);\n"
    " ivec2 lo=ivec2((b.x*size.x)/16,(b.y*size.y)/9),hi=ivec2(((b.x+1)*size.x)/16,((b.y+1)*size.y)/9);\n"
    " vec3 sum=vec3(0);float n=0.;\n"
    " for(int y=lo.y;y<hi.y;y+=stride)for(int x=lo.x;x<hi.x;x+=stride){sum+=texelFetch(src,ivec2(x,size.y-1-y),0).rgb;n+=1.;}\n"
    " vec3 m=sum/n;\n"
    " color=vec4(m,dot(m,vec3(.2126,.7152,.0722)));}\n");
  if (!v || !f) return -1;
  program = glCreateProgram_fn();
  glAttachShader_fn(program, v);
  glAttachShader_fn(program, f);
  glLinkProgram_fn(program);
  glDeleteShader_fn(v);
  glDeleteShader_fn(f);
  int ok;
  glGetProgramiv_fn(program, GL_LINK_STATUS, &ok);
  if (!ok) {
    char log[4096];
    glGetProgramInfoLog_fn(program, sizeof(log), NULL, log);
    fprintf(stderr, "scanspike link: %s\n", log);
    return -2;
  }
  // Two-pass variant of the same reduction (also reads every pixel): pass 1 writes
  // 128x72 sub-tile means (8x8 sub-tiles per block, mean in rgb and the pixel count
  // in alpha, RGBA32F), pass 2 takes the count-weighted mean of each block's 64
  // sub-tiles. Same result as the single pass for any picture size, but 9216
  // fragments share the work instead of 144.
  unsigned fa = compile(GL_FRAGMENT_SHADER,
    "#version 330\n"
    "uniform sampler2D src;uniform ivec2 size;out vec4 color;\n"
    "void main(){\n"
    " ivec2 t=ivec2(gl_FragCoord.xy);ivec2 b=t/8,s=t%8;\n"
    " ivec2 blo=ivec2((b.x*size.x)/16,(b.y*size.y)/9),bhi=ivec2(((b.x+1)*size.x)/16,((b.y+1)*size.y)/9);\n"
    " ivec2 bs=bhi-blo;ivec2 lo=blo+(s*bs)/8,hi=blo+((s+1)*bs)/8;\n"
    " vec3 sum=vec3(0);float n=0.;\n"
    " for(int y=lo.y;y<hi.y;y++)for(int x=lo.x;x<hi.x;x++){sum+=texelFetch(src,ivec2(x,size.y-1-y),0).rgb;n+=1.;}\n"
    " color=vec4(n>0.?sum/n:vec3(0),n);}\n");
  unsigned fb = compile(GL_FRAGMENT_SHADER,
    "#version 330\n"
    "uniform sampler2D mid;out vec4 color;\n"
    "void main(){\n"
    " ivec2 b=ivec2(gl_FragCoord.xy);vec3 sum=vec3(0);float n=0.;\n"
    " for(int y=0;y<8;y++)for(int x=0;x<8;x++){vec4 v=texelFetch(mid,b*8+ivec2(x,y),0);sum+=v.rgb*v.a;n+=v.a;}\n"
    " vec3 m=sum/n;color=vec4(m,dot(m,vec3(.2126,.7152,.0722)));}\n");
  unsigned v2 = compile(GL_VERTEX_SHADER, "#version 330\nvoid main(){vec2 p=vec2((gl_VertexID<<1)&2,gl_VertexID&2);gl_Position=vec4(p*2.-1.,0,1);}");
  if (!fa || !fb || !v2) return -4;
  program2a = glCreateProgram_fn(); glAttachShader_fn(program2a, v2); glAttachShader_fn(program2a, fa); glLinkProgram_fn(program2a);
  program2b = glCreateProgram_fn(); glAttachShader_fn(program2b, v2); glAttachShader_fn(program2b, fb); glLinkProgram_fn(program2b);
  glDeleteShader_fn(v2); glDeleteShader_fn(fa); glDeleteShader_fn(fb);
  glGetProgramiv_fn(program2a, GL_LINK_STATUS, &ok);
  if (!ok) return -5;
  glGetProgramiv_fn(program2b, GL_LINK_STATUS, &ok);
  if (!ok) return -6;
  loc2a_src = glGetUniformLocation_fn(program2a, "src");
  loc2a_size = glGetUniformLocation_fn(program2a, "size");
  loc2b_src = glGetUniformLocation_fn(program2b, "mid");
  loc_size = glGetUniformLocation_fn(program, "size");
  loc_stride = glGetUniformLocation_fn(program, "stride");
  loc_src = glGetUniformLocation_fn(program, "src");
  glGenVertexArrays_fn(1, &vao);
  glGenTextures_fn(1, &target_tex);
  glBindTexture_fn(GL_TEXTURE_2D, target_tex);
  glTexImage2D_fn(GL_TEXTURE_2D, 0, GL_RGBA8, SCAN_BLOCKS_X, SCAN_BLOCKS_Y, 0, GL_RGBA, GL_UNSIGNED_BYTE, 0);
  glTexParameteri_fn(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
  glTexParameteri_fn(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
  glGenFramebuffers_fn(1, &target_fbo);
  glBindFramebuffer_fn(GL_FRAMEBUFFER, target_fbo);
  glFramebufferTexture2D_fn(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, target_tex, 0);
  int st = glCheckFramebufferStatus_fn(GL_FRAMEBUFFER) == GL_FRAMEBUFFER_COMPLETE ? 0 : -3;
  glGenTextures_fn(1, &mid_tex);
  glBindTexture_fn(GL_TEXTURE_2D, mid_tex);
  glTexImage2D_fn(GL_TEXTURE_2D, 0, GL_RGBA32F, SCAN_BLOCKS_X * 8, SCAN_BLOCKS_Y * 8, 0, GL_RGBA, GL_FLOAT, 0);
  glTexParameteri_fn(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
  glTexParameteri_fn(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
  glGenFramebuffers_fn(1, &mid_fbo);
  glBindFramebuffer_fn(GL_FRAMEBUFFER, mid_fbo);
  glFramebufferTexture2D_fn(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, mid_tex, 0);
  if (glCheckFramebufferStatus_fn(GL_FRAMEBUFFER) != GL_FRAMEBUFFER_COMPLETE) st = -7;
  glBindFramebuffer_fn(GL_FRAMEBUFFER, 0);
  glBindTexture_fn(GL_TEXTURE_2D, 0);
  if (st) return st;
  for (int side = 0; side < 2; side++) {
    memset(&rings[side], 0, sizeof(ring));
    for (int i = 0; i < ring_k; i++) {
      glGenBuffers_fn(1, &rings[side].s[i].pbo);
      glBindBuffer_fn(GL_PIXEL_PACK_BUFFER, rings[side].s[i].pbo);
      glBufferData_fn(GL_PIXEL_PACK_BUFFER, bytes, NULL, GL_STREAM_READ);
      if (scan_use_query) glGenQueries_fn(1, &rings[side].s[i].query);
    }
  }
  glBindBuffer_fn(GL_PIXEL_PACK_BUFFER, 0);
  ready = 1;
  return 0;
}

void scan_close(void) {
  if (!ready) return;
  for (int side = 0; side < 2; side++)
    for (int i = 0; i < ring_k; i++) {
      slot *s = &rings[side].s[i];
      if (s->fence) glDeleteSync_fn(s->fence);
      glDeleteBuffers_fn(1, &s->pbo);
      if (scan_use_query) glDeleteQueries_fn(1, &s->query);
    }
  glDeleteFramebuffers_fn(1, &target_fbo);
  glDeleteFramebuffers_fn(1, &mid_fbo);
  glDeleteTextures_fn(1, &target_tex);
  glDeleteTextures_fn(1, &mid_tex);
  glDeleteProgram_fn(program2a);
  glDeleteProgram_fn(program2b);
  glDeleteVertexArrays_fn(1, &vao);
  glDeleteProgram_fn(program);
  memset(rings, 0, sizeof(rings));
  scan_failed = 0;
  ready = 0;
}

int scan_pending(int side) { return rings[side & 1].count; }

// Free every pending slot without mapping it (a window ended or was cancelled and its
// pictures are discarded by generation). The fences are deleted, not waited for: any
// later write to a slot's buffer is ordered after the earlier one in the GL command
// stream. Returns how many slots were pending.
int scan_reset(int side) {
  ring *r = &rings[side & 1];
  int n = r->count;
  for (int i = 0; i < ring_k; i++) {
    if (r->s[i].fence) glDeleteSync_fn(r->s[i].fence);
    r->s[i].fence = NULL;
  }
  r->head = r->count = 0;
  return n;
}

// Reduce p's panel texture into a ring slot and start the asynchronous copy. Returns
// 1 when issued, 0 when every slot is pending (the picture is not measured and the
// caller records it as lost), < 0 on a GL error.
int scan_issue(int side, panel *p, unsigned long gen, long serial, int stride, int twopass) {
  ring *r = &rings[side & 1];
  if (scan_failed) return -2;
  if (r->count == ring_k) return 0;
  slot *s = &r->s[(r->head + r->count) % ring_k];
  while (glGetError_fn()) {} // errors left by other code are not ours
  glDisable_fn(GL_SCISSOR_TEST);
  glDisable_fn(GL_BLEND);
  glDisable_fn(GL_DEPTH_TEST);
  glDisable_fn(GL_FRAMEBUFFER_SRGB);
  glActiveTexture_fn(GL_TEXTURE0);
  glBindVertexArray_fn(vao);
  if (scan_use_query) glBeginQuery_fn(GL_TIME_ELAPSED, s->query);
  if (twopass) {
    glBindFramebuffer_fn(GL_FRAMEBUFFER, mid_fbo);
    glViewport_fn(0, 0, SCAN_BLOCKS_X * 8, SCAN_BLOCKS_Y * 8);
    glUseProgram_fn(program2a);
    glBindTexture_fn(GL_TEXTURE_2D, p->tex);
    glUniform1i_fn(loc2a_src, 0);
    glUniform2i_fn(loc2a_size, p->w, p->h);
    glDrawArrays_fn(GL_TRIANGLES, 0, 3);
    glBindFramebuffer_fn(GL_FRAMEBUFFER, target_fbo);
    glViewport_fn(0, 0, SCAN_BLOCKS_X, SCAN_BLOCKS_Y);
    glUseProgram_fn(program2b);
    glBindTexture_fn(GL_TEXTURE_2D, mid_tex);
    glUniform1i_fn(loc2b_src, 0);
    glDrawArrays_fn(GL_TRIANGLES, 0, 3);
  } else {
    glBindFramebuffer_fn(GL_FRAMEBUFFER, target_fbo);
    glViewport_fn(0, 0, SCAN_BLOCKS_X, SCAN_BLOCKS_Y);
    glUseProgram_fn(program);
    glBindTexture_fn(GL_TEXTURE_2D, p->tex);
    glUniform1i_fn(loc_src, 0);
    glUniform2i_fn(loc_size, p->w, p->h);
    glUniform1i_fn(loc_stride, stride < 1 ? 1 : stride);
    glDrawArrays_fn(GL_TRIANGLES, 0, 3);
  }
  if (scan_use_query) glEndQuery_fn(GL_TIME_ELAPSED);
  glBindBuffer_fn(GL_PIXEL_PACK_BUFFER, s->pbo);
  glReadPixels_fn(0, 0, SCAN_BLOCKS_X, SCAN_BLOCKS_Y, GL_RGBA, GL_UNSIGNED_BYTE, 0);
  glBindBuffer_fn(GL_PIXEL_PACK_BUFFER, 0);
  glBindTexture_fn(GL_TEXTURE_2D, 0);
  glUseProgram_fn(0);
  glBindVertexArray_fn(0);
  glBindFramebuffer_fn(GL_FRAMEBUFFER, 0);
  // Decide before the slot enters the ring: on an error nothing was queued, the
  // caller counts this picture as lost, and the failure is terminal.
  unsigned err = glGetError_fn();
  if (err) {
    scan_failed = 100 + (int)(err & 0xffff);
    return -1;
  }
  s->fence = glFenceSync_fn(GL_SYNC_GPU_COMMANDS_COMPLETE, 0);
  s->polled = 0;
  s->tag = (scan_tag){gen, serial, side, now()};
  r->count++;
  return 1;
}

// Poll the oldest pending slots without waiting. A signalled slot is mapped (its data
// is ready), copied out and freed. At most max slots are drained. Returns the number
// of slots removed from the ring (every one of them is in out), never a negative
// number: a wait or map failure stops the poll and sets the terminal scan_error with
// the failing slot left in place, and a failed unmap marks that sample valid = 0 (its
// bytes are not trustworthy) so the caller counts it lost. glClientWaitSync runs with
// timeout 0 always.
int scan_poll(int side, int max, scan_sample *out) {
  ring *r = &rings[side & 1];
  int n = 0;
  if (scan_failed) return 0;
  while (n < max && r->count > 0) {
    slot *s = &r->s[r->head];
    unsigned flags = s->polled ? 0 : GL_SYNC_FLUSH_COMMANDS_BIT;
    s->polled = 1;
    unsigned w = glClientWaitSync_fn(s->fence, flags, 0);
    if (w == GL_TIMEOUT_EXPIRED) break;
    if (w == GL_WAIT_FAILED) { scan_failed = 2; break; }
    glBindBuffer_fn(GL_PIXEL_PACK_BUFFER, s->pbo);
    void *m = glMapBufferRange_fn(GL_PIXEL_PACK_BUFFER, 0, bytes, GL_MAP_READ_BIT);
    if (!m) { glBindBuffer_fn(GL_PIXEL_PACK_BUFFER, 0); scan_failed = 3; break; }
    memcpy(out[n].rgba, m, bytes);
    out[n].valid = glUnmapBuffer_fn(GL_PIXEL_PACK_BUFFER) ? 1 : 0;
    glBindBuffer_fn(GL_PIXEL_PACK_BUFFER, 0);
    out[n].tag = s->tag;
    out[n].drained_at = now();
    out[n].gpu_ns = 0;
    if (scan_use_query) {
      GLuint64 ns = 0;
      glGetQueryObjectui64v_fn(s->query, GL_QUERY_RESULT, &ns);
      out[n].gpu_ns = (double)ns;
    }
    glDeleteSync_fn(s->fence);
    s->fence = NULL;
    r->head = (r->head + 1) % ring_k;
    r->count--;
    n++;
  }
  return n;
}

// Verification helpers (synchronous; never used in timed runs).
int scan_read_full(panel *p, unsigned char *b) {
  glBindFramebuffer_fn(GL_FRAMEBUFFER, p->fbo);
  glReadPixels_fn(0, 0, p->w, p->h, GL_RGBA, GL_UNSIGNED_BYTE, b);
  glBindFramebuffer_fn(GL_FRAMEBUFFER, 0);
  return glGetError_fn() ? -1 : 0;
}

double scan_now(void) { return now(); }
