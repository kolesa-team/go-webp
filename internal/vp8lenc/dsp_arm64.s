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

// Kernels of the lossless encoder on arm64 (see dsp_arm64.go for the
// wrappers and their bound checks). Algorithms adapted from libwebp
// (src/dsp/lossless_enc.c, lossless_enc_neon.c, BSD-3-Clause) and from the
// amd64 kernels (dsp_amd64.s); every kernel is bit-exact with the Go
// reference it replaces.

// The Go assembler lacks some instructions; they are encoded with WORD
// (encodings as in internal/vp8l/dsp_arm64.s).

// UABD Vd.16B, Vn.16B, Vm.16B
#define UABD_16B(d, n, m) WORD $(0x6E207400 | ((m)<<16) | ((n)<<5) | (d))
// UADDLP Vd.8H, Vn.16B
#define UADDLP_8H(d, n) WORD $(0x6E202800 | ((n)<<5) | (d))
// UADDLP Vd.4S, Vn.8H
#define UADDLP_4S(d, n) WORD $(0x6E602800 | ((n)<<5) | (d))

// ---------------------------------------------------------------------------
// predictRow: residuals of the 14 spatial predictors (libwebp
// PredictorSub*_SSE2 in NEON, as predictRowSSE41), out[i] = cur[i] -
// pred(i) per byte, for i in [0, n).
//
// Arguments: R0 = mode, R1 = &cur[x0], R2 = &up[x0], R3 = &out[0],
// R4 = 4*n. The neighbours of pixel i are L = cur[i-1], T = up[i],
// TL = up[i-1] and TR = up[i+1] (the wrapper checks that cur[x0-1:x1] and
// up[x0-1:x1+1] are in bounds). The blocks of 4 pixels are independent: R5
// walks them (a byte offset), R6 is the offset of the last full block, and
// a partial last block is computed again as the full block ending at n
// (overlapping the previous one, with the same values), so nothing outside
// the rows is touched. Needs n >= 4.
//
// average2 (floor of the per-byte mean) is UHADD. Predictor 11 (select)
// compares the sums of the absolute byte differences |L-TL| and |T-TL| of
// each pixel (UABD, then two pairwise widening adds); 12 and 13 work on
// 16-bit lanes and clamp with SQXTUN.
//
// R8 = &cur[x0+i], R9 = &up[x0+i], V0 = the block of cur, V30 = 0xff000000
// (ARGB black).

// PR_LOAD loads the block at R5 into V0 and sets R8 and R9.
#define PR_LOAD \
	ADD   R5, R1, R8; \
	ADD   R5, R2, R9; \
	FMOVQ (R8), F0

// PR_NEXT stores the residuals V0 - V1 of the block at R5 and moves to the
// next block, or to the overlapping last block, or returns.
#define PR_NEXT(loop) \
	VSUB  V1.B16, V0.B16, V0.B16; \
	ADD   R5, R3, R10;            \
	FMOVQ F0, (R10);              \
	ADD   $16, R5;                \
	CMP   R6, R5;                 \
	BLE   loop;                   \
	CMP   R4, R5;                 \
	BEQ   pr_done;                \
	MOVD  R6, R5;                 \
	B     loop

// func predictRowNEON(mode int, cur, up, out *uint32, n int)
TEXT ·predictRowNEON(SB), NOSPLIT, $0-40
	MOVD  mode+0(FP), R0
	MOVD  cur+8(FP), R1
	MOVD  up+16(FP), R2
	MOVD  out+24(FP), R3
	MOVD  n+32(FP), R4
	LSL   $2, R4
	SUB   $16, R4, R6
	MOVD  ZR, R5
	MOVW  $0xff000000, R7
	VDUP  R7, V30.S4
	CMP   $7, R0
	BHS   pr_hi
	CBZ   R0, pr_m0
	CMP   $1, R0
	BEQ   pr_m1
	CMP   $2, R0
	BEQ   pr_m2
	CMP   $3, R0
	BEQ   pr_m3
	CMP   $4, R0
	BEQ   pr_m4
	CMP   $5, R0
	BEQ   pr_m5
	B     pr_m6

pr_hi:
	CMP $7, R0
	BEQ pr_m7
	CMP $8, R0
	BEQ pr_m8
	CMP $9, R0
	BEQ pr_m9
	CMP $10, R0
	BEQ pr_m10
	CMP $11, R0
	BEQ pr_m11
	CMP $12, R0
	BEQ pr_m12
	B   pr_m13

pr_m0: // black
	PR_LOAD
	VMOV  V30.B16, V1.B16
	PR_NEXT(pr_m0)

pr_m1: // L
	PR_LOAD
	FMOVQ -4(R8), F1
	PR_NEXT(pr_m1)

pr_m2: // T
	PR_LOAD
	FMOVQ (R9), F1
	PR_NEXT(pr_m2)

pr_m3: // TR
	PR_LOAD
	FMOVQ 4(R9), F1
	PR_NEXT(pr_m3)

pr_m4: // TL
	PR_LOAD
	FMOVQ -4(R9), F1
	PR_NEXT(pr_m4)

pr_m5: // avg(avg(L, TR), T)
	PR_LOAD
	FMOVQ  -4(R8), F1
	FMOVQ  4(R9), F2
	FMOVQ  (R9), F3
	VUHADD V2.B16, V1.B16, V1.B16
	VUHADD V3.B16, V1.B16, V1.B16
	PR_NEXT(pr_m5)

pr_m6: // avg(L, TL)
	PR_LOAD
	FMOVQ  -4(R8), F1
	FMOVQ  -4(R9), F2
	VUHADD V2.B16, V1.B16, V1.B16
	PR_NEXT(pr_m6)

pr_m7: // avg(L, T)
	PR_LOAD
	FMOVQ  -4(R8), F1
	FMOVQ  (R9), F2
	VUHADD V2.B16, V1.B16, V1.B16
	PR_NEXT(pr_m7)

pr_m8: // avg(TL, T)
	PR_LOAD
	FMOVQ  -4(R9), F1
	FMOVQ  (R9), F2
	VUHADD V2.B16, V1.B16, V1.B16
	PR_NEXT(pr_m8)

pr_m9: // avg(T, TR)
	PR_LOAD
	FMOVQ  (R9), F1
	FMOVQ  4(R9), F2
	VUHADD V2.B16, V1.B16, V1.B16
	PR_NEXT(pr_m9)

pr_m10: // avg(avg(L, TL), avg(T, TR))
	PR_LOAD
	FMOVQ  -4(R8), F1
	FMOVQ  -4(R9), F2
	FMOVQ  (R9), F3
	FMOVQ  4(R9), F4
	VUHADD V2.B16, V1.B16, V1.B16
	VUHADD V4.B16, V3.B16, V3.B16
	VUHADD V3.B16, V1.B16, V1.B16
	PR_NEXT(pr_m10)

pr_m11: // select: L if sum|L-TL| > sum|T-TL|, else T
	PR_LOAD
	FMOVQ -4(R8), F2       // L
	FMOVQ (R9), F3         // T
	FMOVQ -4(R9), F4       // TL
	UABD_16B(5, 3, 4)      // |T-TL|
	UABD_16B(6, 2, 4)      // |L-TL|
	UADDLP_8H(5, 5)
	UADDLP_8H(6, 6)
	UADDLP_4S(5, 5)        // pa = sum|T-TL|
	UADDLP_4S(6, 6)        // pb = sum|L-TL|
	VCMGT V5.S4, V6.S4, V1.S4 // pb > pa
	VBSL  V3.B16, V2.B16, V1.B16
	PR_NEXT(pr_m11)

pr_m12: // clamp(L + T - TL)
	PR_LOAD
	FMOVQ    -4(R8), F2
	FMOVQ    (R9), F3
	FMOVQ    -4(R9), F4
	VUXTL    V2.B8, V5.H8
	VUXTL2   V2.B16, V6.H8
	VUADDW   V3.B8, V5.H8, V5.H8
	VUADDW2  V3.B16, V6.H8, V6.H8
	VUXTL    V4.B8, V7.H8
	VUXTL2   V4.B16, V16.H8
	VSUB     V7.H8, V5.H8, V5.H8
	VSUB     V16.H8, V6.H8, V6.H8
	VSQXTUN  V5.H8, V1.B8
	VSQXTUN2 V6.H8, V1.B16
	PR_NEXT(pr_m12)

pr_m13: // clamp(a + (a - TL) / 2), a = avg(L, T)
	PR_LOAD
	FMOVQ    -4(R8), F2
	FMOVQ    (R9), F3
	FMOVQ    -4(R9), F4
	VUHADD   V3.B16, V2.B16, V2.B16 // a
	VUXTL    V2.B8, V5.H8
	VUXTL2   V2.B16, V6.H8
	VUXTL    V4.B8, V7.H8
	VUXTL2   V4.B16, V16.H8
	VSUB     V7.H8, V5.H8, V7.H8    // a - TL
	VSUB     V16.H8, V6.H8, V16.H8
	VSSHR    $15, V7.H8, V17.H8     // -1 where negative
	VSSHR    $15, V16.H8, V18.H8
	VSUB     V17.H8, V7.H8, V7.H8   // rounds the halving towards 0
	VSUB     V18.H8, V16.H8, V16.H8
	VSSHR    $1, V7.H8, V7.H8
	VSSHR    $1, V16.H8, V16.H8
	VADD     V7.H8, V5.H8, V5.H8
	VADD     V16.H8, V6.H8, V6.H8
	VSQXTUN  V5.H8, V1.B8
	VSQXTUN2 V6.H8, V1.B16
	PR_NEXT(pr_m13)

pr_done:
	RET

// ---------------------------------------------------------------------------
// Hash chain search (libwebp VP8LHashChainFill with VectorMismatch).

// MISMATCH sets R7 to the length of the common prefix of the uint32 at R24
// and at R23, at most R13: 4 at a time while 4 more fit (two 16-byte load
// pairs, exclusive or; the first difference is found with RBIT and CLZ),
// then one at a time. Clobbers R4, R5, R8-R12.
#define MISMATCH(loop, diff, tail, done) \
	MOVD  R24, R8;              \
	MOVD  R23, R9;              \
	MOVD  ZR, R7;               \
	SUB   $4, R13, R12;         \
loop:                           \
	CMP   R12, R7;              \
	BGT   tail;                 \
	LDP.P 16(R8), (R4, R5);     \
	LDP.P 16(R9), (R10, R11);   \
	EOR   R4, R10, R4;          \
	EOR   R5, R11, R5;          \
	ORR   R4, R5, R10;          \
	CBNZ  R10, diff;            \
	ADD   $4, R7;               \
	B     loop;                 \
diff:                           \
	CMP   ZR, R4;               \
	CSEL  EQ, R5, R4, R4;       \
	CSET  EQ, R10;              \
	ADD   R10<<1, R7, R7;       \
	RBIT  R4, R4;               \
	CLZ   R4, R4;               \
	ADD   R4>>5, R7, R7;        \
	B     done;                 \
tail:                           \
	CMP   R13, R7;              \
	BGE   done;                 \
	MOVWU.P 4(R8), R4;          \
	MOVWU.P 4(R9), R10;         \
	CMPW  R4, R10;              \
	BNE   done;                 \
	ADD   $1, R7;               \
	B     tail;                 \
done:

// func hcRunNEON(s *hcSearcher, hi, lo, stop int, marks *uint64, pf int) (last, next int)
//
// hcSearcher.runGo (see its comment): from base = hi down to stop, search
// the best match at base (the distances xsize and 1 first unless
// lowEffort, then the hash chain from chain[base], at most iterMax-1
// links within the window, a candidate being compared in full only when
// its pixel at the current best length matches), mark base, and write the
// match into ol, extended to the left. Before each search, the first node
// of the chain of the search pf positions below is prefetched (pixels and
// link; pf = 0: none).
// R0 = argb, R1 = chain, R2 = ol, R3 = base, R6 = marks, R13 = maxLen,
// R14 = lengthMax, R15 = iter, R16 = minPos, R17 = p, R19 = bestLen,
// R20 = bestDist, R21 = argb[base+bestLen], R22 = last, R23 = &argb[base],
// R25 = &argb[bestLen] (the candidate p is compared at (R25)(p<<2)).
TEXT ·hcRunNEON(SB), NOSPLIT, $0-64
	MOVD  s+0(FP), R4
	MOVD  hcSearcher_argb(R4), R0
	MOVD  hcSearcher_chain(R4), R1
	MOVD  hcSearcher_ol(R4), R2
	MOVD  hi+8(FP), R3
	MOVD  marks+32(FP), R6
	MOVD  ZR, R22

hc_search:
	MOVD stop+24(FP), R4
	CMP  R4, R3
	BLT  hc_finish
	MOVD pf+40(FP), R4
	CBZ  R4, hc_nopf
	SUBS R4, R3, R4
	BLT  hc_nopf
	MOVW (R1)(R4<<2), R4
	TBNZ $63, R4, hc_nopf
	ADD  R4<<2, R0, R5
	PRFM (R5), PLDL1KEEP
	ADD  R4<<2, R1, R5
	PRFM (R5), PLDL1KEEP

hc_nopf:
	MOVD  s+0(FP), R4
	MOVD  hcSearcher_size(R4), R13
	SUB   R3, R13, R13
	SUB   $1, R13                  // maxLen = min(size-1-base, maxLength)
	MOVD  $4095, R5
	CMP   R5, R13
	CSEL  GT, R5, R13, R13
	MOVD  $256, R5
	CMP   R5, R13
	CSEL  GT, R5, R13, R14         // lengthMax = min(maxLen, 256)
	MOVD  hcSearcher_iterMax(R4), R15
	MOVD  hcSearcher_window(R4), R5
	SUBS  R5, R3, R16
	CSEL  LT, ZR, R16, R16         // minPos = max(base-window, 0)
	MOVW  (R1)(R3<<2), R17
	MOVD  ZR, R19
	MOVD  ZR, R20
	ADD   R3<<2, R0, R23
	MOVBU hcSearcher_lowEffort(R4), R5
	CBNZ  R5, hc_walkinit
	MOVD  hcSearcher_xsize(R4), R5
	CMP   R5, R3
	BLT   hc_d1
	SUB   R5<<2, R23, R24
	MOVWU (R24), R4
	MOVWU (R23), R7
	CMPW  R4, R7
	BNE   hc_xsdone
	MISMATCH(hc_m1loop, hc_m1diff, hc_m1tail, hc_m1done)
	CBZ   R7, hc_xsdone
	MOVD  R7, R19
	MOVD  s+0(FP), R4
	MOVD  hcSearcher_xsize(R4), R20

hc_xsdone:
	SUB $1, R15

hc_d1:
	ADD   R19<<2, R23, R4
	MOVWU -4(R4), R5
	MOVWU (R4), R4
	CMPW  R4, R5
	BNE   hc_d1done
	SUB   $4, R23, R24
	MISMATCH(hc_m2loop, hc_m2diff, hc_m2tail, hc_m2done)
	CMP   R7, R19
	BGE   hc_d1done
	MOVD  R7, R19
	MOVD  $1, R20

hc_d1done:
	SUB $1, R15
	CMP $4095, R19
	BNE hc_walkinit
	SUB $1, R16, R17

hc_walkinit:
	MOVWU (R23)(R19<<2), R21
	ADD   R19<<2, R0, R25

hc_walk:
	CMP   R16, R17
	BLT   hc_found
	SUBS  $1, R15
	BLE   hc_found
	MOVWU (R25)(R17<<2), R4
	CMPW  R21, R4
	BNE   hc_next
	ADD   R17<<2, R0, R24
	MISMATCH(hc_m3loop, hc_m3diff, hc_m3tail, hc_m3done)
	CMP   R7, R19
	BGE   hc_next
	MOVD  R7, R19
	SUB   R17, R3, R20
	MOVWU (R23)(R19<<2), R21
	ADD   R19<<2, R0, R25
	CMP   R14, R19
	BGE   hc_found

hc_next:
	MOVW (R1)(R17<<2), R17
	B    hc_walk

hc_found:
	CBZ  R6, hc_nomark
	LSR  $6, R3, R4
	MOVD (R6)(R4<<3), R5
	MOVD $1, R7
	LSL  R3, R7, R7
	ORR  R7, R5, R5
	MOVD R5, (R6)(R4<<3)

hc_nomark:
	MOVD R3, R22
	MOVD R3, R13                   // maxBase
	MOVD lo+16(FP), R5

hc_ext: // ol[base] = dist<<12 | bestLen, then extend to the left
	ORR   R20<<12, R19, R4
	MOVW  R4, (R2)(R3<<2)
	SUB   $1, R3
	CBZ   R20, hc_search
	CBZ   R3, hc_search
	CMP   R5, R3
	BLT   hc_search
	CMP   R20, R3
	BLT   hc_search
	SUB   R20, R3, R4
	MOVWU (R0)(R4<<2), R4
	MOVWU (R0)(R3<<2), R7
	CMPW  R4, R7
	BNE   hc_search
	CMP   $4095, R19
	BNE   hc_extinc
	CMP   $1, R20
	BEQ   hc_ext
	ADD   $4095, R3, R4
	CMP   R13, R4
	BLT   hc_search
	B     hc_ext

hc_extinc:
	ADD  $1, R19
	MOVD R3, R13
	B    hc_ext

hc_finish:
	MOVD R22, last+48(FP)
	MOVD R3, next+56(FP)
	RET

// ---------------------------------------------------------------------------
// func rleNEON(argb *uint32, n, xsize, i int, refs *pixOrCopy, room int) (count, next int)
//
// The parse loop of backwardRefsRleGo from position i (1 <= i), as
// rleSSE41: at most room references are written to refs. A pixel equal to
// neither its left nor its top neighbor is a literal; otherwise the
// lengths of the matches at distances 1 and xsize (at most
// min(n-i, maxLength)) are measured with MISMATCH and the longer one of at
// least minLength (distance 1 on a tie) is taken, else a literal. Returns
// the references written and the next position.
// R0 = argb, R1 = n, R2 = xsize, R3 = i, R6 = next reference, R14 = end of
// refs, R15 = length at distance 1, R23 = &argb[i]; MISMATCH as in
// hcRunNEON.
TEXT ·rleNEON(SB), NOSPLIT, $0-64
	MOVD argb+0(FP), R0
	MOVD n+8(FP), R1
	MOVD xsize+16(FP), R2
	MOVD i+24(FP), R3
	MOVD refs+32(FP), R6
	MOVD room+40(FP), R14
	ADD  R14<<3, R6, R14

rle_loop:
	CMP   R1, R3
	BGE   rle_done
	CMP   R14, R6
	BEQ   rle_done
	ADD   R3<<2, R0, R23
	MOVWU (R23), R16
	MOVWU -4(R23), R17
	CMPW  R16, R17
	BEQ   rle_match
	CMP   R2, R3
	BLT   rle_lit
	SUB   R2<<2, R23, R19
	MOVWU (R19), R17
	CMPW  R16, R17
	BEQ   rle_match

rle_lit:
	ORR  $(4<<32), R16, R17 // val | (1<<2 | modeLiteral)<<32
	MOVD R17, (R6)
	ADD  $8, R6
	ADD  $1, R3
	B    rle_loop

rle_match:
	SUB  R3, R1, R13
	MOVD $4095, R17
	CMP  R17, R13
	CSEL GT, R17, R13, R13
	SUB  $4, R23, R24
	MISMATCH(rle_m1loop, rle_m1diff, rle_m1tail, rle_m1done)
	MOVD R7, R15
	MOVD ZR, R7
	CMP  R2, R3
	BLT  rle_choose
	SUB  R2<<2, R23, R24
	MISMATCH(rle_m2loop, rle_m2diff, rle_m2tail, rle_m2done)

rle_choose:
	CMP  R7, R15
	BLT  rle_prow
	CMP  $4, R15
	BLT  rle_prow
	LSL  $2, R15, R17
	ORR  $2, R17          // len<<2 | modeCopy
	LSL  $32, R17
	ORR  $1, R17          // distance 1
	MOVD R17, (R6)
	ADD  $8, R6
	ADD  R15, R3
	B    rle_loop

rle_prow:
	CMP  $4, R7
	BLT  rle_lit2
	LSL  $2, R7, R17
	ORR  $2, R17
	LSL  $32, R17
	ORR  R2, R17          // distance xsize
	MOVD R17, (R6)
	ADD  $8, R6
	ADD  R7, R3
	B    rle_loop

rle_lit2:
	MOVWU (R23), R16
	B     rle_lit

rle_done:
	MOVD refs+32(FP), R17
	SUB  R17, R6, R6
	LSR  $3, R6
	MOVD R6, count+48(FP)
	MOVD R3, next+56(FP)
	RET

// ---------------------------------------------------------------------------
// func cacheCountsNEON(argb *uint32, npix int, refs *pixOrCopy, nrefs, maxBits int, h *cacheHistos) int
//
// The counting loop of bestCacheBitsGo (1 <= maxBits <= 10), as
// cacheCountsSSE41: for each literal, its channels are counted for the
// cache size 0, then for each cache size i from maxBits down to 1 (the key
// of size i is the key of maxBits shifted right) either the cache hit
// (lit[i][280+key]) or, on a miss, the channels, the cache taking the
// pixel; for each copy, its length prefix is counted for every size and
// each pixel that differs from the previous one goes into every cache.
// Returns the number of pixels covered, or -1 when a reference does not
// fit argb (or has a length the Go code would reject: 0 or above 4096) —
// the caller then runs the Go code.
// R0 = argb, R1 = npix, R2 = ref, R3 = end of refs, R4 = maxBits, R5 = h,
// R6 = 32-maxBits, R7 = pos, R9 = pixel, R10-R13 = its alpha, red, green
// and blue, R14 = key, R15 = cache size, R21 = the hash multiplier.

// INC32 increments the uint32 at (base)(idx<<2); t is clobbered.
#define INC32(base, idx, t) \
	MOVWU (base)(idx<<2), t; \
	ADDW  $1, t;             \
	MOVW  t, (base)(idx<<2)

TEXT ·cacheCountsNEON(SB), NOSPLIT, $0-56
	MOVD argb+0(FP), R0
	MOVD npix+8(FP), R1
	MOVD refs+16(FP), R2
	MOVD nrefs+24(FP), R3
	ADD  R3<<3, R2, R3
	MOVD maxBits+32(FP), R4
	MOVD h+40(FP), R5
	MOVD $32, R6
	SUB  R4, R6, R6
	MOVD ZR, R7
	MOVW $0x1e35a7bd, R21

cc_ref:
	CMP   R3, R2
	BEQ   cc_ok
	MOVWU 4(R2), R8
	TST   $3, R8
	BNE   cc_copy
	CMP   R1, R7
	BHS   cc_bad
	MOVWU (R0)(R7<<2), R9
	ADD   $1, R7
	ADD   $8, R2
	LSRW  $24, R9, R10
	UBFX  $16, R9, $8, R11
	UBFX  $8, R9, $8, R12
	AND   $0xff, R9, R13
	ADD   $cacheHistos_alpha, R5, R16
	INC32(R16, R10, R17)
	ADD   $cacheHistos_red, R5, R16
	INC32(R16, R11, R17)
	ADD   $cacheHistos_blue, R5, R16
	INC32(R16, R13, R17)
	MOVD  cacheHistos_lit(R5), R16
	INC32(R16, R12, R17)
	MULW  R21, R9, R14
	LSRW  R6, R14, R14
	MOVD  R4, R15

cc_lvl:
	ADD   R15<<3, R5, R16
	MOVD  cacheHistos_cache(R16), R17
	MOVWU (R17)(R14<<2), R19
	CMPW  R9, R19
	BNE   cc_miss
	MOVD  cacheHistos_lit(R16), R17
	ADD   $1120, R17                 // lit[280+key]
	INC32(R17, R14, R19)
	B     cc_lvlnext

cc_miss:
	MOVW R9, (R17)(R14<<2)
	ADD  R15<<10, R5, R20            // + 1024*i: the histograms of size i
	ADD  $cacheHistos_alpha, R20, R22
	INC32(R22, R10, R17)
	ADD  $cacheHistos_red, R20, R22
	INC32(R22, R11, R17)
	ADD  $cacheHistos_blue, R20, R22
	INC32(R22, R13, R17)
	MOVD cacheHistos_lit(R16), R22
	INC32(R22, R12, R17)

cc_lvlnext:
	LSRW $1, R14
	SUBS $1, R15
	BNE  cc_lvl
	B    cc_ref

cc_copy:
	LSRW  $2, R8                     // length
	CBZW  R8, cc_bad
	CMPW  $4096, R8
	BHI   cc_bad
	ADD   R8, R7, R16
	CMP   R1, R16
	BHI   cc_bad
	ADD   $8, R2
	SUBW  $1, R8, R17                // prefix code of the length
	CMPW  $4, R17
	BLO   cc_code
	CLZW  R17, R19
	MOVW  $31, R20
	SUBW  R19, R20, R19              // highest bit
	SUBW  $1, R19, R20
	LSRW  R20, R17, R20
	ANDW  $1, R20
	ADDW  R19<<1, R20, R17

cc_code:
	MOVD R4, R15

cc_codeloop:
	ADD  R15<<3, R5, R16
	MOVD cacheHistos_lit(R16), R19
	ADD  $1024, R19                  // lit[256+code]
	INC32(R19, R17, R20)
	SUBS $1, R15
	BGE  cc_codeloop
	ADD  R8, R7, R8                  // end of the copy
	MOVWU (R0)(R7<<2), R9
	MVNW R9, R9                      // prev

cc_px:
	MOVWU (R0)(R7<<2), R10
	CMPW  R9, R10
	BEQ   cc_pxnext
	MOVD  R10, R9
	MULW  R21, R10, R14
	LSRW  R6, R14, R14
	MOVD  R4, R15

cc_ins:
	ADD  R15<<3, R5, R16
	MOVD cacheHistos_cache(R16), R17
	MOVW R9, (R17)(R14<<2)
	LSRW $1, R14
	SUBS $1, R15
	BNE  cc_ins

cc_pxnext:
	ADD $1, R7
	CMP R8, R7
	BLT cc_px
	B   cc_ref

cc_ok:
	MOVD R7, ret+48(FP)
	RET

cc_bad:
	MOVD $-1, R7
	MOVD R7, ret+48(FP)
	RET

// ---------------------------------------------------------------------------
// Entropy helpers. They keep the floating-point operations of the Go code
// as the arm64 compiler emits them, in its order, so that the results are
// bit-identical: only the integer bookkeeping (which bins to visit)
// changes.

// SLOG2_SLOW sets F2 to slog2Slow(R7) (R7 >= 4096, zero-extended):
// float64(v) * (log2Tab[m] + float64(shift) + float64(rem) /
// (float64(m) * Ln2 * float64(1<<shift))) with shift = Len32(v) - 12,
// m = v >> shift, rem = v & (1<<shift - 1), as entropy.go evaluates it
// (no fused operation). Clobbers R19-R22, F3-F5; F14 holds Ln2.
#define SLOG2_SLOW \
	CLZW   R7, R19;            \
	MOVD   $20, R20;           \
	SUB    R19, R20, R19;      \
	LSRW   R19, R7, R20;       \
	MOVD   $1, R21;            \
	LSL    R19, R21, R21;      \
	SUB    $1, R21, R22;       \
	ANDW   R7, R22, R22;       \
	SCVTFD R22, F3;            \
	SCVTFD R20, F4;            \
	FMULD  F14, F4, F4;        \
	SCVTFD R21, F5;            \
	FMULD  F5, F4, F4;         \
	FDIVD  F4, F3, F3;         \
	MOVD   $·log2Tab(SB), R22; \
	FMOVD  (R22)(R20<<3), F2;  \
	SCVTFD R19, F5;            \
	FADDD  F5, F2, F2;         \
	FADDD  F3, F2, F2;         \
	SCVTFD R7, F5;             \
	FMULD  F5, F2, F2

// SLOG2 sets F2 to slog2(R7) (R8 = &slog2Tab), through slow (which jumps
// back to back) for R7 >= 4096.
#define SLOG2(slow, back) \
	CMPW  $4096, R7;          \
	BHS   slow;               \
	FMOVD (R8)(R7<<3), F2;    \
back:

// NZMASK sets R5 to the mask of the non-zero int32 among the 16 in
// V0-V3: bit 4k+3 for lane k (CMTST, narrowed to bytes, packed 4 bits per
// lane by SHRN). Clobbers V0-V3, V24-V26.
#define NZMASK \
	VCMTST V0.S4, V0.S4, V0.S4; \
	VCMTST V1.S4, V1.S4, V1.S4; \
	VCMTST V2.S4, V2.S4, V2.S4; \
	VCMTST V3.S4, V3.S4, V3.S4; \
	VXTN   V0.S4, V24.H4;       \
	VXTN2  V1.S4, V24.H8;       \
	VXTN   V2.S4, V25.H4;       \
	VXTN2  V3.S4, V25.H8;       \
	VXTN   V24.H8, V26.B8;      \
	VXTN2  V25.H8, V26.B16;     \
	VSHRN  $4, V26.H8, V26.B8;  \
	FMOVD  F26, R5;             \
	AND    R15, R5, R5

// func combinedShannonEntropyNEON(x, y *[256]int32, acc *accEntropy) float64
//
// combinedShannonEntropyGo (libwebp CombinedShannonEntropy_SSE2 uses the
// same bit-mask walk), as combinedShannonEntropySSE41: for each group of
// 16 bins, a mask of the non-zero bins of x (NZMASK), then for each set
// bit (RBIT, CLZ, clear lowest), bin i: sumX += x[i];
// r += (acc.s[i] - slog2(x[i])) - slog2(x[i]+y[i]), unfused as the Go code
// compiles.
// R0 = x, R1 = y, R2 = acc, R3 = first bin of the group, R5 = mask,
// R8 = &slog2Tab, R10 = sumX, R11 = bin, R15 = 0x8888888888888888,
// F15 = r, F14 = Ln2.
TEXT ·combinedShannonEntropyNEON(SB), NOSPLIT, $0-32
	MOVD  x+0(FP), R0
	MOVD  y+8(FP), R1
	MOVD  acc+16(FP), R2
	MOVD  $·slog2Tab(SB), R8
	MOVD  $0x3fe62e42fefa39ef, R13 // math.Ln2
	FMOVD R13, F14
	MOVD  $0x8888888888888888, R15
	FMOVD accEntropy_total(R2), F15
	FNEGD F15, F15                 // r = -acc.total
	MOVD  ZR, R10
	MOVD  ZR, R3

cse_group:
	ADD  R3<<2, R0, R12
	VLD1 (R12), [V0.S4, V1.S4, V2.S4, V3.S4]
	NZMASK

cse_bin:
	CBZ   R5, cse_next
	RBIT  R5, R12
	CLZ   R12, R12
	SUB   $1, R5, R13
	AND   R13, R5, R5
	ADD   R12>>2, R3, R11
	MOVWU (R0)(R11<<2), R7
	ADDW  R7, R10, R10
	ADD   R11<<3, R2, R12
	FMOVD accEntropy_s(R12), F6
	SLOG2(cse_slow1, cse_back1)
	FSUBD F2, F6, F6
	MOVWU (R1)(R11<<2), R12
	ADDW  R12, R7, R7
	SLOG2(cse_slow2, cse_back2)
	FSUBD F2, F6, F6
	FADDD F6, F15, F15
	B     cse_bin

cse_next:
	ADD   $16, R3
	CMP   $256, R3
	BLT   cse_group
	MOVWU R10, R7
	SLOG2(cse_slow3, cse_back3)
	FADDD F2, F15, F15
	MOVWU accEntropy_sum(R2), R7
	ADDW  R10, R7, R7
	SLOG2(cse_slow4, cse_back4)
	FADDD F2, F15, F15
	FMOVD F15, ret+24(FP)
	RET

cse_slow1:
	SLOG2_SLOW
	B cse_back1

cse_slow2:
	SLOG2_SLOW
	B cse_back2

cse_slow3:
	SLOG2_SLOW
	B cse_back3

cse_slow4:
	SLOG2_SLOW
	B cse_back4

// func accEntropyInitNEON(h *[256]int32, a *accEntropy)
//
// accEntropy.initGo, as accEntropyInitSSE41: a.s is zeroed, then for
// each group of 16 bins the bins are added into 4 lanes of sums (V27) and
// a mask of the non-zero bins is built, and for each set bit (RBIT, CLZ,
// clear lowest), bin i: a.s[i] = slog2(h[i]) and total += a.s[i], in the
// order of the Go loop. The skipped terms of the Go code are slog2(0) =
// +0, and x + (+0) == x for every total it can reach (a sum of
// non-negative terms from +0, never -0), so the total is bit-identical.
// R0 = h, R2 = a, R3 = first bin of the group, R5 = mask, R8 = &slog2Tab,
// R11 = bin, R15 = 0x8888888888888888, F15 = total, F14 = Ln2.
TEXT ·accEntropyInitNEON(SB), NOSPLIT, $0-16
	MOVD  h+0(FP), R0
	MOVD  a+8(FP), R2
	MOVD  $·slog2Tab(SB), R8
	MOVD  $0x3fe62e42fefa39ef, R13 // math.Ln2
	FMOVD R13, F14
	MOVD  $0x8888888888888888, R15
	FMOVD ZR, F15
	VEOR  V27.B16, V27.B16, V27.B16
	VEOR  V28.B16, V28.B16, V28.B16
	VEOR  V29.B16, V29.B16, V29.B16
	VEOR  V30.B16, V30.B16, V30.B16
	VEOR  V31.B16, V31.B16, V31.B16
	ADD   $accEntropy_s, R2, R12
	MOVD  $32, R13

ae_zero:
	VST1.P [V28.D2, V29.D2, V30.D2, V31.D2], 64(R12)
	SUBS   $1, R13
	BNE    ae_zero
	MOVD   ZR, R3

ae_group:
	ADD  R3<<2, R0, R12
	VLD1 (R12), [V0.S4, V1.S4, V2.S4, V3.S4]
	VADD V0.S4, V27.S4, V27.S4
	VADD V1.S4, V27.S4, V27.S4
	VADD V2.S4, V27.S4, V27.S4
	VADD V3.S4, V27.S4, V27.S4
	NZMASK

ae_bin:
	CBZ   R5, ae_next
	RBIT  R5, R12
	CLZ   R12, R12
	SUB   $1, R5, R13
	AND   R13, R5, R5
	ADD   R12>>2, R3, R11
	MOVWU (R0)(R11<<2), R7
	SLOG2(ae_slow, ae_back)
	ADD   R11<<3, R2, R12
	FMOVD F2, accEntropy_s(R12)
	FADDD F2, F15, F15
	B     ae_bin

ae_next:
	ADD   $16, R3
	CMP   $256, R3
	BLT   ae_group
	FMOVD F15, accEntropy_total(R2)
	VADDV V27.S4, V27
	FMOVS F27, R7
	MOVW  R7, accEntropy_sum(R2)
	RET

ae_slow:
	SLOG2_SLOW
	B ae_back

// CHANGEMASK sets R5 to the mask of the positions of [R4, R4+16) where a
// streak ends (a[p]+b[p] != a[p-1]+b[p-1]; R0 = a, R1 = b): bit 4k+3 for
// position R4+k. The 16 equality lanes are narrowed to bytes, and SHRN by
// 4 packs them into 64 bits, 4 bits per lane. Clobbers R16, R17, V0-V7,
// V16-V26.
#define CHANGEMASK \
	ADD    R4<<2, R0, R16;                          \
	ADD    R4<<2, R1, R17;                          \
	VLD1   (R16), [V0.S4, V1.S4, V2.S4, V3.S4];     \
	VLD1   (R17), [V4.S4, V5.S4, V6.S4, V7.S4];     \
	SUB    $4, R16;                                 \
	SUB    $4, R17;                                 \
	VLD1   (R16), [V16.S4, V17.S4, V18.S4, V19.S4]; \
	VLD1   (R17), [V20.S4, V21.S4, V22.S4, V23.S4]; \
	VADD   V4.S4, V0.S4, V0.S4;                     \
	VADD   V5.S4, V1.S4, V1.S4;                     \
	VADD   V6.S4, V2.S4, V2.S4;                     \
	VADD   V7.S4, V3.S4, V3.S4;                     \
	VADD   V20.S4, V16.S4, V16.S4;                  \
	VADD   V21.S4, V17.S4, V17.S4;                  \
	VADD   V22.S4, V18.S4, V18.S4;                  \
	VADD   V23.S4, V19.S4, V19.S4;                  \
	VCMEQ  V16.S4, V0.S4, V0.S4;                    \
	VCMEQ  V17.S4, V1.S4, V1.S4;                    \
	VCMEQ  V18.S4, V2.S4, V2.S4;                    \
	VCMEQ  V19.S4, V3.S4, V3.S4;                    \
	VXTN   V0.S4, V24.H4;                           \
	VXTN2  V1.S4, V24.H8;                           \
	VXTN   V2.S4, V25.H4;                           \
	VXTN2  V3.S4, V25.H8;                           \
	VXTN   V24.H8, V26.B8;                          \
	VXTN2  V25.H8, V26.B16;                         \
	VSHRN  $4, V26.H8, V26.B8;                      \
	FMOVD  F26, R5;                                 \
	MVN    R5, R5;                                  \
	AND    R15, R5, R5

// STREAK ends the streak of value R7 that started at R6 at the position
// R13, as combinedPopulationCostGo does, without branches: with
// nz = (R7 != 0) and long = (length > 3), the long streaks are counted and
// their lengths summed per kind in R9 (four 16-bit fields: count of zero
// streaks, count of non-zero streaks, length of zero streaks, length of
// non-zero streaks), the length of the zero streaks is summed in R11, R10
// += R7*length (mod 2^32), R12 = max(R12, R7), and F15 -= slog2(R7) *
// float64(length), fused into FMSUBD as the arm64 compiler does in the Go
// code. For a zero value F15 - (+0 * length) == F15 exactly, as when the Go
// code skips it. Then R6 = R13. Clobbers R14, R16, R17, R19-R22, F2-F5.
#define STREAK(slow, back) \
	SUB    R6, R13, R14;      \
	LSL    $32, R14, R16;     \
	ADD    $1, R16;           \
	CMP    $3, R14;           \
	CSEL   GT, R16, ZR, R16;  \
	CMPW   $0, R7;            \
	CSET   NE, R17;           \
	CSEL   NE, ZR, R14, R19;  \
	ADD    R19, R11, R11;     \
	LSL    $4, R17, R17;      \
	LSL    R17, R16, R16;     \
	ADD    R16, R9, R9;       \
	MADDW  R14, R10, R7, R10; \
	CMPW   R12, R7;           \
	CSELW  HI, R7, R12, R12;  \
	SLOG2(slow, back);        \
	SCVTFD R14, F3;           \
	FMSUBD F3, F15, F2, F15;  \
	MOVD   R13, R6

// func popStatsNEON(a, b *uint32, n int, st *popStats)
//
// The streak loop of combinedPopulationCostGo (16 < n < 65536, st zeroed):
// a streak ends at each position p in [1, n) where a[p]+b[p] differs from
// the previous sum, and at n. The positions are scanned 16 at a time
// (CHANGEMASK); the last, partial group is the 16 positions ending at n
// with the positions already scanned masked out. Each streak end (RBIT,
// CLZ, clear lowest) is added with STREAK. e.nonzeros is n minus the
// length of the zero streaks, which is also the total length of the
// non-zero streaks (the short ones are the rest).
// R0 = a, R1 = b, R2 = n, R3 = st, R4 = first position of the group,
// R5 = mask, R6 = start of the current streak, R7 = its value, R8 =
// &slog2Tab, R9 = long streaks, R10 = e.sum, R11 = length of the zero
// streaks, R12 = e.maxVal, R15 = 0x8888888888888888, F15 = e.entropy,
// F14 = Ln2.
TEXT ·popStatsNEON(SB), NOSPLIT, $0-32
	MOVD  a+0(FP), R0
	MOVD  b+8(FP), R1
	MOVD  n+16(FP), R2
	MOVD  st+24(FP), R3
	MOVD  $·slog2Tab(SB), R8
	MOVD  $0x3fe62e42fefa39ef, R13 // math.Ln2
	FMOVD R13, F14
	FMOVD ZR, F15
	MOVD  $0x8888888888888888, R15
	MOVWU (R0), R7
	MOVWU (R1), R13
	ADDW  R13, R7
	MOVD  ZR, R6
	MOVD  ZR, R9
	MOVD  ZR, R10
	MOVD  ZR, R11
	MOVD  ZR, R12
	MOVD  $1, R4

pop_group:
	ADD $16, R4, R13
	CMP R2, R13
	BHI pop_tail
	CHANGEMASK

pop_walk:
	CBZ   R5, pop_walked
	RBIT  R5, R13
	CLZ   R13, R13
	SUB   $1, R5, R14
	AND   R14, R5, R5
	ADD   R13>>2, R4, R13 // the end position
	STREAK(pop_slow1, pop_back1)
	MOVWU (R0)(R13<<2), R7
	MOVWU (R1)(R13<<2), R14
	ADDW  R14, R7
	B     pop_walk

pop_walked:
	ADD $16, R4
	B   pop_group

pop_tail:
	CMP  R2, R4
	BHS  pop_final
	SUB  $16, R2, R13  // the last group
	SUB  R13, R4, R14  // its positions already scanned (1..15)
	MOVD R13, R4
	CHANGEMASK
	LSL  $2, R14
	LSR  R14, R5, R5
	LSL  R14, R5, R5
	B    pop_walk

pop_final:
	MOVD  R2, R13
	STREAK(pop_slow2, pop_back2)
	FMOVD F15, popStats_e+bitEntropy_entropy(R3)
	MOVW  R10, popStats_e+bitEntropy_sum(R3)
	MOVW  R12, popStats_e+bitEntropy_maxVal(R3)
	SUB   R11, R2, R13                          // non-zero bins
	MOVD  R13, popStats_e+bitEntropy_nonzeros(R3)
	LSR   $48, R9, R14                          // length of the long non-zero streaks
	MOVD  R14, popStats_s+streaks_streaks+24(R3)
	SUB   R14, R13, R13
	MOVD  R13, popStats_s+streaks_streaks+16(R3)
	UBFX  $32, R9, $16, R14                     // length of the long zero streaks
	MOVD  R14, popStats_s+streaks_streaks+8(R3)
	SUB   R14, R11, R11
	MOVD  R11, popStats_s+streaks_streaks+0(R3)
	AND   $0xffff, R9, R14
	MOVD  R14, popStats_s+streaks_counts+0(R3)
	UBFX  $16, R9, $16, R14
	MOVD  R14, popStats_s+streaks_counts+8(R3)
	RET

pop_slow1:
	SLOG2_SLOW
	B pop_back1

pop_slow2:
	SLOG2_SLOW
	B pop_back2

// ---------------------------------------------------------------------------
// Entropy-coded pixels (writeImageDataGo).
//
// The bit writer: R5 = accumulator, R6 = its bit count (< 32 between
// putBits), R3 = buffer, R4 = length. PUTCODE adds the code of symbol s of
// code k of the tile (g = R7) at the bit count and moves it, as a putBits
// of the code; two of them then FLUSH are the putBits of their
// concatenation. FLUSH is the end of putBits without a branch: the low 32
// bits of the accumulator are stored at the end of the buffer (there is
// room for them), then kept (length += 4, accumulator >>= 32, count -= 32)
// if the count reached 32. The bits are the Go ones, and so are the flushes
// (the state of the Go writer is the same after each putBits).

// PUTCODE: s is clobbered, and R20, R21.
#define PUTCODE(k, s) \
	MOVD  k*huffCode__size+huffCode_lengths(R7), R20; \
	MOVBU (R20)(s), R21;                              \
	MOVD  k*huffCode__size+huffCode_codes(R7), R20;   \
	MOVHU (R20)(s<<1), s;                             \
	LSL   R6, s, s;                                   \
	ORR   s, R5, R5;                                  \
	ADD   R21, R6, R6

// PUTBITS adds the n (a register) low bits of v (clobbered) at the bit
// count.
#define PUTBITS(v, n) \
	LSL R6, v, v;   \
	ORR v, R5, R5;  \
	ADD n, R6, R6

// FLUSH clobbers R20-R22.
#define FLUSH \
	MOVW R5, (R3)(R4);    \
	LSR  $32, R5, R20;    \
	ADD  $4, R4, R21;     \
	SUB  $32, R6, R22;    \
	CMP  $32, R6;         \
	CSEL HS, R20, R5, R5; \
	CSEL HS, R21, R4, R4; \
	CSEL HS, R22, R6, R6

// PREFIXENC sets R16, R17 and R19 to the symbol, the extra bit count and
// the extra bits of prefixEncode(v) for v in R16: d = uint32(v-1) is its
// own symbol below 4 (no extra bits), else with hb the index of its
// highest set bit, the symbol is 2*hb + bit hb-1 of d and the extra bits
// are the hb-1 bits of d below. Clobbers R20, R21.
#define PREFIXENC(done) \
	SUBW  $1, R16, R16;      \
	MOVD  ZR, R17;           \
	MOVD  ZR, R19;           \
	CMPW  $4, R16;           \
	BLO   done;              \
	CLZW  R16, R20;          \
	MOVD  $31, R21;          \
	SUB   R20, R21, R21;     \
	SUB   $1, R21, R17;      \
	LSRW  R17, R16, R20;     \
	ANDW  $1, R20, R20;      \
	MOVD  $1, R19;           \
	LSL   R17, R19, R19;     \
	SUB   $1, R19, R19;      \
	ANDW  R16, R19, R19;     \
	ADD   R21<<1, R20, R16;  \
done:

// PLANECODE sets R16 to distanceToPlaneCode(xsize, dist) for dist = the
// uint32 at (R1) and xsize = R10 (>= 1): UDIV gives yoff and xoff; the
// two neighborhoods of the distance in the plane are looked up in
// planeToCode, every other distance is dist+120. Clobbers R17, R19-R21.
#define PLANECODE(near2, far, done) \
	MOVWU (R1), R16;              \
	UDIV  R10, R16, R17;          \
	MSUB  R17, R16, R10, R19;     \
	MOVD  $·planeToCode(SB), R21; \
	CMP   $8, R19;                \
	BHI   near2;                  \
	CMP   $8, R17;                \
	BHS   near2;                  \
	LSL   $4, R17, R20;           \
	ADD   $8, R20;                \
	SUB   R19, R20, R20;          \
	MOVBU (R21)(R20), R16;        \
	ADD   $1, R16;                \
	B     done;                   \
near2:                            \
	SUB   R19, R10, R20;          \
	CMP   $8, R20;                \
	BHS   far;                    \
	CMP   $7, R17;                \
	BHS   far;                    \
	ADD   $1, R17;                \
	LSL   $4, R17, R17;           \
	ADD   $8, R17;                \
	ADD   R20, R17, R17;          \
	MOVBU (R21)(R17), R16;        \
	ADD   $1, R16;                \
	B     done;                   \
far:                              \
	ADD   $120, R16;              \
done:

// func writeImageDataNEON(st *imgWriter, refs *pixOrCopy, n int) (done int)
//
// The loop of writeImageDataGo over the n references, as
// writeImageDataSSE41, with the state of the writer, the position and the
// tile in st: before each reference, the tile's group is looked up again
// if x or y left the tile (never when there is no entropy image: the
// wrapper then sets tileMask, tileX and tileY to 0); the literals are
// written as 2 putBits, the cache indices as 1 and the copies as 4, as in
// the Go code. Stops before a reference when the buffer length passed
// st.limit or when a symbol, a tile or a group is out of range (st.err =
// 1; the wrapper then runs the Go code, which panics on it). Returns the
// references written.
// R0 = st, R1 = reference, R2 = end of refs, R7 = g, R8 = x, R9 = y,
// R10 = w, R11 = limit, R12 = tileMask, R13 = tileX, R14 = tileY,
// R23 = length of a copy, R24 = len0, R25 = len4, the bit writer as above.
TEXT ·writeImageDataNEON(SB), NOSPLIT, $0-32
	MOVD st+0(FP), R0
	MOVD refs+8(FP), R1
	MOVD n+16(FP), R2
	ADD  R2<<3, R1, R2
	MOVD imgWriter_buf(R0), R3
	MOVD imgWriter_pos(R0), R4
	MOVD imgWriter_acc(R0), R5
	MOVD imgWriter_nbits(R0), R6
	MOVD imgWriter_g(R0), R7
	MOVD imgWriter_x(R0), R8
	MOVD imgWriter_y(R0), R9
	MOVD imgWriter_w(R0), R10
	MOVD imgWriter_limit(R0), R11
	MOVD imgWriter_tileMask(R0), R12
	MOVD imgWriter_tileX(R0), R13
	MOVD imgWriter_tileY(R0), R14
	MOVD imgWriter_len0(R0), R24
	MOVD imgWriter_len4(R0), R25

wr_loop:
	CMP R2, R1
	BEQ wr_done
	CMP R11, R4
	BGT wr_done
	AND R12, R8, R15
	CMP R13, R15
	BNE wr_tile
	AND R12, R9, R15
	CMP R14, R15
	BNE wr_tile

wr_ref:
	MOVWU 4(R1), R15
	TST   $3, R15
	BNE   wr_nonlit
	MOVBU 1(R1), R16 // green
	PUTCODE(0, R16)
	MOVBU 2(R1), R16 // red
	PUTCODE(1, R16)
	FLUSH
	MOVBU (R1), R16  // blue
	PUTCODE(2, R16)
	MOVBU 3(R1), R16 // alpha
	PUTCODE(3, R16)
	FLUSH
	ADD   $8, R1
	ADD   $1, R8
	CMP   R10, R8
	BLT   wr_loop
	MOVD  ZR, R8
	ADD   $1, R9
	B     wr_loop

wr_nonlit:
	AND   $3, R15, R16
	CMP   $1, R16
	BNE   wr_copy
	MOVWU (R1), R16  // cache index
	ADD   $280, R16
	CMP   R24, R16
	BHS   wr_bad
	PUTCODE(0, R16)
	FLUSH
	ADD   $8, R1
	ADD   $1, R8
	CMP   R10, R8
	BLT   wr_loop
	MOVD  ZR, R8
	ADD   $1, R9
	B     wr_loop

wr_copy:
	LSRW $2, R15, R23 // length
	MOVD R23, R16
	PREFIXENC(wr_ldone)
	ADD  $256, R16
	CMP  R24, R16
	BHS  wr_bad
	PUTCODE(0, R16)
	FLUSH
	PUTBITS(R19, R17)
	FLUSH
	PLANECODE(wr_near2, wr_far, wr_pc)
	PREFIXENC(wr_ddone)
	CMP  R25, R16
	BHS  wr_bad
	PUTCODE(4, R16)
	FLUSH
	PUTBITS(R19, R17)
	FLUSH
	ADD  $8, R1
	ADD  R23, R8

wr_wrap:
	CMP R10, R8
	BLT wr_loop
	SUB R10, R8
	ADD $1, R9
	B   wr_wrap

wr_tile: // the group of the tile at (x, y): codes[5*symbols[(y>>hb)*hx + x>>hb]:]
	AND   R12, R8, R13
	AND   R12, R9, R14
	MOVD  imgWriter_hb(R0), R15
	LSR   R15, R9, R16
	MOVD  imgWriter_hx(R0), R17
	MUL   R17, R16, R16
	LSR   R15, R8, R17
	ADD   R17, R16, R16
	MOVD  imgWriter_nsym(R0), R17
	CMP   R17, R16
	BHS   wr_bad
	MOVD  imgWriter_symbols(R0), R17
	MOVHU (R17)(R16<<1), R16
	MOVD  imgWriter_ngroups(R0), R17
	CMP   R17, R16
	BHS   wr_bad
	MOVD  $(5*huffCode__size), R17
	MUL   R17, R16, R16
	MOVD  imgWriter_codes(R0), R7
	ADD   R16, R7, R7
	B     wr_ref

wr_bad:
	MOVD $1, R15
	MOVD R15, imgWriter_err(R0)

wr_done:
	MOVD R4, imgWriter_pos(R0)
	MOVD R5, imgWriter_acc(R0)
	MOVD R6, imgWriter_nbits(R0)
	MOVD R7, imgWriter_g(R0)
	MOVD R8, imgWriter_x(R0)
	MOVD R9, imgWriter_y(R0)
	MOVD R13, imgWriter_tileX(R0)
	MOVD R14, imgWriter_tileY(R0)
	MOVD refs+8(FP), R15
	SUB  R15, R1, R1
	LSR  $3, R1
	MOVD R1, done+24(FP)
	RET

// ---------------------------------------------------------------------------
// func nrgbaRowNEON(dst *uint32, src *byte, n int, exact bool) (flags int)
//
// nrgbaRowGo for n >= 16 pixels, 16 per step: LD4 splits the NRGBA bytes
// into R, G, B and A planes and ST4 stores them as B, G, R, A (the
// little-endian uint32 A<<24 | R<<16 | G<<8 | B); unless exact, the color
// planes are cleared where A is 0 (CMTST, AND); UMIN keeps the alpha
// minima, which give the flags at the end. Both rows have 4 bytes per
// pixel, so R4 is the offset in both; a partial last block is converted
// again as the block ending at n (R3; the conversion only reads src).
// Returns 1 if a pixel is not opaque, plus 2 if one is fully transparent.
// V20 = alpha minima, V21 = all ones if exact, else 0.
TEXT ·nrgbaRowNEON(SB), NOSPLIT, $0-40
	MOVD  dst+0(FP), R0
	MOVD  src+8(FP), R1
	MOVD  n+16(FP), R2
	LSL   $2, R2
	SUB   $64, R2, R3
	MOVD  ZR, R4
	VMOVI $0xff, V20.B16
	VEOR  V21.B16, V21.B16, V21.B16
	MOVBU exact+24(FP), R5
	CBZ   R5, nr_loop
	VMOVI $0xff, V21.B16

nr_loop:
	ADD   R4, R1, R6
	VLD4  (R6), [V0.B16, V1.B16, V2.B16, V3.B16]
	VUMIN V3.B16, V20.B16, V20.B16
	VCMTST V3.B16, V3.B16, V4.B16
	VORR  V21.B16, V4.B16, V4.B16
	VAND  V4.B16, V2.B16, V16.B16
	VAND  V4.B16, V1.B16, V17.B16
	VAND  V4.B16, V0.B16, V18.B16
	VMOV  V3.B16, V19.B16
	ADD   R4, R0, R6
	VST4  [V16.B16, V17.B16, V18.B16, V19.B16], (R6)
	ADD   $64, R4
	CMP   R3, R4
	BLE   nr_loop
	CMP   R2, R4
	BEQ   nr_flags
	MOVD  R3, R4
	B     nr_loop

nr_flags:
	VUMINV V20.B16, V20
	VMOV   V20.B[0], R7
	MOVD   ZR, R8
	CMP    $0xff, R7
	CSET   NE, R8        // a pixel is not opaque
	CMP    $0, R7
	CSET   EQ, R9        // one is fully transparent
	ORR    R9<<1, R8, R8
	MOVD   R8, flags+32(FP)
	RET

// ---------------------------------------------------------------------------
// func subtractGreenNEON(p *uint32, n int)
//
// subtractGreenGo for n pixels, n a multiple of 4 (libwebp
// SubtractGreenFromBlueAndRed_NEON): TBL copies the green byte of each
// pixel to its blue and red bytes (0 elsewhere), and SUB subtracts it; 16
// pixels per step, then 4. (The transform is not idempotent, so no
// overlapping last block: the wrapper leaves the last n%4 pixels to the
// Go code.)
// V31 = the TBL indices.
TEXT ·subtractGreenNEON(SB), NOSPLIT, $0-16
	MOVD  p+0(FP), R0
	MOVD  n+8(FP), R1
	MOVD  $·greenBR(SB), R2
	VLD1  (R2), [V31.B16]

sg_loop16:
	CMP   $16, R1
	BLT   sg_loop4
	VLD1  (R0), [V0.B16, V1.B16, V2.B16, V3.B16]
	VTBL  V31.B16, [V0.B16], V4.B16
	VTBL  V31.B16, [V1.B16], V5.B16
	VTBL  V31.B16, [V2.B16], V6.B16
	VTBL  V31.B16, [V3.B16], V7.B16
	VSUB  V4.B16, V0.B16, V0.B16
	VSUB  V5.B16, V1.B16, V1.B16
	VSUB  V6.B16, V2.B16, V2.B16
	VSUB  V7.B16, V3.B16, V3.B16
	VST1.P [V0.B16, V1.B16, V2.B16, V3.B16], 64(R0)
	SUB   $16, R1
	B     sg_loop16

sg_loop4:
	CBZ   R1, sg_done
	VLD1  (R0), [V0.B16]
	VTBL  V31.B16, [V0.B16], V4.B16
	VSUB  V4.B16, V0.B16, V0.B16
	VST1.P [V0.B16], 16(R0)
	SUB   $4, R1
	B     sg_loop4

sg_done:
	RET

// greenBR: the green byte at the blue and red positions, 0 elsewhere (an
// index of 0xff yields 0).
DATA ·greenBR+0(SB)/8, $0xff05ff05ff01ff01
DATA ·greenBR+8(SB)/8, $0xff0dff0dff09ff09
GLOBL ·greenBR(SB), RODATA|NOPTR, $16

// ---------------------------------------------------------------------------
// Histograms of a parse (histoSet.addRefsGo, addTileRefsFrom).

// PREFIXCODE sets r (32 bits) to prefixCode(v) for v in r: d = uint32(v-1)
// is its own code below 4, else the code is 2*hb + bit hb-1 of d, hb being
// the index of its highest set bit. t and u are clobbered.
#define PREFIXCODE(r, t, u, done) \
	SUBW $1, r, r;     \
	CMPW $4, r;        \
	BLO  done;         \
	CLZW r, t;         \
	MOVD $31, u;       \
	SUB  t, u, t;      \
	SUB  $1, t, u;     \
	LSRW u, r, r;      \
	ANDW $1, r, r;     \
	ADD  t<<1, r, r;   \
done:

// func addRefsNEON(q *uint32, stride, litLen int, refs *pixOrCopy, n, xsize int, raw bool) (done int)
//
// The loop of addRefsGo (addRefsRawDistGo when raw) over the n references,
// as addRefsSSE41: each one is added to the partial histogram
// (address/8)&3 of q (4 histograms of stride bins: literal[litLen] | red |
// blue | alpha | dist[40]), so that consecutive references go to different
// histograms and consecutive increments of a bin do not wait for each
// other. A cache index past the bins or a distance code from 40 stops the
// loop (the Go code panics on it): returns the references added. The
// literal and length bins are in range by construction (the wrapper checks
// litLen >= 280 and stride = litLen+808).
// R0 = q, R1 = reference, R2 = litLen, R3 = end, R4 = stride, R5 = the
// partial histogram of the reference, R8 = its red bins, R10 = xsize,
// R11 = raw, R12 = 4*stride; PLANECODE as in writeImageDataNEON.
TEXT ·addRefsNEON(SB), NOSPLIT, $0-64
	MOVD  q+0(FP), R0
	MOVD  stride+8(FP), R4
	MOVD  litLen+16(FP), R2
	MOVD  refs+24(FP), R1
	MOVD  n+32(FP), R3
	ADD   R3<<3, R1, R3
	MOVD  xsize+40(FP), R10
	MOVBU raw+48(FP), R11
	LSL   $2, R4, R12

ar_loop:
	CMP   R3, R1
	BEQ   ar_done
	UBFX  $3, R1, $2, R5
	MUL   R12, R5, R5
	ADD   R0, R5, R5
	ADD   R2<<2, R5, R8
	MOVWU 4(R1), R6
	TST   $3, R6
	BNE   ar_nonlit
	MOVBU 1(R1), R7  // green
	INC32(R5, R7, R9)
	MOVBU 2(R1), R7  // red
	INC32(R8, R7, R9)
	ADD   $1024, R8, R14
	MOVBU (R1), R7   // blue
	INC32(R14, R7, R9)
	ADD   $2048, R8, R14
	MOVBU 3(R1), R7  // alpha
	INC32(R14, R7, R9)
	ADD   $8, R1
	B     ar_loop

ar_nonlit:
	AND   $3, R6, R7
	CMP   $1, R7
	BNE   ar_copy
	MOVWU (R1), R7   // cache index
	ADD   $280, R7
	CMP   R4, R7
	BHS   ar_done
	INC32(R5, R7, R9)
	ADD   $8, R1
	B     ar_loop

ar_copy:
	LSRW  $2, R6, R7 // length
	PREFIXCODE(R7, R14, R15, ar_lc)
	ADD   $1024, R5, R14
	INC32(R14, R7, R9) // 256+code
	CBZ   R11, ar_plane
	MOVWU (R1), R16
	B     ar_dist

ar_plane:
	PLANECODE(ar_near2, ar_far, ar_dist)
	PREFIXCODE(R16, R14, R15, ar_dc)
	CMP   $40, R16
	BHS   ar_done
	ADD   $3072, R8, R14
	INC32(R14, R16, R9) // litLen+768+code
	ADD   $8, R1
	B     ar_loop

ar_done:
	MOVD refs+24(FP), R14
	SUB  R14, R1, R1
	LSR  $3, R1
	MOVD R1, done+56(FP)
	RET

// func addTileRefsNEON(data *uint32, stride, litLen int, refs *pixOrCopy, n, xsize, hb, hx, ntiles, x0, y0 int) (done, x, y int)
//
// The loop of addTileRefsFrom over the n references, the first one at
// (x0, y0) (0 <= x0 < xsize), as addTileRefsSSE41: each one is added to
// the histogram of its tile (data + ix*stride, ix = (y>>hb)*hx + x>>hb),
// as in addRefsNEON, then (x, y) moves past it. The alpha increments of
// consecutive literals usually hit the same bin (opaque images): they are
// counted in a register (R23 for the bin at R22) and added to the bin when
// another one comes, so that they do not wait for each other. A tile, a
// cache index or a distance code out of range stops the loop (the Go code
// panics on it): returns the references added and the position of the
// next one.
// R0 = data, R1 = reference, R2 = litLen, R3 = end, R4 = 4*stride, R5 =
// tile histogram, R8 = x, R10 = xsize, R11 = y, R12 = hb, R13 = hx,
// R14 = ntiles, R24 = length of a copy; PLANECODE as in
// writeImageDataNEON.
TEXT ·addTileRefsNEON(SB), NOSPLIT, $0-112
	MOVD data+0(FP), R0
	MOVD stride+8(FP), R4
	LSL  $2, R4
	MOVD litLen+16(FP), R2
	MOVD refs+24(FP), R1
	MOVD n+32(FP), R3
	ADD  R3<<3, R1, R3
	MOVD xsize+40(FP), R10
	MOVD hb+48(FP), R12
	MOVD hx+56(FP), R13
	MOVD ntiles+64(FP), R14
	MOVD x0+72(FP), R8
	MOVD y0+80(FP), R11
	MOVD R0, R22
	MOVD ZR, R23

at_loop:
	CMP   R3, R1
	BEQ   at_done
	LSR   R12, R11, R15
	MUL   R13, R15, R15
	LSR   R12, R8, R16
	ADD   R16, R15, R15
	CMP   R14, R15
	BHS   at_done
	MUL   R4, R15, R15
	ADD   R0, R15, R5
	MOVWU 4(R1), R6
	TST   $3, R6
	BNE   at_nonlit
	MOVBU 1(R1), R7  // green
	INC32(R5, R7, R9)
	ADD   R2<<2, R5, R25
	MOVBU 2(R1), R7  // red
	INC32(R25, R7, R9)
	ADD   $1024, R25, R15
	MOVBU (R1), R7   // blue
	INC32(R15, R7, R9)
	ADD   $2048, R25, R15
	MOVBU 3(R1), R7  // alpha: pending in R23 while the bin repeats
	ADD   R7<<2, R15, R15
	CMP   R22, R15
	BNE   at_alpha
	ADD   $1, R23
	B     at_lnext

at_alpha:
	MOVWU (R22), R9
	ADDW  R23, R9
	MOVW  R9, (R22)
	MOVD  R15, R22
	MOVD  $1, R23

at_lnext:
	ADD  $8, R1
	ADD  $1, R8
	CMP  R10, R8
	BLT  at_loop
	MOVD ZR, R8
	ADD  $1, R11
	B    at_loop

at_nonlit:
	AND   $3, R6, R7
	CMP   $1, R7
	BNE   at_copy
	MOVWU (R1), R7   // cache index
	ADD   $280, R7
	MOVD  stride+8(FP), R15
	CMP   R15, R7
	BHS   at_done
	INC32(R5, R7, R9)
	B     at_lnext

at_copy:
	LSRW  $2, R6, R24 // length
	MOVD  R24, R7
	PREFIXCODE(R7, R15, R25, at_lc)
	ADD   $1024, R5, R15
	INC32(R15, R7, R9) // 256+code
	PLANECODE(at_near2, at_far, at_pc)
	PREFIXCODE(R16, R15, R25, at_dc)
	CMP   $40, R16
	BHS   at_done
	ADD   R2<<2, R5, R15
	ADD   $3072, R15
	INC32(R15, R16, R9) // litLen+768+code
	ADD   $8, R1
	ADD   R24, R8

at_wrap:
	CMP R10, R8
	BLT at_loop
	SUB R10, R8
	ADD $1, R11
	B   at_wrap

at_done:
	MOVWU (R22), R9
	ADDW  R23, R9
	MOVW  R9, (R22)
	MOVD  refs+24(FP), R15
	SUB   R15, R1, R1
	LSR   $3, R1
	MOVD  R1, done+88(FP)
	MOVD  R8, x+96(FP)
	MOVD  R11, y+104(FP)
	RET

// ---------------------------------------------------------------------------
// func lz77ReachNEON(ol *uint32, i, jMax, n int) (l int)
//
// lz77ReachGo for jMax-i >= 4, 0 < n < 2^30, jMax < 2^30, as
// lz77ReachSSE41: the result is j-i for the first j in (i, jMax] with the
// largest min(reach(j), n), reach(j) being j+lj for lj = ol[j]&0xfff >= 4,
// else j+1 (the Go loop stops at the first j reaching n, the first one
// with the largest capped reach; otherwise it keeps the first strict
// maximum). 4 positions per block: the capped reaches (CMGT/BSL select lj
// or 1, ADD adds j, UMIN caps), their maximum (UMAXV) compared with the
// best so far, and only when it is larger the first lane equal to it
// (CMEQ, XTN, RBIT, CLZ). The last partial block is the block ending at
// jMax: its lanes already seen are at most the best, so they cannot match.
// R0 = ol, R1 = i, R2 = jMax, R3 = n, R5 = block start, R11 = best capped
// reach, R12 = its position, R13 = jMax-3, R14 = 1 in the last block,
// V3 = the positions of the block, V2 = 4s, V4 = n, V5 = 1s, V6 = 3s,
// V7 = 0xfff, V9 = (0, 1, 2, 3).
TEXT ·lz77ReachNEON(SB), NOSPLIT, $0-40
	MOVD ol+0(FP), R0
	MOVD i+8(FP), R1
	MOVD jMax+16(FP), R2
	MOVD n+24(FP), R3
	MOVD $0xfff, R4
	VDUP R4, V7.S4
	MOVD $3, R4
	VDUP R4, V6.S4
	MOVD $1, R4
	VDUP R4, V5.S4
	VDUP R3, V4.S4
	MOVD $4, R4
	VDUP R4, V2.S4
	MOVD $·lz77Lanes(SB), R4
	VLD1 (R4), [V9.S4]
	ADD  $1, R1, R5
	VDUP R5, V3.S4
	VADD V9.S4, V3.S4, V3.S4
	MOVD ZR, R11
	MOVD R5, R12
	SUB  $3, R2, R13
	MOVD ZR, R14

lzr_loop:
	CMP R13, R5
	BGT lzr_last

lzr_block:
	ADD    R5<<2, R0, R6
	VLD1   (R6), [V0.S4]
	VAND   V7.B16, V0.B16, V0.B16
	VCMGT  V6.S4, V0.S4, V1.S4
	VBSL   V5.B16, V0.B16, V1.B16
	VADD   V3.S4, V1.S4, V1.S4
	VUMIN  V4.S4, V1.S4, V1.S4
	VUMAXV V1.S4, V8
	FMOVS  F8, R7
	CMP    R11, R7
	BLS    lzr_next
	VDUP   R7, V10.S4
	VCMEQ  V10.S4, V1.S4, V10.S4
	VXTN   V10.S4, V10.H4
	FMOVD  F10, R8
	RBIT   R8, R8
	CLZ    R8, R8
	ADD    R8>>4, R5, R12
	MOVD   R7, R11
	CMP    R3, R11
	BGE    lzr_done

lzr_next:
	CBNZ R14, lzr_done
	ADD  $4, R5
	VADD V2.S4, V3.S4, V3.S4
	B    lzr_loop

lzr_last:
	CMP  R2, R5
	BGT  lzr_done
	MOVD R13, R5
	VDUP R5, V3.S4
	VADD V9.S4, V3.S4, V3.S4
	MOVD $1, R14
	B    lzr_block

lzr_done:
	SUB  R1, R12, R12
	MOVD R12, l+32(FP)
	RET

// lz77Lanes: the lane numbers 0, 1, 2, 3.
DATA ·lz77Lanes+0(SB)/8, $0x0000000100000000
DATA ·lz77Lanes+8(SB)/8, $0x0000000300000002
GLOBL ·lz77Lanes(SB), RODATA|NOPTR, $16
