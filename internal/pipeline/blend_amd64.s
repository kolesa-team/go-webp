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

// SSE4.1, AVX2 and AVX-512 kernels of blendRowNonPremult, the blending of
// an animation frame over its canvas. Algorithm adapted from libwebp
// (BSD-3-Clause): src/demux/anim_decode.c (BlendPixelRowNonPremult,
// BlendPixelNonPremult), bit-exact with blendRowNonPremultGo; blend.go
// explains the arithmetic (blendScale and blendDiv16), which
// TestBlendArithmetic checks over all of its inputs.
//
// With sa and da the source and destination alphas, per pixel (one dword):
//
//	dfa = (da * (256-sa)) >> 8, ba = sa + dfa,
//	scale = 2^24 / ba (truncated, through float32: exact, see blendScale),
//
// then per channel, in 16-bit lanes (the pixels unpacked to words, the
// per-pixel values broadcast to their four words by PSHUFB),
//
//	u = c_src*sa + c_dst*dfa (16 bits),
//	c = (u*(scale>>16) + ((u*(scale&0xffff)) >> 16)) >> 8 (= (u*scale) >> 24),
//
// alpha ba, and a source alpha of 255 keeps the source pixel, one of 0 the
// destination pixel. Lanes with sa = 0 compute 256-sa = 256 and ba = da,
// which may be 0: their division by 0 (to infinity, with the exceptions
// masked as Go keeps them) is harmless, as their results are dropped.
// Blocks whose source alphas are all 255 or all 0 are copied or skipped
// without arithmetic.
//
// The SSE4.1 kernel uses legacy SSE encodings only; the AVX2 and AVX-512
// ones use VEX and EVEX encodings only and end with VZEROUPPER.

// PSHUFB masks broadcasting the low word of dwords 0 and 1 (blendLo),
// their high word (blendLoH), and those of dwords 2 and 3 (blendHi,
// blendHiH) to words 0-3 and 4-7 of each 16-byte lane: the per-pixel
// values (sa, dfa, scale) for the pixels that PUNPCKLBW (pixels 0 and 1 of
// the lane) or PUNPCKHBW (pixels 2 and 3) unpack. 32 bytes: the linker
// aligns them to 32, as legacy SSE memory operands require.
DATA blendLo<>+0(SB)/8, $0x0100010001000100
DATA blendLo<>+8(SB)/8, $0x0504050405040504
DATA blendLo<>+16(SB)/8, $0x0100010001000100
DATA blendLo<>+24(SB)/8, $0x0504050405040504
GLOBL blendLo<>(SB), RODATA|NOPTR, $32

DATA blendLoH<>+0(SB)/8, $0x0302030203020302
DATA blendLoH<>+8(SB)/8, $0x0706070607060706
DATA blendLoH<>+16(SB)/8, $0x0302030203020302
DATA blendLoH<>+24(SB)/8, $0x0706070607060706
GLOBL blendLoH<>(SB), RODATA|NOPTR, $32

DATA blendHi<>+0(SB)/8, $0x0908090809080908
DATA blendHi<>+8(SB)/8, $0x0D0C0D0C0D0C0D0C
DATA blendHi<>+16(SB)/8, $0x0908090809080908
DATA blendHi<>+24(SB)/8, $0x0D0C0D0C0D0C0D0C
GLOBL blendHi<>(SB), RODATA|NOPTR, $32

DATA blendHiH<>+0(SB)/8, $0x0B0A0B0A0B0A0B0A
DATA blendHiH<>+8(SB)/8, $0x0F0E0F0E0F0E0F0E
DATA blendHiH<>+16(SB)/8, $0x0B0A0B0A0B0A0B0A
DATA blendHiH<>+24(SB)/8, $0x0F0E0F0E0F0E0F0E
GLOBL blendHiH<>(SB), RODATA|NOPTR, $32

// The alpha bytes of each pixel.
DATA blendAlpha<>+0(SB)/8, $0xFF000000FF000000
DATA blendAlpha<>+8(SB)/8, $0xFF000000FF000000
DATA blendAlpha<>+16(SB)/8, $0xFF000000FF000000
DATA blendAlpha<>+24(SB)/8, $0xFF000000FF000000
GLOBL blendAlpha<>(SB), RODATA|NOPTR, $32

// 256 and 255 per dword, and 2^24 per float32.
DATA blend256<>+0(SB)/8, $0x0000010000000100
DATA blend256<>+8(SB)/8, $0x0000010000000100
DATA blend256<>+16(SB)/8, $0x0000010000000100
DATA blend256<>+24(SB)/8, $0x0000010000000100
GLOBL blend256<>(SB), RODATA|NOPTR, $32

DATA blend255<>+0(SB)/8, $0x000000FF000000FF
DATA blend255<>+8(SB)/8, $0x000000FF000000FF
DATA blend255<>+16(SB)/8, $0x000000FF000000FF
DATA blend255<>+24(SB)/8, $0x000000FF000000FF
GLOBL blend255<>(SB), RODATA|NOPTR, $32

DATA blendF24<>+0(SB)/8, $0x4B8000004B800000
DATA blendF24<>+8(SB)/8, $0x4B8000004B800000
DATA blendF24<>+16(SB)/8, $0x4B8000004B800000
DATA blendF24<>+24(SB)/8, $0x4B8000004B800000
GLOBL blendF24<>(SB), RODATA|NOPTR, $32

// BLEND4_SSE blends the 4 source pixels in X1 over the destination pixels
// in X2 into X6, with X8 = blendAlpha, X13 = blendF24, X14 = blend256 and
// X15 = 0. Clobbers X0, X3-X5, X7, X9-X12. X3 = sa, X5 = dfa, X4 = ba,
// X7 = scale (dwords); X6 and X11 the channels of pixels 0-1 and 2-3.
#define BLEND4_SSE \
	MOVO      X1, X3 \
	PSRLL     $24, X3 \
	MOVO      X2, X4 \
	PSRLL     $24, X4 \
	MOVO      X14, X5 \
	PSUBL     X3, X5 \
	PMULLW    X4, X5 \
	PSRLL     $8, X5 \
	MOVO      X3, X4 \
	PADDL     X5, X4 \
	CVTPL2PS  X4, X9 \
	MOVO      X13, X7 \
	DIVPS     X9, X7 \
	CVTTPS2PL X7, X7 \
	PMOVZXBW  X1, X6 \
	MOVO      X3, X9 \
	PSHUFB    blendLo<>(SB), X9 \
	PMULLW    X9, X6 \
	PMOVZXBW  X2, X9 \
	MOVO      X5, X10 \
	PSHUFB    blendLo<>(SB), X10 \
	PMULLW    X10, X9 \
	PADDW     X9, X6 \
	MOVO      X7, X9 \
	PSHUFB    blendLo<>(SB), X9 \
	PMULHUW   X6, X9 \
	MOVO      X7, X10 \
	PSHUFB    blendLoH<>(SB), X10 \
	PMULLW    X10, X6 \
	PADDW     X9, X6 \
	PSRLW     $8, X6 \
	MOVO      X1, X11 \
	PUNPCKHBW X15, X11 \
	MOVO      X3, X9 \
	PSHUFB    blendHi<>(SB), X9 \
	PMULLW    X9, X11 \
	MOVO      X2, X12 \
	PUNPCKHBW X15, X12 \
	MOVO      X5, X10 \
	PSHUFB    blendHi<>(SB), X10 \
	PMULLW    X10, X12 \
	PADDW     X12, X11 \
	MOVO      X7, X9 \
	PSHUFB    blendHi<>(SB), X9 \
	PMULHUW   X11, X9 \
	MOVO      X7, X10 \
	PSHUFB    blendHiH<>(SB), X10 \
	PMULLW    X10, X11 \
	PADDW     X9, X11 \
	PSRLW     $8, X11 \
	PACKUSWB  X11, X6 \
	PSLLL     $24, X4 \
	MOVO      X8, X0 \
	PBLENDVB  X0, X4, X6 \
	MOVO      X3, X0 \
	PCMPEQL   blend255<>(SB), X0 \
	PBLENDVB  X0, X1, X6 \
	MOVO      X3, X0 \
	PCMPEQL   X15, X0 \
	PBLENDVB  X0, X2, X6

// func blendRowSSE41(dst, src *byte, n int)
//
// Blends the n >= 4 RGBA pixels of src over those of dst, into dst, four
// at a time. A last block that is not whole is blended first, from the
// original pixels, into the stack, and stored over the end of the row
// once the whole blocks are done: each pixel's result depends only on its
// own source and destination, so the pixels the two cover twice get the
// same values. dst and src must not overlap.
//
// DI dst, SI src, CX whole blocks left, R8 the stashed block's destination
// (0 if none).
TEXT ·blendRowSSE41(SB), NOSPLIT, $16-24
	MOVQ  dst+0(FP), DI
	MOVQ  src+8(FP), SI
	MOVQ  n+16(FP), CX
	MOVOU blendAlpha<>(SB), X8
	MOVOU blendF24<>(SB), X13
	MOVOU blend256<>(SB), X14
	PXOR  X15, X15
	XORQ  R8, R8
	TESTQ $3, CX
	JZ    sse_whole
	LEAQ  -16(SI)(CX*4), R9
	LEAQ  -16(DI)(CX*4), R8
	MOVOU (R9), X1
	MOVOU (R8), X2
	BLEND4_SSE
	MOVOU X6, stash-16(SP)

sse_whole:
	SHRQ $2, CX

sse_loop:
	MOVOU (SI), X1
	PTEST X8, X1
	JCS   sse_opaque
	JEQ   sse_next
	MOVOU (DI), X2
	BLEND4_SSE
	MOVOU X6, (DI)
	JMP   sse_next

sse_opaque:
	MOVOU X1, (DI)

sse_next:
	ADDQ $16, SI
	ADDQ $16, DI
	DECQ CX
	JNZ  sse_loop

	TESTQ R8, R8
	JZ    sse_done
	MOVOU stash-16(SP), X6
	MOVOU X6, (R8)

sse_done:
	RET

// BLEND8_AVX2 is BLEND4_SSE on the 8 pixels in Y1 and Y2, into Y6, with
// Y8 = blendAlpha, Y13 = blendF24, Y14 = blend256 and Y15 = 0. Clobbers
// Y0, Y3-Y5, Y7, Y9-Y11. Within each 16-byte lane, VPUNPCKLBW and
// VPUNPCKHBW unpack pixels 0-1 and 2-3, and VPACKUSWB packs them back in
// order.
#define BLEND8_AVX2 \
	VPSRLD     $24, Y1, Y3 \
	VPSRLD     $24, Y2, Y4 \
	VPSUBD     Y3, Y14, Y5 \
	VPMULLW    Y4, Y5, Y5 \
	VPSRLD     $8, Y5, Y5 \
	VPADDD     Y5, Y3, Y4 \
	VCVTDQ2PS  Y4, Y9 \
	VDIVPS     Y9, Y13, Y9 \
	VCVTTPS2DQ Y9, Y7 \
	VPUNPCKLBW Y15, Y1, Y6 \
	VPSHUFB    blendLo<>(SB), Y3, Y9 \
	VPMULLW    Y9, Y6, Y6 \
	VPUNPCKLBW Y15, Y2, Y9 \
	VPSHUFB    blendLo<>(SB), Y5, Y10 \
	VPMULLW    Y10, Y9, Y9 \
	VPADDW     Y9, Y6, Y6 \
	VPSHUFB    blendLo<>(SB), Y7, Y9 \
	VPMULHUW   Y9, Y6, Y9 \
	VPSHUFB    blendLoH<>(SB), Y7, Y10 \
	VPMULLW    Y10, Y6, Y6 \
	VPADDW     Y9, Y6, Y6 \
	VPSRLW     $8, Y6, Y6 \
	VPUNPCKHBW Y15, Y1, Y11 \
	VPSHUFB    blendHi<>(SB), Y3, Y9 \
	VPMULLW    Y9, Y11, Y11 \
	VPUNPCKHBW Y15, Y2, Y9 \
	VPSHUFB    blendHi<>(SB), Y5, Y10 \
	VPMULLW    Y10, Y9, Y9 \
	VPADDW     Y9, Y11, Y11 \
	VPSHUFB    blendHi<>(SB), Y7, Y9 \
	VPMULHUW   Y9, Y11, Y9 \
	VPSHUFB    blendHiH<>(SB), Y7, Y10 \
	VPMULLW    Y10, Y11, Y11 \
	VPADDW     Y9, Y11, Y11 \
	VPSRLW     $8, Y11, Y11 \
	VPACKUSWB  Y11, Y6, Y6 \
	VPSLLD     $24, Y4, Y4 \
	VPBLENDVB  Y8, Y4, Y6, Y6 \
	VPCMPEQD   blend255<>(SB), Y3, Y0 \
	VPBLENDVB  Y0, Y1, Y6, Y6 \
	VPCMPEQD   Y15, Y3, Y0 \
	VPBLENDVB  Y0, Y2, Y6, Y6

// func blendRowAVX2(dst, src *byte, n int)
//
// blendRowSSE41 for n >= 8, eight pixels at a time.
TEXT ·blendRowAVX2(SB), NOSPLIT, $32-24
	MOVQ    dst+0(FP), DI
	MOVQ    src+8(FP), SI
	MOVQ    n+16(FP), CX
	VMOVDQU blendAlpha<>(SB), Y8
	VMOVDQU blendF24<>(SB), Y13
	VMOVDQU blend256<>(SB), Y14
	VPXOR   Y15, Y15, Y15
	XORQ    R8, R8
	TESTQ   $7, CX
	JZ      avx2_whole
	LEAQ    -32(SI)(CX*4), R9
	LEAQ    -32(DI)(CX*4), R8
	VMOVDQU (R9), Y1
	VMOVDQU (R8), Y2
	BLEND8_AVX2
	VMOVDQU Y6, stash-32(SP)

avx2_whole:
	SHRQ $3, CX

avx2_loop:
	VMOVDQU (SI), Y1
	VPTEST  Y8, Y1
	JCS     avx2_opaque
	JEQ     avx2_next
	VMOVDQU (DI), Y2
	BLEND8_AVX2
	VMOVDQU Y6, (DI)
	JMP     avx2_next

avx2_opaque:
	VMOVDQU Y1, (DI)

avx2_next:
	ADDQ $32, SI
	ADDQ $32, DI
	DECQ CX
	JNZ  avx2_loop

	TESTQ   R8, R8
	JZ      avx2_done
	VMOVDQU stash-32(SP), Y6
	VMOVDQU Y6, (R8)

avx2_done:
	VZEROUPPER
	RET

// BLEND16_AVX512 is BLEND8_AVX2 on the 16 pixels in Z1 and Z2, into Z6,
// with Z3 = sa and K2 = (sa == 255) (the caller computes them), Z8 =
// blendAlpha, Z13 = blendF24, Z14 = blend256, Z15 = 0 and Z16-Z19 =
// blendLo, blendLoH, blendHi, blendHiH. Z5 = dfa, Z4 = ba, Z7 = scale.
// Clobbers Z4-Z7, Z9-Z11. The pixels whose source alpha is 0 get a
// garbage value in Z6: the store, masked by K1 (sa != 0), drops them.
// VPTERNLOGD $0xd8 takes the alpha bytes (blendAlpha) from Z4 and the rest
// from Z6.
#define BLEND16_AVX512 \
	VPSRLD     $24, Z2, Z4 \
	VPSUBD     Z3, Z14, Z5 \
	VPMULLW    Z4, Z5, Z5 \
	VPSRLD     $8, Z5, Z5 \
	VPADDD     Z5, Z3, Z4 \
	VCVTDQ2PS  Z4, Z9 \
	VDIVPS     Z9, Z13, Z9 \
	VCVTTPS2DQ Z9, Z7 \
	VPUNPCKLBW Z15, Z1, Z6 \
	VPSHUFB    Z16, Z3, Z9 \
	VPMULLW    Z9, Z6, Z6 \
	VPUNPCKLBW Z15, Z2, Z9 \
	VPSHUFB    Z16, Z5, Z10 \
	VPMULLW    Z10, Z9, Z9 \
	VPADDW     Z9, Z6, Z6 \
	VPSHUFB    Z16, Z7, Z9 \
	VPMULHUW   Z9, Z6, Z9 \
	VPSHUFB    Z17, Z7, Z10 \
	VPMULLW    Z10, Z6, Z6 \
	VPADDW     Z9, Z6, Z6 \
	VPSRLW     $8, Z6, Z6 \
	VPUNPCKHBW Z15, Z1, Z11 \
	VPSHUFB    Z18, Z3, Z9 \
	VPMULLW    Z9, Z11, Z11 \
	VPUNPCKHBW Z15, Z2, Z9 \
	VPSHUFB    Z18, Z5, Z10 \
	VPMULLW    Z10, Z9, Z9 \
	VPADDW     Z9, Z11, Z11 \
	VPSHUFB    Z18, Z7, Z9 \
	VPMULHUW   Z9, Z11, Z9 \
	VPSHUFB    Z19, Z7, Z10 \
	VPMULLW    Z10, Z11, Z11 \
	VPADDW     Z9, Z11, Z11 \
	VPSRLW     $8, Z11, Z11 \
	VPACKUSWB  Z11, Z6, Z6 \
	VPSLLD     $24, Z4, Z4 \
	VPTERNLOGD $0xd8, Z8, Z4, Z6 \
	VMOVDQU32  Z1, K2, Z6

// func blendRowAVX512(dst, src *byte, n int)
//
// blendRowSSE41 for n >= 1, sixteen pixels at a time; the last block, if
// not whole, loads and stores under a mask of its pixels (AVX-512 masked
// loads do not fault on the bytes they skip). The pixels past the end
// load as 0, transparent, so K1 excludes them from the store.
//
// DI dst, SI src, CX whole blocks left, DX the pixels of the last block.
// Z20 = 255 per dword.
TEXT ·blendRowAVX512(SB), NOSPLIT, $0-24
	MOVQ            dst+0(FP), DI
	MOVQ            src+8(FP), SI
	MOVQ            n+16(FP), CX
	MOVL            $0xff000000, AX
	VPBROADCASTD    AX, Z8
	MOVL            $0x4b800000, AX
	VPBROADCASTD    AX, Z13
	MOVL            $256, AX
	VPBROADCASTD    AX, Z14
	MOVL            $255, AX
	VPBROADCASTD    AX, Z20
	VPXORD          Z15, Z15, Z15
	VBROADCASTI32X4 blendLo<>(SB), Z16
	VBROADCASTI32X4 blendLoH<>(SB), Z17
	VBROADCASTI32X4 blendHi<>(SB), Z18
	VBROADCASTI32X4 blendHiH<>(SB), Z19
	MOVQ            CX, DX
	ANDQ            $15, DX
	SHRQ            $4, CX
	JZ              z_tail

z_loop:
	VMOVDQU32 (SI), Z1
	VPTESTMD  Z8, Z1, K1
	KORTESTW  K1, K1
	JEQ       z_next
	VPSRLD    $24, Z1, Z3
	VPCMPEQD  Z20, Z3, K2
	KORTESTW  K2, K2
	JCS       z_opaque
	VMOVDQU32 (DI), Z2
	BLEND16_AVX512
	VMOVDQU32 Z6, K1, (DI)
	JMP       z_next

z_opaque:
	VMOVDQU32 Z1, (DI)

z_next:
	ADDQ $64, SI
	ADDQ $64, DI
	DECQ CX
	JNZ  z_loop

z_tail:
	TESTQ       DX, DX
	JZ          z_done
	MOVL        DX, CX
	MOVL        $1, AX
	SHLL        CX, AX
	DECL        AX
	KMOVW       AX, K3
	VMOVDQU32.Z (SI), K3, Z1
	VMOVDQU32.Z (DI), K3, Z2
	VPTESTMD    Z8, Z1, K1
	VPSRLD      $24, Z1, Z3
	VPCMPEQD    Z20, Z3, K2
	BLEND16_AVX512
	VMOVDQU32   Z6, K1, (DI)

z_done:
	VZEROUPPER
	RET
