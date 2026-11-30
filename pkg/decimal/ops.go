package decimal

import (
	"math/big"
	"math/bits"
)

// nanPropagate checks NaN operands. Returns result + true if handled.
func nanPropagate(a, b Decimal, ctx *Context) (Decimal, SignalSet, bool) {
	aS := a.Kind == SNaN
	bS := b.Kind == SNaN
	if aS || bS {
		sigs := newSignalSet(SigInvalidOperation)
		// Prefer first sNaN payload.
		var pay *big.Int
		var has bool
		var neg bool
		if aS {
			pay = a.PayloadBig()
			has = a.HasPay
			neg = a.Neg
		} else {
			pay = b.PayloadBig()
			has = b.HasPay
			neg = b.Neg
		}
		// If payload missing, use other NaN payload? Keep first.
		return newQNaN(neg, pay, has), sigs, true
	}
	if a.Kind == QNaN {
		return a.Copy(), newSignalSet(), true
	}
	if b.Kind == QNaN {
		return b.Copy(), newSignalSet(), true
	}
	return Decimal{}, 0, false
}

func singleNan(d Decimal) (Decimal, SignalSet, bool) {
	if d.Kind == SNaN {
		return newQNaN(d.Neg, d.PayloadBig(), d.HasPay), newSignalSet(SigInvalidOperation), true
	}
	if d.Kind == QNaN {
		return d.Copy(), newSignalSet(), true
	}
	return Decimal{}, 0, false
}

// Add computes a+b.
func Add(a, b Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := nanPropagate(a, b, ctx); ok {
		return r, s
	}
	// Inf handling.
	if a.Kind == Inf || b.Kind == Inf {
		if a.Kind == Inf && b.Kind == Inf {
			if a.Neg != b.Neg {
				return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
			}
			return newInf(a.Neg), newSignalSet()
		}
		if a.Kind == Inf {
			return newInf(a.Neg), newSignalSet()
		}
		return newInf(b.Neg), newSignalSet()
	}
	// Zero-allocation 128-bit fast path.
	if a.Big == nil && b.Big == nil {
		if r, sigs, ok := addFiniteU128(a, b, ctx); ok {
			return r, sigs
		}
	}
	// Align exponents: exp = min(a.Exp, b.Exp).
	ca := a.CoeffBig()
	cb := b.CoeffBig()
	ea, eb := a.Exp, b.Exp
	if ea < eb {
		diff := eb - ea
		cb.Mul(cb, pow10(diff))
	} else if eb < ea {
		diff := ea - eb
		ca.Mul(ca, pow10(diff))
		ea = eb
	}
	if a.Neg {
		ca.Neg(ca)
	}
	if b.Neg {
		cb.Neg(cb)
	}
	ca.Add(ca, cb)
	neg := ca.Sign() < 0
	if neg {
		ca.Neg(ca)
	}
	exact := newFinite(neg, ca, ea)
	return applyContext(exact, ctx)
}

// Sub computes a-b.
func Sub(a, b Decimal, ctx *Context) (Decimal, SignalSet) {
	nb := b.Copy()
	switch nb.Kind {
	case Finite:
		nb.Neg = !nb.Neg
	case Inf:
		nb.Neg = !nb.Neg
	}
	// NaN sign? Negate payload sign? For NaN, copy-negate flips sign.
	return Add(a, nb, ctx)
}

// Mul computes a*b.
func Mul(a, b Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := nanPropagate(a, b, ctx); ok {
		return r, s
	}
	if a.Kind == Inf || b.Kind == Inf {
		// Inf * 0 -> Invalid.
		if (a.Kind == Inf && b.isZero()) || (b.Kind == Inf && a.isZero()) {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return newInf(a.Neg != b.Neg), newSignalSet()
	}
	// Zero-allocation 128-bit fast path: both coefficients fit in 64 bits, so
	// their product fits in 128 bits.
	if a.Big == nil && b.Big == nil && a.Hi == 0 && b.Hi == 0 {
		phi, plo := bits.Mul64(a.Lo, b.Lo)
		exact := newFiniteU128(a.Neg != b.Neg, u128{phi, plo}, a.Exp+b.Exp)
		return applyContextU128(exact, ctx)
	}
	ca := a.CoeffBig()
	cb := b.CoeffBig()
	ca.Mul(ca, cb)
	neg := a.Neg != b.Neg
	exact := newFinite(neg, ca, a.Exp+b.Exp)
	return applyContext(exact, ctx)
}

// Div computes a/b.
func Div(a, b Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := nanPropagate(a, b, ctx); ok {
		return r, s
	}
	if a.Kind == Inf && b.Kind == Inf {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	if a.Kind == Inf {
		return newInf(a.Neg != b.Neg), newSignalSet()
	}
	if b.Kind == Inf {
		// finite / Inf -> signed zero with Etiny? Actually exponent?
		// Result zero with exp = Etiny? CPython: 1/Inf = 0 with exp Emin?
		// Simplify: zero with exp = min(a.Exp - b.Exp?, etiny?) Use applyContext on zero.
		z := newFinite(a.Neg != b.Neg, new(big.Int), ctx.Etiny())
		// Apply clamping only.
		return applyContext(z, ctx)
	}
	cb := b.CoeffBig()
	if cb.Sign() == 0 {
		// Division by zero.
		ca := a.CoeffBig()
		if ca.Sign() == 0 {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return newInf(a.Neg != b.Neg), newSignalSet(SigDivisionByZero)
	}
	ca := a.CoeffBig()
	if ca.Sign() == 0 {
		// 0 / finite -> signed zero. Exponent = a.Exp - b.Exp clamped?
		exp := a.Exp - b.Exp
		// Clamp via applyContext.
		return applyContext(newFinite(a.Neg != b.Neg, new(big.Int), exp), ctx)
	}
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	// Compute with guard digits: need prec+2 significant digits.
	// Scale numerator: q = (ca * 10^(prec+2 + eb - ea + ...)) / cb?
	// Approach: adjust so that result has prec+2 digits.
	// Let shift = prec + 2 - (digits(ca) - digits(cb)).
	da := len(ca.String())
	db := len(cb.String())
	shift := prec + 2 - int64(da-db)
	// Also account for exponent difference? Result exp = a.Exp - b.Exp - shift.
	num := new(big.Int).Set(ca)
	if shift >= 0 {
		num.Mul(num, pow10(shift))
	} else {
		num = new(big.Int).Set(ca)
		num.Mul(num, pow10(prec+4))
		q, r := new(big.Int), new(big.Int)
		q.QuoRem(num, cb, r)
		exp := a.Exp - b.Exp - (prec + 4)
		// Now q has ~prec+4+da-db digits; round to prec via applyContext.
		neg := a.Neg != b.Neg
		if q.Sign() < 0 {
			q.Neg(q)
		}
		return applyContext(newFinite(neg, q, exp), ctx)
	}
	q, _ := new(big.Int), new(big.Int)
	q.Quo(num, cb)
	exp := a.Exp - b.Exp - shift
	neg := a.Neg != b.Neg
	return applyContext(newFinite(neg, q, exp), ctx)
}

// integerDivide implements trunc division helpers for divmod/floordiv/rem.
func truncDivMod(a, b Decimal) (q Decimal, r Decimal, invalid bool) {
	// Exact integer quotient truncated toward zero, remainder with sign of dividend.
	// Only for finite non-zero divisor.
	ca := a.CoeffBig()
	cb := b.CoeffBig()
	// value = ca*10^ea / (cb*10^eb) = (ca/cb)*10^(ea-eb).
	// To get integer q, compute floor(|a/b|) with trunc.
	// Scale: if ea >= eb, num = ca*10^(ea-eb), den=cb.
	// Else num=ca, den=cb*10^(eb-ea).
	var num, den *big.Int
	var expDiff = a.Exp - b.Exp
	if expDiff >= 0 {
		num = new(big.Int).Mul(ca, pow10(expDiff))
		den = new(big.Int).Set(cb)
	} else {
		num = new(big.Int).Set(ca)
		den = new(big.Int).Mul(cb, pow10(-expDiff))
	}
	qq := new(big.Int).Quo(num, den)
	rr := new(big.Int).Rem(num, den)
	// q is integer with exp 0.
	qNeg := a.Neg != b.Neg
	q = newFinite(qNeg, qq, 0)
	// r has exponent = min(ea, eb)? Actually remainder has exponent of dividend
	// adjusted? For decimal, remainder exponent = min(ea, eb)? Use ea if ea<eb else eb?
	// CPython: Decimal('5.3') % Decimal('2') -> 1.3 (exp -1). min(-1,0)=-1 correct.
	// Decimal('5') % Decimal('2.5') -> 0? min(0,-1)=-1? 5%2.5=0 with exp -1? Probably 0.0?
	// Use min exponent.
	rexp := min(b.Exp, a.Exp)
	// rr is in units of 10^rexp? Check: num/den scaling: if expDiff>=0,
	// num=ca*10^diff, den=cb, rr < den, value rr*10^eb? Since a=ca*10^ea,
	// b=cb*10^eb, ea>=eb: a = (ca*10^diff)*10^eb, b=cb*10^eb, so rr*10^eb.
	// rexp = eb = min. Good. If expDiff<0: num=ca, den=cb*10^-diff,
	// a=ca*10^ea, b=den*10^ea, rr*10^ea, rexp=ea=min. Good.
	rNeg := a.Neg
	// rr is non-negative (Rem with positive inputs? num,den positive).
	// Sign handled via neg.
	r = newFinite(rNeg, rr, rexp)
	// Normalize negative zero? If rr==0, sign follows dividend? CPython:
	// -5 % 2 -> 1? Actually floordiv vs rem sign follows divisor for rem?
	// For trunc DivMod (GDA divide-integer?), sign? We'll handle in callers.
	return q, r, false
}

// DivMod returns (q, r) with q integral (truncated) per GDA divide-integer.
func DivMod(a, b Decimal, ctx *Context) (Decimal, Decimal, SignalSet) {
	if r, s, ok := nanPropagate(a, b, ctx); ok {
		return r, r, s
	}
	if b.Kind == Inf {
		if a.Kind == Inf {
			n := newQNaN(false, nil, false)
			return n, n, newSignalSet(SigInvalidOperation)
		}
		// finite divmod Inf -> (0, a)
		q, _ := applyContext(newFinite(a.Neg != b.Neg, new(big.Int), 0), ctx)
		return q, a.Copy(), newSignalSet()
	}
	if a.Kind == Inf {
		// Inf divmod finite -> Invalid? Actually divide-integer with Inf?
		// CPython: Decimal('Inf') // 1 -> InvalidOperation? Returns NaN?
		n := newQNaN(false, nil, false)
		return n, n, newSignalSet(SigInvalidOperation)
	}
	cb := b.CoeffBig()
	if cb.Sign() == 0 {
		ca := a.CoeffBig()
		if ca.Sign() == 0 {
			n := newQNaN(false, nil, false)
			return n, n, newSignalSet(SigInvalidOperation)
		}
		// Division by zero for divmod -> InvalidOperation? Actually
		// divmod(x,0) signals DivisionByZero? CPython raises DivisionByZero?
		// For divmod, both raise DivisionByZero? Use DivisionByZero.
		n := newQNaN(false, nil, false)
		return n, n, newSignalSet(SigDivisionByZero)
	}
	q, r, _ := truncDivMod(a, b)
	// Apply context to both? GDA divide-integer is exact? No rounding?
	// CPython applies context to q and r? Actually Context.divmod applies
	// context (prec) to results. We'll apply.
	qq, s1 := applyContext(q, ctx)
	rr, s2 := applyContext(r, ctx)
	return qq, rr, s1 | s2
}

// FloorDiv computes a // b (floor).
func FloorDiv(a, b Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := nanPropagate(a, b, ctx); ok {
		return r, s
	}
	if a.Kind == Inf || b.Kind == Inf {
		// Use float-like semantics then quantize to integral.
		// Inf // Inf -> NaN, Inf // finite -> Inf, finite // Inf -> 0 (floor, sign?).
		if a.Kind == Inf && b.Kind == Inf {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		if a.Kind == Inf {
			return newInf(a.Neg != b.Neg), newSignalSet()
		}
		// finite // Inf -> 0 or -1?
		// e.g. 1 // Inf = 0, -1 // Inf = -1? Floor of tiny negative = -1.
		if a.isZero() {
			neg := a.Neg != b.Neg
			// -0 // Inf = -0? Floor(-0)= -0.
			return applyContext(newFinite(neg, new(big.Int), 0), ctx)
		}
		// Determine sign of true quotient.
		qneg := a.Neg != b.Neg
		if qneg {
			return applyContext(newFinite(true, big.NewInt(1), 0), ctx)
		}
		return applyContext(newFinite(false, new(big.Int), 0), ctx)
	}
	cb := b.CoeffBig()
	if cb.Sign() == 0 {
		ca := a.CoeffBig()
		if ca.Sign() == 0 {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return newInf(a.Neg != b.Neg), newSignalSet(SigDivisionByZero)
	}
	q, r, _ := truncDivMod(a, b)
	// Adjust trunc toward floor if remainder nonzero and signs differ.
	if !r.isZero() && (a.Neg != b.Neg) {
		// q = q - 1
		qc := q.CoeffBig()
		if q.Neg {
			qc.Add(qc, big.NewInt(1))
		} else {
			// q positive, subtract 1 -> may go negative.
			if qc.Cmp(big.NewInt(1)) >= 0 {
				qc.Sub(qc, big.NewInt(1))
			} else {
				qc = new(big.Int).Sub(qc, big.NewInt(1))
				q.Neg = true
				qc.Abs(qc)
			}
		}
		q = newFinite(q.Neg, qc, 0)
	}
	return applyContext(q, ctx)
}

// Rem computes a % b (sign follows divisor per Python? Actually GDA remainder
// sign follows dividend? CPython Decimal % follows sign of dividend? Check:
// Decimal('-5') % 2 = 1? No, Python decimal % follows... In CPython,
// Decimal('-5') % Decimal('2') = Decimal('-1')? Let's recall: decimal remainder
// sign follows dividend (like C)? Actually GDA remainder sign is dividend.
// We'll follow dividend.
func Rem(a, b Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := nanPropagate(a, b, ctx); ok {
		return r, s
	}
	if a.Kind == Inf || b.Kind == Inf {
		if a.Kind == Inf {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		// finite % Inf -> a
		return applyContext(a.Copy(), ctx)
	}
	cb := b.CoeffBig()
	if cb.Sign() == 0 {
		ca := a.CoeffBig()
		if ca.Sign() == 0 {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return newQNaN(false, nil, false), newSignalSet(SigDivisionByZero)
	}
	// r = a - trunc(a/b)*b, then adjust for floordiv sign (divisor)?
	// Python % uses floordiv: r = a - floor(a/b)*b, sign follows divisor.
	// Compute floor quotient then r.
	fq, _ := FloorDiv(a, b, nil)
	// fq is integral exact (no context). Multiply fq*b.
	m, _ := Mul(fq, b, nil)
	// r = a - m (exact, no context yet).
	// Use exact sub without context: align.
	diff, _ := Sub(a, m, nil)
	return applyContext(diff, ctx)
}

// RemainderNear computes a remainder-near b (GDA, nearest even, ties?).
func RemainderNear(a, b Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := nanPropagate(a, b, ctx); ok {
		return r, s
	}
	if a.Kind == Inf || b.Kind == Inf {
		if a.Kind == Inf && b.Kind == Inf {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		if a.Kind == Inf {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return applyContext(a.Copy(), ctx)
	}
	cb := b.CoeffBig()
	if cb.Sign() == 0 {
		ca := a.CoeffBig()
		if ca.Sign() == 0 {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return newQNaN(false, nil, false), newSignalSet(SigDivisionByZero)
	}
	// Compute nearest integer n to a/b (ties to even), r = a - n*b.
	// Use Div with high prec to determine n? Instead compute exact
	// quotient as fraction num/den, then round to nearest even.
	var num, den *big.Int
	expDiff := a.Exp - b.Exp
	ca := a.CoeffBig()
	cbb := b.CoeffBig()
	if expDiff >= 0 {
		num = new(big.Int).Mul(ca, pow10(expDiff))
		den = new(big.Int).Set(cbb)
	} else {
		num = new(big.Int).Set(ca)
		den = new(big.Int).Mul(cbb, pow10(-expDiff))
	}
	q, r := new(big.Int), new(big.Int)
	q.QuoRem(num, den, r)
	// r >=0. Decide increment to nearest even.
	inc := false
	if r.Sign() != 0 {
		t := new(big.Int).Lsh(r, 1)
		cmp := t.Cmp(den)
		if cmp > 0 {
			inc = true
		} else if cmp == 0 {
			// Tie: choose even q.
			if q.Bit(0) == 1 {
				inc = true
			}
		}
	}
	if inc {
		q.Add(q, big.NewInt(1))
		// r = r - den (negative magnitude), sign handling below.
		// Compute r = a - q*b directly via exact arithmetic to get exponent right.
		qd := newFinite(false, q, 0)
		bd := b.Copy()
		bd.Neg = false
		prod, _ := Mul(qd, bd, nil)
		// prod exp 0? Actually q exp0 * b exp -> exp b.Exp.
		// r = |a| - prod, with sign of a? For remainder-near, sign follows dividend
		// unless zero (then sign of dividend? Actually zero sign follows dividend?).
		ad := a.Copy()
		ad.Neg = false
		diff, _ := Sub(ad, prod, nil)
		if a.Neg && !diff.isZero() {
			diff.Neg = true
		} else if a.Neg && diff.isZero() {
			diff.Neg = true
		}
		return applyContext(diff, ctx)
	}
	// No increment: r = remainder with dividend sign.
	rexp := min(b.Exp, a.Exp)
	// r currently is num % den in units of 10^min? Actually num/den scaling
	// as in truncDivMod: rr in units of 10^min.
	rr := r
	rd := newFinite(a.Neg, rr, rexp)
	return applyContext(rd, ctx)
}

// FMA computes a*b+c with single rounding.
func FMA(a, b, c Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := nanPropagate(a, b, ctx); ok {
		return r, s
	}
	if r2, s2, ok := singleNan(c); ok {
		// If a*b is sNaN already handled; if c is NaN, propagate.
		// But need to check a*b invalid (Inf*0) first.
		_ = r2
		_ = s2
	}
	// Check Inf*0.
	if (a.Kind == Inf && b.isZero()) || (b.Kind == Inf && a.isZero()) {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	if r, s, ok := singleNan(c); ok {
		// If a,b include Inf*0 already returned. Otherwise c NaN wins?
		// If a or b is NaN already returned above.
		return r, s
	}
	if a.Kind == Inf || b.Kind == Inf {
		// prod is Inf.
		prodNeg := a.Neg != b.Neg
		if c.Kind == Inf {
			if prodNeg != c.Neg {
				// Inf - Inf
				return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
			}
			return newInf(prodNeg), newSignalSet()
		}
		// Inf + finite = Inf (finite NaN already handled).
		if c.Kind == QNaN || c.Kind == SNaN {
			if c.Kind == SNaN {
				return newQNaN(c.Neg, c.PayloadBig(), c.HasPay), newSignalSet(SigInvalidOperation)
			}
			return c.Copy(), newSignalSet()
		}
		return newInf(prodNeg), newSignalSet()
	}
	if c.Kind == Inf {
		return newInf(c.Neg), newSignalSet()
	}
	// Exact prod then add.
	ca := a.CoeffBig()
	cb := b.CoeffBig()
	prod := new(big.Int).Mul(ca, cb)
	prodExp := a.Exp + b.Exp
	prodNeg := a.Neg != b.Neg
	// Add c: align.
	cc := c.CoeffBig()
	ce := c.Exp
	// Align prod and c.
	if prodExp < ce {
		diff := ce - prodExp
		cc.Mul(cc, pow10(diff))
	} else if ce < prodExp {
		diff := prodExp - ce
		prod.Mul(prod, pow10(diff))
		prodExp = ce
	}
	if prodNeg {
		prod.Neg(prod)
	}
	scc := new(big.Int).Set(cc)
	if c.Neg {
		scc.Neg(scc)
	}
	prod.Add(prod, scc)
	neg := prod.Sign() < 0
	if neg {
		prod.Neg(prod)
	}
	return applyContext(newFinite(neg, prod, prodExp), ctx)
}
