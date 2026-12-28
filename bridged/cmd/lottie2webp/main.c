// lottie2webp: one animated sticker (Lottie JSON) on stdin, an animated WebP on stdout. Exit 1: no picture.
//
// A sticker comes from a stranger, so this is a process of its own with nothing but its three open files: after reading
// it can open no other, and its memory and time end at LIMIT_BYTES and LIMIT_SECONDS. hachi-bridged runs it
// (bridged/internal/mediacache/webform.go) and keeps the sticker as a file when it fails.
//
//   cc -O2 -o lottie2webp main.c -lrlottie -lwebpmux -lwebp -lm         (rlottie: MIT, libwebp: BSD-3-Clause)
//
// That is the image's; build.sh makes the self-hosted inbox's, with the libraries inside it.
#define _GNU_SOURCE
#include <math.h>
#include <sched.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/resource.h>
#ifdef __APPLE__
#include <mach/mach.h>
#include <pthread.h>
#include <unistd.h>
#endif

#include <rlottie_capi.h>
#include <webp/encode.h>
#include <webp/mux.h>

enum { SIDE = 256, FPS = 25, MAX_FRAMES = 250, MAX_INPUT = 4 << 20, LIMIT_SECONDS = 10 };
#define LIMIT_BYTES ((rlim_t)384 << 20)

static void limit(int what, rlim_t max) {
	struct rlimit l = {max, max};
	setrlimit(what, &l);
}

#ifdef __APPLE__
// macOS does not hold a process to RLIMIT_AS: this thread ends it at the same size.
static void *watch(void *unused) {
	for (;; usleep(2000)) {
		task_vm_info_data_t info;
		mach_msg_type_number_t count = TASK_VM_INFO_COUNT;
		if (task_info(mach_task_self(), TASK_VM_INFO, (task_info_t)&info, &count) || info.phys_footprint > LIMIT_BYTES) _exit(1);
	}
	return unused;
}
#endif

int main(void) {
#ifdef __APPLE__
	pthread_t watcher;
	if (pthread_create(&watcher, NULL, watch, NULL)) return 1;
#endif
#ifdef __linux__
	// One processor: rlottie starts a thread, with its memory, for every one it sees.
	cpu_set_t one;
	CPU_ZERO(&one);
	CPU_SET(sched_getcpu(), &one);
	sched_setaffinity(0, sizeof one, &one);
#endif
	limit(RLIMIT_CORE, 0);
	limit(RLIMIT_CPU, LIMIT_SECONDS);
	limit(RLIMIT_AS, LIMIT_BYTES);
	char *json = malloc(MAX_INPUT + 1);
	if (!json) return 1;
	size_t n = fread(json, 1, MAX_INPUT + 1, stdin);
	if (n == 0 || n > MAX_INPUT) return 1;
	json[n] = 0;
	limit(RLIMIT_NOFILE, 3);

	Lottie_Animation *sticker = lottie_animation_from_data(json, "sticker", "");
	if (!sticker) return 1;
	size_t total = lottie_animation_get_totalframe(sticker);
	double seconds = lottie_animation_get_duration(sticker);
	if (total == 0 || !(seconds > 0 && seconds < 3600)) return 1;
	// A long sticker keeps its length and gets fewer frames a second.
	size_t frames = (size_t)fmin(fmin(ceil(seconds * FPS), MAX_FRAMES), (double)total);

	WebPAnimEncoderOptions options;
	WebPConfig config;
	WebPPicture picture;
	if (!WebPAnimEncoderOptionsInit(&options) || !WebPConfigInit(&config) || !WebPPictureInit(&picture)) return 1;
	config.quality = 70;
	config.method = 2;
	picture.use_argb = 1;
	picture.width = picture.height = SIDE;
	WebPAnimEncoder *encoder = WebPAnimEncoderNew(SIDE, SIDE, &options);
	if (!encoder) return 1;
	static uint32_t drawn[SIDE * SIDE];
	for (size_t i = 0; i < frames; i++) {
		lottie_animation_render(sticker, i * total / frames, drawn, SIDE, SIDE, SIDE * sizeof *drawn);
		if (!WebPPictureAlloc(&picture)) return 1;
		for (size_t p = 0; p < SIDE * SIDE; p++) {
			// rlottie multiplies the colours by the alpha, WebP does not.
			uint32_t alpha = drawn[p] >> 24, pixel = alpha << 24;
			for (int shift = 0; alpha && shift < 24; shift += 8) {
				uint32_t colour = (drawn[p] >> shift & 255) * 255 / alpha;
				pixel |= (colour > 255 ? 255 : colour) << shift;
			}
			picture.argb[p / SIDE * picture.argb_stride + p % SIDE] = pixel;
		}
		if (!WebPAnimEncoderAdd(encoder, &picture, (int)(i * seconds * 1000 / frames), &config)) return 1;
		WebPPictureFree(&picture);
	}
	WebPData webp;
	WebPDataInit(&webp);
	if (!WebPAnimEncoderAdd(encoder, NULL, (int)(seconds * 1000), NULL) || !WebPAnimEncoderAssemble(encoder, &webp)) return 1;
	return fwrite(webp.bytes, 1, webp.size, stdout) != webp.size || fflush(stdout) != 0;
}
