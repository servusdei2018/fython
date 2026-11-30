package sre

import "testing"

func mustCompileRE(t *testing.T, pat string, flags int, isBytes bool) *Regexp {
	t.Helper()
	re, err := Compile([]rune(pat), flags, isBytes)
	if err != nil {
		t.Fatalf("Compile(%q, flags=%d, bytes=%v) error: %v", pat, flags, isBytes, err)
	}
	return re
}

// TestCompiledFirstByteMetadata verifies that the compile-time first-byte
// acceleration metadata (required literal prefix, first-byte bitmap, case-fold
// and non-ASCII prefix markers, BOS anchoring) is populated for the pattern
// shapes that must engage the fail-fast and skip paths.
func TestCompiledFirstByteMetadata(t *testing.T) {
	cases := []struct {
		name          string
		pat           string
		wantFirst     bool
		wantFold      bool
		wantMask      bool
		wantPrefix    string
		wantASCIIPref string
		wantNonASCII  bool
		wantBos       bool
	}{
		{name: "literal-prefix", pat: "abc", wantFirst: true, wantPrefix: "abc", wantASCIIPref: "abc"},
		{name: "single-literal-then-set", pat: `a\d+`, wantFirst: true},
		{name: "folded-literal", pat: "(?i)abc", wantFirst: true, wantFold: true},
		{name: "leading-set", pat: "[abc]x", wantMask: true},
		{name: "branch-mask", pat: "(foo|bar)baz", wantMask: true},
		{name: "non-ascii-prefix", pat: "éé", wantFirst: true, wantPrefix: "éé", wantNonASCII: true},
		{name: "bos-anchored", pat: "^a", wantMask: true, wantBos: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			re := mustCompileRE(t, c.pat, 0, false)
			if re.hasFirst != c.wantFirst {
				t.Errorf("hasFirst = %v, want %v", re.hasFirst, c.wantFirst)
			}
			if re.firstFold != c.wantFold {
				t.Errorf("firstFold = %v, want %v", re.firstFold, c.wantFold)
			}
			if re.hasFirstMask != c.wantMask {
				t.Errorf("hasFirstMask = %v, want %v", re.hasFirstMask, c.wantMask)
			}
			if string(re.prefix) != c.wantPrefix {
				t.Errorf("prefix = %q, want %q", string(re.prefix), c.wantPrefix)
			}
			if string(re.asciiPrefix) != c.wantASCIIPref {
				t.Errorf("asciiPrefix = %q, want %q", string(re.asciiPrefix), c.wantASCIIPref)
			}
			if re.nonASCIIPrefix != c.wantNonASCII {
				t.Errorf("nonASCIIPrefix = %v, want %v", re.nonASCIIPrefix, c.wantNonASCII)
			}
			if re.bosOnly != c.wantBos {
				t.Errorf("bosOnly = %v, want %v", re.bosOnly, c.wantBos)
			}
		})
	}
}

// TestAnchoredFailFast exercises the O(1) anchored reject: ModeMatch must reject
// a position whose leading byte/prefix cannot begin the pattern, while still
// matching a valid position and honoring endpos.
func TestAnchoredFailFast(t *testing.T) {
	prefix := mustCompileRE(t, "abc", 0, false)
	// First byte matches but the required prefix does not.
	if got := prefix.Exec([]rune("abd"), 0, 3, ModeMatch); got != nil {
		t.Errorf("prefix mismatch should reject, got %+v", got)
	}
	// First byte differs entirely.
	if got := prefix.Exec([]rune("xabc"), 0, 4, ModeMatch); got != nil {
		t.Errorf("first-byte mismatch should reject, got %+v", got)
	}
	// Genuine anchored match at pos.
	got := prefix.Exec([]rune("xxabc"), 2, 5, ModeMatch)
	if got == nil || got.Caps[0] != 2 || got.Caps[1] != 5 {
		t.Fatalf("anchored match at pos 2 = %+v, want caps [2 5]", got)
	}
	// Prefix exceeds endpos.
	if got := prefix.Exec([]rune("xxabc"), 2, 4, ModeMatch); got != nil {
		t.Errorf("truncated endpos should reject, got %+v", got)
	}

	// Leading-set bitmap reject.
	setRE := mustCompileRE(t, "[abc]x", 0, false)
	if got := setRE.Exec([]rune("zzb"), 0, 3, ModeMatch); got != nil {
		t.Errorf("set-mask mismatch should reject, got %+v", got)
	}
	got = setRE.Exec([]rune("zbxa"), 1, 3, ModeMatch)
	if got == nil || got.Caps[0] != 1 || got.Caps[1] != 3 {
		t.Fatalf("set anchored match = %+v, want caps [1 3]", got)
	}
}

// TestASCIIByteMatcherParity verifies that the byte-oriented matcher (which uses
// the byte first-byte skip and prefix scan) and the rune-oriented matcher (which
// uses the rune equivalents) agree on caps, lastindex and match outcome across
// search/match/fullmatch with varying pos/endpos.
func TestASCIIByteMatcherParity(t *testing.T) {
	cases := []struct {
		pat  string
		in   string
		pos  int
		end  int
		mode Mode
	}{
		{"abc", "xxabcxx", 0, 7, ModeSearch},
		{"abc", "xxabcxx", 1, 7, ModeSearch},
		{"abc", "xxabcxx", 2, 5, ModeMatch},
		{"abc", "xxabcxx", 3, 5, ModeMatch},
		{"abc", "xxabcxx", 0, 2, ModeSearch},
		{"[abc]x", "zzzbxqax", 0, 8, ModeSearch},
		{"[abc]x", "zzzbxqax", 6, 8, ModeSearch},
		{"(foo|bar)baz", "xfoobazx", 0, 8, ModeSearch},
		{`\d{3}`, "ab123cd", 0, 7, ModeSearch},
		{"(?i)abc", "xxABCxx", 0, 7, ModeSearch},
		{"a.c", "xxabcxx", 2, 5, ModeMatch},
		{"a.c", "xxabcxx", 0, 7, ModeFullMatch},
		{"(a)(b+)", "xxabbbx", 2, 7, ModeMatch},
		{"", "abc", 0, 3, ModeSearch},
		{"a*", "bbb", 0, 3, ModeSearch},
		{"a*", "aaa", 0, 3, ModeFullMatch},
	}
	for i, c := range cases {
		re := mustCompileRE(t, c.pat, 0, false)
		runeCaps := re.Exec([]rune(c.in), c.pos, c.end, c.mode)

		byteCaps, byteLast, byteOK := re.ExecASCIIInto([]byte(c.in), c.pos, c.end, c.mode, false, nil)

		st := NewExecState()
		stateCaps, stateLast, stateOK := re.ExecASCIIIntoWithState(st, []byte(c.in), c.pos, c.end, c.mode, false, nil)

		if (runeCaps != nil) != byteOK {
			t.Fatalf("case %d (%q on %q): rune match=%v byte match=%v", i, c.pat, c.in, runeCaps != nil, byteOK)
		}
		if byteOK != stateOK {
			t.Fatalf("case %d (%q): stateless match=%v stateful match=%v", i, c.pat, byteOK, stateOK)
		}
		if !byteOK {
			continue
		}
		if runeCaps.LastIndex != byteLast || byteLast != stateLast {
			t.Errorf("case %d (%q on %q): lastindex rune=%d byte=%d state=%d", i, c.pat, c.in, runeCaps.LastIndex, byteLast, stateLast)
		}
		if len(runeCaps.Caps) != len(byteCaps) || len(byteCaps) != len(stateCaps) {
			t.Errorf("case %d (%q): caps length rune=%d byte=%d state=%d", i, c.pat, len(runeCaps.Caps), len(byteCaps), len(stateCaps))
			continue
		}
		for j := range byteCaps {
			if runeCaps.Caps[j] != int(byteCaps[j]) || byteCaps[j] != stateCaps[j] {
				t.Errorf("case %d (%q): cap %d rune=%d byte=%d state=%d", i, c.pat, j, runeCaps.Caps[j], byteCaps[j], stateCaps[j])
			}
		}
	}
}

// TestExecStateReuseAcrossCalls confirms a reused ExecState yields identical
// results to the stateless entry points, guarding the pooled-scratch path used
// by the VM hot loop.
func TestExecStateReuseAcrossCalls(t *testing.T) {
	re := mustCompileRE(t, "([a-z]+)@([a-z]+)", 0, false)
	inputs := []string{"ab@cd", "zz@yy", "no-at-sign", "q@w"}
	st := NewExecState()
	for _, in := range inputs {
		got, _, ok := re.ExecASCIIIntoWithState(st, []byte(in), 0, len(in), ModeSearch, false, nil)
		want := re.Exec([]rune(in), 0, len(in), ModeSearch)
		if (want != nil) != ok {
			t.Fatalf("input %q: state match=%v rune match=%v", in, ok, want != nil)
		}
		if !ok {
			continue
		}
		for j := range got {
			if want.Caps[j] != int(got[j]) {
				t.Fatalf("input %q cap %d: state=%d rune=%d", in, j, got[j], want.Caps[j])
			}
		}
	}
}
