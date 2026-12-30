// refine_rect: calls WebPAnimEncoderRefineRect of libwebp 1.6.0, the
// oracle of the sub-rectangles of the animation encoder (spike (b) of row
// 1.2 of the animation design, used by row 4.3). The function shrinks a
// rectangle of curr_canvas to the part that differs from prev_canvas, as
// WebPAnimEncoder does (exactly when lossless, within a tolerance from the
// quality when lossy), then snaps it to even offsets.
//
// usage: refine_rect prev.pam curr.pam lossless quality x y w h
//        refine_rect -batch
//        refine_rect -selftest
//        refine_rect -version
//
// The PAM files are RGBA (P7, TUPLTYPE RGB_ALPHA), as anim_raw writes
// them, of the same size; lossless is 0 or 1. It prints
//   ok R rect X Y W H
// where R is what the function returns (1, or 0 when it rejects the
// pictures) and X Y W H the rectangle it leaves.
//
// -batch reads cases from stdin until its end, and prints the same line
// for each, as soon as it has run the case. A case is a line of eight
// numbers,
//   W H lossless quality x y w h
// where quality is the bits of the float as 8 hex digits (so that no
// decimal conversion rounds it), followed by W*H*4 bytes of RGBA for
// prev_canvas and as many for curr_canvas, rows top to bottom. This is
// what the interop tests of package encoder (anim_rect_interop_test.go)
// write.
//
// -selftest runs the cases in kCases and prints the same line for each;
// it exits 1 if one is not what libwebp 1.6.0 gives. -version prints
// "encoder E mux M" with the versions of the libraries linked in. Exit
// status 2 is a usage or I/O error.
//
// The function is a global symbol of the static libwebpmux.a, but
// src/mux/animi.h, which declares it, is not installed (neither the
// libwebp-1.6.0-linux-* tarballs nor Homebrew have it) and the shared
// libwebpmux does not export it, so the prototype below is a copy of
// src/mux/animi.h:33-37 of 1.6.0, and the program links statically (L is
// a libwebp-1.6.0-linux-* tarball or Homebrew's /opt/homebrew):
//   cc -O2 -I"$L/include" refine_rect.c "$L/lib/libwebpmux.a"
//     "$L/lib/libwebp.a" "$L/lib/libsharpyuv.a" -lm -o refine_rect
// (one line).
//
// The result depends on how libwebp was compiled: QualityToMaxDiff
// computes 31 * (1 - val) + val in double, which a compiler may fuse into
// one multiply-add, as clang does by default on arm64 (Homebrew's libwebp
// on Apple silicon) and GCC may on aarch64. The tolerance then differs at
// a few qualities (2.25: 27 instead of 26; 30.25: 14 instead of 15). An
// x86-64 build does not fuse (no FMA in the baseline instruction set), and
// neither does the Go port; the vectors of the Go tests come from such a
// build. TestInteropRefineRect tells a fused oracle and then checks it
// against the fused formula instead.
//
// It is under testdata so that the go tool ignores it.
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "webp/encode.h"
#include "webp/mux.h"

int WebPAnimEncoderRefineRect(const struct WebPPicture* const prev_canvas,
                              const struct WebPPicture* const curr_canvas,
                              int is_lossless, float quality,
                              int* const x_offset, int* const y_offset,
                              int* const width, int* const height);

// ReadPAM reads an RGBA PAM file into pic (use_argb). Returns 0 on error.
static int ReadPAM(const char* path, WebPPicture* pic) {
  FILE* f = fopen(path, "rb");
  char line[256];
  int w = -1, h = -1, depth = -1, maxval = -1, ok = 0;
  uint8_t* rgba = NULL;
  if (!f) return 0;
  if (!fgets(line, sizeof(line), f) || strcmp(line, "P7\n")) goto End;
  while (fgets(line, sizeof(line), f) && strcmp(line, "ENDHDR\n")) {
    if (sscanf(line, "WIDTH %d", &w) == 1 || sscanf(line, "HEIGHT %d", &h) == 1 ||
        sscanf(line, "DEPTH %d", &depth) == 1 || sscanf(line, "MAXVAL %d", &maxval) == 1 ||
        !strcmp(line, "TUPLTYPE RGB_ALPHA\n")) {
      continue;
    }
    goto End;
  }
  if (w <= 0 || h <= 0 || w > 16383 || h > 16383 || depth != 4 || maxval != 255) goto End;
  rgba = malloc((size_t)w * h * 4);
  if (!rgba || fread(rgba, 4, (size_t)w * h, f) != (size_t)w * h || fgetc(f) != EOF) goto End;
  pic->use_argb = 1;
  pic->width = w;
  pic->height = h;
  ok = WebPPictureImportRGBA(pic, rgba, w * 4);
End:
  free(rgba);
  fclose(f);
  return ok;
}

// A self-test case: canvases of w x h pixels, all bg except the pixel at
// (px, py), which is fg in curr; the rectangle in; and libwebp 1.6.0's
// result.
typedef struct {
  const char* name;
  int prev_w, w, h;
  uint32_t bg, fg;  // ARGB
  int px, py, lossless;
  float quality;
  int rect[4];
  int want_ok, want[4];
} Case;

static const Case kCases[] = {
  // Pixel (5,3) changed: the 1x1 rectangle at (5,3), snapped to (4,2).
  {"lossless pixel", 8, 8, 6, 0x00000000, 0xffff0000, 5, 3, 1, 100, {0, 0, 8, 6}, 1, {4, 2, 2, 2}},
  // Off by one in green, alpha 255: similar at quality 75 (max diff 5).
  {"lossy similar", 8, 8, 6, 0xff646464, 0xff646564, 5, 3, 0, 75, {0, 0, 8, 6}, 1, {0, 0, 0, 0}},
  {"lossless same diff", 8, 8, 6, 0xff646464, 0xff646564, 5, 3, 1, 75, {0, 0, 8, 6}, 1, {4, 2, 2, 2}},
  // Off by 40: not similar even at quality 0 (max diff 31).
  {"lossy far", 8, 8, 6, 0xff646464, 0xff648c64, 5, 3, 0, 0, {0, 0, 8, 6}, 1, {4, 2, 2, 2}},
  // The rectangle in is clipped to the canvas first.
  {"clipped rect", 8, 8, 6, 0x00000000, 0xffff0000, 7, 5, 1, 100, {-3, -2, 20, 20}, 1, {6, 4, 2, 2}},
  // Nothing changed in the rectangle: the empty one.
  {"outside rect", 8, 8, 6, 0x00000000, 0xffff0000, 7, 5, 1, 100, {0, 0, 4, 4}, 1, {0, 0, 0, 0}},
  // Pictures of different sizes: rejected, the rectangle left as it was.
  {"size mismatch", 6, 8, 6, 0x00000000, 0xffff0000, 5, 3, 1, 100, {0, 0, 8, 6}, 0, {0, 0, 8, 6}},
};

static int MakeCanvas(WebPPicture* pic, int w, int h, uint32_t bg, uint32_t fg, int px, int py) {
  int x, y;
  WebPPictureInit(pic);
  pic->use_argb = 1;
  pic->width = w;
  pic->height = h;
  if (!WebPPictureAlloc(pic)) return 0;
  for (y = 0; y < h; ++y) {
    for (x = 0; x < w; ++x) pic->argb[y * pic->argb_stride + x] = (x == px && y == py) ? fg : bg;
  }
  return 1;
}

static int SelfTest(void) {
  size_t i;
  int failed = 0;
  for (i = 0; i < sizeof(kCases) / sizeof(kCases[0]); ++i) {
    const Case* c = &kCases[i];
    WebPPicture prev, curr;
    int r[4], ok;
    memcpy(r, c->rect, sizeof(r));
    if (!MakeCanvas(&prev, c->prev_w, c->h, c->bg, c->bg, -1, -1) ||
        !MakeCanvas(&curr, c->w, c->h, c->bg, c->fg, c->px, c->py)) {
      fprintf(stderr, "refine_rect: out of memory\n");
      return 2;
    }
    ok = WebPAnimEncoderRefineRect(&prev, &curr, c->lossless, c->quality, &r[0], &r[1], &r[2], &r[3]);
    printf("ok %d rect %d %d %d %d  # %s\n", ok, r[0], r[1], r[2], r[3], c->name);
    if (ok != c->want_ok || memcmp(r, c->want, sizeof(r))) {
      printf("  want ok %d rect %d %d %d %d\n", c->want_ok, c->want[0], c->want[1], c->want[2], c->want[3]);
      failed = 1;
    }
    WebPPictureFree(&prev);
    WebPPictureFree(&curr);
  }
  return failed;
}

// ImportRGBA fills pic (use_argb) with the w x h RGBA pixels in rgba.
static int ImportRGBA(WebPPicture* pic, int w, int h, const uint8_t* rgba) {
  WebPPictureInit(pic);
  pic->use_argb = 1;
  pic->width = w;
  pic->height = h;
  return WebPPictureImportRGBA(pic, rgba, w * 4);
}

// Batch runs the cases of stdin (see -batch above).
static int Batch(void) {
  char line[256];
  uint8_t* rgba = NULL;
  size_t cap = 0;
  int status = 0;
  while (fgets(line, sizeof(line), stdin)) {
    int w, h, lossless, r[4], ok;
    unsigned int qbits;
    float quality;
    size_t n;
    WebPPicture prev, curr;
    if (sscanf(line, "%d %d %d %x %d %d %d %d", &w, &h, &lossless, &qbits,
               &r[0], &r[1], &r[2], &r[3]) != 8 ||
        w <= 0 || h <= 0 || w > 16383 || h > 16383) {
      fprintf(stderr, "refine_rect: bad case line %s", line);
      status = 2;
      break;
    }
    memcpy(&quality, &qbits, sizeof(quality));
    n = (size_t)w * h * 4;
    if (2 * n > cap) {
      free(rgba);
      cap = 2 * n;
      rgba = malloc(cap);
      if (!rgba) {
        fprintf(stderr, "refine_rect: out of memory\n");
        status = 2;
        break;
      }
    }
    if (fread(rgba, 1, 2 * n, stdin) != 2 * n) {
      fprintf(stderr, "refine_rect: short case\n");
      status = 2;
      break;
    }
    if (!ImportRGBA(&prev, w, h, rgba) || !ImportRGBA(&curr, w, h, rgba + n)) {
      fprintf(stderr, "refine_rect: out of memory\n");
      status = 2;
      break;
    }
    ok = WebPAnimEncoderRefineRect(&prev, &curr, lossless, quality, &r[0], &r[1], &r[2], &r[3]);
    printf("ok %d rect %d %d %d %d\n", ok, r[0], r[1], r[2], r[3]);
    // Flushed at once, so that a test may write the next case from this
    // result.
    fflush(stdout);
    WebPPictureFree(&prev);
    WebPPictureFree(&curr);
  }
  free(rgba);
  if (fflush(stdout) != 0) status = 2;
  return status;
}

int main(int argc, char** argv) {
  WebPPicture prev, curr;
  int r[4], i, ok, lossless;
  if (argc == 2 && !strcmp(argv[1], "-selftest")) return SelfTest();
  if (argc == 2 && !strcmp(argv[1], "-batch")) return Batch();
  if (argc == 2 && !strcmp(argv[1], "-version")) {
    const int e = WebPGetEncoderVersion(), m = WebPGetMuxVersion();
    printf("encoder %d.%d.%d mux %d.%d.%d\n", e >> 16, (e >> 8) & 0xff, e & 0xff,
           m >> 16, (m >> 8) & 0xff, m & 0xff);
    return 0;
  }
  if (argc != 9) {
    fprintf(stderr, "usage: refine_rect prev.pam curr.pam lossless quality x y w h\n"
                    "       refine_rect -batch\n"
                    "       refine_rect -selftest\n"
                    "       refine_rect -version\n");
    return 2;
  }
  lossless = atoi(argv[3]);
  for (i = 0; i < 4; ++i) r[i] = atoi(argv[5 + i]);
  WebPPictureInit(&prev);
  WebPPictureInit(&curr);
  if (!ReadPAM(argv[1], &prev) || !ReadPAM(argv[2], &curr)) {
    fprintf(stderr, "refine_rect: cannot read %s or %s as RGBA PAM\n", argv[1], argv[2]);
    return 2;
  }
  ok = WebPAnimEncoderRefineRect(&prev, &curr, lossless, (float)atof(argv[4]), &r[0], &r[1], &r[2], &r[3]);
  printf("ok %d rect %d %d %d %d\n", ok, r[0], r[1], r[2], r[3]);
  WebPPictureFree(&prev);
  WebPPictureFree(&curr);
  return 0;
}
