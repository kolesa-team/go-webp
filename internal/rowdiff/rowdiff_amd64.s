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

//go:build amd64 && !purego

#include "textflag.h"

// SSE4.1 and AVX2 kernels of Lossy. Algorithm adapted from libwebp
// (BSD-3-Clause): src/mux/anim_encode.c (PixelsAreSimilar,
// ComparePixelsLossy), with lossyGo's results for every input.
//
// Four (SSE4.1) or eight (AVX2) pixels at a time. The byte differences
// |p-c| are widened to 16-bit lanes, a pixel's four lanes multiplied by
// the alpha a of c in its three color lanes and by 0xFFFF in its alpha
// lane, and limit subtracted with unsigned saturation; the pixel differs
// when one of its lanes stays above 0. A color lane holds |p-c|*a, at
// most 255*255, which exceeds limit (at most that: the caller clamps it)
// exactly when the channel is not similar. The alpha lane holds the low
// 16 bits of |p_a-c_a|*0xFFFF, 0 when the alphas are equal and 65536 -
// |p_a-c_a| >= 65281 > limit otherwise.
//
// The SSE4.1 kernel uses legacy SSE encodings only and the AVX2 one VEX
// encodings only; the AVX2 kernel ends with VZEROUPPER. TestAsmEncodings
// checks these rules on this file. There is no AVX-512 kernel: one added
// less than 1% to the whole encode over this AVX2 kernel (see topLevel in
// rowdiff_amd64.go).

// PSHUFB masks that put the alpha of c of pixels 0 and 1 of each 16-byte
// lane (rdLo), or of pixels 2 and 3 (rdHi), into the three color words
// of the pixel's four words, as PUNPCKLBW and PUNPCKHBW widen the
// pixels, and 0 into the alpha word. 32 bytes, the same in both lanes.
DATA rdLo<>+0(SB)/8, $0x8080800380038003
DATA rdLo<>+8(SB)/8, $0x8080800780078007
DATA rdLo<>+16(SB)/8, $0x8080800380038003
DATA rdLo<>+24(SB)/8, $0x8080800780078007
GLOBL rdLo<>(SB), RODATA|NOPTR, $32

DATA rdHi<>+0(SB)/8, $0x8080800B800B800B
DATA rdHi<>+8(SB)/8, $0x8080800F800F800F
DATA rdHi<>+16(SB)/8, $0x8080800B800B800B
DATA rdHi<>+24(SB)/8, $0x8080800F800F800F
GLOBL rdHi<>(SB), RODATA|NOPTR, $32

// 0xFFFF in the alpha word of each pixel.
DATA rdAlphaW<>+0(SB)/8, $0xFFFF000000000000
DATA rdAlphaW<>+8(SB)/8, $0xFFFF000000000000
DATA rdAlphaW<>+16(SB)/8, $0xFFFF000000000000
DATA rdAlphaW<>+24(SB)/8, $0xFFFF000000000000
GLOBL rdAlphaW<>(SB), RODATA|NOPTR, $32

// DIFF4_SSE compares the 4 pixels at offset off of p (SI) and c (DI),
// with X11 = rdAlphaW, X12 = rdHi, X13 = rdLo, X14 = limit (words) and
// X15 = 0, into X4 (pixels 0 and 1) and X2 (pixels 2 and 3): the lanes
// above 0 differ. X5 = X4 | X2. Clobbers X0, X1, X3.
#define DIFF4_SSE(off) \
	MOVOU     (SI)(off*1), X0 \
	MOVOU     (DI)(off*1), X1 \
	MOVO      X0, X2 \
	PMAXUB    X1, X2 \
	PMINUB    X1, X0 \
	PSUBB     X0, X2 \
	MOVO      X1, X3 \
	PSHUFB    X13, X3 \
	POR       X11, X3 \
	PSHUFB    X12, X1 \
	POR       X11, X1 \
	PMOVZXBW  X2, X4 \
	PUNPCKHBW X15, X2 \
	PMULLW    X3, X4 \
	PMULLW    X1, X2 \
	PSUBUSW   X14, X4 \
	PSUBUSW   X14, X2 \
	MOVO      X4, X5 \
	POR       X2, X5

// MASK4_SSE turns the lanes of DIFF4_SSE into AX: the four lanes of
// pixel i of the block at bits 4i to 4i+3, set when the lane is above
// limit.
#define MASK4_SSE \
	PCMPEQW  X15, X4 \
	PCMPEQW  X15, X2 \
	PACKSSWB X2, X4 \
	PMOVMSKB X4, AX \
	XORL     $0xFFFF, AX

// func lossySSE41(p, c *byte, n, limit int) (first, last int)
//
// Lossy on the n >= 4 pixels of p and c, 0 <= limit <= maxLimit. The
// first loop goes forward a block at a time; when fewer than 4 pixels are
// left, it compares the last 4 pixels of the row, whose first ones it has
// found similar already. If it finds a pixel that differs, the second
// loop goes back from the last block in the same way, down to a block at
// 0, and stops at a block that differs, which it reaches at the latest
// with the first pixel's.
//
// SI p, DI c, R8 the offset of the last block (4n-16), BX the offset of
// the block, R9 the first pixel.
TEXT ·lossySSE41(SB), NOSPLIT, $0-48
	MOVQ    p+0(FP), SI
	MOVQ    c+8(FP), DI
	MOVQ    n+16(FP), CX
	MOVQ    limit+24(FP), AX
	MOVQ    AX, X14
	PSHUFLW $0, X14, X14
	PSHUFD  $0, X14, X14
	PXOR    X15, X15
	MOVOU   rdLo<>(SB), X13
	MOVOU   rdHi<>(SB), X12
	MOVOU   rdAlphaW<>(SB), X11
	LEAQ    -16(CX*4), R8
	XORL    BX, BX

sse_fwd:
	CMPQ BX, R8
	JA   sse_fwdtail
	DIFF4_SSE(BX)
	PTEST X5, X5
	JNZ  sse_fwdhit
	ADDQ $16, BX
	JMP  sse_fwd

sse_fwdtail:
	LEAQ  16(R8), DX
	CMPQ  BX, DX
	JEQ   sse_none
	MOVQ  R8, BX
	DIFF4_SSE(BX)
	PTEST X5, X5
	JZ    sse_none

sse_fwdhit:
	// The lowest set bit is one of 4i to 4i+3 for the first pixel i of
	// the block that differs, at byte offset 4i in the block.
	MASK4_SSE
	BSFL AX, AX
	LEAQ (BX)(AX*1), R9
	SHRQ $2, R9
	MOVQ R9, first+32(FP)
	MOVQ R8, BX

sse_bwd:
	DIFF4_SSE(BX)
	PTEST X5, X5
	JNZ   sse_bwdhit
	TESTQ BX, BX
	JZ    sse_bwdnone
	SUBQ  $16, BX
	JCC   sse_bwd
	XORL  BX, BX
	JMP   sse_bwd

sse_bwdhit:
	// The highest set bit is one of 4i to 4i+3 for the last pixel i of
	// the block that differs.
	MASK4_SSE
	BSRL AX, AX
	LEAQ (BX)(AX*1), BX
	SHRQ $2, BX
	MOVQ BX, last+40(FP)
	RET

sse_bwdnone:
	// Not reached: the pixel first differs.
	MOVQ R9, last+40(FP)
	RET

sse_none:
	MOVQ $-1, first+32(FP)
	MOVQ $-1, last+40(FP)
	RET

// DIFF8_AVX2 is DIFF4_SSE for the 8 pixels at offset off, with Y11-Y15
// as X11-X15: Y4 holds pixels 0, 1, 4 and 5 and Y2 pixels 2, 3, 6 and 7
// (the in-lane order of VPUNPCKLBW and VPUNPCKHBW), Y5 = Y4 | Y2.
// Clobbers Y0, Y1, Y3.
#define DIFF8_AVX2(off) \
	VMOVDQU    (SI)(off*1), Y0 \
	VMOVDQU    (DI)(off*1), Y1 \
	VPMAXUB    Y1, Y0, Y2 \
	VPMINUB    Y1, Y0, Y0 \
	VPSUBB     Y0, Y2, Y2 \
	VPSHUFB    Y13, Y1, Y3 \
	VPOR       Y11, Y3, Y3 \
	VPSHUFB    Y12, Y1, Y1 \
	VPOR       Y11, Y1, Y1 \
	VPUNPCKLBW Y15, Y2, Y4 \
	VPUNPCKHBW Y15, Y2, Y2 \
	VPMULLW    Y3, Y4, Y4 \
	VPMULLW    Y1, Y2, Y2 \
	VPSUBUSW   Y14, Y4, Y4 \
	VPSUBUSW   Y14, Y2, Y2 \
	VPOR       Y4, Y2, Y5

// MASK8_AVX2 is MASK4_SSE for DIFF8_AVX2: VPACKSSWB packs each lane's
// pixels back in order.
#define MASK8_AVX2 \
	VPCMPEQW  Y15, Y4, Y4 \
	VPCMPEQW  Y15, Y2, Y2 \
	VPACKSSWB Y2, Y4, Y4 \
	VPMOVMSKB Y4, AX \
	NOTL      AX

// func lossyAVX2(p, c *byte, n, limit int) (first, last int)
//
// lossySSE41 with blocks of 8 pixels, for n >= 8. R8 is 4n-32.
TEXT ·lossyAVX2(SB), NOSPLIT, $0-48
	MOVQ         p+0(FP), SI
	MOVQ         c+8(FP), DI
	MOVQ         n+16(FP), CX
	MOVQ         limit+24(FP), AX
	VMOVQ        AX, X14
	VPBROADCASTW X14, Y14
	VPXOR        Y15, Y15, Y15
	VMOVDQU      rdLo<>(SB), Y13
	VMOVDQU      rdHi<>(SB), Y12
	VMOVDQU      rdAlphaW<>(SB), Y11
	LEAQ         -32(CX*4), R8
	XORL         BX, BX

avx2_fwd:
	CMPQ BX, R8
	JA   avx2_fwdtail
	DIFF8_AVX2(BX)
	VPTEST Y5, Y5
	JNZ  avx2_fwdhit
	ADDQ $32, BX
	JMP  avx2_fwd

avx2_fwdtail:
	LEAQ   32(R8), DX
	CMPQ   BX, DX
	JEQ    avx2_none
	MOVQ   R8, BX
	DIFF8_AVX2(BX)
	VPTEST Y5, Y5
	JZ     avx2_none

avx2_fwdhit:
	MASK8_AVX2
	BSFL AX, AX
	LEAQ (BX)(AX*1), R9
	SHRQ $2, R9
	MOVQ R9, first+32(FP)
	MOVQ R8, BX

avx2_bwd:
	DIFF8_AVX2(BX)
	VPTEST Y5, Y5
	JNZ    avx2_bwdhit
	TESTQ  BX, BX
	JZ     avx2_bwdnone
	SUBQ   $32, BX
	JCC    avx2_bwd
	XORL   BX, BX
	JMP    avx2_bwd

avx2_bwdhit:
	MASK8_AVX2
	BSRL AX, AX
	LEAQ (BX)(AX*1), BX
	SHRQ $2, BX
	MOVQ BX, last+40(FP)
	VZEROUPPER
	RET

avx2_bwdnone:
	// Not reached: the pixel first differs.
	MOVQ R9, last+40(FP)
	VZEROUPPER
	RET

avx2_none:
	MOVQ $-1, first+32(FP)
	MOVQ $-1, last+40(FP)
	VZEROUPPER
	RET
