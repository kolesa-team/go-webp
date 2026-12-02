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

// The kernels of the AVX512 level (AVX-512 F and BW, with BMI1 and BMI2
// of the AVX2 level). Its other kernels are those of the levels below.

// MISMATCH16 sets AX to the length of the common prefix of the uint32 at
// R12 and at R13, at most DX: 16 at a time (VPCMPD not-equal into K1,
// TZCNT of the first difference) while 16 more fit, then the last r =
// DX%16 with masked loads (the lanes from r on are zero in both, hence
// equal, and a bit set at r stops the count there). It reads only the
// first DX elements of each. Clobbers CX, R14, K1, K2, Z16, Z17.
#define MISMATCH16(loop, found, tail, done) \
	XORL        AX, AX;                   \
loop:                                     \
	LEAQ        16(AX), CX;               \
	CMPQ        CX, DX;                   \
	JHI         tail;                     \
	VMOVDQU32   (R12)(AX*4), Z16;         \
	VPCMPD      $4, (R13)(AX*4), Z16, K1; \
	KMOVW       K1, CX;                   \
	TESTL       CX, CX;                   \
	JNZ         found;                    \
	ADDQ        $16, AX;                  \
	JMP         loop;                     \
tail:                                     \
	MOVQ        DX, CX;                   \
	SUBQ        AX, CX;                   \
	JZ          done;                     \
	MOVL        $-1, R14;                 \
	BZHIL       CX, R14, R14;             \
	KMOVW       R14, K2;                  \
	VMOVDQU32.Z (R12)(AX*4), K2, Z16;     \
	VMOVDQU32.Z (R13)(AX*4), K2, Z17;     \
	VPCMPD      $4, Z17, Z16, K1;         \
	KMOVW       K1, R14;                  \
	BTSL        CX, R14;                  \
	MOVL        R14, CX;                  \
found:                                    \
	TZCNTL      CX, CX;                   \
	ADDQ        CX, AX;                   \
done:

// RLEMAXLEN sets DX to min(n-BX, maxLength).
#define RLEMAXLEN(ok) \
	MOVQ n+8(FP), DX; \
	SUBQ BX, DX;      \
	CMPQ DX, $4095;   \
	JLE  ok;          \
	MOVQ $4095, DX;   \
ok:

// RLELITS writes the literals of the window offsets R8 <= k < AX (CX of
// them) at DI: the masked stores of Z6..Z9 (the window's pixels as
// literal references, 8 per register) at DI-8*R8, with the mask of those
// offsets, write lane k at DI+8*(k-R8) and access nothing else (the lanes
// below R8, which would lie before DI, are masked off). Advances DI.
// Clobbers DX, K7.
#define RLELITS \
	MOVL          $-1, DX;          \
	SHLXL         R8, DX, DX;       \
	BZHIL         AX, DX, DX;       \
	KMOVD         DX, K7;           \
	MOVQ          R8, DX;           \
	SHLQ          $3, DX;           \
	NEGQ          DX;               \
	ADDQ          DI, DX;           \
	VMOVDQU64     Z6, K7, (DX);     \
	KSHIFTRD      $8, K7, K7;       \
	VMOVDQU64     Z7, K7, 64(DX);   \
	KSHIFTRD      $8, K7, K7;       \
	VMOVDQU64     Z8, K7, 128(DX);  \
	KSHIFTRD      $8, K7, K7;       \
	VMOVDQU64     Z9, K7, 192(DX);  \
	LEAQ          (DI)(CX*8), DI

// func rleAVX512(argb *uint32, n, xsize, i int, refs *pixOrCopy, room int) (count, next int)
//
// rleSSE41 (the parse loop of backwardRefsRleGo from position i >= 1, at
// most room references) on windows of 32 positions BX..BX+31. L and T are
// the masks of the positions p of the window equal to their left
// (argb[p-1]) and top (argb[p-xsize], p >= xsize) neighbors, from masked
// loads (the lanes at or past n, and in the first row for T, are not
// loaded and not set). The lengths of the matches at a position are the
// runs of set bits of L and of T from its bit, so a match of at least
// minLength = 4 starts at p iff 4 consecutive bits from p are set in L or
// in T: S, the mask of those starts, is exact for the offsets 0..28 (their
// 3 following bits are in the window), and E = min(29, n-BX) is the end
// of the offsets the window decides. The window is then parsed from
// offset q = 0 without loading anything:
//   - the offsets q..s-1 before the next start s (or E) are literals,
//     written at once by masked stores of the pixels (zero-extended to
//     qwords, with the literal tag 1<<2 in their high words);
//   - at a start s, the run of L or T from s (distance 1 on a tie, as in
//     the Go code, which then always finds one of at least 4) is the copy,
//     and the parse goes on at its end;
// until q reaches E (the next window starts at BX+q). A run that reaches
// the end of the window may go on past it: both lengths are then measured
// with MISMATCH16 (16 pixels at a time, at most min(n-p, maxLength)) and
// the next window starts after the copy.
// SI = argb, BX = window position, DI = next reference, R10 = end of refs,
// R11 = &argb[-xsize] (only lanes p >= xsize are loaded through it),
// R12 = L, R13 = T, R14 = S | 1<<E, R8 = q, Z6..Z9 = the literals of the
// window, Z31 = the literal tag; local: E.
TEXT ·rleAVX512(SB), NOSPLIT, $8-64
	MOVQ         argb+0(FP), SI
	MOVQ         i+24(FP), BX
	MOVQ         refs+32(FP), DI
	MOVQ         room+40(FP), R10
	SHLQ         $3, R10
	ADDQ         DI, R10
	MOVQ         xsize+16(FP), R11
	SHLQ         $2, R11
	NEGQ         R11
	ADDQ         SI, R11
	MOVQ         $0x400000000, AX // 1<<2 | modeLiteral, in the high word
	VPBROADCASTQ AX, Z31

rv_window:
	MOVQ n+8(FP), CX
	SUBQ BX, CX
	JLE  rv_done
	CMPQ DI, R10
	JEQ  rv_done

	// The lanes of the window below n (CX = min(n-BX, 32) of them): K1
	// (0..15), K2 (16..31), and AX.
	MOVL     $32, DX
	CMPQ     CX, DX
	CMOVQGT  DX, CX
	MOVL     $-1, AX
	BZHIL    CX, AX, AX
	KMOVD    AX, K1
	KSHIFTRD $16, K1, K2
	VMOVDQU32.Z (SI)(BX*4), K1, Z0
	VMOVDQU32.Z 64(SI)(BX*4), K2, Z1
	VMOVDQU32.Z -4(SI)(BX*4), K1, Z2
	VMOVDQU32.Z 60(SI)(BX*4), K2, Z3
	VPCMPEQD Z2, Z0, K1, K3
	VPCMPEQD Z3, Z1, K2, K4
	KUNPCKWD K3, K4, K3 // L

	// The lanes not in the first row (p >= xsize): K5, K6.
	MOVQ    xsize+16(FP), R9
	SUBQ    BX, R9
	JLE     rv_top
	CMPQ    R9, DX
	CMOVQGT DX, R9
	MOVL    $-1, DX
	BZHIL   R9, DX, DX
	NOTL    DX
	ANDL    DX, AX

rv_top:
	KMOVD    AX, K5
	KSHIFTRD $16, K5, K6
	VMOVDQU32.Z (R11)(BX*4), K5, Z4
	VMOVDQU32.Z 64(R11)(BX*4), K6, Z5
	VPCMPEQD Z4, Z0, K5, K5
	VPCMPEQD Z5, Z1, K6, K6
	KUNPCKWD K5, K6, K5 // T
	KMOVD    K3, R12
	KMOVD    K5, R13

	// The literals of the window.
	VPMOVZXDQ     Y0, Z6
	VPORQ         Z31, Z6, Z6
	VEXTRACTI64X4 $1, Z0, Y7
	VPMOVZXDQ     Y7, Z7
	VPORQ         Z31, Z7, Z7
	VPMOVZXDQ     Y1, Z8
	VPORQ         Z31, Z8, Z8
	VEXTRACTI64X4 $1, Z1, Y9
	VPMOVZXDQ     Y9, Z9
	VPORQ         Z31, Z9, Z9

	// S (bits 29..31 are clear: their runs would need bit 32) with the
	// sentinel bit E.
	MOVL    R12, AX
	SHRL    $1, AX
	ANDL    R12, AX
	MOVL    AX, DX
	SHRL    $2, DX
	ANDL    DX, AX
	MOVL    R13, DX
	SHRL    $1, DX
	ANDL    R13, DX
	MOVL    DX, R14
	SHRL    $2, R14
	ANDL    DX, R14
	ORL     AX, R14
	MOVL    $29, DX
	CMPQ    CX, DX
	CMOVQLT CX, DX
	MOVQ    DX, e-8(SP)
	BTSL    DX, R14
	XORL    R8, R8

rv_step:
	// s = the next start at or after q, or E.
	SHRXL  R8, R14, AX
	TZCNTL AX, AX
	ADDL   R8, AX

	// The literals q..s-1, if the room left holds them.
	MOVQ AX, CX
	SUBQ R8, CX
	MOVQ R10, DX
	SUBQ DI, DX
	SHRQ $3, DX
	CMPQ CX, DX
	JGT  rv_short
	RLELITS
	MOVQ AX, R8
	CMPQ AX, e-8(SP)
	JEQ  rv_next
	CMPQ DI, R10
	JEQ  rv_full

	// The copy at s: the longer run of L and T from bit s (rl, tl; L on
	// a tie). If it reaches the end of the window, it may go on.
	SHRXL   AX, R12, CX
	NOTL    CX
	TZCNTL  CX, CX
	SHRXL   AX, R13, DX
	NOTL    DX
	TZCNTL  DX, DX
	MOVL    $1, R9
	CMPL    CX, DX
	CMOVLLT DX, CX
	CMOVQLT xsize+16(FP), R9
	LEAL    (AX)(CX*1), R8
	CMPL    R8, $32
	JEQ     rv_long
	MOVL    R9, (DI)
	SHLL    $2, CX
	ORL     $2, CX // len<<2 | modeCopy
	MOVL    CX, 4(DI)
	ADDQ    $8, DI
	CMPQ    R8, e-8(SP)
	JLT     rv_step

rv_next: // the window is parsed up to q: the next one starts there
	ADDQ R8, BX
	JMP  rv_window

rv_short: // the room ends before s: the literals that fit, and stop
	MOVQ DX, CX
	LEAQ (R8)(DX*1), AX
	RLELITS

rv_full: // refs is full at offset AX
	ADDQ AX, BX
	JMP  rv_done

rv_long: // the copy at s may go past the window: measure both lengths
	// (MISMATCH16 clobbers S, which the next window computes again)
	ADDQ AX, BX
	RLEMAXLEN(rv_max)
	LEAQ (SI)(BX*4), R12
	LEAQ -4(SI)(BX*4), R13
	MISMATCH16(rv_m1loop, rv_m1found, rv_m1tail, rv_m1done)
	MOVQ AX, R9
	XORL AX, AX
	CMPQ BX, xsize+16(FP)
	JLT  rv_choose
	LEAQ (R11)(BX*4), R13
	MISMATCH16(rv_m2loop, rv_m2found, rv_m2tail, rv_m2done)

rv_choose:
	MOVL    $1, CX
	CMPQ    R9, AX
	CMOVQLT AX, R9
	CMOVQLT xsize+16(FP), CX
	MOVL    CX, (DI)
	MOVL    R9, CX
	SHLL    $2, CX
	ORL     $2, CX
	MOVL    CX, 4(DI)
	ADDQ    $8, DI
	ADDQ    R9, BX
	JMP     rv_window

rv_done:
	MOVQ DI, AX
	SUBQ refs+32(FP), AX
	SHRQ $3, AX
	MOVQ AX, count+48(FP)
	MOVQ BX, next+56(FP)
	VZEROUPPER
	RET

// hcExtLanes: lane i of the first block of an extension holds the length
// it adds to the match at that lane's position (see hcRunAVX512).
DATA hcExtLanes<>+0(SB)/4, $16
DATA hcExtLanes<>+4(SB)/4, $15
DATA hcExtLanes<>+8(SB)/4, $14
DATA hcExtLanes<>+12(SB)/4, $13
DATA hcExtLanes<>+16(SB)/4, $12
DATA hcExtLanes<>+20(SB)/4, $11
DATA hcExtLanes<>+24(SB)/4, $10
DATA hcExtLanes<>+28(SB)/4, $9
DATA hcExtLanes<>+32(SB)/4, $8
DATA hcExtLanes<>+36(SB)/4, $7
DATA hcExtLanes<>+40(SB)/4, $6
DATA hcExtLanes<>+44(SB)/4, $5
DATA hcExtLanes<>+48(SB)/4, $4
DATA hcExtLanes<>+52(SB)/4, $3
DATA hcExtLanes<>+56(SB)/4, $2
DATA hcExtLanes<>+60(SB)/4, $1
GLOBL hcExtLanes<>(SB), RODATA|NOPTR, $64

// func hcRunAVX512(s *hcSearcher, hi, lo, stop int, marks *uint64, pf int) (last, next int)
//
// hcRunSSE41 (the searches of hcSearcher.runGo from base = hi down to
// stop, the prefetch of the first chain node of the search pf positions
// below) with the match lengths compared 16 pixels at a time (MISMATCH16)
// and the matches extended to the left 16 positions at a time. The
// extension of runGo writes, at the positions b = base-k (k >= 1),
// dist<<12 | min(bestLen+k, 4095) while b >= low = max(lo, 1, dist) (and,
// for dist != 1, b >= base-8190+bestLen: 4095 positions past the one
// where the length reaches 4095) and argb[b-dist] == argb[b]; the next
// search is at the first b that fails. The first two positions are
// checked one at a time (most extensions in photos stop at one of them);
// then, from t = base-1, a block covers the positions t-15..t (lane i:
// t-15+i), compares them with their pixels at the distance with one
// VPCMPD and stores the lengths of the positions above its highest
// difference (a masked store), and a last block of fewer than 16
// positions above low is loaded with a mask (the lanes below low are not
// accessed).
// SI = argb, DI = chain, BX = base, R8 = bestLen, R9 = &argb[bestLen],
// R10 = argb[base+bestLen], R11 = p, R12 = iter, R13 = minPos, DX = maxLen;
// locals: the best distance, the length that ends the search, and R12 and
// R13 while MISMATCH16 uses them. The extension: AX = ol, CX = dist,
// BX = t, R12 = low, R10 = &argb[-dist], Z2 = the lengths of the block
// (before the cap), Z3 = 4095, Z4 = dist<<12, Z5 = 16.
TEXT ·hcRunAVX512(SB), NOSPLIT, $32-64
	MOVQ s+0(FP), AX
	MOVQ hcSearcher_argb(AX), SI
	MOVQ hcSearcher_chain(AX), DI
	MOVQ hi+8(FP), BX
	MOVQ $0, last+48(FP)

hz_search:
	CMPQ BX, stop+24(FP)
	JLT  hz_finish
	MOVQ BX, AX
	SUBQ pf+40(FP), AX
	JLT  hz_nopf
	MOVLQSX    (DI)(AX*4), CX
	TESTQ      CX, CX
	JLT        hz_nopf
	PREFETCHT0 (SI)(CX*4)
	PREFETCHT0 (DI)(CX*4)

hz_nopf:
	MOVQ s+0(FP), AX
	MOVQ hcSearcher_size(AX), DX
	SUBQ BX, DX
	DECQ DX                      // maxLen = min(size-1-base, maxLength)
	CMPQ DX, $4095
	JLE  hz_maxlen
	MOVQ $4095, DX

hz_maxlen:
	MOVQ DX, CX
	CMPQ CX, $256
	JLE  hz_lmax
	MOVQ $256, CX

hz_lmax:
	MOVQ    CX, lmax-32(SP)      // lengthMax = min(maxLen, 256)
	MOVQ    hcSearcher_iterMax(AX), R12
	MOVQ    BX, R13
	SUBQ    hcSearcher_window(AX), R13
	JGT     hz_minpos
	XORL    R13, R13             // minPos = max(base-window, 0)

hz_minpos:
	MOVLQSX (DI)(BX*4), R11
	XORL    R8, R8
	MOVQ    $0, dist-24(SP)
	MOVBLZX hcSearcher_lowEffort(AX), CX
	TESTL   CX, CX
	JNZ     hz_walkinit
	MOVQ    hcSearcher_xsize(AX), CX
	CMPQ    BX, CX
	JLT     hz_d1
	MOVQ    BX, AX
	SUBQ    CX, AX
	MOVL    (SI)(AX*4), AX
	CMPL    AX, (SI)(BX*4)
	JNE     hz_xsdone
	MOVQ    R12, iter-8(SP)
	MOVQ    R13, minpos-16(SP)
	MOVQ    BX, R12
	SUBQ    CX, R12
	LEAQ    (SI)(R12*4), R12
	LEAQ    (SI)(BX*4), R13
	MISMATCH16(hz_m1loop, hz_m1found, hz_m1tail, hz_m1done)
	MOVQ    iter-8(SP), R12
	MOVQ    minpos-16(SP), R13
	TESTQ   AX, AX
	JZ      hz_xsdone
	MOVQ    AX, R8
	MOVQ    s+0(FP), CX
	MOVQ    hcSearcher_xsize(CX), CX
	MOVQ    CX, dist-24(SP)

hz_xsdone:
	DECQ R12

hz_d1:
	LEAQ  (BX)(R8*1), AX
	MOVL  -4(SI)(AX*4), CX
	CMPL  CX, (SI)(AX*4)
	JNE   hz_d1done
	MOVQ  R12, iter-8(SP)
	MOVQ  R13, minpos-16(SP)
	LEAQ  -4(SI)(BX*4), R12
	LEAQ  (SI)(BX*4), R13
	MISMATCH16(hz_m2loop, hz_m2found, hz_m2tail, hz_m2done)
	MOVQ  iter-8(SP), R12
	MOVQ  minpos-16(SP), R13
	CMPQ  AX, R8
	JLE   hz_d1done
	MOVQ  AX, R8
	MOVQ  $1, dist-24(SP)

hz_d1done:
	DECQ R12
	CMPQ R8, $4095
	JNE  hz_walkinit
	LEAQ -1(R13), R11

hz_walkinit:
	LEAQ (BX)(R8*1), AX
	MOVL (SI)(AX*4), R10
	LEAQ (SI)(R8*4), R9
	JMP  hz_walk

	// The walk of the chain. Most candidates are rejected on their pixel
	// at bestLen: the loop that rejects them (hz_walk to hz_next, 29
	// bytes) has one taken branch, the length of a candidate is measured
	// out of line (hz_cand, at the end), and the loop starts a 64-byte
	// line. PCALIGN $64 also aligns the kernel to 64 bytes, so each of its
	// loops has the same place in its cache line in every binary. (With
	// the measurement inline, the loop crossed a line in some binaries,
	// and the photo then encoded 2.5-3% slower than with hcRunSSE41.)
	PCALIGN $64

hz_walk:
	CMPQ R11, R13
	JLT  hz_found
	DECQ R12
	JLE  hz_found
	MOVL (R9)(R11*4), AX
	CMPL AX, R10
	JEQ  hz_cand

hz_next:
	MOVLQSX (DI)(R11*4), R11
	JMP     hz_walk

hz_found:
	MOVQ  marks+32(FP), AX
	TESTQ AX, AX
	JZ    hz_nomark
	MOVQ  BX, CX
	ANDL  $63, CX
	MOVL  $1, DX
	SHLQ  CX, DX
	MOVQ  BX, CX
	SHRQ  $6, CX
	ORQ   DX, (AX)(CX*8)

hz_nomark:
	MOVQ BX, last+48(FP)
	MOVQ s+0(FP), AX
	MOVQ hcSearcher_ol(AX), AX
	MOVQ dist-24(SP), CX
	MOVQ CX, R11
	SHLQ $12, R11
	ORQ  R8, R11
	MOVL R11, (AX)(BX*4)        // ol[base] = dist<<12 | bestLen
	DECQ BX                     // t = base-1

	// The first two positions of the extension, t and t-1, one at a time
	// as in hcRunSSE41 (the length limit cannot stop them): 90% of the
	// extensions of the photo stop at t, and 8% at t-1.
	TESTQ CX, CX
	JZ    hz_search
	TESTQ BX, BX
	JZ    hz_search
	CMPQ  BX, lo+16(FP)
	JLT   hz_search
	CMPQ  BX, CX
	JLT   hz_search
	MOVQ  BX, R11
	SUBQ  CX, R11
	MOVL  (SI)(R11*4), R12
	CMPL  R12, (SI)(BX*4)
	JNE   hz_search
	LEAQ  -1(BX), R13
	TESTQ R13, R13
	JZ    hz_one
	CMPQ  R13, lo+16(FP)
	JLT   hz_one
	CMPQ  R13, CX
	JLT   hz_one
	MOVQ  R13, R11
	SUBQ  CX, R11
	MOVL  (SI)(R11*4), R12
	CMPL  R12, (SI)(R13*4)
	JEQ   hz_vinit

hz_one: // only t: ol[t] = dist<<12 | min(bestLen+1, 4095), search at t-1
	LEAQ    1(R8), R11
	MOVL    $4095, R12
	CMPQ    R11, R12
	CMOVQGT R12, R11
	MOVQ    CX, R12
	SHLQ    $12, R12
	ORQ     R11, R12
	MOVL    R12, (AX)(BX*4)
	MOVQ    R13, BX
	JMP     hz_search

hz_vinit: // the blocks, from t (t and t-1 again)
	// low = max(lo, dist, and base-8190+bestLen if dist != 1).
	MOVQ    lo+16(FP), R12
	CMPQ    R12, CX
	CMOVQLT CX, R12
	LEAQ    -8189(BX)(R8*1), R13
	XORL    R9, R9
	CMPQ    CX, $1
	CMOVQEQ R9, R13
	CMPQ    R12, R13
	CMOVQLT R13, R12
	VPBROADCASTD R8, Z2
	VPADDD       hcExtLanes<>(SB), Z2, Z2
	MOVL         $4095, R9
	VPBROADCASTD R9, Z3
	MOVQ         CX, R9
	SHLQ         $12, R9
	VPBROADCASTD R9, Z4
	MOVL         $16, R9
	VPBROADCASTD R9, Z5
	MOVQ         CX, R10
	NEGQ         R10
	LEAQ         (SI)(R10*4), R10

hz_vblock:
	VPMINUD   Z3, Z2, Z1
	VPORD     Z4, Z1, Z1         // the values of the block
	MOVQ      BX, R13
	SUBQ      R12, R13           // positions at or above low, minus 1
	CMPQ      R13, $15
	JLT       hz_vtail
	VMOVDQU32 -60(SI)(BX*4), Z0
	VPCMPD    $4, -60(R10)(BX*4), Z0, K1
	KMOVW     K1, R9
	TESTL     R9, R9
	JNZ       hz_vstop
	VMOVDQU32 Z1, -60(AX)(BX*4)
	VPADDD    Z5, Z2, Z2
	SUBQ      $16, BX
	JMP       hz_vblock

hz_vtail: // n = R13+1 < 16 positions left (R13 >= -1): lanes 16-n..15
	INCQ        R13
	JLE         hz_search        // none: the next search is at t
	MOVL        $16, CX
	SUBQ        R13, CX
	MOVL        $0xffff, R9
	SHLL        CX, R9
	KMOVW       R9, K2
	VMOVDQU32.Z -60(SI)(BX*4), K2, Z0
	VMOVDQU32.Z -60(R10)(BX*4), K2, Z6
	VPCMPD      $4, Z6, Z0, K2, K1
	KMOVW       K1, R9
	TESTL       R9, R9
	JNZ         hz_vstop
	VMOVDQU32   Z1, K2, -60(AX)(BX*4)
	SUBQ        R13, BX          // low-1
	JMP         hz_search

hz_vstop: // R9 = the lanes that differ: the next search is at the highest
	BSRL      R9, CX
	MOVL      $0xfffe, R9
	SHLL      CX, R9             // the lanes above it
	KMOVW     R9, K2
	VMOVDQU32 Z1, K2, -60(AX)(BX*4)
	LEAQ      -15(BX)(CX*1), BX
	JMP       hz_search

hz_finish:
	MOVQ BX, next+56(FP)
	VZEROUPPER
	RET

hz_cand: // the candidate p matches at bestLen: its length, a new best?
	MOVQ R12, iter-8(SP)
	MOVQ R13, minpos-16(SP)
	LEAQ (SI)(R11*4), R12
	LEAQ (SI)(BX*4), R13
	MISMATCH16(hz_m3loop, hz_m3found, hz_m3tail, hz_m3done)
	MOVQ iter-8(SP), R12
	MOVQ minpos-16(SP), R13
	CMPQ AX, R8
	JLE  hz_next
	MOVQ AX, R8
	MOVQ BX, CX
	SUBQ R11, CX
	MOVQ CX, dist-24(SP)
	LEAQ (BX)(R8*1), CX
	MOVL (SI)(CX*4), R10
	LEAQ (SI)(R8*4), R9
	CMPQ R8, lmax-32(SP)
	JLT  hz_next
	JMP  hz_found
