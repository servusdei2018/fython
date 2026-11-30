package val

import (
	"math"
	"math/big"
	"testing"
)

// denseCmp compares two element slices through the internal comparison entry
// point that hosts the dense primitive-run fast path.
func denseCmp(ia, ib []Value, op uint8) bool {
	return compareSliceRich(nil, ia, ib, op).IsTruthy()
}

// checkOps asserts all six rich-compare results for (ia, ib) against the
// expected Python truth values.
func checkOps(t *testing.T, name string, ia, ib []Value, eq, lt bool) {
	t.Helper()
	cases := []struct {
		op   uint8
		got  bool
		want bool
	}{
		{CmpEQ, denseCmp(ia, ib, CmpEQ), eq},
		{CmpNEQ, denseCmp(ia, ib, CmpNEQ), !eq},
		{CmpLT, denseCmp(ia, ib, CmpLT), lt},
		{CmpLTE, denseCmp(ia, ib, CmpLTE), lt || eq},
		{CmpGT, denseCmp(ia, ib, CmpGT), !lt && !eq},
		{CmpGTE, denseCmp(ia, ib, CmpGTE), !lt},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Fatalf("%s op=%d: got %v, want %v", name, c.op, c.got, c.want)
		}
	}
}

func TestCompareSliceDenseAllInt(t *testing.T) {
	a := []Value{Int64Val(1), Int64Val(2), Int64Val(3)}
	b := []Value{Int64Val(1), Int64Val(2), Int64Val(3)}
	c := []Value{Int64Val(1), Int64Val(2), Int64Val(4)}
	checkOps(t, "int-eq", a, b, true, false)
	checkOps(t, "int-lt", a, c, false, true)
	checkOps(t, "int-gt", c, a, false, false)
	checkOps(t, "int-empty", nil, nil, true, false)
}

func TestCompareSliceDenseAllStr(t *testing.T) {
	a := []Value{NewStringVal("apple"), NewStringVal("banana")}
	b := []Value{NewStringVal("apple"), NewStringVal("banana")}
	c := []Value{NewStringVal("apple"), NewStringVal("banana!")}
	d := []Value{InternString("alpha"), InternString("beta")}
	e := []Value{InternString("alpha"), InternString("beta")}
	checkOps(t, "str-eq", a, b, true, false)
	checkOps(t, "str-lt", a, c, false, true)
	checkOps(t, "str-intern-eq", d, e, true, false)
	// UTF-8 byte order equals code-point order (no rune decoding): "z" (U+007A)
	// sorts before "é" (U+00E9), and its single byte 0x7A also sorts before the
	// two-byte 0xC3 0xA9 encoding.
	u1 := []Value{NewStringVal("z"), NewStringVal("a")}
	u2 := []Value{NewStringVal("é"), NewStringVal("a")}
	checkOps(t, "str-utf8", u1, u2, false, true)
}

func TestCompareSliceDenseBoolIntInterop(t *testing.T) {
	// True == 1, False == 0, False < 1 (bool and int64 unified in the fast loop).
	checkOps(t, "true-1", []Value{BoolVal(true)}, []Value{Int64Val(1)}, true, false)
	checkOps(t, "false-0", []Value{BoolVal(false)}, []Value{Int64Val(0)}, true, false)
	checkOps(t, "false-lt-1", []Value{BoolVal(false)}, []Value{Int64Val(1)}, false, true)
	checkOps(t, "true-gt-0", []Value{BoolVal(true)}, []Value{Int64Val(0)}, false, false)
}

func TestCompareSliceDenseFloatNaN(t *testing.T) {
	nan := math.NaN()
	// NaN is incomparable: only != is True, every ordering is False.
	assertNaN := func(name string, ia, ib []Value) {
		t.Helper()
		for _, op := range []uint8{CmpEQ, CmpNEQ, CmpLT, CmpLTE, CmpGT, CmpGTE} {
			want := op == CmpNEQ
			if got := denseCmp(ia, ib, op); got != want {
				t.Fatalf("%s op=%d: got %v, want %v", name, op, got, want)
			}
		}
	}
	assertNaN("nan-distinct", []Value{Float64Val(nan)}, []Value{Float64Val(nan)})
	assertNaN("nan-int", []Value{Float64Val(nan), Int64Val(1)}, []Value{Float64Val(nan), Int64Val(1)})
	// Equal finite floats still take the general path correctly.
	checkOps(t, "float-eq", []Value{Float64Val(1.5), Float64Val(2.5)}, []Value{Float64Val(1.5), Float64Val(2.5)}, true, false)
	checkOps(t, "float-lt", []Value{Float64Val(1.5)}, []Value{Float64Val(2.5)}, false, true)
}

func TestCompareSliceDenseBigInt(t *testing.T) {
	bigA := NewBigIntVal(new(big.Int).Lsh(big.NewInt(1), 200))
	bigB := NewBigIntVal(new(big.Int).Lsh(big.NewInt(1), 200))
	// int64 vs BigInt falls back to the general path.
	checkOps(t, "int-bigint-eq", []Value{Int64Val(5)}, []Value{bigA}, false, true)
	checkOps(t, "bigint-bigint-eq", []Value{bigA, Int64Val(1)}, []Value{bigB, Int64Val(1)}, true, false)
	small := NewBigIntVal(big.NewInt(1))
	checkOps(t, "bigint-lt", []Value{small}, []Value{bigA}, false, true)
}

func TestCompareSliceDenseMixedAndNested(t *testing.T) {
	a := []Value{Int64Val(1), NewStringVal("x"), NewTupleVal(Int64Val(2), Int64Val(3))}
	b := []Value{Int64Val(1), NewStringVal("x"), NewTupleVal(Int64Val(2), Int64Val(3))}
	c := []Value{Int64Val(1), NewStringVal("x"), NewTupleVal(Int64Val(2), Int64Val(4))}
	d := []Value{Int64Val(1), NewStringVal("y"), NewTupleVal(Int64Val(0), Int64Val(0))}
	checkOps(t, "mixed-eq", a, b, true, false)
	checkOps(t, "mixed-nested-lt", a, c, false, true)
	checkOps(t, "mixed-str-lt", a, d, false, true)
}

func TestCompareSliceDenseLengthMismatch(t *testing.T) {
	a := []Value{Int64Val(1), Int64Val(2)}
	b := []Value{Int64Val(1), Int64Val(2), Int64Val(3)}
	checkOps(t, "shorter", a, b, false, true)
	checkOps(t, "longer", b, a, false, false)
	checkOps(t, "prefix-eq", []Value{Int64Val(1)}, []Value{Int64Val(1)}, true, false)
}

func TestCompareSliceDenseCustomDunders(t *testing.T) {
	eqDict := NewDictVal(8).AsDict()
	cmp := func(name string, lt func(a, b int64) bool) {
		eqDict.Set(InternString(name), NewBuiltinFuncVal("DenseCmp."+name, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			return BoolVal(lt(args[0].AsInstance().Slots[0].AsInt64(), args[1].AsInstance().Slots[0].AsInt64()))
		}))
	}
	cmp("__eq__", func(a, b int64) bool { return a == b })
	cmp("__lt__", func(a, b int64) bool { return a < b })
	cmp("__le__", func(a, b int64) bool { return a <= b })
	cmp("__gt__", func(a, b int64) bool { return a > b })
	cmp("__ge__", func(a, b int64) bool { return a >= b })
	eqType := MustNewType("DenseCmp", []*PyType{ObjectType}, eqDict)

	n1 := makePrimSubInstance(eqType, Int64Val(1))
	n2 := makePrimSubInstance(eqType, Int64Val(1))
	n3 := makePrimSubInstance(eqType, Int64Val(2))

	checkOps(t, "custom-eq", []Value{n1}, []Value{n2}, true, false)
	checkOps(t, "custom-lt", []Value{n1}, []Value{n3}, false, true)
	checkOps(t, "custom-gt", []Value{n3}, []Value{n1}, false, false)
}
