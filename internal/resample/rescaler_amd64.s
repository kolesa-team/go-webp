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

// SSE4.1, AVX2 and AVX-512 row kernels of the rescaler. Algorithm adapted
// from libwebp (BSD-3-Clause): src/dsp/rescaler.c (the plain C kernels,
// which these reproduce bit for bit), src/dsp/rescaler_sse2.c (the export
// kernels, the 4-channel shrink) and src/dsp/alpha_processing_sse2.c
// (MultARGBRow_SSE2). The SSE4.1 kernels use legacy encodings only, the
// AVX2 ones VEX encodings only and the AVX-512 one (at the end) EVEX and
// VEX encodings, the last two ending with VZEROUPPER.
//
// Shrinking, every destination pixel x of a row is computed from the
// column table (see initCols): its span of cnt source pixels, of which B is
// the last, and na, the weight of B that belongs to pixel x+1:
//
//	sum   = carry + (sum of the span)
//	fr    = B * na                       (32-bit, wrapping)
//	frow  = sum*xSub - fr; acc += frow   (32-bit, wrapping)
//	carry = (fr*fx + 2^31) >> 32         (MULT_FIX, 64-bit product)
//
// carry is 0 for the first pixel of a row and only depends on the previous
// pixel's fr, so the pixels are independent of each other once the spans
// are summed.

// rnd31<> holds 2^31 in four 64-bit lanes (the MULT_FIX rounder).
DATA rnd31<>+0x00(SB)/8, $0x80000000
DATA rnd31<>+0x08(SB)/8, $0x80000000
DATA rnd31<>+0x10(SB)/8, $0x80000000
DATA rnd31<>+0x18(SB)/8, $0x80000000
GLOBL rnd31<>(SB), RODATA|NOPTR, $32

// c255<> holds 255 in eight 32-bit lanes (clip8).
DATA c255<>+0x00(SB)/8, $0x000000ff000000ff
DATA c255<>+0x08(SB)/8, $0x000000ff000000ff
DATA c255<>+0x10(SB)/8, $0x000000ff000000ff
DATA c255<>+0x18(SB)/8, $0x000000ff000000ff
GLOBL c255<>(SB), RODATA|NOPTR, $32

// rot1<> are the VPERMD indices rotating eight words up by one lane.
DATA rot1<>+0x00(SB)/8, $0x0000000000000007
DATA rot1<>+0x08(SB)/8, $0x0000000200000001
DATA rot1<>+0x10(SB)/8, $0x0000000400000003
DATA rot1<>+0x18(SB)/8, $0x0000000600000005
GLOBL rot1<>(SB), RODATA|NOPTR, $32

// shr4Mask<> + 16*h keeps the first h pixels (4h bytes) of 16.
DATA shr4Mask<>+0x00(SB)/8, $0
DATA shr4Mask<>+0x08(SB)/8, $0
DATA shr4Mask<>+0x10(SB)/8, $0x00000000ffffffff
DATA shr4Mask<>+0x18(SB)/8, $0
DATA shr4Mask<>+0x20(SB)/8, $0xffffffffffffffff
DATA shr4Mask<>+0x28(SB)/8, $0
DATA shr4Mask<>+0x30(SB)/8, $0xffffffffffffffff
DATA shr4Mask<>+0x38(SB)/8, $0x00000000ffffffff
GLOBL shr4Mask<>(SB), RODATA|NOPTR, $64

// shr1Mask<> + 16*h keeps the first h bytes of 16.
DATA shr1Mask<>+0x00(SB)/8, $0
DATA shr1Mask<>+0x08(SB)/8, $0
DATA shr1Mask<>+0x10(SB)/8, $0x00000000000000ff
DATA shr1Mask<>+0x18(SB)/8, $0
DATA shr1Mask<>+0x20(SB)/8, $0x000000000000ffff
DATA shr1Mask<>+0x28(SB)/8, $0
DATA shr1Mask<>+0x30(SB)/8, $0x0000000000ffffff
DATA shr1Mask<>+0x38(SB)/8, $0
DATA shr1Mask<>+0x40(SB)/8, $0x00000000ffffffff
DATA shr1Mask<>+0x48(SB)/8, $0
DATA shr1Mask<>+0x50(SB)/8, $0x000000ffffffffff
DATA shr1Mask<>+0x58(SB)/8, $0
DATA shr1Mask<>+0x60(SB)/8, $0x0000ffffffffffff
DATA shr1Mask<>+0x68(SB)/8, $0
DATA shr1Mask<>+0x70(SB)/8, $0x00ffffffffffffff
DATA shr1Mask<>+0x78(SB)/8, $0
DATA shr1Mask<>+0x80(SB)/8, $0xffffffffffffffff
DATA shr1Mask<>+0x88(SB)/8, $0
DATA shr1Mask<>+0x90(SB)/8, $0xffffffffffffffff
DATA shr1Mask<>+0x98(SB)/8, $0x00000000000000ff
DATA shr1Mask<>+0xa0(SB)/8, $0xffffffffffffffff
DATA shr1Mask<>+0xa8(SB)/8, $0x000000000000ffff
DATA shr1Mask<>+0xb0(SB)/8, $0xffffffffffffffff
DATA shr1Mask<>+0xb8(SB)/8, $0x0000000000ffffff
DATA shr1Mask<>+0xc0(SB)/8, $0xffffffffffffffff
DATA shr1Mask<>+0xc8(SB)/8, $0x00000000ffffffff
DATA shr1Mask<>+0xd0(SB)/8, $0xffffffffffffffff
DATA shr1Mask<>+0xd8(SB)/8, $0x000000ffffffffff
DATA shr1Mask<>+0xe0(SB)/8, $0xffffffffffffffff
DATA shr1Mask<>+0xe8(SB)/8, $0x0000ffffffffffff
DATA shr1Mask<>+0xf0(SB)/8, $0xffffffffffffffff
DATA shr1Mask<>+0xf8(SB)/8, $0x00ffffffffffffff
GLOBL shr1Mask<>(SB), RODATA|NOPTR, $256

// MULTFIX_SSE(x, k, t) sets t to MULT_FIX(x, k) = (x*k + 2^31) >> 32 per
// 32-bit lane, leaving x shifted right by 32 bits per 64-bit lane. X14
// holds rnd31<>.
#define MULTFIX_SSE(x, k, t) \
	MOVO    x, t      \
	PMULULQ k, t      \
	PSRLQ   $32, x    \
	PMULULQ k, x      \
	PADDQ   X14, t    \
	PADDQ   X14, x    \
	PSRLQ   $32, t    \
	PBLENDW $0xcc, x, t

// MULTFIX_AVX(x, k, t, u) is MULTFIX_SSE in VEX form (x preserved, u
// scratch), with Y14 holding rnd31<>; x, k, t, u are all X or all Y
// registers.
#define MULTFIX_AVX(x, k, t, u) \
	VPMULUDQ k, x, t     \
	VPSRLQ   $32, x, u   \
	VPMULUDQ k, u, u     \
	VPADDQ   Y14, t, t   \
	VPADDQ   Y14, u, u   \
	VPSRLQ   $32, t, t   \
	VPBLENDD $0xaa, u, t, t

// func shrinkRow4SSE41(frow, acc *uint32, src *byte, cols *uint32, n int, xSub, fx uint32)
//
// WebPRescalerImportRowShrink_C for 4 channels, one destination pixel (4
// lanes, one per channel) per iteration, like RescalerImportRowShrink_SSE2
// but driven by the column table and exact for any na. The span is summed
// in 16-bit lanes (exact for cnt <= 511): first a masked 16-byte load for
// its cnt&3 leading pixels, then cnt>>2 full 16-byte chunks. Lane i<4
// collects channel i of the even pixels of a chunk, lane 4+i of the odd
// ones.
//
// DI frow, DX acc (nil: no accumulation), SI src, BX cols, CX pixels left,
// R10 shr4Mask, R8 cnt then chunks, R9 na, R11 cnt&3, R12 mask offset.
// X0 carry, X1/X2 source bytes, X3 16-bit sums, X4 B, X5 sum then frow,
// X6 fr, X7 acc, X8 carry out, X12 xSub, X13 fx, X14 rnd31, X15 zero.
TEXT ·shrinkRow4SSE41(SB), NOSPLIT, $0-48
	MOVQ   frow+0(FP), DI
	MOVQ   acc+8(FP), DX
	MOVQ   src+16(FP), SI
	MOVQ   cols+24(FP), BX
	MOVQ   n+32(FP), CX
	TESTQ  CX, CX
	JZ     s4done
	MOVL   xSub+40(FP), AX
	MOVQ   AX, X12
	PSHUFD $0, X12, X12
	MOVL   fx+44(FP), AX
	MOVQ   AX, X13
	PSHUFD $0, X13, X13
	MOVOU  rnd31<>(SB), X14
	PXOR   X15, X15
	PXOR   X0, X0
	LEAQ   shr4Mask<>(SB), R10

s4loop:
	MOVL  (BX), R8
	MOVL  4(BX), R9
	ADDQ  $8, BX
	MOVQ  R8, R11
	ANDQ  $3, R11
	SHRQ  $2, R8
	MOVQ  R11, R12
	SHLQ  $4, R12

	// Leading cnt&3 pixels: masked 16-byte load.
	MOVOU     (SI), X1
	MOVOU     (R10)(R12*1), X2
	PAND      X2, X1
	PMOVZXBW  X1, X3
	PUNPCKHBW X15, X1
	PADDW     X1, X3
	LEAQ      (SI)(R11*4), SI
	TESTQ     R8, R8
	JZ        s4last

s4chunk:
	MOVOU     (SI), X1
	PMOVZXBW  X1, X2
	PUNPCKHBW X15, X1
	PADDW     X2, X3
	PADDW     X1, X3
	ADDQ      $16, SI
	DECQ      R8
	JNZ       s4chunk

s4last:
	// B: the last pixel of the span, widened to 4 words.
	PMOVZXBD  -4(SI), X4
	PMOVZXWD  X3, X5
	PUNPCKHWL X15, X3
	PADDL     X3, X5
	PADDL     X0, X5
	MOVQ      R9, X6
	PSHUFD    $0, X6, X6
	PMULLD    X4, X6
	PMULLD    X12, X5
	PSUBL     X6, X5
	MOVOU     X5, (DI)
	ADDQ      $16, DI
	TESTQ     DX, DX
	JZ        s4carry
	MOVOU     (DX), X7
	PADDL     X5, X7
	MOVOU     X7, (DX)
	ADDQ      $16, DX

s4carry:
	MULTFIX_SSE(X6, X13, X0)
	DECQ CX
	JNZ  s4loop

s4done:
	RET

// func shrinkRow1SSE41(frow, acc *uint32, src *byte, cols *uint32, n int, xSub, fx uint32)
//
// WebPRescalerImportRowShrink_C for 1 channel and spans of any length, one
// destination pixel per iteration: the span is summed with PSADBW, first a
// masked 16-byte load for its cnt&15 leading bytes, then cnt>>4 full
// 16-byte chunks (64-bit sums, exact for any cnt). The rest is the scalar
// math above.
//
// DI frow, DX acc (nil: no accumulation), SI src, BX cols, CX pixels left,
// R10 shr1Mask, AX cnt then chunks, R11 na, R8 cnt&15 then sum and frow,
// R9 mask offset then B and fr, R12 xSub, R13 carry.
// X1 sums, X2 source bytes and mask, X15 zero.
TEXT ·shrinkRow1SSE41(SB), NOSPLIT, $0-48
	MOVQ  frow+0(FP), DI
	MOVQ  acc+8(FP), DX
	MOVQ  src+16(FP), SI
	MOVQ  cols+24(FP), BX
	MOVQ  n+32(FP), CX
	TESTQ CX, CX
	JZ    s1done
	MOVL  xSub+40(FP), R12
	XORL  R13, R13
	LEAQ  shr1Mask<>(SB), R10
	PXOR  X15, X15

s1loop:
	MOVL  (BX), AX
	MOVL  4(BX), R11
	ADDQ  $8, BX
	MOVQ  AX, R8
	ANDQ  $15, R8
	SHRQ  $4, AX
	MOVQ  R8, R9
	SHLQ  $4, R9
	MOVOU (SI), X1
	MOVOU (R10)(R9*1), X2
	PAND  X2, X1
	PSADBW X15, X1
	ADDQ  R8, SI
	TESTQ AX, AX
	JZ    s1last

s1chunk:
	MOVOU  (SI), X2
	PSADBW X15, X2
	PADDQ  X2, X1
	ADDQ   $16, SI
	DECQ   AX
	JNZ    s1chunk

s1last:
	PSHUFD  $0x4e, X1, X2
	PADDQ   X2, X1
	MOVQ    X1, R8
	ADDL    R13, R8
	MOVBLZX -1(SI), R9
	IMULL   R11, R9
	IMULL   R12, R8
	SUBL    R9, R8
	MOVL    R8, (DI)
	ADDQ    $4, DI
	TESTQ   DX, DX
	JZ      s1carry
	ADDL    R8, (DX)
	ADDQ    $4, DX

s1carry:
	// carry = (fr*fx + 2^31) >> 32; fr and fx are below 2^32, so the
	// sum fits 64 bits and the low half of the signed product is exact.
	MOVL  R9, R13
	MOVL  fx+44(FP), R8
	IMULQ R8, R13
	MOVL  $0x80000000, R8
	ADDQ  R8, R13
	SHRQ  $32, R13
	DECQ  CX
	JNZ   s1loop

s1done:
	RET

// The 1-channel record kernels: 8 destination pixels per record (see
// buildShrink1PRecords and buildShrink1SRecords in rescaler_amd64.go).
// PSHUFB gathers each span from its 16-byte window, right-aligned in a
// zeroed 8- or 16-byte block, so that PSADBW sums it and its last pixel
// (B) sits in the top byte of the block. The math is then done for 4
// (SSE4.1) or 8 (AVX2) pixels at once; the carry of pixel j is MULT_FIX of
// pixel j-1's fr, so the carries computed for a group are shifted up by
// one lane, the previous group's last one entering lane 0.
//
// Registers of both: DI frow, DX acc (nil: no accumulation), SI src, BX
// records, CX records left, AX/R8/R9/R10 window offsets. X0-X3 windows,
// then X0 sums and frow, X4 B, X5 scratch, X6 fr, X7 carries out, X8
// scratch, X9 carries in, X10 acc, X11 previous carries out, X12 xSub,
// X13 fx, X14 rnd31, X15 zero (Y for AVX2, where Y10 holds rot1 and Y11
// the previous carries out rotated).

// SH1_TAIL_SSE completes a group of 4 pixels from the sums (X0), B (X4)
// and the record's na at na(BX); skip is a fresh label.
#define SH1_TAIL_SSE(na, skip) \
	MOVOU   na(BX), X6         \
	PMULLD  X4, X6             \
	MOVO    X6, X5             \
	MULTFIX_SSE(X5, X13, X7)   \
	MOVO    X7, X9             \
	PALIGNR $12, X11, X9       \
	MOVO    X7, X11            \
	PADDL   X9, X0             \
	PMULLD  X12, X0            \
	PSUBL   X6, X0             \
	MOVOU   X0, (DI)           \
	ADDQ    $16, DI            \
	TESTQ   DX, DX             \
	JZ      skip               \
	MOVOU   (DX), X10          \
	PADDL   X0, X10            \
	MOVOU   X10, (DX)          \
	ADDQ    $16, DX            \
skip:

// SH1_SETUP_SSE sets the constants of a record kernel up from AX (xSub)
// and R8 (fx).
#define SH1_SETUP_SSE \
	MOVQ   AX, X12          \
	PSHUFD $0, X12, X12     \
	MOVQ   R8, X13          \
	PSHUFD $0, X13, X13     \
	MOVOU  rnd31<>(SB), X14 \
	PXOR   X15, X15         \
	PXOR   X11, X11

// SH1P_GROUP_SSE does a group of 4 pixels of a P record: the PSHUFB
// indices of its pairs at ia/ib, their window offsets at oa/ob.
#define SH1P_GROUP_SSE(ia, oa, ib, ob, na, skip) \
	MOVL   oa(BX), AX           \
	MOVL   ob(BX), R8           \
	MOVOU  (SI)(AX*1), X0       \
	MOVOU  (SI)(R8*1), X1       \
	MOVOU  ia(BX), X2           \
	PSHUFB X2, X0               \
	MOVOU  ib(BX), X3           \
	PSHUFB X3, X1               \
	MOVO   X0, X4               \
	PSRLQ  $56, X4              \
	MOVO   X1, X5               \
	PSRLQ  $56, X5              \
	SHUFPS $0x88, X5, X4        \
	PSADBW X15, X0              \
	PSADBW X15, X1              \
	SHUFPS $0x88, X1, X0        \
	SH1_TAIL_SSE(na, skip)

// func shrink1PSSE41(frow, acc *uint32, src *byte, rec *byte, blocks int, xSub, fx uint32)
TEXT ·shrink1PSSE41(SB), NOSPLIT, $0-48
	MOVQ frow+0(FP), DI
	MOVQ acc+8(FP), DX
	MOVQ src+16(FP), SI
	MOVQ rec+24(FP), BX
	MOVQ blocks+32(FP), CX
	MOVL xSub+40(FP), AX
	MOVL fx+44(FP), R8
	SH1_SETUP_SSE
	TESTQ CX, CX
	JZ    p1done

p1loop:
	SH1P_GROUP_SSE(0, 96, 32, 104, 64, p1skip0)
	SH1P_GROUP_SSE(16, 100, 48, 108, 80, p1skip1)
	ADDQ $128, BX
	DECQ CX
	JNZ  p1loop

p1done:
	RET

// SH1S_GROUP_SSE does a group of 4 pixels of an S record: the PSHUFB
// indices of pixel j at i<j>, its window offset at o<j>.
#define SH1S_GROUP_SSE(i0, i1, i2, i3, o0, o1, o2, o3, na, skip) \
	MOVL       o0(BX), AX     \
	MOVL       o1(BX), R8     \
	MOVL       o2(BX), R9     \
	MOVL       o3(BX), R10    \
	MOVOU      (SI)(AX*1), X0 \
	MOVOU      i0(BX), X4     \
	PSHUFB     X4, X0         \
	MOVOU      (SI)(R8*1), X1 \
	MOVOU      i1(BX), X4     \
	PSHUFB     X4, X1         \
	MOVOU      (SI)(R9*1), X2 \
	MOVOU      i2(BX), X4     \
	PSHUFB     X4, X2         \
	MOVOU      (SI)(R10*1), X3 \
	MOVOU      i3(BX), X4     \
	PSHUFB     X4, X3         \
	MOVO       X0, X4         \
	PUNPCKHLQ  X1, X4         \
	MOVO       X2, X5         \
	PUNPCKHLQ  X3, X5         \
	PUNPCKHQDQ X5, X4         \
	PSRLL      $24, X4        \
	PSADBW     X15, X0        \
	PSADBW     X15, X1        \
	PSADBW     X15, X2        \
	PSADBW     X15, X3        \
	SHUFPS     $0x88, X1, X0  \
	SHUFPS     $0x88, X3, X2  \
	MOVO       X0, X5         \
	SHUFPS     $0x88, X2, X0  \
	SHUFPS     $0xdd, X2, X5  \
	PADDL      X5, X0         \
	SH1_TAIL_SSE(na, skip)

// func shrink1SSSE41(frow, acc *uint32, src *byte, rec *byte, blocks int, xSub, fx uint32)
TEXT ·shrink1SSSE41(SB), NOSPLIT, $0-48
	MOVQ frow+0(FP), DI
	MOVQ acc+8(FP), DX
	MOVQ src+16(FP), SI
	MOVQ rec+24(FP), BX
	MOVQ blocks+32(FP), CX
	MOVL xSub+40(FP), AX
	MOVL fx+44(FP), R8
	SH1_SETUP_SSE
	TESTQ CX, CX
	JZ    q1done

q1loop:
	SH1S_GROUP_SSE(0, 32, 64, 96, 160, 164, 168, 172, 128, q1skip0)
	SH1S_GROUP_SSE(16, 48, 80, 112, 176, 180, 184, 188, 144, q1skip1)
	ADDQ $192, BX
	DECQ CX
	JNZ  q1loop

q1done:
	RET

// SH1_SETUP_AVX sets the constants of an AVX2 record kernel up from AX
// (xSub) and R8 (fx).
#define SH1_SETUP_AVX \
	VMOVQ        AX, X12          \
	VPBROADCASTD X12, Y12         \
	VMOVQ        R8, X13          \
	VPBROADCASTD X13, Y13         \
	VMOVDQU      rnd31<>(SB), Y14 \
	VMOVDQU      rot1<>(SB), Y10  \
	VPXOR        Y15, Y15, Y15    \
	VPXOR        Y11, Y11, Y11

// SH1_TAIL_AVX completes a block of 8 pixels from the sums (Y0), B (Y4)
// and the record's na at na(BX); skip is a fresh label.
#define SH1_TAIL_AVX(na, skip) \
	VPMULLD  na(BX), Y4, Y6       \
	MULTFIX_AVX(Y6, Y13, Y7, Y8)  \
	VPERMD   Y7, Y10, Y9          \
	VPBLENDD $0x01, Y11, Y9, Y7   \
	VMOVDQA  Y9, Y11              \
	VPADDD   Y7, Y0, Y0           \
	VPMULLD  Y12, Y0, Y0          \
	VPSUBD   Y6, Y0, Y0           \
	VMOVDQU  Y0, (DI)             \
	ADDQ     $32, DI              \
	TESTQ    DX, DX               \
	JZ       skip                 \
	VPADDD   (DX), Y0, Y0         \
	VMOVDQU  Y0, (DX)             \
	ADDQ     $32, DX              \
skip:

// func shrink1PAVX2(frow, acc *uint32, src *byte, rec *byte, blocks int, xSub, fx uint32)
//
// Y0 holds the A windows of both groups (one per 128-bit lane), Y1 the B
// windows, so that each lane does what SH1P_GROUP_SSE does.
TEXT ·shrink1PAVX2(SB), NOSPLIT, $0-48
	MOVQ frow+0(FP), DI
	MOVQ acc+8(FP), DX
	MOVQ src+16(FP), SI
	MOVQ rec+24(FP), BX
	MOVQ blocks+32(FP), CX
	MOVL xSub+40(FP), AX
	MOVL fx+44(FP), R8
	SH1_SETUP_AVX
	TESTQ CX, CX
	JZ    p2done

p2loop:
	MOVL        96(BX), AX
	MOVL        100(BX), R8
	MOVL        104(BX), R9
	MOVL        108(BX), R10
	VMOVDQU     (SI)(AX*1), X0
	VINSERTI128 $1, (SI)(R8*1), Y0, Y0
	VMOVDQU     (SI)(R9*1), X1
	VINSERTI128 $1, (SI)(R10*1), Y1, Y1
	VPSHUFB     (BX), Y0, Y0
	VPSHUFB     32(BX), Y1, Y1
	VPSRLQ      $56, Y0, Y4
	VPSRLQ      $56, Y1, Y5
	VSHUFPS     $0x88, Y5, Y4, Y4
	VPSADBW     Y15, Y0, Y0
	VPSADBW     Y15, Y1, Y1
	VSHUFPS     $0x88, Y1, Y0, Y0
	SH1_TAIL_AVX(64, p2skip)
	ADDQ        $128, BX
	DECQ        CX
	JNZ         p2loop

p2done:
	VZEROUPPER
	RET

// SH1S_LOAD_AVX loads the windows of pixels j and j+4 of an S record into
// the two lanes of y and gathers their spans (indices at i(BX)).
#define SH1S_LOAD_AVX(oj, oj4, i, x, y) \
	MOVL        oj(BX), AX              \
	MOVL        oj4(BX), R8             \
	VMOVDQU     (SI)(AX*1), x           \
	VINSERTI128 $1, (SI)(R8*1), y, y    \
	VPSHUFB     i(BX), y, y

// func shrink1SAVX2(frow, acc *uint32, src *byte, rec *byte, blocks int, xSub, fx uint32)
//
// Yk holds the windows of pixels k and k+4 (k < 4), so that lane 0 does
// pixels 0-3 and lane 1 pixels 4-7 like SH1S_GROUP_SSE.
TEXT ·shrink1SAVX2(SB), NOSPLIT, $0-48
	MOVQ frow+0(FP), DI
	MOVQ acc+8(FP), DX
	MOVQ src+16(FP), SI
	MOVQ rec+24(FP), BX
	MOVQ blocks+32(FP), CX
	MOVL xSub+40(FP), AX
	MOVL fx+44(FP), R8
	SH1_SETUP_AVX
	TESTQ CX, CX
	JZ    q2done

q2loop:
	SH1S_LOAD_AVX(160, 176, 0, X0, Y0)
	SH1S_LOAD_AVX(164, 180, 32, X1, Y1)
	SH1S_LOAD_AVX(168, 184, 64, X2, Y2)
	SH1S_LOAD_AVX(172, 188, 96, X3, Y3)
	VPUNPCKHDQ  Y1, Y0, Y4
	VPUNPCKHDQ  Y3, Y2, Y5
	VPUNPCKHQDQ Y5, Y4, Y4
	VPSRLD      $24, Y4, Y4
	VPSADBW     Y15, Y0, Y0
	VPSADBW     Y15, Y1, Y1
	VPSADBW     Y15, Y2, Y2
	VPSADBW     Y15, Y3, Y3
	VSHUFPS     $0x88, Y1, Y0, Y0
	VSHUFPS     $0x88, Y3, Y2, Y2
	VSHUFPS     $0xdd, Y2, Y0, Y5
	VSHUFPS     $0x88, Y2, Y0, Y0
	VPADDD      Y5, Y0, Y0
	SH1_TAIL_AVX(128, q2skip)
	ADDQ        $192, BX
	DECQ        CX
	JNZ         q2loop

q2done:
	VZEROUPPER
	RET

// The windowed 4-channel AVX2 kernels: spans of at most 8 (W8) or 16
// (W16) pixels, two destination pixels per iteration. A span is read as
// one (W8) or two (W16) 32-byte windows from its start; VPSHUFB with the
// indices at tr4m<> + 64*cnt transposes each 128-bit lane (4 pixels) to
// channel-major order and zeroes the pixels past the span, then
// VPMADDUBSW by ones adds pixel pairs per channel (16-bit). The two
// pixels of a pair are reduced together: VPERM2I128 gathers their low and
// their high lanes, VPADDW adds them (at most 8 pixels per word) and
// VPMADDWD by ones the last pairs, leaving each pixel's four channel sums
// in its own lane. The math of both pixels then runs in one ymm register
// (words 0-3 pixel x, 4-7 pixel x+1); the carries in are the previous
// pair's second carry out and this pair's first one.

// ones8<> and ones16<> hold 1 in every byte and every 16-bit lane.
DATA ones8<>+0x00(SB)/8, $0x0101010101010101
DATA ones8<>+0x08(SB)/8, $0x0101010101010101
DATA ones8<>+0x10(SB)/8, $0x0101010101010101
DATA ones8<>+0x18(SB)/8, $0x0101010101010101
GLOBL ones8<>(SB), RODATA|NOPTR, $32

DATA ones16<>+0x00(SB)/8, $0x0001000100010001
DATA ones16<>+0x08(SB)/8, $0x0001000100010001
DATA ones16<>+0x10(SB)/8, $0x0001000100010001
DATA ones16<>+0x18(SB)/8, $0x0001000100010001
GLOBL ones16<>(SB), RODATA|NOPTR, $32

// naIdx<> are the VPERMD indices broadcasting words 1 and 3 (the na of a
// pair of column table entries) to the two lanes.
DATA naIdx<>+0x00(SB)/8, $0x0000000100000001
DATA naIdx<>+0x08(SB)/8, $0x0000000100000001
DATA naIdx<>+0x10(SB)/8, $0x0000000300000003
DATA naIdx<>+0x18(SB)/8, $0x0000000300000003
GLOBL naIdx<>(SB), RODATA|NOPTR, $32

// tr4m<> + 64*n: the VPSHUFB indices of the two windows of a span of n
// pixels (generated: byte j of lane l of window w selects byte
// 4*(j%4) + j/4 of the lane if pixel 8w + 4l + j%4 is below n, else 0x80).
DATA tr4m<>+0x000(SB)/8, $0x8080808080808080
DATA tr4m<>+0x008(SB)/8, $0x8080808080808080
DATA tr4m<>+0x010(SB)/8, $0x8080808080808080
DATA tr4m<>+0x018(SB)/8, $0x8080808080808080
DATA tr4m<>+0x020(SB)/8, $0x8080808080808080
DATA tr4m<>+0x028(SB)/8, $0x8080808080808080
DATA tr4m<>+0x030(SB)/8, $0x8080808080808080
DATA tr4m<>+0x038(SB)/8, $0x8080808080808080
DATA tr4m<>+0x040(SB)/8, $0x8080800180808000
DATA tr4m<>+0x048(SB)/8, $0x8080800380808002
DATA tr4m<>+0x050(SB)/8, $0x8080808080808080
DATA tr4m<>+0x058(SB)/8, $0x8080808080808080
DATA tr4m<>+0x060(SB)/8, $0x8080808080808080
DATA tr4m<>+0x068(SB)/8, $0x8080808080808080
DATA tr4m<>+0x070(SB)/8, $0x8080808080808080
DATA tr4m<>+0x078(SB)/8, $0x8080808080808080
DATA tr4m<>+0x080(SB)/8, $0x8080050180800400
DATA tr4m<>+0x088(SB)/8, $0x8080070380800602
DATA tr4m<>+0x090(SB)/8, $0x8080808080808080
DATA tr4m<>+0x098(SB)/8, $0x8080808080808080
DATA tr4m<>+0x0a0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x0a8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x0b0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x0b8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x0c0(SB)/8, $0x8009050180080400
DATA tr4m<>+0x0c8(SB)/8, $0x800b0703800a0602
DATA tr4m<>+0x0d0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x0d8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x0e0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x0e8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x0f0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x0f8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x100(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x108(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x110(SB)/8, $0x8080808080808080
DATA tr4m<>+0x118(SB)/8, $0x8080808080808080
DATA tr4m<>+0x120(SB)/8, $0x8080808080808080
DATA tr4m<>+0x128(SB)/8, $0x8080808080808080
DATA tr4m<>+0x130(SB)/8, $0x8080808080808080
DATA tr4m<>+0x138(SB)/8, $0x8080808080808080
DATA tr4m<>+0x140(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x148(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x150(SB)/8, $0x8080800180808000
DATA tr4m<>+0x158(SB)/8, $0x8080800380808002
DATA tr4m<>+0x160(SB)/8, $0x8080808080808080
DATA tr4m<>+0x168(SB)/8, $0x8080808080808080
DATA tr4m<>+0x170(SB)/8, $0x8080808080808080
DATA tr4m<>+0x178(SB)/8, $0x8080808080808080
DATA tr4m<>+0x180(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x188(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x190(SB)/8, $0x8080050180800400
DATA tr4m<>+0x198(SB)/8, $0x8080070380800602
DATA tr4m<>+0x1a0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x1a8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x1b0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x1b8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x1c0(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x1c8(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x1d0(SB)/8, $0x8009050180080400
DATA tr4m<>+0x1d8(SB)/8, $0x800b0703800a0602
DATA tr4m<>+0x1e0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x1e8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x1f0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x1f8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x200(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x208(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x210(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x218(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x220(SB)/8, $0x8080808080808080
DATA tr4m<>+0x228(SB)/8, $0x8080808080808080
DATA tr4m<>+0x230(SB)/8, $0x8080808080808080
DATA tr4m<>+0x238(SB)/8, $0x8080808080808080
DATA tr4m<>+0x240(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x248(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x250(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x258(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x260(SB)/8, $0x8080800180808000
DATA tr4m<>+0x268(SB)/8, $0x8080800380808002
DATA tr4m<>+0x270(SB)/8, $0x8080808080808080
DATA tr4m<>+0x278(SB)/8, $0x8080808080808080
DATA tr4m<>+0x280(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x288(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x290(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x298(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x2a0(SB)/8, $0x8080050180800400
DATA tr4m<>+0x2a8(SB)/8, $0x8080070380800602
DATA tr4m<>+0x2b0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x2b8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x2c0(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x2c8(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x2d0(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x2d8(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x2e0(SB)/8, $0x8009050180080400
DATA tr4m<>+0x2e8(SB)/8, $0x800b0703800a0602
DATA tr4m<>+0x2f0(SB)/8, $0x8080808080808080
DATA tr4m<>+0x2f8(SB)/8, $0x8080808080808080
DATA tr4m<>+0x300(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x308(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x310(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x318(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x320(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x328(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x330(SB)/8, $0x8080808080808080
DATA tr4m<>+0x338(SB)/8, $0x8080808080808080
DATA tr4m<>+0x340(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x348(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x350(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x358(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x360(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x368(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x370(SB)/8, $0x8080800180808000
DATA tr4m<>+0x378(SB)/8, $0x8080800380808002
DATA tr4m<>+0x380(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x388(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x390(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x398(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x3a0(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x3a8(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x3b0(SB)/8, $0x8080050180800400
DATA tr4m<>+0x3b8(SB)/8, $0x8080070380800602
DATA tr4m<>+0x3c0(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x3c8(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x3d0(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x3d8(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x3e0(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x3e8(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x3f0(SB)/8, $0x8009050180080400
DATA tr4m<>+0x3f8(SB)/8, $0x800b0703800a0602
DATA tr4m<>+0x400(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x408(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x410(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x418(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x420(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x428(SB)/8, $0x0f0b07030e0a0602
DATA tr4m<>+0x430(SB)/8, $0x0d0905010c080400
DATA tr4m<>+0x438(SB)/8, $0x0f0b07030e0a0602
GLOBL tr4m<>(SB), RODATA|NOPTR, $1088

// SH4W_SUM8(N, Ya) sums the span of N (<= 8) pixels at SI into the
// channel pair sums (16-bit) of Ya.
#define SH4W_SUM8(N, Ya) \
	MOVQ       N, R10                 \
	SHLQ       $6, R10                \
	VMOVDQU    (SI), Ya               \
	VPSHUFB    (R11)(R10*1), Ya, Ya   \
	VPMADDUBSW Y11, Ya, Ya

// SH4W_SUM16(N, Ya, Yb) is SH4W_SUM8 for N <= 16 pixels.
#define SH4W_SUM16(N, Ya, Yb) \
	MOVQ       N, R10                 \
	SHLQ       $6, R10                \
	VMOVDQU    (SI), Ya               \
	VPSHUFB    (R11)(R10*1), Ya, Ya   \
	VMOVDQU    32(SI), Yb             \
	VPSHUFB    32(R11)(R10*1), Yb, Yb \
	VPMADDUBSW Y11, Ya, Ya            \
	VPMADDUBSW Y11, Yb, Yb            \
	VPADDW     Yb, Ya, Ya

// SH4W_SETUP sets the constants up from AX (xSub) and R8 (fx).
#define SH4W_SETUP \
	VMOVQ        AX, X12          \
	VPBROADCASTD X12, Y12         \
	VMOVQ        R8, X13          \
	VPBROADCASTD X13, Y13         \
	VMOVDQU      rnd31<>(SB), Y14 \
	VMOVDQU      naIdx<>(SB), Y9  \
	VMOVDQU      ones16<>(SB), Y10 \
	VMOVDQU      ones8<>(SB), Y11 \
	LEAQ         tr4m<>(SB), R11  \
	VPXOR        Y15, Y15, Y15

// SH4W_PAIR completes a pair from the channel pair sums (Y0, Y2), the
// last pixels (X4, X5) and na (Y6); skip is a fresh label.
#define SH4W_PAIR(skip) \
	VPERM2I128  $0x20, Y2, Y0, Y1  \
	VPERM2I128  $0x31, Y2, Y0, Y3  \
	VPADDW      Y3, Y1, Y0         \
	VPMADDWD    Y10, Y0, Y0        \
	VINSERTI128 $1, X5, Y4, Y4     \
	VPMULLD     Y6, Y4, Y6         \
	MULTFIX_AVX(Y6, Y13, Y7, Y8)   \
	VPERM2I128  $0x21, Y7, Y15, Y8 \
	VMOVDQA     Y7, Y15            \
	VPADDD      Y8, Y0, Y0         \
	VPMULLD     Y12, Y0, Y0        \
	VPSUBD      Y6, Y0, Y0         \
	VMOVDQU     Y0, (DI)           \
	ADDQ        $32, DI            \
	TESTQ       DX, DX             \
	JZ          skip               \
	VPADDD      (DX), Y0, Y0       \
	VMOVDQU     Y0, (DX)           \
	ADDQ        $32, DX            \
skip:

// func shrink4W8AVX2(frow, acc *uint32, src *byte, cols *uint32, pairs int, xSub, fx uint32)
//
// DI frow, DX acc (nil: no accumulation), SI src, BX cols, CX pairs left,
// R8/R9 the two counts, R10 index offset, R11 tr4m. Y0-Y8 work registers,
// Y9 naIdx, Y10 ones16, Y11 ones8, Y12 xSub, Y13 fx, Y14 rnd31, Y15
// previous carries out.
TEXT ·shrink4W8AVX2(SB), NOSPLIT, $0-48
	MOVQ  frow+0(FP), DI
	MOVQ  acc+8(FP), DX
	MOVQ  src+16(FP), SI
	MOVQ  cols+24(FP), BX
	MOVQ  pairs+32(FP), CX
	MOVL  xSub+40(FP), AX
	MOVL  fx+44(FP), R8
	SH4W_SETUP
	TESTQ CX, CX
	JZ    w8done

w8loop:
	MOVL      0(BX), R8
	MOVL      8(BX), R9
	VMOVDQU   (BX), X6
	VPERMD    Y6, Y9, Y6
	ADDQ      $16, BX
	SH4W_SUM8(R8, Y0)
	LEAQ      (SI)(R8*4), SI
	VPMOVZXBD -4(SI), X4
	SH4W_SUM8(R9, Y2)
	LEAQ      (SI)(R9*4), SI
	VPMOVZXBD -4(SI), X5
	SH4W_PAIR(w8skip)
	DECQ      CX
	JNZ       w8loop

w8done:
	VZEROUPPER
	RET

// func shrink4W16AVX2(frow, acc *uint32, src *byte, cols *uint32, pairs int, xSub, fx uint32)
//
// shrink4W8AVX2 with two windows per span.
TEXT ·shrink4W16AVX2(SB), NOSPLIT, $0-48
	MOVQ  frow+0(FP), DI
	MOVQ  acc+8(FP), DX
	MOVQ  src+16(FP), SI
	MOVQ  cols+24(FP), BX
	MOVQ  pairs+32(FP), CX
	MOVL  xSub+40(FP), AX
	MOVL  fx+44(FP), R8
	SH4W_SETUP
	TESTQ CX, CX
	JZ    w16done

w16loop:
	MOVL      0(BX), R8
	MOVL      8(BX), R9
	VMOVDQU   (BX), X6
	VPERMD    Y6, Y9, Y6
	ADDQ      $16, BX
	SH4W_SUM16(R8, Y0, Y1)
	LEAQ      (SI)(R8*4), SI
	VPMOVZXBD -4(SI), X4
	SH4W_SUM16(R9, Y2, Y3)
	LEAQ      (SI)(R9*4), SI
	VPMOVZXBD -4(SI), X5
	SH4W_PAIR(w16skip)
	DECQ      CX
	JNZ       w16loop

w16done:
	VZEROUPPER
	RET

// The 1-channel expansion kernels: WebPRescalerImportRowExpand_C for 1
// channel and a source at least 16 pixels wide, 8 destination pixels per
// record (see buildExpand1Records):
//
//	frow = right*xAdd + (left - right)*w; acc += frow   (32-bit, wrapping)
//
// PSHUFB gathers the left pixels of the record's 16-byte source window
// into 32-bit lanes, and the right ones with the indices plus one (inc1).
//
// DI frow, DX acc (nil: no accumulation), SI src, BX records, CX records
// left, AX window offset. X0 window, X1 indices, X2 left then frow, X3
// right, X4 weights, X5 acc, X11 inc1, X12 xAdd (Y for AVX2).

// inc1<> holds 1 in the low byte of every 32-bit lane.
DATA inc1<>+0x00(SB)/8, $0x0000000100000001
DATA inc1<>+0x08(SB)/8, $0x0000000100000001
DATA inc1<>+0x10(SB)/8, $0x0000000100000001
DATA inc1<>+0x18(SB)/8, $0x0000000100000001
GLOBL inc1<>(SB), RODATA|NOPTR, $32

// EX1_GROUP_SSE does the 4 pixels of a record whose indices are at i(BX)
// and weights at w(BX); skip is a fresh label.
#define EX1_GROUP_SSE(i, w, skip) \
	MOVOU  i(BX), X1   \
	MOVO   X0, X2      \
	PSHUFB X1, X2      \
	PADDB  X11, X1     \
	MOVO   X0, X3      \
	PSHUFB X1, X3      \
	PSUBL  X3, X2      \
	MOVOU  w(BX), X4   \
	PMULLD X4, X2      \
	PMULLD X12, X3     \
	PADDL  X3, X2      \
	MOVOU  X2, (DI)    \
	ADDQ   $16, DI     \
	TESTQ  DX, DX      \
	JZ     skip        \
	MOVOU  (DX), X5    \
	PADDL  X2, X5      \
	MOVOU  X5, (DX)    \
	ADDQ   $16, DX     \
skip:

// func expand1SSE41(frow, acc *uint32, src *byte, rec *byte, blocks int, xAdd uint32)
TEXT ·expand1SSE41(SB), NOSPLIT, $0-44
	MOVQ   frow+0(FP), DI
	MOVQ   acc+8(FP), DX
	MOVQ   src+16(FP), SI
	MOVQ   rec+24(FP), BX
	MOVQ   blocks+32(FP), CX
	MOVL   xAdd+40(FP), AX
	MOVQ   AX, X12
	PSHUFD $0, X12, X12
	MOVOU  inc1<>(SB), X11
	TESTQ  CX, CX
	JZ     x1done

x1loop:
	MOVL  64(BX), AX
	MOVOU (SI)(AX*1), X0
	EX1_GROUP_SSE(0, 32, x1skip0)
	EX1_GROUP_SSE(16, 48, x1skip1)
	ADDQ  $96, BX
	DECQ  CX
	JNZ   x1loop

x1done:
	RET

// func expand1AVX2(frow, acc *uint32, src *byte, rec *byte, blocks int, xAdd uint32)
//
// The window is broadcast to both 128-bit lanes, so that VPSHUFB serves
// pixels 0-3 in lane 0 and 4-7 in lane 1.
TEXT ·expand1AVX2(SB), NOSPLIT, $0-44
	MOVQ         frow+0(FP), DI
	MOVQ         acc+8(FP), DX
	MOVQ         src+16(FP), SI
	MOVQ         rec+24(FP), BX
	MOVQ         blocks+32(FP), CX
	MOVL         xAdd+40(FP), AX
	VMOVQ        AX, X12
	VPBROADCASTD X12, Y12
	VMOVDQU      inc1<>(SB), Y11
	TESTQ        CX, CX
	JZ           x2done

x2loop:
	MOVL           64(BX), AX
	VBROADCASTI128 (SI)(AX*1), Y0
	VMOVDQU        (BX), Y1
	VPSHUFB        Y1, Y0, Y2
	VPADDB         Y11, Y1, Y1
	VPSHUFB        Y1, Y0, Y3
	VPSUBD         Y3, Y2, Y2
	VPMULLD        32(BX), Y2, Y2
	VPMULLD        Y12, Y3, Y3
	VPADDD         Y3, Y2, Y2
	VMOVDQU        Y2, (DI)
	ADDQ           $32, DI
	TESTQ          DX, DX
	JZ             x2next
	VPADDD         (DX), Y2, Y2
	VMOVDQU        Y2, (DX)
	ADDQ           $32, DX

x2next:
	ADDQ $96, BX
	DECQ CX
	JNZ  x2loop

x2done:
	VZEROUPPER
	RET

// func expandRow4SSE41(frow, acc *uint32, src *byte, cols *uint32, n int, xAdd uint32)
//
// WebPRescalerImportRowExpand_C for 4 channels and a source at least two
// pixels wide, one destination pixel per iteration:
//
//	frow = right*xAdd + (left - right)*w; acc += frow   (32-bit, wrapping)
//
// where left/right are the 8 bytes at source pixel cols[2x] and w is
// cols[2x+1].
//
// DI frow, DX acc (nil: no accumulation), SI src, BX cols, CX pixels left,
// R8 left pixel, R9 w. X0 left then the result, X1 right, X2 w, X3 acc,
// X12 xAdd.
TEXT ·expandRow4SSE41(SB), NOSPLIT, $0-44
	MOVQ   frow+0(FP), DI
	MOVQ   acc+8(FP), DX
	MOVQ   src+16(FP), SI
	MOVQ   cols+24(FP), BX
	MOVQ   n+32(FP), CX
	TESTQ  CX, CX
	JZ     e4done
	MOVL   xAdd+40(FP), AX
	MOVQ   AX, X12
	PSHUFD $0, X12, X12

e4loop:
	MOVL     (BX), R8
	MOVL     4(BX), R9
	ADDQ     $8, BX
	PMOVZXBD (SI)(R8*4), X0
	PMOVZXBD 4(SI)(R8*4), X1
	PSUBL    X1, X0
	MOVQ     R9, X2
	PSHUFD   $0, X2, X2
	PMULLD   X2, X0
	PMULLD   X12, X1
	PADDL    X1, X0
	MOVOU    X0, (DI)
	ADDQ     $16, DI
	TESTQ    DX, DX
	JZ       e4next
	MOVOU    (DX), X3
	PADDL    X0, X3
	MOVOU    X3, (DX)
	ADDQ     $16, DX

e4next:
	DECQ CX
	JNZ  e4loop

e4done:
	RET

// Export kernels: 8 values per iteration, n > 0 and a multiple of 8, like
// libwebp's RescalerExportRowExpand/Shrink_SSE2. MULT_FIX(v, scale) =
// (v*scale + 2^31) >> 32 is two PMULUDQ (even and odd lanes); clip8 of the
// unsigned result is PMINUD with 255 before the saturating packs (libwebp
// packs signed, which differs for results of 2^31 and more).

// EXP_STORE_SSE stores clip8 of X0 and X1 (8 words) at DI and advances DI.
// X15 holds c255<>.
#define EXP_STORE_SSE \
	PMINUD   X15, X0 \
	PMINUD   X15, X1 \
	PACKUSDW X1, X0  \
	PACKUSWB X0, X0  \
	MOVQ     X0, (DI) \
	ADDQ     $8, DI

// EXP_STORE_AVX stores clip8 of Y0 (8 words) at DI and advances DI. Y15
// holds c255<>.
#define EXP_STORE_AVX \
	VPMINUD      Y15, Y0, Y0 \
	VEXTRACTI128 $1, Y0, X1  \
	VPACKUSDW    X1, X0, X0  \
	VPACKUSWB    X0, X0, X0  \
	VMOVQ        X0, (DI)    \
	ADDQ         $8, DI

// func exportShrinkSSE41(dst *byte, irow, frow *uint32, n int, yscale, fxy uint32)
//
// WebPRescalerExportRowShrink_C with yscale != 0:
//
//	fr = (frow*yscale) >> 32; dst = clip8(MULT_FIX(irow - fr, fxy)); irow = fr
//
// DI dst, SI irow, BX frow, CX values left. X0-X3 values, X4-X7 products,
// X12 yscale, X13 fxy, X14 rnd31, X15 c255.
TEXT ·exportShrinkSSE41(SB), NOSPLIT, $0-40
	MOVQ   dst+0(FP), DI
	MOVQ   irow+8(FP), SI
	MOVQ   frow+16(FP), BX
	MOVQ   n+24(FP), CX
	MOVL   yscale+32(FP), AX
	MOVQ   AX, X12
	PSHUFD $0, X12, X12
	MOVL   fxy+36(FP), AX
	MOVQ   AX, X13
	PSHUFD $0, X13, X13
	MOVOU  rnd31<>(SB), X14
	MOVOU  c255<>(SB), X15

exsloop:
	// fr = (frow*yscale) >> 32 per lane, in X4 and X5.
	MOVOU   (BX), X0
	MOVOU   16(BX), X1
	MOVO    X0, X4
	PMULULQ X12, X4
	PSRLQ   $32, X0
	PMULULQ X12, X0
	PSRLQ   $32, X4
	PBLENDW $0xcc, X0, X4
	MOVO    X1, X5
	PMULULQ X12, X5
	PSRLQ   $32, X1
	PMULULQ X12, X1
	PSRLQ   $32, X5
	PBLENDW $0xcc, X1, X5
	MOVOU   (SI), X2
	MOVOU   16(SI), X3
	MOVOU   X4, (SI)
	MOVOU   X5, 16(SI)
	PSUBL   X4, X2
	PSUBL   X5, X3
	MULTFIX_SSE(X2, X13, X0)
	MULTFIX_SSE(X3, X13, X1)
	EXP_STORE_SSE
	ADDQ    $32, SI
	ADDQ    $32, BX
	SUBQ    $8, CX
	JNZ     exsloop
	RET

// func exportShrinkAVX2(dst *byte, irow, frow *uint32, n int, yscale, fxy uint32)
TEXT ·exportShrinkAVX2(SB), NOSPLIT, $0-40
	MOVQ         dst+0(FP), DI
	MOVQ         irow+8(FP), SI
	MOVQ         frow+16(FP), BX
	MOVQ         n+24(FP), CX
	MOVL         yscale+32(FP), AX
	VMOVQ        AX, X12
	VPBROADCASTD X12, Y12
	MOVL         fxy+36(FP), AX
	VMOVQ        AX, X13
	VPBROADCASTD X13, Y13
	VMOVDQU      rnd31<>(SB), Y14
	VMOVDQU      c255<>(SB), Y15

exs2loop:
	VMOVDQU  (BX), Y2
	VPMULUDQ Y12, Y2, Y4
	VPSRLQ   $32, Y2, Y5
	VPMULUDQ Y12, Y5, Y5
	VPSRLQ   $32, Y4, Y4
	VPBLENDD $0xaa, Y5, Y4, Y4
	VMOVDQU  (SI), Y3
	VMOVDQU  Y4, (SI)
	VPSUBD   Y4, Y3, Y3
	MULTFIX_AVX(Y3, Y13, Y0, Y5)
	EXP_STORE_AVX
	ADDQ     $32, SI
	ADDQ     $32, BX
	SUBQ     $8, CX
	JNZ      exs2loop
	VZEROUPPER
	RET

// func exportShrinkZeroSSE41(dst *byte, irow *uint32, n int, fxy uint32)
//
// WebPRescalerExportRowShrink_C with yscale == 0:
// dst = clip8(MULT_FIX(irow, fxy)); irow = 0.
TEXT ·exportShrinkZeroSSE41(SB), NOSPLIT, $0-28
	MOVQ   dst+0(FP), DI
	MOVQ   irow+8(FP), SI
	MOVQ   n+16(FP), CX
	MOVL   fxy+24(FP), AX
	MOVQ   AX, X13
	PSHUFD $0, X13, X13
	MOVOU  rnd31<>(SB), X14
	MOVOU  c255<>(SB), X15
	PXOR   X8, X8

exzloop:
	MOVOU (SI), X2
	MOVOU 16(SI), X3
	MOVOU X8, (SI)
	MOVOU X8, 16(SI)
	MULTFIX_SSE(X2, X13, X0)
	MULTFIX_SSE(X3, X13, X1)
	EXP_STORE_SSE
	ADDQ  $32, SI
	SUBQ  $8, CX
	JNZ   exzloop
	RET

// func exportShrinkZeroAVX2(dst *byte, irow *uint32, n int, fxy uint32)
TEXT ·exportShrinkZeroAVX2(SB), NOSPLIT, $0-28
	MOVQ         dst+0(FP), DI
	MOVQ         irow+8(FP), SI
	MOVQ         n+16(FP), CX
	MOVL         fxy+24(FP), AX
	VMOVQ        AX, X13
	VPBROADCASTD X13, Y13
	VMOVDQU      rnd31<>(SB), Y14
	VMOVDQU      c255<>(SB), Y15
	VPXOR        Y8, Y8, Y8

exz2loop:
	VMOVDQU (SI), Y3
	VMOVDQU Y8, (SI)
	MULTFIX_AVX(Y3, Y13, Y0, Y5)
	EXP_STORE_AVX
	ADDQ    $32, SI
	SUBQ    $8, CX
	JNZ     exz2loop
	VZEROUPPER
	RET

// func exportExpandSSE41(dst *byte, frow *uint32, n int, fy uint32)
//
// WebPRescalerExportRowExpand_C with y_accum == 0:
// dst = clip8(MULT_FIX(frow, fy)).
TEXT ·exportExpandSSE41(SB), NOSPLIT, $0-28
	MOVQ   dst+0(FP), DI
	MOVQ   frow+8(FP), BX
	MOVQ   n+16(FP), CX
	MOVL   fy+24(FP), AX
	MOVQ   AX, X13
	PSHUFD $0, X13, X13
	MOVOU  rnd31<>(SB), X14
	MOVOU  c255<>(SB), X15

exeloop:
	MOVOU (BX), X2
	MOVOU 16(BX), X3
	MULTFIX_SSE(X2, X13, X0)
	MULTFIX_SSE(X3, X13, X1)
	EXP_STORE_SSE
	ADDQ  $32, BX
	SUBQ  $8, CX
	JNZ   exeloop
	RET

// func exportExpandAVX2(dst *byte, frow *uint32, n int, fy uint32)
TEXT ·exportExpandAVX2(SB), NOSPLIT, $0-28
	MOVQ         dst+0(FP), DI
	MOVQ         frow+8(FP), BX
	MOVQ         n+16(FP), CX
	MOVL         fy+24(FP), AX
	VMOVQ        AX, X13
	VPBROADCASTD X13, Y13
	VMOVDQU      rnd31<>(SB), Y14
	VMOVDQU      c255<>(SB), Y15

exe2loop:
	VMOVDQU (BX), Y3
	MULTFIX_AVX(Y3, Y13, Y0, Y5)
	EXP_STORE_AVX
	ADDQ    $32, BX
	SUBQ    $8, CX
	JNZ     exe2loop
	VZEROUPPER
	RET

// EXM_MIX_SSE(f, g, t, u) sets t to (a*f + b*g + 2^31) >> 32 per lane
// (X11 a, X12 b), clobbering f, g and u.
#define EXM_MIX_SSE(f, g, t, u) \
	MOVO    f, t       \
	PMULULQ X11, t     \
	MOVO    g, u       \
	PMULULQ X12, u     \
	PADDQ   u, t       \
	PSRLQ   $32, f     \
	PMULULQ X11, f     \
	PSRLQ   $32, g     \
	PMULULQ X12, g     \
	PADDQ   g, f       \
	PADDQ   X14, t     \
	PADDQ   X14, f     \
	PSRLQ   $32, t     \
	PBLENDW $0xcc, f, t

// func exportExpandMixSSE41(dst *byte, frow, irow *uint32, n int, a, b, fy uint32)
//
// WebPRescalerExportRowExpand_C with y_accum != 0:
//
//	j = (a*frow + b*irow + 2^31) >> 32; dst = clip8(MULT_FIX(j, fy))
//
// a + b == 2^32, so the 64-bit sum cannot overflow.
// DI dst, BX frow, SI irow, CX values left. X0-X7 values and products,
// X11 a, X12 b, X13 fy, X14 rnd31, X15 c255.
TEXT ·exportExpandMixSSE41(SB), NOSPLIT, $0-44
	MOVQ   dst+0(FP), DI
	MOVQ   frow+8(FP), BX
	MOVQ   irow+16(FP), SI
	MOVQ   n+24(FP), CX
	MOVL   a+32(FP), AX
	MOVQ   AX, X11
	PSHUFD $0, X11, X11
	MOVL   b+36(FP), AX
	MOVQ   AX, X12
	PSHUFD $0, X12, X12
	MOVL   fy+40(FP), AX
	MOVQ   AX, X13
	PSHUFD $0, X13, X13
	MOVOU  rnd31<>(SB), X14
	MOVOU  c255<>(SB), X15

exmloop:
	MOVOU (BX), X0
	MOVOU (SI), X1
	MOVOU 16(BX), X2
	MOVOU 16(SI), X3
	EXM_MIX_SSE(X0, X1, X4, X5)
	EXM_MIX_SSE(X2, X3, X6, X7)
	MULTFIX_SSE(X4, X13, X0)
	MULTFIX_SSE(X6, X13, X1)
	EXP_STORE_SSE
	ADDQ  $32, BX
	ADDQ  $32, SI
	SUBQ  $8, CX
	JNZ   exmloop
	RET

// func exportExpandMixAVX2(dst *byte, frow, irow *uint32, n int, a, b, fy uint32)
TEXT ·exportExpandMixAVX2(SB), NOSPLIT, $0-44
	MOVQ         dst+0(FP), DI
	MOVQ         frow+8(FP), BX
	MOVQ         irow+16(FP), SI
	MOVQ         n+24(FP), CX
	MOVL         a+32(FP), AX
	VMOVQ        AX, X11
	VPBROADCASTD X11, Y11
	MOVL         b+36(FP), AX
	VMOVQ        AX, X12
	VPBROADCASTD X12, Y12
	MOVL         fy+40(FP), AX
	VMOVQ        AX, X13
	VPBROADCASTD X13, Y13
	VMOVDQU      rnd31<>(SB), Y14
	VMOVDQU      c255<>(SB), Y15

exm2loop:
	VMOVDQU  (BX), Y2
	VMOVDQU  (SI), Y3
	VPMULUDQ Y11, Y2, Y4
	VPMULUDQ Y12, Y3, Y5
	VPADDQ   Y5, Y4, Y4
	VPSRLQ   $32, Y2, Y2
	VPSRLQ   $32, Y3, Y3
	VPMULUDQ Y11, Y2, Y2
	VPMULUDQ Y12, Y3, Y3
	VPADDQ   Y3, Y2, Y2
	VPADDQ   Y14, Y4, Y4
	VPADDQ   Y14, Y2, Y2
	VPSRLQ   $32, Y4, Y4
	VPBLENDD $0xaa, Y2, Y4, Y4
	MULTFIX_AVX(Y4, Y13, Y0, Y5)
	EXP_STORE_AVX
	ADDQ     $32, BX
	ADDQ     $32, SI
	SUBQ     $8, CX
	JNZ      exm2loop
	VZEROUPPER
	RET

// Premultiply kernels: WebPMultARGBRow(..., inverse=0), like libwebp's
// MultARGBRow_SSE2. For every channel value x of a pixel with alpha a,
// libwebp's C code computes (x * (a * KINV_255) + 2^23) >> 24 (and leaves
// a = 255 pixels alone, zeroes a = 0 ones); for all 8-bit x and a that
// equals
//
//	(u * 0x0101) >> 16, u = x*a + 128
//
// (checked exhaustively by TestPremultiplyExhaustive). Alpha itself is
// multiplied by 255, which the same formula maps back to a. u fits 16 bits.

// pmAlpha<> are PSHUFB indices broadcasting each pixel's alpha to its
// color bytes (zero in its alpha byte), twice; pmOne<> has 0xff in the
// alpha bytes, twice.
DATA pmAlpha<>+0x00(SB)/8, $0x8007070780030303
DATA pmAlpha<>+0x08(SB)/8, $0x800f0f0f800b0b0b
DATA pmAlpha<>+0x10(SB)/8, $0x8007070780030303
DATA pmAlpha<>+0x18(SB)/8, $0x800f0f0f800b0b0b
GLOBL pmAlpha<>(SB), RODATA|NOPTR, $32

DATA pmOne<>+0x00(SB)/8, $0xff000000ff000000
DATA pmOne<>+0x08(SB)/8, $0xff000000ff000000
DATA pmOne<>+0x10(SB)/8, $0xff000000ff000000
DATA pmOne<>+0x18(SB)/8, $0xff000000ff000000
GLOBL pmOne<>(SB), RODATA|NOPTR, $32

// w128<> holds 128 and w0101<> 0x0101 in sixteen 16-bit lanes.
DATA w128<>+0x00(SB)/8, $0x0080008000800080
DATA w128<>+0x08(SB)/8, $0x0080008000800080
DATA w128<>+0x10(SB)/8, $0x0080008000800080
DATA w128<>+0x18(SB)/8, $0x0080008000800080
GLOBL w128<>(SB), RODATA|NOPTR, $32

DATA w0101<>+0x00(SB)/8, $0x0101010101010101
DATA w0101<>+0x08(SB)/8, $0x0101010101010101
DATA w0101<>+0x10(SB)/8, $0x0101010101010101
DATA w0101<>+0x18(SB)/8, $0x0101010101010101
GLOBL w0101<>(SB), RODATA|NOPTR, $32

// func premultiplySSE41(row *byte, n int)
//
// Four pixels per iteration, n > 0 and a multiple of 16.
// DI row, CX bytes left. X0/X2 pixels, X1/X3 multipliers, X8 pmAlpha,
// X9 pmOne, X10 w128, X11 w0101, X15 zero.
TEXT ·premultiplySSE41(SB), NOSPLIT, $0-16
	MOVQ  row+0(FP), DI
	MOVQ  n+8(FP), CX
	MOVOU pmAlpha<>(SB), X8
	MOVOU pmOne<>(SB), X9
	MOVOU w128<>(SB), X10
	MOVOU w0101<>(SB), X11
	PXOR  X15, X15

pm1loop:
	MOVOU     (DI), X0
	MOVO      X0, X1
	PSHUFB    X8, X1
	POR       X9, X1
	PMOVZXBW  X0, X2
	PUNPCKHBW X15, X0
	PMOVZXBW  X1, X3
	PUNPCKHBW X15, X1
	PMULLW    X3, X2
	PMULLW    X1, X0
	PADDW     X10, X2
	PADDW     X10, X0
	PMULHUW   X11, X2
	PMULHUW   X11, X0
	PACKUSWB  X0, X2
	MOVOU     X2, (DI)
	ADDQ      $16, DI
	SUBQ      $16, CX
	JNZ       pm1loop
	RET

// func premultiplyAVX2(row *byte, n int)
//
// Eight pixels per iteration (the unpack and pack instructions work within
// 128-bit lanes, so the order is kept), then four if n is an odd multiple
// of 16.
TEXT ·premultiplyAVX2(SB), NOSPLIT, $0-16
	MOVQ    row+0(FP), DI
	MOVQ    n+8(FP), CX
	VMOVDQU pmAlpha<>(SB), Y8
	VMOVDQU pmOne<>(SB), Y9
	VMOVDQU w128<>(SB), Y10
	VMOVDQU w0101<>(SB), Y11
	VPXOR   Y15, Y15, Y15
	CMPQ    CX, $32
	JB      pm2tail

pm2loop:
	VMOVDQU    (DI), Y0
	VPSHUFB    Y8, Y0, Y1
	VPOR       Y9, Y1, Y1
	VPUNPCKLBW Y15, Y0, Y2
	VPUNPCKHBW Y15, Y0, Y0
	VPUNPCKLBW Y15, Y1, Y3
	VPUNPCKHBW Y15, Y1, Y1
	VPMULLW    Y3, Y2, Y2
	VPMULLW    Y1, Y0, Y0
	VPADDW     Y10, Y2, Y2
	VPADDW     Y10, Y0, Y0
	VPMULHUW   Y11, Y2, Y2
	VPMULHUW   Y11, Y0, Y0
	VPACKUSWB  Y0, Y2, Y2
	VMOVDQU    Y2, (DI)
	ADDQ       $32, DI
	SUBQ       $32, CX
	CMPQ       CX, $32
	JAE        pm2loop

pm2tail:
	TESTQ      CX, CX
	JZ         pm2done
	VMOVDQU    (DI), X0
	VPSHUFB    X8, X0, X1
	VPOR       X9, X1, X1
	VPUNPCKLBW X15, X0, X2
	VPUNPCKHBW X15, X0, X0
	VPUNPCKLBW X15, X1, X3
	VPUNPCKHBW X15, X1, X1
	VPMULLW    X3, X2, X2
	VPMULLW    X1, X0, X0
	VPADDW     X10, X2, X2
	VPADDW     X10, X0, X0
	VPMULHUW   X11, X2, X2
	VPMULHUW   X11, X0, X0
	VPACKUSWB  X0, X2, X2
	VMOVDQU    X2, (DI)

pm2done:
	VZEROUPPER
	RET

// func unpremultiplySSE41(row *byte, n int, table *[256]uint32)
//
// WebPMultARGBRow(..., inverse=1) on n bytes (n > 0, a multiple of 16),
// four pixels per iteration: every color byte x of a pixel with alpha a
// becomes ((x*s + 2^23) mod 2^32) >> 24 with s = table[a] = (255<<24)/a
// (libwebp's Mult with GetScale, 32-bit wrapping arithmetic), and a is
// kept. a = 255 (s = 2^24) and a = 0 (s = 0) need no special case. The
// scales are looked up with scalar loads (gathers are slow on many CPUs).
//
// DI row, CX bytes left, R8 table, AX/BX/DX/R9 alphas then scales.
// X0 pixels, X1 scales, X2-X5 one pixel's channels each, X6 scratch,
// X13 2^23, X14 pmOne (the alpha bytes).
TEXT ·unpremultiplySSE41(SB), NOSPLIT, $0-24
	MOVQ   row+0(FP), DI
	MOVQ   n+8(FP), CX
	MOVQ   table+16(FP), R8
	MOVOU  pmOne<>(SB), X14
	MOVL   $0x800000, AX
	MOVQ   AX, X13
	PSHUFD $0, X13, X13

um1loop:
	// Four opaque pixels stay as they are: skip them when no alpha bit
	// is clear (PANDN X14, X6 is X6 = ^X6 & X14).
	MOVOU    (DI), X0
	MOVO     X0, X6
	PANDN    X14, X6
	PTEST    X6, X6
	JZ       um1next
	MOVBLZX  3(DI), AX
	MOVBLZX  7(DI), BX
	MOVBLZX  11(DI), DX
	MOVBLZX  15(DI), R9
	MOVL     (R8)(AX*4), AX
	MOVL     (R8)(BX*4), BX
	MOVL     (R8)(DX*4), DX
	MOVL     (R8)(R9*4), R9
	MOVQ     AX, X1
	PINSRD   $1, BX, X1
	PINSRD   $2, DX, X1
	PINSRD   $3, R9, X1
	PMOVZXBD 0(DI), X2
	PMOVZXBD 4(DI), X3
	PMOVZXBD 8(DI), X4
	PMOVZXBD 12(DI), X5
	PSHUFD   $0x00, X1, X6
	PMULLD   X6, X2
	PSHUFD   $0x55, X1, X6
	PMULLD   X6, X3
	PSHUFD   $0xaa, X1, X6
	PMULLD   X6, X4
	PSHUFD   $0xff, X1, X6
	PMULLD   X6, X5
	PADDL    X13, X2
	PADDL    X13, X3
	PADDL    X13, X4
	PADDL    X13, X5
	PSRLL    $24, X2
	PSRLL    $24, X3
	PSRLL    $24, X4
	PSRLL    $24, X5
	PACKUSDW X3, X2
	PACKUSDW X5, X4
	PACKUSWB X4, X2
	PAND     X14, X0
	MOVO     X14, X6
	PANDN    X2, X6
	POR      X0, X6
	MOVOU    X6, (DI)

um1next:
	ADDQ     $16, DI
	SUBQ     $16, CX
	JNZ      um1loop
	RET

// ---- AVX-512 VBMI ----------------------------------------------------------
//
// The 4-channel shrink for spans of 1 to 16 pixels, needing AVX512-F/BW
// (x86-64-v4) and AVX512-VBMI (VPERMI2B), driven by records of four
// destination pixels (a quad, see buildShrink4Z16Records) that hold the
// span offsets, so that no load waits for the previous spans. The quad is
// two pairs of spans; a pair's spans (at most 32 pixels) are read as one
// 128-byte region from its start, a two-register VPERMI2B table. The
// pair's entry in z16Tables (by the lengths of its spans) holds the
// indices of its permutations and their zeroing masks: 8-byte group 4s+c
// of the first result holds channel c of pixels 0-7 of span s, of the
// second result pixels 8-15, the masks dropping the pixels past each span
// (the records hold the offsets of the entries, so that the loads of a
// quad only wait for its record). VPSADBW sums each group (64-bit
// lanes), so that the two results added hold the channel sums of both
// spans; VPERMT2D packs the sums of the two pairs into the sixteen 32-bit
// lanes (pixel j in lanes 4j to 4j+3). One more VPERMI2B per pair gathers
// the last pixels of its spans (B) into the same lanes, zero-extended. The
// math of the quad then runs in one zmm register like SH4W_PAIR; the
// carries in are the carries out moved up by one pixel (VALIGNQ), the
// previous quad's last one entering pixel 0. The records whose regions
// reach past the end of the row come last (with the last, partial quad);
// their regions are read from a copy of the end of the row with room
// after it, and the stores of the last quad are masked at the last pixel.
//
// The other kernels keep their AVX2 forms at the AVX512 level: on Zen 5
// (full-width 512-bit units) a zmm op has the throughput of its ymm form,
// so a zmm form gives at most 2x on a kernel, and the largest share of a
// whole decode among them, that of the 1-channel shrinks of the scaled
// lossy decodes with their export (12.5% of a 3000x2000 lossy+alpha decode
// to 320x240), bounds that at about 6% of the decode.

// z16Pack: VPERMT2D indices of the low halves of the 16 64-bit lanes of
// two registers.
DATA z16Pack<>+0(SB)/8, $0x0000000200000000
DATA z16Pack<>+8(SB)/8, $0x0000000600000004
DATA z16Pack<>+16(SB)/8, $0x0000000a00000008
DATA z16Pack<>+24(SB)/8, $0x0000000e0000000c
DATA z16Pack<>+32(SB)/8, $0x0000001200000010
DATA z16Pack<>+40(SB)/8, $0x0000001600000014
DATA z16Pack<>+48(SB)/8, $0x0000001a00000018
DATA z16Pack<>+56(SB)/8, $0x0000001e0000001c
GLOBL z16Pack<>(SB), RODATA|NOPTR, $64

// z16High: VPERMT2D indices of the high halves of the 64-bit lanes of the
// first register (even 32-bit lanes) and of the second (odd lanes): MULT_FIX
// of the even and of the odd lanes.
DATA z16High<>+0(SB)/8, $0x0000001100000001
DATA z16High<>+8(SB)/8, $0x0000001300000003
DATA z16High<>+16(SB)/8, $0x0000001500000005
DATA z16High<>+24(SB)/8, $0x0000001700000007
DATA z16High<>+32(SB)/8, $0x0000001900000009
DATA z16High<>+40(SB)/8, $0x0000001b0000000b
DATA z16High<>+48(SB)/8, $0x0000001d0000000d
DATA z16High<>+56(SB)/8, $0x0000001f0000000f
GLOBL z16High<>(SB), RODATA|NOPTR, $64

// z16Na: VPERMD indices repeating each of the 4 low 32-bit lanes (the na
// of a quad) four times.
DATA z16Na<>+0(SB)/8, $0x0000000000000000
DATA z16Na<>+8(SB)/8, $0x0000000000000000
DATA z16Na<>+16(SB)/8, $0x0000000100000001
DATA z16Na<>+24(SB)/8, $0x0000000100000001
DATA z16Na<>+32(SB)/8, $0x0000000200000002
DATA z16Na<>+40(SB)/8, $0x0000000200000002
DATA z16Na<>+48(SB)/8, $0x0000000300000003
DATA z16Na<>+56(SB)/8, $0x0000000300000003
GLOBL z16Na<>(SB), RODATA|NOPTR, $64

// Z16_PAIR(ent, wa, wb, ka, kb, kl, lo, hi, b) permutes the spans of the
// pair region wa:wb whose z16Tables entry is at offset ent(BX) of R12:
// pixels 0-7 into lo and 8-15 into hi (masks ka and kb), and the last
// pixels into b (lanes kept by kl). Clobbers R9.
#define Z16_PAIR(ent, wa, wb, ka, kb, kl, lo, hi, b) \
	MOVL       ent(BX), R9          \
	KMOVQ      192(R12)(R9*1), ka   \
	KMOVQ      200(R12)(R9*1), kb   \
	VMOVDQU64  128(R12)(R9*1), b    \
	VPERMI2B.Z wb, wa, kl, b        \
	VMOVDQU64  (R12)(R9*1), lo      \
	VPERMI2B.Z wb, wa, ka, lo       \
	VMOVDQU64  64(R12)(R9*1), hi    \
	VPERMI2B.Z wb, wa, kb, hi

// Z16_QUAD(prev, cur) completes a quad from the regions of its pairs
// (Z0:Z1, Z2:Z3) and the record at BX: frow in Z4, the carries out in cur,
// the previous quad's in prev. Clobbers R9, K1-K4, Z5-Z10.
#define Z16_QUAD(prev, cur) \
	Z16_PAIR(8, Z0, Z1, K1, K2, K5, Z4, Z5, Z9)  \
	Z16_PAIR(12, Z2, Z3, K3, K4, K6, Z6, Z7, Z8) \
	VPORD      Z8, Z9, Z9            \
	VMOVDQU    16(BX), X10           \
	VPERMD     Z10, Z16, Z10         \
	VPSADBW    Z20, Z4, Z4           \
	VPSADBW    Z20, Z5, Z5           \
	VPSADBW    Z20, Z6, Z6           \
	VPSADBW    Z20, Z7, Z7           \
	VPADDQ     Z5, Z4, Z4            \
	VPADDQ     Z7, Z6, Z6            \
	VPERMT2D   Z6, Z18, Z4           \
	VPMULLD    Z10, Z9, Z10          \
	VPMULUDQ   Z13, Z10, cur         \
	VPSRLQ     $32, Z10, Z8          \
	VPMULUDQ   Z13, Z8, Z8           \
	VPADDQ     Z14, cur, cur         \
	VPADDQ     Z14, Z8, Z8           \
	VPERMT2D   Z8, Z19, cur          \
	VALIGNQ    $6, prev, cur, Z8     \
	VPADDD     Z8, Z4, Z4            \
	VPMULLD    Z12, Z4, Z4           \
	VPSUBD     Z10, Z4, Z4

// Z16_LOAD loads the pair regions of the record at BX from SI (the row or
// the copy of its end). Clobbers R8, R9.
#define Z16_LOAD \
	MOVL      0(BX), R8            \
	MOVL      4(BX), R9            \
	VMOVDQU64 (SI)(R8*1), Z0       \
	VMOVDQU64 64(SI)(R8*1), Z1     \
	VMOVDQU64 (SI)(R9*1), Z2       \
	VMOVDQU64 64(SI)(R9*1), Z3

// Z16_STORE(skip) stores frow (Z4) at DI and adds it to acc at DX unless
// DX is nil, advancing both; skip is a fresh label.
#define Z16_STORE(skip) \
	VMOVDQU32 Z4, (DI)     \
	ADDQ      $64, DI      \
	TESTQ     DX, DX       \
	JZ        skip         \
	VPADDD    (DX), Z4, Z4 \
	VMOVDQU32 Z4, (DX)     \
	ADDQ      $64, DX      \
skip:

// func shrink4Z16VBMI(frow, acc *uint32, src, tail *byte, rec *byte, inside, n int, xSub, fx uint32, tab *z16Tables)
//
// DI frow, DX acc (nil: no accumulation), SI src then tail, BX records, CX
// record pairs left (main loop), R11 destination pixels left, R12
// z16Tables, AX (the odd record of the main loop, then scratch), R8-R10
// scratch. Z0:Z1 and Z2:Z3 the pair regions, Z4-Z7 the permuted spans then
// sums, Z8 scratch, Z9 B, Z10 na then fr, Z12 xSub, Z13 fx, Z14 rnd31 in
// the 64-bit lanes, Z15/Z11 carries out (alternating), Z16 z16Na, Z18
// z16Pack, Z19 z16High, Z20 zero; K1-K4 span masks, K5/K6 the B lanes of
// pairs A/B, K7 store mask.
TEXT ·shrink4Z16VBMI(SB), NOSPLIT, $0-72
	MOVQ         frow+0(FP), DI
	MOVQ         acc+8(FP), DX
	MOVQ         src+16(FP), SI
	MOVQ         rec+32(FP), BX
	MOVQ         inside+40(FP), CX
	MOVQ         n+48(FP), R11
	MOVL         xSub+56(FP), AX
	VPBROADCASTD AX, Z12
	MOVL         fx+60(FP), AX
	VPBROADCASTD AX, Z13
	MOVQ         tab+64(FP), R12
	MOVL         $0x80000000, AX
	VPBROADCASTQ AX, Z14
	VPXORQ       Z15, Z15, Z15
	VPXORQ       Z20, Z20, Z20
	VMOVDQU64    z16Na<>(SB), Z16
	VMOVDQU64    z16Pack<>(SB), Z18
	VMOVDQU64    z16High<>(SB), Z19
	MOVQ         $0x11111111, AX
	KMOVQ        AX, K5
	SHLQ         $32, AX
	KMOVQ        AX, K6
	// Two records per iteration, the carries alternating between Z15
	// and Z11, then the odd one.
	MOVQ         CX, AX
	ANDQ         $1, AX
	SHRQ         $1, CX
	JZ           z16odd

z16loop:
	Z16_LOAD
	Z16_QUAD(Z15, Z11)
	Z16_STORE(z16skip1)
	ADDQ $32, BX
	Z16_LOAD
	Z16_QUAD(Z11, Z15)
	Z16_STORE(z16skip2)
	ADDQ $32, BX
	SUBQ $8, R11
	DECQ CX
	JNZ  z16loop

z16odd:
	TESTQ     AX, AX
	JZ        z16tail
	Z16_LOAD
	Z16_QUAD(Z15, Z11)
	VMOVDQA64 Z11, Z15
	Z16_STORE(z16skip3)
	ADDQ      $32, BX
	SUBQ      $4, R11

z16tail:
	// The records left: regions in the tail copy, stores masked at
	// pixel n.
	TESTQ R11, R11
	JLE   z16done
	MOVQ  tail+24(FP), SI

z16tloop:
	Z16_LOAD
	Z16_QUAD(Z15, Z11)
	VMOVDQA64   Z11, Z15
	MOVQ        R11, R10
	SHLQ        $2, R10
	MOVL        $16, AX
	CMPQ        R10, AX
	CMOVQGT     AX, R10
	MOVL        $0xffff, AX
	BZHIL       R10, AX, AX
	KMOVW       AX, K7
	VMOVDQU32   Z4, K7, (DI)
	ADDQ        $64, DI
	TESTQ       DX, DX
	JZ          z16tskip
	VMOVDQU32.Z (DX), K7, Z8
	VPADDD      Z8, Z4, Z4
	VMOVDQU32   Z4, K7, (DX)
	ADDQ        $64, DX

z16tskip:
	ADDQ $32, BX
	SUBQ $4, R11
	JG   z16tloop

z16done:
	VZEROUPPER
	RET
