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

#include "go_asm.h"
#include "textflag.h"

// Constants of trellisModesAVX2 (32 bytes, dwords, unless noted): the
// broadcast scalars, maxCost (qwords), the lane of each slot, the identity
// index, the qword-to-dword index pattern [0, 1, ...], the VPSHUFB index
// that copies the high word of each dword into the low one, the inverse
// zigzag shuffles (tyInvA on the levels, tyInvB on the levels with their
// 128-bit lanes swapped), the words a typeI16AC block keeps (position 0;
// 32 bytes per first position), 15 (words), 2 (16 bytes) and zeros.
DATA ·tyK3+0(SB)/8, $0x0000000300000003
DATA ·tyK3+8(SB)/8, $0x0000000300000003
DATA ·tyK3+16(SB)/8, $0x0000000300000003
DATA ·tyK3+24(SB)/8, $0x0000000300000003
GLOBL ·tyK3(SB), RODATA|NOPTR, $32
DATA ·tyK4+0(SB)/8, $0x0000000400000004
DATA ·tyK4+8(SB)/8, $0x0000000400000004
DATA ·tyK4+16(SB)/8, $0x0000000400000004
DATA ·tyK4+24(SB)/8, $0x0000000400000004
GLOBL ·tyK4(SB), RODATA|NOPTR, $32
DATA ·tyK8+0(SB)/8, $0x0000000800000008
DATA ·tyK8+8(SB)/8, $0x0000000800000008
DATA ·tyK8+16(SB)/8, $0x0000000800000008
DATA ·tyK8+24(SB)/8, $0x0000000800000008
GLOBL ·tyK8(SB), RODATA|NOPTR, $32
DATA ·tyK17+0(SB)/8, $0x0000001100000011
DATA ·tyK17+8(SB)/8, $0x0000001100000011
DATA ·tyK17+16(SB)/8, $0x0000001100000011
DATA ·tyK17+24(SB)/8, $0x0000001100000011
GLOBL ·tyK17(SB), RODATA|NOPTR, $32
DATA ·tyK66+0(SB)/8, $0x0000004200000042
DATA ·tyK66+8(SB)/8, $0x0000004200000042
DATA ·tyK66+16(SB)/8, $0x0000004200000042
DATA ·tyK66+24(SB)/8, $0x0000004200000042
GLOBL ·tyK66(SB), RODATA|NOPTR, $32
DATA ·tyK2046+0(SB)/8, $0x000007fe000007fe
DATA ·tyK2046+8(SB)/8, $0x000007fe000007fe
DATA ·tyK2046+16(SB)/8, $0x000007fe000007fe
DATA ·tyK2046+24(SB)/8, $0x000007fe000007fe
GLOBL ·tyK2046(SB), RODATA|NOPTR, $32
DATA ·tyK2047+0(SB)/8, $0x000007ff000007ff
DATA ·tyK2047+8(SB)/8, $0x000007ff000007ff
DATA ·tyK2047+16(SB)/8, $0x000007ff000007ff
DATA ·tyK2047+24(SB)/8, $0x000007ff000007ff
GLOBL ·tyK2047(SB), RODATA|NOPTR, $32
DATA ·tyKFFFF+0(SB)/8, $0x0000ffff0000ffff
DATA ·tyKFFFF+8(SB)/8, $0x0000ffff0000ffff
DATA ·tyKFFFF+16(SB)/8, $0x0000ffff0000ffff
DATA ·tyKFFFF+24(SB)/8, $0x0000ffff0000ffff
GLOBL ·tyKFFFF(SB), RODATA|NOPTR, $32
DATA ·tyK65536+0(SB)/8, $0x0001000000010000
DATA ·tyK65536+8(SB)/8, $0x0001000000010000
DATA ·tyK65536+16(SB)/8, $0x0001000000010000
DATA ·tyK65536+24(SB)/8, $0x0001000000010000
GLOBL ·tyK65536(SB), RODATA|NOPTR, $32
DATA ·tyMaxCost+0(SB)/8, $0x007fffffffffffff
DATA ·tyMaxCost+8(SB)/8, $0x007fffffffffffff
DATA ·tyMaxCost+16(SB)/8, $0x007fffffffffffff
DATA ·tyMaxCost+24(SB)/8, $0x007fffffffffffff
GLOBL ·tyMaxCost(SB), RODATA|NOPTR, $32
DATA ·tySlotLane+0(SB)/8, $0x0000000400000000
DATA ·tySlotLane+8(SB)/8, $0x0000000500000001
DATA ·tySlotLane+16(SB)/8, $0x0000000600000002
DATA ·tySlotLane+24(SB)/8, $0x0000000700000003
GLOBL ·tySlotLane(SB), RODATA|NOPTR, $32
DATA ·tyIota+0(SB)/8, $0x0000000100000000
DATA ·tyIota+8(SB)/8, $0x0000000300000002
DATA ·tyIota+16(SB)/8, $0x0000000500000004
DATA ·tyIota+24(SB)/8, $0x0000000700000006
GLOBL ·tyIota(SB), RODATA|NOPTR, $32
DATA ·tyQIdx+0(SB)/8, $0x0000000100000000
DATA ·tyQIdx+8(SB)/8, $0x0000000100000000
DATA ·tyQIdx+16(SB)/8, $0x0000000100000000
DATA ·tyQIdx+24(SB)/8, $0x0000000100000000
GLOBL ·tyQIdx(SB), RODATA|NOPTR, $32
DATA ·tyDupHi+0(SB)/8, $0x0706070603020302
DATA ·tyDupHi+8(SB)/8, $0x0f0e0f0e0b0a0b0a
DATA ·tyDupHi+16(SB)/8, $0x0706070603020302
DATA ·tyDupHi+24(SB)/8, $0x0f0e0f0e0b0a0b0a
GLOBL ·tyDupHi(SB), RODATA|NOPTR, $32
DATA ·tyInvA+0(SB)/8, $0x0d0c0b0a03020100
DATA ·tyInvA+8(SB)/8, $0x80800f0e09080504
DATA ·tyInvA+16(SB)/8, $0x0b0a070601008080
DATA ·tyInvA+24(SB)/8, $0x0f0e0d0c05040302
GLOBL ·tyInvA(SB), RODATA|NOPTR, $32
DATA ·tyInvB+0(SB)/8, $0x8080808080808080
DATA ·tyInvB+8(SB)/8, $0x0908808080808080
DATA ·tyInvB+16(SB)/8, $0x8080808080800706
DATA ·tyInvB+24(SB)/8, $0x8080808080808080
GLOBL ·tyInvB(SB), RODATA|NOPTR, $32
DATA ·tyFirstMask+0(SB)/8, $0x0000000000000000
DATA ·tyFirstMask+8(SB)/8, $0x0000000000000000
DATA ·tyFirstMask+16(SB)/8, $0x0000000000000000
DATA ·tyFirstMask+24(SB)/8, $0x0000000000000000
DATA ·tyFirstMask+32(SB)/8, $0x000000000000ffff
DATA ·tyFirstMask+40(SB)/8, $0x0000000000000000
DATA ·tyFirstMask+48(SB)/8, $0x0000000000000000
DATA ·tyFirstMask+56(SB)/8, $0x0000000000000000
GLOBL ·tyFirstMask(SB), RODATA|NOPTR, $64
DATA ·tyK15w+0(SB)/8, $0x000f000f000f000f
DATA ·tyK15w+8(SB)/8, $0x000f000f000f000f
DATA ·tyK15w+16(SB)/8, $0x000f000f000f000f
DATA ·tyK15w+24(SB)/8, $0x000f000f000f000f
GLOBL ·tyK15w(SB), RODATA|NOPTR, $32
DATA ·tyK2b+0(SB)/8, $0x0202020202020202
DATA ·tyK2b+8(SB)/8, $0x0202020202020202
GLOBL ·tyK2b(SB), RODATA|NOPTR, $16
DATA ·tyZero+0(SB)/8, $0x0000000000000000
DATA ·tyZero+8(SB)/8, $0x0000000000000000
DATA ·tyZero+16(SB)/8, $0x0000000000000000
DATA ·tyZero+24(SB)/8, $0x0000000000000000
GLOBL ·tyZero(SB), RODATA|NOPTR, $32

// TR8x8W transposes the 8x8 words of each 128-bit lane of Y0-Y7 (rows)
// into Y8-Y15 (columns): word i of Y(8+k) is word k of Yi, in both lanes.
// Y0-Y7 are destroyed.
#define TR8x8W \
	VPUNPCKLWD	Y1, Y0, Y8 \
	VPUNPCKHWD	Y1, Y0, Y9 \
	VPUNPCKLWD	Y3, Y2, Y10 \
	VPUNPCKHWD	Y3, Y2, Y11 \
	VPUNPCKLWD	Y5, Y4, Y12 \
	VPUNPCKHWD	Y5, Y4, Y13 \
	VPUNPCKLWD	Y7, Y6, Y14 \
	VPUNPCKHWD	Y7, Y6, Y15 \
	VPUNPCKLDQ	Y10, Y8, Y0 \
	VPUNPCKHDQ	Y10, Y8, Y1 \
	VPUNPCKLDQ	Y11, Y9, Y2 \
	VPUNPCKHDQ	Y11, Y9, Y3 \
	VPUNPCKLDQ	Y14, Y12, Y4 \
	VPUNPCKHDQ	Y14, Y12, Y5 \
	VPUNPCKLDQ	Y15, Y13, Y6 \
	VPUNPCKHDQ	Y15, Y13, Y7 \
	VPUNPCKLQDQ	Y4, Y0, Y8 \
	VPUNPCKHQDQ	Y4, Y0, Y9 \
	VPUNPCKLQDQ	Y5, Y1, Y10 \
	VPUNPCKHQDQ	Y5, Y1, Y11 \
	VPUNPCKLQDQ	Y6, Y2, Y12 \
	VPUNPCKHQDQ	Y6, Y2, Y13 \
	VPUNPCKLQDQ	Y7, Y3, Y14 \
	VPUNPCKHQDQ	Y7, Y3, Y15

// TRLOAD loads the block of lane M of the group into Y, zeros if M is not
// below CX (the blocks left): SI a, R10 8*group, R14 &tyZero.
#define TRLOAD(M, Y) \
	MOVQ	trellisArgs_in+8*M(SI)(R10*8), DX \
	CMPQ	CX, $M \
	CMOVQLE	R14, DX \
	VMOVDQU	(DX), Y

// TRSTV stores column J of the group (Y: coefficient J of the 8 slots in
// the low lane, J+8 in the high one) to w.tv.
#define TRSTV(J, Y, X) \
	VMOVDQU	X, trellisScratchY_tv+32*J(DI)(R10*2) \
	VEXTRACTI128	$1, Y, trellisScratchY_tv+32*J+256(DI)(R10*2)

// TRL is the step of position n (coefficient J = kZigzag[n]) of the scan
// for the last positions: the lanes with |coefficient| > tq (Y14 tq+1,
// unsigned) take n+1 (Y12) into Y13; then n+1 is incremented (Y15 -1).
#define TRL(J) \
	VPABSW	trellisScratchY_tv+32*J(DI), Y0 \
	VPMAXUW	Y14, Y0, Y1 \
	VPCMPEQW	Y0, Y1, Y1 \
	VPBLENDVB	Y1, Y12, Y13, Y13 \
	VPSUBW	Y15, Y12, Y12

// TROUT writes the results of lane M of the group (levels in zigzag order
// in Y): a.info, the nz bit (R11), the levels and the dequantized
// coefficients, both keeping the words of Y7 (position 0 for typeI16AC).
// SI a, R10 8*group, R8 matrix, R12 -1, Y6 zero.
#define TROUT(M, Y) \
	VPCMPEQW	Y6, Y, Y0 \
	VPMOVMSKB	Y0, AX \
	NOTL	AX \
	BSRL	AX, DX \
	CMOVLEQ	R12, DX \
	INCL	DX \
	SHRL	$1, DX \
	ANDL	$-4, AX \
	POPCNTL	AX, AX \
	SHLL	$7, AX \
	ORL	DX, AX \
	MOVW	AX, trellisArgs_info+2*M(SI)(R10*2) \
	TESTL	AX, AX \
	SETNE	DL \
	MOVBLZX	DL, DX \
	SHLL	$M, DX \
	ORL	DX, R11 \
	MOVQ	trellisArgs_out+8*M(SI)(R10*8), DX \
	VPBLENDVB	Y7, (DX), Y, Y0 \
	VMOVDQU	Y0, (DX) \
	VPERMQ	$0x4e, Y, Y1 \
	VPSHUFB	·tyInvA(SB), Y, Y0 \
	VPSHUFB	·tyInvB(SB), Y1, Y1 \
	VPOR	Y1, Y0, Y0 \
	VPMULLW	matrix_q16(R8), Y0, Y0 \
	MOVQ	trellisArgs_in+8*M(SI)(R10*8), DX \
	VPBLENDVB	Y7, (DX), Y0, Y0 \
	VMOVDQU	Y0, (DX)

// TREND is the end-of-block test after node N of the position: with the
// scores Y(LO) (half A) and Y(HI) (half B) of the node and E =
// e[n][ctx>>2] (CTX the context the node leaves, 4*(ctx-1)), the lanes
// where CE allows it and score + lambda*E < best take it as best and are
// recorded in U.
#define TREND(CTX, SA, SB, CE, U) \
	VPSRAD	$2, CTX, Y0 \
	VPERMD	(R13)(AX*1), Y0, Y0 \
	VPMULUDQ	trellisScratchY_lam(DI), Y0, Y1 \
	VPADDQ	SA, Y1, Y1 \
	VPSRLQ	$32, Y0, Y0 \
	VPMULUDQ	trellisScratchY_lam(DI), Y0, Y0 \
	VPADDQ	SB, Y0, Y0 \
	VPCMPGTQ	Y1, Y12, Y2 \
	VPCMPGTQ	Y0, Y13, Y3 \
	VPBLENDD	$0xaa, Y3, Y2, Y2 \
	VPAND	CE(DI), Y2, Y2 \
	VMOVDQU	Y2, U(BX) \
	VBLENDVPD	Y2, Y0, Y13, Y13 \
	VPSLLQ	$32, Y2, Y2 \
	VBLENDVPD	Y2, Y1, Y12, Y12

// ---------------------------------------------------------------------------
// func trellisModesAVX2(a *trellisArgs, w *trellisScratchY) uint32
//
// trellisModesAVX512 (trellis_amd64.s) with 256-bit registers: the
// trellises of the a.lanes <= 16 blocks run in groups of 8, one block per
// 32-bit lane, all lanes at the same position n (zigzag order) at the
// same time; the per-position branches of trellisQuantizeBlock become
// compares and blends.
//
// Requires 1 <= a.lanes <= 16 and a.in[m], a.out[m] set for m < a.lanes,
// a.ctx[m] <= 2 and a.first 0 or 1 (trellisSetup).
//
// Slots. Lane m (block 8g+m of group g) sits in dword slot 2m for m < 4
// and 2(m-4)+1 for m >= 4, so that the even dwords (VPMULUDQ/VPMULDQ) are
// lanes 0-3 ("half A", one per qword) and the odd ones lanes 4-7 ("half
// B", after VPSRLQ $32). A 64-bit compare (VPCMPGTQ) of each half gives
// qword masks that VPBLENDD $0xaa joins into a dword mask in slot order;
// the other way, VBLENDVPD (which reads bit 63 of each qword) takes a
// slot-order mask directly for half B and shifted left by 32 for half A.
//
// Prologue. The contexts are clamped to 2 (memory safety only: the callers
// pass 0..2). Each group's blocks are loaded into Y0-Y7 in slot order
// (zeros beyond a.lanes) and transposed (TR8x8W) into w.tv[j], 16 lanes
// of coefficient j (natural order), so that position n reads
// tv[kZigzag[n]]. The last position of each trellis (the largest n >=
// first with |in| > tq, else first-1, plus one below 15) comes from one
// pass over n for both groups (TRL). The initial scores of each lane are
// picked from a.score0 and a.best0 by context (VPERMD); score1 starts at
// maxCost instead of score0, which changes nothing (at the first
// position the score through node 1 equals the one through node 0, so
// node 0 is the predecessor either way) but lets the context of node 1
// start at 1 (see below).
//
// Forward pass, n = first..max(last) of the group. With j = kZigzag[n]
// and c = |in|+sharpen[j]: level0 = min(c*iq >> 17, 2047) and threshLevel
// the same with the rounding bias 1<<16 (uint32 arithmetic, as quantDiv);
// node 1 (level0+1) exists where threshLevel > level0. The distortion
// terms rdDistoMult*w[j]*(e^2-c^2), e = c-level*q, take 32-bit squares
// (exact, see trellisVecOK) and a VPMULDQ by 256*w[j]. Level costs
// (trellisLevelCost) come from registers while no level0 of the group
// exceeds 3, the common case: Y14 and Y15 hold 4*(ctx-1) of the contexts
// left by nodes 0 and 1 of the previous position (ctx0 = min(level0', 2)
// in -4, 0, 4; ctx1 = min(level0'+1, 2) in 0, 4, and 0 at the first
// position), so 4*(ctx-1)+level0 indexes the lo12/hi12 tables of
// trellisBandY (VPERMD), and lo0/hi0 by level0 where it is negative
// (ctx0 = 0, VBLENDVPS). Otherwise (trslow) the costs are gathered as
// trellisModesAVX512 does (the dword at levelFixedCosts[min(level0,
// 2046)] and at costs[band][ctx][min(level0, 66)], each holding the costs
// of both levels, fixed up for the clamps), stored to w.gtab as the
// lo12/hi12 entries (ctx1 at +64, DX), and looked up by the identity
// index. Then per half and node:
//   s0 = score0 + lambda*cost(ctx0, level), s1 = score1 + lambda*cost(ctx1, level)
//   prev = s1 < s0, next = min(s0, s1) + distortion
//   end of block: where level != 0, n <= last and next + lambda*E < best,
//   best takes it (node 0 first, then node 1; E = w.e[n][ctx], 0 at 15)
// score1 is maxCost where node 1 does not exist. level0, the prev masks
// and the end-of-block masks go to w.pos[n].
//
// Backtracking, n = max(last)..first: a lane starts at the last position
// where a node improved the best end of block (node 1 if it did there,
// else node 0), and from there takes the level of its node (level0, +1 on
// node 1, with the sign of in) and moves to its predecessor. The levels
// of each position go to w.wv[n] (8 words, slot order, zero off the path
// and outside first..max(last)), which TR8x8W turns into the zigzag-order
// levels of each slot. The dequantized coefficients are those in natural
// order (VPSHUFB) times q16. a.info[m] = (last non-zero position + 1) |
// (non-zero levels at n >= 1) << 8, the summary of trellisQuantizeBlock,
// whose block ends at the best end of block with a non-zero level.
//
// Registers of the forward pass: BX &w.pos[n], CX n, DX the ctx1 offset
// of the cost tables (0, or 64 for w.gtab), SI a.costs, DI w, R8 matrix,
// R9 &w.tv of the group, R11 &trellisConstY[n], R12 j, R13 a.ytab, R14 the
// cost tables of the position; Y8/Y9 score0, Y10/Y11 score1, Y12/Y13 best
// (half A/B), Y14/Y15 the contexts.
TEXT ·trellisModesAVX2(SB), NOSPLIT, $0-20
	MOVQ	a+0(FP), SI
	MOVQ	w+8(FP), DI
	VMOVDQU	trellisArgs_ctx(SI), X0
	VPMINUB	·tyK2b(SB), X0, X0
	VMOVDQU	X0, trellisScratchY_ctx(DI)
	VPBROADCASTQ	trellisArgs_lambda(SI), Y0
	VMOVDQU	Y0, trellisScratchY_lam(DI)
	MOVQ	trellisArgs_first(SI), AX
	MOVQ	AX, trellisScratchY_first(DI)
	MOVQ	trellisArgs_lanes(SI), AX
	MOVQ	AX, trellisScratchY_lanes(DI)
	MOVQ	$0, trellisScratchY_nz(DI)

	// The blocks of each group, transposed into w.tv.
	LEAQ	·tyZero(SB), R14
	XORL	R10, R10

trtv:
	MOVQ	trellisScratchY_lanes(DI), CX
	SUBQ	R10, CX
	TRLOAD(0, Y0)
	TRLOAD(1, Y2)
	TRLOAD(2, Y4)
	TRLOAD(3, Y6)
	TRLOAD(4, Y1)
	TRLOAD(5, Y3)
	TRLOAD(6, Y5)
	TRLOAD(7, Y7)
	TR8x8W
	TRSTV(0, Y8, X8)
	TRSTV(1, Y9, X9)
	TRSTV(2, Y10, X10)
	TRSTV(3, Y11, X11)
	TRSTV(4, Y12, X12)
	TRSTV(5, Y13, X13)
	TRSTV(6, Y14, X14)
	TRSTV(7, Y15, X15)
	ADDQ	$8, R10
	CMPQ	R10, $16
	JGE	trlast
	CMPQ	R10, trellisScratchY_lanes(DI)
	JLT	trtv

trlast:
	// Last positions of the 16 lanes: Y13 = the largest n+1 with
	// |in| > tq (n >= first), then max(min(Y13, 15), first).
	MOVQ	trellisArgs_tq(SI), AX
	INCL	AX
	VMOVD	AX, X14
	VPBROADCASTW	X14, Y14
	VPCMPEQW	Y15, Y15, Y15
	VPXOR	Y13, Y13, Y13
	MOVQ	trellisScratchY_first(DI), AX
	LEAL	1(AX), DX
	VMOVD	DX, X12
	VPBROADCASTW	X12, Y12
	TESTQ	AX, AX
	JNZ	trlast1
	TRL(0)

trlast1:
	TRL(1)
	TRL(4)
	TRL(8)
	TRL(5)
	TRL(2)
	TRL(3)
	TRL(6)
	TRL(9)
	TRL(12)
	TRL(13)
	TRL(10)
	TRL(7)
	TRL(11)
	TRL(14)
	TRL(15)
	VPMINUW	·tyK15w(SB), Y13, Y13
	VMOVD	AX, X12
	VPBROADCASTW	X12, Y12
	VPMAXUW	Y12, Y13, Y13
	VMOVDQU	Y13, trellisScratchY_lastw(DI)
	XORL	R10, R10

trgroup:
	// Group R10/8: its last positions (dwords) and their maximum.
	MOVQ	R10, trellisScratchY_g(DI)
	MOVQ	a+0(FP), SI
	VPMOVZXWD	trellisScratchY_lastw(DI)(R10*2), Y0
	VMOVDQU	Y0, trellisScratchY_lastd(DI)
	VPCMPEQW	X1, X1, X1
	VPXOR	trellisScratchY_lastw(DI)(R10*2), X1, X0
	VPHMINPOSUW	X0, X0
	VMOVD	X0, AX
	NOTL	AX
	MOVWLZX	AX, AX
	MOVQ	AX, trellisScratchY_maxLast(DI)

	// Contexts (4*(ctx-1), slot order) and initial scores (by context:
	// VPERMD on the qwords 2c, 2c+1 of a.score0 and a.best0).
	VPMOVZXBD	trellisScratchY_ctx(DI)(R10*1), Y0
	VMOVDQU	·tySlotLane(SB), Y1
	VPERMD	Y0, Y1, Y14
	VPSLLD	$2, Y14, Y14
	VPSUBD	·tyK4(SB), Y14, Y14
	VPXOR	Y15, Y15, Y15
	VPMOVZXBQ	trellisScratchY_ctx(DI)(R10*1), Y0
	VPMOVZXBQ	trellisScratchY_ctx+4(DI)(R10*1), Y1
	VPSLLQ	$1, Y0, Y0
	VPSHUFD	$0xa0, Y0, Y0
	VPADDD	·tyQIdx(SB), Y0, Y0
	VPSLLQ	$1, Y1, Y1
	VPSHUFD	$0xa0, Y1, Y1
	VPADDD	·tyQIdx(SB), Y1, Y1
	VPERMD	trellisArgs_score0(SI), Y0, Y8
	VPERMD	trellisArgs_score0(SI), Y1, Y9
	VPERMD	trellisArgs_best0(SI), Y0, Y12
	VPERMD	trellisArgs_best0(SI), Y1, Y13
	VMOVDQU	·tyMaxCost(SB), Y10
	VMOVDQU	Y10, Y11

	MOVQ	trellisArgs_mtx(SI), R8
	MOVQ	trellisArgs_ytab(SI), R13
	MOVQ	trellisArgs_costs(SI), SI
	LEAQ	trellisScratchY_tv(DI)(R10*2), R9
	MOVQ	trellisScratchY_first(DI), CX
	IMUL3Q	$trellisPosY__size, CX, BX
	LEAQ	trellisScratchY_pos(DI)(BX*1), BX
	IMUL3Q	$trellisPosConstY__size, CX, R11
	LEAQ	·trellisConstY(SB), AX
	ADDQ	AX, R11

trfwd:
	// Levels and distortions.
	MOVL	trellisPosConstY_j(R11), R12
	MOVQ	R12, AX
	SHLQ	$5, AX
	VPMOVSXWD	(R9)(AX*1), Y0
	VPABSD	Y0, Y0
	VPBROADCASTD	matrix_sharpen(R8)(R12*4), Y1
	VPADDD	Y1, Y0, Y0 // c
	VPBROADCASTD	matrix_iq(R8)(R12*4), Y1
	VPMULLD	Y1, Y0, Y1
	VPSRLD	$17, Y1, Y2
	VPMINUD	·tyK2047(SB), Y2, Y2 // level0
	VPADDD	·tyK65536(SB), Y1, Y1
	VPSRLD	$17, Y1, Y1
	VPMINUD	·tyK2047(SB), Y1, Y1 // threshLevel
	VPSUBD	Y2, Y1, Y1 // 1 where node 1 exists
	VPBROADCASTD	matrix_q(R8)(R12*4), Y3
	VPMULLD	Y3, Y2, Y4
	VPSUBD	Y4, Y0, Y4 // e0 = c - level0*q
	VPSUBD	Y3, Y4, Y3 // e1 = e0 - q
	VPMULLD	Y0, Y0, Y0
	VPMULLD	Y4, Y4, Y4
	VPSUBD	Y0, Y4, Y4 // d0 = e0^2 - c^2
	VPMULLD	Y3, Y3, Y3
	VPSUBD	Y0, Y3, Y3 // d1 = e1^2 - c^2
	VMOVDQU	Y2, trellisPosY_l0(BX)

	// Masks: nx where node 1 does not exist, ce0 (ce1) where node 0
	// (node 1) may end the block: a non-zero level at n <= last.
	VPXOR	Y0, Y0, Y0
	VPCMPEQD	Y0, Y1, Y1
	VMOVDQU	Y1, trellisScratchY_nx(DI)
	VMOVDQU	trellisScratchY_lastd(DI), Y5
	VPCMPGTD	trellisPosConstY_nm1(R11), Y5, Y5
	VPANDN	Y5, Y1, Y6
	VMOVDQU	Y6, trellisScratchY_ce1(DI)
	VPCMPEQD	Y0, Y2, Y6
	VPANDN	Y5, Y6, Y6
	VMOVDQU	Y6, trellisScratchY_ce0(DI)

	// Level costs: in registers while every level0 is <= 3.
	MOVL	trellisPosConstY_band(R11), R14
	ADDQ	R13, R14
	VPCMPGTD	·tyK3(SB), Y2, Y0
	VPTEST	Y0, Y0
	JNZ	trslow
	VPADDD	Y2, Y14, Y14 // 4*(ctx0-1) + level0
	VPADDD	Y2, Y15, Y15
	XORL	DX, DX

trlook:
	VPERMD	trellisBandY_lo12(R14), Y14, Y0
	VPERMD	trellisBandY_lo0(R14), Y2, Y1
	VBLENDVPS	Y14, Y1, Y0, Y0 // cost(ctx0, level0)
	VPERMD	trellisBandY_lo12(R14)(DX*1), Y15, Y1 // cost(ctx1, level0)

	// Node 0, half A, then half B (Y5 and Y0 its scores).
	VPMULUDQ	trellisScratchY_lam(DI), Y0, Y5
	VPADDQ	Y8, Y5, Y5
	VPMULUDQ	trellisScratchY_lam(DI), Y1, Y6
	VPADDQ	Y10, Y6, Y6
	VPCMPGTQ	Y6, Y5, Y7
	VBLENDVPD	Y7, Y6, Y5, Y5
	VPMULDQ	trellisPosConstY_w(R11), Y4, Y6
	VPADDQ	Y6, Y5, Y5
	VPSRLQ	$32, Y0, Y0
	VPSRLQ	$32, Y1, Y1
	VPSRLQ	$32, Y4, Y4
	VPMULUDQ	trellisScratchY_lam(DI), Y0, Y0
	VPADDQ	Y9, Y0, Y0
	VPMULUDQ	trellisScratchY_lam(DI), Y1, Y1
	VPADDQ	Y11, Y1, Y1
	VPCMPGTQ	Y1, Y0, Y6
	VBLENDVPD	Y6, Y1, Y0, Y0
	VPMULDQ	trellisPosConstY_w(R11), Y4, Y4
	VPADDQ	Y4, Y0, Y0
	VPBLENDD	$0xaa, Y6, Y7, Y7
	VMOVDQU	Y7, trellisPosY_p0(BX)

	// The costs of level0+1, then the contexts of the next position:
	// 4*(min(level0, 2)-1) and 4*(min(level0+1, 2)-1).
	VPERMD	trellisBandY_hi12(R14), Y14, Y1
	VPERMD	trellisBandY_hi0(R14), Y2, Y4
	VBLENDVPS	Y14, Y4, Y1, Y1 // cost(ctx0, level0+1)
	VPERMD	trellisBandY_hi12(R14)(DX*1), Y15, Y4 // cost(ctx1, level0+1)
	VPSLLD	$2, Y2, Y2
	VPMINUD	·tyK8(SB), Y2, Y14
	VPSUBD	·tyK4(SB), Y14, Y14
	VPMINUD	·tyK4(SB), Y2, Y15

	// Node 1, half A (score to Y10), then half B (Y11); score0 takes the
	// scores of node 0.
	VPMULUDQ	trellisScratchY_lam(DI), Y1, Y2
	VPADDQ	Y8, Y2, Y2
	VPMULUDQ	trellisScratchY_lam(DI), Y4, Y6
	VPADDQ	Y10, Y6, Y6
	VPCMPGTQ	Y6, Y2, Y7
	VBLENDVPD	Y7, Y6, Y2, Y2
	VPMULDQ	trellisPosConstY_w(R11), Y3, Y6
	VPADDQ	Y6, Y2, Y10
	VMOVDQU	Y5, Y8
	VPSRLQ	$32, Y1, Y1
	VPSRLQ	$32, Y4, Y4
	VPSRLQ	$32, Y3, Y3
	VPMULUDQ	trellisScratchY_lam(DI), Y1, Y1
	VPADDQ	Y9, Y1, Y1
	VPMULUDQ	trellisScratchY_lam(DI), Y4, Y4
	VPADDQ	Y11, Y4, Y4
	VPCMPGTQ	Y4, Y1, Y6
	VBLENDVPD	Y6, Y4, Y1, Y1
	VPMULDQ	trellisPosConstY_w(R11), Y3, Y3
	VPADDQ	Y3, Y1, Y11
	VMOVDQU	Y0, Y9
	VPBLENDD	$0xaa, Y6, Y7, Y7
	VMOVDQU	Y7, trellisPosY_p1(BX)

	// End of block after node 0, then after node 1; score1 is maxCost
	// where node 1 does not exist.
	MOVL	trellisPosConstY_e(R11), AX
	TREND(Y14, Y8, Y9, trellisScratchY_ce0, trellisPosY_u0)
	TREND(Y15, Y10, Y11, trellisScratchY_ce1, trellisPosY_u1)
	VMOVDQU	trellisScratchY_nx(DI), Y0
	VBLENDVPD	Y0, ·tyMaxCost(SB), Y11, Y11
	VPSLLQ	$32, Y0, Y0
	VBLENDVPD	Y0, ·tyMaxCost(SB), Y10, Y10

	ADDQ	$trellisPosY__size, BX
	ADDQ	$trellisPosConstY__size, R11
	INCQ	CX
	CMPQ	CX, trellisScratchY_maxLast(DI)
	JLE	trfwd
	JMP	trback

trslow:
	// Gathered costs: Y5 = levelFixedCosts[l] | levelFixedCosts[l+1]<<16
	// (l = min(level0, 2046)), Y7 and Y6 the same of costs[band][ctx0]
	// and [ctx1] (l = min(level0, 66)); from level0 = 2047 (67) on, both
	// halves take the high one.
	LEAQ	·levelFixedCosts(SB), AX
	VPMINUD	·tyK2046(SB), Y2, Y0
	VPCMPEQD	Y1, Y1, Y1
	VPGATHERDD	Y1, (AX)(Y0*2), Y5
	VPCMPGTD	·tyK2046(SB), Y2, Y1
	VPSHUFB	·tyDupHi(SB), Y5, Y0
	VPBLENDVB	Y1, Y0, Y5, Y5
	MOVL	trellisPosConstY_costs(R11), AX
	ADDQ	SI, AX
	VPMINUD	·tyK66(SB), Y2, Y6
	VPADDD	·tyK4(SB), Y14, Y0
	VPMULLD	·tyK17(SB), Y0, Y0 // 68*ctx0
	VPADDD	Y6, Y0, Y0
	VPCMPEQD	Y1, Y1, Y1
	VPGATHERDD	Y1, (AX)(Y0*2), Y7
	VPADDD	·tyK4(SB), Y15, Y0
	VPMULLD	·tyK17(SB), Y0, Y0
	VPADDD	Y6, Y0, Y0
	VPCMPEQD	Y1, Y1, Y1
	VPGATHERDD	Y1, (AX)(Y0*2), Y6
	VPCMPGTD	·tyK66(SB), Y2, Y1
	VPSHUFB	·tyDupHi(SB), Y7, Y0
	VPBLENDVB	Y1, Y0, Y7, Y7
	VPSHUFB	·tyDupHi(SB), Y6, Y0
	VPBLENDVB	Y1, Y0, Y6, Y6

	// The four costs to w.gtab, at the offsets of lo12 and hi12 (ctx0)
	// and 64 bytes further (ctx1).
	VPAND	·tyKFFFF(SB), Y5, Y0
	VPSRLD	$16, Y5, Y5
	VPAND	·tyKFFFF(SB), Y7, Y1
	VPADDD	Y0, Y1, Y1
	VMOVDQU	Y1, trellisScratchY_gtab+64(DI)
	VPSRLD	$16, Y7, Y7
	VPADDD	Y5, Y7, Y7
	VMOVDQU	Y7, trellisScratchY_gtab+96(DI)
	VPAND	·tyKFFFF(SB), Y6, Y1
	VPADDD	Y0, Y1, Y1
	VMOVDQU	Y1, trellisScratchY_gtab+128(DI)
	VPSRLD	$16, Y6, Y6
	VPADDD	Y5, Y6, Y6
	VMOVDQU	Y6, trellisScratchY_gtab+160(DI)
	LEAQ	trellisScratchY_gtab(DI), R14
	MOVL	$64, DX
	VMOVDQU	·tyIota(SB), Y14
	VMOVDQU	Y14, Y15
	JMP	trlook

trback:
	// Backtracking: Y8 the lanes on their path, Y9 their node (-1: node
	// 1).
	VPXOR	Y0, Y0, Y0
	VMOVDQU	Y0, trellisScratchY_wv+0(DI)
	VMOVDQU	Y0, trellisScratchY_wv+32(DI)
	VMOVDQU	Y0, trellisScratchY_wv+64(DI)
	VMOVDQU	Y0, trellisScratchY_wv+96(DI)
	VMOVDQU	Y0, trellisScratchY_wv+128(DI)
	VMOVDQU	Y0, trellisScratchY_wv+160(DI)
	VMOVDQU	Y0, trellisScratchY_wv+192(DI)
	VMOVDQU	Y0, trellisScratchY_wv+224(DI)
	VPXOR	Y8, Y8, Y8
	VPXOR	Y9, Y9, Y9
	DECQ	CX
	SUBQ	$trellisPosY__size, BX
	SUBQ	$trellisPosConstY__size, R11

trbloop:
	VMOVDQU	trellisPosY_u0(BX), Y0
	VPOR	trellisPosY_u1(BX), Y0, Y0
	VPANDN	Y0, Y8, Y1 // the lanes whose path ends here
	VBLENDVPS	Y1, trellisPosY_u1(BX), Y9, Y9
	VPOR	Y1, Y8, Y8
	VMOVDQU	trellisPosY_l0(BX), Y2
	VPSUBD	Y9, Y2, Y2
	MOVL	trellisPosConstY_j(R11), AX
	SHLQ	$5, AX
	VPMOVSXWD	(R9)(AX*1), Y3
	VPSRAD	$31, Y3, Y3
	VPXOR	Y3, Y2, Y2
	VPSUBD	Y3, Y2, Y2
	VPAND	Y8, Y2, Y2
	VPACKSSDW	Y2, Y2, Y2
	VPERMQ	$0x08, Y2, Y2
	MOVQ	CX, AX
	SHLQ	$4, AX
	VMOVDQU	X2, trellisScratchY_wv(DI)(AX*1)
	VMOVDQU	trellisPosY_p0(BX), Y4
	VBLENDVPS	Y9, trellisPosY_p1(BX), Y4, Y4
	VBLENDVPS	Y8, Y4, Y9, Y9
	SUBQ	$trellisPosY__size, BX
	SUBQ	$trellisPosConstY__size, R11
	DECQ	CX
	CMPQ	CX, trellisScratchY_first(DI)
	JGE	trbloop

	// Levels of each slot (rows [wv[r] | wv[r+8]] transposed), out.
	VMOVDQU	trellisScratchY_wv+0(DI), X0
	VINSERTI128	$1, trellisScratchY_wv+128(DI), Y0, Y0
	VMOVDQU	trellisScratchY_wv+16(DI), X1
	VINSERTI128	$1, trellisScratchY_wv+144(DI), Y1, Y1
	VMOVDQU	trellisScratchY_wv+32(DI), X2
	VINSERTI128	$1, trellisScratchY_wv+160(DI), Y2, Y2
	VMOVDQU	trellisScratchY_wv+48(DI), X3
	VINSERTI128	$1, trellisScratchY_wv+176(DI), Y3, Y3
	VMOVDQU	trellisScratchY_wv+64(DI), X4
	VINSERTI128	$1, trellisScratchY_wv+192(DI), Y4, Y4
	VMOVDQU	trellisScratchY_wv+80(DI), X5
	VINSERTI128	$1, trellisScratchY_wv+208(DI), Y5, Y5
	VMOVDQU	trellisScratchY_wv+96(DI), X6
	VINSERTI128	$1, trellisScratchY_wv+224(DI), Y6, Y6
	VMOVDQU	trellisScratchY_wv+112(DI), X7
	VINSERTI128	$1, trellisScratchY_wv+240(DI), Y7, Y7
	TR8x8W
	MOVQ	a+0(FP), SI
	MOVQ	trellisScratchY_g(DI), R10
	MOVQ	trellisArgs_mtx(SI), R8
	MOVQ	trellisScratchY_lanes(DI), R13
	SUBQ	R10, R13 // the blocks of the group
	MOVQ	$-1, R12
	XORL	R11, R11
	MOVQ	trellisScratchY_first(DI), AX
	SHLQ	$5, AX
	LEAQ	·tyFirstMask(SB), DX
	VMOVDQU	(DX)(AX*1), Y7
	VPXOR	Y6, Y6, Y6
	TROUT(0, Y8)
	CMPQ	R13, $1
	JLE	troutdone
	TROUT(1, Y10)
	CMPQ	R13, $2
	JLE	troutdone
	TROUT(2, Y12)
	CMPQ	R13, $3
	JLE	troutdone
	TROUT(3, Y14)
	CMPQ	R13, $4
	JLE	troutdone
	TROUT(4, Y9)
	CMPQ	R13, $5
	JLE	troutdone
	TROUT(5, Y11)
	CMPQ	R13, $6
	JLE	troutdone
	TROUT(6, Y13)
	CMPQ	R13, $7
	JLE	troutdone
	TROUT(7, Y15)

troutdone:
	MOVQ	R10, CX
	SHLQ	CX, R11
	ORQ	R11, trellisScratchY_nz(DI)
	ADDQ	$8, R10
	CMPQ	R10, $16
	JGE	trdone
	CMPQ	R10, trellisScratchY_lanes(DI)
	JLT	trgroup

trdone:
	MOVQ	trellisScratchY_nz(DI), AX
	MOVQ	trellisScratchY_lanes(DI), CX
	MOVL	$1, DX
	SHLL	CX, DX
	DECL	DX
	ANDL	DX, AX
	MOVL	AX, ret+16(FP)
	VZEROUPPER
	RET
