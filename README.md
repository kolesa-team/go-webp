![logo](test_data/images/logo.jpg)
# go-webp

[![Release](https://img.shields.io/github/v/release/kolesa-team/go-webp)](https://github.com/kolesa-team/go-webp/releases/latest)
[![Go Reference](https://pkg.go.dev/badge/github.com/kolesa-team/go-webp/v2.svg)](https://pkg.go.dev/github.com/kolesa-team/go-webp/v2)
[![CI](https://github.com/kolesa-team/go-webp/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/kolesa-team/go-webp/actions/workflows/ci.yml?query=branch%3Amaster)
[![Coverage](https://raw.githubusercontent.com/kolesa-team/go-webp/badges/.badges/master/coverage.svg)](https://kolesa-team.github.io/go-webp/)
[![Go version](https://img.shields.io/github/go-mod/go-version/kolesa-team/go-webp)](go.mod)
[![License: MIT](https://img.shields.io/github/license/kolesa-team/go-webp)](LICENSE)
[![Mentioned in Awesome Go](https://awesome.re/mentioned-badge.svg)](https://github.com/avelino/awesome-go)

WebP encoder and decoder written in Go — **no cgo**, no libwebp; the only
dependency outside the standard library is `golang.org/x/sys` (CPU feature
detection). On arm64 and amd64 the hot loops run as assembly (NEON on
arm64; SSE4.1, AVX2 or AVX-512 on amd64, picked at run time), with results
identical to the pure Go code that other architectures and `-tags purego`
builds use (see [Assembly and the `purego` tag](#assembly-and-the-purego-tag)).

- Lossy (VP8) and lossless (VP8L) encoding and decoding.
- Alpha channel for lossy images (`ALPH` chunk, raw or compressed, with
  filtering and level quantization) and the extended `VP8X` container.
- Decoder output is **bit-exact with libwebp 1.6** (`dwebp`), including fancy
  upsampling, `NoFancyUpsampling`, `BypassFiltering`, dithering, alpha
  dithering, cropping and flipping. Scaling uses libwebp's rescaler
  (bit-exact with its portable C version, also where its 32-bit
  arithmetic overflows: see [Running on a server](#running-on-a-server)).
- Encoder follows libwebp's algorithms (segmentation, RD-optimised mode
  decision, trellis quantization, LZ77/color cache/meta-Huffman for lossless),
  but the bytes are not identical to `cwebp`'s. Measured against cwebp 1.6.0
  at the same settings (`go test -tags interop -run VsCwebp -v
  ./internal/vp8enc`, two test photos, quality 10–100): lossy methods 4 and 6
  are within −0.8%…+0.3% of cwebp's size at the same PSNR (±0.01 dB);
  method 0 files are 0.1–9% smaller (up to 41% at quality 100) at a PSNR
  within 0.05 dB. Lossless output is the same size as cwebp's at level 6
  and 1.2% larger at level 0 on the benchmark photo (see below).
- Streaming decoder working one macroblock row at a time, pooled scratch
  buffers, zero copies for the common "decode the whole picture" case;
  `DecodeInto` reuses the caller's output buffer, and `NewDecoderBytes`
  decodes an input already in memory without copying it.
- Optional helper goroutines (`UseThreads`, `ThreadLevel`) from one
  process-wide budget, with output identical to the single-goroutine one.
- Works everywhere Go does, including `CGO_ENABLED=0`, cross compilation and
  scratch/distroless containers.

An animated WebP decodes to its poster, the first frame on a transparent
canvas; v1 and v2.0.x to v2.2.x reported `VP8_STATUS_UNSUPPORTED_FEATURE`.
`decoder.AnimationDecoder` returns every frame, by default byte for byte as
libwebp's `WebPAnimDecoder`, and `encoder.AnimationEncoder` writes an
animation from full-canvas frames (see [Animated WebP](#animated-webp)).

## Install
```bash
go get github.com/kolesa-team/go-webp/v2
```

Requires Go 1.27 or newer. The only other module it pulls in is
`golang.org/x/sys`, which amd64 builds use to read the CPU's features; no C
toolchain or system library is needed.

The cgo/libwebp based v1 remains available at tag `v1.0.6` (module path
`github.com/kolesa-team/go-webp`).

## Examples

#### Decode:
```go
package main

import (
	"image/jpeg"
	"log"
	"os"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/webp"
)

func main() {
	file, err := os.Open("test_data/images/m4_q75.webp")
	if err != nil {
		log.Fatalln(err)
	}
	defer file.Close()

	img, err := webp.Decode(file, &decoder.Options{})
	if err != nil {
		log.Fatalln(err)
	}

	if err := os.MkdirAll("example", 0o755); err != nil {
		log.Fatalln(err)
	}
	output, err := os.Create("example/output_decode.jpg")
	if err != nil {
		log.Fatalln(err)
	}

	if err := jpeg.Encode(output, img, &jpeg.Options{Quality: 75}); err != nil {
		output.Close()
		log.Fatalln(err)
	}
	if err := output.Close(); err != nil {
		log.Fatalln(err)
	}
}
```

From the repository root:
```bash
go run ./_examples/decode
```

Importing `github.com/kolesa-team/go-webp/v2/webp` also registers the format
with the standard library, so `image.Decode` and `image.DecodeConfig` work on
WebP files. A program that also links in `golang.org/x/image/webp`, imported
anywhere in it, gets that package's decoder from them instead: both register
`webp` with the same magic string, `image` uses the first registered format
that matches, and Go initializes `golang.org/x/image/webp` first. The order
of initialization follows from the import paths and the imports of the
packages, not from the order or the place of the import declarations. Call
`webp.Decode` directly to decode with go-webp in such a program.

#### Encode
```go
package main

import (
	"image/jpeg"
	"log"
	"os"

	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/webp"
)

func main() {
	file, err := os.Open("test_data/images/source.jpg")
	if err != nil {
		log.Fatalln(err)
	}
	defer file.Close()

	img, err := jpeg.Decode(file)
	if err != nil {
		log.Fatalln(err)
	}

	options, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	if err != nil {
		log.Fatalln(err)
	}

	if err := os.MkdirAll("example", 0o755); err != nil {
		log.Fatalln(err)
	}
	output, err := os.Create("example/output_encode.webp")
	if err != nil {
		log.Fatalln(err)
	}

	if err := webp.Encode(output, img, options); err != nil {
		output.Close()
		log.Fatalln(err)
	}
	if err := output.Close(); err != nil {
		log.Fatalln(err)
	}
}
```

From the repository root:
```bash
go run ./_examples/encode
```

Lossless: `encoder.NewLosslessEncoderOptions(encoder.PresetDefault, level)`
with `level` from 0 (fastest) to 9 (smallest), like `cwebp -z`.

To keep an ICC profile, EXIF or XMP (since v2.3.0), set
`options.Metadata = &utils.Metadata{ICCProfile: icc, EXIF: exif, XMP: xmp}`
before encoding: the encoder copies the bytes, and an empty slice writes
no chunk. `Metadata()` of a `decoder.Decoder` returns those chunks of a
file, still or animated, as new copies. Neither side converts colors
with the profile.

#### Decode into a reused buffer
```go
var img *image.NRGBA // nil: the first decode allocates it
for _, data := range files {
	dec, err := decoder.NewDecoderBytes(data, nil) // data is not copied
	if err != nil {
		return err
	}
	if img, err = dec.DecodeInto(img); err != nil {
		return err
	}
	process(img) // before the next decode overwrites it
}
```

`(*decoder.Decoder).DecodeInto(dst)` and `webp.DecodeInto(r, dst, options)`,
and their `DecodeIntoContext` forms (see [Cancellation](#cancellation)),
decode like `Decode`, but into `dst`:

- `dst` is raw memory: its previous `Rect` and `Stride` are ignored. When
  `cap(dst.Pix) >= 4*w*h` for the output size `w`x`h` (after crop and
  scale), the pixels are written in place, with no allocation and no
  clearing (for an animated file whose first frame does not cover the
  canvas, the pixels around it are set to transparent black: the poster
  is the first frame on a transparent canvas); otherwise a new buffer is
  allocated. When `dst.Pix` shares
  memory with the `data` of `NewDecoderBytes`, only its bytes before
  `data` count, so that `data` is never written to.
- On success `dst.Rect` is `(0,0)-(w,h)`, `dst.Stride` is `4*w`, the
  capacity of a reused buffer is kept, and the returned image is `dst`
  itself. A nil `dst` behaves like `Decode`.
- On error the fields of `dst` are unchanged, but its bytes may have been
  partly overwritten.
- Do not pass a `SubImage`, and do not use `dst` from other goroutines
  during the call.

`decoder.NewDecoderBytes(data, options)` is `decoder.NewDecoder` for a
picture already in memory: it checks `data` the same way, with the same
errors, but the decoder reads `data` itself, where `NewDecoder` (and so
`webp.DecodeInto`) first copies the whole input. Once `dst` has grown to
the output size, `NewDecoderBytes` and `DecodeInto` together allocate a
few hundred bytes per picture instead of about the size of the file
(Apple M5 Pro, v2.3.0: 66 059 → 432 bytes for `m4_q75.webp`,
74 528 → 752 for the lossy+alpha logo, 90 592 → 432 for the lossless
logo; 2 allocations fewer; `UseThreads` adds up to 3 KB for its
goroutines). The decoder never writes to `data` but reads it again on
every decode (`Decode`, `DecodeInto`, `DecodeYCbCr` and their variants,
`Metadata`, `Animation`, and the `Next` and `NextContext` calls of the
`AnimationDecoder`s that `Animation` makes), so do not modify `data`
until the last of these calls has returned; several decoders, on any
goroutines, may read the same `data` at once. Then it can be reused, for
example for the next picture: decoded images never share memory with it.

#### Decode to Y'CbCr
`(*decoder.Decoder).DecodeYCbCr()` returns the 4:2:0 planes of a lossy
picture as an `*image.YCbCr` (1.5 bytes per pixel, no conversion to RGB);
`DecodeNYCbCrA()` adds the alpha plane (`*image.NYCbCrA`, 2.5 bytes per
pixel; all 0xff for an opaque picture).

- The samples are those of the VP8 stream (BT.601 limited range), the same
  as libwebp's `WebPDecodeYUV` / `dwebp -yuv` and as
  `golang.org/x/image/webp`. Colors computed through `image.YCbCr`'s color
  model therefore differ slightly from the RGB of `Decode`, which also
  upsamples the chroma smoothly.
- `Crop` (top-left corner rounded down to even coordinates), `Flip` (each
  plane mirrored), `BypassFiltering`, `DitheringStrength`,
  `AlphaDitheringStrength` (for `DecodeNYCbCrA`) and `UseThreads` apply;
  `Scale` is refused with `VP8_STATUS_INVALID_PARAM`.
- Lossless pictures and animations (since v2.3.0 also a truncated or
  damaged animation), and pictures with alpha for `DecodeYCbCr`, are
  refused with `VP8_STATUS_UNSUPPORTED_FEATURE`: check `GetFeatures()`
  first.
- A lossy encode of the result (`webp.Encode`, `encoder.NewEncoder`) takes
  the planes without a conversion to RGB (see [Migrating from
  v1](#migrating-from-v1)) but reads them, like the `image` package, as
  full-range Y'CbCr: the colors come out in a narrower range (black as 16,
  white as 235; a photo loses about 14% of its contrast), as they did
  through RGB before. To re-encode a picture without that loss, decode it
  to `*image.NRGBA`.

#### Cancellation
In an `http.Handler`, with a deadline for the whole request:
```go
deadline := time.Now().Add(2 * time.Second)
ctx, cancel := context.WithDeadline(req.Context(), deadline)
defer cancel()
// ctx stops DecodeContext between two Reads of the body; the read deadline
// ends a Read that waits for a client that stopped sending.
http.NewResponseController(w).SetReadDeadline(deadline)
img, err := webp.DecodeContext(ctx, req.Body, nil)
// errors.Is(err, context.DeadlineExceeded) once the deadline has passed,
// or os.ErrDeadlineExceeded if the read deadline ended a Read of the body
// before ctx was done
err = webp.EncodeContext(ctx, w, img, options)
```

- Decoding: `(*decoder.Decoder).DecodeContext(ctx)` and
  `DecodeIntoContext(ctx, dst)`, `webp.DecodeContext(ctx, r, options)`
  and `webp.DecodeIntoContext(ctx, r, dst, options)` check `ctx` between
  batches of output rows (at most 16 rows; a lossless picture reads its
  headers first). The error satisfies `errors.Is(err, context.Canceled)`
  (or `context.DeadlineExceeded`) and carries the status
  `VP8_STATUS_USER_ABORT`; the two `webp` functions return `ctx.Err()`
  itself when `ctx` is already done before `r` is read.
- `webp.DecodeContext` and `webp.DecodeIntoContext` also check `ctx`
  before each `Read` of `r`: once `ctx` is done they stop reading, with
  the same error. A `Read` already blocked in `r` is not interrupted, so
  bound the read at its source too: a read deadline as above for a
  request body, which works over HTTP/1.x and HTTP/2 (closing the body
  when `ctx` is done does not help over HTTP/1.x, where `Close` of a
  `net/http` request body waits for the pending `Read`), a request made
  with `ctx` (`http.NewRequestWithContext`) for a response body.
  `decoder.NewDecoder` reads its input without a context: to check
  `GetFeatures()` before decoding, or to decode to Y'CbCr, with a read
  that `ctx` stops, read the input yourself (or through a reader that
  checks `ctx` before each `Read`) and pass it to
  `decoder.NewDecoderBytes`, which does not copy it.
- Encoding: `(*encoder.Encoder).EncodeContext(ctx, w)` and
  `webp.EncodeContext(ctx, w, src, options)` check `ctx` about once per
  macroblock row (lossy) and between passes, search rows and work chunks
  (lossless), on helper goroutines too. They return `ctx.Err()` itself (not
  wrapped) and write nothing to `w`. The conversion of the source by
  `NewEncoder` and the RGB to Y'CbCr conversion are not interruptible; a
  lossless `webp.EncodeContext` of a source other than an `*image.NRGBA`,
  which converts it as it encodes (see below), checks `ctx` every 16 rows
  of that conversion too.
- Helper goroutines have exited when these functions return. With a
  `context.Background()` there is no overhead.

#### Releasing an encoder
`encoder.NewEncoder` copies every source that is not an `*image.NRGBA`
(as v1 did). `(*encoder.Encoder).Release()` hands that copy back to internal
pools for later encoders, within the encoders' buffer budget (see [Running
on a server](#running-on-a-server)); afterwards `Encode` and
`EncodeContext` return `encoder.ErrReleased`. `Release` waits for encodes
running on other goroutines, may be called more than once and is safe on a
nil `*Encoder`.
Calling it is optional: otherwise the garbage collector reclaims the copy
like any other memory once the `Encoder` is unreachable, as with v1; only
`Release` lets later encoders reuse it. `webp.Encode` and
`webp.EncodeContext` release automatically; a lossless one takes no copy
at all and converts the source straight into the encoder's working image,
which saves 4 bytes per pixel (48 MB for a 12 MP picture). (`Encoder` now
holds a `sync.RWMutex`: use it through a pointer, as `NewEncoder` returns
it; `go vet` reports copies.)

#### Telling errors apart
`decoder.StatusCode(err)` (also `webp.StatusCode`) returns the libwebp
status code that an error carries, and `ok == false` for an error without
one, such as an error of the reader: a network failure does not look like a
broken file. An error carries a code when it, or an error it wraps, has a
method `StatusCode() utils.VP8StatusCode`; the decoder's errors show their
code in their text (`cannot decode picture: VP8_STATUS_BITSTREAM_ERROR`,
`decoder: frame 3: VP8_STATUS_BITSTREAM_ERROR` from `AnimationDecoder`),
except `ErrEmptyInput` and `decoder.ErrReleased`. `Encoder`'s errors keep
v1's texts, which show none (below); those of `AnimationEncoder` show
their code (`VP8_STATUS_INVALID_PARAM: frame duration -1s (must be in
[0, 16777215ms])`).
For a service, check the rows in this order; the first that matches
decides:

```go
img, err := webp.DecodeContext(ctx, body, nil)
code, ok := webp.StatusCode(err)
switch {
case err == nil:
case errors.Is(err, webp.ErrLimitExceeded):
	// The input is larger than Options.Limits allows (VP8_STATUS_OUT_OF_MEMORY).
	// Deterministic, do not retry; a 413 or 422.
case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
	// The client went away, or the time is up.
case errors.As(err, new(*http.MaxBytesError)):
	// 413: the body is larger than http.MaxBytesReader allows.
case errors.Is(err, os.ErrDeadlineExceeded):
	// The read deadline ended a Read of the body.
case errors.Is(err, webp.ErrEmptyInput):
	// No data at all.
case !ok:
	// Any other error of the reader (network).
case code == utils.Vp8StatusOutOfMemory:
	// The output exceeds the allocation cap, or the alpha chunk (ALPH) is
	// too short or its header cannot be read: libwebp reports both as
	// OUT_OF_MEMORY, with the same text. Deterministic, do not retry; not
	// a 413.
default:
	// A truncated, broken or unsupported file, or invalid options (below).
}
```

| Situation | How to tell | Code |
|---|---|---|
| input larger than `Options.Limits` allows (`MaxPixels`: the area of the picture, or of the canvas of an animation; also through `image.Decode`, which uses the default limits, unless `golang.org/x/image/webp` is linked in and decodes instead: then no `*decoder.LimitError`, see [Decode](#decode). `MaxFrames` and `MaxTotalPixels`: the frames of an animation and the pixels they make, from `Decoder.Animation` and `decoder.NewAnimationDecoder` only) | `errors.Is(err, webp.ErrLimitExceeded)` (the same error as `decoder.ErrLimitExceeded`); `errors.As` to a `*decoder.LimitError` gives the limit, the value and the bound (`cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.MaxPixels (4294901760 > 268435456)`, or `Limits.MaxFrames` and `Limits.MaxTotalPixels` in the same form). Deterministic: answer 413 or 422 and do not retry. Check it first: its code is that of the allocation cap | `VP8_STATUS_OUT_OF_MEMORY` |
| `ctx` cancelled or past its deadline | `errors.Is(err, context.Canceled)`, `errors.Is(err, context.DeadlineExceeded)` | `VP8_STATUS_USER_ABORT` once reading or decoding has started (`cannot decode picture: VP8_STATUS_USER_ABORT: context canceled`), also when the `Read` that saw it returned an error or `io.EOF`; none from `webp.DecodeContext` and `webp.DecodeIntoContext` when `ctx` is done before the call, and from `EncodeContext` and `AddFrameContext`: they return `ctx.Err()` itself. The cause given to `context.WithCancelCause` is not part of the error: see `context.Cause(ctx)` |
| body larger than `http.MaxBytesReader` allows | `errors.As(err, new(*http.MaxBytesError))`; answer 413. Only for a body that starts as a WebP file with valid headers: any other is refused before the limit, as a broken file | none |
| read deadline (`http.ResponseController.SetReadDeadline`) | `errors.Is(err, os.ErrDeadlineExceeded)` | none |
| empty input (`NewDecoder`, `NewDecoderBytes`, the `webp` decode functions, `webp.DecodeConfig`, `webp.GetFeatures`) | `errors.Is(err, decoder.ErrEmptyInput)` (the same error as `webp.ErrEmptyInput`); its text is `data is empty`, as in v1 | `VP8_STATUS_NOT_ENOUGH_DATA` |
| `AnimationEncoder` failed (`NewAnimationEncoder`, `AddFrame`, `AddFrameContext`, `Encode`, `EncodeContext`) | `StatusCode`; the text shows the code. An invalid argument reads `VP8_STATUS_INVALID_PARAM: ...`, the failed encode of a frame `encoder: frame N: ...` (N is the number of earlier `AddFrame` and `AddFrameContext` calls that succeeded, a frame merged into the previous one included: calls that returned an error do not count) and that of the still picture `Encode` codes `encoder: still picture: ...`, each followed by the cause. `encoder: frame N: VP8_STATUS_OUT_OF_MEMORY: animation too large (its file would exceed N bytes)` means that the frame would take the file past the RIFF size limit (about 4 GiB, and 2 GiB - 64 KiB on 32-bit platforms and wasm), not that memory ran out: deterministic, do not retry | the code shown (`VP8_STATUS_OUT_OF_MEMORY` past the RIFF size limit) |
| encoder used after `Release`, or `Next` and `NextContext` of a released `AnimationDecoder` | `errors.Is(err, encoder.ErrReleased)`, `errors.Is(err, decoder.ErrReleased)`; a bug of the caller, not of the input | none |
| encode failed (`Encode`, `EncodeContext` and the `Encoder` methods, and `NewEncoder` for an `Options.Metadata` that no file can hold; the text is `cannot encode webppicture`, as in v1, and shows no code) | `StatusCode` gives the code of the cause, which `errors.Unwrap` returns. `VP8_STATUS_OUT_OF_MEMORY` here means that the picture needs too many coefficient tokens (near the maximum size, noise-like content, high quality), not the decoder's allocation cap | the cause's code (`VP8_STATUS_INVALID_PARAM` for a file over the RIFF size limit with its metadata), or none (a dimension out of range, an invalid `AlphaCompression`) |
| output larger than the allocation cap (`Scale`; 16 GiB on 64-bit targets, just under 2 GiB on 32-bit ones and wasm), or an alpha chunk (ALPH) too short or with a header that cannot be read (a small, broken file) | `StatusCode`; deterministic, do not retry; not a 413. libwebp reports both as `VP8_STATUS_OUT_OF_MEMORY`, and the text is `cannot decode picture: VP8_STATUS_OUT_OF_MEMORY` for both: neither the code nor the text tells them apart | `VP8_STATUS_OUT_OF_MEMORY` |
| animation to `DecodeYCbCr` or `DecodeNYCbCrA` | check `GetFeatures().HasAnimation` first | `VP8_STATUS_UNSUPPORTED_FEATURE` |
| truncated file | `StatusCode` | `VP8_STATUS_NOT_ENOUGH_DATA` |
| broken file, or not WebP at all (from a stream, reading stops at the first bytes that show it, so a later error of the reader is not seen) | `StatusCode` | `VP8_STATUS_BITSTREAM_ERROR` |
| invalid options (`Crop` outside the picture, `Scale` with `DecodeYCbCr`, a field of `Options.Limits` negative other than `decoder.NoLimit`; for `Animation` and `NewAnimationDecoder` also a `Crop` or `Scale` with one size set or a negative size) | `StatusCode` | `VP8_STATUS_INVALID_PARAM` |
| any other error of the reader (network) | returned as it is: `ok == false` after the rows above | none |

`Encoder` keeps v1's texts: `cannot validate config` for invalid
options (`NewEncoder`), without a code, and `cannot encode webppicture` for
a failed encode (also from `NewEncoder`, for an `Options.Metadata` that no
file can hold), which unwraps (`errors.Unwrap`) to the detailed cause:
`StatusCode` reports the code of that cause, if it has one, although the
text shows none.

## Animated WebP

Since v2.3.0 every call that decodes a single image returns the poster of
an animated file: the first frame placed at its offset on a transparent
black image of the canvas size, which is the first image libwebp's
`WebPAnimDecoder` gives. Tell animated files apart with
`GetFeatures().HasAnimation`, not by an error.

| Entry point | Still file | Animation, v2.0.x to v2.2.x | Animation, since v2.3.0 |
|---|---|---|---|
| `image.Decode` | `*image.NRGBA`; when `golang.org/x/image/webp` is linked in, its result | `VP8_STATUS_UNSUPPORTED_FEATURE`; `webp: invalid format` when `golang.org/x/image/webp` is linked in | the poster, an `*image.NRGBA` of the canvas size; `webp: invalid format` when `golang.org/x/image/webp` is linked in, since `image.Decode` then uses it (see [Decode](#decode)) |
| `webp.Decode`, `webp.DecodeInto`, `webp.DecodeContext`, `webp.DecodeIntoContext`; `Decode`, `DecodeInto`, `DecodeContext`, `DecodeIntoContext` of a `Decoder` from `NewDecoder` or `NewDecoderBytes` | `*image.NRGBA` | `VP8_STATUS_UNSUPPORTED_FEATURE` | the poster; options below |
| `image.DecodeConfig`, `webp.DecodeConfig` | size of the picture, `color.RGBAModel`; when `golang.org/x/image/webp` is linked in, `image.DecodeConfig` gives its result: the size, and `color.YCbCrModel`, `color.NYCbCrAModel` or `color.NRGBAModel` (see [Decode](#decode)) | size of the canvas | the same, which is the size `webp.Decode` returns without `Crop` and `Scale`; no limit applies to `webp.DecodeConfig`, nor to `image.DecodeConfig` unless `golang.org/x/image/webp` is linked in: a canvas larger than `MaxPixels` is reported, and `webp.Decode` refuses it with an error that wraps a `*decoder.LimitError` |
| `webp.GetFeatures` (reads the headers only) | size, alpha, format | canvas size, `HasAnimation`, `Format` undefined | the same; `Background` is zero; `HasAlpha` is the VP8X flag: the poster may be transparent even when it is false |
| `GetFeatures` of a `Decoder` | the same | the same | the same, and `Background` is the color of the ANIM chunk |
| `DecodeYCbCr`, `DecodeNYCbCrA` | the Y'CbCr planes of a lossy picture | `VP8_STATUS_UNSUPPORTED_FEATURE` (a truncated one: `VP8_STATUS_NOT_ENOUGH_DATA`; some chunk layouts: `VP8_STATUS_BITSTREAM_ERROR`) | `VP8_STATUS_UNSUPPORTED_FEATURE` for every file `GetFeatures` reports as animated, truncated or damaged ones included: a composited picture has no Y'CbCr form |
| `NewDecoder`, `NewDecoderBytes` | success | success | the same verdict; no limit applies |

The poster:

- is refused exactly when libwebp refuses the file in
  `WebPAnimDecoderNew` (its demuxer: the chunk layout, the bitstream
  headers and the bounds of every frame) or in the decoding of the first
  frame. A file shorter than its RIFF header says gives
  `VP8_STATUS_NOT_ENOUGH_DATA`, the other refusals of the demuxer
  `VP8_STATUS_BITSTREAM_ERROR`, and the first frame the code of its
  decoder. The compressed data of the later frames is not read, so damage
  there does not matter. With `Crop`, damage to the first frame outside
  the cropped area may go unnoticed, as for still pictures.
- takes `Crop`, `Scale` and `Flip` on the canvas (`Crop` is not rounded to
  even coordinates, `Scale` works on premultiplied RGBA as for lossless
  pictures, and filtering is not bypassed when scaling), and the other
  options on the first frame. A `Crop` or `Scale` with a zero size is
  ignored, as for still pictures.
- fails with an error that wraps a `*decoder.LimitError` (find it with
  `errors.As`) when the canvas exceeds `Options.Limits.MaxPixels`, before
  anything else is read; `MaxFrames` and `MaxTotalPixels` do not apply to
  it.
- costs no more memory with more frames: with `NewDecoderBytes` and a
  `dst` that has grown to the output size, `NewDecoderBytes` and
  `DecodeInto` together allocate about what they do for a still picture
  (under 1 KB without `Scale` and `Flip`). `DecodeContext` also stops
  while the frame headers are checked and while the output is cleared.

The poster is tested against libwebp 1.6.0: it is the first image of
`WebPAnimDecoder`, refused exactly when that is, also on the fuzzing
corpora; and with `Crop`, `Scale` and `Flip` it is what `dwebp -crop`,
`-scale` and `-flip` make of a lossless copy of that image (`cwebp
-lossless -exact`), byte for byte (`Scale` against libwebp's portable C
rescaler, which `dwebp -noasm` runs on x86-64, as CI checks there:
libwebp's NEON rescaler rounds by 1 differently in rare cases, and
otherwise entirely at extreme ratios).

#### Every frame: `AnimationDecoder`

`decoder.AnimationDecoder` returns the frames one at a time, each
composited on the canvas; a still picture is one frame:

```go
a, err := decoder.NewAnimationDecoder(r, nil) // or (*Decoder).Animation(opts)
if err != nil {
	return err
}
defer a.Release()
for {
	img, frame, err := a.Next() // NextContext(ctx) to cancel
	if err == io.EOF {
		break
	}
	if err != nil {
		return err // "decoder: frame N: VP8_STATUS_…"; the frames before were correct
	}
	use(img, frame.Start, frame.Duration) // img is valid until the next call
}
```

`Info()` gives the canvas and output sizes, the frame count, the loop count
(plays, 0 for forever), the ANIM background (a hint: frames are composited
on transparent black) and the total duration. The first image is the
poster. The pixel memory does not grow with the frames: one canvas, and one
more image with `Scale` or `Flip`. How the images compare with libwebp
1.6.0:

| Options | Images | Checked against |
|---|---|---|
| default, `UseThreads` | for animated files, those of `WebPAnimDecoder` (`MODE_RGBA`) byte for byte, including the RGB of transparent pixels; with `NoLimit` in every field of `Limits`, the same animated files refused and the same failing frame | `WebPAnimDecoder` (`anim_raw`) |
| `BypassFiltering`, `NoFancyUpsampling`, `DitheringStrength`, `AlphaDitheringStrength` | each frame as `WebPDecode` gives it with the option (dithering restarts at every frame), composited as libwebp does | `dwebp` on each frame of `webpmux -get frame`, composited by a model of libwebp |
| `Crop`, `Scale`, `Flip` | applied to the canvas, never to a frame: the exact rectangle (not rounded to even), `Scale` on premultiplied RGBA with the portable C rescaler | `dwebp -crop`, `-scale`, `-flip` on a lossless copy of each canvas, as for the poster |

Where it differs from libwebp, on purpose:

- `FrameInfo.Start + Duration` is libwebp's timestamp, but libwebp's is a C
  `int` that overflows past 2^31−1 ms (about 24.8 days), while `Start` and
  `Info().Duration` count in `int64` and saturate at the largest
  `time.Duration`.
- A still picture gives `Decode`'s image and verdict. `WebPAnimDecoder`
  drops its ALPH chunk without the VP8X alpha flag and refuses a few files
  that `WebPDecode` accepts.
- Lossy frames are decoded at their own size: with `Crop` or `Scale`, an
  animation of one lossy frame can differ from the same still picture,
  whose crop is rounded to even and which is scaled in Y'CbCr, without
  its loop filter below 3/4 of its width and height.
- With `Crop`, a frame that does not reach the crop is not decoded (only
  its headers are read): damaged data in it goes unnoticed, where
  `WebPAnimDecoder` and `Next` without `Crop` fail at that frame.
- The limits (`MaxFrames`, `MaxTotalPixels` and `MaxPixels`; libwebp has
  none) refuse files libwebp decodes: see
  [Running on a server](#running-on-a-server). `Animation` also refuses
  (`VP8_STATUS_INVALID_PARAM`) a `Crop` or `Scale` with one size set or a
  negative size, which `Decode` ignores, and a `Crop` outside the canvas
  of an animation (a still picture gets `Decode`'s check of `Crop`).

#### Encoding: `AnimationEncoder`

`encoder.AnimationEncoder` (since v2.3.0) takes the frames one at a time,
each the whole canvas, and writes the file at the end:

```go
opts, _ := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75) // nil means the same
e, err := encoder.NewAnimationEncoder(w, h, opts, &encoder.AnimationOptions{LoopCount: 0}) // 0: forever
if err != nil {
	return err
}
defer e.Release()
for _, f := range frames {
	if err := e.AddFrameContext(ctx, f.img, f.duration); err != nil { // or AddFrame(f.img, f.duration)
		return err
	}
	if e.Size() >= budget { // the bytes Encode would write now, as an animation
		return errTooLarge
	}
}
var buf bytes.Buffer // a still picture can be larger than Size (below)
if err := e.EncodeContext(ctx, &buf); err != nil { // or Encode(&buf)
	return err
}
if int64(buf.Len()) >= budget {
	return errTooLarge
}
_, err = buf.WriteTo(out)
return err
```

The package examples scale an animated WebP file down, passing the canvas
of `AnimationDecoder.Next` to `AddFrameContext` as it is
(`ExampleAnimationEncoder_transcode`), and convert a GIF
(`ExampleAnimationEncoder_gif`).

- A frame is read during the call only: it may be changed or reused as
  soon as `AddFrame` returns.
- Each frame is coded as the rectangle that changed since the frame
  before, found as libwebp's `WebPAnimEncoder` finds it: pixels that
  differ, for lossless; for lossy, pixels whose alpha differs or whose
  color differs by more than a tolerance that the quality sets (10 at
  quality 50, 5 at 75, 3 at 90, scaled by alpha). A frame that changes
  nothing is merged into the one before, which lasts longer, so the file
  may have fewer frames than `AddFrame` calls. Durations are rounded to
  milliseconds on the running total: 30 frames of `time.Second/30` last
  one second. A frame of 0 ms that changes something is kept.
- When the frames reduce to one, `Encode` writes a still picture, without
  the duration and the loop count: for an `*image.NRGBA` frame, the bytes
  `Encoder` writes with the same options. `Size()` does not count that
  still. When the frame does not cover the canvas, `Encode` codes the
  whole canvas, with the time and the working memory of `Encoder` on a
  picture of that size, and the file can be several times larger than
  `Size()` (lossy, a 16x16 frame on a 512x384 canvas gives 510 bytes for
  a `Size()` of 134): compare the length of what `Encode` wrote with your
  budget, as above.
- Every frame is compared and coded as non-premultiplied RGBA, as libwebp
  does: an `*image.NRGBA` is read in place, any other image is converted.
  An `*image.YCbCr` or `*image.NYCbCrA` frame (from `image/jpeg`, or
  `DecodeYCbCr` of a `Decoder`) therefore goes through RGB
  (`color.YCbCrToRGB`), so
  `UseSharpYuv`, `Preprocessing` 2 and 4 and `Exact` apply to it as to an
  `*image.NRGBA` frame. `Encoder` codes such a picture lossy from its
  planes and skips those options.
- libwebp's encoder compares each frame with the frame given before it;
  this one compares it with what the decoder will show, a canvas of the
  pixels it has coded, as they were given. Lossy differences below the
  tolerance therefore do not add up: a pixel shown differs from its input
  by at most the tolerance plus the error of the last coding of that
  pixel. libwebp's comparison with the frame before lets a slow change,
  such as a fade, drift until the next keyframe. On the `spritefade` test
  clip of `TestAnimSizeTable` (`encoder/anim_size_interop_test.go`: a
  sprite over a fading 480x320 photo, 30 frames, quality 75),
  `img2webp -lossy -q 75` writes 22 686 bytes with a lowest PSNR of
  19.97 dB, this encoder 61 930 bytes and 32.67 dB, and `img2webp` with
  keyframes (`-kmin 3 -kmax 5`) 80 698 bytes and 32.40 dB. Content that
  changes a little everywhere costs more bytes than libwebp writes, to
  show it right.
- Frames are written without blending, disposal or keyframes (libwebp's
  encoder tries blending and disposal on each frame). That costs bytes
  where libwebp would dispose of a frame that moved, or blend a frame
  whose changes are far apart (see the table below).
- An invalid argument (a nil frame, a wrong size, a duration outside
  [0, 16777215 ms]), an `AddFrame` after `Encode` and an
  `AddFrameContext` whose `ctx` is done before any work change nothing.
  Any other error of `AddFrame` and `AddFrameContext`, a later
  cancellation included, is sticky: every later `AddFrame`,
  `AddFrameContext`, `Encode` and `EncodeContext` call returns it.
  `Encode` writes nothing until every part of the file is coded, then
  writes it in several `Write` calls; it may be called again and writes
  the same bytes, also after a failed `Write` or a cancelled
  `EncodeContext`, neither of which fails the encoder.
- `ThreadLevel` and `LowMemory` apply to each frame as for `Encoder`. The
  bytes do not depend on `ThreadLevel`, `GOMAXPROCS`, the CPU or the
  `purego` tag; `LowMemory` changes them as for `Encoder` (token
  partitions at `Method` >= 3, the LZ77 window of lossless).

Sizes next to libwebp 1.6.0's tools, at the same settings (lossless:
method 4, quality 75; lossy: quality 75, method 4; `go test -tags interop
-run '^TestAnimSizeTable$' -v ./encoder`, which prints every clip):

| Clip | Mode | This encoder | `img2webp` | `img2webp -kmin 3 -kmax 5` | `gif2webp` |
|---|---|---|---|---|---|
| sprite over a photo, 480x320, 24 frames | lossless | 133 984 B | 132 224 B | | |
| | lossy | 20 256 B, 35.11 dB | 20 174 B, 35.05 dB | 59 986 B, 36.25 dB | |
| fading photo, 30 frames | lossless | 3 202 736 B | 3 295 666 B | | |
| | lossy | 50 378 B, 32.77 dB | 50 628 B, 32.73 dB | 50 562 B, 32.73 dB | |
| sprite over a fading photo, 30 frames | lossless | 3 150 040 B | 3 251 664 B | | |
| | lossy | 61 930 B, 32.67 dB | 22 686 B, 19.97 dB | 80 698 B, 32.40 dB | |
| GIF-like sticker on a transparent canvas, 240x180, 30 frames | lossless | 6 636 B | 5 988 B | | 6 256 B |
| | lossy | 22 038 B, 35.41 dB | 21 600 B, 35.41 dB | 25 044 B, 35.35 dB | 25 044 B, 35.35 dB |
| 18 animated fixtures of `decoder/testdata/anim`, 30x24 to 160x96 (all but the crafted ones and the 480x40 GIF ticker) | lossless | 0.4% more in total | | | |
| | lossy | 4.4% more in total | | | |

The PSNR is the lowest, over the input frames, of what the file shows
during each, on premultiplied RGB; lossless files show every frame
exactly. The fixtures are small clips made by libwebp's tools.
libwebp's encoder also tries to blend each frame and to dispose of the
one before, which this encoder does not. On the four `spr_clear_*`
fixtures, a box with sharp edges that moves on a transparent canvas,
libwebp can dispose of the box and code it again at its new place, where
this encoder codes the old and the new place in one rectangle: up to 31%
more bytes (294 B for 224 B) and a PSNR lower by 1.7 to 20 dB (39.5 dB
at worst). On the other fixtures it costs up to 19% more bytes (1550 B
for 1302 B), and on them and on the sticker the PSNR is within 0.1 dB of
`img2webp`'s.

## Threads

By default every `Decode`/`Encode` call runs on the calling goroutine only.
Helper goroutines are opt-in, per call:

- `decoder.Options.UseThreads`:
  - lossy pictures of at least 1024 macroblocks (about 512x512): the
    caller parses the coefficient tokens of batches of macroblock rows
    while a helper reconstructs and filters them; when that helper is the
    slower stage (the pure Go build, large pictures), the conversion to
    RGBA moves to a second helper, and idle helpers parse the prediction
    modes ahead of the caller;
  - lossy pictures with alpha whose rows down to the bottom of the output
    hold 256K pixels or more: another helper decodes the alpha plane ahead
    of the rows that need it;
  - lossless pictures of at least about 256K output pixels: the caller
    entropy-decodes while a helper applies the inverse transforms and
    writes the output rows (libwebp ignores `use_threads` for lossless
    pictures; this is a go-webp extension). The caller first writes 32K
    pixels itself and times them; the helper starts only if the rest of
    the picture projects to at least 200 µs of that work (pictures made of
    long copies of one colour do not gain from it). On Linux it also
    starts only when all the CPUs the process may run on share one
    last-level cache: with the rows in another core complex's L3 cache the
    helper made the 3000x2000 logo 10% slower on an 8-core EPYC 8024P
    with two L3 caches instead of 12-24% faster, so pin such a process
    to one L3 domain (`taskset`, a cpuset) to get the gain.
- `encoder.Options.ThreadLevel`:
  - lossy: the analysis pass runs in row bands (384 macroblocks or more,
    1024 at methods 0-1); the macroblock rows are coded as a wavefront on
    up to 8 goroutines when the picture is large enough to pay for the
    hand-offs (with the assembly kernels of arm64 and amd64 about 0.3 MP
    at methods 3-6, 1700 pixels wide at method 2, several MP at methods
    0-1; about 0.1 MP at methods 3-6 in the pure Go build), taking at
    most `GOMAXPROCS` / (lossy encodes in progress) goroutines; and the
    compressed alpha plane of a transparent picture (64K pixels or more)
    is coded while the VP8 frame is, two of its candidate filters at a
    time up to 8 MP (the default `AlphaFiltering` 1 tries the estimated
    filter and none at methods 4-6, and at methods 0-3 for planes of more
    than 192 values, but only none when the estimate is none, as for
    planes of 16 values or fewer and smooth ones such as gentle
    gradients; 2 tries all four);
  - lossless and compressed alpha (256K pixels or more): the hash-chain
    match search, the predictor search (methods 0-4) and the histogram
    remap are split among helpers, which are released at the end of each
    of these phases; level 9 and the alpha plane at method 6 (lossy)
    code at most two candidate configurations at a time (one at a time
    above 8 MP), and the alpha plane's filters are then coded one at a
    time.

The coding passes of the VP8 frame take their helpers when they start,
so until the frame is coded the alpha plane's own helpers (its second
filter or configuration in flight, the helpers of its lossless stages)
take only the slots that the passes will not need. The second filter or
configuration may also take one they need if that leaves them 4 or more
(beyond which the frame gains little from one more); otherwise it starts
once the frame is coded. On 2 to 7 processors, where the frame and the
alpha plane compete for the slots, an encode whose VP8 frame takes
longer than its alpha plane is therefore not slowed down by the alpha
plane's helpers, and one bound by its alpha plane gains less. At method
4 with `GOMAXPROCS` 3, a 960x1280 photo with a 400x400 transparent patch
took 31 ms, as with its alpha plane on one goroutine (47 ms when the
alpha plane took a slot from the frame), and the 3000x2000 logo 137 ms
instead of 156 ms (98 ms when taking it); with 8 or more, 23-24 ms
instead of 28 ms and 80-85 ms instead of 155 ms.

Coding two candidates at a time holds two lossless working sets (each
with the 4 bytes per pixel of the parallel match search): with
`ThreadLevel`, one lossy+alpha encode (q75) of the 3000x2000 logo per
process peaked at about 240 MB resident instead of 120 MB on one
goroutine at method 4, and at about 310 MB instead of 170 MB at method 6.
`LowMemory` turns this off: with it the lossless encoder and the alpha
plane ignore `ThreadLevel` (the alpha plane is still coded alongside the
VP8 frame, on one goroutine).

All helpers of the process come from one budget of `GOMAXPROCS-1`
goroutines (re-read on every call), shared by all concurrent `Decode` and
`Encode` calls. A call that finds no free slot does the work on its own
goroutine, so a server that already runs one request per core is never
oversubscribed. **The output is identical with or without the flags and
for any budget.** A panic in a helper is re-raised on the calling
goroutine, and helpers have exited when the call returns (also on errors
and cancellation). Goroutines wait for each other by blocking on channels
or condition variables, never by spinning. While processors are idle, a
decoder stage that wakes a parked one yields its processor once
(`runtime.Gosched`), so that the woken stage runs at once instead of after
the scheduler's wake-up delay (hundreds of microseconds on Linux).

The flags trade CPU for latency. Measured on an Apple M5 Pro (15 cores;
see [Benchmarks](#benchmarks) for the method; CPU time is the user and
system time of the whole process per call, garbage collection included;
the percentages compare the call with the flag to the same call on one
goroutine):

| Call (wall / CPU time) | NEON, one goroutine | NEON, with the flag | pure Go, one goroutine | pure Go, with the flag |
|---|---|---|---|---|
| Decode lossy 675x900 | 3.02 ms / 3.11 ms | 1.96 ms / 3.38 ms (−35% / +9%) | 6.58 ms / 6.69 ms | 4.31 ms / 6.88 ms (−35% / +3%) |
| Decode lossy+alpha 3000x2000 | 8.68 ms / 8.82 ms | 4.33 ms / 10.6 ms (−50% / +20%) | 22.6 ms / 22.9 ms | 13.0 ms / 24.1 ms (−43% / +5%) |
| Decode lossless 3000x2000 | 2.69 ms / 2.86 ms | 1.92 ms / 2.98 ms (−28% / +4%) | 2.62 ms / 2.74 ms | 1.92 ms / 2.99 ms (−27% / +9%) |
| Encode lossy q75 method 0, 1.2 MP | 16.0 ms / 16.0 ms | 15.4 ms / 16.4 ms (−4% / +3%) | 25.7 ms / 25.7 ms | 23.4 ms / 26.4 ms (−9% / +3%) |
| Encode lossy q75 method 4, 1.2 MP | 42.7 ms / 42.7 ms | 19.5 ms / 48.0 ms (−54% / +12%) | 116 ms / 116 ms | 39.9 ms / 136 ms (−66% / +17%) |
| Encode lossy q75 method 6, 1.2 MP | 63.8 ms / 63.8 ms | 24.1 ms / 69.2 ms (−62% / +8%) | 169 ms / 169 ms | 49.5 ms / 179 ms (−71% / +6%) |
| Encode lossy+alpha q75, 3000x2000 | 232 ms / 232 ms | 76.3 ms / 266 ms (−67% / +15%) | 478 ms / 478 ms | 92.9 ms / 570 ms (−81% / +19%) |
| Encode lossless level 6, 1.2 MP | 209 ms / 209 ms | 108 ms / 231 ms (−48% / +11%) | 305 ms / 305 ms | 155 ms / 335 ms (−49% / +10%) |
| Encode lossless level 0, 1.2 MP | 25.7 ms / 25.7 ms | 18.4 ms / 27.1 ms (−28% / +5%) | 44.3 ms / 44.3 ms | 33.8 ms / 44.5 ms (−24% / 0%) |

With the flags, a call takes free helper slots only. Under saturation (15
calls at a time on 15 cores, see [Throughput under
load](#throughput-under-load)) a call rarely finds one: there the flags
cost at most 5% more CPU time per call with NEON (8% in pure Go), and
with NEON they changed the throughput by less than the run-to-run noise,
except that `UseThreads` lowered that of the lossy+alpha decode by 14%
(its stages wait for each other's hand-offs, leaving cores idle); in
pure Go `ThreadLevel` moved three encodes by 14-21%, in both directions.
The flags therefore help most an application that decodes or encodes
one large picture at a time, or a server with spare cores; a server that
already runs about one call per core may leave them off, which remains
the default.

On the amd64 server of the [Benchmarks](#amd-epyc-4345p-amd64) section
(8 cores sharing one L3 cache, Linux), measured the same way:

| Call (wall / CPU time) | assembly, one goroutine | assembly, with the flag | pure Go, one goroutine | pure Go, with the flag |
|---|---|---|---|---|
| Decode lossy 675x900 | 3.03 ms / 3.15 ms | 2.00 ms / 3.27 ms (−34% / +4%) | 8.12 ms / 8.26 ms | 5.54 ms / 8.24 ms (−32% / 0%) |
| Decode lossy+alpha 3000x2000 | 7.52 ms / 7.67 ms | 4.49 ms / 9.31 ms (−40% / +21%) | 29.3 ms / 29.5 ms | 18.4 ms / 30.4 ms (−37% / +3%) |
| Decode lossless 3000x2000 | 2.75 ms / 2.90 ms | 2.44 ms / 2.98 ms (−12% / +3%) | 3.72 ms / 3.87 ms | 3.08 ms / 3.97 ms (−17% / +3%) |
| Encode lossy q75 method 0, 1.2 MP | 14.4 ms / 14.4 ms | 14.0 ms / 15.4 ms (−3% / +7%) | 26.8 ms / 26.8 ms | 24.3 ms / 28.9 ms (−9% / +8%) |
| Encode lossy q75 method 4, 1.2 MP | 42.2 ms / 42.3 ms | 19.9 ms / 45.0 ms (−53% / +6%) | 141 ms / 141 ms | 42.3 ms / 150 ms (−70% / +7%) |
| Encode lossy q75 method 6, 1.2 MP | 58.6 ms / 58.6 ms | 23.5 ms / 61.8 ms (−60% / +5%) | 192 ms / 193 ms | 54.7 ms / 202 ms (−72% / +5%) |
| Encode lossy+alpha q75, 3000x2000 | 235 ms / 235 ms | 76.3 ms / 254 ms (−67% / +8%) | 550 ms / 550 ms | 111 ms / 593 ms (−80% / +8%) |
| Encode lossless level 6, 1.2 MP | 200 ms / 200 ms | 98.1 ms / 213 ms (−51% / +6%) | 318 ms / 318 ms | 159 ms / 335 ms (−50% / +5%) |
| Encode lossless level 0, 1.2 MP | 23.2 ms / 23.2 ms | 14.3 ms / 26.4 ms (−38% / +14%) | 47.5 ms / 47.6 ms | 36.7 ms / 50.9 ms (−23% / +7%) |

There all the cores share one L3 cache, so `UseThreads` starts its
helper for the lossless logo (see above). `ThreadLevel` gains least on
the method 0 encode (3% with the assembly, 9% in pure Go, for 7-8% more
CPU time); the flags cost the most CPU time on the lossy+alpha decode
(+21%) and the lossless level 0 encode (+14%), both with the assembly.

On Linux VMs with coarse timers (for example Docker Desktop's linux/arm64
VM) every hand-off between goroutines costs about a millisecond, so there
the flags pay off on large or slow pictures only. Measured there (Docker
Desktop on the same M5 Pro, 4 CPUs; not part of `benchmarks/run.sh`): `UseThreads` decodes the 3000x2000 lossy+alpha logo in 7.1 ms
instead of 9.5 ms and the 675x900 lossy picture in 2.95 ms instead of
3.26 ms, but the lossless logo in 3.2 ms instead of 2.8 ms; `ThreadLevel`
encodes the 1.2 MP photo at method 6 in 88 ms (about 123 ms on one
goroutine; both before the NEON trellis quantization) and at method 4 in
47.5 ms (about 49 ms).

## Running on a server

The library sets no process-wide limits itself: every call that decodes
pixels has default limits (`decoder.Options.Limits`), which you change per
call. For a service that decodes or encodes untrusted pictures:

- Bound the size of every input: `decoder.NewDecoder` (and with it
  `webp.Decode`, and `image.Decode` unless `golang.org/x/image/webp` is
  linked in) reads the whole input into memory first; from an input read
  in pieces (a request body) it stops as soon as the bytes read so far
  show that it is not a valid WebP file (a JPEG after 12 bytes), from a
  file if its first 12 bytes show it. `webp.DecodeConfig`,
  `webp.GetFeatures` and `image.DecodeConfig` (unless
  `golang.org/x/image/webp` is linked in) stop at the frame header, but
  in an extended file they still read every chunk before it (ICC
  profile, alpha data, unknown chunks), up to the RIFF size of about
  4 GiB. Wrap request bodies in `http.MaxBytesReader`, other readers in
  `io.LimitReader`, and bound the time spent reading them (see
  [Cancellation](#cancellation)). A body over the `http.MaxBytesReader`
  limit gives `*http.MaxBytesError` only when it starts as a WebP file
  with valid headers; any other is refused at its first bytes as a
  broken file (`VP8_STATUS_BITSTREAM_ERROR`: a 422, not a 413).
- Bound the area of every picture with `Options.Limits.MaxPixels`. The
  default, 1<<28 pixels (16384x16384, the largest still picture, so it
  refuses none), already stops an 84-byte file that declares a 65536x65535
  canvas; a service sets its own, for example 4096x4096 (1<<24). Every
  call that decodes pixels checks it before allocating them, on the area
  of a still picture or on the canvas of an animation, and fails with an
  error that wraps a `*decoder.LimitError` (test
  `errors.Is(err, webp.ErrLimitExceeded)`, or `errors.As`, not a type
  assertion): answer 413 or 422 and do not retry (see
  [Telling errors apart](#telling-errors-apart)). It counts the input
  only, whatever `Crop` and `Scale` are: bound `Scale` yourself.
  `NewDecoder`, `NewDecoderBytes`, `DecodeConfig` and `GetFeatures` apply
  no limit; they report the size (for an animation, the canvas, which is
  the size of its poster), so checking `GetFeatures()` before decoding
  (below) remains the way to apply other bounds, such as a maximum width.
- Bound the ratio of `Scale` as well where wrong pixels matter. Like
  libwebp's portable C rescaler, which it follows bit for bit, `Scale`
  adds up each output pixel in 32 bits, and too many source pixels in one
  output row overflow the sum: the pixels come out unrelated to the
  picture. A picture W pixels wide and H high (for an animation, its
  canvas; with `Crop`, the cropped area) scaled to w x h keeps its sums
  in range, lossy or lossless, while W·max(H/h, 1) stays under 2^32/255,
  about 16.8 million, or (w−1)·max(H/h, 1) when w > W. An opaque
  16384x1029 picture scaled to 3x1 comes out transparent, 16384x16384 to
  3x2 with alpha 0x1f, as with `dwebp -noasm` on x86-64; libwebp's NEON
  rescaler, which `dwebp` runs on arm64, gives other wrong pixels there,
  and differs from half that bound (2^31/255) on, where the C rescaler
  can be 1 too low. Refuse such ratios, or scale in two steps.

  The rescaler overflows in one more place, at any ratio: to enlarge the
  height it multiplies by 2^32/x in 32 bits, where x is the source width
  (w−1 when w > W), and for x = 1 that is 0. A picture or `Crop` 1 pixel
  wide scaled to at most 2 pixels wide and to more than its height comes
  out with every plane 0: transparent black if lossless, opaque 008800 if
  lossy (Y = U = V = 0), with alpha 0 too if lossy with alpha. A lossy
  picture or `Crop` 1 or 2 pixels wide, whose U and V planes are 1 pixel
  wide, scaled to at most 2 pixels wide and more than ⌈H/2⌉ high loses
  its chroma (U = V = 0), even at its own size: it comes out green,
  00ff00 for mid tones such as c86432, 33ff00 for white, 00b800 for dark
  gray. libwebp gives the same with each of its rescalers. Refuse such
  sizes where they matter.
- `image.Decode` always uses the default limits (none when
  `golang.org/x/image/webp` is linked in and decodes instead, see
  [Decode](#decode)); for others pass
  `Options` to `webp.Decode`, `webp.DecodeIntoContext` or a
  `decoder.Decoder`. To combine two sets of limits, take the stricter
  field by field of their `Effective()` values, which replace 0 with the
  current default and `decoder.NoLimit` with the largest value:
  `min(a.Effective().MaxPixels, b.Effective().MaxPixels)`. The `min` of
  the fields themselves would turn a bound and a 0 into 0, the default.
- On 32-bit targets and wasm, lower `MaxPixels`, for example to 1<<26:
  a picture of 1<<28 pixels is already 1 GiB of output, and with the
  input and the codec's working memory the address space can run out,
  which Go reports as a fatal error that no `recover` catches.
- Command-line and batch tools on trusted files can raise the limits, or
  set a field to `decoder.NoLimit`. Never for untrusted input: without
  `MaxPixels`, that 84-byte file asks on 64-bit targets for about 16 GiB
  in one buffer, and where the memory is missing the process dies.
- Recover panics around every codec call on untrusted input: the library
  swallows none. An input that triggers a bug panics on the goroutine that
  made the call, also when the bug is in one of the codec's helper
  goroutines (`UseThreads`, `ThreadLevel`), whose panic is raised again
  there with the helper's stack. `net/http` recovers the panic of a
  handler, but only logs it and drops the connection, and nothing
  recovers a goroutine you start yourself: its panic ends the process. In
  each worker (and handler), `defer` a function that calls `recover()`,
  logs the panic with a hash of the input, keeps the input and answers
  500; then report the input privately, through GitHub's
  [private vulnerability reporting](https://github.com/kolesa-team/go-webp/security/advisories/new),
  not in a public issue: see [SECURITY.md](SECURITY.md), which also
  covers an input that makes the decoder hang or use memory out of
  proportion to the picture it declares. Since v2.3.0 an animated file
  goes through a new demuxer on the default `Decode` path.
- Bound the number of concurrent codec calls to about `GOMAXPROCS` (a
  semaphore), and queue or shed the rest. Every call needs its working
  memory at once, and more concurrent calls than cores only add memory.
- Decode with `DecodeInto` into buffers from your own pool (one per worker,
  sized for your largest accepted picture): the output image is nearly all
  of a decode's memory (4 bytes per pixel), and reusing it removes most of
  the garbage collector's work. Check the size of the picture against your
  limits before decoding it: read the input into a buffer of your own
  (pooled too, and bounded as above), pass it to `decoder.NewDecoderBytes`,
  which does not copy it, check `GetFeatures()`, then call
  `DecodeIntoContext(ctx, dst)`. A decode then allocates a few hundred
  bytes however large the file, or a few KB with `UseThreads` (for its
  goroutines). `webp.DecodeIntoContext(ctx, r, dst, options)` decodes a
  reader in one call, without that check.
- For animations (`decoder.AnimationDecoder`), bound `MaxFrames` (default
  1<<16) and `MaxTotalPixels` too (default 1<<30, counted as the frames
  times the larger of the canvas and the `Scale` output: 517 frames of
  1920x1080, about 17 s at 30 fps). `Animation` and `NewAnimationDecoder`
  check them while they read the frame headers, after `MaxPixels` and
  before any pixel, and fail with an error that wraps a
  `*decoder.LimitError` whose `Value` is the exact demand. A transcoding
  service can start from `MaxPixels` 4096x4096 (1<<24), `MaxFrames` 2000
  and `MaxTotalPixels` 1<<28 (about 129 frames of 1920x1080, 4.3 s at 30
  fps, or 1024 frames of 512x512; `MaxFrames` binds first only below about
  366x366), then adjust them to its traffic. When `errors.As` finds a
  `*LimitError` for `MaxFrames` or `MaxTotalPixels`, it can serve the
  poster instead: `Decode` checks `MaxPixels` only. The limits bound the
  decoder's work, and the pixels that an encoder fed with the frames takes
  (the frames times the output); bound the time of that encoder with a
  deadline.
- An `AnimationDecoder` holds its memory from `Animation` to `Release` (or
  to the `io.EOF` or failing error of `Next`): count it as one call in the
  semaphore for that whole time, weighted by its memory. That is the input
  (once with `NewDecoderBytes`, twice with `NewDecoder` of a
  `bytes.Reader`, which it copies) and the copies of its first ICCP, EXIF
  and XMP chunks (up to the input's size again), 4 bytes per pixel of the
  canvas (of the `Crop`), 4 per pixel of the output with `Scale` or
  `Flip`, the working memory of the largest lossless frame or alpha
  plane, 1 byte per pixel of the largest quantized alpha plane with
  `AlphaDitheringStrength`, a few MB of rows, and about 48 bytes per
  frame. The lossless working memory is buffers that grow with the area
  (about 21 MB at 4096x4096, 212 MB at 16384x16384) and Huffman tables
  that grow with the compressed data, as for a lossless still picture:
  libwebp's encoder and this library's write at most 2600 groups of codes
  (some tens of MB), but a crafted frame can have 65536, and one of 1 MB
  needs about 2 GB of heap (libwebp's `dwebp`, 0.9 GB). So for a
  4096x4096 canvas without `Scale` and `Flip`, count about 90 MB besides
  the input, its metadata and the Huffman tables, and weigh a request by
  its input size too (up to about 2 KB of heap per byte), or bound the
  input size per pixel of the canvas. Only the frame table grows with the
  number of frames, but the limits bound one request: concurrent ones
  multiply the total. To decode without a copy
  and with cancellation, read the body yourself (bounded as above), then
  call `decoder.NewDecoderBytes`, `GetFeatures()`, `Animation(opts)` and
  `NextContext(ctx)` for each frame. Leave the buffer untouched until
  `Release` returns, or until `Next` or `NextContext` has returned `io.EOF`
  or another error that fails the decoder (a `NextContext` cancelled
  before any work on the frame does not).
- `encoder.AnimationEncoder` has no limits of its own: bound the frames
  you give it (frames times canvas, which `MaxTotalPixels` bounds for the
  frames of an `AnimationDecoder`), stop at your own budget with
  `Size()`, the bytes `Encode` would write now as an
  animation (for example once the output reaches the size of the
  original: serve that instead), check the length of what `Encode` wrote
  before you serve it, and give `AddFrameContext` and `EncodeContext` a
  deadline. When the frames reduce to one that does not cover the canvas,
  `Encode` codes the whole canvas as a still picture, with the time and
  the working memory of `Encoder` on a picture of that size, and that
  still, which `Size()` does not count, can be several times larger.
  Between its calls it holds 4 bytes per pixel of the canvas (what the
  animation shows so far), 4 more once a frame other than an
  `*image.NRGBA` has been added (the canvas it converts such frames into),
  and the encoded frames, about the size of the file. Each kept frame
  also costs about 60 bytes that `Size()` does not count (a record of 72
  bytes, 48 on 32-bit platforms, the spare capacity of the slice of
  records and the rounding of its payloads to the allocator's size
  classes, less the headers it adds to the file), so that frames of a few
  changed pixels each take up to about twice the size of the file. Each
  frame's encode takes the working memory of a still picture the size of
  the changed rectangle and gives it back once the frame is encoded; with
  `ThreadLevel` and without `LowMemory`, a lossy rectangle with
  transparency from 64K pixels may hold two lossless working sets for its
  alpha plane at once, as in `Encoder`. A transcode of a 1920x1080
  animation, frame by frame from an `AnimationDecoder`, thus holds about
  8 MB of canvas in the encoder and the output so far, besides the
  decoder's memory. The file must fit in the 32-bit RIFF size, about
  4 GiB, and on 32-bit platforms and wasm in about 2 GiB: a frame that
  would take it past that fails with the code `VP8_STATUS_OUT_OF_MEMORY`,
  an error that every later call returns. On 32-bit platforms and wasm,
  the canvases, those 60 bytes a frame and a frame's working memory next
  to nearly 2 GiB of frames can still exhaust the address space, which Go
  reports as a fatal error that no `recover` catches: bound the frames
  and the output well below. `Release` gives the canvases back to the
  buffers kept under the budget of `SetBufferLimit` (below).
- Set `GOMEMLIMIT` to about 1.3-1.5x the expected working set (roughly
  4-5 bytes per pixel per concurrent decode, plus encodes), below the
  container's memory limit; the garbage collector then keeps large
  lossless encodes under it (see [Benchmarks](#benchmarks)). In our
  measurements of 15 concurrent decodes `GOMEMLIMIT` alone cost 7-33%
  more CPU; together with `DecodeInto` it cost nothing measurable.
- Between calls the encoders keep reusable buffers (the lossy and lossless
  working sets, snapshots of released `Encoder`s, canvases of released
  `AnimationEncoder`s, alpha planes) under one process-wide budget: 256 MiB
  (64 MiB on 32-bit platforms), or an eighth of the Go memory limit
  (`GOMEMLIMIT`, `debug.SetMemoryLimit`) when that is lower, re-read at
  most once a second. Buffers unused for 15 s are dropped
  at the next garbage collection, which the runtime forces at least every
  two minutes. A single large encode may keep its whole working set for that
  long (about 200 MB after a 12 MP lossless encode): that is what makes
  back-to-back large encodes cheap. Under a tight `GOMEMLIMIT` the eighth is
  too small to keep such a working set, and back-to-back large lossless
  encodes peak higher, though below the limit (see the memory table).
  The main program can set the budget with `encoder.SetBufferLimit` (0
  keeps nothing under the budget; a small budget trades reuse for
  allocation and GC work, see its documentation), and read the budget with
  `BufferLimit` and the bytes kept with `RetainedBuffers`. When the image
  work stops, `encoder.ReleaseBuffers` drops the kept buffers at once;
  `runtime.GC()` and then `debug.FreeOSMemory()` return the memory to the
  OS (the encoders also recycle some state, and the lossless working sets
  of pictures up to 2 MP, through `sync.Pool`s, which take two collections
  to empty).
- The decoder keeps O(width) state besides the output. The alpha plane of
  a lossy picture is decoded through a ring of rows (about 256 KB, or
  about 2.5 MB at 3000 pixels wide when the `UseThreads` alpha helper
  runs) instead of as a whole plane; only `AlphaDitheringStrength` still
  needs the whole plane.
- Profile-guided optimization applies to dependencies: building the
  service with a CPU profile of its own workload (`default.pgo` in the main
  package) also optimizes this library. A library cannot ship a profile.
- On amd64 the codec picks its SIMD kernels at run time, so it needs no
  `GOAMD64` setting: building with `GOAMD64=v3` moved its times by −4% to
  +2% (see [Building with GOAMD64=v3](#building-with-goamd64v3)), so
  choose it for the rest of the service, not for the codec.
- On Linux servers with several L3 caches (multi-socket, or EPYC with
  several core complexes), `UseThreads` speeds up lossless decodes only in
  a process confined to one L3 domain (cpuset, `taskset`); see
  [Threads](#threads).

## Assembly and the `purego` tag

On arm64 (Linux, macOS, Windows) and amd64 (every operating system) the
codec runs its hot loops as assembly, written for the Go assembler (no
cgo):

- lossy decoding: macroblock reconstruction (intra prediction, inverse
  DCT and WHT), the in-loop deblocking filters, fancy upsampling and the
  Y'CbCr to RGBA conversion;
- lossless decoding: the inverse transforms (predictors, cross-color,
  add-green), the RGBA output, palette expansion, and for the alpha plane
  of lossy pictures the palette lookup and the horizontal and vertical
  unfilters;
- scaling (`Scale`): libwebp's rescaler and the alpha premultiplication;
- animation decoding: the blend of a frame over the canvas (NEON on
  arm64, SSE4.1 and AVX2 on amd64);
- lossy encoding: forward and inverse DCT, quantization, distortion
  metrics, intra prediction and the analysis histogram, the trellis
  quantization of method 6 (NEON on arm64, AVX2 and AVX-512 on amd64),
  and on amd64 also the residual cost estimate of the mode decision;
- lossless encoding: predictor residuals, subtract-green, the entropy
  estimates, the hash-chain match search, the RLE, LZ77 and colour cache
  passes, the histograms and the entropy-coded writer, and on amd64 also
  the cross-color estimate;
- animation encoding: the lossy compare of a frame with the previous
  canvas, in the search of the rectangle that changed (NEON on arm64,
  SSE4.1 and AVX2 on amd64).

Every arm64 CPU has NEON. On amd64 the kernels come in levels, and the
highest one the CPU supports is picked once, at program start, from CPUID
(through `golang.org/x/sys/cpu`, which also checks that the operating
system saves the vector registers):

| Level | CPUs | What runs at this level |
|---|---|---|
| SSE4.1 | x86-64 CPUs since about 2011 (Intel since 2008, AMD since Bulldozer) | every amd64 kernel but the trellis quantization, which has no SSE4.1 version: at this level method 6 runs it as Go code; among them the animation decoder's blend and the animation encoder's lossy frame compare (the two measured on Zen 5 only) |
| AVX2 (x86-64-v3) | Intel Haswell (2013) and later, AMD Excavator and Zen and later: practically every x86 server in use | 256-bit versions where they measured faster: most decoder kernels, the rescaler, the lossy encoder's transforms, quantizer and distortion metrics, three of the lossless encoder's kernels; the trellis quantization of method 6, 8 blocks at a time; the animation decoder's blend and the animation encoder's lossy frame compare, 8 pixels at a time (the two measured on Zen 5 only) |
| AVX-512 (x86-64-v4) | Intel Xeon since Skylake-SP, AMD Zen 4 and later | the lossy encoder's trellis quantization (method 6), 16 blocks at a time, and the lossless encoder's hash chain search and RLE parse (the three measured on Zen 5 only); with AVX-512 VBMI (Intel Ice Lake and later, AMD Zen 4 and later): the lossless decoder's palette lookups, the rescaler's shrink of RGBA rows (scaled lossless decodes) and the fancy upsampling of lossy decodes to RGBA (the last two measured on Zen 5 only); every other kernel runs the code of the AVX2 level, as a wider one is kept only if it makes a whole encode or decode at least 5% faster (for the animation decoder's blend and the animation encoder's lossy frame compare, at least 1% faster than their AVX2 version) |

CPUs without SSE4.1 (or, for the lossy encoder, POPCNT) run the pure Go
code.
The level does not depend on `GOAMD64`, which only changes the code the Go
compiler generates for the Go parts (see [Running on a
server](#running-on-a-server)). `GODEBUG=cpu.avx512f=off`, `cpu.avx2=off`
or `cpu.sse41=off` lowers the level of a process, for example to compare
levels. Building with `-tags purego` selects the pure Go code on arm64 and
amd64 (for example to rule the assembly out while investigating a
problem); all other architectures always run it.

The results do not depend on it: every assembly function is bit-exact with
the Go function it replaces, at every level, so decoded pixels and encoded
bytes are the same with and without `-tags purego`, on every architecture
and CPU. The tests compare each assembly function with its Go counterpart
at every level the machine supports (exhaustively where the input space
allows it, otherwise on millions of random and boundary inputs, with fuzz
targets and guard pages that catch out-of-bounds accesses), and CI runs
the whole test suite, conformance tests included, on both code paths, on
arm64 and amd64. Nothing else is needed: no build flag, no `GOEXPERIMENT`,
no C toolchain. One caveat: the race detector does not see memory accesses
made by assembly, so also run `go test -race -tags purego` when looking
for races around buffers shared with the codec.

## Migrating from v1

The last v1 (cgo) release is `v1.0.6` (`go get github.com/kolesa-team/go-webp@v1.0.6`).

v2 keeps the v1 API: the same packages, types, fields, constants, functions
and option semantics (presets, lossless levels, `Crop`/`Scale` conventions,
error messages such as `cannot decode picture: VP8_STATUS_BITSTREAM_ERROR` or
`cannot encode webppicture`).

1. Change the import paths from `github.com/kolesa-team/go-webp/...` to
   `github.com/kolesa-team/go-webp/v2/...`.
2. Remove libwebp from your build images and CI; cgo is no longer needed.
3. `encoder.Options.GetConfig()` and `decoder.Options.GetConfig()` used to
   return the cgo types `*C.WebPConfig` / `*C.WebPDecoderConfig`, which could
   not be used outside the packages. They now return the pure Go
   `*encoder.Config` / `*decoder.Config`, with the same fields as libwebp's
   structures and the same validation (`WebPValidateConfig`).
4. The encoder produces valid WebP files of about the same size and quality
   as libwebp (see the measurements above), but not the same bytes. Tests
   comparing encoder output with files produced by libwebp need to compare
   decoded pixels instead. Decoded pixels are bit-identical to v1's.

Other differences worth knowing:

- v1 and v2.0.x to v2.2.x answered an animated WebP with
  `VP8_STATUS_UNSUPPORTED_FEATURE`; since v2.3.0 `Decode`, `DecodeInto`,
  their `Context` variants, `webp.Decode*` and `image.Decode` (unless
  `golang.org/x/image/webp` is linked in, see [Decode](#decode)) return its
  poster (see [Animated WebP](#animated-webp)). Code that relied on that
  error, for example to pass the original file through or to flag it,
  must check `GetFeatures().HasAnimation`.
- `decoder.StatusCode` (and `webp.StatusCode`) returns the libwebp status
  code of the decoder's errors, also when they are wrapped (see [Telling
  errors apart](#telling-errors-apart)); the errors unwrap to one with a
  detailed message. Encoder errors unwrap (`errors.Unwrap`) to the
  detailed cause.
- `webp.DecodeConfig` reads only the file headers instead of the whole input.
  As in v1 it reports `color.RGBAModel`, although decoded images are
  `*image.NRGBA`.
- New helper `webp.GetFeatures(io.Reader)` returns `utils.BitstreamFeatures`
  without decoding.
- `*image.YCbCr` sources (e.g. from `image/jpeg`) are encoded lossy directly
  from their Y'CbCr planes (rescaled from full to studio range) instead of
  going through RGB like v1, so the encoded result is slightly different
  from v1's for the same JPEG. Since v2.1.0 so are `*image.NYCbCrA` sources
  (from `DecodeNYCbCrA`, or `golang.org/x/image/webp` for lossy pictures
  with alpha), with their alpha plane coded as it is: their VP8 data
  differs from v2.0.x's, while their alpha data and lossless encodes do
  not change. At the same size, the files are closer to the source's
  Y'CbCr samples than v2.0.x's and about as close to its RGB colors
  (on lossy files decoded with `DecodeNYCbCrA`, crops of them, and 4:4:4
  and 4:2:2 pictures: 0.3% to 4.4% smaller at equal Y' PSNR, 1% smaller
  to 2.5% larger at equal RGB PSNR, as for opaque pictures).
  `Options.UseSharpYuv` and the flags 2 and 4 of `Preprocessing`
  (dithered and sharp conversion from RGB) do not apply to these two
  types, as in libwebp for YUV input; `PresetPhoto`, which sets the
  flag 2, therefore no longer dithers `*image.NYCbCrA` pictures as v2.0.x
  did. To keep that conversion, convert the picture to `*image.NRGBA`
  first, as v2.0.x did: `color.YCbCrToRGB` of each pixel's samples, with
  its alpha sample as is (`draw.Draw` and `At` go through premultiplied
  colors, see below). Transparent areas are handled as for RGB sources:
  unless `Exact` is set, what fully transparent pixels hide is flattened
  (libwebp's `WebPCleanupTransparentArea`), and, with or without `Exact`,
  where the chroma of a 2x2 block of pixels is averaged
  from several samples (ratios other than 4:2:0, and 4:2:0 sub-images at
  an odd origin) the samples are weighted by the pixels' alpha, so that
  hidden colors do not tint the visible pixels next to them. The
  averaging is done on the Y'CbCr samples, as for `*image.YCbCr`, not on
  linear RGB as v2.0.x did. `*image.RGBA`, `*image.RGBA64`,
  `*image.NRGBA64`, `*image.Gray`, `*image.Gray16`, `*image.Alpha`,
  `*image.Alpha16`, `*image.CMYK`, `*image.Paletted` and, for lossless,
  `*image.NYCbCrA` sources are converted without the generic per-pixel
  path (`At` and `color.NRGBAModel`, up to two allocations per pixel),
  which `*image.Uniform`, `image.Rectangle` and images of other packages
  still take. An `*image.NRGBA64` gives the same pixels as through that
  path, whose colors are premultiplied by alpha and divided back:
  translucent colors lose precision at low alpha, and transparent ones
  become black even with `Options.Exact`.
- As in v1, `encoder.NewEncoder` takes a snapshot of the source: changing the
  pixels of the source after `NewEncoder` does not change what `Encode`
  writes, except for an `*image.NRGBA`, which (as in v1) is used in place
  until `Encode` returns.
- `Options.ShowCompressed` and `Options.UseDeltaPalette` are accepted and have
  no effect. `Options.LowMemory` does not reduce the lossy encoder's memory
  use on one goroutine; as in libwebp it re-enables `Options.Partitions`
  (more than one token partition) at `Method` >= 3, where libwebp and v2
  otherwise write a single partition. With `ThreadLevel` it keeps the
  alpha plane on one goroutine (see [Threads](#threads)). It lowers the
  lossless encoder's peak where the encoder would hold more than one
  candidate at a time: levels 8 and 9 skip their trial without color
  cache (the encode of a 3 MP photo peaks at 62 instead of 135 MB of heap
  at level 8, 100 instead of 201 at level 9, and takes 20% less time),
  pictures of at most 16 colors skip the box parse, and `ThreadLevel` is
  ignored (a 12 MP photo at level 6 peaks at 203 instead of 258 MB, and
  its encode takes twice as long). At levels 0 to 7 without
  `ThreadLevel`, the peak of a picture of more than 16 colors stays the
  same; LowMemory also limits LZ77 matches to the last 65536 pixels, which
  can make the output larger.
- As in libwebp, a NaN `Quality` or `TargetPsnr` passes validation; a NaN
  lossy quality encodes at the finest quantizer (like quality 100).
- `UseThreads` (decoder) and `ThreadLevel` (encoder) use goroutines from a
  process-wide budget instead of libwebp's worker threads (see
  [Threads](#threads)); outputs do not depend on them. `UseThreads` also
  speeds up lossless pictures, which libwebp decodes on one thread.
- Allocations are limited like libwebp's `WEBP_MAX_ALLOCABLE_MEMORY`
  (16 GiB on 64-bit targets, just under 2 GiB on 32-bit ones and on wasm,
  whose heap is at most 4 GiB): a `Scale` or crop whose output would
  exceed it fails with `VP8_STATUS_OUT_OF_MEMORY`. So does the poster of
  an animation whose canvas (4 bytes per pixel) would exceed it, whatever
  the options, as libwebp allocates the canvas in `WebPAnimDecoderNew`;
  only 32-bit targets and wasm can see this, with `MaxPixels` raised.
  There, `Animation` and `NewAnimationDecoder` also refuse with that code
  an animation whose canvas, `Scale` or `Flip` output and decoder working
  memory exceed the cap together (a 16384x16384 canvas with `Flip`, for
  example), which libwebp, checking each allocation alone, accepts: in
  an address space of 4 GiB they could end `Next` in a fatal out of
  memory.
- Raw VP8/VP8L bitstreams without a RIFF header are accepted by
  `decoder.NewDecoder`, `decoder.NewDecoderBytes`, `webp.Decode`,
  `webp.DecodeConfig` and `webp.GetFeatures`, as in libwebp;
  `image.Decode` / `image.DecodeConfig` only recognize RIFF files (same
  registered magic as v1).

## Benchmarks

The measurements in this README were taken on two machines with
[`benchmarks/run.sh`](benchmarks/run.sh) (see [Reproducing the
measurements](#reproducing-the-measurements)): an **Apple M5 Pro**
(arm64) and an **AMD EPYC 4345P** server (amd64). Absolute times differ
on other hardware; compare the columns of one table with each other.

- **v1**: v1.0.5 with libwebp 1.6.0 (cgo; libwebp uses its own NEON code
  on arm64 and SSE2/SSE4.1/AVX2 code on amd64). Its memory counts only Go
  allocations: libwebp's C heap is not visible to the Go benchmark.
- **v2, pure Go**: this version built with `-tags purego`, the code that
  every other architecture runs (measured here on the same machines).
- **v2 (NEON)**, **v2 (assembly)**: this version as built by default on
  arm64 and amd64.

Method: every benchmark binary is built once and run in 10 rounds; within a
round the three builds run one after another in a rotating order (1 s per
decode benchmark, 2 s per encode benchmark, `-benchmem`), so that changes of
the machine's state affect all of them alike. The tables show medians; the
percentages are the time difference from v1 (benchstat, p < 0.05; "~"
means no significant difference). The 95% confidence interval of every
time is within ±2% of the median on the EPYC server; on the M5 Pro it is
within ±5% for most times (52 of 73) and reaches ±23%. MB = 10^6 bytes
allocated per operation. The CPU time that `UseThreads` and
`ThreadLevel` cost is in [Threads](#threads).

### Apple M5 Pro (arm64)

15 CPU cores, 24 GiB RAM, macOS 27.2.1, Go 1.27.1, darwin/arm64, Homebrew
libwebp 1.6.0; measured on 2026-12-02, for v2.1.0.

| Benchmark | v1 (libwebp) | v2, pure Go (`-tags purego`) | v2 (NEON) |
|---|---|---|---|
| Decode lossy 675x900 (`m4_q75.webp`) | 3.18 ms, 2.57 MB, 21 allocs | 6.58 ms (+107%), 2.50 MB, 10 allocs | 3.02 ms (~), 2.50 MB, 10 allocs |
| ↳ with `UseThreads` | 2.41 ms, 2.57 MB, 21 allocs | 4.31 ms (+78%), 2.51 MB, 24 allocs | 1.96 ms (−19%), 2.50 MB, 17 allocs |
| ↳ scaled to 320x240 (`Scale`) | 3.38 ms, 0.45 MB, 21 allocs | 4.27 ms (+26%), 0.38 MB, 12 allocs | 2.88 ms (−15%), 0.38 MB, 12 allocs |
| ↳ `DecodeInto` (reused buffer) |  | 6.43 ms, 400 B, 6 allocs | 2.92 ms, 400 B, 6 allocs |
| ↳ `DecodeYCbCr` |  | 5.31 ms, 0.98 MB, 9 allocs | 2.85 ms, 0.98 MB, 9 allocs |
| Decode lossy+alpha 3000x2000 (`webp-logo-lossy.webp`) | 10.6 ms, 24.2 MB, 22 allocs | 22.6 ms (+113%), 24.1 MB, 15 allocs | 8.68 ms (−18%), 24.1 MB, 15 allocs |
| ↳ with `UseThreads` | 8.51 ms, 24.2 MB, 22 allocs | 13.0 ms (+53%), 24.1 MB, 36 allocs | 4.33 ms (−49%), 24.1 MB, 36 allocs |
| ↳ scaled to 320x240 (`Scale`) | 13.3 ms, 0.50 MB, 22 allocs | 14.1 ms (+6%), 0.45 MB, 16 allocs | 6.74 ms (−49%), 0.40 MB, 16 allocs |
| ↳ `DecodeInto` (reused buffer) |  | 21.9 ms, 704 B, 9 allocs | 8.40 ms, 704 B, 9 allocs |
| ↳ `DecodeNYCbCrA` |  | 10.8 ms, 15.1 MB, 14 allocs | 7.49 ms, 15.1 MB, 14 allocs |
| Decode lossless 3000x2000 (`webp-logo-lossless.webp`) | 5.71 ms, 24.2 MB, 22 allocs | 2.62 ms (−54%), 24.1 MB, 10 allocs | 2.69 ms (−53%), 24.1 MB, 10 allocs |
| ↳ with `UseThreads` | 5.70 ms, 24.2 MB, 22 allocs | 1.92 ms (−66%), 24.1 MB, 18 allocs | 1.92 ms (−66%), 24.1 MB, 18 allocs |
| ↳ scaled to 320x240 (`Scale`) | 16.9 ms, 0.52 MB, 22 allocs | 6.00 ms (−64%), 0.41 MB, 9 allocs | 3.05 ms (−82%), 0.41 MB, 9 allocs |
| ↳ `DecodeInto` (reused buffer) |  | 2.38 ms, 400 B, 6 allocs | 2.20 ms, 400 B, 6 allocs |
| Encode lossy q75 method 4, 960x1280 JPEG source (`source.jpg`) | 66.1 ms, 117 858 bytes, 4.92 MB, 7 allocs | 116 ms (+75%), 117 918 bytes, 0.13 MB, 8 allocs | 42.7 ms (−35%), 117 918 bytes, 0.13 MB, 8 allocs |
| ↳ with `ThreadLevel` | 62.7 ms, 117 858 bytes, 4.92 MB, 7 allocs | 39.9 ms (−36%), 117 918 bytes, 0.13 MB, 67 allocs | 19.5 ms (−69%), 117 918 bytes, 0.13 MB, 63 allocs |
| ↳ method 0 | 23.1 ms, 150 802 bytes, 4.92 MB, 7 allocs | 25.7 ms (+11%), 149 144 bytes, 0.16 MB, 8 allocs | 16.0 ms (−31%), 149 144 bytes, 0.16 MB, 8 allocs |
| ↳ method 0 with `ThreadLevel` | 21.7 ms, 150 802 bytes, 4.92 MB, 7 allocs | 23.4 ms (+8%), 149 144 bytes, 0.16 MB, 39 allocs | 15.4 ms (−29%), 149 144 bytes, 0.16 MB, 37 allocs |
| ↳ method 6 | 123 ms, 108 840 bytes, 4.92 MB, 7 allocs | 169 ms (+37%), 108 710 bytes, 0.12 MB, 9 allocs | 63.8 ms (−48%), 108 710 bytes, 0.12 MB, 8 allocs |
| ↳ method 6 with `ThreadLevel` | 119 ms, 108 840 bytes, 4.92 MB, 7 allocs | 49.5 ms (−58%), 108 710 bytes, 0.12 MB, 67 allocs | 24.1 ms (−80%), 108 710 bytes, 0.12 MB, 63 allocs |
| Encode lossy+alpha q75 method 4, 3000x2000 logo | 267 ms, 57 584 bytes, 360 B, 5 allocs | 478 ms (+79%), 57 538 bytes, 0.74 MB, 45 allocs | 232 ms (−13%), 57 538 bytes, 0.45 MB, 44 allocs |
| ↳ with `ThreadLevel` | 162 ms, 57 584 bytes, 360 B, 5 allocs | 92.9 ms (−42%), 57 538 bytes, 1.93 MB, 190 allocs | 76.3 ms (−53%), 57 538 bytes, 1.07 MB, 222 allocs |
| Encode lossless level 6, same JPEG source | 395 ms, 1 098 384 bytes, 4.92 MB, 7 allocs | 305 ms (−23%), 1 098 360 bytes, 1.48 MB, 21 allocs | 209 ms (−47%), 1 098 360 bytes, 1.49 MB, 21 allocs |
| ↳ with `ThreadLevel` | 388 ms, 1 098 384 bytes, 4.92 MB, 7 allocs | 155 ms (−60%), 1 098 360 bytes, 1.88 MB, 115 allocs | 108 ms (−72%), 1 098 360 bytes, 1.73 MB, 113 allocs |
| Encode lossless level 0, same JPEG source | 40.3 ms, 1 201 738 bytes, 4.92 MB, 7 allocs | 44.3 ms (+10%), 1 216 356 bytes, 1.41 MB, 17 allocs | 25.7 ms (−36%), 1 216 356 bytes, 1.39 MB, 17 allocs |
| ↳ with `ThreadLevel` | 39.1 ms, 1 201 738 bytes, 4.92 MB, 7 allocs | 33.8 ms (−14%), 1 216 356 bytes, 1.49 MB, 46 allocs | 18.4 ms (−53%), 1 216 356 bytes, 1.37 MB, 46 allocs |

Decoded pixels are identical in all columns (bit-exact with libwebp 1.6
`dwebp`; when scaling, v2 matches libwebp's portable C rescaler, and
libwebp's NEON rescaler used by v1 here rounds a few pixels differently
by 1), and the two v2 columns encode identical bytes. With `UseThreads`
/ `ThreadLevel` the process has 14 helper slots here. The lossless logo
is a 256-colour palette picture, which the NEON kernels do not speed up
at full size; lossless photos and graphics decode 20-55% faster with
them. With v2, lossy pictures scaled to a thumbnail decode faster than
at full size.

#### Throughput under load

The same calls, 15 at a time on the 15 cores (`b.RunParallel`, as on a
busy server), in calls per second; the percentages compare the throughput
with v1. Under full load the run-to-run spread is much larger (±15% at
the median, up to ±48%); "~" marks differences that benchstat does
not find significant. With NEON, v2 completes more calls per second than
v1 in every row but two, where the difference is not significant.

| Call (15 at a time) | v1 (libwebp) | v2, pure Go | v2 (NEON) |
|---|---|---|---|
| Decode lossy 675x900 | 3 981/s | 1 617/s (−59%) | 3 524/s (~) |
| ↳ `UseThreads` | 3 079/s | 1 536/s (−50%) | 3 516/s (+14%) |
| Decode lossy+alpha 3000x2000 | 875/s | 312/s (−64%) | 1 095/s (+25%) |
| ↳ `UseThreads` | 667/s | 372/s (−44%) | 938/s (+41%) |
| Decode lossless 3000x2000 | 1 377/s | 2 379/s (+73%) | 2 339/s (+70%) |
| ↳ `UseThreads` | 1 283/s | 2 325/s (+81%) | 2 338/s (+82%) |
| Encode lossy q75 method 0, 1.2 MP | 426/s | 326/s (−24%) | 682/s (+60%) |
| ↳ `ThreadLevel` | 439/s | 395/s (−10%) | 614/s (+40%) |
| Encode lossy q75 method 4, 1.2 MP | 147/s | 79/s (−46%) | 224/s (+53%) |
| ↳ `ThreadLevel` | 160/s | 68/s (−58%) | 235/s (+47%) |
| Encode lossy q75 method 6, 1.2 MP | 75/s | 58/s (−23%) | 151/s (+100%) |
| ↳ `ThreadLevel` | 84/s | 59/s (−29%) | 139/s (+67%) |
| Encode lossy+alpha q75, 3000x2000 | 29/s | 16/s (−45%) | 39/s (+32%) |
| ↳ `ThreadLevel` | 34/s | 18/s (−47%) | 37/s (~) |
| Encode lossless level 6, 1.2 MP | 24/s | 30/s (+27%) | 43/s (+81%) |
| ↳ `ThreadLevel` | 23/s | 31/s (+32%) | 45/s (+93%) |
| Encode lossless level 0, 1.2 MP | 269/s | 239/s (~) | 404/s (+50%) |
| ↳ `ThreadLevel` | 238/s | 199/s (−16%) | 386/s (+62%) |

#### Peak memory

Peak resident memory of a whole process (`getrusage` maxrss, one workload
per process, median of 3 runs with the range when the runs differ by more
than 10%; default `GOGC`, no `GOMEMLIMIT` unless stated; for the encodes
also the wall time of the run). The 12 MP pictures are generated from
`source.jpg`: tiled for the lossy encode, upscaled for the lossless one
(tiling would make a lossless encode unrealistically cheap).

| Workload | v1 (libwebp) | v2, pure Go | v2 (NEON) |
|---|---|---|---|
| One 12 MP lossy encode (4000x3000 `*image.YCbCr`, q75; the source takes 18 MB) | 164 MB, 0.62 s | 67 MB, 1.12 s | 67 MB, 0.41 s |
| ↳ with `ThreadLevel` | 164 MB, 0.59 s | 69 MB, 0.29 s | 69 MB, 0.15 s |
| One 12 MP lossless level 6 encode (upscaled photo) | 340 MB, 4.38 s | 213 MB, 3.05 s | 213 MB, 2.06 s |
| Three 12 MP lossless level 6 encodes in a row | 434 MB, 12.60 s | 224 MB, 9.38 s | 223 MB, 6.31 s |
| ↳ with `GOMEMLIMIT=450MiB` | 434 MB, 12.98 s | 399 MB, 9.48 s | 400 MB, 6.29 s |
| One 12 MP lossless decode (output 48 MB) | 118 MB | 71 MB | 70 MB |
| 15 goroutines x 4 decodes of the 6 MP lossless logo | 1147 MB (1124-1270) | 930 MB (784-1000) | 880 MB (784-961) |
| ↳ `DecodeInto`, one buffer per goroutine |  | 401 MB | 401 MB |
| 15 goroutines x 4 decodes of the 6 MP lossy+alpha logo | 945 MB | 865 MB | 940 MB (886-1032) |
| ↳ `DecodeInto`, one buffer per goroutine |  | 408 MB | 408 MB |

The output image (24 MB for 3000x2000) dominates the decoder's memory
(with `Decode`, how many outputs are still waiting for the garbage
collector varies from run to run); the decoder itself keeps O(width)
state. v1 converts every source other than `*image.NRGBA` to
`*image.NRGBA` in Go before calling libwebp (the 4.9 MB per encode of the
JPEG source above); v2's lossless `webp.Encode` converts it straight into
the encoder's working image (one 48 MB copy of the 12 MP picture instead
of two). A large lossless encode keeps its working set in the
encoder's retained budget (see [Running on a server](#running-on-a-server)),
so back-to-back encodes reuse it instead of allocating it again before the
garbage collector has reclaimed it; under `GOMEMLIMIT=450MiB` the budget
(an eighth of the limit) is too small to keep it, and the collector paces
the peak instead. Compared with `golang.org/x/image/webp` (decoder only),
the first pure Go v2 already decoded lossy pictures 1.6-2.6x and lossless
pictures 1.7-3.4x faster, with far fewer allocations.

### AMD EPYC 4345P (amd64)

A bare-metal server: AMD EPYC 4345P (Zen 5, 8 cores in one core complex
with a 32 MB L3 cache, SMT off, `performance` frequency governor), 60 GiB
RAM, Ubuntu 22.04 (Linux 5.15), Go 1.27.1, linux/amd64, libwebp 1.6.0
built from source; measured on 2026-12-02, for v2.1.0, with nothing else
running, the same method and the same `benchmarks/run.sh` as above. The
CPU has AVX-512 with VBMI and full-width 512-bit units, so v2 runs its
AVX-512 level: the trellis quantization of method 6 and the lossless
encoder's hash chain search and RLE parse run AVX-512 kernels, and with
VBMI so do the lossless decoder's palette lookups, the rescaler's shrink
of RGBA rows and the fancy upsampling; every other kernel runs the code of
the AVX2 level.

| Benchmark | v1 (libwebp) | v2, pure Go (`-tags purego`) | v2 (assembly) |
|---|---|---|---|
| Decode lossy 675x900 (`m4_q75.webp`) | 3.33 ms, 2.57 MB, 21 allocs | 8.12 ms (+144%), 2.50 MB, 10 allocs | 3.03 ms (−9%), 2.50 MB, 10 allocs |
| ↳ with `UseThreads` | 2.46 ms, 2.57 MB, 21 allocs | 5.54 ms (+126%), 2.51 MB, 24 allocs | 2.00 ms (−18%), 2.50 MB, 17 allocs |
| ↳ scaled to 320x240 (`Scale`) | 3.40 ms, 0.45 MB, 21 allocs | 4.70 ms (+38%), 0.38 MB, 12 allocs | 2.81 ms (−17%), 0.38 MB, 12 allocs |
| ↳ `DecodeInto` (reused buffer) |  | 7.95 ms, 400 B, 6 allocs | 2.90 ms, 400 B, 6 allocs |
| ↳ `DecodeYCbCr` |  | 6.35 ms, 0.98 MB, 9 allocs | 2.91 ms, 0.98 MB, 9 allocs |
| Decode lossy+alpha 3000x2000 (`webp-logo-lossy.webp`) | 14.6 ms, 24.2 MB, 22 allocs | 29.3 ms (+100%), 24.1 MB, 16 allocs | 7.52 ms (−49%), 24.1 MB, 15 allocs |
| ↳ with `UseThreads` | 12.9 ms, 24.2 MB, 22 allocs | 18.4 ms (+43%), 24.2 MB, 37 allocs | 4.49 ms (−65%), 24.1 MB, 36 allocs |
| ↳ scaled to 320x240 (`Scale`) | 10.9 ms, 0.50 MB, 22 allocs | 13.1 ms (+20%), 0.41 MB, 16 allocs | 5.60 ms (−49%), 0.42 MB, 16 allocs |
| ↳ `DecodeInto` (reused buffer) |  | 28.3 ms, 704 B, 9 allocs | 6.55 ms, 704 B, 9 allocs |
| ↳ `DecodeNYCbCrA` |  | 12.7 ms, 15.1 MB, 14 allocs | 6.69 ms, 15.1 MB, 14 allocs |
| Decode lossless 3000x2000 (`webp-logo-lossless.webp`) | 5.93 ms, 24.2 MB, 22 allocs | 3.72 ms (−37%), 24.1 MB, 10 allocs | 2.75 ms (−54%), 24.1 MB, 10 allocs |
| ↳ with `UseThreads` | 5.93 ms, 24.2 MB, 22 allocs | 3.08 ms (−48%), 24.1 MB, 18 allocs | 2.44 ms (−59%), 24.1 MB, 18 allocs |
| ↳ scaled to 320x240 (`Scale`) | 8.31 ms, 0.52 MB, 22 allocs | 7.53 ms (−9%), 0.42 MB, 10 allocs | 2.37 ms (−71%), 0.41 MB, 9 allocs |
| ↳ `DecodeInto` (reused buffer) |  | 3.06 ms, 400 B, 6 allocs | 1.84 ms, 400 B, 6 allocs |
| Encode lossy q75 method 4, 960x1280 JPEG source (`source.jpg`) | 70.5 ms, 117 858 bytes, 4.92 MB, 7 allocs | 141 ms (+100%), 117 918 bytes, 0.13 MB, 9 allocs | 42.2 ms (−40%), 117 918 bytes, 0.13 MB, 8 allocs |
| ↳ with `ThreadLevel` | 68.8 ms, 117 858 bytes, 4.92 MB, 7 allocs | 42.3 ms (−39%), 117 918 bytes, 0.13 MB, 66 allocs | 19.9 ms (−71%), 117 918 bytes, 0.13 MB, 62 allocs |
| ↳ method 0 | 23.0 ms, 150 802 bytes, 4.92 MB, 7 allocs | 26.8 ms (+17%), 149 144 bytes, 0.16 MB, 8 allocs | 14.4 ms (−37%), 149 144 bytes, 0.16 MB, 8 allocs |
| ↳ method 0 with `ThreadLevel` | 22.6 ms, 150 802 bytes, 4.92 MB, 7 allocs | 24.3 ms (+8%), 149 144 bytes, 0.16 MB, 40 allocs | 14.0 ms (−38%), 149 144 bytes, 0.16 MB, 37 allocs |
| ↳ method 6 | 143 ms, 108 840 bytes, 4.92 MB, 7 allocs | 192 ms (+34%), 108 710 bytes, 0.12 MB, 9 allocs | 58.6 ms (−59%), 108 710 bytes, 0.12 MB, 8 allocs |
| ↳ method 6 with `ThreadLevel` | 142 ms, 108 840 bytes, 4.92 MB, 7 allocs | 54.7 ms (−61%), 108 710 bytes, 0.12 MB, 66 allocs | 23.5 ms (−83%), 108 710 bytes, 0.12 MB, 63 allocs |
| Encode lossy+alpha q75 method 4, 3000x2000 logo | 278 ms, 57 584 bytes, 362 B, 5 allocs | 550 ms (+98%), 57 538 bytes, 0.60 MB, 46 allocs | 235 ms (−15%), 57 538 bytes, 0.51 MB, 45 allocs |
| ↳ with `ThreadLevel` | 159 ms, 57 584 bytes, 360 B, 5 allocs | 111 ms (−30%), 57 538 bytes, 1.14 MB, 124 allocs | 76.3 ms (−52%), 57 538 bytes, 0.94 MB, 166 allocs |
| Encode lossless level 6, same JPEG source | 332 ms, 1 098 384 bytes, 4.92 MB, 7 allocs | 318 ms (−4%), 1 098 360 bytes, 1.48 MB, 21 allocs | 200 ms (−40%), 1 098 360 bytes, 1.42 MB, 21 allocs |
| ↳ with `ThreadLevel` | 333 ms, 1 098 384 bytes, 4.92 MB, 7 allocs | 159 ms (−52%), 1 098 360 bytes, 1.93 MB, 114 allocs | 98.1 ms (−71%), 1 098 360 bytes, 1.68 MB, 113 allocs |
| Encode lossless level 0, same JPEG source | 33.8 ms, 1 201 738 bytes, 4.92 MB, 7 allocs | 47.5 ms (+40%), 1 216 356 bytes, 1.39 MB, 17 allocs | 23.2 ms (−32%), 1 216 356 bytes, 1.38 MB, 17 allocs |
| ↳ with `ThreadLevel` | 34.0 ms, 1 201 738 bytes, 4.92 MB, 7 allocs | 36.7 ms (+8%), 1 216 356 bytes, 1.50 MB, 46 allocs | 14.3 ms (−58%), 1 216 356 bytes, 1.37 MB, 46 allocs |

The two v2 columns decode identical pixels and encode identical bytes.
With `UseThreads` / `ThreadLevel` the process has 7 helper slots here.
All 8 cores share one L3 cache, so the lossless decode with `UseThreads`
starts its helper (see [Threads](#threads)): it takes 12% less time than
without the flag, 17% less in pure Go.

The lossless logo is a 256-colour palette picture, whose lookups use
AVX-512 VBMI here. The same binary run at the AVX2 level
(`GODEBUG=cpu.avx512f=off`, 6 interleaved rounds) took 22% longer for
the lossless decode (12% with `UseThreads`, 50% scaled, 47% with
`DecodeInto`), 10% longer for the lossy+alpha decode (1% with
`UseThreads`, 7% scaled, 14% with `DecodeInto`, 6% with
`DecodeNYCbCrA`), 10% for the method 6 encode (3% with `ThreadLevel`),
6% for the lossless level 0 encode (10% with `ThreadLevel`) and 4% for
the lossy+alpha encode (5% with `ThreadLevel`). The lossy 675x900
decodes, the method 0 and 4 encodes and the lossless level 6 encode took
the same time at both levels (within 2%).

#### Throughput under load, amd64

The same calls, 8 at a time on the 8 cores, in calls per second; the
percentages compare the throughput with v1. With the assembly, v2
completes more calls per second than v1 in every row.

| Call (8 at a time) | v1 (libwebp) | v2, pure Go | v2 (assembly) |
|---|---|---|---|
| Decode lossy 675x900 | 1 838/s | 906/s (−51%) | 2 412/s (+31%) |
| ↳ `UseThreads` | 1 793/s | 918/s (−49%) | 2 417/s (+35%) |
| Decode lossy+alpha 3000x2000 | 302/s | 239/s (−21%) | 547/s (+81%) |
| ↳ `UseThreads` | 307/s | 239/s (−22%) | 488/s (+59%) |
| Decode lossless 3000x2000 | 403/s | 570/s (+41%) | 569/s (+41%) |
| ↳ `UseThreads` | 403/s | 568/s (+41%) | 568/s (+41%) |
| Encode lossy q75 method 0, 1.2 MP | 280/s | 269/s (−4%) | 498/s (+78%) |
| ↳ `ThreadLevel` | 269/s | 268/s (~) | 496/s (+84%) |
| Encode lossy q75 method 4, 1.2 MP | 99/s | 50/s (−49%) | 169/s (+72%) |
| ↳ `ThreadLevel` | 95/s | 51/s (−47%) | 168/s (+76%) |
| Encode lossy q75 method 6, 1.2 MP | 49/s | 37/s (−25%) | 120/s (+143%) |
| ↳ `ThreadLevel` | 47/s | 37/s (−21%) | 120/s (+154%) |
| Encode lossy+alpha q75, 3000x2000 | 20/s | 11/s (−45%) | 25/s (+28%) |
| ↳ `ThreadLevel` | 21/s | 12/s (−45%) | 28/s (+32%) |
| Encode lossless level 6, 1.2 MP | 21/s | 23/s (+9%) | 34/s (+66%) |
| ↳ `ThreadLevel` | 21/s | 22/s (+5%) | 35/s (+68%) |
| Encode lossless level 0, 1.2 MP | 181/s | 143/s (−21%) | 266/s (+47%) |
| ↳ `ThreadLevel` | 181/s | 143/s (−21%) | 261/s (+44%) |

#### Peak memory, amd64

Measured as on the M5 Pro (`getrusage` maxrss, median of 3 runs with the
range when the runs differ by more than 10%; wall time of the encodes).
v2 peaks lower than v1 in every row.

| Workload | v1 (libwebp) | v2, pure Go | v2 (assembly) |
|---|---|---|---|
| One 12 MP lossy encode (4000x3000 `*image.YCbCr`, q75; the source takes 18 MB) | 162 MB, 0.69 s | 64 MB, 1.35 s | 63 MB, 0.40 s |
| ↳ with `ThreadLevel` | 160 MB, 0.67 s | 65 MB, 0.29 s | 66 MB, 0.14 s |
| One 12 MP lossless level 6 encode (upscaled photo) | 326 MB, 3.72 s | 209 MB, 3.14 s | 209 MB, 1.97 s |
| Three 12 MP lossless level 6 encodes in a row | 528 MB (448-533), 11.31 s | 219 MB, 9.49 s | 219 MB, 5.85 s |
| ↳ with `GOMEMLIMIT=450MiB` | 532 MB (448-533), 11.19 s | 396 MB, 9.45 s | 396 MB, 5.83 s |
| One 12 MP lossless decode (output 48 MB) | 116 MB | 68 MB | 67 MB |
| 15 goroutines x 4 decodes of the 6 MP lossless logo | 1168 MB (1142-1336) | 584 MB (565-627) | 601 MB (550-865) |
| ↳ `DecodeInto`, one buffer per goroutine |  | 392 MB (319-394) | 395 MB |
| 15 goroutines x 4 decodes of the 6 MP lossy+alpha logo | 900 MB | 736 MB (724-809) | 666 MB (610-706) |
| ↳ `DecodeInto`, one buffer per goroutine |  | 403 MB | 402 MB |

#### Building with GOAMD64=v3

`GOAMD64=v3` lets the Go compiler use x86-64-v3 instructions (AVX2,
BMI2, FMA...) in Go code, and the binary then runs only on such CPUs. It
does not change the assembly kernels, which are picked at run time either
way. One call at a time on the same server (8 rounds, same method; the
percentages compare with v1):

| Benchmark | v1 (libwebp) | v2, pure Go | v2, pure Go, `GOAMD64=v3` | v2 (assembly) | v2 (assembly), `GOAMD64=v3` |
|---|---|---|---|---|---|
| Decode lossy 675x900 | 3.32 ms | 8.24 ms (+148%) | 7.90 ms (+138%) | 3.02 ms (−9%) | 2.89 ms (−13%) |
| Decode lossy+alpha 3000x2000 | 14.6 ms | 29.2 ms (+100%) | 28.8 ms (+98%) | 7.51 ms (−49%) | 7.36 ms (−50%) |
| Decode lossless 3000x2000 | 5.95 ms | 3.73 ms (−37%) | 3.71 ms (−38%) | 2.70 ms (−55%) | 2.71 ms (−54%) |
| Encode lossy q75 method 0, 1.2 MP | 22.9 ms | 26.5 ms (+16%) | 26.5 ms (+16%) | 14.3 ms (−37%) | 14.3 ms (−37%) |
| Encode lossy q75 method 4, 1.2 MP | 70.5 ms | 139 ms (+97%) | 139 ms (+98%) | 41.5 ms (−41%) | 42.2 ms (−40%) |
| Encode lossy q75 method 6, 1.2 MP | 143 ms | 192 ms (+34%) | 192 ms (+35%) | 58.2 ms (−59%) | 57.9 ms (−59%) |
| Encode lossless level 6, 1.2 MP | 332 ms | 316 ms (−5%) | 316 ms (−5%) | 202 ms (−39%) | 201 ms (−39%) |
| Encode lossless level 0, 1.2 MP | 33.9 ms | 47.5 ms (+40%) | 47.2 ms (+39%) | 23.0 ms (−32%) | 22.8 ms (−33%) |

The pure Go build gains 4% from it on the lossy decode and 1% on the
lossy+alpha decode, and moves by less than 1% elsewhere (geomean
−0.8%). With the assembly, the lossy decode, whose bitstream parsing is
Go code, gains 4% and the lossy+alpha decode 2%; the rest moves by less
than 2% (geomean −0.8%).

### Reproducing the measurements

The benchmarks live in [`benchmarks/`](benchmarks), a separate Go module
(so that the library itself depends neither on v1 nor on cgo): the
workloads are defined once in [`benchmarks/suite`](benchmarks/suite/suite.go)
and run through two thin adapters, `benchmarks/v1` (v1.0.5 + libwebp) and
`benchmarks/v2` (this repository).

```bash
# v1 needs cgo and libwebp with its pkg-config file:
brew install webp pkg-config                 # macOS
go install golang.org/x/perf/cmd/benchstat@latest

make bench-compare        # runs benchmarks/run.sh: every table above, about an hour
```

On Linux, build libwebp 1.6.0 from source: distributions ship older
releases (Ubuntu 24.04 has 1.3.2), and the numbers above are for 1.6.0.
`/usr/local` comes first in `pkg-config`'s and the dynamic linker's search
paths, so v1 then uses it even with the distribution's `libwebp-dev`
installed (`env.txt` reports the version found):

```bash
sudo apt install build-essential cmake pkg-config
curl -fsSLO https://storage.googleapis.com/downloads.webmproject.org/releases/webp/libwebp-1.6.0.tar.gz
curl -fsSLO https://storage.googleapis.com/downloads.webmproject.org/releases/webp/libwebp-1.6.0.tar.gz.asc
gpg --verify libwebp-1.6.0.tar.gz.asc       # WebP release key 6B0E6B70976DE303EDF2F601F9C3D6BDB8232B5D
tar -xzf libwebp-1.6.0.tar.gz && cd libwebp-1.6.0
cmake -S . -B build -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=ON
cmake --build build -j"$(nproc)" && sudo cmake --install build && sudo ldconfig
```

The amd64 tables were measured that way, with the whole machine to
themselves (`benchmarks/run.sh` uses every core; nothing else ran).

The results go to `benchmarks/out/`:

- `benchstat.txt`: the main table and the [Threads](#threads) table.
  Columns `v1.txt`, `v2-purego.txt` and `v2.txt` are v1, v2 pure Go and
  v2 (NEON or assembly); `sec/op` is the time, `cpu-sec/op` the CPU
  time, `B/op` and `allocs/op` the allocations, `bytes` the size of the
  encoded file; "vs base" is the difference from v1 with its p-value;
- `benchstat-saturation.txt`: [Throughput under load](#throughput-under-load)
  (sec/op there is the inverse of the throughput);
- `rss.txt`: [Peak memory](#peak-memory);
- `env.txt`: the machine, Go and libwebp versions and the load average;
  `raw/`: the raw `go test -bench` outputs.

Shorter runs and single benchmarks:

```bash
ROUNDS=3 RSS_ROUNDS=1 SAT=0 benchmarks/run.sh    # a quick look, about 10 minutes
BUILDS="v2-purego v2" benchmarks/run.sh          # without libwebp (v2 only)

cd benchmarks
go test -run '^$' -bench 'Decode/lossy675x900' -benchmem -count 6 ./v1 ./v2
go test -run '^$' -bench 'Encode/lossy-q75-m4' -benchmem -count 6 -tags purego ./v2
```

Expect other absolute numbers on other machines and a few percent of
difference between runs on the same one: close other heavy programs
during a run, and compare the columns of one run rather than numbers from
different machines. The correctness statements above are checked by the
tests: `go test -tags interop ./...` (libwebp tools in `PATH`) compares
decoded pixels with libwebp's `dwebp`, decodes the files v2 encodes with
`dwebp`, and compares their sizes and quality with `cwebp`'s; `go test
./...` checks that the assembly (at every level the machine supports) and
pure Go code paths produce the same output.

For a quick check of v2 alone, `make bench` runs the `webp` package
benchmarks.

## Tests

```bash
go test ./...                              # unit, round-trip and conformance tests
go test -tags purego ./...                 # the same on the pure Go code path
go test -tags interop ./...                # also compare with cwebp/dwebp (libwebp tools in PATH)
ANIM_RAW=/tmp/anim_raw make interop      # also animations against libwebp's WebPAnimDecoder
REFINE_RECT=/tmp/refine_rect make interop  # also AnimationEncoder's rectangles against libwebp's
go test -tags interop -run '^TestAnimSizeTable$' -v ./encoder  # AnimationEncoder's sizes next to img2webp's
go test -run '^$' -fuzz FuzzDecode -fuzztime 20s ./decoder
make cover                                 # coverage of the whole module, as CI reports it
go tool cover -html=coverage.txt           # browse that coverage report
```

`anim_raw` is `decoder/testdata/anim/anim_raw.c` built against libwebp
1.6.0, as `decoder/testdata/anim/gen.sh` shows (`refine_rect` is
`encoder/testdata/anim/refine_rect.c`, built as its comment shows). With
`anim_raw`, `TestInteropReplayCorpus` compares libwebp and this package on
the seeds and committed corpora of the fuzz targets that read WebP files:
the verdicts, the frame tables and the posters. `REPLAY_CORPUS` adds
directories (a list like `PATH`) of corpus files or raw inputs, such as
the corpora that fuzzing those targets leaves in the cache. `go test
-fuzz` leaves them in `$(go env GOCACHE)/fuzz`. The test fails unless
each directory listed exists and gives at least one input (a `[]byte` or
`string` value of a corpus file, or a raw file). A target that found
nothing new has no directory in the cache, so list only the directories
of these targets that exist:

```bash
C=$(go env GOCACHE)/fuzz/github.com/kolesa-team/go-webp/v2 X= R=
for t in decoder/FuzzDecode decoder/FuzzNewDecoderStream decoder/FuzzNewDecoderBytes \
    decoder/FuzzAnimDecode internal/container/FuzzDemux internal/container/FuzzParse; do
    for d in "$C/$t" ${X:+"$X/${t%/*}/testdata/fuzz/${t##*/}"}; do
        if [ -d "$d" ]; then R=$R${R:+:}$d; fi
    done
done
CI=true ANIM_RAW=/tmp/anim_raw REPLAY_CORPUS=$R \
  go test -count=1 -tags interop -run '^TestInteropReplayCorpus$' -v ./decoder
```

The fuzz campaign (below) keeps its corpora in `<out>/gocache/fuzz`
(`<out>` is its `-o` directory), not in `$(go env GOCACHE)`, and its new
failing inputs in `<out>/crashers`. For a campaign set `C` to
`<out>/gocache/fuzz/github.com/kolesa-team/go-webp/v2` and `X` to
`<out>/crashers`: the loop then adds the crashers of these targets too.
Replay on Linux or macOS, where anim_raw builds against libwebp; from a
Windows machine, copy `<out>/gocache/fuzz` and `<out>/crashers` there
first. Do not list `<out>/crashers` itself: the campaign makes it when
it starts, so it is empty when the campaign found nothing, and it may
hold only the crashers of targets that take numbers only, which give no
input. `go test -fuzz` writes its failing inputs into the checkout,
where the test reads them anyway. Corpus files without a `[]byte` or
`string` value (of the targets that take numbers only) are skipped and
counted, so `$C` itself also works, though it replays the byte inputs of
every other target too.

For a replay of the corpora that fuzzing leaves, in the cache or after a
campaign, build `anim_raw` against libwebp without its SIMD code. A
default build of libwebp 1.6.0 (a prebuilt tarball, Homebrew's, or one
built as in [Reproducing the measurements](#reproducing-the-measurements))
runs SSE2 or NEON inverse DCTs. They work in 16-bit lanes and give the
pixels of libwebp's C code for the coefficients an encoder produces, but
fuzzed inputs can have much larger ones, and on some of those the C,
SSE2 and NEON code give three different pictures. This package decodes
as the C code does on every input, so against a SIMD build
`TestInteropReplayCorpus` fails on such inputs with "the poster differs
from libwebp's first canvas". The other interop tests, and this one on
the seeds and committed corpora alone, pass against a default build: CI
runs them against the linux-x86-64 and linux-aarch64 tarballs. To build
libwebp 1.6.0 without SIMD, in the directory where its release tarball
is unpacked:

```bash
cmake -S libwebp-1.6.0 -B /tmp/webp-build -DWEBP_ENABLE_SIMD=OFF \
  -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX=/tmp/libwebp-c \
  -DCMAKE_INSTALL_LIBDIR=lib
cmake --build /tmp/webp-build && cmake --install /tmp/webp-build
```

Then build `anim_raw` as `gen.sh` shows, with `LIBWEBP_DIR=/tmp/libwebp-c`.

`TestInteropXImage` builds a program that also links in
`golang.org/x/image/webp` (fetched through `GOPROXY` unless the module
cache holds it) and checks what [Decode](#decode) and the tables say of
`image.Decode` and `image.DecodeConfig` in such a program.

CI measures the coverage of its linux/amd64 run (the Coverage badge at the
top) and fails when the total drops below 95%. The report of master, the
same as `go tool cover -html` shows, is at
[kolesa-team.github.io/go-webp](https://kolesa-team.github.io/go-webp/).

Before a release, one fuzz campaign of 21 to 24 hours runs every fuzz
target that builds on a dedicated machine, under Linux, macOS or Windows
(in Git Bash): [campaign.sh](.github/fuzz/campaign.sh) (the comment at
its top says how; `campaign_test.sh` next to it checks the script with a
fake `go`). A target that does not build there is fuzzed by a manual run
of the Fuzz workflow. With a Windows/amd64 machine those are
`FuzzKernelsGuarded` (Linux and macOS only) and `FuzzEncodeNEONMatchesGo`
(arm64 only): tier `all`, targets
`^internal/(resample\.FuzzKernelsGuarded|vp8enc\.FuzzEncodeNEONMatchesGo)$`,
arch `both`, minutes `30`.
The release ships only if these runs find no new failure. CI fuzzes only
on demand, with no schedule: Actions > Fuzz > Run workflow
([fuzz.yml](.github/workflows/fuzz.yml)) fuzzes a branch for a few
minutes per target on linux/amd64 or linux/arm64, and opens an issue for
each target that fails. `go run ./internal/cmd/fuzzraw` turns a fuzz
corpus into raw files for other tools.

## License
MIT licensed. See the LICENSE file for details.

Parts of the codec are adapted from [libwebp](https://chromium.googlesource.com/webm/libwebp)
(Copyright 2010 Google Inc., BSD-3-Clause); see the NOTICE file.
