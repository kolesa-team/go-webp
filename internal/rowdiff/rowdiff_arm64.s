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

// NEON kernel of Lossy. Algorithm adapted from libwebp (BSD-3-Clause):
// src/mux/anim_encode.c (PixelsAreSimilar, ComparePixelsLossy), with
// lossyGo's results for every input.
//
// Sixteen pixels at a time, in planes (LD4). A pixel differs when its
// alphas differ, or when m*a > limit, with m the largest of its three
// channel differences and a the alpha of c: |p-c|*a <= limit holds for
// each channel exactly when it holds for the largest. m*a is at most
// 255*255 and fits the 16-bit product of UMULL, and limit, at most that
// (the caller clamps it), is compared with it unsigned (CMHI).
//
// UABD is emitted with WORD (the Go assembler does not know it); the
// encodings were checked against clang.

// UABD Vd.16B, Vn.16B, Vm.16B: Vd.B[i] = |Vn.B[i] - Vm.B[i]|.
#define UABD_16B(d, n, m) WORD $(0x6E207400 | ((m)<<16) | ((n)<<5) | (d))

// DIFF16 compares the 16 pixels of p at R7 with those of c at R8, with
// V30 = limit (halfwords), into R9: pixel i of the block at bits 4i to
// 4i+3, all four set when it differs, so that R9 = 0 when all 16 pixels
// are similar. Clobbers V0-V7 and V16-V22.
#define DIFF16 \
	VLD4    (R7), [V0.B16, V1.B16, V2.B16, V3.B16] \
	VLD4    (R8), [V4.B16, V5.B16, V6.B16, V7.B16] \
	UABD_16B(16, 0, 4) \
	UABD_16B(17, 1, 5) \
	UABD_16B(18, 2, 6) \
	VUMAX   V17.B16, V16.B16, V16.B16 \
	VUMAX   V18.B16, V16.B16, V16.B16 \
	VUMULL  V16.B8, V7.B8, V20.H8 \
	VUMULL2 V16.B16, V7.B16, V21.H8 \
	VCMHI   V30.H8, V20.H8, V20.H8 \
	VCMHI   V30.H8, V21.H8, V21.H8 \
	VUZP1   V21.B16, V20.B16, V20.B16 \
	VCMEQ   V3.B16, V7.B16, V22.B16 \
	VORN    V22.B16, V20.B16, V20.B16 \
	VSHRN   $4, V20.H8, V20.B8 \
	VMOV    V20.D[0], R9

// func lossyNEON(p, c *byte, n, limit int) (first, last int)
//
// Lossy on the n >= 16 pixels of p and c, 0 <= limit <= maxLimit. The
// first loop goes forward a block at a time; when fewer than 16 pixels
// are left, it compares the last 16 pixels of the row, whose first ones
// it has found similar already. If it finds a pixel that differs, the
// second loop goes back from the last block in the same way, down to a
// block at 0, and stops at a block that differs, which it reaches at the
// latest with the first pixel's.
//
// R0 p, R1 c, R2 4n (bytes), R5 the offset of the last block (4n-64), R6
// the offset of the block, R7 and R8 its addresses, R9 its mask, R11 the
// first pixel.
TEXT ·lossyNEON(SB), NOSPLIT, $0-48
	MOVD p+0(FP), R0
	MOVD c+8(FP), R1
	MOVD n+16(FP), R2
	MOVD limit+24(FP), R3
	VDUP R3, V30.H8
	LSL  $2, R2, R2
	SUB  $64, R2, R5
	MOVD $0, R6

fwd:
	CMP  R5, R6
	BHI  fwdtail
	ADD  R6, R0, R7
	ADD  R6, R1, R8
	DIFF16
	CBNZ R9, fwdhit
	ADD  $64, R6, R6
	B    fwd

fwdtail:
	CMP  R2, R6
	BEQ  none
	MOVD R5, R6
	ADD  R6, R0, R7
	ADD  R6, R1, R8
	DIFF16
	CBZ  R9, none

fwdhit:
	// The lowest set bit is 4i for the first pixel i of the block that
	// differs: the pixel's byte offset in the block.
	RBIT R9, R11
	CLZ  R11, R11
	ADD  R6, R11, R11
	LSR  $2, R11, R11
	MOVD R11, first+32(FP)
	MOVD R5, R6

bwd:
	ADD  R6, R0, R7
	ADD  R6, R1, R8
	DIFF16
	CBNZ R9, bwdhit
	CBZ  R6, bwdnone
	SUBS $64, R6, R6
	BHS  bwd
	MOVD $0, R6
	B    bwd

bwdhit:
	// The highest set bit is 4i+3 for the last pixel i of the block that
	// differs, so CLZ = 60-4i.
	CLZ  R9, R9
	ADD  $60, R6, R6
	SUB  R9, R6, R6
	LSR  $2, R6, R6
	MOVD R6, last+40(FP)
	RET

bwdnone:
	// Not reached: the pixel first differs.
	MOVD R11, last+40(FP)
	RET

none:
	MOVD $-1, R11
	MOVD R11, first+32(FP)
	MOVD R11, last+40(FP)
	RET
