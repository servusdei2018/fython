package decimal

import (
	"testing"
)

func TestParseBasic(t *testing.T) {
	for _, s := range []string{"1.20", "-0", "0.00", "1E+3", "1_000.25_0", "Infinity", "-Infinity", "NaN", "sNaN123"} {
		if _, err := Parse(s); err != nil {
			t.Fatalf("Parse(%q) failed: %v", s, err)
		}
	}
	if _, err := Parse("abc"); err == nil {
		t.Fatalf("Parse(abc) should fail")
	}
	if _, err := Parse("1__2"); err == nil {
		t.Fatalf("Parse(1__2) should fail")
	}
}

func TestAddQuantize(t *testing.T) {
	a, _ := Parse("1.20")
	b, _ := Parse("2.5")
	ctx := DefaultContext()
	r, _ := Add(a, b, &ctx)
	if r.ToString(true) != "3.70" {
		t.Fatalf("Add = %s, want 3.70", r.ToString(true))
	}
	tq, _ := Parse("0.01")
	qq, sigs := Quantize(r, tq, &ctx)
	if sigs.Has(SigInvalidOperation) {
		t.Fatalf("Quantize signaled invalid")
	}
	if qq.ToString(true) != "3.70" {
		t.Fatalf("Quantize = %s", qq.ToString(true))
	}
}

func TestRoundingModes(t *testing.T) {
	v, _ := Parse("2.5")
	for _, mode := range []string{RoundHalfEven, RoundHalfUp, RoundDown, RoundUp, RoundCeiling, RoundFloor} {
		ctx := DefaultContext()
		ctx.Prec = 1
		ctx.Rounding = mode
		r, _ := Apply(v, &ctx)
		if r.CoeffBig().Sign() == 0 {
			t.Fatalf("rounding %s gave zero", mode)
		}
	}
}

func TestSpecialPropagation(t *testing.T) {
	ctx := DefaultContext()
	inf, _ := Parse("Infinity")
	zero, _ := Parse("0")
	if _, sigs := Div(inf, inf, &ctx); !sigs.Has(SigInvalidOperation) {
		t.Fatalf("Inf/Inf should signal invalid")
	}
	if _, sigs := Div(zero, zero, &ctx); !sigs.Has(SigInvalidOperation) {
		t.Fatalf("0/0 should signal invalid")
	}
	qn, _ := Parse("NaN")
	sn, _ := Parse("sNaN")
	if _, sigs := Add(qn, zero, &ctx); sigs != 0 {
		t.Fatalf("qNaN should pass without signal")
	}
	if _, sigs := Add(sn, zero, &ctx); !sigs.Has(SigInvalidOperation) {
		t.Fatalf("sNaN should signal invalid")
	}
	_ = inf
}

func TestSqrtExpLn(t *testing.T) {
	ctx := DefaultContext()
	two, _ := Parse("2")
	s, sigs := Sqrt(two, &ctx)
	if sigs.Has(SigInvalidOperation) {
		t.Fatalf("sqrt(2) invalid")
	}
	if s.ToString(true)[:5] != "1.414" {
		t.Fatalf("sqrt(2) = %s", s.ToString(true))
	}
	e, _ := Exp(two, &ctx)
	if e.CoeffBig().Sign() == 0 {
		t.Fatalf("exp(2) zero")
	}
	l, _ := Ln(two, &ctx)
	if l.CoeffBig().Sign() == 0 {
		t.Fatalf("ln(2) zero")
	}
}

func TestPowerMod(t *testing.T) {
	ctx := DefaultContext()
	a, _ := Parse("2")
	b, _ := Parse("10")
	m, _ := Parse("1000")
	r, _ := Power(a, b, true, m, &ctx)
	if r.ToString(true) != "24" {
		t.Fatalf("powmod = %s, want 24", r.ToString(true))
	}
}
