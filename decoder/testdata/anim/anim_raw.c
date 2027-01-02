// anim_raw: dumps the raw canvases of libwebp's WebPAnimDecoder, the oracle
// of the animation decoder's tests (manifest.txt, TestInteropAnimManifest).
// Unlike anim_dump, it writes every pixel as WebPAnimDecoderGetNext returns
// it: anim_dump zeroes the RGB of pixels whose alpha is 0
// (CleanupTransparentPixels in examples/anim_util.c).
//
// usage: anim_raw [-premult] [-naive] [-mt] in.webp outdir
//        anim_raw -version
//
// It writes outdir/info.txt and one outdir/frame_NNNN.pam (RGBA, P7) per
// frame:
//   canvas W H, loop N, bgcolor 0xAARRGGBB, frames N, flags 0xF
//                       (WebPDemuxGetI)
//   iter N x X y Y w W h H dur D dispose 0|1 blend blend|noblend
//        has_alpha 0|1 size S
//                       one line per frame (WebPDemuxGetFrame/NextFrame)
//   out K ts T          frame K (from 0) and its timestamp, from GetNext
// or, at the first error, ends with demux_error (WebPDemux failed),
// animdec_new_error (WebPAnimDecoderNew failed) or getnext_error K (GetNext
// failed on frame K; the frames before it are written). frame_0000.pam is
// written before frame 1 (index 1) is decoded.
//
// -premult: MODE_rgbA instead of MODE_RGBA. -mt: use_threads. -naive: a
// spec-style compositor instead of WebPAnimDecoder (transparent start,
// dispose the previous rectangle, blend every pixel) to compare with.
//
// Exit status: 0 when every frame was decoded, 1 when libwebp rejected the
// file (info.txt says where), 2 on a usage or I/O error.
//
// Build it against libwebp 1.6.0 (L is a libwebp-1.6.0-linux-* tarball,
// as in CI, or Homebrew's /opt/homebrew):
//   cc -O2 -I"$L/include" anim_raw.c "$L/lib/libwebpdemux.a"
//     "$L/lib/libwebp.a" "$L/lib/libsharpyuv.a" -lm -o anim_raw
// (one line).
//
// The file is under testdata so that the go tool ignores it: a .c file in a
// package directory without cgo breaks the build when cgo is enabled.
// BlendNP is a copy of BlendPixelNonPremult in libwebp's
// src/demux/anim_decode.c (BSD-3-Clause, see the NOTICE file).
//
// anim_opts.c includes this file after defining ANIM_RAW_OPTIONS and the
// functions OptionsFlag (parses one of its extra flags) and OptionsApply
// (sets them in the WebPDecoderOptions of the frames).
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "webp/decode.h"
#include "webp/demux.h"

static int WritePAM(const char* path, const uint8_t* rgba, int w, int h) {
  FILE* f = fopen(path, "wb");
  int ok;
  if (!f) return 0;
  fprintf(f, "P7\nWIDTH %d\nHEIGHT %d\nDEPTH 4\nMAXVAL 255\nTUPLTYPE RGB_ALPHA\nENDHDR\n", w, h);
  ok = fwrite(rgba, 4, (size_t)w * h, f) == (size_t)w * h;
  return fclose(f) == 0 && ok;
}

// Copy of anim_decode.c BlendPixelNonPremult (little-endian).
static uint8_t BlendCh(uint32_t s, uint8_t sa, uint32_t d, uint8_t da, uint32_t scale, int sh) {
  const uint8_t sc = (s >> sh) & 0xff, dc = (d >> sh) & 0xff;
  const uint32_t u = sc * sa + dc * da;
  return (u * scale) >> 24;
}
static uint32_t BlendNP(uint32_t s, uint32_t d) {
  const uint8_t sa = s >> 24;
  if (sa == 0) return d;
  {
    const uint8_t da = d >> 24;
    const uint8_t dfa = (da * (256 - sa)) >> 8;
    const uint8_t ba = sa + dfa;
    const uint32_t scale = (1UL << 24) / ba;
    return BlendCh(s, sa, d, dfa, scale, 0) | (BlendCh(s, sa, d, dfa, scale, 8) << 8) |
           (BlendCh(s, sa, d, dfa, scale, 16) << 16) | ((uint32_t)ba << 24);
  }
}

static uint32_t CwMul(uint32_t pix, uint32_t scale) {
  uint32_t mask = 0x00FF00FF;
  uint32_t rb = ((pix & mask) * scale) >> 8;
  uint32_t ag = ((pix >> 8) & mask) * scale;
  return (rb & mask) | (ag & ~mask);
}
static uint32_t BlendP(uint32_t s, uint32_t d) { return s + CwMul(d, 256 - (s >> 24)); }

static int Fail(const char* what, const char* path) {
  fprintf(stderr, "anim_raw: %s %s\n", what, path);
  return 2;
}

int main(int argc, char** argv) {
  int premult = 0, naive = 0, mt = 0, i, rc = 0;
  const char *in = NULL, *outdir = NULL;
  for (i = 1; i < argc; ++i) {
    if (!strcmp(argv[i], "-premult")) premult = 1;
    else if (!strcmp(argv[i], "-naive")) naive = 1;
    else if (!strcmp(argv[i], "-mt")) mt = 1;
#ifdef ANIM_RAW_OPTIONS
    else if (OptionsFlag(argc, argv, &i)) {}
#endif
    else if (!strcmp(argv[i], "-version")) {
      const int d = WebPGetDecoderVersion(), m = WebPGetDemuxVersion();
      printf("decoder %d.%d.%d demux %d.%d.%d\n", d >> 16, (d >> 8) & 0xff, d & 0xff, m >> 16,
             (m >> 8) & 0xff, m & 0xff);
      return 0;
    } else if (!in) in = argv[i];
    else if (!outdir) outdir = argv[i];
    else {
      in = NULL;
      break;
    }
  }
  if (!in || !outdir) { fprintf(stderr, "usage: anim_raw [-premult] [-naive] [-mt] in.webp outdir\n"); return 2; }
  FILE* f = fopen(in, "rb");
  if (!f) return Fail("cannot open", in);
  if (fseek(f, 0, SEEK_END) != 0) return Fail("cannot seek", in);
  long n = ftell(f);
  if (n < 0 || fseek(f, 0, SEEK_SET) != 0) return Fail("cannot seek", in);
  uint8_t* buf = malloc(n > 0 ? (size_t)n : 1);
  if (!buf || fread(buf, 1, (size_t)n, f) != (size_t)n) return Fail("cannot read", in);
  fclose(f);
  WebPData data = { buf, (size_t)n };
  char path[4096];
  snprintf(path, sizeof(path), "%s/info.txt", outdir);
  FILE* info = fopen(path, "w");
  if (!info) return Fail("cannot create", path);
  WebPDemuxer* dmx = WebPDemux(&data);
  if (!dmx) { fprintf(stderr, "WebPDemux failed\n"); fprintf(info, "demux_error\n"); fclose(info); return 1; }
  const int cw = WebPDemuxGetI(dmx, WEBP_FF_CANVAS_WIDTH), ch = WebPDemuxGetI(dmx, WEBP_FF_CANVAS_HEIGHT);
  fprintf(info, "canvas %d %d\nloop %u\nbgcolor 0x%08x\nframes %u\nflags 0x%x\n", cw, ch,
          WebPDemuxGetI(dmx, WEBP_FF_LOOP_COUNT), WebPDemuxGetI(dmx, WEBP_FF_BACKGROUND_COLOR),
          WebPDemuxGetI(dmx, WEBP_FF_FRAME_COUNT), WebPDemuxGetI(dmx, WEBP_FF_FORMAT_FLAGS));
  WebPIterator it;
  if (WebPDemuxGetFrame(dmx, 1, &it)) {
    do {
      fprintf(info, "iter %d x %d y %d w %d h %d dur %d dispose %d blend %s has_alpha %d size %zu\n",
              it.frame_num, it.x_offset, it.y_offset, it.width, it.height, it.duration,
              it.dispose_method, it.blend_method == WEBP_MUX_BLEND ? "blend" : "noblend", it.has_alpha,
              it.fragment.size);
    } while (WebPDemuxNextFrame(&it));
    WebPDemuxReleaseIterator(&it);
  }
  if (!naive) {
    WebPAnimDecoderOptions o;
    WebPAnimDecoderOptionsInit(&o);
    o.color_mode = premult ? MODE_rgbA : MODE_RGBA;
    o.use_threads = mt;
    WebPAnimDecoder* dec = WebPAnimDecoderNew(&data, &o);
    if (!dec) { fprintf(info, "animdec_new_error\n"); fclose(info); return 1; }
#ifdef ANIM_RAW_OPTIONS
    OptionsApply(&dec->config.options);
#endif
    int k = 0;
    while (WebPAnimDecoderHasMoreFrames(dec)) {
      uint8_t* px; int ts;
      if (!WebPAnimDecoderGetNext(dec, &px, &ts)) { fprintf(info, "getnext_error %d\n", k); fclose(info); return 1; }
      fprintf(info, "out %d ts %d\n", k, ts);
      snprintf(path, sizeof(path), "%s/frame_%04d.pam", outdir, k++);
      if (!WritePAM(path, px, cw, ch)) return Fail("cannot write", path);
    }
    WebPAnimDecoderDelete(dec);
  } else {
    // Naive compositor: transparent start, dispose prev rect, blend every pixel.
    uint32_t* canvas = calloc((size_t)cw * ch, 4);
    int ts = 0, k = 0, pd = 0, px = 0, py = 0, pw = 0, ph = 0;
    if (!canvas) return Fail("out of memory for", in);
    if (!WebPDemuxGetFrame(dmx, 1, &it)) { fprintf(info, "decode_error 0\n"); fclose(info); return 1; }
    do {
      int w, h, x, y;
      if (pd == WEBP_MUX_DISPOSE_BACKGROUND)
        for (y = py; y < py + ph; ++y) memset(canvas + (size_t)y * cw + px, 0, (size_t)pw * 4);
      uint32_t* fr;
      {
        WebPDecoderConfig cfg;
        WebPInitDecoderConfig(&cfg);
        cfg.output.colorspace = premult ? MODE_rgbA : MODE_RGBA;
#ifdef ANIM_RAW_OPTIONS
        OptionsApply(&cfg.options);
#endif
        if (WebPDecode(it.fragment.bytes, it.fragment.size, &cfg) != VP8_STATUS_OK) { rc = 1; break; }
        w = cfg.output.width; h = cfg.output.height;
        fr = (uint32_t*)malloc((size_t)w * h * 4);
        if (fr) memcpy(fr, cfg.output.u.RGBA.rgba, (size_t)w * h * 4);
        WebPFreeDecBuffer(&cfg.output);
      }
      if (!fr) { rc = 1; break; }
      for (y = 0; y < h; ++y)
        for (x = 0; x < w; ++x) {
          uint32_t* d = canvas + (size_t)(it.y_offset + y) * cw + it.x_offset + x;
          const uint32_t s = fr[y * w + x];
          *d = (it.blend_method == WEBP_MUX_BLEND && (s >> 24) != 0xff) ? (premult ? BlendP(s, *d) : BlendNP(s, *d)) : s;
        }
      free(fr);
      ts += it.duration;
      fprintf(info, "out %d ts %d\n", k, ts);
      snprintf(path, sizeof(path), "%s/frame_%04d.pam", outdir, k++);
      if (!WritePAM(path, (uint8_t*)canvas, cw, ch)) return Fail("cannot write", path);
      pd = it.dispose_method; px = it.x_offset; py = it.y_offset; pw = it.width; ph = it.height;
    } while (WebPDemuxNextFrame(&it));
    if (rc) fprintf(info, "decode_error %d\n", k);
    WebPDemuxReleaseIterator(&it);
    free(canvas);
  }
  WebPDemuxDelete(dmx);
  if (fclose(info) != 0) return Fail("cannot write", "info.txt");
  free(buf);
  return rc;
}
