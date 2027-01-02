// blendvec: writes blend_vectors.txt, the vectors of libwebp 1.6.0's
// non-premultiplied blending (WebPAnimDecoder in MODE_RGBA) that
// TestBlendVectors checks the Go kernels against.
//
// usage: blendvec > blend_vectors.txt
//
// TestInteropBlendVectors (blend_interop_test.go, -tags interop) builds
// and runs it, and requires its output to equal the committed file byte
// for byte. Build it by hand with
//   cc -O2 -Wall -Wextra blendvec.c -o blendvec
// It needs no libwebp: BlendPixelNonPremult and the functions it calls
// are static in libwebp's src/demux/anim_decode.c, so they are copied
// below verbatim from libwebp 1.6.0 (BSD-3-Clause, see the NOTICE file),
// for a little-endian machine. The vectors are those of the design's
// tools/blendcheck.c, which runs the same functions, plus an exhaustive
// table.
//
// The file is under testdata so that the go tool ignores it: a .c file in
// a package directory without cgo breaks the build when cgo is enabled.
#include <assert.h>
#include <stdint.h>
#include <stdio.h>

// ---- copied from libwebp 1.6.0 src/demux/anim_decode.c ----

#define CHANNEL_SHIFT(i) ((i) * 8)

// Blend a single channel of 'src' over 'dst', given their alpha channel values.
// 'src' and 'dst' are assumed to be NOT pre-multiplied by alpha.
static uint8_t BlendChannelNonPremult(uint32_t src, uint8_t src_a,
                                      uint32_t dst, uint8_t dst_a,
                                      uint32_t scale, int shift) {
  const uint8_t src_channel = (src >> shift) & 0xff;
  const uint8_t dst_channel = (dst >> shift) & 0xff;
  const uint32_t blend_unscaled = src_channel * src_a + dst_channel * dst_a;
  assert(blend_unscaled < (1ULL << 32) / scale);
  return (blend_unscaled * scale) >> CHANNEL_SHIFT(3);
}

// Blend 'src' over 'dst' assuming they are NOT pre-multiplied by alpha.
static uint32_t BlendPixelNonPremult(uint32_t src, uint32_t dst) {
  const uint8_t src_a = (src >> CHANNEL_SHIFT(3)) & 0xff;

  if (src_a == 0) {
    return dst;
  } else {
    const uint8_t dst_a = (dst >> CHANNEL_SHIFT(3)) & 0xff;
    // This is the approximate integer arithmetic for the actual formula:
    // dst_factor_a = (dst_a * (255 - src_a)) / 255.
    const uint8_t dst_factor_a = (dst_a * (256 - src_a)) >> 8;
    const uint8_t blend_a = src_a + dst_factor_a;
    const uint32_t scale = (1UL << 24) / blend_a;

    const uint8_t blend_r = BlendChannelNonPremult(
        src, src_a, dst, dst_factor_a, scale, CHANNEL_SHIFT(0));
    const uint8_t blend_g = BlendChannelNonPremult(
        src, src_a, dst, dst_factor_a, scale, CHANNEL_SHIFT(1));
    const uint8_t blend_b = BlendChannelNonPremult(
        src, src_a, dst, dst_factor_a, scale, CHANNEL_SHIFT(2));
    assert(src_a + dst_factor_a < 256);

    return ((uint32_t)blend_r << CHANNEL_SHIFT(0)) |
           ((uint32_t)blend_g << CHANNEL_SHIFT(1)) |
           ((uint32_t)blend_b << CHANNEL_SHIFT(2)) |
           ((uint32_t)blend_a << CHANNEL_SHIFT(3));
  }
}

// Blend 'num_pixels' in 'src' over 'dst' assuming they are NOT pre-multiplied
// by alpha.
static void BlendPixelRowNonPremult(uint32_t* const src,
                                    const uint32_t* const dst, int num_pixels) {
  int i;
  for (i = 0; i < num_pixels; ++i) {
    const uint8_t src_alpha = (src[i] >> CHANNEL_SHIFT(3)) & 0xff;
    if (src_alpha != 0xff) {
      src[i] = BlendPixelNonPremult(src[i], dst[i]);
    }
  }
}

// ---- end of the copy ----

// The channel values of the exhaustive table: every (src, dst) pair of
// them in each channel. Pixel p of a row has pair p in red, pair p + 1/3
// of the pairs in green and pair p + 2/3 in blue (modulo the count).
static const uint8_t kSample[] = {0,   1,   2,   3,   4,   63,  64,  65,
                                  127, 128, 129, 191, 200, 253, 254, 255};
#define NUM_SAMPLE ((int)(sizeof(kSample) / sizeof(kSample[0])))
#define NUM_PAIRS (NUM_SAMPLE * NUM_SAMPLE)
#define ROW_PIXELS NUM_PAIRS

static uint32_t Pixel(int r, int g, int b, int a) {
  return (uint32_t)r | (uint32_t)g << 8 | (uint32_t)b << 16 | (uint32_t)a << 24;
}

// 64-bit FNV-1a.
static uint64_t Fnv(uint64_t h, uint8_t b) {
  return (h ^ b) * 0x100000001b3ULL;
}

static void Vector(const char* what, uint32_t src, uint32_t dst) {
  uint32_t out = src;
  BlendPixelRowNonPremult(&out, &dst, 1);
  printf("vector 0x%08x 0x%08x 0x%08x %s\n", src, dst, out, what);
}

int main(void) {
  int sa, da, i;
  printf("# The non-premultiplied blending of libwebp 1.6.0's WebPAnimDecoder\n");
  printf("# (BlendPixelRowNonPremult, src/demux/anim_decode.c), as\n");
  printf("# testdata/blendvec.c writes it; TestInteropBlendVectors checks that.\n");
  printf("#\n");
  printf("# vector SRC DST OUT WHAT\n");
  printf("#     SRC blended over DST gives OUT; pixels are 0xAABBGGRR\n");
  printf("# check NAME VALUE\n");
  printf("#     a property counted over every (src alpha, dst alpha)\n");
  printf("# sample V...\n");
  printf("#     the channel values of the table: every (src, dst) pair of\n");
  printf("#     them in each channel: for n values, pair k is\n");
  printf("#     (V[k / n], V[k %% n]), and pixel p of a row has pair p in\n");
  printf("#     red, pair p + n*n/3 in green and pair p + 2*n*n/3 in blue\n");
  printf("#     (modulo n*n, divisions rounded down), %d pixels\n", ROW_PIXELS);
  printf("# sa A fnv1a64 HEX\n");
  printf("#     for src alpha A: for each dst alpha from 0 to 255, the row of\n");
  printf("#     those pixels blended over the row of their dst pixels;\n");
  printf("#     64-bit FNV-1a of the bytes of all 256 rows (R, G, B, A)\n");

  Vector("same colour over opaque", 0x80646464u, 0xff646464u);
  Vector("translucent over transparent", 0x37c8c8c8u, 0x00000000u);
  Vector("alpha 64 (pow2) over transparent", 0x40c8c8c8u, 0x00000000u);
  Vector("alpha 0 src over (rgb,a0) dst", 0x00112233u, 0x00aabbccu);
  Vector("translucent over translucent", 0x80ff0000u, 0x8000ff00u);
  Vector("a1 over opaque", 0x01ffffffu, 0xff000000u);
  Vector("a254 over opaque", 0xfe000000u, 0xffffffffu);
  Vector("opaque src replaces dst", Pixel(1, 2, 3, 255), Pixel(9, 8, 7, 6));
  Vector("a1 over transparent", Pixel(255, 128, 1, 1), Pixel(7, 7, 7, 0));
  Vector("a128 over a1", Pixel(10, 20, 30, 128), Pixel(250, 240, 230, 1));

  {
    // blendcheck.c's two properties: blend_a never exceeds 255, and an
    // opaque dst stays opaque.
    int overflow = 0, opaque_kept = 1;
    for (sa = 1; sa < 256; ++sa) {
      for (da = 0; da < 256; ++da) {
        const uint8_t dfa = (da * (256 - sa)) >> 8;
        if (sa + dfa > 255) ++overflow;
      }
    }
    for (sa = 1; sa < 255; ++sa) {
      if ((BlendPixelNonPremult((uint32_t)sa << 24, 0xff000000u) >> 24) != 255) {
        opaque_kept = 0;
      }
    }
    printf("check blend_a_overflow %d\n", overflow);
    printf("check opaque_kept %d\n", opaque_kept);
  }

  printf("sample");
  for (i = 0; i < NUM_SAMPLE; ++i) printf(" %d", kSample[i]);
  printf("\n");
  for (sa = 0; sa < 256; ++sa) {
    uint64_t h = 0xcbf29ce484222325ULL;
    for (da = 0; da < 256; ++da) {
      uint32_t src[ROW_PIXELS], dst[ROW_PIXELS];
      int p;
      for (p = 0; p < ROW_PIXELS; ++p) {
        int c[3][2], j;
        for (j = 0; j < 3; ++j) {
          const int k = (p + j * NUM_PAIRS / 3) % NUM_PAIRS;
          c[j][0] = kSample[k / NUM_SAMPLE];
          c[j][1] = kSample[k % NUM_SAMPLE];
        }
        src[p] = Pixel(c[0][0], c[1][0], c[2][0], sa);
        dst[p] = Pixel(c[0][1], c[1][1], c[2][1], da);
      }
      BlendPixelRowNonPremult(src, dst, ROW_PIXELS);
      for (p = 0; p < ROW_PIXELS; ++p) {
        for (i = 0; i < 4; ++i) h = Fnv(h, (uint8_t)(src[p] >> (8 * i)));
      }
    }
    printf("sa %d fnv1a64 %016llx\n", sa, (unsigned long long)h);
  }
  return 0;
}
