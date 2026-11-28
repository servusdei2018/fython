package val

import (
	"math"
	"math/big"
	"testing"
)

func TestHashInt64CPythonParity(t *testing.T) {
	cases := []struct {
		in   int64
		want int64
	}{
		{0, 0},
		{1, 1},
		{-1, -2},
		{-2, -2},
		{42, 42},
		{-42, -42},
		{(1 << 61) - 1, 0},
		{-((1 << 61) - 1), 0},
		{1 << 61, 1},
		{-(1 << 61), -2},
		{(1 << 61) + 1, 2},
		{-((1 << 61) + 1), -2},
		{math.MaxInt64, 3},
		{math.MinInt64, -4},
	}
	for _, tc := range cases {
		if got := HashInt64(tc.in); got != tc.want {
			t.Errorf("HashInt64(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestHashBigIntCPythonParity(t *testing.T) {
	mustHex := func(s string) *big.Int {
		bi, ok := new(big.Int).SetString(s, 0)
		if !ok {
			t.Fatalf("bad big.Int literal %q", s)
		}
		return bi
	}
	cases := []struct {
		name string
		val  *big.Int
		want int64
	}{
		{"zero", big.NewInt(0), 0},
		{"one", big.NewInt(1), 1},
		{"neg_one", big.NewInt(-1), -2},
		{"modulus", mustHex("0x1fffffffffffffff"), 0},
		{"neg_modulus", mustHex("-0x1fffffffffffffff"), 0},
		{"2_pow_61", mustHex("0x2000000000000000"), 1},
		{"neg_2_pow_61", mustHex("-0x2000000000000000"), -2},
		{"2_pow_128", new(big.Int).Lsh(big.NewInt(1), 128), 64},
		{"neg_2_pow_128", new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 128)), -64},
		// Multi-word boundary values exercising rem < PyHashModulus invariant before rem << 3.
		{"0x3fffffffffffffff_x2", mustHex("0x3fffffffffffffff3fffffffffffffff"), 9},
		{"0x3fffffffffffffff_x3", mustHex("0x3fffffffffffffff3fffffffffffffff3fffffffffffffff"), 73},
		{"0xffffffffffffffff_x2", mustHex("0xffffffffffffffffffffffffffffffff"), 63},
		{"0xffffffffffffffff_x3", mustHex("0xffffffffffffffffffffffffffffffffffffffffffffffff"), 511},
		{"mixed_max_words", mustHex("0x1fffffffffffffff3fffffffffffffffffffffffffffffff3fffffffffffffff"), 121},
		{"neg_0x3fffffffffffffff_x3", mustHex("-0x3fffffffffffffff3fffffffffffffff3fffffffffffffff"), -73},
		{"neg_0xffffffffffffffff_x3", mustHex("-0xffffffffffffffffffffffffffffffffffffffffffffffff"), -511},
	}
	for _, tc := range cases {
		if got := HashBigInt(tc.val); got != tc.want {
			t.Errorf("HashBigInt(%s) = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestHashDoubleCPythonParity(t *testing.T) {
	cases := []struct {
		name string
		in   float64
		want int64
	}{
		{"zero", 0.0, 0},
		{"neg_zero", math.Copysign(0, -1), 0},
		{"one", 1.0, 1},
		{"neg_one", -1.0, -2},
		{"neg_two", -2.0, -2},
		{"1.5", 1.5, 1152921504606846977},
		{"neg_1.5", -1.5, -1152921504606846977},
		{"one_third", 1.0 / 3.0, 768614336404564608},
		{"2_pow_61", float64(int64(1) << 61), 1},
		{"neg_2_pow_61", -float64(int64(1) << 61), -2},
		{"2_pow_100", math.Ldexp(1, 100), 549755813888},
		{"subnormal_min", math.SmallestNonzeroFloat64, 16777216},
		{"max_float64", math.MaxFloat64, 2234066890152476671},
		{"pos_inf", math.Inf(1), 314159},
		{"neg_inf", math.Inf(-1), -314159},
		{"nan", math.NaN(), 0},
	}
	for _, tc := range cases {
		if got := HashDouble(tc.in); got != tc.want {
			t.Errorf("HashDouble(%s=%v) = %d, want %d", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestHashComplexCPythonParity(t *testing.T) {
	cases := []struct {
		r, i float64
		want int64
	}{
		{1, 0, 1},
		{-1, 0, -2},
		{0, 1, 1000003},
		{1, 2, 2000007},
		{-1, -1, -2000008},
		{math.Inf(1), 0, 314159},
		{0, math.Inf(1), 314159942477},
		{1.5, 2.5, 4611686018429387911},
	}
	for _, tc := range cases {
		if got := HashComplex(tc.r, tc.i); got != tc.want {
			t.Errorf("HashComplex(%v, %v) = %d, want %d", tc.r, tc.i, got, tc.want)
		}
	}
}

func TestHashValueNumericEquivalence(t *testing.T) {
	bigOne := NewBigIntVal(big.NewInt(1))
	bigPow61 := NewBigIntVal(new(big.Int).Lsh(big.NewInt(1), 61))
	if HashValue(Int64Val(1)) != HashValue(Float64Val(1.0)) ||
		HashValue(Int64Val(1)) != HashValue(BoolVal(true)) ||
		HashValue(Int64Val(1)) != HashValue(bigOne) ||
		HashValue(Int64Val(1)) != HashValue(NewComplexVal(1, 0)) {
		t.Fatalf("numeric hash mismatch for 1 across int/float/bool/bigint/complex")
	}
	if HashValue(Int64Val(-1)) != HashValue(Float64Val(-1.0)) ||
		HashValue(Int64Val(-1)) != HashValue(NewComplexVal(-1, 0)) {
		t.Fatalf("numeric hash mismatch for -1 across int/float/complex")
	}
	if HashValue(Int64Val(1<<61)) != HashValue(Float64Val(float64(int64(1)<<61))) ||
		HashValue(Int64Val(1<<61)) != HashValue(bigPow61) {
		t.Fatalf("numeric hash mismatch for 2**61 across int64/float64/bigint")
	}
	if HashValue(Float64Val(math.NaN())) == 0 {
		t.Fatalf("HashValue(NaN) must return non-zero uint32 for internal tables")
	}
}
