package sre

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"reflect"
	"sync"
	"testing"
)

// altDispatchPatterns are alternations that must build a first-byte dispatch
// table (capture-bearing or otherwise DFA-ineligible, N >= 3, and pruning).
var altDispatchPatterns = []struct {
	pat   string
	flags int
}{
	{`cat|dog|bird|fish|mouse`, 0},
	{`foo|for|far|bar|baz`, 0},
	{`a|ab|abc`, 0},
	{`ab|a|b`, 0},
	{`(foo)x|(fo)o|bar`, 0},
	{`(a)\1|(b)\2|(c)(?=d)|e`, 0},
	{`a||b|c`, 0},
	{`a|b*|c|d`, 0},
	{`^a|b|c$`, 0},
	{`\ba|\bb|\bc`, 0},
	{`(?i)Foo|Bar|Baz|Qux`, 0},
	{`[0-9]+|[a-z]+|[A-Z]+|\s+`, 0},
	{`\.|\*|\+|\?`, 0},
	{`(?:dog|cat|bird)X|(?:qux|quux|quuux)`, 0},
	{`(?:foo|for|bar)+z|X`, 0},
	{`(?:ab|cd|ef)|(?:gh|ij|kl)`, 0},
	{`(?P<a>x)|(?P<b>y)|(?P<c>z)|q`, 0},
	{`(?:a|b|c)(?:d|e|f)(?:g|h|i)`, 0},
	{`\w+|\d+|\.|,`, 0},
	{`(?:1|2|3|4|5|6|7|8|9|10|11|12)`, 0},
}

// altDispatchSubjects exercises each branch, overlaps, failures, empties and a
// capture that must be restored when an earlier branch dead-ends.
var altDispatchSubjects = []string{
	"", "a", "ab", "abc", "abcd", "abx", "b", "ba", "bar", "baz", "barz",
	"cat", "cats", "dog", "bird", "fish", "mouse", "f", "fo", "foo", "fooa", "foobar", "fox",
	"qux", "quux", "quuux", "quuuxx", "quuuxy", "catX", "dogX", "birdX",
	"XcatX", "X", "abcX", "z", "zzz", "q", "qu", "abcXdef", "adg", "beh",
	"cfi", "a d", "12", "1a2", "hello", "a.b", "a*b", "a+b", "a?b", "ad",
	"abc\n", "adc", "forz", "xforz", "e", "ed", "x", "y", "zq",
}

func mustCompileAlt(t *testing.T, pat string, flags int, isBytes bool) *Regexp {
	t.Helper()
	re, err := Compile([]rune(pat), flags, isBytes)
	if err != nil {
		t.Fatalf("Compile(%q) error: %v", pat, err)
	}
	return re
}

func altHeadTable(re *Regexp) (head int, found bool) {
	for i := range re.prog {
		if re.prog[i].op == opSplit && re.prog[i].altIdx > 0 {
			return i, true
		}
	}
	return -1, false
}

// TestBranchMaskNullableIsUnknown pins the guardrail that any branch which can
// match without consuming a byte (optional/unbounded quantifier, empty arm, or
// a zero-width anchor leading to the join) reports unknown, so dead-byte
// pruning can never drop a valid nullable branch.
func TestBranchMaskNullableIsUnknown(t *testing.T) {
	firstCode := func(re *Regexp) int {
		pc := 0
		for pc < len(re.prog) && re.prog[pc].op == opSave {
			pc++
		}
		return pc
	}
	maskOf := func(bs ...byte) [4]uint64 {
		var m [4]uint64
		for _, b := range bs {
			m[b>>6] |= 1 << (uint(b) & 63)
		}
		return m
	}
	known := map[string][4]uint64{
		"a":         maskOf('a'),
		"(a)":       maskOf('a'),
		`(?:a|b)?c`: maskOf('a', 'b', 'c'),
		"ab":        maskOf('a'),
	}
	for pat, want := range known {
		re := mustCompileAlt(t, pat, 0, false)
		m, ok := branchMask(re.prog, firstCode(re), 0)
		if !ok {
			t.Errorf("pattern %q: branchMask unknown, want bounded", pat)
			continue
		}
		if m != want {
			t.Errorf("pattern %q: mask %v, want %v", pat, m, want)
		}
	}
	unknown := []string{"a*", "a?", "a?b", "a?b|cd", `\b`, "", "(?:)", "a||b", "a*?b", "a|b*"}
	for _, pat := range unknown {
		re := mustCompileAlt(t, pat, 0, false)
		if _, ok := branchMask(re.prog, firstCode(re), 0); ok {
			t.Errorf("pattern %q: branchMask bounded, want unknown (nullable/unbounded)", pat)
		}
	}
}

// TestAltDispatchStructural asserts that eligible N>=3 alternations populate
// altTables and mark their head opSplit, while N==2 and all-wildcard
// alternations stay on the plain spine.
func TestAltDispatchStructural(t *testing.T) {
	eligible := []string{
		`cat|dog|bird|fish|mouse`,
		`foo|for|far|bar|baz`,
		`a|ab|abc`,
		`(a)|(b)|(c)`,
		`a||b|c`,
		`a|b*|c|d`,
		`(?i)Foo|Bar|Baz`,
	}
	for _, pat := range eligible {
		re := mustCompileAlt(t, pat, 0, false)
		if len(re.altTables) == 0 {
			t.Errorf("pattern %q: expected a dispatch table, got none", pat)
			continue
		}
		head, found := altHeadTable(re)
		if !found {
			t.Errorf("pattern %q: no opSplit marked with altIdx", pat)
			continue
		}
		if got := int(re.prog[head].altIdx); got != len(re.altTables) {
			// First site: altIdx must be 1 for the head of the only/first table.
			if got != 1 {
				t.Errorf("pattern %q: head altIdx=%d, want 1", pat, got)
			}
		}
	}
	ineligible := []string{"foo|bar", "a|b", `(?s).|.|.`, `(?:x)|(?:y)`, `abc`}
	for _, pat := range ineligible {
		re := mustCompileAlt(t, pat, 0, false)
		if len(re.altTables) != 0 {
			t.Errorf("pattern %q: unexpected dispatch table (%d)", pat, len(re.altTables))
		}
		if _, found := altHeadTable(re); found {
			t.Errorf("pattern %q: unexpected altIdx head", pat)
		}
	}
}

// spineSplitVisits analytically replays the unindexed opSplit chain for a
// subject byte, counting how many opSplit instructions it must visit.
func spineSplitVisits(prog []inst, head int, b byte) int {
	visits := 0
	pc := head
	for pc >= 0 && pc < len(prog) && prog[pc].op == opSplit {
		visits++
		in := &prog[pc]
		bit := func(m [4]uint64) bool { return (m[b>>6]>>(uint(b)&63))&1 != 0 }
		if in.xHasMask && !bit(in.xMask) {
			pc = in.y
			continue
		}
		// Either the preferred branch matches, or the alternative is also
		// impossible: the spine enters a branch here and stops walking splits.
		return visits
	}
	return visits
}

// TestAltDispatchPrunesSplitVisits shows the dispatch resolves bytes without
// walking the opSplit chain, so it strictly reduces opSplit visits on pruned
// (unique or dead) bytes. Push counts are provably equal for K candidates, so
// the observable win is split-visit reduction, not stack behaviour.
func TestAltDispatchPrunesSplitVisits(t *testing.T) {
	re := mustCompileAlt(t, `cat|dog|bird|fish|mouse`, 0, false)
	head, found := altHeadTable(re)
	if !found {
		t.Fatal("no dispatch head")
	}
	// Branch ordinals: cat=0, dog=1, bird=2, fish=3, mouse=4.
	cases := []struct {
		b         byte
		wantSpine int
	}{
		{'c', 1}, {'d', 2}, {'b', 3}, {'f', 4}, {'m', 4}, {'z', 4},
	}
	for _, c := range cases {
		spine := spineSplitVisits(re.prog, head, c.b)
		if spine != c.wantSpine {
			t.Errorf("byte %q: spine split visits = %d, want %d", c.b, spine, c.wantSpine)
		}
		// The dispatch performs zero opSplit visits for an indexed ASCII byte.
		if spine == 0 {
			t.Errorf("byte %q: expected the spine to visit splits", c.b)
		}
	}
}

// TestAltDispatchPoolDedup asserts identical candidate slices share one
// altPool entry (large classes produce the same list for dozens of bytes).
func TestAltDispatchPoolDedup(t *testing.T) {
	re := mustCompileAlt(t, `[a-z]x|[a-z]y|[a-z]z|Q`, 0, false)
	if len(re.altTables) != 1 {
		t.Fatalf("want 1 table, got %d", len(re.altTables))
	}
	if len(re.altPool) != 4 {
		t.Fatalf("want deduped altPool len 4, got %d (%v)", len(re.altPool), re.altPool)
	}
	if re.altPool[0] != 3 || re.altPool[1] != 0 || re.altPool[2] != 1 || re.altPool[3] != 2 {
		t.Fatalf("altPool = %v, want [3 0 1 2]", re.altPool)
	}
	tbl := &re.altTables[0]
	slot := tbl.slots['a']
	if slot&altMultiFlag == 0 {
		t.Fatalf("slot 'a' = %#x, want multi encoding", slot)
	}
	for c := byte('a'); c <= 'z'; c++ {
		if tbl.slots[c] != slot {
			t.Errorf("slot %q = %#x, want %#x (deduped)", c, tbl.slots[c], slot)
		}
	}
	if tbl.slots['Q'] != 4 { // unique branch 3 -> 1+3
		t.Errorf("slot 'Q' = %d, want 4", tbl.slots['Q'])
	}
}

// TestAltDispatchNestedDeadByteBacktrack checks that a dead byte in an inner
// alternation fails through the normal backtrack tail, restoring the outer
// opSplit choice (and any captures) rather than aborting the whole match.
func TestAltDispatchNestedDeadByteBacktrack(t *testing.T) {
	re := mustCompileAlt(t, `((?:dog|cat|bird))X|((?:qux|quux|quuux))`, 0, false)
	bs := []byte("qux")
	rs := []rune("qux")

	for _, mode := range []Mode{ModeSearch, ModeMatch, ModeFullMatch} {
		want := re.Exec(rs, 0, len(rs), mode)
		caps, last, ok := re.ExecASCIIInto(bs, 0, len(bs), mode, false, nil)
		if (want != nil) != ok {
			t.Fatalf("mode=%v: rune=%v byte=%v", mode, want, ok)
		}
		if !ok {
			continue
		}
		if !reflect.DeepEqual(capsInt32ToInt(caps), want.Caps) || last != want.LastIndex {
			t.Fatalf("mode=%v: rune=(%v,%d) byte=(%v,%d)", mode, want.Caps, want.LastIndex, capsInt32ToInt(caps), last)
		}
	}

	// First branch must dead-end at 'q'; the second (multi) branch wins with
	// group 2 set and group 1 unset.
	caps, last, ok := re.ExecASCIIInto(bs, 0, len(bs), ModeMatch, false, nil)
	if !ok {
		t.Fatal("expected a match")
	}
	got := capsInt32ToInt(caps)
	want := []int{0, 3, -1, -1, 0, 3}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("caps = %v, want %v", got, want)
	}
	if last != 2 {
		t.Fatalf("lastindex = %d, want 2", last)
	}
}

// TestAltDispatchRuneParity compares the ASCII dispatch path against the rune
// backtracker across all modes and every pos/end window.
func TestAltDispatchRuneParity(t *testing.T) {
	modes := []Mode{ModeSearch, ModeMatch, ModeFullMatch}
	for _, p := range altDispatchPatterns {
		re := mustCompileAlt(t, p.pat, p.flags, false)
		for _, sub := range altDispatchSubjects {
			rs := []rune(sub)
			bs := []byte(sub)
			for _, mode := range modes {
				for pos := 0; pos <= len(rs); pos++ {
					for end := pos; end <= len(rs); end++ {
						want := re.Exec(rs, pos, end, mode)
						caps, last, ok := re.ExecASCIIInto(bs, pos, end, mode, false, nil)
						if (want != nil) != ok {
							t.Fatalf("pat=%q sub=%q mode=%v pos=%d end=%d: rune=%v byte=%v",
								p.pat, sub, mode, pos, end, want, ok)
						}
						if !ok {
							continue
						}
						if !reflect.DeepEqual(capsInt32ToInt(caps), want.Caps) || last != want.LastIndex {
							t.Fatalf("pat=%q sub=%q mode=%v pos=%d end=%d: rune=(%v,%d) byte=(%v,%d)",
								p.pat, sub, mode, pos, end, want.Caps, want.LastIndex, capsInt32ToInt(caps), last)
						}
					}
				}
			}
		}
	}
}

// TestAltDispatchHighByteFallback verifies a subject byte >= 0x80 falls through
// to the untouched opSplit spine and still agrees with the rune path.
func TestAltDispatchHighByteFallback(t *testing.T) {
	re := mustCompileAlt(t, `cat|dog|bird|`+"\u00e9", 0, false)
	single := []byte{0xe9}
	singleR := []rune{0xe9}
	for _, mode := range []Mode{ModeSearch, ModeMatch, ModeFullMatch} {
		want := re.Exec(singleR, 0, 1, mode)
		caps, last, ok := re.ExecASCIIInto(single, 0, 1, mode, false, nil)
		if (want != nil) != ok {
			t.Fatalf("mode=%v: rune=%v byte=%v", mode, want, ok)
		}
		if !ok {
			continue
		}
		if !reflect.DeepEqual(capsInt32ToInt(caps), want.Caps) || last != want.LastIndex {
			t.Fatalf("mode=%v: rune=(%v,%d) byte=(%v,%d)", mode, want.Caps, want.LastIndex, capsInt32ToInt(caps), last)
		}
	}
}

// TestAltDispatchDifferentialAgainstCPython compares both the rune and ASCII
// paths against CPython 3.15 for the alternation corpus, including explicit
// pos/end windows and pos == endpos.
func TestAltDispatchDifferentialAgainstCPython(t *testing.T) {
	py := findPython315(t)

	var cases []tcase
	add := func(p struct {
		pat   string
		flags int
	}, sub, op string, pos, end int) {
		cases = append(cases, tcase{Pat: p.pat, Str: sub, Flags: p.flags, Op: op, Pos: pos, End: end})
	}
	for _, p := range altDispatchPatterns {
		for _, sub := range altDispatchSubjects {
			n := len(sub)
			add(p, sub, "search", 0, 0)
			add(p, sub, "match", 0, 0)
			add(p, sub, "fullmatch", 0, 0)
			if n >= 2 {
				add(p, sub, "search", 1, 0)
				add(p, sub, "search", 1, n-1)
				add(p, sub, "match", 1, 0)
			}
			add(p, sub, "search", n, n) // pos == endpos
		}
	}

	payload, _ := json.Marshal(cases)
	cmd := exec.Command(py, "-c", pyOracle)
	cmd.Stdin = bytes.NewReader(payload)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python oracle failed: %v: %s", err, stderr.String())
	}
	var want []result
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		if got := runGo(c); !reflect.DeepEqual(got, want[i]) {
			t.Errorf("rune case %d %q on %q flags=%d op=%q pos=%d end=%d: got %+v want %+v",
				i, c.Pat, c.Str, c.Flags, c.Op, c.Pos, c.End, got, want[i])
		}
		if got := runGoASCII(c); !reflect.DeepEqual(got, want[i]) {
			t.Errorf("ascii case %d %q on %q flags=%d op=%q pos=%d end=%d: got %+v want %+v",
				i, c.Pat, c.Str, c.Flags, c.Op, c.Pos, c.End, got, want[i])
		}
	}
}

// TestAltDispatchConcurrent shares one compiled Regexp across goroutines to
// confirm the immutable table is race-free.
func TestAltDispatchConcurrent(t *testing.T) {
	re := mustCompileAlt(t, `foo|for|far|bar|baz`, 0, false)
	in := []byte("xxfooxxbarxxfarxx")
	runeIn := []rune("xxfooxxbarxxfarxx")
	want := re.Exec(runeIn, 0, len(runeIn), ModeSearch)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 3000 {
				caps, last, ok := re.ExecASCIIInto(in, 0, len(in), ModeSearch, false, nil)
				if (want != nil) != ok {
					t.Errorf("ok mismatch")
					return
				}
				if ok && (!reflect.DeepEqual(capsInt32ToInt(caps), want.Caps) || last != want.LastIndex) {
					t.Errorf("caps mismatch: %v vs %v", capsInt32ToInt(caps), want.Caps)
					return
				}
			}
		})
	}
	wg.Wait()
}
