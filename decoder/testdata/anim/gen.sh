#!/bin/sh
# Regenerates the animated WebP fixtures of this directory with the libwebp
# 1.6.0 command line tools (cwebp, webpmux, img2webp and gif2webp, from
# PATH) and two Go programs: gen draws the source pictures, craft makes the
# craft_* files by mutating bytes. The output is the same, byte for byte, on
# macOS, linux/amd64 and linux/arm64; TestAnimFixturesRegen
# (decoder/anim_interop_test.go, make anim-fixtures) runs this script and
# compares. That check is informational: the committed fixtures and
# manifest.txt are the reference, and CI does not fail on it.
#
#   usage: gen.sh [outdir]      (outdir defaults to this directory)
#
# Fixtures (each made from the ones before it where it says so):
#   mux_*     webpmux frames from cwebp stills: offsets, dispose, blend,
#             keyframes, durations, loop count and background colour;
#             mux_wide_* have lossy frames 130 px wide and more (the AVX-512
#             VBMI upsampler runs from 65 px) at non-zero offsets
#   seq_*, spr_*
#             img2webp sequences: sub-rectangles, dispose to background,
#             lossy, lossless and mixed frames; spr_clear_opaque_* have
#             no alpha flag and a transparent canvas around frame 1
#   gif_lossy gif2webp
#   gif_ticker
#             gif2webp, lossless: a 480x40 text ticker, whose frames
#             blend with alphas of 0 and 255 in runs of about 4 pixels
#             (the select-only blocks of the SIMD blend kernels;
#             BenchmarkAnimationDecoder/ticker480x40)
#   craft_*   craft: malformed and unusual files (see craft/main.go)
# The intermediate files stay in a temporary directory.
#
# manifest.txt is not written here: it records what libwebp's
# WebPAnimDecoder makes of the fixtures, as anim_raw.c dumps it. Build
# anim_raw against libwebp 1.6.0 (LIBWEBP_DIR holds include/webp and the
# static libraries: a libwebp-1.6.0-linux-* tarball, or /opt/homebrew) and
# write the manifest from this directory:
#
#   cc -O2 -I"$LIBWEBP_DIR/include" anim_raw.c "$LIBWEBP_DIR/lib/libwebpdemux.a" \
#     "$LIBWEBP_DIR/lib/libwebp.a" "$LIBWEBP_DIR/lib/libsharpyuv.a" -lm -o /tmp/anim_raw
#   ANIM_RAW=/tmp/anim_raw ANIM_MANIFEST_UPDATE=1 \
#     go test -tags interop -run TestInteropAnimManifest ../..
set -eu

here=$(cd "$(dirname "$0")" && pwd)
out=${1:-$here}
mkdir -p "$out"
out=$(cd "$out" && pwd)

# libwebp's main branch changes the animation encoder of img2webp and
# gif2webp after 1.6.0; the fixtures are those of 1.6.0.
for t in cwebp webpmux img2webp gif2webp; do
	if ! v=$("$t" -version 2>&1); then
		echo "gen.sh: $t not found or failed" >&2
		exit 1
	fi
	case $v in
	*1.6.0*) ;;
	*)
		echo "gen.sh: $t is not libwebp 1.6.0: $v" >&2
		exit 1
		;;
	esac
done

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

(cd "$here" && go run ./gen "$tmp/src")
cd "$tmp/src"

# Still images for webpmux.
cwebp -quiet -lossless -exact a20x16.png -o a.webp
cwebp -quiet -q 60 -exact b24x20.png -o b.webp
cwebp -quiet -lossless -exact c16x16.png -o c.webp
cwebp -quiet -q 75 bg64x48.png -o bg.webp
cwebp -quiet -lossless -exact full_alpha64x48.png -o fa.webp
cwebp -quiet -q 70 -exact full_alpha64x48.png -o fa_lossy.webp
cwebp -quiet -q 80 o30x10.png -o o.webp
cwebp -quiet -q 60 -exact wide_a136x64.png -o wa.webp
cwebp -quiet -q 60 wide_b130x80.png -o wb.webp
cwebp -quiet -q 60 -exact wide_c133x57.png -o wc.webp
cwebp -quiet -q 60 -exact wide_full160x96.png -o wfull.webp

# webpmux -frame FILE +DURATION+X+Y+DISPOSE(0 none, 1 background)+b|-b
# (blend or not). The canvas is the bounding box of the frames; odd offsets
# are rounded down to even ones.
webpmux -frame bg.webp +100+0+0+0+b -frame fa.webp +100+0+0+0+b \
	-frame a.webp +100+10+8+0+b -o ../mux_bg_then_fa.webp
webpmux -frame bg.webp +100+0+0+0+b -frame a.webp +100+10+8+0+b \
	-frame b.webp +100+30+20+0+b -frame fa.webp +100+0+0+0+b \
	-frame c.webp +100+40+0+0-b -o ../mux_blend_over_opaque.webp
webpmux -frame fa.webp +100+0+0+0-b -frame a.webp +100+10+8+0+b \
	-frame b.webp +100+20+10+0+b -frame fa_lossy.webp +100+0+0+0+b \
	-frame c.webp +100+30+20+1+b -frame a.webp +100+30+24+0+b \
	-loop 3 -o ../mux_blend_translucent.webp
webpmux -frame o.webp +0+0+0+0+b -frame a.webp +1+10+8+1-b \
	-frame c.webp +16777215+40+30+0+b -frame b.webp +7+20+20+0+b \
	-loop 65535 -bgcolor 128,10,20,30 -o ../mux_durations_loop_bg.webp
webpmux -frame bg.webp +100+0+0+0+b -frame a.webp +100+10+8+1+b \
	-frame fa.webp +100+0+0+0+b -o ../mux_findblendrange.webp
webpmux -frame a.webp +100+10+8+1+b -frame b.webp +100+30+20+0+b \
	-frame c.webp +100+20+10+1+b -frame fa.webp +100+0+0+0+b \
	-frame a.webp +100+0+0+1+b -frame b.webp +100+6+4+0+b \
	-o ../mux_keyframe_dispose.webp
webpmux -frame a.webp +50+10+8+0+b -frame bg.webp +50+0+0+0+b \
	-frame a.webp +50+20+20+0+b -frame fa_lossy.webp +50+0+0+0-b \
	-frame c.webp +50+2+2+0+b -o ../mux_keyframe_full.webp
# A chain of keyframes that shows two frames late: frame 2 covers the
# canvas, has alpha and is blended (not a keyframe) and is disposed to the
# background, so frame 3 is a keyframe for that; frame 3 is disposed too,
# so frame 4 is a keyframe for following one, and is not blended over the
# transparent pixels outside frame 3.
webpmux -frame a.webp +100+10+8+0+b -frame fa.webp +100+0+0+1+b \
	-frame c.webp +100+20+10+1+b -frame a.webp +100+36+24+0+b \
	-o ../mux_keyframe_chain.webp
webpmux -frame a.webp +100+11+9+0+b -frame c.webp +100+3+5+0+b \
	-o ../mux_odd_offsets.webp
# 160x96, frame 1 at an offset (the canvas around it stays transparent).
webpmux -frame wa.webp +100+12+8+0+b -frame wb.webp +100+30+16+1-b \
	-frame wc.webp +100+26+38+0+b -o ../mux_wide_lossy.webp
# 160x96, frame 1 covers the canvas; the last frame ends at its corner.
webpmux -frame wfull.webp +80+0+0+0-b -frame wc.webp +80+14+20+1+b \
	-frame wa.webp +80+24+32+0+b -o ../mux_wide_lossy_full.webp

# img2webp: -d sets the duration of the frames after it.
img2webp -loop 0 -lossless -exact -d 80 seq0.png seq1.png seq2.png seq3.png \
	seq4.png seq5.png -o ../seq_lossless_exact.webp
img2webp -min_size -lossy -q 60 -d 1 seq0.png -d 10 seq1.png -d 100000 seq2.png \
	-o ../seq_minsize_dur.webp
img2webp -lossy -q 80 -d 60 spr_bg0.png spr_bg1.png spr_bg2.png spr_bg3.png \
	spr_bg4.png -o ../spr_bg_lossy.webp
img2webp -lossy -q 80 -d 60 spr_clear0.png spr_clear1.png spr_clear2.png \
	spr_clear3.png spr_clear4.png -o ../spr_clear_lossy.webp
img2webp -mixed -kmin 1 -kmax 2 -q 75 -d 60 spr_clear0.png spr_clear1.png \
	spr_clear2.png spr_clear3.png spr_clear4.png -o ../spr_clear_mixed_k12.webp
# An opaque box on a transparent background (contract K9): no frame has
# alpha, so img2webp writes no VP8X alpha flag, but frame 1 is cropped to
# the box and the canvas around it is transparent.
img2webp -lossy clear_box0.png clear_box1.png -o ../spr_clear_opaque_lossy.webp
img2webp -lossless clear_box0.png clear_box1.png -o ../spr_clear_opaque_lossless.webp

gif2webp -quiet -lossy -q 60 anim.gif -o ../gif_lossy.webp
gif2webp -quiet ticker.gif -o ../gif_ticker.webp

(cd "$here" && go run ./craft "$tmp")

cd "$tmp"
for f in \
	craft_alph_unknown_vp8 craft_alph_vp8l craft_anim_flag_off \
	craft_anmf_dims_mismatch craft_frame_exceeds_canvas craft_no_anim_chunk \
	craft_offset_exceeds_canvas craft_truncated craft_unknown_in_anmf \
	craft_vp8l_alpha_hint_off craft_vp8l_alpha_hint_off_sub \
	craft_vp8l_garbage_frame1 craft_vp8l_garbage_frame2 \
	craft_vp8x_alpha_flag_off craft_zero_frames \
	gif_lossy gif_ticker \
	mux_bg_then_fa mux_blend_over_opaque mux_blend_translucent \
	mux_durations_loop_bg mux_findblendrange mux_keyframe_chain \
	mux_keyframe_dispose mux_keyframe_full mux_odd_offsets mux_wide_lossy \
	mux_wide_lossy_full \
	seq_lossless_exact seq_minsize_dur \
	spr_clear_lossy spr_clear_mixed_k12 \
	spr_clear_opaque_lossless spr_clear_opaque_lossy; do
	cp "$f.webp" "$out/$f.webp"
done
