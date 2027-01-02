// anim_opts: anim_raw with the per-frame decoding options that
// WebPAnimDecoderOptions does not have (spike (a) of row 1.2 of the
// animation design). WebPAnimDecoder decodes every frame with the
// WebPDecoderConfig it keeps in its struct, set up once in
// WebPAnimDecoderNew with color_mode and use_threads only; the struct is
// private to src/demux/anim_decode.c. This file includes anim_decode.c
// itself, so it can reach the config and set more options in it after
// WebPAnimDecoderNew; libwebpdemux.a then supplies only the demuxer.
//
// usage: anim_opts [anim_raw's flags] [-nofancy] [-nofilter] [-dither N]
//                  [-alpha_dither] in.webp outdir
//        anim_opts -version
//
// The flags are those of dwebp: no_fancy_upsampling, bypass_filtering,
// dithering_strength N (0-100) and alpha_dithering_strength 100. The output
// is anim_raw's (see anim_raw.c); without the new flags it is the same, so
// TestInteropAnimManifest passes with ANIM_RAW naming anim_opts.
//
// Build it against the libwebp 1.6.0 source tree (SRC, from
// libwebp-1.6.0.tar.gz: for src/demux/anim_decode.c and src/utils/utils.h)
// and its libraries (L: the source tree's build, a libwebp-1.6.0-linux-*
// tarball or Homebrew's /opt/homebrew):
//   cc -O2 -I"$SRC" -I"$SRC/src" anim_opts.c "$L/lib/libwebpdemux.a"
//     "$L/lib/libwebp.a" "$L/lib/libsharpyuv.a" -lm -o anim_opts
// (one line).
// It links statically: WebPSafeCalloc and WebPSafeFree, which
// anim_decode.c calls, are not exported by the shared libwebp.
#include <stdlib.h>
#include <string.h>

#include "src/demux/anim_decode.c"

#define ANIM_RAW_OPTIONS

static int no_fancy, no_filter, dither, alpha_dither;

// OptionsFlag parses argv[*i] if it is one of the flags above.
static int OptionsFlag(int argc, char** argv, int* i) {
  if (!strcmp(argv[*i], "-nofancy")) {
    no_fancy = 1;
  } else if (!strcmp(argv[*i], "-nofilter")) {
    no_filter = 1;
  } else if (!strcmp(argv[*i], "-alpha_dither")) {
    alpha_dither = 100;
  } else if (!strcmp(argv[*i], "-dither") && *i + 1 < argc) {
    dither = atoi(argv[++*i]);
  } else {
    return 0;
  }
  return 1;
}

// OptionsApply sets the flags in the options every frame is decoded with.
static void OptionsApply(WebPDecoderOptions* o) {
  o->no_fancy_upsampling = no_fancy;
  o->bypass_filtering = no_filter;
  o->dithering_strength = dither;
  o->alpha_dithering_strength = alpha_dither;
}

#include "anim_raw.c"
