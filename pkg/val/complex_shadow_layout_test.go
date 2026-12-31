package val

import (
	"math"
	"testing"
	"unsafe"
)

func TestShadowComplexStubLayoutAndZeroLeak(t *testing.T) {
	arena := NewShadowArena()
	_ = arena.ToStub(NoneVal())
	complexTypeStub := arena.ShadowType(ComplexType)
	h0, c0, r0 := arena.LiveCounts()
	if c0 != 0 {
		t.Fatalf("baseline customStubs count = %d, want 0", c0)
	}

	cases := []struct {
		name string
		real float64
		imag float64
		borr bool
	}{
		{"one_plus_two_j", 1.0, 2.0, false},
		{"neg_zero_borrow", math.Copysign(0, -1), 3.5, true},
		{"inf_nan", math.Inf(1), math.NaN(), false},
	}

	for _, tc := range cases {
		z := NewComplexVal(tc.real, tc.imag)
		var stub unsafe.Pointer
		if tc.borr {
			stub = arena.toBorrowRaw(z)
		} else {
			stub = arena.toStubRaw(z)
		}
		if stub == nil {
			t.Fatalf("%s: stub is nil", tc.name)
		}

		info, ok := arena.customStubs[uintptr(stub)]
		if !ok {
			t.Fatalf("%s: missing customStubs entry", tc.name)
		}
		if info.kind != customKindComplex {
			t.Fatalf("%s: kind = %d, want %d", tc.name, info.kind, customKindComplex)
		}
		if info.size != 32 {
			t.Fatalf("%s: size = %d, want 32", tc.name, info.size)
		}
		if got := *(*int64)(unsafe.Add(stub, StubOffRefcnt)); got != 1 {
			t.Fatalf("%s: ob_refcnt = %d, want 1", tc.name, got)
		}
		if got := *(*unsafe.Pointer)(unsafe.Add(stub, StubOffType)); got != complexTypeStub {
			t.Fatalf("%s: ob_type = %p, want %p", tc.name, got, complexTypeStub)
		}
		gotReal := *(*float64)(unsafe.Add(stub, 16))
		gotImag := *(*float64)(unsafe.Add(stub, 24))
		if math.Float64bits(gotReal) != math.Float64bits(tc.real) || math.Float64bits(gotImag) != math.Float64bits(tc.imag) {
			t.Fatalf("%s: cval = (%v, %v), want (%v, %v)", tc.name, gotReal, gotImag, tc.real, tc.imag)
		}

		rt := arena.FromStub(stub)
		if !rt.IsComplex() {
			t.Fatalf("%s: FromStub did not return complex", tc.name)
		}
		rc := rt.AsComplex()
		if math.Float64bits(rc.Real) != math.Float64bits(tc.real) || math.Float64bits(rc.Imag) != math.Float64bits(tc.imag) {
			t.Fatalf("%s: FromStub cval = (%v, %v), want (%v, %v)", tc.name, rc.Real, rc.Imag, tc.real, tc.imag)
		}

		arena.decrefStub(stub)
	}

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("leak detected: LiveCounts() = (%d, %d, %d), want (%d, %d, %d)", h1, c1, r1, h0, c0, r0)
	}

	// AliasShadowStub round-trip and layout check on an external 32-byte block.
	var extBlk [4]uint64
	zExt := NewComplexVal(3.5, -2.25)
	AliasShadowStub(arena, zExt, unsafe.Pointer(&extBlk[0]))
	if got := *(*float64)(unsafe.Add(unsafe.Pointer(&extBlk[0]), 16)); got != 3.5 {
		t.Fatalf("AliasShadowStub real = %v, want 3.5", got)
	}
	if got := *(*float64)(unsafe.Add(unsafe.Pointer(&extBlk[0]), 24)); got != -2.25 {
		t.Fatalf("AliasShadowStub imag = %v, want -2.25", got)
	}
	rtExt := arena.FromStub(unsafe.Pointer(&extBlk[0]))
	if !rtExt.IsComplex() || rtExt.AsComplex().Real != 3.5 || rtExt.AsComplex().Imag != -2.25 {
		t.Fatalf("AliasShadowStub FromStub = %v, want (3.5, -2.25)", rtExt)
	}
}
