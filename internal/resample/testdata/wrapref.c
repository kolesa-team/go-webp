// wrapref: runs libwebp 1.6.0's WebPRescaler on generated rows, the oracle
// of wrapCases in wrap_test.go (rescales where the 32-bit accumulators of
// libwebp's rescaler wrap, lose precision, or where its NEON or SSE2 rows
// differ from its portable C ones), or on a raw RGBA picture.
//
// usage: wrapref c|simd < cases
//
// Each line of the input is "sw sh dw dh ch pattern seed": a rescale of
// sw x sh pixels of ch channels to dw x dh. The rows come from pattern,
// every row anew, with a xorshift32 generator seeded with
// seed * 2654435761 + 1 before the first row:
//   0: every byte is seed (0..255)
//   1: random bytes, the top byte of each xorshift32 value
//   2: random 0 or 255, from the top bit of each value
//   3: random 250..255, (top byte % 6) + 250
//   4: byte i of the row is byte i % ch of seed, little-endian (seed
//      0xAABBGGRR gives RGBA pixels RR GG BB AA)
// For each line it prints the FNV-1a 64-bit hash of every output byte in
// hex and, when the output has at most 64 bytes, a space and the bytes in
// hex. "c" runs the portable C row functions (WebPRescaler*_C), as dwebp
// -noasm on x86 does; "simd" runs the NEON rows on arm64 and the SSE2 rows
// on x86, the ones dwebp picks by default.
//
// usage: wrapref rgba sw sh dw dh < in.rgba > out.rgba
//
// Scales the raw RGBA picture on the input, sw x sh (a PAM file without
// its header, such as anim_raw's frame_0000.pam), to dw x dh as
// libwebp's lossless decoder does (vp8l_dec.c, EmitRescaledRowsRGBA and
// Export): each row premultiplied with WebPMultARGBRow_C, rescaled with
// the C rows, each output row unpremultiplied. It prints the raw RGBA
// output. This is the oracle of the posters of scaleWrapCases in
// decoder/scale_wrap_test.go, whose canvases are too wide for a still
// picture. It assumes a little-endian host, where the uint32 of an RGBA
// pixel holds alpha in its top byte, as WebPMultARGBRow_C wants.
//
// The struct and the row functions are global symbols of the static
// libwebp.a, but src/utils/rescaler_utils.h and src/dsp/dsp.h, which
// declare them, are not installed, so the declarations below are copies
// of those of 1.6.0, and the program links statically (L is a
// libwebp-1.6.0-linux-* tarball or Homebrew's /opt/homebrew):
//   cc -O2 wrapref.c "$L/lib/libwebp.a" "$L/lib/libsharpyuv.a" -lm -lpthread
//     -o wrapref
// (one line). Exit status 2 is a usage, allocation or input error.
// It is under testdata so that the go tool ignores it.
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

// src/utils/rescaler_utils.h of 1.6.0.
typedef uint32_t rescaler_t;
typedef struct WebPRescaler WebPRescaler;
struct WebPRescaler {
  int x_expand;
  int y_expand;
  int num_channels;
  uint32_t fx_scale;
  uint32_t fy_scale;
  uint32_t fxy_scale;
  int y_accum;
  int y_add, y_sub;
  int x_add, x_sub;
  int src_width, src_height;
  int dst_width, dst_height;
  int src_y, dst_y;
  uint8_t* dst;
  int dst_stride;
  rescaler_t *irow, *frow;
};
int WebPRescalerInit(WebPRescaler* const rescaler, int src_width,
                     int src_height, uint8_t* const dst, int dst_width,
                     int dst_height, int dst_stride, int num_channels,
                     rescaler_t* const work);
int WebPRescalerImport(WebPRescaler* const rescaler, int num_rows,
                       const uint8_t* src, int src_stride);
void WebPRescalerExportRow(WebPRescaler* const wrk);  // src/dsp/dsp.h

// src/dsp/dsp.h of 1.6.0.
typedef void (*WebPRescalerImportRowFunc)(WebPRescaler* const wrk,
                                          const uint8_t* src);
typedef void (*WebPRescalerExportRowFunc)(WebPRescaler* const wrk);
extern WebPRescalerImportRowFunc WebPRescalerImportRowExpand;
extern WebPRescalerImportRowFunc WebPRescalerImportRowShrink;
extern WebPRescalerExportRowFunc WebPRescalerExportRowExpand;
extern WebPRescalerExportRowFunc WebPRescalerExportRowShrink;
void WebPRescalerImportRowExpand_C(WebPRescaler* const wrk, const uint8_t* src);
void WebPRescalerImportRowShrink_C(WebPRescaler* const wrk, const uint8_t* src);
void WebPRescalerExportRowExpand_C(WebPRescaler* const wrk);
void WebPRescalerExportRowShrink_C(WebPRescaler* const wrk);
void WebPRescalerDspInitSSE2(void);
void WebPRescalerDspInitNEON(void);
void WebPMultARGBRow_C(uint32_t* const ptr, int width, int inverse);

// UseCRows replaces the rows that WebPRescalerInit, through
// WebPRescalerDspInit, picks once with the portable C ones.
static void UseCRows(void) {
  WebPRescalerImportRowExpand = WebPRescalerImportRowExpand_C;
  WebPRescalerImportRowShrink = WebPRescalerImportRowShrink_C;
  WebPRescalerExportRowExpand = WebPRescalerExportRowExpand_C;
  WebPRescalerExportRowShrink = WebPRescalerExportRowShrink_C;
}

static uint32_t rng;

static uint32_t Next(void) {  // xorshift32
  rng ^= rng << 13;
  rng ^= rng >> 17;
  rng ^= rng << 5;
  return rng;
}

static void GenRow(uint8_t* row, long n, long ch, long pattern,
                   uint32_t seed) {
  long i;
  for (i = 0; i < n; ++i) {
    switch (pattern) {
      case 0: row[i] = (uint8_t)seed; break;
      case 1: row[i] = (uint8_t)(Next() >> 24); break;
      case 2: row[i] = (Next() >> 31) ? 255 : 0; break;
      case 3: row[i] = (uint8_t)(250 + (Next() >> 24) % 6); break;
      default: row[i] = (uint8_t)(seed >> (8 * (i % ch))); break;
    }
  }
}

// Rgba is "wrapref rgba".
static int Rgba(long sw, long sh, long dw, long dh) {
  WebPRescaler r;
  rescaler_t* const work = calloc(2 * (size_t)dw * 4, sizeof(*work));
  uint32_t* const src = malloc((size_t)sw * 4);
  uint32_t* const dst = malloc((size_t)dw * 4);
  long y = 0;
  if (work == NULL || src == NULL || dst == NULL) return 2;
  if (!WebPRescalerInit(&r, (int)sw, (int)sh, (uint8_t*)dst, (int)dw,
                        (int)dh, 0, 4, work)) {
    return 2;
  }
  UseCRows();
  for (;;) {
    while (r.dst_y < r.dst_height && r.y_accum <= 0) {
      WebPRescalerExportRow(&r);
      WebPMultARGBRow_C(dst, (int)dw, 1);
      if (fwrite(dst, 4, (size_t)dw, stdout) != (size_t)dw) return 2;
    }
    if (y >= sh) break;
    if (fread(src, 4, (size_t)sw, stdin) != (size_t)sw) return 2;
    WebPMultARGBRow_C(src, (int)sw, 0);
    WebPRescalerImport(&r, 1, (const uint8_t*)src, 0);
    ++y;
  }
  free(work);
  free(src);
  free(dst);
  return 0;
}

int main(int argc, char** argv) {
  long sw, sh, dw, dh, ch, pattern;
  unsigned long seed;
  int simd;
  if (argc == 6 && !strcmp(argv[1], "rgba")) {
    sw = atol(argv[2]);
    sh = atol(argv[3]);
    dw = atol(argv[4]);
    dh = atol(argv[5]);
    if (sw <= 0 || sh <= 0 || dw <= 0 || dh <= 0) return 2;
    return Rgba(sw, sh, dw, dh);
  }
  if (argc != 2 || (strcmp(argv[1], "c") && strcmp(argv[1], "simd"))) {
    fprintf(stderr,
            "usage: wrapref c|simd < cases\n"
            "       wrapref rgba sw sh dw dh < in.rgba > out.rgba\n");
    return 2;
  }
  simd = !strcmp(argv[1], "simd");
  while (scanf("%ld %ld %ld %ld %ld %ld %lu", &sw, &sh, &dw, &dh, &ch,
               &pattern, &seed) == 7) {
    WebPRescaler r;
    rescaler_t* const work = calloc(2 * (size_t)dw * ch, sizeof(*work));
    uint8_t* const src = malloc((size_t)sw * ch);
    uint8_t* const dst = malloc((size_t)dw * ch);
    uint64_t h = 0xcbf29ce484222325ull;
    uint8_t small[64];
    long nsmall = 0, y = 0, i;
    if (work == NULL || src == NULL || dst == NULL) return 2;
    rng = (uint32_t)seed * 2654435761u + 1;
    if (!WebPRescalerInit(&r, (int)sw, (int)sh, dst, (int)dw, (int)dh, 0,
                          (int)ch, work)) {
      return 2;
    }
    UseCRows();
    if (simd) {
#if defined(__aarch64__) || defined(__ARM_NEON)
      WebPRescalerDspInitNEON();
#else
      WebPRescalerDspInitSSE2();
#endif
    }
    for (;;) {
      // WebPRescalerHasPendingOutput; the stride of 0 keeps r.dst on dst.
      while (r.dst_y < r.dst_height && r.y_accum <= 0) {
        WebPRescalerExportRow(&r);
        for (i = 0; i < dw * ch; ++i) {
          h = (h ^ dst[i]) * 1099511628211ull;
          if (nsmall < (long)sizeof(small)) small[nsmall++] = dst[i];
        }
      }
      if (y >= sh) break;
      GenRow(src, sw * ch, ch, pattern, (uint32_t)seed);
      WebPRescalerImport(&r, 1, src, 0);
      ++y;
    }
    printf("%016llx", (unsigned long long)h);
    if (dw * dh * ch <= 64) {
      printf(" ");
      for (i = 0; i < nsmall; ++i) printf("%02x", small[i]);
    }
    printf("\n");
    free(work);
    free(src);
    free(dst);
  }
  return 0;
}
