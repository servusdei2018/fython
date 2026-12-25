package val

import (
	"math"
	"math/big"
	"strings"
	"testing"
)

func TestFloatCallParity(t *testing.T) {
	callFloat := func(arg Value) (Value, Value) {
		var ctx ExecContext
		res := FloatType.Slots.TpCall(&ctx, TypeVal(FloatType), []Value{arg}, nil)
		if ctx.HasException() {
			return NoneVal(), ctx.ActiveException
		}
		return res, NoneVal()
	}

	// Valid strings and bytes with underscores, whitespace, inf, nan.
	valid := []struct {
		in   Value
		want float64
		nan  bool
	}{
		{NewStringVal("3.14"), 3.14, false},
		{NewStringVal("  1_000.25_5  "), 1000.255, false},
		{NewStringVal("1_2e+2"), 1200, false},
		{NewStringVal("inf"), math.Inf(1), false},
		{NewStringVal("-Infinity"), math.Inf(-1), false},
		{NewStringVal("NaN"), 0, true},
		{NewBytesVal([]byte("  2_5.5 ")), 25.5, false},
		{NewByteArrayVal([]byte("-0.5")), -0.5, false},
		{NewBigIntVal(big.NewInt(123456789)), 123456789, false},
		{BoolVal(true), 1.0, false},
		{BoolVal(false), 0.0, false},
	}
	for _, tc := range valid {
		got, exc := callFloat(tc.in)
		if !exc.IsNone() {
			t.Fatalf("float(%v) raised unexpected exception: %v", tc.in, exc)
		}
		if !got.IsFloat64() {
			t.Fatalf("float(%v) did not return float, got %v", tc.in, got.Type())
		}
		if tc.nan {
			if !math.IsNaN(got.AsFloat64()) {
				t.Fatalf("expected NaN, got %v", got.AsFloat64())
			}
		} else if got.AsFloat64() != tc.want {
			t.Fatalf("float(%v) = %v, want %v", tc.in, got.AsFloat64(), tc.want)
		}
	}

	// Invalid strings/bytes must raise ValueError (not TypeError).
	invalid := []Value{
		NewStringVal("abc"),
		NewStringVal(""),
		NewStringVal("   "),
		NewStringVal("_1.0"),
		NewStringVal("1.0_"),
		NewStringVal("1__0.0"),
		NewStringVal("1_.0"),
		NewStringVal("1._0"),
		NewStringVal("1_e2"),
		NewStringVal("1e_2"),
		NewBytesVal([]byte("nope")),
		NewByteArrayVal([]byte("bad")),
	}
	for _, in := range invalid {
		_, exc := callFloat(in)
		if exc.IsNone() {
			t.Fatalf("float(%v) unexpectedly succeeded", in)
		}
		if exc.Type() != ValueErrorType {
			t.Fatalf("float(%v) raised %s, want ValueError", in, exc.Type().Name)
		}
		var msg string
		if argsVal, ok := exc.AsInstance().GetAttr(strArgs); ok && argsVal.IsTuple() && len(argsVal.AsTuple().Items) > 0 && argsVal.AsTuple().Items[0].IsAnyString() {
			msg = argsVal.AsTuple().Items[0].AsString()
		}
		if !strings.Contains(msg, "could not convert string to float") {
			t.Fatalf("float(%v) message = %q, want substring 'could not convert string to float'", in, msg)
		}
	}

	// BigInt overflow to +/-inf raises OverflowError.
	huge := new(big.Int).Exp(big.NewInt(10), big.NewInt(400), nil)
	_, exc := callFloat(NewBigIntVal(huge))
	if exc.IsNone() || exc.Type() != OverflowErrorType {
		t.Fatalf("float(10**400) raised %v, want OverflowError", exc)
	}

	// Non-string, non-number raises TypeError.
	_, exc = callFloat(NoneVal())
	if exc.IsNone() || exc.Type() != TypeErrorType {
		t.Fatalf("float(None) raised %v, want TypeError", exc)
	}
}
