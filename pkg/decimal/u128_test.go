package decimal

import (
	"math/big"
	"math/rand"
	"testing"
)

// bigDec builds the same finite value as newFiniteU128 but with Big set, which
// forces the math/big code path in applyContext/Add/Mul/Quantize.
func bigDec(c u128, neg bool, exp int64) Decimal {
	var b *big.Int
	if c.hi == 0 && c.lo == 0 {
		b = new(big.Int)
	} else {
		b = new(big.Int).SetUint64(c.hi)
		b.Lsh(b, 64)
		b.Or(b, new(big.Int).SetUint64(c.lo))
	}
	return Decimal{Neg: neg, Kind: Finite, Exp: exp, Big: b}
}

func sameDec(t *testing.T, what string, a, b Decimal, sa, sb SignalSet) {
	t.Helper()
	if a.ToString(true) != b.ToString(true) || sa != sb {
		t.Fatalf("%s mismatch: u128=%s/%b big=%s/%b", what, a.ToString(true), sa, b.ToString(true), sb)
	}
}

func randU128(rng *rand.Rand, smallBias bool) u128 {
	if smallBias {
		switch rng.Intn(3) {
		case 0:
			return u128{lo: uint64(rng.Intn(1 << 20))}
		case 1:
			return u128{lo: uint64(rng.Intn(1 << 45))}
		}
	}
	return u128{hi: rng.Uint64(), lo: rng.Uint64()}
}

func randCtx(rng *rand.Rand) Context {
	modes := [...]string{RoundCeiling, RoundDown, RoundFloor, RoundHalfDown, RoundHalfEven, RoundHalfUp, RoundUp, Round05Up}
	c := DefaultContext()
	c.Prec = int64(1 + rng.Intn(40))
	c.Rounding = modes[rng.Intn(len(modes))]
	c.Clamp = rng.Intn(2) == 1
	if rng.Intn(3) == 0 {
		// Occasionally tighten the range to exercise overflow/subnormal.
		c.Emax = int64(rng.Intn(24))
		c.Emin = -int64(rng.Intn(24))
	}
	return c
}

func TestU128ApplyContextDifferential(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5eed))
	for range 300000 {
		c := randU128(rng, true)
		neg := rng.Intn(2) == 1
		exp := int64(rng.Intn(200)) - 100
		cs := randCtx(rng)
		r1, s1 := applyContext(newFiniteU128(neg, c, exp), &cs)
		r2, s2 := applyContext(bigDec(c, neg, exp), &cs)
		sameDec(t, "applyContext", r1, r2, s1, s2)
	}
}

func TestU128AddDifferential(t *testing.T) {
	rng := rand.New(rand.NewSource(0xadd))
	for range 300000 {
		ca := randU128(rng, true)
		cb := randU128(rng, true)
		na := rng.Intn(2) == 1
		nb := rng.Intn(2) == 1
		ea := int64(rng.Intn(60)) - 30
		eb := int64(rng.Intn(60)) - 30
		cs := randCtx(rng)
		r1, s1 := Add(newFiniteU128(na, ca, ea), newFiniteU128(nb, cb, eb), &cs)
		r2, s2 := Add(bigDec(ca, na, ea), bigDec(cb, nb, eb), &cs)
		sameDec(t, "Add", r1, r2, s1, s2)

		r1, s1 = Sub(newFiniteU128(na, ca, ea), newFiniteU128(nb, cb, eb), &cs)
		r2, s2 = Sub(bigDec(ca, na, ea), bigDec(cb, nb, eb), &cs)
		sameDec(t, "Sub", r1, r2, s1, s2)
	}
}

func TestU128MulDifferential(t *testing.T) {
	rng := rand.New(rand.NewSource(0x111))
	for range 300000 {
		ca := randU128(rng, true)
		cb := randU128(rng, true)
		na := rng.Intn(2) == 1
		nb := rng.Intn(2) == 1
		ea := int64(rng.Intn(60)) - 30
		eb := int64(rng.Intn(60)) - 30
		cs := randCtx(rng)
		r1, s1 := Mul(newFiniteU128(na, ca, ea), newFiniteU128(nb, cb, eb), &cs)
		r2, s2 := Mul(bigDec(ca, na, ea), bigDec(cb, nb, eb), &cs)
		sameDec(t, "Mul", r1, r2, s1, s2)
	}
}

func TestU128QuantizeDifferential(t *testing.T) {
	rng := rand.New(rand.NewSource(0x9a11))
	for range 300000 {
		ca := randU128(rng, true)
		na := rng.Intn(2) == 1
		ea := int64(rng.Intn(60)) - 30
		tExp := int64(rng.Intn(60)) - 30
		cs := randCtx(rng)
		r1, s1 := Quantize(newFiniteU128(na, ca, ea), newFiniteU128(false, u128FromU64(1), tExp), &cs)
		r2, s2 := Quantize(bigDec(ca, na, ea), bigDec(u128FromU64(1), false, tExp), &cs)
		sameDec(t, "Quantize", r1, r2, s1, s2)
	}
}

func TestU128Boundaries(t *testing.T) {
	ctx := DefaultContext()
	ctx.Prec = 39

	// 10^38-1 (38 digits) and 10^38 (39 digits) fit; 10^39 does not (Big path).
	ten38 := pow10U128[38]
	below := ten38.sub(u128FromU64(1))

	cases := []u128{
		u128FromU64(0),
		u128FromU64(1),
		{hi: ^uint64(0), lo: ^uint64(0)}, // 2^128-1
		{hi: 1 << 63, lo: 0},             // 2^127
		below,                            // 10^38-1
		ten38,                            // 10^38
	}
	for _, c := range cases {
		r, sigs := applyContext(newFiniteU128(false, c, 0), &ctx)
		rb, sigsb := applyContext(bigDec(c, false, 0), &ctx)
		sameDec(t, "boundary", r, rb, sigs, sigsb)
	}

	// 10^39 requires the big path; verify Add agrees when one operand overflows
	// the fast-path gate.
	big39 := new(big.Int).Exp(big.NewInt(10), big.NewInt(39), nil)
	a := Decimal{Neg: false, Kind: Finite, Exp: 0, Big: big39}
	bb, _ := Parse("1")
	ctx40 := DefaultContext()
	ctx40.Prec = 40
	want := new(big.Int).Add(big39, big.NewInt(1)).String()
	r, _ := Add(a, bb, &ctx40)
	if got := r.CoeffBig().String(); got != want {
		t.Fatalf("10^39+1 = %s, want %s", got, want)
	}
}

func allocsOK(t *testing.T, name string, n int, fn func()) {
	t.Helper()
	if got := testing.AllocsPerRun(n, fn); got != 0 {
		t.Fatalf("%s allocated %v per run, want 0", name, got)
	}
}

func TestU128ZeroAlloc(t *testing.T) {
	ctx := DefaultContext()
	a, _ := Parse("1234567890123456789.99")
	b, _ := Parse("987654321.07")
	allocsOK(t, "Add", 1000, func() { Add(a, b, &ctx) })
	allocsOK(t, "Sub", 1000, func() { Sub(a, b, &ctx) })
	// Mul's fast path covers u64 x u64 operands (product <= 128 bits).
	sm1, _ := Parse("123456789.99")
	sm2, _ := Parse("987.07")
	allocsOK(t, "Mul", 1000, func() { Mul(sm1, sm2, &ctx) })
	q, _ := Parse("0.01")
	allocsOK(t, "Quantize", 1000, func() { Quantize(a, q, &ctx) })
	allocsOK(t, "applyContext", 1000, func() { applyContext(a, &ctx) })
}

func BenchmarkAddU128(b *testing.B) {
	ctx := DefaultContext()
	a, _ := Parse("1234567890123456789.99")
	c, _ := Parse("987654321.07")
	b.ReportAllocs()
	for range b.N {
		Add(a, c, &ctx)
	}
}

func BenchmarkMulU128(b *testing.B) {
	ctx := DefaultContext()
	// Both coefficients fit in 64 bits, so the product fits in 128 bits.
	a, _ := Parse("123456789.99")
	c, _ := Parse("987.07")
	b.ReportAllocs()
	for range b.N {
		Mul(a, c, &ctx)
	}
}

func BenchmarkMulBig(b *testing.B) {
	ctx := DefaultContext()
	a, _ := Parse("1234567890123456789.99")
	c, _ := Parse("987654321.07")
	b.ReportAllocs()
	for range b.N {
		Mul(a, c, &ctx)
	}
}

func BenchmarkQuantizeU128(b *testing.B) {
	ctx := DefaultContext()
	a, _ := Parse("1234567890123456789.99")
	q, _ := Parse("0.01")
	b.ReportAllocs()
	for range b.N {
		Quantize(a, q, &ctx)
	}
}

func BenchmarkApplyContextU128(b *testing.B) {
	ctx := DefaultContext()
	a, _ := Parse("1234567890123456789.99")
	b.ReportAllocs()
	for range b.N {
		applyContext(a, &ctx)
	}
}
