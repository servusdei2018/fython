package sre

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"reflect"
	"sync"
	"testing"
)

// dfaCorpus exercises leftmost-first priority, greedy repetition, empty
// matches, bounded/unbounded loops and (for rejection) captures, anchors,
// look-around, non-greedy and possessive constructs.
var dfaCorpus = []struct {
	pat   string
	flags int
	subs  []string
}{
	{"a|ab", 0, []string{"a", "ab", "abc", "b"}},
	{"(a|ab)+", 0, []string{"a", "ab", "aab", "aba"}},
	{"(?:a|ab)+", 0, []string{"a", "ab", "aab"}},
	{"a+b|a", 0, []string{"a", "aa", "aab", "ab", "b"}},
	{"a*ab", 0, []string{"aaab", "ab", "b", "a"}},
	{"(?:ab|a)*", 0, []string{"", "ab", "abaab", "ba"}},
	{"(?:ab)+", 0, []string{"ab", "ababab", "aba", "ba"}},
	{"ab?c", 0, []string{"abc", "ac", "abbc"}},
	{"a{2,5}", 0, []string{"a", "aaaa", "aaaaaa", "b"}},
	{"a{2,}", 0, []string{"a", "aaa", "aaaaa"}},
	{"[ab]*a[ab]{3}", 0, []string{"aaaa", "abaa", "baaaa", "c"}},
	{".*end", 0, []string{"hello end", "end", "no", "a\nend"}},
	{"[a-z]+@[a-z]+", 0, []string{"ab@cd", "no", "a@b@c"}},
	{"foo|foobar|fooba", 0, []string{"foo", "foobar", "fooba", "foob"}},
	{"(?:a|b)*c", 0, []string{"aaabc", "c", "abd"}},
	{"x?y?z?", 0, []string{"", "x", "xyz", "z"}},
	{`\d{1,3}(?:\.\d{1,3})*`, 0, []string{"1.2.3", "42", "1.2.3.4.5", "abc"}},
	{"a.*b", 0, []string{"axxb", "ab", "b", "a"}},
	{"(?:foo|fo)*", 0, []string{"foofoo", "fof", "x"}},
	{"a{0,2}b", 0, []string{"b", "ab", "aab", "aaab"}},
	// Non-greedy / possessive / anchors / captures / look-around: ineligible but
	// must still agree with the rune path (fallback).
	{".*?end", 0, []string{"xendyend", "end"}},
	{"a*+b", 0, []string{"aaab", "ab", "b"}},
	{`^\w+$`, 0, []string{"abc", "a b", ""}},
	{`\bfoo\b`, 0, []string{"a foo b", "foobar", "foo"}},
	{"(a)(b+)", 0, []string{"abbb", "ab", "a"}},
	{"a(?=b)", 0, []string{"ab", "ac"}},
	{"(a+)\\1", 0, []string{"aa", "aaaa", "ab"}},
	{"(?:a|b)*?c", 0, []string{"aaac", "c"}},
	{"a|ab|abc", 0, []string{"abc", "ab", "a"}},
	{"[^a]+", 0, []string{"bbbc", "aabc"}},
	// Anchors and boundary contexts.
	{`^`, 0, []string{"", "a", "abc"}},
	{`\A`, 0, []string{"", "a"}},
	{`$`, 0, []string{"", "a", "a\n", "a\nb", "\n"}},
	{`\Z`, 0, []string{"", "a", "a\n"}},
	{`\b`, 0, []string{"", "a", " ", "a b", "_x"}},
	{`\B`, 0, []string{"", "a", "ab", "a b"}},
	{`a$`, 0, []string{"a", "ba", "a\n", "a\nb", "aa"}},
	{`^a`, 0, []string{"a", "ba", "a\n"}},
	{`\ba`, 0, []string{"a", "ba", "_a", " a"}},
	{`a\b`, 0, []string{"a", "ab", "a ", "a_"}},
	{`\Bfoo\B`, 0, []string{"foo", "afoob", "foo bar", "afoo"}},
	{`\w+\b`, 0, []string{"abc def", "abc_", "abc-"}},
	{`\b\w+\b`, 0, []string{"abc def", " a ", "_"}},
	{`\Aabc\Z`, 0, []string{"abc", "abcd", "xabc"}},
	{`(?m)^[a-z]+$`, FlagMultiline, []string{"abc\ndef", "ab\ncd\nef", "\n", "ab\n", "a-b\nc"}},
	{`(?m)^$`, FlagMultiline, []string{"", "\n", "a\n\nb", "\n\n"}},
	{`(?m)a$`, FlagMultiline, []string{"a\nb", "ba\n", "ab", "a"}},
	{`(?m)\bfoo\b`, FlagMultiline, []string{"foo\nfoo", "xfoo", "foo"}},
	{`^\w+$`, 0, []string{"abc", "a b", "", "a\n"}},
	{`\bfoo\b`, 0, []string{"a foo b", "foobar", "foo", "foo_", "_foo"}},
	{`\d*(?=\Z)`, 0, []string{"123", "123a"}},
	{`a\Z|\b`, 0, []string{"a", "b", "a\n"}},
	{`(?:^|,)a`, 0, []string{"a", ",a", "ba"}},
	{`(?:\b|_)x`, 0, []string{"x", " x", "_x", "ax"}},
	{`[a-z]+$`, 0, []string{"abc", "abc1", "1abc"}},
	{`\B[a-z]`, 0, []string{"abc", "a", "1a"}},
	{`(?m)^\s*$`, FlagMultiline, []string{"  \n\t\nx", "", "\n"}},
	{`x\b\B`, 0, []string{"x", "x_"}},
	// Ignore-case, ASCII categories, negated classes, DOTALL.
	{`(?i)abc`, 0, []string{"abc", "ABC", "aBc", "abd", "AbCd"}},
	{`(?i)[a-z]+`, 0, []string{"aBcD", "123", "xY1"}},
	{`(?i)hello\s+world`, 0, []string{"HELLO   world", "hello world", "helloworld"}},
	{`(?a)\w+`, 0, []string{"abc_1", "a-b", "ABC"}},
	{`\W+`, 0, []string{"a--b", "abc", "  "}},
	{`\S+`, 0, []string{" a b ", "   "}},
	{`\D+`, 0, []string{"12ab34", "123"}},
	{`[^a-z]+`, 0, []string{"AB12", "abc", "ABc"}},
	{`(?s)a.c`, 0, []string{"a\nc", "abc", "ac"}},
	{`(?s).*end`, 0, []string{"a\nb\nend", "xend"}},
	{`x{3}y{2,4}z`, 0, []string{"xxxyyyz", "xxyyz", "xxxyyyyyz"}},
	{`(?i)(?:ab|a)*c`, 0, []string{"aBABc", "c", "ab"}},
}

func mustCompileDFA(t *testing.T, pat string, flags int) *Regexp {
	t.Helper()
	re, err := Compile([]rune(pat), flags, false)
	if err != nil {
		t.Fatalf("Compile(%q): %v", pat, err)
	}
	return re
}

func capsInt32ToInt(c []int32) []int {
	if c == nil {
		return nil
	}
	out := make([]int, len(c))
	for i, v := range c {
		out[i] = int(v)
	}
	return out
}

// TestDFAMatcherParity: the ASCII DFA path must agree with the rune
// backtracking path on caps, lastindex and outcome across all modes/positions.
func TestDFAMatcherParity(t *testing.T) {
	modes := []Mode{ModeSearch, ModeMatch, ModeFullMatch}
	for _, c := range dfaCorpus {
		re := mustCompileDFA(t, c.pat, c.flags)
		for _, sub := range c.subs {
			rs := []rune(sub)
			bs := []byte(sub)
			for _, mode := range modes {
				for pos := 0; pos <= len(rs); pos++ {
					for end := pos; end <= len(rs); end++ {
						want := re.Exec(rs, pos, end, mode)
						caps, last, ok := re.ExecASCIIInto(bs, pos, end, mode, false, nil)
						if (want != nil) != ok {
							t.Fatalf("pat=%q sub=%q mode=%v pos=%d end=%d: rune=%v byte=%v",
								c.pat, sub, mode, pos, end, want, ok)
						}
						if !ok {
							continue
						}
						gotCaps := capsInt32ToInt(caps)
						if !reflect.DeepEqual(gotCaps, want.Caps) || last != want.LastIndex {
							t.Fatalf("pat=%q sub=%q mode=%v pos=%d end=%d: rune=(%v,%d) byte=(%v,%d)",
								c.pat, sub, mode, pos, end, want.Caps, want.LastIndex, gotCaps, last)
						}
					}
				}
			}
		}
	}
}

func TestDFAEligibility(t *testing.T) {
	eligible := []string{
		"a|ab", "(?:a|ab)+", "a+b|a", "a*ab", "(?:ab|a)*", "(?:ab)+", "a{2,5}",
		"[ab]*a[ab]{3}", ".*end", "[a-z]+@[a-z]+", "foo|foobar", "(?:a|b)*c",
		`\d{1,3}(?:\.\d{1,3})*`, `^\w+$`, `\bfoo\b`, `(?m)^[a-z]+$`, `a\\Z`, `\\Aabc`,
	}
	ineligible := []string{
		".*?end", "a*+b", "(a)(b+)", "a(?=b)", "(a+)\\1",
		"(?:a|b)*?c", "(?<=a)b", "(a)?b", "a+?", "a??", "a{1,3}?", "(?:ab)*?", "(?:a|ab)*?c",
		"a++", "a?+", "(?>a+)", "(?>a|ab)c", "(?:ab)*+c", "(?<!a)b", "(?:x)(a)", "(?P<x>a)?(?(x)b|c)",
	}
	for _, p := range eligible {
		re := mustCompileDFA(t, p, 0)
		if !re.dfaEligible {
			t.Errorf("pattern %q: want eligible", p)
		}
	}
	for _, p := range ineligible {
		re := mustCompileDFA(t, p, 0)
		if re.dfaEligible {
			t.Errorf("pattern %q: want ineligible", p)
		}
	}
}

// TestDFAOverflowFallback verifies a program that exceeds maxDFAStates falls
// back (dfa nil) and still produces backtracker-identical results.
func TestDFAOverflowFallback(t *testing.T) {
	re := mustCompileDFA(t, "[ab]*a[ab]{9}", 0)
	if !re.dfaEligible {
		t.Fatalf("pattern unexpectedly ineligible")
	}
	// Force the build.
	if d := re.dfaForMode(ModeSearch); d != nil {
		t.Fatalf("expected DFA overflow (nil), got %d states", d.numClasses)
	}
	if re.dfaFull.Load() != nil {
		t.Fatalf("expected full DFA nil after overflow")
	}
	// Fallback must still match the backtracker everywhere.
	for _, sub := range []string{"aaaaaaaaaa", "abababababa", "bbbaaabbbaa", "a"} {
		rs := []rune(sub)
		bs := []byte(sub)
		want := re.Exec(rs, 0, len(rs), ModeSearch)
		_, _, ok := re.ExecASCIIInto(bs, 0, len(bs), ModeSearch, false, nil)
		if (want != nil) != ok {
			t.Fatalf("sub=%q: rune=%v byte=%v", sub, want, ok)
		}
	}
}

// TestDFABuildOnceOnly pins that a never-executed pattern builds nothing.
func TestDFABuildOnceOnly(t *testing.T) {
	re := mustCompileDFA(t, "abc", 0)
	if re.dfaSearch.Load() != nil || re.dfaFull.Load() != nil {
		t.Fatal("DFA built before first execution")
	}
	re.ExecASCIIInto([]byte("abc"), 0, 3, ModeSearch, false, nil)
	if re.dfaSearch.Load() == nil {
		t.Fatal("DFA not built on first execution")
	}
}

// TestDFAConcurrent exercises concurrent first-build + lock-free reads -race.
func TestDFAConcurrent(t *testing.T) {
	res := mustCompileDFA(t, "(?:ab|a)*", 0)
	in := []byte("abaabab")
	want := res.Exec([]rune("abaabab"), 0, len(in), ModeSearch)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 2000 {
				caps, last, ok := res.ExecASCIIInto(in, 0, len(in), ModeSearch, false, nil)
				if (want != nil) != ok {
					t.Errorf("ok mismatch")
					return
				}
				if ok {
					if !reflect.DeepEqual(capsInt32ToInt(caps), want.Caps) || last != want.LastIndex {
						t.Errorf("caps mismatch: %v vs %v", capsInt32ToInt(caps), want.Caps)
						return
					}
				}
			}
		})
	}
	wg.Wait()
}

// runGoASCII runs the ASCII byte engine for a case (the DFA dispatch path).
func runGoASCII(c tcase) result {
	var in []byte
	var pat []rune
	if c.Bytes {
		in = []byte(latin1(c.Str))
		for _, b := range []byte(latin1(c.Pat)) {
			pat = append(pat, rune(b))
		}
	} else {
		in = []byte(c.Str)
		pat = []rune(c.Pat)
	}
	re, err := Compile(pat, c.Flags, c.Bytes)
	if err != nil {
		return result{Err: true, Last: -1}
	}
	end := c.End
	if end == 0 || end > len(in) {
		end = len(in)
	}
	mode := ModeSearch
	switch c.Op {
	case "match":
		mode = ModeMatch
	case "fullmatch":
		mode = ModeFullMatch
	}
	caps, last, ok := re.ExecASCIIInto(in, c.Pos, end, mode, false, nil)
	if !ok {
		return result{Last: -1}
	}
	return result{Caps: capsInt32ToInt(caps), Last: last}
}

// TestDFAAnchorWindowsAgainstCPython checks anchor semantics with explicit
// pos/endpos windows, where left context is the absolute text[pos-1] and right
// context is hard-bounded at endpos, against CPython 3.15.
func TestDFAAnchorWindowsAgainstCPython(t *testing.T) {
	cases := []tcase{
		{Pat: `$`, Str: "a\nb", Pos: 0, End: 2},
		{Pat: `$`, Str: "a\nb", Pos: 0, End: 1},
		{Pat: `a$`, Str: "a\n", Pos: 0, End: 1},
		{Pat: `a$`, Str: "a\n", Pos: 0, End: 2},
		{Pat: `\Z`, Str: "ab", Pos: 0, End: 1},
		{Pat: `\b`, Str: "a b", Pos: 1, End: 2},
		{Pat: `\b`, Str: "a b", Pos: 2, End: 3},
		{Pat: `\B`, Str: "abc", Pos: 1, End: 3},
		{Pat: `\ba`, Str: "ba", Pos: 1, End: 2},
		{Pat: `a\b`, Str: "ab", Pos: 0, End: 1},
		{Pat: `(?m)^`, Str: "a\nb", Pos: 2, End: 3},
		{Pat: `(?m)^b`, Str: "a\nb", Pos: 0, End: 3},
		{Pat: `(?m)$`, Str: "a\nb", Pos: 0, End: 1},
		{Pat: `^`, Str: "abc", Pos: 1, End: 3},
		{Pat: `\A`, Str: "abc", Pos: 1, End: 3},
		{Pat: `\w+\b`, Str: "ab cd", Pos: 1, End: 4},
		{Pat: `\bfoo`, Str: "xfoo", Pos: 1, End: 4},
		{Op: "match", Pat: `\b`, Str: "ab", Pos: 1, End: 2},
		{Op: "fullmatch", Pat: `\w+`, Str: "abc", Pos: 0, End: 3},
		{Op: "fullmatch", Pat: `\w+`, Str: "abc", Pos: 0, End: 2},
		{Op: "fullmatch", Pat: `a$`, Str: "a\n", Pos: 0, End: 1},
	}
	py := findPython315(t)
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
		re := mustCompileDFA(t, c.Pat, c.Flags)
		in := []byte(c.Str)
		mode := ModeSearch
		switch c.Op {
		case "match":
			mode = ModeMatch
		case "fullmatch":
			mode = ModeFullMatch
		}
		end := c.End
		if end == 0 || end > len(in) {
			end = len(in)
		}
		caps, last, ok := re.ExecASCIIInto(in, c.Pos, end, mode, false, nil)
		got := result{Last: -1}
		if ok {
			got.Caps = capsInt32ToInt(caps)
			got.Last = last
		}
		if !reflect.DeepEqual(got, want[i]) {
			t.Errorf("case %d %q pos=%d end=%d op=%q: got %+v want %+v", i, c.Pat, c.Pos, c.End, c.Op, got, want[i])
		}
	}
}

// TestDFADifferentialAgainstCPython checks the ASCII engine (DFA path where
// eligible, backtracker otherwise) against CPython 3.15 over the corpus.
func TestDFADifferentialAgainstCPython(t *testing.T) {
	py := findPython315(t)
	var cases []tcase
	for _, c := range dfaCorpus {
		for _, sub := range c.subs {
			for _, op := range []string{"search", "match", "fullmatch"} {
				cases = append(cases, tcase{Pat: c.pat, Str: sub, Flags: c.flags, Op: op})
			}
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
		got := runGoASCII(c)
		if !reflect.DeepEqual(got, want[i]) {
			t.Errorf("case %d %q on %q op=%q: got %+v want %+v", i, c.Pat, c.Str, c.Op, got, want[i])
		}
	}
}
