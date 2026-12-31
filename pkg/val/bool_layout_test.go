package val

import (
	"testing"
	"unsafe"
)

func TestBoolImmortalLongLayout(t *testing.T) {
	arena := NewShadowArena()

	cases := []struct {
		name      string
		val       Value
		wantTag   uint64
		wantDigit uint32
		wantBool  bool
	}{
		{name: "True", val: BoolVal(true), wantTag: 1 << 3, wantDigit: 1, wantBool: true},
		{name: "False", val: BoolVal(false), wantTag: 1, wantDigit: 0, wantBool: false},
	}

	// Verify ensureImmortalsLocked path.
	for _, tc := range cases {
		stub := arena.ToStub(tc.val)
		if stub == nil {
			t.Fatalf("%s: ToStub returned nil", tc.name)
		}
		if got := *stubRefcnt(stub); got != ImmortalRefcnt {
			t.Fatalf("%s: refcnt=%d, want ImmortalRefcnt=%d", tc.name, got, ImmortalRefcnt)
		}
		if got := *(*uint64)(unsafe.Add(stub, 16)); got != tc.wantTag {
			t.Fatalf("%s (immortal): lv_tag=%d, want %d", tc.name, got, tc.wantTag)
		}
		if got := *(*uint32)(unsafe.Add(stub, 24)); got != tc.wantDigit {
			t.Fatalf("%s (immortal): ob_digit[0]=%d, want %d", tc.name, got, tc.wantDigit)
		}
		back := arena.FromStub(stub)
		if !back.IsBool() || back.AsBool() != tc.wantBool {
			t.Fatalf("%s (immortal): FromStub returned %v (IsBool=%v), want bool(%v)", tc.name, back, back.IsBool(), tc.wantBool)
		}
	}

	h0, c0, r0 := arena.LiveCounts()

	// Verify AliasShadowStub path with distinct external blocks.
	var blks [2][StubSize]byte
	for i, tc := range cases {
		p := unsafe.Pointer(&blks[i][0])
		// Pre-dirty offsets to verify initialization overwrites them cleanly.
		*(*uint64)(unsafe.Add(p, 16)) = 0xdeadbeefdeadbeef
		*(*uint64)(unsafe.Add(p, 24)) = 0xbadc0de0badc0de0

		AliasShadowStub(arena, tc.val, p)

		if got := *stubRefcnt(p); got != ImmortalRefcnt {
			t.Fatalf("%s (aliased): refcnt=%d, want ImmortalRefcnt=%d", tc.name, got, ImmortalRefcnt)
		}
		if got := *(*uint64)(unsafe.Add(p, 16)); got != tc.wantTag {
			t.Fatalf("%s (aliased): lv_tag=%d, want %d", tc.name, got, tc.wantTag)
		}
		if got := *(*uint32)(unsafe.Add(p, 24)); got != tc.wantDigit {
			t.Fatalf("%s (aliased): ob_digit[0]=%d, want %d", tc.name, got, tc.wantDigit)
		}
		if got := *(*uint32)(unsafe.Add(p, 28)); got != 0 {
			t.Fatalf("%s (aliased): ob_digit[0] high padding=%d, want 0", tc.name, got)
		}
		back := arena.FromStub(p)
		if !back.IsBool() || back.AsBool() != tc.wantBool {
			t.Fatalf("%s (aliased): FromStub returned %v (IsBool=%v), want bool(%v)", tc.name, back, back.IsBool(), tc.wantBool)
		}
		if arena.ToStub(tc.val) != p {
			t.Fatalf("%s (aliased): ToStub did not return aliased pointer", tc.name)
		}
	}

	// Aliasing the 2 bool singletons adds 2 customStubs and 2 handles (old immortal
	// handles stay registered) and preserves reverse map cardinality (0 leaks).
	h1, c1, r1 := arena.LiveCounts()
	if h1-h0 != 2 || c1-c0 != 2 || r1 != r0 {
		t.Fatalf("unexpected LiveCounts delta after aliasing bool singletons: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
	// Verify round-trips do not allocate or leak.
	for _, tc := range cases {
		p := arena.ToStub(tc.val)
		_ = arena.FromStub(p)
	}
	if h2, c2, r2 := arena.LiveCounts(); h2 != h1 || c2 != c1 || r2 != r1 {
		t.Fatalf("LiveCounts drifted after bool round-trips: before=(%d,%d,%d) after=(%d,%d,%d)", h1, c1, r1, h2, c2, r2)
	}
}
