package decimal

import (
	"math/big"
)

func isIntegralValue(d Decimal) bool {
	if d.Kind != Finite {
		return false
	}
	if d.Exp >= 0 {
		return true
	}
	ca := d.CoeffBig()
	divisor := pow10(-d.Exp)
	rem := new(big.Int).Mod(ca, divisor)
	return rem.Sign() == 0
}

func toBigIntValue(d Decimal) (*big.Int, bool) {
	if d.Kind != Finite {
		return nil, false
	}
	ca := d.CoeffBig()
	if d.Exp >= 0 {
		ca.Mul(ca, pow10(d.Exp))
	} else {
		divisor := pow10(-d.Exp)
		if new(big.Int).Mod(ca, divisor).Sign() != 0 {
			return nil, false
		}
		ca.Quo(ca, divisor)
	}
	if d.Neg {
		ca.Neg(ca)
	}
	return ca, true
}

func bigFloatPrec(decPrec int64) uint {
	bits := max(uint(decPrec*4+64), 128)
	bits = min(bits, 2048)
	return bits
}

func pow10Float(n int64, prec uint) *big.Float {
	if n == 0 {
		return new(big.Float).SetPrec(prec).SetInt64(1)
	}
	neg := n < 0
	var m = n
	if neg {
		m = -m
	}
	ten := new(big.Float).SetPrec(prec).SetInt64(10)
	result := new(big.Float).SetPrec(prec).SetInt64(1)
	b := new(big.Float).SetPrec(prec).Set(ten)
	for m > 0 {
		if m&1 == 1 {
			result.Mul(result, b)
		}
		b.Mul(b, b)
		m >>= 1
	}
	if neg {
		one := new(big.Float).SetPrec(prec).SetInt64(1)
		one.Quo(one, result)
		return one
	}
	return result
}

func decimalToBigFloat(d Decimal, prec uint) *big.Float {
	f := new(big.Float).SetPrec(prec)
	if d.Kind == Inf || d.Kind == QNaN || d.Kind == SNaN {
		return f
	}
	ca := d.CoeffBig()
	f.SetInt(ca)
	if d.Exp != 0 {
		p := pow10Float(d.Exp, prec)
		f.Mul(f, p)
	}
	if d.Neg {
		f.Neg(f)
	}
	return f
}

func bigFloatToDecimal(f *big.Float, ctx *Context) Decimal {
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	n := max(int(prec)+8, 20)
	n = min(n, 500)
	s := f.Text('e', n)
	d, err := Parse(s)
	if err != nil {
		return newQNaN(false, nil, false)
	}
	r, _ := applyContext(d, ctx)
	return r
}

func tinyExp(exp int, prec uint) bool {
	return int64(-exp) > int64(prec)+20
}

func expTaylor(x *big.Float, prec uint) *big.Float {
	one := new(big.Float).SetPrec(prec).SetInt64(1)
	term := new(big.Float).SetPrec(prec).Set(one)
	sum := new(big.Float).SetPrec(prec).Set(one)
	n := int64(1)
	for {
		t := new(big.Float).SetPrec(prec).Mul(term, x)
		ni := new(big.Float).SetPrec(prec).SetInt64(n)
		t.Quo(t, ni)
		term.Set(t)
		sum.Add(sum, term)
		if term.Sign() == 0 {
			break
		}
		if n > 2000 {
			break
		}
		e := term.MantExp(nil)
		if tinyExp(e, prec) {
			break
		}
		n++
		if n > 5000 {
			break
		}
	}
	return sum
}

func lnHigh(prec uint) *big.Float {
	y := new(big.Float).SetPrec(prec).Quo(new(big.Float).SetPrec(prec).SetInt64(1), new(big.Float).SetPrec(prec).SetInt64(3))
	y2 := new(big.Float).SetPrec(prec).Mul(y, y)
	term := new(big.Float).SetPrec(prec).Set(y)
	sum := new(big.Float).SetPrec(prec).Set(y)
	n := int64(3)
	for {
		term.Mul(term, y2)
		t := new(big.Float).SetPrec(prec).Quo(term, new(big.Float).SetPrec(prec).SetInt64(n))
		sum.Add(sum, t)
		if n > 3000 {
			break
		}
		e := t.MantExp(nil)
		if tinyExp(e, prec) {
			break
		}
		n += 2
	}
	sum.Mul(sum, new(big.Float).SetPrec(prec).SetInt64(2))
	return sum
}

func lnTaylor(m *big.Float, prec uint) *big.Float {
	one := new(big.Float).SetPrec(prec).SetInt64(1)
	num := new(big.Float).SetPrec(prec).Sub(m, one)
	den := new(big.Float).SetPrec(prec).Add(m, one)
	y := new(big.Float).SetPrec(prec).Quo(num, den)
	y2 := new(big.Float).SetPrec(prec).Mul(y, y)
	term := new(big.Float).SetPrec(prec).Set(y)
	sum := new(big.Float).SetPrec(prec).Set(y)
	n := int64(3)
	for {
		term.Mul(term, y2)
		t := new(big.Float).SetPrec(prec).Quo(term, new(big.Float).SetPrec(prec).SetInt64(n))
		sum.Add(sum, t)
		if n > 5000 {
			break
		}
		e := t.MantExp(nil)
		if tinyExp(e, prec) {
			break
		}
		n += 2
	}
	sum.Mul(sum, new(big.Float).SetPrec(prec).SetInt64(2))
	return sum
}

func Exp(v Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := singleNan(v); ok {
		return r, s
	}
	if v.Kind == Inf {
		if v.Neg {
			return newFiniteSmall(false, 0, 0), newSignalSet()
		}
		return newInf(false), newSignalSet()
	}
	if v.isZero() {
		return newFiniteSmall(false, 1, 0), newSignalSet()
	}
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	bits := bigFloatPrec(prec + 10)
	xf := decimalToBigFloat(v, bits)
	trunc := new(big.Int)
	xf.Int(trunc)
	rem := new(big.Float).SetPrec(bits).SetInt(trunc)
	rem.Sub(xf, rem)
	half := new(big.Float).SetPrec(bits).SetFloat64(0.5)
	nhalf := new(big.Float).SetPrec(bits).SetFloat64(-0.5)
	n := new(big.Int).Set(trunc)
	if rem.Cmp(half) >= 0 {
		n.Add(n, big.NewInt(1))
		rem.Sub(rem, new(big.Float).SetPrec(bits).SetInt64(1))
	} else if rem.Cmp(nhalf) < 0 {
		n.Sub(n, big.NewInt(1))
		rem.Add(rem, new(big.Float).SetPrec(bits).SetInt64(1))
	}
	ef := expTaylor(rem, bits)
	e := expTaylor(new(big.Float).SetPrec(bits).SetInt64(1), bits)
	en := powBigFloat(e, n, bits)
	en.Mul(en, ef)
	return bigFloatToDecimal(en, ctx), newSignalSet(SigInexact, SigRounded)
}

func powBigFloat(base *big.Float, n *big.Int, prec uint) *big.Float {
	if n.Sign() == 0 {
		return new(big.Float).SetPrec(prec).SetInt64(1)
	}
	neg := n.Sign() < 0
	abs := new(big.Int).Abs(n)
	result := new(big.Float).SetPrec(prec).SetInt64(1)
	b := new(big.Float).SetPrec(prec).Set(base)
	for abs.Sign() > 0 {
		if abs.Bit(0) == 1 {
			result.Mul(result, b)
		}
		b.Mul(b, b)
		abs.Rsh(abs, 1)
	}
	if neg {
		one := new(big.Float).SetPrec(prec).SetInt64(1)
		one.Quo(one, result)
		return one
	}
	return result
}

func Ln(v Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := singleNan(v); ok {
		return r, s
	}
	if v.Kind == Inf {
		if v.Neg {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return newInf(false), newSignalSet()
	}
	if v.isZero() {
		return newInf(true), newSignalSet(SigDivisionByZero)
	}
	if v.Neg {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	one := newFiniteSmall(false, 1, 0)
	if cmpFinite(v, one) == 0 {
		return newFiniteSmall(false, 0, 0), newSignalSet()
	}
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	bits := bigFloatPrec(prec + 10)
	xf := decimalToBigFloat(v, bits)
	mant, exp2 := frexpBig(xf, bits)
	lm := lnTaylor(mant, bits)
	l2 := lnHigh(bits)
	kf := new(big.Float).SetPrec(bits).SetInt64(int64(exp2))
	kf.Mul(kf, l2)
	lm.Add(lm, kf)
	return bigFloatToDecimal(lm, ctx), newSignalSet(SigInexact, SigRounded)
}

func frexpBig(x *big.Float, prec uint) (*big.Float, int) {
	if x.Sign() == 0 {
		return new(big.Float).SetPrec(prec), 0
	}
	mant := new(big.Float).SetPrec(prec).Set(x)
	exp := 0
	two := new(big.Float).SetPrec(prec).SetInt64(2)
	half := new(big.Float).SetPrec(prec).SetFloat64(0.5)
	one := new(big.Float).SetPrec(prec).SetInt64(1)
	for mant.Cmp(one) >= 0 {
		mant.Quo(mant, two)
		exp++
	}
	for mant.Cmp(half) < 0 {
		mant.Mul(mant, two)
		exp--
	}
	return mant, exp
}

func Log10(v Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := singleNan(v); ok {
		return r, s
	}
	if v.Kind == Inf {
		if v.Neg {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return newInf(false), newSignalSet()
	}
	if v.isZero() {
		return newInf(true), newSignalSet(SigDivisionByZero)
	}
	if v.Neg {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	one := newFiniteSmall(false, 1, 0)
	if cmpFinite(v, one) == 0 {
		return newFiniteSmall(false, 0, 0), newSignalSet()
	}
	if isPowerOfTen(v) {
		e := v.Exp + int64(len(v.coeffString())) - 1
		neg := false
		var c *big.Int
		if e < 0 {
			c = big.NewInt(-e)
			neg = true
		} else {
			c = big.NewInt(e)
		}
		return applyContext(newFinite(neg, c, 0), ctx)
	}
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	bits := bigFloatPrec(prec + 10)
	xf := decimalToBigFloat(v, bits)
	mant, exp2 := frexpBig(xf, bits)
	lm := lnTaylor(mant, bits)
	l2 := lnHigh(bits)
	kf := new(big.Float).SetPrec(bits).SetInt64(int64(exp2))
	kf.Mul(kf, l2)
	lm.Add(lm, kf)
	ten := new(big.Float).SetPrec(bits).SetInt64(10)
	m10, e10 := frexpBig(ten, bits)
	l10 := lnTaylor(m10, bits)
	k10 := new(big.Float).SetPrec(bits).SetInt64(int64(e10))
	k10.Mul(k10, l2)
	l10.Add(l10, k10)
	lm.Quo(lm, l10)
	return bigFloatToDecimal(lm, ctx), newSignalSet(SigInexact, SigRounded)
}

func isPowerOfTen(v Decimal) bool {
	if v.Kind != Finite || v.isZero() {
		return false
	}
	s := v.coeffString()
	if len(s) == 0 {
		return false
	}
	if s[0] != '1' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] != '0' {
			return false
		}
	}
	return true
}

func Power(a, b Decimal, hasMod bool, m Decimal, ctx *Context) (Decimal, SignalSet) {
	if hasMod {
		return powerMod(a, b, m)
	}
	if r, s, ok := nanPropagate(a, b, ctx); ok {
		return r, s
	}
	if a.Kind == Inf || b.Kind == Inf {
		return powerInf(a, b, ctx)
	}
	if b.isZero() {
		return newFiniteSmall(false, 1, 0), newSignalSet()
	}
	if a.isZero() {
		if b.Neg {
			neg := false
			if a.Neg && isIntegralValue(b) {
				bi, _ := toBigIntValue(b)
				if bi != nil && new(big.Int).Abs(bi).Bit(0) == 1 {
					neg = true
				}
			}
			return newInf(neg), newSignalSet(SigDivisionByZero)
		}
		neg := false
		if a.Neg && isIntegralValue(b) {
			bi, _ := toBigIntValue(b)
			if bi != nil && new(big.Int).Abs(bi).Bit(0) == 1 {
				neg = true
			}
		}
		return applyContext(newFinite(neg, new(big.Int), 0), ctx)
	}
	if isIntegralValue(b) {
		bi, ok := toBigIntValue(b)
		if ok && bi.IsInt64() {
			n := bi.Int64()
			if n >= -100000 && n <= 100000 {
				return powerInt(a, n, ctx)
			}
		} else if ok {
			cmpOne := cmpFinite(absDec(a), newFiniteSmall(false, 1, 0))
			if b.Neg {
				if cmpOne > 0 {
					return newFinite(a.Neg, new(big.Int), ctx.Etiny()), newSignalSet(SigUnderflow, SigSubnormal, SigInexact, SigRounded)
				}
				if cmpOne < 0 {
					return newInf(a.Neg), newSignalSet(SigOverflow, SigInexact, SigRounded)
				}
				return newFiniteSmall(false, 1, 0), newSignalSet()
			}
			if cmpOne > 0 {
				return newInf(false), newSignalSet(SigOverflow, SigInexact, SigRounded)
			}
			if cmpOne < 0 {
				return newFinite(false, new(big.Int), ctx.Etiny()), newSignalSet(SigUnderflow, SigSubnormal, SigInexact, SigRounded)
			}
			return newFiniteSmall(false, 1, 0), newSignalSet()
		}
	}
	if a.Neg {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	bits := bigFloatPrec(prec + 10)
	af := decimalToBigFloat(a, bits)
	bf := decimalToBigFloat(b, bits)
	mant, exp2 := frexpBig(af, bits)
	lm := lnTaylor(mant, bits)
	l2 := lnHigh(bits)
	kf := new(big.Float).SetPrec(bits).SetInt64(int64(exp2))
	kf.Mul(kf, l2)
	lm.Add(lm, kf)
	lm.Mul(lm, bf)
	trunc := new(big.Int)
	lm.Int(trunc)
	rem := new(big.Float).SetPrec(bits).SetInt(trunc)
	rem.Sub(lm, rem)
	half := new(big.Float).SetPrec(bits).SetFloat64(0.5)
	nhalf := new(big.Float).SetPrec(bits).SetFloat64(-0.5)
	n := new(big.Int).Set(trunc)
	if rem.Cmp(half) >= 0 {
		n.Add(n, big.NewInt(1))
		rem.Sub(rem, new(big.Float).SetPrec(bits).SetInt64(1))
	} else if rem.Cmp(nhalf) < 0 {
		n.Sub(n, big.NewInt(1))
		rem.Add(rem, new(big.Float).SetPrec(bits).SetInt64(1))
	}
	ef := expTaylor(rem, bits)
	e := expTaylor(new(big.Float).SetPrec(bits).SetInt64(1), bits)
	en := powBigFloat(e, n, bits)
	en.Mul(en, ef)
	return bigFloatToDecimal(en, ctx), newSignalSet(SigInexact, SigRounded)
}

func absDec(d Decimal) Decimal {
	o := d.Copy()
	o.Neg = false
	return o
}

func powerInt(a Decimal, n int64, ctx *Context) (Decimal, SignalSet) {
	if n == 0 {
		return newFiniteSmall(false, 1, 0), newSignalSet()
	}
	negExp := n < 0
	var m = n
	if negExp {
		m = -m
	}
	ca := a.CoeffBig()
	ea := a.Exp
	pow := new(big.Int).Exp(ca, big.NewInt(m), nil)
	exp := ea * m
	neg := a.Neg && (m%2 == 1)
	r := newFinite(neg, pow, exp)
	rr, sigs := applyContext(r, ctx)
	if negExp {
		one := newFiniteSmall(false, 1, 0)
		return Div(one, rr, ctx)
	}
	return rr, sigs
}

func powerInf(a, b Decimal, ctx *Context) (Decimal, SignalSet) {
	if a.Kind == Inf && b.Kind == Inf {
		if a.Neg {
			if b.Neg {
				return newFiniteSmall(false, 0, 0), newSignalSet()
			}
			return newInf(false), newSignalSet()
		}
		if b.Neg {
			return newFiniteSmall(false, 0, 0), newSignalSet()
		}
		return newInf(false), newSignalSet()
	}
	if a.Kind == Inf {
		if b.isZero() {
			return newFiniteSmall(false, 1, 0), newSignalSet()
		}
		if b.Neg {
			return newFiniteSmall(false, 0, 0), newSignalSet()
		}
		if a.Neg && isIntegralValue(b) {
			bi, _ := toBigIntValue(b)
			if bi != nil && new(big.Int).Abs(bi).Bit(0) == 1 {
				return newInf(true), newSignalSet()
			}
		}
		return newInf(false), newSignalSet()
	}
	if b.Neg {
		cmpOne := cmpFinite(absDec(a), newFiniteSmall(false, 1, 0))
		if cmpOne == 0 {
			return newFiniteSmall(false, 1, 0), newSignalSet()
		}
		if cmpOne > 0 {
			return newFiniteSmall(false, 0, 0), newSignalSet()
		}
		return newInf(false), newSignalSet()
	}
	cmpOne := cmpFinite(absDec(a), newFiniteSmall(false, 1, 0))
	if cmpOne == 0 {
		return newFiniteSmall(false, 1, 0), newSignalSet()
	}
	if cmpOne > 0 {
		return newInf(false), newSignalSet()
	}
	return newFiniteSmall(false, 0, 0), newSignalSet()
}

func powerMod(a, b, m Decimal) (Decimal, SignalSet) {
	ai, ok1 := toBigIntValue(a)
	bi, ok2 := toBigIntValue(b)
	mi, ok3 := toBigIntValue(m)
	if !ok1 || !ok2 || !ok3 {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	if mi.Sign() == 0 {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	if bi.Sign() < 0 {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	r := new(big.Int).Exp(ai, bi, mi)
	neg := r.Sign() < 0
	if neg {
		r.Neg(r)
	}
	return newFinite(neg, r, 0), newSignalSet()
}
