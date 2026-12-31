// The MIT License (MIT)
//
// Copyright (c) 2019 Amangeldy Kadyl
//
// Permission is hereby granted, free of charge, to any person obtaining a copy of
// this software and associated documentation files (the "Software"), to deal in
// the Software without restriction, including without limitation the rights to
// use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
// the Software, and to permit persons to whom the Software is furnished to do so,
// subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
// FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
// COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER
// IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
// CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.

//go:build arm64 && !purego

#include "textflag.h"

// NEON kernel of blendRowNonPremult, the blending of an animation frame
// over its canvas. Algorithm adapted from libwebp (BSD-3-Clause):
// src/demux/anim_decode.c (BlendPixelRowNonPremult, BlendPixelNonPremult),
// bit-exact with blendRowNonPremultGo; blend.go explains the arithmetic
// (blendScale and blendDiv16), which TestBlendArithmetic checks over all of
// its inputs.
//
// Sixteen pixels at a time, in planes (LD4/ST4): with sa and da the source
// and destination alphas,
//
//	dfa = (da * (256-sa)) >> 8, ba = sa + dfa,
//	scale = 2^24 / ba (truncated, through float32: exact, see blendScale),
//	u = c_src*sa + c_dst*dfa (16 bits),
//	c = (u*(scale>>16) + ((u*(scale&0xffff)) >> 16)) >> 8 (= (u*scale) >> 24),
//
// and a source alpha of 255 keeps the source pixel, one of 0 the
// destination pixel. Blocks whose source alphas are all 255 or all 0 are
// copied or skipped without arithmetic, and so are the other blocks whose
// source alphas are each 0 or 255, as in animations converted from GIF.
// A byte is 0 or 255 when its eight bits are equal, so when, for each
// half w of the alpha plane, w^(w>>1) has none of the low seven bits of
// any byte set. The plane is then its own mask, and VBIT takes each pixel
// from the source (alpha 255) or the destination (alpha 0).
//
// Instructions the Go assembler does not know are emitted with WORD; each
// macro names the instruction, the encodings were checked against clang.

// ADDHN Vd.8B, Vn.8H, Vm.8H: Vd.B[i] = (Vn.H[i] + Vm.H[i]) >> 8, upper half cleared.
#define ADDHN_8B(d, n, m) WORD $(0x0E204000 | ((m)<<16) | ((n)<<5) | (d))
// ADDHN2 Vd.16B, Vn.8H, Vm.8H: as ADDHN into bytes 8 to 15.
#define ADDHN2_16B(d, n, m) WORD $(0x4E204000 | ((m)<<16) | ((n)<<5) | (d))

// BLEND_CHANNEL computes a channel of the blended pixels, from the source
// plane s and the destination plane d, into the register numbered out
// (V3 = sa, V9 = dfa, V20/V21 = the low/high 16 bits of scale for pixels
// 0-7, V22/V23 for pixels 8-15). Clobbers V11, V24-V27.
#define BLEND_CHANNEL(s, d, out) \
	VUMULL  s.B8, V3.B8, V24.H8 \
	VUMLAL  d.B8, V9.B8, V24.H8 \
	VUMULL2 s.B16, V3.B16, V25.H8 \
	VUMLAL2 d.B16, V9.B16, V25.H8 \
	VMUL    V21.H8, V24.H8, V26.H8 \
	VUMULL  V24.H4, V20.H4, V27.S4 \
	VUMULL2 V24.H8, V20.H8, V11.S4 \
	VUZP2   V11.H8, V27.H8, V27.H8 \
	ADDHN_8B(out, 26, 27) \
	VMUL    V23.H8, V25.H8, V26.H8 \
	VUMULL  V25.H4, V22.H4, V27.S4 \
	VUMULL2 V25.H8, V22.H8, V11.S4 \
	VUZP2   V11.H8, V27.H8, V27.H8 \
	ADDHN2_16B(out, 26, 27)

// BLEND16 blends the 16 source pixels in V0-V3 (planes R, G, B, A) over
// the destination pixels in V4-V7 into V12-V15, with V28 = 0, V29 = 255
// (bytes) and V31 = 2^24 (float32). Clobbers V8-V11, V16-V27. V8 =
// 256-sa (mod 256: 0 for sa = 0), V9 = dfa, V15 = ba, V16-V19 = scale,
// V20-V23 its halves; then V16 = (sa == 255), the pixels that take the
// source, and V17 = (sa == 0), those that keep the destination. Only the
// latter can have ba = 0: their division by 0 (to infinity, which the
// conversion saturates) is harmless, as their results are dropped.
#define BLEND16 \
	VNEG    V3.B16, V8.B16 \
	VUMULL  V7.B8, V8.B8, V10.H8 \
	VUMULL2 V7.B16, V8.B16, V11.H8 \
	VSHRN   $8, V10.H8, V9.B8 \
	VSHRN2  $8, V11.H8, V9.B16 \
	VADD    V3.B16, V9.B16, V15.B16 \
	VUXTL   V15.B8, V24.H8 \
	VUXTL2  V15.B16, V25.H8 \
	VUXTL   V24.H4, V16.S4 \
	VUXTL2  V24.H8, V17.S4 \
	VUXTL   V25.H4, V18.S4 \
	VUXTL2  V25.H8, V19.S4 \
	VUCVTF  V16.S4, V16.S4 \
	VUCVTF  V17.S4, V17.S4 \
	VUCVTF  V18.S4, V18.S4 \
	VUCVTF  V19.S4, V19.S4 \
	VFDIV   V16.S4, V31.S4, V16.S4 \
	VFDIV   V17.S4, V31.S4, V17.S4 \
	VFDIV   V18.S4, V31.S4, V18.S4 \
	VFDIV   V19.S4, V31.S4, V19.S4 \
	VFCVTZU V16.S4, V16.S4 \
	VFCVTZU V17.S4, V17.S4 \
	VFCVTZU V18.S4, V18.S4 \
	VFCVTZU V19.S4, V19.S4 \
	VUZP1   V17.H8, V16.H8, V20.H8 \
	VUZP2   V17.H8, V16.H8, V21.H8 \
	VUZP1   V19.H8, V18.H8, V22.H8 \
	VUZP2   V19.H8, V18.H8, V23.H8 \
	BLEND_CHANNEL(V0, V4, 12) \
	BLEND_CHANNEL(V1, V5, 13) \
	BLEND_CHANNEL(V2, V6, 14) \
	VCMEQ   V29.B16, V3.B16, V16.B16 \
	VCMEQ   V28.B16, V3.B16, V17.B16 \
	VBIT    V16.B16, V0.B16, V12.B16 \
	VBIT    V16.B16, V1.B16, V13.B16 \
	VBIT    V16.B16, V2.B16, V14.B16 \
	VBIT    V17.B16, V4.B16, V12.B16 \
	VBIT    V17.B16, V5.B16, V13.B16 \
	VBIT    V17.B16, V6.B16, V14.B16 \
	VBIT    V17.B16, V7.B16, V15.B16

// func blendRowNEON(dst, src *byte, n int)
//
// Blends the n >= 16 RGBA pixels of src over those of dst, into dst. A
// last block that is not whole is blended first, from the original
// pixels, into the stack, and stored over the end of the row once the
// whole blocks are done: each pixel's result depends only on its own
// source and destination, so the pixels the two cover twice get the same
// values. dst and src must not overlap.
//
// R0 dst, R1 src, R2 n, R3 whole blocks left, R4 the stashed block's
// destination (0 if none), R5 the stash.
TEXT ·blendRowNEON(SB), NOSPLIT, $64-24
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD n+16(FP), R2
	VEOR V28.B16, V28.B16, V28.B16
	VMOVI $255, V29.B16
	MOVW $0x4b800000, R6 // 2^24
	VDUP R6, V31.S4
	MOVD $stash-64(SP), R5
	MOVD $0, R4
	ANDS $15, R2, R3
	BEQ  whole
	SUB  $16, R2, R6
	LSL  $2, R6, R6
	ADD  R6, R1, R7
	ADD  R6, R0, R4
	VLD4 (R7), [V0.B16, V1.B16, V2.B16, V3.B16]
	VLD4 (R4), [V4.B16, V5.B16, V6.B16, V7.B16]
	BLEND16
	VST4 [V12.B16, V13.B16, V14.B16, V15.B16], (R5)

whole:
	LSR $4, R2, R3

loop:
	VLD4    (R1), [V0.B16, V1.B16, V2.B16, V3.B16]
	VMOV    V3.D[0], R7
	VMOV    V3.D[1], R8
	AND     R7, R8, R9
	CMN     $1, R9
	BEQ     opaque
	ORR     R7, R8, R9
	CBZ     R9, next
	VLD4    (R0), [V4.B16, V5.B16, V6.B16, V7.B16]
	EOR     R7>>1, R7, R9
	EOR     R8>>1, R8, R10
	ORR     R9, R10, R9
	TST     $0x7f7f7f7f7f7f7f7f, R9
	BNE     blend
	VBIT    V3.B16, V0.B16, V4.B16
	VBIT    V3.B16, V1.B16, V5.B16
	VBIT    V3.B16, V2.B16, V6.B16
	VORR    V3.B16, V7.B16, V7.B16
	VST4    [V4.B16, V5.B16, V6.B16, V7.B16], (R0)
	B       next

blend:
	BLEND16
	VST4    [V12.B16, V13.B16, V14.B16, V15.B16], (R0)
	B       next

opaque:
	VST4 [V0.B16, V1.B16, V2.B16, V3.B16], (R0)

next:
	ADD  $64, R0, R0
	ADD  $64, R1, R1
	SUBS $1, R3, R3
	BNE  loop

	CBZ  R4, done
	VLD1 (R5), [V0.B16, V1.B16, V2.B16, V3.B16]
	VST1 [V0.B16, V1.B16, V2.B16, V3.B16], (R4)

done:
	RET
