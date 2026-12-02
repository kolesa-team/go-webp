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

// Constants of trellisModesAVX512: the zigzag order and its inverse for two
// blocks per register (word indices), the transposition index of the
// prologue (word lane i of lane m(i) picks word (m%4)*16 + n of its
// register pair), the dword-to-mode-order word index and its inverse
// (dword lane l holds lane trD2M[l]), the output spread indices [2k x16 |
// 2k+1 x16], [0, 68, 136] (the uint16 offset of each context's cost
// table), broadcast scalars and, per lane count, the dword-order mask of
// the lanes in use.
DATA ·trZZ2+0(SB)/8, $0x0008000400010000
DATA ·trZZ2+8(SB)/8, $0x0006000300020005
DATA ·trZZ2+16(SB)/8, $0x000a000d000c0009
DATA ·trZZ2+24(SB)/8, $0x000f000e000b0007
DATA ·trZZ2+32(SB)/8, $0x0018001400110010
DATA ·trZZ2+40(SB)/8, $0x0016001300120015
DATA ·trZZ2+48(SB)/8, $0x001a001d001c0019
DATA ·trZZ2+56(SB)/8, $0x001f001e001b0017
GLOBL ·trZZ2(SB), RODATA|NOPTR, $64
DATA ·trInvZZ2+0(SB)/8, $0x0006000500010000
DATA ·trInvZZ2+8(SB)/8, $0x000c000700040002
DATA ·trInvZZ2+16(SB)/8, $0x000d000b00080003
DATA ·trInvZZ2+24(SB)/8, $0x000f000e000a0009
DATA ·trInvZZ2+32(SB)/8, $0x0016001500110010
DATA ·trInvZZ2+40(SB)/8, $0x001c001700140012
DATA ·trInvZZ2+48(SB)/8, $0x001d001b00180013
DATA ·trInvZZ2+56(SB)/8, $0x001f001e001a0019
GLOBL ·trInvZZ2(SB), RODATA|NOPTR, $64
DATA ·trTIdx+0(SB)/8, $0x0010001000000000
DATA ·trTIdx+8(SB)/8, $0x0030003000200020
DATA ·trTIdx+16(SB)/8, $0x0010001000000000
DATA ·trTIdx+24(SB)/8, $0x0030003000200020
DATA ·trTIdx+32(SB)/8, $0x0000000000000000
DATA ·trTIdx+40(SB)/8, $0x0000000000000000
DATA ·trTIdx+48(SB)/8, $0x0000000000000000
DATA ·trTIdx+56(SB)/8, $0x0000000000000000
GLOBL ·trTIdx(SB), RODATA|NOPTR, $64
DATA ·trModeIdx+0(SB)/8, $0x000c000800040000
DATA ·trModeIdx+8(SB)/8, $0x001c001800140010
DATA ·trModeIdx+16(SB)/8, $0x000e000a00060002
DATA ·trModeIdx+24(SB)/8, $0x001e001a00160012
DATA ·trModeIdx+32(SB)/8, $0x0000000000000000
DATA ·trModeIdx+40(SB)/8, $0x0000000000000000
DATA ·trModeIdx+48(SB)/8, $0x0000000000000000
DATA ·trModeIdx+56(SB)/8, $0x0000000000000000
GLOBL ·trModeIdx(SB), RODATA|NOPTR, $64
DATA ·trD2M+0(SB)/8, $0x0000000800000000
DATA ·trD2M+8(SB)/8, $0x0000000900000001
DATA ·trD2M+16(SB)/8, $0x0000000a00000002
DATA ·trD2M+24(SB)/8, $0x0000000b00000003
DATA ·trD2M+32(SB)/8, $0x0000000c00000004
DATA ·trD2M+40(SB)/8, $0x0000000d00000005
DATA ·trD2M+48(SB)/8, $0x0000000e00000006
DATA ·trD2M+56(SB)/8, $0x0000000f00000007
GLOBL ·trD2M(SB), RODATA|NOPTR, $64
DATA ·trOutIdx+0(SB)/8, $0x0000000000000000
DATA ·trOutIdx+8(SB)/8, $0x0000000000000000
DATA ·trOutIdx+16(SB)/8, $0x0000000000000000
DATA ·trOutIdx+24(SB)/8, $0x0000000000000000
DATA ·trOutIdx+32(SB)/8, $0x0001000100010001
DATA ·trOutIdx+40(SB)/8, $0x0001000100010001
DATA ·trOutIdx+48(SB)/8, $0x0001000100010001
DATA ·trOutIdx+56(SB)/8, $0x0001000100010001
DATA ·trOutIdx+64(SB)/8, $0x0002000200020002
DATA ·trOutIdx+72(SB)/8, $0x0002000200020002
DATA ·trOutIdx+80(SB)/8, $0x0002000200020002
DATA ·trOutIdx+88(SB)/8, $0x0002000200020002
DATA ·trOutIdx+96(SB)/8, $0x0003000300030003
DATA ·trOutIdx+104(SB)/8, $0x0003000300030003
DATA ·trOutIdx+112(SB)/8, $0x0003000300030003
DATA ·trOutIdx+120(SB)/8, $0x0003000300030003
DATA ·trOutIdx+128(SB)/8, $0x0004000400040004
DATA ·trOutIdx+136(SB)/8, $0x0004000400040004
DATA ·trOutIdx+144(SB)/8, $0x0004000400040004
DATA ·trOutIdx+152(SB)/8, $0x0004000400040004
DATA ·trOutIdx+160(SB)/8, $0x0005000500050005
DATA ·trOutIdx+168(SB)/8, $0x0005000500050005
DATA ·trOutIdx+176(SB)/8, $0x0005000500050005
DATA ·trOutIdx+184(SB)/8, $0x0005000500050005
DATA ·trOutIdx+192(SB)/8, $0x0006000600060006
DATA ·trOutIdx+200(SB)/8, $0x0006000600060006
DATA ·trOutIdx+208(SB)/8, $0x0006000600060006
DATA ·trOutIdx+216(SB)/8, $0x0006000600060006
DATA ·trOutIdx+224(SB)/8, $0x0007000700070007
DATA ·trOutIdx+232(SB)/8, $0x0007000700070007
DATA ·trOutIdx+240(SB)/8, $0x0007000700070007
DATA ·trOutIdx+248(SB)/8, $0x0007000700070007
DATA ·trOutIdx+256(SB)/8, $0x0008000800080008
DATA ·trOutIdx+264(SB)/8, $0x0008000800080008
DATA ·trOutIdx+272(SB)/8, $0x0008000800080008
DATA ·trOutIdx+280(SB)/8, $0x0008000800080008
DATA ·trOutIdx+288(SB)/8, $0x0009000900090009
DATA ·trOutIdx+296(SB)/8, $0x0009000900090009
DATA ·trOutIdx+304(SB)/8, $0x0009000900090009
DATA ·trOutIdx+312(SB)/8, $0x0009000900090009
DATA ·trOutIdx+320(SB)/8, $0x000a000a000a000a
DATA ·trOutIdx+328(SB)/8, $0x000a000a000a000a
DATA ·trOutIdx+336(SB)/8, $0x000a000a000a000a
DATA ·trOutIdx+344(SB)/8, $0x000a000a000a000a
DATA ·trOutIdx+352(SB)/8, $0x000b000b000b000b
DATA ·trOutIdx+360(SB)/8, $0x000b000b000b000b
DATA ·trOutIdx+368(SB)/8, $0x000b000b000b000b
DATA ·trOutIdx+376(SB)/8, $0x000b000b000b000b
DATA ·trOutIdx+384(SB)/8, $0x000c000c000c000c
DATA ·trOutIdx+392(SB)/8, $0x000c000c000c000c
DATA ·trOutIdx+400(SB)/8, $0x000c000c000c000c
DATA ·trOutIdx+408(SB)/8, $0x000c000c000c000c
DATA ·trOutIdx+416(SB)/8, $0x000d000d000d000d
DATA ·trOutIdx+424(SB)/8, $0x000d000d000d000d
DATA ·trOutIdx+432(SB)/8, $0x000d000d000d000d
DATA ·trOutIdx+440(SB)/8, $0x000d000d000d000d
DATA ·trOutIdx+448(SB)/8, $0x000e000e000e000e
DATA ·trOutIdx+456(SB)/8, $0x000e000e000e000e
DATA ·trOutIdx+464(SB)/8, $0x000e000e000e000e
DATA ·trOutIdx+472(SB)/8, $0x000e000e000e000e
DATA ·trOutIdx+480(SB)/8, $0x000f000f000f000f
DATA ·trOutIdx+488(SB)/8, $0x000f000f000f000f
DATA ·trOutIdx+496(SB)/8, $0x000f000f000f000f
DATA ·trOutIdx+504(SB)/8, $0x000f000f000f000f
GLOBL ·trOutIdx(SB), RODATA|NOPTR, $512
DATA ·trK68+0(SB)/8, $0x0000004400000000
DATA ·trK68+8(SB)/8, $0x0000008800000088
DATA ·trK68+16(SB)/8, $0x0000000000000000
DATA ·trK68+24(SB)/8, $0x0000000000000000
DATA ·trK68+32(SB)/8, $0x0000000000000000
DATA ·trK68+40(SB)/8, $0x0000000000000000
DATA ·trK68+48(SB)/8, $0x0000000000000000
DATA ·trK68+56(SB)/8, $0x0000000000000000
GLOBL ·trK68(SB), RODATA|NOPTR, $64
DATA ·trK32p+0(SB)/8, $0x0020002000000000
DATA ·trK32p+8(SB)/8, $0x0040004000400040
DATA ·trK32p+16(SB)/8, $0x0000000000000000
DATA ·trK32p+24(SB)/8, $0x0000000000000000
DATA ·trK32p+32(SB)/8, $0x0000000000000000
DATA ·trK32p+40(SB)/8, $0x0000000000000000
DATA ·trK32p+48(SB)/8, $0x0000000000000000
DATA ·trK32p+56(SB)/8, $0x0000000000000000
GLOBL ·trK32p(SB), RODATA|NOPTR, $64
DATA ·trK64w+0(SB)/8, $0x0040004000400040
DATA ·trK64w+8(SB)/8, $0x0040004000400040
DATA ·trK64w+16(SB)/8, $0x0040004000400040
DATA ·trK64w+24(SB)/8, $0x0040004000400040
DATA ·trK64w+32(SB)/8, $0x0040004000400040
DATA ·trK64w+40(SB)/8, $0x0040004000400040
DATA ·trK64w+48(SB)/8, $0x0040004000400040
DATA ·trK64w+56(SB)/8, $0x0040004000400040
GLOBL ·trK64w(SB), RODATA|NOPTR, $64
DATA ·trK30+0(SB)/4, $0x0000001e
GLOBL ·trK30(SB), RODATA|NOPTR, $4
DATA ·trK10001+0(SB)/4, $0x00010001
GLOBL ·trK10001(SB), RODATA|NOPTR, $4
DATA ·trK1+0(SB)/4, $0x00000001
GLOBL ·trK1(SB), RODATA|NOPTR, $4
DATA ·trK2+0(SB)/4, $0x00000002
GLOBL ·trK2(SB), RODATA|NOPTR, $4
DATA ·trK66+0(SB)/4, $0x00000042
GLOBL ·trK66(SB), RODATA|NOPTR, $4
DATA ·trK2046+0(SB)/4, $0x000007fe
GLOBL ·trK2046(SB), RODATA|NOPTR, $4
DATA ·trK2047+0(SB)/4, $0x000007ff
GLOBL ·trK2047(SB), RODATA|NOPTR, $4
DATA ·trKffff+0(SB)/4, $0x0000ffff
GLOBL ·trKffff(SB), RODATA|NOPTR, $4
DATA ·trK65536+0(SB)/4, $0x00010000
GLOBL ·trK65536(SB), RODATA|NOPTR, $4
DATA ·trLo32+0(SB)/8, $0x00000000ffffffff
GLOBL ·trLo32(SB), RODATA|NOPTR, $8
DATA ·trHi32+0(SB)/8, $0xffffffff00000000
GLOBL ·trHi32(SB), RODATA|NOPTR, $8
DATA ·trSignLo+0(SB)/8, $0x0000000080000000
GLOBL ·trSignLo(SB), RODATA|NOPTR, $8
DATA ·trSignHi+0(SB)/8, $0x8000000000000000
GLOBL ·trSignHi(SB), RODATA|NOPTR, $8
DATA ·trMaxCost+0(SB)/8, $0x007fffffffffffff
GLOBL ·trMaxCost(SB), RODATA|NOPTR, $8
DATA ·trValid+0(SB)/8, $0x0015000500010000
DATA ·trValid+8(SB)/8, $0x1555055501550055
DATA ·trValid+16(SB)/8, $0x557f555f55575555
DATA ·trValid+24(SB)/8, $0x7fff5fff57ff55ff
DATA ·trValid+32(SB)/8, $0x000000000000ffff
DATA ·trValid+40(SB)/8, $0x0000000000000000
GLOBL ·trValid(SB), RODATA|NOPTR, $48

// ---------------------------------------------------------------------------
// func trellisModesAVX512(a *trellisArgs, w *trellisScratch) uint32
//
// trellisQuantizeBlock (quant.go) run on a.lanes <= 16 blocks side by
// side: lane m of the vectors is the trellis of block a.in[m] (context
// a.ctx[m]). The blocks share the coefficient type (first position
// a.first), the quantizer, lambda and the probabilities, so every lane
// looks at the same position n (zigzag order) at the same time and only
// the data differ; the per-position branches of the Go code become masks.
// The callers are the 10 intra4 candidates of a sub-block and the blocks
// of a diagonal of the 4 intra16 candidates.
//
// Requires 1 <= a.lanes <= 16 and a.in[m], a.out[m] set for m < a.lanes:
// the staging and output loops run their body before comparing the count,
// and the lanes mask comes from trValid[a.lanes] (17 entries).
//
// Lanes. The per-position quantities (coefficient, levels, errors, costs)
// are 32-bit lanes; lane m sits in dword lane 2m for m < 8 and 2(m-8)+1
// for m >= 8 ("dword order"). The scores are 64-bit: VPMULUDQ/VPMULDQ
// take the even dwords (lanes 0..7) as half A and, after VPSRLQ $32, the
// odd dwords (lanes 8..15) as half B, with no widening shuffles. The masks
// of half A and B are joined with KUNPCKBW into 16-bit masks whose bit m is
// lane m ("mode order"), which is also the lane order of the levels kept
// for the backtracking and of BN.
//
// Prologue. The initial scores of each lane are picked from a.score0 and
// a.best0 by its context (VPERMQ). E[n][ctx] = bitCost(0, probas[encBands[n+1]][ctx][0]) goes to
// w.pos[n].e (0 at n = 15). The blocks are staged in w.stage (lanes
// beyond a.lanes zero), put in zigzag order (VPERMW, two per register),
// the last position of each trellis found (the largest n >= first with
// |in[zz[n]]| > tq, else first-1, plus one below 15: thresh = q[1]^2/4
// compared with in^2, see trellisVecOK) into w.last (-1 for the lanes
// beyond a.lanes), and the coefficients of each position transposed into
// dword order in w.pos[n].v (VPERMI2W on the register pairs of lanes 0-3,
// 4-7, 8-11 and 12-15).
//
// Forward pass, positions n = first..max(last). With j = zz[n] and c =
// |in|+sharpen[j]: level0 = min(c*iq >> 17, 2047) and threshLevel the
// same with the rounding bias 1<<16 (uint32 arithmetic, as quantDiv);
// node 1 (level0+1) exists where threshLevel > level0. The distortion
// terms rdDistoMult*w[j]*(e^2-c^2), e = c-level*q, take 32-bit squares
// (exact, see trellisVecOK) and a VPMULDQ by 256*w[j]. Level costs are
// gathered: a dword at levelFixedCosts[min(level0, 2046)] holds the fixed
// costs of both levels (the high word is level0's when level0 = 2047, and
// node 1 does not exist then), and a dword at table[ctx][min(level0, 66)]
// holds the variable costs of both levels (the high word is level0's from
// level0 = 67 on, as the table is clamped at 67), for the tables of the
// contexts ctx0 and ctx1 left by nodes 0 and 1 of the previous position;
// while no level0 exceeds 30 the same dwords come from registers instead
// (VPERMW/VPERMI2W on the first 32 entries of each table). Then per half and node m:
//   s0 = score0 + lambda*cost(ctx0, level), s1 = score1 + lambda*cost(ctx1, level)
//   prev = s1 < s0, next_m = min(s0, s1) + distortion_m
//   end of block: if level != 0 and n <= last and next_m + lambda*E < best,
//   best takes it and BN = n, node = m (node 0 first, then node 1)
// score1 is maxCost where node 1 does not exist. The prev bits, the signs
// and level0 (mode order) of each position go to w.pos[n] for the
// backtracking.
//
// Backtracking, positions max(last)..first: lanes with n <= BN take the
// level of their current node (level0, +1 on node 1, signed), then move to
// its predecessor. Each signed level vector is spread into the zigzag-order
// output registers Z0-Z7 (lanes 2k and 2k+1 in register k): VPERMW with
// the index [2k x16 | 2k+1 x16] and the write mask of words n and 16+n.
// The dequantized coefficients are those levels in natural order (VPERMW)
// times q16. Both go out through w.stage, position 0 left alone when first
// is 1, and a.info[m] = (BN+1) | (non-zero levels at n >= 1) << 8.
//
// Registers of the forward pass: BX &w.pos[n], CX n, SI costs, DI w, R8
// matrix, R9 kZigzag, R10 encBands, R11 levelFixedCosts, R12 j, R13 the
// cost tables of band encBands[n]; Z16/Z17 score0/score1 and Z18 best of
// half A, Z19/Z20/Z21 the same for half B, Z22/Z23 ctx0/ctx1 (dword
// order), Z24 BN (mode order), Z25/Z26 last (half A/B), Z27 lambda, Z28
// maxCost, Z29 [0, 68, 136], Z30 the dword-to-mode-order word index, Z31
// levelFixedCosts[0..31]; K7 the node of the best end of block (mode
// order).
TEXT ·trellisModesAVX512(SB), NOSPLIT, $0-20
	MOVQ	a+0(FP), AX
	MOVQ	w+8(FP), DI
	MOVQ	trellisArgs_costs(AX), SI
	MOVQ	trellisArgs_probas(AX), DX
	MOVQ	trellisArgs_mtx(AX), R8
	VPBROADCASTQ	trellisArgs_lambda(AX), Z27
	VPMOVZXBQ	trellisArgs_ctx(AX), Z0
	VPMOVZXBQ	trellisArgs_ctx+8(AX), Z1
	VPERMQ	trellisArgs_score0(AX), Z0, Z16
	VPERMQ	trellisArgs_score0(AX), Z1, Z19
	VMOVDQA64	Z16, Z17
	VMOVDQA64	Z19, Z20
	VPERMQ	trellisArgs_best0(AX), Z0, Z18
	VPERMQ	trellisArgs_best0(AX), Z1, Z21
	VPMOVZXBD	trellisArgs_ctx(AX), Z2
	VMOVDQU32	·trD2M(SB), Z3
	VPERMD	Z2, Z3, Z22 // contexts in dword order
	VMOVDQA32	Z22, Z23
	VMOVDQU32	·trK68(SB), Z29
	MOVQ	trellisArgs_first(AX), CX
	MOVQ	CX, trellisScratch_first(DI)
	MOVQ	trellisArgs_lanes(AX), CX
	MOVQ	CX, trellisScratch_lanes(DI)
	LEAQ	·trValid(SB), BX
	MOVWLZX	(BX)(CX*2), BX
	MOVQ	BX, trellisScratch_kvalid(DI)
	LEAQ	·kZigzag(SB), R9
	LEAQ	·encBands(SB), R10
	LEAQ	·levelFixedCosts(SB), R11
	LEAQ	·entropyCost(SB), R12
	VMOVDQU64	(R11), Z31 // levelFixedCosts[0..31]

	// End-of-block costs E[n][ctx].
	LEAQ	trellisScratch_pos(DI), BX
	XORL	CX, CX

tretab:
	MOVBLZX	1(R10)(CX*1), AX
	IMUL3Q	$33, AX, AX // probas[encBands[n+1]]
	MOVBLZX	(DX)(AX*1), R13
	MOVWLZX	(R12)(R13*2), R13
	MOVL	R13, trellisPos_e+0(BX)
	MOVBLZX	11(DX)(AX*1), R13
	MOVWLZX	(R12)(R13*2), R13
	MOVL	R13, trellisPos_e+4(BX)
	MOVBLZX	22(DX)(AX*1), R13
	MOVWLZX	(R12)(R13*2), R13
	MOVL	R13, trellisPos_e+8(BX)
	MOVL	$0, trellisPos_e+12(BX)
	ADDQ	$trellisPos__size, BX
	INCQ	CX
	CMPQ	CX, $15
	JLT	tretab
	MOVQ	$0, trellisPos_e+0(BX)
	MOVQ	$0, trellisPos_e+8(BX)

	// Stage the blocks (zero beyond a.lanes), then put them in zigzag
	// order, two per register.
	MOVQ	a+0(FP), AX
	VPXORD	Z0, Z0, Z0
	VMOVDQU64	Z0, trellisScratch_stage+0(DI)
	VMOVDQU64	Z0, trellisScratch_stage+64(DI)
	VMOVDQU64	Z0, trellisScratch_stage+128(DI)
	VMOVDQU64	Z0, trellisScratch_stage+192(DI)
	VMOVDQU64	Z0, trellisScratch_stage+256(DI)
	VMOVDQU64	Z0, trellisScratch_stage+320(DI)
	VMOVDQU64	Z0, trellisScratch_stage+384(DI)
	VMOVDQU64	Z0, trellisScratch_stage+448(DI)
	XORL	CX, CX
	LEAQ	trellisScratch_stage(DI), BX

trstage:
	MOVQ	trellisArgs_in(AX)(CX*8), DX
	VMOVDQU	(DX), Y0
	VMOVDQU	Y0, (BX)
	ADDQ	$32, BX
	INCQ	CX
	CMPQ	CX, trellisScratch_lanes(DI)
	JLT	trstage
	VMOVDQU64	·trZZ2(SB), Z8
	VPERMW	trellisScratch_stage+0(DI), Z8, Z0
	VPERMW	trellisScratch_stage+64(DI), Z8, Z1
	VPERMW	trellisScratch_stage+128(DI), Z8, Z2
	VPERMW	trellisScratch_stage+192(DI), Z8, Z3
	VPERMW	trellisScratch_stage+256(DI), Z8, Z4
	VPERMW	trellisScratch_stage+320(DI), Z8, Z5
	VPERMW	trellisScratch_stage+384(DI), Z8, Z6
	VPERMW	trellisScratch_stage+448(DI), Z8, Z7

	// Last positions: BSR of the mask of |in| > tq at positions >= first,
	// first-1 if none, then min(last+1, 15).
	VPBROADCASTW	trellisArgs_tq(AX), Z15
	MOVQ	trellisScratch_first(DI), CX
	LEAQ	-1(CX), R13 // first-1
	MOVL	$0x00010001, AX
	SHLL	CX, AX
	SUBL	$0x00010001, AX
	NOTL	AX // positions >= first of both blocks
	MOVL	$15, R12

#define TRLAST(OFF) \
	BSRL	DX, DX \
	CMOVLEQ	R13, DX \
	INCL	DX \
	CMPL	DX, $15 \
	CMOVLGT	R12, DX \
	MOVLQSX	DX, DX \
	MOVQ	DX, trellisScratch_last+OFF(DI)

#define TRLAST2(Z, OFF) \
	VPABSW	Z, Z9 \
	VPCMPUW	$6, Z15, Z9, K1 \
	KMOVD	K1, BX \
	ANDL	AX, BX \
	MOVL	BX, DX \
	ANDL	$0xffff, DX \
	TRLAST(OFF) \
	MOVL	BX, DX \
	SHRL	$16, DX \
	TRLAST(OFF+8)

	TRLAST2(Z0, 0)
	TRLAST2(Z1, 16)
	TRLAST2(Z2, 32)
	TRLAST2(Z3, 48)
	TRLAST2(Z4, 64)
	TRLAST2(Z5, 80)
	TRLAST2(Z6, 96)
	TRLAST2(Z7, 112)

	// Lanes beyond a.lanes have no position; BX = max(last).
	XORL	BX, BX
	XORL	CX, CX

trlmax:
	MOVQ	trellisScratch_last(DI)(CX*8), DX
	CMPQ	CX, trellisScratch_lanes(DI)
	JLT	trlvalid
	MOVQ	$-1, DX
	MOVQ	DX, trellisScratch_last(DI)(CX*8)

trlvalid:
	CMPQ	DX, BX
	CMOVQGT	DX, BX
	INCQ	CX
	CMPQ	CX, $16
	JLT	trlmax
	MOVQ	BX, trellisScratch_maxLast(DI)
	VMOVDQU64	trellisScratch_last(DI), Z25
	VMOVDQU64	trellisScratch_last+64(DI), Z26

	// The coefficients of each position in dword order.
	VMOVDQU16	·trTIdx(SB), Z8
	MOVL	$0x0055, CX
	KMOVW	CX, K1
	MOVL	$0x5500, CX
	KMOVW	CX, K2
	MOVL	$0x00aa, CX
	KMOVW	CX, K3
	MOVL	$0xaa00, CX
	KMOVW	CX, K4
	KMOVW	trellisScratch_kvalid(DI), K5
	MOVQ	trellisScratch_first(DI), CX
	IMUL3Q	$trellisPos__size, CX, DX
	LEAQ	trellisScratch_pos(DI)(DX*1), BX

trtpos:
	VPBROADCASTW	CX, Z9
	VPADDW	Z8, Z9, Z9
	VPERMI2W	Z1, Z0, K1, Z9
	VPERMI2W	Z3, Z2, K2, Z9
	VPERMI2W	Z5, Z4, K3, Z9
	VPERMI2W	Z7, Z6, K4, Z9
	VPMOVSXWD.Z	Y9, K5, Z10
	VMOVDQU32	Z10, trellisPos_v(BX)
	ADDQ	$trellisPos__size, BX
	INCQ	CX
	CMPQ	CX, trellisScratch_maxLast(DI)
	JLE	trtpos

	VMOVDQU16	·trModeIdx(SB), Z30
	VPBROADCASTQ	·trMaxCost(SB), Z28
	VPTERNLOGD	$0xff, Z24, Z24, Z24 // BN = -1
	KXORW	K7, K7, K7
	MOVQ	trellisScratch_first(DI), CX
	IMUL3Q	$trellisPos__size, CX, DX
	LEAQ	trellisScratch_pos(DI)(DX*1), BX

trloop:
	MOVBLZX	(R9)(CX*1), R12 // j
	MOVBLZX	(R10)(CX*1), R13
	IMUL3Q	$408, R13, R13
	ADDQ	SI, R13 // costs[encBands[n]]
	VMOVDQU32	trellisPos_v(BX), Z0
	VPTESTMQ.BCST	·trSignLo(SB), Z0, K1
	VPTESTMQ.BCST	·trSignHi(SB), Z0, K2
	KUNPCKBW	K1, K2, K3
	KMOVW	K3, trellisPos_s(BX)

	// Levels and distortions (dword order).
	VPABSD	Z0, Z1
	VPADDD.BCST	matrix_sharpen(R8)(R12*4), Z1, Z1 // c
	VPMULLD.BCST	matrix_iq(R8)(R12*4), Z1, Z2
	VPSRLD	$17, Z2, Z3
	VPMINUD.BCST	·trK2047(SB), Z3, Z3 // level0
	VPADDD.BCST	·trK65536(SB), Z2, Z2
	VPSRLD	$17, Z2, Z2
	VPMINUD.BCST	·trK2047(SB), Z2, Z2 // threshLevel
	VPSUBD	Z3, Z2, Z2 // node 1 exists where non-zero
	VPMULLD.BCST	matrix_q(R8)(R12*4), Z3, Z4
	VPSUBD	Z4, Z1, Z4 // e0 = c - level0*q
	VPSUBD.BCST	matrix_q(R8)(R12*4), Z4, Z5 // e1 = e0 - q
	VPMULLD	Z1, Z1, Z1
	VPMULLD	Z4, Z4, Z4
	VPSUBD	Z1, Z4, Z4 // e0^2 - c^2
	VPMULLD	Z5, Z5, Z5
	VPSUBD	Z1, Z5, Z5 // e1^2 - c^2

	// Level costs: Z8 = fixed[level0] | fixed[level0+1]<<16, Z10 and Z11
	// the same of the variable costs after node 0 and node 1. When no
	// level0 exceeds 30 (the common case), they are looked up in
	// registers: levelFixedCosts[0..31] in Z31 (VPERMW) and entries 0..31
	// of the 3 context tables of the band (VPERMI2W on the first two,
	// VPERMW on the third where the index c*32+level has bit 6 set).
	KMOVW	trellisScratch_kvalid(DI), K1
	VPCMPUD.BCST	$6, ·trK30(SB), Z3, K1, K2
	KORTESTW	K2, K2
	JNZ	trgather
	VPMULLD.BCST	·trK10001(SB), Z3, Z6
	VPADDD.BCST	·trK65536(SB), Z6, Z6 // level0 | (level0+1)<<16
	VPERMW	Z31, Z6, Z8
	VMOVDQU64	(R13), Z12
	VMOVDQU64	136(R13), Z13
	VMOVDQU64	272(R13), Z14
	VPERMD	·trK32p(SB), Z22, Z7
	VPADDD	Z6, Z7, Z9
	VPTESTMW	·trK64w(SB), Z9, K3
	VMOVDQA64	Z9, Z10
	VPERMI2W	Z13, Z12, Z10
	VPERMW	Z14, Z9, K3, Z10
	VPERMD	·trK32p(SB), Z23, Z7
	VPADDD	Z6, Z7, Z9
	VPTESTMW	·trK64w(SB), Z9, K3
	VMOVDQA64	Z9, Z11
	VPERMI2W	Z13, Z12, Z11
	VPERMW	Z14, Z9, K3, Z11
	JMP	trcosts

trgather:
	// Gathers: the dword at levelFixedCosts[min(level0, 2046)] and at
	// table[ctx][min(level0, 66)], fixed up below for the clamps.
	VPMINUD.BCST	·trK2046(SB), Z3, Z6
	VPXORD	Z8, Z8, Z8
	VPGATHERDD	(R11)(Z6*2), K1, Z8
	VPMINUD.BCST	·trK66(SB), Z3, Z7
	KMOVW	trellisScratch_kvalid(DI), K1
	VPERMD	Z29, Z22, Z9
	VPADDD	Z9, Z7, Z9
	VPXORD	Z10, Z10, Z10
	VPGATHERDD	(R13)(Z9*2), K1, Z10
	KMOVW	trellisScratch_kvalid(DI), K1
	VPERMD	Z29, Z23, Z9
	VPADDD	Z9, Z7, Z9
	VPXORD	Z11, Z11, Z11
	VPGATHERDD	(R13)(Z9*2), K1, Z11

trcosts:
	VPCMPUD.BCST	$6, ·trK66(SB), Z3, K2
	VPCMPUD.BCST	$6, ·trK2046(SB), Z3, K3
	VPSRLD	$16, Z8, Z12 // fixed cost of level0+1
	VPANDD.BCST	·trKffff(SB), Z8, Z8
	VMOVDQA32	Z12, K3, Z8 // fixed cost of level0
	VPSRLD	$16, Z10, Z13
	VPANDD.BCST	·trKffff(SB), Z10, Z10
	VMOVDQA32	Z13, K2, Z10
	VPSRLD	$16, Z11, Z14
	VPANDD.BCST	·trKffff(SB), Z11, Z11
	VMOVDQA32	Z14, K2, Z11
	VPADDD	Z8, Z10, Z10 // level0 after node 0
	VPADDD	Z8, Z11, Z11 // level0 after node 1
	VPADDD	Z12, Z13, Z13 // level0+1 after node 0
	VPADDD	Z12, Z14, Z14 // level0+1 after node 1

	// End-of-block costs and the cost tables of the next position.
	VPMINUD.BCST	·trK2(SB), Z3, Z6
	VPADDD.BCST	·trK1(SB), Z3, Z7
	VPMINUD.BCST	·trK2(SB), Z7, Z7
	VBROADCASTI32X4	trellisPos_e(BX), Z15
	VPERMD	Z15, Z6, Z8
	VPERMD	Z15, Z7, Z9
	VMOVDQA32	Z6, Z22
	VMOVDQA32	Z7, Z23
	VPERMW	Z3, Z30, Z6
	VMOVDQU16	Y6, trellisPos_l0(BX)

	// Masks (mode order): K4 node 1 exists, K5 node 0 may end the block
	// (level0 != 0, n <= last), K6 node 1 may.
	VPTESTMQ.BCST	·trLo32(SB), Z2, K1
	VPTESTMQ.BCST	·trHi32(SB), Z2, K2
	KUNPCKBW	K1, K2, K4
	VPTESTMQ.BCST	·trLo32(SB), Z3, K1
	VPTESTMQ.BCST	·trHi32(SB), Z3, K2
	KUNPCKBW	K1, K2, K5
	VPBROADCASTQ	CX, Z6
	VPCMPQ	$5, Z6, Z25, K1
	VPCMPQ	$5, Z6, Z26, K2
	KUNPCKBW	K1, K2, K3
	KANDW	K3, K5, K5
	KANDW	K3, K4, K6

	// Node 0: Z0 (half A) and Z1 (half B).
	LEAQ	·trellisW256(SB), AX
	LEAQ	(AX)(R12*8), AX
	VPMULUDQ	Z27, Z10, Z0
	VPMULUDQ	Z27, Z11, Z1
	VPADDQ	Z16, Z0, Z0
	VPADDQ	Z17, Z1, Z1
	VPCMPQ	$1, Z0, Z1, K1
	VPMINSQ	Z1, Z0, Z0
	VPMULDQ.BCST	(AX), Z4, Z1
	VPADDQ	Z1, Z0, Z0
	VPSRLQ	$32, Z10, Z10
	VPSRLQ	$32, Z11, Z11
	VPMULUDQ	Z27, Z10, Z1
	VPMULUDQ	Z27, Z11, Z2
	VPADDQ	Z19, Z1, Z1
	VPADDQ	Z20, Z2, Z2
	VPCMPQ	$1, Z1, Z2, K2
	VPMINSQ	Z2, Z1, Z1
	VPSRLQ	$32, Z4, Z4
	VPMULDQ.BCST	(AX), Z4, Z2
	VPADDQ	Z2, Z1, Z1
	KUNPCKBW	K1, K2, K3
	KMOVW	K3, trellisPos_p0(BX)

	// Node 1: Z2 (half A) and Z3 (half B).
	VPMULUDQ	Z27, Z13, Z2
	VPMULUDQ	Z27, Z14, Z3
	VPADDQ	Z16, Z2, Z2
	VPADDQ	Z17, Z3, Z3
	VPCMPQ	$1, Z2, Z3, K1
	VPMINSQ	Z3, Z2, Z2
	VPMULDQ.BCST	(AX), Z5, Z3
	VPADDQ	Z3, Z2, Z2
	VPSRLQ	$32, Z13, Z13
	VPSRLQ	$32, Z14, Z14
	VPMULUDQ	Z27, Z13, Z3
	VPMULUDQ	Z27, Z14, Z6
	VPADDQ	Z19, Z3, Z3
	VPADDQ	Z20, Z6, Z6
	VPCMPQ	$1, Z3, Z6, K2
	VPMINSQ	Z6, Z3, Z3
	VPSRLQ	$32, Z5, Z5
	VPMULDQ.BCST	(AX), Z5, Z6
	VPADDQ	Z6, Z3, Z3
	KUNPCKBW	K1, K2, K3
	KMOVW	K3, trellisPos_p1(BX)

	// End of block after node 0, then after node 1.
	VPMULUDQ	Z27, Z8, Z6
	VPADDQ	Z0, Z6, Z6
	VPCMPQ	$1, Z18, Z6, K5, K1
	VMOVDQA64	Z6, K1, Z18
	VPSRLQ	$32, Z8, Z8
	VPMULUDQ	Z27, Z8, Z7
	VPADDQ	Z1, Z7, Z7
	KSHIFTRW	$8, K5, K2
	VPCMPQ	$1, Z21, Z7, K2, K2
	VMOVDQA64	Z7, K2, Z21
	KUNPCKBW	K1, K2, K3
	KANDNW	K7, K3, K7
	VPBROADCASTD	CX, K3, Z24
	VPMULUDQ	Z27, Z9, Z6
	VPADDQ	Z2, Z6, Z6
	VPCMPQ	$1, Z18, Z6, K6, K1
	VMOVDQA64	Z6, K1, Z18
	VPSRLQ	$32, Z9, Z9
	VPMULUDQ	Z27, Z9, Z7
	VPADDQ	Z3, Z7, Z7
	KSHIFTRW	$8, K6, K2
	VPCMPQ	$1, Z21, Z7, K2, K2
	VMOVDQA64	Z7, K2, Z21
	KUNPCKBW	K1, K2, K3
	KORW	K3, K7, K7
	VPBROADCASTD	CX, K3, Z24

	// Scores of the next position.
	VMOVDQA64	Z0, Z16
	VMOVDQA64	Z1, Z19
	VPBLENDMQ	Z2, Z28, K4, Z17
	KSHIFTRW	$8, K4, K1
	VPBLENDMQ	Z3, Z28, K1, Z20
	ADDQ	$trellisPos__size, BX
	INCQ	CX
	CMPQ	CX, trellisScratch_maxLast(DI)
	JLE	trloop

	// Backtracking.
	VPXORD	Z0, Z0, Z0
	VPXORD	Z1, Z1, Z1
	VPXORD	Z2, Z2, Z2
	VPXORD	Z3, Z3, Z3
	VPXORD	Z4, Z4, Z4
	VPXORD	Z5, Z5, Z5
	VPXORD	Z6, Z6, Z6
	VPXORD	Z7, Z7, Z7
	VPTERNLOGD	$0xff, Z31, Z31, Z31
	VPXORD	Z30, Z30, Z30
	VMOVDQU16	·trOutIdx+0(SB), Z8
	VMOVDQU16	·trOutIdx+64(SB), Z9
	VMOVDQU16	·trOutIdx+128(SB), Z10
	VMOVDQU16	·trOutIdx+192(SB), Z11
	VMOVDQU16	·trOutIdx+256(SB), Z12
	VMOVDQU16	·trOutIdx+320(SB), Z13
	VMOVDQU16	·trOutIdx+384(SB), Z14
	VMOVDQU16	·trOutIdx+448(SB), Z15
	MOVQ	trellisScratch_maxLast(DI), CX
	IMUL3Q	$trellisPos__size, CX, AX
	LEAQ	trellisScratch_pos(DI)(AX*1), BX

trback:
	VPBROADCASTD	CX, Z20
	VPCMPD	$5, Z20, Z24, K1 // on the path: n <= BN
	VMOVDQU16	trellisPos_l0(BX), Y21
	VPSUBW	Z31, Z21, K7, Z21
	KMOVW	trellisPos_s(BX), K2
	VPSUBW	Z21, Z30, K2, Z21
	VMOVDQU16.Z	Z21, K1, Z21
	MOVL	$0x10001, AX
	SHLL	CX, AX
	KMOVD	AX, K3
	VPERMW	Z21, Z8, K3, Z0
	VPERMW	Z21, Z9, K3, Z1
	VPERMW	Z21, Z10, K3, Z2
	VPERMW	Z21, Z11, K3, Z3
	VPERMW	Z21, Z12, K3, Z4
	VPERMW	Z21, Z13, K3, Z5
	VPERMW	Z21, Z14, K3, Z6
	VPERMW	Z21, Z15, K3, Z7
	KMOVW	trellisPos_p1(BX), K4
	KMOVW	trellisPos_p0(BX), K5
	KANDW	K7, K4, K4
	KANDNW	K5, K7, K5
	KORW	K4, K5, K4 // predecessor
	KANDW	K1, K4, K4
	KANDNW	K7, K1, K5
	KORW	K4, K5, K7
	SUBQ	$trellisPos__size, BX
	DECQ	CX
	CMPQ	CX, trellisScratch_first(DI)
	JGE	trback

	// Summaries: a.info[m] = (BN+1) | (non-zero levels at n >= 1) << 8.
	MOVQ	a+0(FP), R9
	VMOVDQU32	Z24, trellisScratch_bn(DI)

#define TRINFO(Z, M) \
	VPTESTMW	Z, Z, K1 \
	KMOVD	K1, AX \
	MOVL	AX, DX \
	ANDL	$0xfffe, DX \
	POPCNTL	DX, DX \
	SHLL	$8, DX \
	MOVL	trellisScratch_bn+4*M(DI), BX \
	INCL	BX \
	ORL	BX, DX \
	MOVW	DX, trellisArgs_info+2*M(R9) \
	SHRL	$16, AX \
	ANDL	$0xfffe, AX \
	POPCNTL	AX, AX \
	SHLL	$8, AX \
	MOVL	trellisScratch_bn+4*M+4(DI), BX \
	INCL	BX \
	ORL	BX, AX \
	MOVW	AX, trellisArgs_info+2*M+2(R9)

	TRINFO(Z0, 0)
	TRINFO(Z1, 2)
	TRINFO(Z2, 4)
	TRINFO(Z3, 6)
	TRINFO(Z4, 8)
	TRINFO(Z5, 10)
	TRINFO(Z6, 12)
	TRINFO(Z7, 14)

	// Levels to w.stage, the dequantized coefficients (natural order)
	// over the staged input, then out to the blocks.
	VMOVDQU64	Z0, trellisScratch_stage+0(DI)
	VMOVDQU64	Z1, trellisScratch_stage+64(DI)
	VMOVDQU64	Z2, trellisScratch_stage+128(DI)
	VMOVDQU64	Z3, trellisScratch_stage+192(DI)
	VMOVDQU64	Z4, trellisScratch_stage+256(DI)
	VMOVDQU64	Z5, trellisScratch_stage+320(DI)
	VMOVDQU64	Z6, trellisScratch_stage+384(DI)
	VMOVDQU64	Z7, trellisScratch_stage+448(DI)
	VMOVDQU16	·trInvZZ2(SB), Z8
	VBROADCASTI64X4	matrix_q16(R8), Z9

#define TRDEQ(Z, OFF) \
	VPERMW	Z, Z8, Z10 \
	VPMULLW	Z9, Z10, Z10 \
	VMOVDQU64	Z10, trellisScratch_deq+OFF(DI)

	TRDEQ(Z0, 0)
	TRDEQ(Z1, 64)
	TRDEQ(Z2, 128)
	TRDEQ(Z3, 192)
	TRDEQ(Z4, 256)
	TRDEQ(Z5, 320)
	TRDEQ(Z6, 384)
	TRDEQ(Z7, 448)
	MOVQ	trellisScratch_first(DI), CX
	MOVL	$0xffff, DX
	SHLL	CX, DX
	KMOVW	DX, K1 // positions >= first
	XORL	CX, CX
	LEAQ	trellisScratch_stage(DI), BX

trout:
	MOVQ	trellisArgs_out(R9)(CX*8), DX
	VMOVDQU16	(BX), Y0
	VMOVDQU16	Y0, K1, (DX)
	MOVQ	trellisArgs_in(R9)(CX*8), DX
	VMOVDQU16	trellisScratch_deq-trellisScratch_stage(BX), Y0
	VMOVDQU16	Y0, K1, (DX)
	ADDQ	$32, BX
	INCQ	CX
	CMPQ	CX, trellisScratch_lanes(DI)
	JLT	trout

	VPXORD	Z5, Z5, Z5
	VPCMPD	$5, Z5, Z24, K1
	KMOVW	K1, AX
	MOVL	AX, ret+16(FP)
	VZEROUPPER
	RET
