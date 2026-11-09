// SPDX-License-Identifier: GPL-3.0-or-later
// Throwaway spike code for issue #5. Not product code.
#define GL_GLEXT_PROTOTYPES 1
#include <GL/glcorearb.h>
#include <GLFW/glfw3.h>
#define GLFW_EXPOSE_NATIVE_WAYLAND
#include <GLFW/glfw3native.h>
#include <stdio.h>
#include <string.h>
#include "gl.h"

static GLFWwindow *win;
static GLuint prog, vao, query;
static GLint u_wipe, u_mode, u_a, u_b;

static const char *vs =
	"#version 330 core\n"
	"out vec2 uv;\n"
	"void main(){ vec2 p = vec2((gl_VertexID<<1)&2, gl_VertexID&2);\n"
	" uv = p; gl_Position = vec4(p*2.0-1.0, 0.0, 1.0); }\n";
// Nearest-texel copy: each output pixel takes exactly one source texel, so the
// composite adds no filtering or color math of its own.
static const char *fs =
	"#version 330 core\n"
	"in vec2 uv; out vec4 o;\n"
	"uniform sampler2D A; uniform sampler2D B; uniform float wipe; uniform int mode;\n"
	"void main(){ ivec2 p = ivec2(gl_FragCoord.xy);\n"
	" if (mode == 0) { ivec2 s = textureSize(A,0);\n"
	"   o = (uv.x < wipe) ? texelFetch(A, p, 0) : texelFetch(B, p, 0); }\n"
	" else { ivec2 s = textureSize(A,0); int half_w = s.x/2;\n"
	"   o = (uv.x < wipe) ? texelFetch(A, p, 0) : texelFetch(A, p + ivec2(half_w,0), 0); }\n"
	"}\n";

static GLuint shader(GLenum type, const char *src) {
	GLuint s = glCreateShader(type);
	glShaderSource(s, 1, &src, NULL);
	glCompileShader(s);
	GLint ok;
	glGetShaderiv(s, GL_COMPILE_STATUS, &ok);
	if (!ok) {
		char log[1024];
		glGetShaderInfoLog(s, sizeof log, NULL, log);
		fprintf(stderr, "shader: %s\n", log);
	}
	return s;
}

int fm_init(int w, int h, int visible) {
	if (!glfwInit()) return -1;
	glfwWindowHint(GLFW_CONTEXT_VERSION_MAJOR, 3);
	glfwWindowHint(GLFW_CONTEXT_VERSION_MINOR, 3);
	glfwWindowHint(GLFW_OPENGL_PROFILE, GLFW_OPENGL_CORE_PROFILE);
	glfwWindowHint(GLFW_VISIBLE, visible ? GLFW_TRUE : GLFW_FALSE);
	win = glfwCreateWindow(w, h, "frankenmux spike 5", NULL, NULL);
	if (!win) return -2;
	glfwMakeContextCurrent(win);
	glfwSwapInterval(visible ? 1 : 0);
	GLuint v = shader(GL_VERTEX_SHADER, vs), f = shader(GL_FRAGMENT_SHADER, fs);
	prog = glCreateProgram();
	glAttachShader(prog, v);
	glAttachShader(prog, f);
	glLinkProgram(prog);
	u_wipe = glGetUniformLocation(prog, "wipe");
	u_mode = glGetUniformLocation(prog, "mode");
	u_a = glGetUniformLocation(prog, "A");
	u_b = glGetUniformLocation(prog, "B");
	glGenVertexArrays(1, &vao);
	glGenQueries(1, &query);
	return 0;
}

void fm_shutdown(void) {
	glfwDestroyWindow(win);
	glfwTerminate();
}

int fm_target_new(fm_target *t, int w, int h, int fp16) {
	t->w = w;
	t->h = h;
	glGenTextures(1, &t->tex);
	glBindTexture(GL_TEXTURE_2D, t->tex);
	glTexImage2D(GL_TEXTURE_2D, 0, fp16 ? GL_RGBA16F : GL_RGBA8, w, h, 0, GL_RGBA, GL_UNSIGNED_BYTE, NULL);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
	glGenFramebuffers(1, &t->fbo);
	glBindFramebuffer(GL_FRAMEBUFFER, t->fbo);
	glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, t->tex, 0);
	int ok = glCheckFramebufferStatus(GL_FRAMEBUFFER) == GL_FRAMEBUFFER_COMPLETE;
	glBindFramebuffer(GL_FRAMEBUFFER, 0);
	return ok ? 0 : -1;
}

void fm_target_free(fm_target *t) {
	glDeleteFramebuffers(1, &t->fbo);
	glDeleteTextures(1, &t->tex);
}

// Rows are returned top-down: mpv renders with flip_y=0, so image row 0 is FBO row 0.
void fm_read(fm_target *t, int y0, int rows, uint8_t *buf) {
	glBindFramebuffer(GL_FRAMEBUFFER, t->fbo);
	glPixelStorei(GL_PACK_ALIGNMENT, 1);
	glReadPixels(0, y0, t->w, rows, GL_RGBA, GL_UNSIGNED_BYTE, buf);
	glBindFramebuffer(GL_FRAMEBUFFER, 0);
}

void fm_composite(fm_target *a, fm_target *b, fm_target *out, float wipe, int mode) {
	glBindFramebuffer(GL_FRAMEBUFFER, out->fbo);
	glViewport(0, 0, out->w, out->h);
	glDisable(GL_BLEND);
	glDisable(GL_SCISSOR_TEST);
	glUseProgram(prog);
	glActiveTexture(GL_TEXTURE0);
	glBindTexture(GL_TEXTURE_2D, a->tex);
	glActiveTexture(GL_TEXTURE1);
	glBindTexture(GL_TEXTURE_2D, b ? b->tex : a->tex);
	glUniform1i(u_a, 0);
	glUniform1i(u_b, 1);
	glUniform1f(u_wipe, wipe);
	glUniform1i(u_mode, mode);
	glBindVertexArray(vao);
	glDrawArrays(GL_TRIANGLES, 0, 3);
	glBindVertexArray(0);
	glUseProgram(0);
	glActiveTexture(GL_TEXTURE0);
	glBindFramebuffer(GL_FRAMEBUFFER, 0);
}

void fm_present(fm_target *out) {
	int w, h;
	glfwGetFramebufferSize(win, &w, &h);
	glBindFramebuffer(GL_READ_FRAMEBUFFER, out->fbo);
	glBindFramebuffer(GL_DRAW_FRAMEBUFFER, 0);
	// mpv rendered top-down; flip while blitting to the window.
	glBlitFramebuffer(0, 0, out->w, out->h, 0, h, w, 0, GL_COLOR_BUFFER_BIT, GL_NEAREST);
	glBindFramebuffer(GL_FRAMEBUFFER, 0);
	glfwSwapBuffers(win);
}

void fm_finish(void) { glFinish(); }
int fm_should_close(void) { return glfwWindowShouldClose(win); }
void fm_poll(void) { glfwPollEvents(); }

void fm_gpu_begin(void) { glBeginQuery(GL_TIME_ELAPSED, query); }
uint64_t fm_gpu_end(void) {
	glEndQuery(GL_TIME_ELAPSED);
	GLuint64 ns = 0;
	glGetQueryObjectui64v(query, GL_QUERY_RESULT, &ns);
	return ns;
}

static void *proc(void *ctx, const char *name) {
	(void)ctx;
	return (void *)glfwGetProcAddress(name);
}

mpv_render_context *fm_mpv_render_create(mpv_handle *h, int *err) {
	mpv_opengl_init_params gl = {.get_proc_address = proc};
	mpv_render_param params[] = {
		{MPV_RENDER_PARAM_API_TYPE, MPV_RENDER_API_TYPE_OPENGL},
		{MPV_RENDER_PARAM_OPENGL_INIT_PARAMS, &gl},
		{MPV_RENDER_PARAM_WL_DISPLAY, glfwGetWaylandDisplay()},
		{0},
	};
	if (!glfwGetWaylandDisplay()) params[2].type = 0;
	mpv_render_context *r = NULL;
	*err = mpv_render_context_create(&r, h, params);
	return r;
}

int fm_mpv_render(mpv_render_context *r, fm_target *t) {
	mpv_opengl_fbo fbo = {.fbo = (int)t->fbo, .w = t->w, .h = t->h};
	int flip = 0, block = 0;
	mpv_render_param params[] = {
		{MPV_RENDER_PARAM_OPENGL_FBO, &fbo},
		{MPV_RENDER_PARAM_FLIP_Y, &flip},
		{MPV_RENDER_PARAM_BLOCK_FOR_TARGET_TIME, &block},
		{0},
	};
	return mpv_render_context_render(r, params);
}
