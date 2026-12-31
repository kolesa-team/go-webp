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

package rowdiff

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// asmInst is an instruction of an assembly kernel: its text, without
// labels and comments, and its line in the source.
type asmInst struct {
	line int
	text string
}

// asmKernels returns the instructions of each TEXT symbol of the Go
// assembly src, with the #define macros it uses expanded, by name (the
// part after the middle dot).
func asmKernels(t *testing.T, src string) map[string][]asmInst {
	t.Helper()
	lines := strings.Split(src, "\n")
	macros := map[string][]asmInst{}
	kernels := map[string][]asmInst{}
	label := regexp.MustCompile(`^\w+:\s*`)
	var cur string // the TEXT symbol the lines belong to, or ""
	for i := 0; i < len(lines); i++ {
		s := lines[i]
		if j := strings.Index(s, "//"); j >= 0 {
			s = s[:j]
		}
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(s, "#define "):
			cur = ""
			name := strings.TrimPrefix(s, "#define ")
			name = name[:strings.IndexAny(name+" ", "( \\")]
			for cont := strings.HasSuffix(s, `\`); cont && i+1 < len(lines); {
				i++
				body := strings.TrimSpace(lines[i])
				cont = strings.HasSuffix(body, `\`)
				body = strings.TrimSpace(strings.TrimSuffix(body, `\`))
				if body != "" {
					macros[name] = append(macros[name], asmInst{i + 1, body})
				}
			}
			continue
		case strings.HasPrefix(s, "TEXT "):
			s = strings.TrimPrefix(s, "TEXT ")
			cur = s[strings.Index(s, "·")+len("·") : strings.Index(s, "(SB)")]
			kernels[cur] = nil
			continue
		case strings.HasPrefix(s, "DATA ") || strings.HasPrefix(s, "GLOBL ") || strings.HasPrefix(s, "#"):
			cur = ""
			continue
		}
		s = label.ReplaceAllString(s, "")
		if cur == "" || s == "" {
			continue
		}
		name := s[:strings.IndexAny(s+" ", "( \t")]
		if m, ok := macros[name]; ok {
			kernels[cur] = append(kernels[cur], m...)
			continue
		}
		kernels[cur] = append(kernels[cur], asmInst{i + 1, s})
	}
	return kernels
}

// asmVectorRegs matches the vector and mask registers of an instruction.
var asmVectorRegs = regexp.MustCompile(`\b([XYZK])([0-9]+)\b`)

// TestAsmEncodings checks the encodings that rowdiff_amd64.s states for
// its kernels, on the source: lossySSE41 has legacy SSE instructions only
// (no V or K mnemonic, no Y, Z or K register); every instruction of
// lossyAVX2 that names an X or Y register has a V mnemonic, so a VEX
// encoding (and names none of X16-X31, Y16-Y31, Z or K, which need
// EVEX); every one of lossyAVX512 that names a vector or mask register
// has a V or K mnemonic; and both of these execute VZEROUPPER before
// every RET. A legacy SSE instruction in a VEX kernel costs a transition
// of the SSE/AVX state, or a false dependency, when the upper halves of
// the YMM registers are dirty; the assembler encodes it without a word.
func TestAsmEncodings(t *testing.T) {
	src, err := os.ReadFile("rowdiff_amd64.s")
	if err != nil {
		t.Fatal(err)
	}
	kernels := asmKernels(t, string(src))
	type rule struct {
		vex     bool   // a V or K mnemonic for the instructions with registers
		regs    string // the register kinds allowed
		maxNum  int    // the highest register number allowed
		zeroUpp bool   // VZEROUPPER before every RET
		uses    string // an instruction of a macro the kernel must contain
	}
	rules := map[string]rule{
		"lossySSE41":  {false, "X", 15, false, "PMULLW"},
		"lossyAVX2":   {true, "XY", 15, true, "VPMULLW"},
		"lossyAVX512": {true, "XYZK", 31, true, "VPCMPUW"},
	}
	if len(kernels) != len(rules) {
		t.Fatalf("kernels %v; want those of %v", kernels, rules)
	}
	for name, insts := range kernels {
		r, ok := rules[name]
		if !ok {
			t.Errorf("%s: no encoding rule", name)
			continue
		}
		var used bool
		for i, in := range insts {
			fields := strings.Fields(in.text)
			mn, _, _ := strings.Cut(fields[0], ".")
			used = used || mn == r.uses
			vex := strings.HasPrefix(mn, "V") || strings.HasPrefix(mn, "K")
			regs := asmVectorRegs.FindAllStringSubmatch(in.text, -1)
			for _, m := range regs {
				if num, _ := strconv.Atoi(m[2]); !strings.Contains(r.regs, m[1]) || num > r.maxNum {
					t.Errorf("%s, line %d: %s: register %s%s", name, in.line, in.text, m[1], m[2])
				}
			}
			if r.vex && len(regs) > 0 && !vex {
				t.Errorf("%s, line %d: %s: a legacy SSE instruction", name, in.line, in.text)
			}
			if !r.vex && vex {
				t.Errorf("%s, line %d: %s: a VEX or EVEX instruction", name, in.line, in.text)
			}
			if r.zeroUpp && mn == "RET" && (i == 0 || insts[i-1].text != "VZEROUPPER") {
				t.Errorf("%s, line %d: RET without VZEROUPPER before it", name, in.line)
			}
		}
		if !used {
			t.Errorf("%s: %d instructions without %s: the macros were not expanded", name, len(insts), r.uses)
		}
	}
}
