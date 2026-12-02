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

#include "go_asm.h"
#include "textflag.h"

// Instructions the Go arm64 assembler has no form for: the vector-by-
// element multiplies, as raw encodings (each checked against clang's
// encoding of the instruction in the comment). d, n, m are vector register
// numbers, i the 32-bit element index of Vm.
#define ELEM(op, d, n, m, i) WORD $((op) | (((i)&1)<<21) | ((m)<<16) | (((i)>>1)<<11) | ((n)<<5) | (d))
// MUL Vd.4S, Vn.4S, Vm.S[i]
#define MUL4SE(d, n, m, i) ELEM(0x4F808000, d, n, m, i)
// MLA Vd.4S, Vn.4S, Vm.S[i]
#define MLA4SE(d, n, m, i) ELEM(0x6F800000, d, n, m, i)
// SMULL Vd.2D, Vn.2S, Vm.S[i] and SMULL2 Vd.2D, Vn.4S, Vm.S[i]
#define SMULLE(d, n, m, i) ELEM(0x0F80A000, d, n, m, i)
#define SMULL2E(d, n, m, i) ELEM(0x4F80A000, d, n, m, i)
// UMULL Vd.2D, Vn.2S, Vm.S[i] and UMULL2
#define UMULLE(d, n, m, i) ELEM(0x2F80A000, d, n, m, i)
#define UMULL2E(d, n, m, i) ELEM(0x6F80A000, d, n, m, i)
// UMLAL Vd.2D, Vn.2S, Vm.S[i] and UMLAL2
#define UMLALE(d, n, m, i) ELEM(0x2F802000, d, n, m, i)
#define UMLAL2E(d, n, m, i) ELEM(0x6F802000, d, n, m, i)
// SMLAL Vd.2D, Vn.2S, Vm.S[i] and SMLAL2
#define SMLALE(d, n, m, i) ELEM(0x0F802000, d, n, m, i)
#define SMLAL2E(d, n, m, i) ELEM(0x4F802000, d, n, m, i)

// kInvZigzag as uint16 (the zigzag position of each coefficient index),
// the same plus one as bytes (the last-position scan), and the bits of the
// 4 lanes of a group (the non-zero mask).
DATA ·trnInvZZ+0(SB)/8, $0x0006000500010000
DATA ·trnInvZZ+8(SB)/8, $0x000c000700040002
DATA ·trnInvZZ+16(SB)/8, $0x000d000b00080003
DATA ·trnInvZZ+24(SB)/8, $0x000f000e000a0009
GLOBL ·trnInvZZ(SB), RODATA|NOPTR, $32
DATA ·trnIdx+0(SB)/8, $0x0d08050307060201
DATA ·trnIdx+8(SB)/8, $0x100f0b0a0e0c0904
GLOBL ·trnIdx(SB), RODATA|NOPTR, $16
DATA ·trnBits+0(SB)/8, $0x0000000200000001
DATA ·trnBits+8(SB)/8, $0x0000000800000004
GLOBL ·trnBits(SB), RODATA|NOPTR, $16

// TRNLANE prepares a block of the group (natural order, at P) in the
// registers of its lane for the transposing stores: CLO/CHI get
// |in|+sharpen at positions 0-7 and 8-15 (zigzag order), zero beyond the
// last position of the block, SLO/SHI the signs (-1 where in < 0). R11
// becomes the largest last position so far. Constants: V0-V1 sharpen16,
// V2 tq, V3 the scan index (trnIdx), V4-V5 trnInvZZ, V6-V7 zigzagTBL, R5
// first, R10 15. Scratch: R9, V8-V13.
//
// The last position is libwebp's: the largest n >= first with
// in[kZigzag[n]]^2 > q[1]^2/4, that is |in| > tq, plus one unless it is
// 15; first when there is none. UMAXV of the scan index masked by
// |in| > tq is that n plus one. Position 0 needs no mask when first is 1:
// alone above tq it gives 1, which is first, as no position at all does.
#define TRNLANE(P, CLO, CHI, SLO, SHI) \
	VLD1	(P), [V8.H8, V9.H8] \
	VABS	V8.H8, V10.H8 \
	VABS	V9.H8, V11.H8 \
	VCMHI	V2.H8, V10.H8, V12.H8 \
	VCMHI	V2.H8, V11.H8, V13.H8 \
	VUZP1	V13.B16, V12.B16, V12.B16 \
	VAND	V3.B16, V12.B16, V12.B16 \
	VUMAXV	V12.B16, V12 \
	FMOVS	F12, R9 \
	CMP	$15, R9 \
	CSEL	HI, R10, R9, R9 \
	CMP	$0, R9 \
	CSEL	EQ, R5, R9, R9 \
	CMP	R9, R11 \
	CSEL	LT, R9, R11, R11 \
	VADD	V0.H8, V10.H8, V10.H8 \
	VADD	V1.H8, V11.H8, V11.H8 \
	VDUP	R9, V12.H8 \
	VCMHS	V4.H8, V12.H8, V13.H8 \
	VCMHS	V5.H8, V12.H8, V12.H8 \
	VAND	V13.B16, V10.B16, V10.B16 \
	VAND	V12.B16, V11.B16, V11.B16 \
	VSSHR	$15, V8.H8, V8.H8 \
	VSSHR	$15, V9.H8, V9.H8 \
	VTBL	V6.B16, [V10.B16, V11.B16], CLO \
	VTBL	V7.B16, [V10.B16, V11.B16], CHI \
	VTBL	V6.B16, [V8.B16, V9.B16], SLO \
	VTBL	V7.B16, [V8.B16, V9.B16], SHI

// TRNDEAD clears CLO and CHI, the c of lane K, when the lane is beyond
// a.lanes: its all-zero block still has c = sharpen, which may quantize
// to a non-zero level.
#define TRNDEAD(K, CLO, CHI) \
	ADD	$K, R7, R9 \
	CMP	R6, R9 \
	BLT	3(PC) \
	VEOR	CLO, CLO, CLO \
	VEOR	CHI, CHI, CHI

// TRNINIT sets lane K of the initial state from the context of block m0+K
// (0 for the lanes beyond a.lanes): score0 (in SC.D[I]) and the best
// score (in BS.D[I]) from a.score0 and a.best0, 32*ctx in every byte of
// V16.S[K].
#define TRNINIT(K, SC, BS, I) \
	MOVBU	K(R12), R9 \
	ADD	$K, R7, R10 \
	CMP	R6, R10 \
	CSEL	LT, R9, ZR, R9 \
	MOVD	(R13)(R9<<3), R10 \
	VMOV	R10, SC.D[I] \
	MOVD	(R14)(R9<<3), R10 \
	VMOV	R10, BS.D[I] \
	MUL	R15, R9, R9 \
	VMOV	R9, V16.S[K]

// TRNSLOW looks the costs of lane K up in memory (the slow path of the
// forward pass): A = table[ctx0] and B = table[ctx1] at level0, both plus
// the fixed costs, packed as in the fast path, into V2.S[K] and V3.S[K].
// The dwords are read at min(level0, 2046) in levelFixedCosts and at
// min(level0, 66) in the tables, whose high halves are the costs of
// level0 when level0 is 2047 (fixed costs) or above 66 (the tables stop at
// 67); the low halves are then replaced. R10 is the cost tables of the
// band, R23 levelFixedCosts.
#define TRNSLOW(K) \
	VMOV	V28.S[K], R15 \
	VMOV	V16.S[K], R16 \
	UBFX	$5, R16, $3, R16 \
	MOVD	$2046, R17 \
	CMP	R17, R15 \
	CSEL	LO, R15, R17, R17 \
	ADD	R17<<1, R23, R17 \
	MOVWU	(R17), R17 \
	LSR	$16, R17, R19 \
	ORR	R19<<16, R19, R19 \
	CSEL	HI, R19, R17, R17 \
	MOVD	$const_trnTableBytes, R20 \
	MADD	R20, R10, R16, R20 \
	MOVD	$66, R21 \
	CMP	R21, R15 \
	CSEL	LO, R15, R21, R21 \
	ADD	R21<<1, R20, R22 \
	MOVWU	(R22), R22 \
	LSR	$16, R22, R24 \
	ORR	R24<<16, R24, R24 \
	CSEL	HI, R24, R22, R22 \
	CMP	$2, R16 \
	MOVD	$const_trnTableBytes, R24 \
	CSEL	LO, R24, ZR, R24 \
	ADD	R24, R20, R20 \
	ADD	R21<<1, R20, R20 \
	MOVWU	(R20), R20 \
	LSR	$16, R20, R24 \
	ORR	R24<<16, R24, R24 \
	CMP	$66, R15 \
	CSEL	HI, R24, R20, R20 \
	ADD	R17, R22, R22 \
	ADD	R17, R20, R20 \
	VMOV	R22, V2.S[K] \
	VMOV	R20, V3.S[K]

// TRNOUT writes lane K of the group (block m0+K) when it is one of the
// a.lanes blocks: its levels ZLO/ZHI (zigzag order) to a.out[m0+K] and
// its dequantized coefficients NLO/NHI (natural order) to a.in[m0+K],
// position 0 left alone when first is 1.
#define TRNOUT(K, OFF, ZLO, NLO, FZLO, FZHI, FNLO, FNHI) \
	ADD	$K, R7, R9 \
	CMP	R6, R9 \
	BGE	8(PC) \
	MOVD	OFF(R12), R10 \
	MOVD	OFF(R13), R15 \
	CBZ	R5, 3(PC) \
	VLD1	(R10), ZLO.H[0] \
	VLD1	(R15), NLO.H[0] \
	FSTPQ	(FZLO, FZHI), (R10) \
	FSTPQ	(FNLO, FNHI), (R15)

// ---------------------------------------------------------------------------
// func trellisModesNEON(a *trellisArgs, w *trellisScratch) uint32
//
// trellisQuantizeBlock (quant.go) run on a.lanes <= 16 blocks, 4 at a
// time side by side: lane k of the vectors is the trellis of block
// a.in[m0+k] (context a.ctx[m0+k]) of the group m0 = 0, 4, 8, 12. The
// blocks share the coefficient type (first position a.first), the
// quantizer, lambda and the probabilities, so every lane looks at the same
// position n (zigzag order) at the same time and only the data differ;
// the per-position branches of the Go code become masks. The callers are
// the 10 intra4 candidates of a sub-block and the blocks of a diagonal of
// the 4 intra16 candidates. The lanes beyond a.lanes run an all-zero block
// (c = 0) and write nothing but a.info (0) up to a.info[15].
//
// Requires 1 <= a.lanes <= 16, a.in[m] and a.out[m] set and a.ctx[m] <= 2
// for m < a.lanes, and the exactness conditions of trellisSetup
// (trellisVecOK, 0 <= lambda < 2^31). Then every per-position quantity
// fits in a 32-bit lane: c = |in|+sharpen <= 45768, c*iq < 2^32, the
// squared errors and their differences in int32, every levelCost entry
// is at most 11*1792 = 19712 (9 tree bits and the 2 of costBase, at most
// 1792 each) and every levelFixedCosts entry at most 7761. The scores are
// 64-bit, two lanes per register: half L (lanes 0, 1) and half H (2, 3).
//
// What the blocks share at position n comes from a.mtx.trellis[n] (q, iq
// and rdDistoMult*kWeightTrellis at j = kZigzag[n], the offsets of the
// cost tables of band encBands[n] and of the end-of-block costs after n)
// and, per call, w.e[band][ctx] = bitCost(0, probas[band][ctx][0]), the
// cost E of ending the block after a level of context ctx, taken from
// band encBands[n+1] (from the zero entry w.e[numBands] at n = 15).
//
// Per group, the 4 blocks are transposed into w.c and w.s (TRNLANE, then
// VST4), position by position, with c set to 0 beyond the last position of
// each block (so that a lane past its last position has level0 = 0, no
// node 1, and cannot end its block there), and the forward pass runs from
// first to the largest last position of the group. With c in a lane:
//   t = c*iq, level0 = min(t >> 17, 2047), node 1 (level0+1) exists where
//   bit 16 of t is set and level0 < 2047 (the rounding bias 1 << 16 of
//   threshLevel carries into bit 17 then); d_m = e_m^2 - c^2 with e0 =
//   c - level0*q, e1 = e0 - q (32-bit, exact).
// The level costs of both nodes come packed, the cost of level0 in the
// low and of level0+1 in the high half of a dword: F from levelFixedCosts,
// A after node 0 from the table of its context ctx0, B after node 1 from
// that of ctx1 = min(ctx0+1, 2) (never 0, as the tables of a node 1 are
// those of a level >= 1). While every level0 of the position is <= 14 (all
// but a few positions), they are TBL lookups in registers: V0-V1 hold
// levelFixedCosts[0..15], V2-V7 entries 0..15 of the three tables of the
// band, and the byte index of a lane is 32*ctx + 2*level0 + 0..3 (TBL
// covers tables 0-1, TBX with the index less 32 tables 1-2 for ctx0, TBL
// tables 1-2 for ctx1). Otherwise every lane reads its dwords from memory
// (TRNSLOW). Then A' = A+F and B' = B+F, and per node m:
//   prev = score1 + lambda*B'_m < score0 + lambda*A'_m, that is
//          lambda*(A'_m - B'_m) > score1 - score0 (the halves of A'-B' are
//          exact int16 differences)
//   next_m = (prev ? score1 : score0) + lambda*(prev ? B'_m : A'_m) + w*d_m
//   end of block: where level != 0 (d0 < 0 exactly then, since level0*q
//   <= c) or node 1 exists, next_m + lambda*E[n][min(level, 2)] < best
//   makes it the best end, at position n on node m (node 0 first)
// score1 becomes maxCost where node 1 does not exist. At the first
// position score1 is maxCost too instead of score0 (and the context of
// node 1 any): both make prev 0 there. level0 and the prev masks of each
// position go to w.rec for the backtracking.
//
// Backtracking, positions max(last)..first: lanes with n <= BN (the
// position of their best end, -1 if none) take the level of their current
// node (level0 + 1 on node 1, signed), then move to its predecessor. The
// levels go to w.zz (by position) and w.nat (by coefficient index), which
// VLD4 transposes back into blocks; the dequantized coefficients are those
// of w.nat times q16. a.info[m] = (BN+1) | (non-zero levels at n >= 1) << 8.
//
// Registers of the forward pass: R2 a.costs, R3 a.mtx, R5 first, R6
// a.lanes, R7 m0, R8 the result, R9 n, R10 the cost tables of the band,
// R11 max(last), R12 &a.mtx.trellis[n], R13 &w.c[n], R14 &w.rec[n], R26
// &w.e. V0-V1 levelFixedCosts[0..15], V2-V7 the cost tables of the band
// (then scratch), V8/V9 score0 (halves L/H), V10/V11 score1, V12/V13
// best, V14 BN, V15 the node of the best end (-1 for node 1), V16 32*ctx0
// in every byte (the context left by node 0 of the previous position),
// V17 {lambda, 0x02020202}, V18 0x03020100, V19 0xffff, V20 1 << 16, V21
// maxCost, V22 0x20202020, V23 2, V24 a.mtx.trellis[n], V25 the
// end-of-block costs; the others scratch.
TEXT ·trellisModesNEON(SB), NOSPLIT, $0-20
	MOVD	a+0(FP), R0
	MOVD	w+8(FP), R1
	MOVD	trellisArgs_costs(R0), R2
	MOVD	trellisArgs_mtx(R0), R3
	MOVD	trellisArgs_lambda(R0), R4
	MOVD	trellisArgs_first(R0), R5
	MOVD	trellisArgs_lanes(R0), R6

	// The end-of-block costs by band, w.e.
	MOVD	trellisArgs_probas(R0), R13
	MOVD	$·entropyCost(SB), R12
	ADD	$trellisScratch_e, R1, R26
	MOVD	R26, R14
	MOVD	$const_numBands, R15

trneob:
	MOVBU	(R13), R19
	MOVHU	(R12)(R19<<1), R19
	MOVBU	const_numProbas(R13), R20
	MOVHU	(R12)(R20<<1), R20
	MOVBU	(2*const_numProbas)(R13), R21
	MOVHU	(R12)(R21<<1), R21
	ORR	R20<<16, R19, R19
	ORR	R21<<32, R19, R19
	ORR	R21<<48, R19, R19
	MOVD.P	R19, 8(R14)
	ADD	$(const_numCtx*const_numProbas), R13
	SUB	$1, R15
	CBNZ	R15, trneob
	MOVD	ZR, (R14)

	MOVD	ZR, R7 // m0
	MOVD	ZR, R8

trngroup:
	// The blocks of the group (w.zero for the lanes beyond a.lanes).
	ADD	$trellisScratch_zero, R1, R16
	ADD	$trellisArgs_in, R0, R17
	ADD	R7<<3, R17, R17
	MOVD	(R17), R19
	MOVD	8(R17), R20
	ADD	$1, R7, R9
	CMP	R6, R9
	CSEL	LT, R20, R16, R20
	MOVD	16(R17), R21
	ADD	$2, R7, R9
	CMP	R6, R9
	CSEL	LT, R21, R16, R21
	MOVD	24(R17), R22
	ADD	$3, R7, R9
	CMP	R6, R9
	CSEL	LT, R22, R16, R22

	// Transpose them into w.c and w.s.
	ADD	$matrix_sharpen16, R3, R9
	VLD1	(R9), [V0.H8, V1.H8]
	MOVD	trellisArgs_tq(R0), R9
	VDUP	R9, V2.H8
	MOVD	$·trnIdx(SB), R9
	VLD1	(R9), [V3.B16]
	MOVD	$·trnInvZZ(SB), R9
	VLD1	(R9), [V4.H8, V5.H8]
	MOVD	$·zigzagTBL(SB), R9
	VLD1	(R9), [V6.B16, V7.B16]
	MOVD	$15, R10
	MOVD	R5, R11
	TRNLANE(R19, V16.B16, V20.B16, V24.B16, V28.B16)
	TRNLANE(R20, V17.B16, V21.B16, V25.B16, V29.B16)
	TRNLANE(R21, V18.B16, V22.B16, V26.B16, V30.B16)
	TRNLANE(R22, V19.B16, V23.B16, V27.B16, V31.B16)
	TRNDEAD(1, V17.B16, V21.B16)
	TRNDEAD(2, V18.B16, V22.B16)
	TRNDEAD(3, V19.B16, V23.B16)
	ADD	$trellisScratch_c, R1, R9
	VST4.P	[V16.H8, V17.H8, V18.H8, V19.H8], 64(R9)
	VST4	[V20.H8, V21.H8, V22.H8, V23.H8], (R9)
	ADD	$trellisScratch_s, R1, R9
	VST4.P	[V24.H8, V25.H8, V26.H8, V27.H8], 64(R9)
	VST4	[V28.H8, V29.H8, V30.H8, V31.H8], (R9)

	// The initial state and the constants.
	ADD	$trellisArgs_ctx, R0, R12
	ADD	R7, R12, R12
	ADD	$trellisArgs_score0, R0, R13
	ADD	$trellisArgs_best0, R0, R14
	MOVW	$0x20202020, R15
	TRNINIT(0, V8, V12, 0)
	TRNINIT(1, V8, V12, 1)
	TRNINIT(2, V9, V13, 0)
	TRNINIT(3, V9, V13, 1)
	MOVD	$0x7fffffffffffff, R9
	VDUP	R9, V21.D2 // maxCost
	VMOV	V21.B16, V10.B16
	VMOV	V21.B16, V11.B16
	VCMEQ	V14.S4, V14.S4, V14.S4 // BN = -1
	VEOR	V15.B16, V15.B16, V15.B16
	VMOV	R4, V17.S[0]
	MOVW	$0x02020202, R9
	VMOV	R9, V17.S[1]
	MOVW	$0x03020100, R9
	VDUP	R9, V18.S4
	MOVW	$0xffff, R9
	VDUP	R9, V19.S4
	MOVW	$0x10000, R9
	VDUP	R9, V20.S4
	VDUP	R15, V22.S4
	MOVW	$2, R9
	VDUP	R9, V23.S4
	MOVD	$·levelFixedCosts(SB), R23
	VLD1	(R23), [V0.H8, V1.H8]

	ADD	$matrix_trellis, R3, R12
	ADD	R5<<4, R12, R12
	ADD	$trellisScratch_c, R1, R13
	ADD	R5<<3, R13, R13
	ADD	$trellisScratch_rec, R1, R14
	MOVD	$trellisRec__size, R9
	MADD	R9, R14, R5, R14
	MOVD	R5, R9

trnfwd:
	VLD1	(R12), [V24.S4] // q, iq, w, off
	MOVWU	trellisRow_off(R12), R10
	LSR	$16, R10, R15
	FMOVD	(R26)(R15), F25 // E
	AND	$0xffff, R10, R10
	ADD	R2, R10, R10
	ADD	$const_trnTableBytes, R10, R15
	ADD	$(2*const_trnTableBytes), R10, R16
	VLD1	(R10), [V2.H8, V3.H8]
	VLD1	(R15), [V4.H8, V5.H8]
	VLD1	(R16), [V6.H8, V7.H8]
	FMOVD	(R13), F26
	VUXTL	V26.H4, V26.S4 // c
	MUL4SE(27, 26, 24, 1) // t = c*iq
	VUSHR	$17, V27.S4, V28.S4 // level0 before the clamp at 2047
	VCMTST	V20.S4, V27.S4, V27.S4 // node 1 exists (below 2047)
	VUMAXV	V28.S4, V29
	FMOVS	F29, R15
	CMP	$14, R15
	BHI	trnslow

	// The costs in registers. Byte index 2*level0 + 0..3, plus 32*ctx.
	VMOV	V18.B16, V29.B16
	MLA4SE(29, 28, 17, 1)
	VADD	V16.S4, V29.S4, V30.S4 // tables 0-2 by ctx0
	VUMIN	V22.S4, V16.S4, V31.S4
	VADD	V29.S4, V31.S4, V31.S4 // tables 1-2 by ctx1
	VTBL	V29.B16, [V0.B16, V1.B16], V29.B16 // F
	VTBL	V30.B16, [V2.B16, V3.B16, V4.B16, V5.B16], V2.B16 // A, ctx0 0-1
	VSUB	V22.B16, V30.B16, V30.B16
	VTBX	V30.B16, [V4.B16, V5.B16, V6.B16, V7.B16], V2.B16 // A, ctx0 1-2
	VTBL	V31.B16, [V4.B16, V5.B16, V6.B16, V7.B16], V3.B16 // B
	VADD	V29.H8, V2.H8, V2.H8 // A'
	VADD	V29.H8, V3.H8, V3.H8 // B'

trncosts:
	// Distortions d0 (V4) and d1 (V5).
	MUL4SE(4, 28, 24, 0)
	VSUB	V4.S4, V26.S4, V4.S4 // e0
	VDUP	V24.S[0], V5.S4
	VSUB	V5.S4, V4.S4, V5.S4 // e1
	VMUL	V26.S4, V26.S4, V26.S4
	VMUL	V4.S4, V4.S4, V4.S4
	VSUB	V26.S4, V4.S4, V4.S4
	VMUL	V5.S4, V5.S4, V5.S4
	VSUB	V26.S4, V5.S4, V5.S4

	// The context of the next position (32*min(level0, 2) in V16) and
	// the end-of-block costs of both nodes, packed (V25).
	VUMIN	V23.S4, V28.S4, V26.S4
	VST1.P	[V28.S4], 16(R14) // rec.l0
	MUL4SE(16, 26, 22, 0)
	VUSHR	$4, V16.S4, V26.S4
	VADD	V18.S4, V26.S4, V26.S4
	VTBL	V26.B16, [V25.B16], V25.B16

	// Predecessors: P1 (V29/V28, halves L/H) and P0 (V30/V6).
	VSUB	V3.H8, V2.H8, V6.H8 // A'-B', per half
	VSUB	V8.D2, V10.D2, V7.D2 // score1 - score0
	VSUB	V9.D2, V11.D2, V26.D2
	VSSHR	$16, V6.S4, V28.S4
	SMULLE(29, 28, 17, 0)
	SMULL2E(28, 28, 17, 0)
	VCMGT	V7.D2, V29.D2, V29.D2
	VCMGT	V26.D2, V28.D2, V28.D2
	VSHL	$16, V6.S4, V6.S4
	VSSHR	$16, V6.S4, V6.S4
	SMULLE(30, 6, 17, 0)
	SMULL2E(6, 6, 17, 0)
	VCMGT	V7.D2, V30.D2, V30.D2
	VCMGT	V26.D2, V6.D2, V6.D2
	VUZP1	V6.S4, V30.S4, V7.S4
	VUZP1	V28.S4, V29.S4, V26.S4
	VST1.P	[V7.S4], 16(R14) // rec.p0
	VST1.P	[V26.S4], 16(R14) // rec.p1

	// The costs taken by each node: P0 picks the low halves, P1 the high.
	VTRN1	V26.H8, V7.H8, V7.H8
	VBSL	V2.B16, V3.B16, V7.B16
	VUSHR	$16, V7.S4, V2.S4 // cost of node 1
	VAND	V19.B16, V7.B16, V7.B16 // cost of node 0

	// next1 (V29/V28), then next0 in place of score0.
	VBSL	V8.B16, V10.B16, V29.B16
	VBSL	V9.B16, V11.B16, V28.B16
	UMLALE(29, 2, 17, 0)
	UMLAL2E(28, 2, 17, 0)
	SMLALE(29, 5, 24, 2)
	SMLAL2E(28, 5, 24, 2)
	VBIT	V30.B16, V10.B16, V8.B16
	VBIT	V6.B16, V11.B16, V9.B16
	UMLALE(8, 7, 17, 0)
	UMLAL2E(9, 7, 17, 0)
	SMLALE(8, 4, 24, 2)
	SMLAL2E(9, 4, 24, 2)
	VCMLT	$0, V4.S4, V4.S4 // level0 != 0

	// End of block after node 0, then after node 1.
	VAND	V19.B16, V25.B16, V2.B16
	VUSHR	$16, V25.S4, V25.S4
	UMULLE(3, 2, 17, 0)
	UMULL2E(2, 2, 17, 0)
	VADD	V8.D2, V3.D2, V3.D2
	VADD	V9.D2, V2.D2, V2.D2
	VSXTL	V4.S2, V5.D2
	VSXTL2	V4.S4, V4.D2
	VCMGT	V3.D2, V12.D2, V6.D2
	VAND	V5.B16, V6.B16, V6.B16
	VCMGT	V2.D2, V13.D2, V7.D2
	VAND	V4.B16, V7.B16, V7.B16
	VBIT	V6.B16, V3.B16, V12.B16
	VBIT	V7.B16, V2.B16, V13.B16
	VUZP1	V7.S4, V6.S4, V6.S4
	VDUP	R9, V7.S4
	VBIT	V6.B16, V7.B16, V14.B16
	VBIC	V6.B16, V15.B16, V15.B16
	UMULLE(3, 25, 17, 0)
	UMULL2E(25, 25, 17, 0)
	VADD	V29.D2, V3.D2, V3.D2
	VADD	V28.D2, V25.D2, V25.D2
	VSXTL	V27.S2, V5.D2
	VSXTL2	V27.S4, V27.D2
	VCMGT	V3.D2, V12.D2, V6.D2
	VAND	V5.B16, V6.B16, V6.B16
	VCMGT	V25.D2, V13.D2, V2.D2
	VAND	V27.B16, V2.B16, V2.B16
	VBIT	V6.B16, V3.B16, V12.B16
	VBIT	V2.B16, V25.B16, V13.B16
	VUZP1	V2.S4, V6.S4, V6.S4
	VBIT	V6.B16, V7.B16, V14.B16
	VORR	V6.B16, V15.B16, V15.B16

	// score1 of the next position.
	VBIF	V5.B16, V21.B16, V29.B16
	VBIF	V27.B16, V21.B16, V28.B16
	VMOV	V29.B16, V10.B16
	VMOV	V28.B16, V11.B16
	ADD	$trellisRow__size, R12
	ADD	$8, R13
	ADD	$1, R9
	CMP	R11, R9
	BLE	trnfwd

	// Backtracking.
	VEOR	V0.B16, V0.B16, V0.B16
	VEOR	V1.B16, V1.B16, V1.B16
	VEOR	V2.B16, V2.B16, V2.B16
	VEOR	V3.B16, V3.B16, V3.B16
	ADD	$trellisScratch_zz, R1, R15
	VST1.P	[V0.B16, V1.B16, V2.B16, V3.B16], 64(R15)
	VST1.P	[V0.B16, V1.B16, V2.B16, V3.B16], 64(R15)
	ADD	$trellisScratch_nat, R1, R15
	VST1.P	[V0.B16, V1.B16, V2.B16, V3.B16], 64(R15)
	VST1	[V0.B16, V1.B16, V2.B16, V3.B16], (R15)
	VEOR	V20.B16, V20.B16, V20.B16 // non-zero levels
	MOVD	R11, R9
	SUB	$trellisRec__size, R14
	ADD	$trellisScratch_s, R1, R15
	ADD	R9<<3, R15, R15
	ADD	$trellisScratch_zz, R1, R16
	ADD	R9<<3, R16, R16
	ADD	$trellisScratch_nat, R1, R17
	MOVD	$·kZigzag(SB), R19

trnback:
	VLD1	(R14), [V0.S4, V1.S4, V2.S4] // level0, P0, P1
	FMOVD	(R15), F3
	VSXTL	V3.H4, V3.S4 // sign
	VDUP	R9, V4.S4
	VCMGE	V4.S4, V14.S4, V5.S4 // on the path: n <= BN
	VSUB	V15.S4, V0.S4, V0.S4 // level0 + 1 on node 1
	VAND	V5.B16, V0.B16, V0.B16
	VEOR	V3.B16, V0.B16, V0.B16
	VSUB	V3.S4, V0.S4, V0.S4
	VBIT	V15.B16, V2.B16, V1.B16 // predecessor of the node
	VBIT	V5.B16, V1.B16, V15.B16
	VCMTST	V0.S4, V0.S4, V6.S4
	VSUB	V6.S4, V20.S4, V20.S4
	VXTN	V0.S4, V0.H4
	FMOVD	F0, (R16)
	MOVBU	(R19)(R9), R20
	ADD	R20<<3, R17, R20
	FMOVD	F0, (R20)
	SUB	$trellisRec__size, R14
	SUB	$8, R15
	SUB	$8, R16
	SUB	$1, R9
	CMP	R5, R9
	BGE	trnback
	CBNZ	R5, 2(PC)
	VADD	V6.S4, V20.S4, V20.S4 // position 0 does not count

	// a.info[m0..m0+3] = BN + 1 + count << 8, and the non-zero bits.
	VSHL	$8, V20.S4, V20.S4
	VADD	V14.S4, V20.S4, V20.S4
	VCMEQ	V21.S4, V21.S4, V21.S4
	VSUB	V21.S4, V20.S4, V20.S4
	VXTN	V20.S4, V20.H4
	ADD	$trellisArgs_info, R0, R9
	ADD	R7<<1, R9, R9
	FMOVD	F20, (R9)
	VEOR	V22.B16, V22.B16, V22.B16
	VCMGE	V22.S4, V14.S4, V21.S4
	MOVD	$·trnBits(SB), R9
	VLD1	(R9), [V22.S4]
	VAND	V22.B16, V21.B16, V21.B16
	VADDV	V21.S4, V21
	FMOVS	F21, R9
	LSL	R7, R9, R9
	ORR	R9, R8, R8

	// The blocks: levels from w.zz, dequantized coefficients from w.nat.
	ADD	$trellisScratch_zz, R1, R9
	VLD4.P	64(R9), [V16.H8, V17.H8, V18.H8, V19.H8]
	VLD4	(R9), [V20.H8, V21.H8, V22.H8, V23.H8]
	ADD	$trellisScratch_nat, R1, R9
	VLD4.P	64(R9), [V24.H8, V25.H8, V26.H8, V27.H8]
	VLD4	(R9), [V28.H8, V29.H8, V30.H8, V31.H8]
	ADD	$matrix_q16, R3, R9
	VLD1	(R9), [V0.H8, V1.H8]
	VMUL	V0.H8, V24.H8, V24.H8
	VMUL	V0.H8, V25.H8, V25.H8
	VMUL	V0.H8, V26.H8, V26.H8
	VMUL	V0.H8, V27.H8, V27.H8
	VMUL	V1.H8, V28.H8, V28.H8
	VMUL	V1.H8, V29.H8, V29.H8
	VMUL	V1.H8, V30.H8, V30.H8
	VMUL	V1.H8, V31.H8, V31.H8
	ADD	$trellisArgs_out, R0, R12
	ADD	R7<<3, R12, R12
	ADD	$trellisArgs_in, R0, R13
	ADD	R7<<3, R13, R13
	TRNOUT(0, 0, V16, V24, F16, F20, F24, F28)
	TRNOUT(1, 8, V17, V25, F17, F21, F25, F29)
	TRNOUT(2, 16, V18, V26, F18, F22, F26, F30)
	TRNOUT(3, 24, V19, V27, F19, F23, F27, F31)

	ADD	$4, R7
	CMP	R6, R7
	BLT	trngroup
	MOVW	R8, ret+16(FP)
	RET

trnslow:
	// Some level0 above 14: clamp at 2047 (where node 1 does not exist
	// either), then the costs lane by lane.
	MOVW	$2047, R15
	VDUP	R15, V29.S4
	VCMHI	V28.S4, V29.S4, V30.S4
	VAND	V30.B16, V27.B16, V27.B16
	VUMIN	V29.S4, V28.S4, V28.S4
	TRNSLOW(0)
	TRNSLOW(1)
	TRNSLOW(2)
	TRNSLOW(3)
	B	trncosts
