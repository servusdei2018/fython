package sre

import (
	"bytes"
	"testing"
)

func benchMustCompile(b *testing.B, pat string) *Regexp {
	b.Helper()
	re, err := Compile([]rune(pat), 0, false)
	if err != nil {
		b.Fatalf("Compile(%q): %v", pat, err)
	}
	return re
}

// BenchmarkAltDispatchDeadByteSearch: a 16-way capture-bearing alternation
// reached through a leading literal, so every 'q' position evaluates the head
// on a byte that matches no branch. The dispatch path fails with zero opSplit
// visits; the spine walks all 16.
func BenchmarkAltDispatchDeadByteSearch(b *testing.B) {
	re := benchMustCompile(b, `q(?:(aa)|(ab)|(ac)|(ad)|(ae)|(af)|(ag)|(ah)|(ai)|(aj)|(ak)|(al)|(am)|(an)|(ao)|(ap))`)
	hay := bytes.Repeat([]byte("qx"), 4096)
	b.SetBytes(int64(len(hay)))
	b.ReportAllocs()
	for b.Loop() {
		re.ExecASCIIInto(hay, 0, len(hay), ModeSearch, false, nil)
	}
}

// BenchmarkAltDispatchOverlapFindAll: an 8-way capture-bearing keyword
// alternation with shared first bytes, scanning a whole haystack and advancing
// past every match (a findall-style workload).
func BenchmarkAltDispatchOverlapFindAll(b *testing.B) {
	re := benchMustCompile(b, `(the)|(and)|(for)|(not)|(with)|(from)|(this)|(that)`)
	hay := bytes.Repeat([]byte("xxx the yyy and zzz for www not vvv with uuu from ttt this sss that "), 32)
	buf := make([]int32, 2*(re.NumGroups+1))
	b.SetBytes(int64(len(hay)))
	b.ReportAllocs()
	for b.Loop() {
		pos := 0
		for pos < len(hay) {
			caps, _, ok := re.ExecASCIIInto(hay, pos, len(hay), ModeSearch, false, buf[:0])
			if !ok {
				break
			}
			e := int(caps[1])
			if e <= pos {
				e = pos + 1
			}
			pos = e
		}
	}
}
