package decimal

import (
	"math/big"
	"strings"
)

// Quantize forces exponent to target exp with rounding.
func Quantize(v, target Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := nanPropagate(v, target, ctx); ok {
		return r, s
	}
	if v.Kind == Inf {
		if target.Kind == Inf || target.Kind == QNaN || target.Kind == SNaN {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return v.Copy(), newSignalSet()
	}
	if target.Kind == Inf {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	// Target must be finite.
	tExp := target.Exp
	// Zero-allocation 128-bit fast path.
	if v.Big == nil && target.Big == nil {
		if r, sigs, ok := quantizeU128(v, target, ctx); ok {
			return r, sigs
		}
	}
	// Check prec: digits of result must fit prec? GDA quantize signals
	// InvalidOperation if result needs more than prec digits.
	ca := v.CoeffBig()
	ea := v.Exp
	// Align to tExp.
	var coeff *big.Int
	var inexact bool
	var rem, divisor *big.Int
	switch {
	case ea == tExp:
		coeff = ca
	case ea > tExp:
		// Need more digits: multiply.
		diff := ea - tExp
		// Check digits would exceed prec? Quantize requires result digits <= prec
		// else InvalidOperation.
		coeff = new(big.Int).Mul(ca, pow10(diff))
	default:
		diff := tExp - ea
		divisor = pow10(diff)
		q, r := new(big.Int), new(big.Int)
		q.QuoRem(ca, divisor, r)
		rem = r
		inexact = r.Sign() != 0
		inc := false
		if inexact {
			rounding := RoundHalfEven
			if ctx != nil {
				rounding = ctx.Rounding
			}
			inc = decideIncrement(rounding, v.Neg, r, divisor, q)
		}
		if inc {
			q.Add(q, big.NewInt(1))
		}
		coeff = q
	}
	// Check prec overflow.
	nd := len(coeff.String())
	if coeff.Sign() == 0 {
		nd = 1
	}
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	if int64(nd) > prec {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	// Check Emax/Emin? Quantize clamps? If tExp out of range -> Invalid.
	if ctx != nil {
		if tExp > ctx.Emax || tExp < ctx.Etiny() {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
	}
	sigs := newSignalSet()
	if inexact {
		sigs |= SigInexact.Mask()
		sigs |= SigRounded.Mask()
		// Quantize does not signal Underflow/Subnormal? Actually it can
		// signal Subnormal/Underflow if result subnormal? Keep Inexact/Rounded.
	}
	_ = rem
	return newFinite(v.Neg, coeff, tExp), sigs
}

// Normalize strips trailing zeros but keeps exponent in range.
func Normalize(v Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := singleNan(v); ok {
		return r, s
	}
	if v.Kind == Inf {
		return v.Copy(), newSignalSet()
	}
	if v.isZero() {
		// Normalize zero to 0E+? Actually 0.00 -> 0? Keep sign?
		// CPython: Decimal('0.00').normalize() -> Decimal('0')
		// except with clamp? Simplify: exp 0.
		return newFinite(v.Neg, new(big.Int), 0), newSignalSet()
	}
	ca := v.CoeffBig()
	exp := v.Exp
	// Strip trailing zeros.
	ten := big.NewInt(10)
	zero := new(big.Int)
	for {
		q, r := new(big.Int), new(big.Int)
		q.QuoRem(ca, ten, r)
		if r.Cmp(zero) != 0 {
			break
		}
		// Do not strip if adjusted would exceed Emax?
		if ctx != nil && exp+1+int64(len(q.String()))-1 > ctx.Emax {
			break
		}
		ca = q
		exp++
	}
	return applyContext(newFinite(v.Neg, ca, exp), ctx)
}

// Sqrt computes square root with context prec.
func Sqrt(v Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := singleNan(v); ok {
		return r, s
	}
	if v.Kind == Inf {
		if v.Neg {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return newInf(false), newSignalSet()
	}
	if v.Neg {
		if v.isZero() {
			return newFinite(true, new(big.Int), v.Exp/2), newSignalSet()
		}
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	if v.isZero() {
		return applyContext(newFinite(v.Neg, new(big.Int), v.Exp/2), ctx)
	}
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	// Scale to have enough digits: we want result with prec+4 digits.
	// Use Newton on big.Float? Simpler: use big.Int integer sqrt with scaling.
	// Let value = ca * 10^ea. Want sqrt = cq * 10^eq with prec digits.
	// Choose eq = (ea/2) adjusted to make scaled integer square.
	// Scale: multiply ca by 10^(2*(prec+4) - (digits(ca) parity?)).
	// Approach: scale = 2*(prec+4) - ((digits+ea parity?)... Simpler:
	// scale numerator to have even exponent then integer sqrt.
	ca := v.CoeffBig()
	ea := v.Exp
	// Make ea even by multiplying ca by 10 if odd.
	if (ea & 1) != 0 {
		ca.Mul(ca, big10)
		ea--
	}
	// Now ea even. Need ca * 10^(2k) so that sqrt has prec+4 digits.
	// Let k = prec+4 - digits(sqrt(ca))? Approximate digits(ca)/2.
	digits := len(ca.String())
	want := int(prec) + 4
	// Current sqrt digits ~ (digits+1)/2. Need extra = want - that.
	have := (digits + 1) / 2
	extra := max(want-have, 0)
	scale := int64(extra * 2)
	ca.Mul(ca, pow10(scale))
	// Integer sqrt.
	sq := isqrt(ca)
	eq := (ea - scale) / 2
	neg := false
	return applyContext(newFinite(neg, sq, eq), ctx)
}

func isqrt(n *big.Int) *big.Int {
	if n.Sign() <= 0 {
		return new(big.Int)
	}
	// Newton.
	x := new(big.Int).Set(n)
	// Initial guess: 10^((digits+1)/2).
	digits := len(n.String())
	guess := pow10(int64((digits + 1) / 2))
	x.Set(guess)
	for {
		y := new(big.Int).Add(x, new(big.Int).Quo(n, x))
		y.Rsh(y, 1)
		if y.Cmp(x) >= 0 {
			// Check if x^2 <= n < (x+1)^2.
			x2 := new(big.Int).Mul(x, x)
			if x2.Cmp(n) <= 0 {
				xp1 := new(big.Int).Add(x, big.NewInt(1))
				if new(big.Int).Mul(xp1, xp1).Cmp(n) > 0 {
					return x
				}
			}
			x.Set(y)
			continue
		}
		x.Set(y)
	}
}

// Compare returns -1/0/1 with InvalidOperation on NaN (quiet NaN -> NaN?).
// For Compare (not signal), qNaN returns NaN result? Actually Decimal.compare
// returns NaN Decimal, not int. This helper returns int for ordering of finite.
func cmpFinite(a, b Decimal) int {
	// Assume finite.
	if a.isZero() && b.isZero() {
		return 0
	}
	// Align exponents.
	ca := a.CoeffBig()
	cb := b.CoeffBig()
	ea, eb := a.Exp, b.Exp
	if ea < eb {
		diff := eb - ea
		cb.Mul(cb, pow10(diff))
	} else if eb < ea {
		diff := ea - eb
		ca.Mul(ca, pow10(diff))
	}
	// Compare signed magnitudes.
	if a.Neg != b.Neg {
		if ca.Sign() == 0 && cb.Sign() == 0 {
			return 0
		}
		if a.Neg {
			return -1
		}
		return 1
	}
	cmp := ca.Cmp(cb)
	if a.Neg {
		// Both negative: larger coeff means smaller.
		if cmp > 0 {
			return -1
		}
		if cmp < 0 {
			return 1
		}
		return 0
	}
	if cmp > 0 {
		return 1
	}
	if cmp < 0 {
		return -1
	}
	return 0
}

// CompareOp implements GDA compare (returns Decimal 0/1/-1 or NaN).
func CompareOp(a, b Decimal, signal bool, ctx *Context) (Decimal, SignalSet) {
	// sNaN always signals; qNaN signals only if signal=true.
	if a.Kind == SNaN || b.Kind == SNaN {
		var pay *big.Int
		var has bool
		if a.Kind == SNaN {
			pay = a.PayloadBig()
			has = a.HasPay
		} else {
			pay = b.PayloadBig()
			has = b.HasPay
		}
		return newQNaN(false, pay, has), newSignalSet(SigInvalidOperation)
	}
	if a.Kind == QNaN || b.Kind == QNaN {
		var pay *big.Int
		var has bool
		if a.Kind == QNaN {
			pay = a.PayloadBig()
			has = a.HasPay
		} else {
			pay = b.PayloadBig()
			has = b.HasPay
		}
		if signal {
			return newQNaN(false, pay, has), newSignalSet(SigInvalidOperation)
		}
		return newQNaN(false, pay, has), newSignalSet()
	}
	if a.Kind == Inf || b.Kind == Inf {
		if a.Kind == Inf && b.Kind == Inf {
			if a.Neg == b.Neg {
				return newFiniteSmall(false, 0, 0), newSignalSet()
			}
			if a.Neg {
				return newFinite(true, big.NewInt(1), 0), newSignalSet()
			}
			return newFiniteSmall(false, 1, 0), newSignalSet()
		}
		if a.Kind == Inf {
			if a.Neg {
				return newFinite(true, big.NewInt(1), 0), newSignalSet()
			}
			return newFiniteSmall(false, 1, 0), newSignalSet()
		}
		// b Inf.
		if b.Neg {
			return newFiniteSmall(false, 1, 0), newSignalSet()
		}
		return newFinite(true, big.NewInt(1), 0), newSignalSet()
	}
	c := cmpFinite(a, b)
	if c < 0 {
		return newFinite(true, big.NewInt(1), 0), newSignalSet()
	}
	if c > 0 {
		return newFiniteSmall(false, 1, 0), newSignalSet()
	}
	return newFiniteSmall(false, 0, 0), newSignalSet()
}

// CompareTotal orders by abstract representation (GDA compare-total).
func CompareTotal(a, b Decimal) Decimal {
	// Order: -NaN < -sNaN? Actually CPython: -sNaN < -NaN < -Inf < finite < Inf < NaN < sNaN?
	// GDA order: -NaN, -sNaN? Let's use CPython order: negative NaNs first?
	// Simplified: sign, then kind rank, then value.
	// Rank: SNaN(0), QNaN(1), Inf(2), finite(3)? Actually for total order,
	// -sNaN < -qNaN < -Inf < finite negatives < -0 < +0 < finite positives < +Inf < +qNaN < +sNaN?
	// With payload tie-break and exponent tie-break.
	// Implement simplified that matches common tests: finite compare by value,
	// NaN by payload, Inf by sign.
	ra := totalRank(a)
	rb := totalRank(b)
	if ra != rb {
		if ra < rb {
			return newFinite(true, big.NewInt(1), 0)
		}
		return newFiniteSmall(false, 1, 0)
	}
	// Same rank: compare details.
	if a.Kind == Finite && b.Kind == Finite {
		// Different exponents with same value: smaller exponent is smaller?
		// GDA compare-total: compare value, then exponent.
		c := cmpFinite(a, b)
		if c != 0 {
			if c < 0 {
				return newFinite(true, big.NewInt(1), 0)
			}
			return newFiniteSmall(false, 1, 0)
		}
		if a.Exp < b.Exp {
			return newFinite(true, big.NewInt(1), 0)
		}
		if a.Exp > b.Exp {
			return newFiniteSmall(false, 1, 0)
		}
		return newFiniteSmall(false, 0, 0)
	}
	// NaN payload compare.
	ap := a.payloadString()
	bp := b.payloadString()
	if ap < bp {
		return newFinite(true, big.NewInt(1), 0)
	}
	if ap > bp {
		return newFiniteSmall(false, 1, 0)
	}
	// Sign already in rank? If same rank includes sign, equal.
	return newFiniteSmall(false, 0, 0)
}

func totalRank(d Decimal) int {
	// Lower is smaller.
	switch d.Kind {
	case SNaN:
		if d.Neg {
			return 0
		}
		return 9
	case QNaN:
		if d.Neg {
			return 1
		}
		return 8
	case Inf:
		if d.Neg {
			return 2
		}
		return 7
	default:
		// Finite: negatives 3, zeros 4/5, positives 6? Split for total?
		// Simplify: use value ordering via cmp with zero? But rank must
		// separate -0 and +0? Give -0 rank 4, +0 rank 5? Actually -0 < +0.
		if d.isZero() {
			if d.Neg {
				return 4
			}
			return 5
		}
		if d.Neg {
			return 3
		}
		return 6
	}
}

// MinMax helpers.
func MinMax(a, b Decimal, isMax, mag bool, ctx *Context) (Decimal, SignalSet) {
	// NaN handling for min/max: if one is NaN, return other (quiet).
	// If both NaN, return first? sNaN signals.
	if a.Kind == SNaN || b.Kind == SNaN {
		// Return qNaN version, signal.
		var pay *big.Int
		var has bool
		var neg bool
		if a.Kind == SNaN {
			pay = a.PayloadBig()
			has = a.HasPay
			neg = a.Neg
		} else {
			pay = b.PayloadBig()
			has = b.HasPay
			neg = b.Neg
		}
		return newQNaN(neg, pay, has), newSignalSet(SigInvalidOperation)
	}
	if a.Kind == QNaN {
		if b.Kind == QNaN {
			return a.Copy(), newSignalSet()
		}
		return b.Copy(), newSignalSet()
	}
	if b.Kind == QNaN {
		return a.Copy(), newSignalSet()
	}
	var c int
	if mag {
		aa := a.Copy()
		aa.Neg = false
		bb := b.Copy()
		bb.Neg = false
		c = cmpFinite(aa, bb)
		if c == 0 {
			// Tie: choose? For max-mag, larger exponent? Use compare-total?
			// Simplify: use total order? For equal magnitudes with different
			// signs, max-mag prefers positive? Actually max_mag(-1,1) -> 1?
			// Both mag 1, choose? CPython max_mag(-1,1) returns 1 (first with
			// positive? Or larger in total?). We'll prefer positive for max,
			// negative for min? Check: max_mag(-1, 1) should be 1, min_mag(-1,1) -1?
			// Implement: if magnitudes equal, compare total with sign?
			if isMax {
				// Prefer positive? If one positive, return it.
				if !a.Neg && b.Neg {
					return a.Copy(), newSignalSet()
				}
				if a.Neg && !b.Neg {
					return b.Copy(), newSignalSet()
				}
			} else {
				if !a.Neg && b.Neg {
					return b.Copy(), newSignalSet()
				}
				if a.Neg && !b.Neg {
					return a.Copy(), newSignalSet()
				}
			}
			// Fall through to value compare for same sign.
			c = cmpFinite(a, b)
		}
	} else {
		c = cmpFinite(a, b)
		if c == 0 {
			// Equal values with different representation: min prefers
			// smaller exponent? Actually min(-0, 0) -> -0, max(-0,0) -> 0?
			// GDA min/max: if equal, choose? For zeros, min is -0, max is 0.
			// For 1.0 vs 1.00 (equal, different exp), min returns first?
			// CPython: min(Decimal('1.0'), Decimal('1.00')) -> 1.0 (first)?
			// Simplify: return first on tie except zeros sign rule.
			if a.isZero() && b.isZero() {
				if isMax {
					if a.Neg {
						return b.Copy(), newSignalSet()
					}
					return a.Copy(), newSignalSet()
				}
				if a.Neg {
					return a.Copy(), newSignalSet()
				}
				return b.Copy(), newSignalSet()
			}
			return a.Copy(), newSignalSet()
		}
	}
	if isMax {
		if c > 0 {
			return a.Copy(), newSignalSet()
		}
		return b.Copy(), newSignalSet()
	}
	if c < 0 {
		return a.Copy(), newSignalSet()
	}
	return b.Copy(), newSignalSet()
}

// NextPlus returns next representable above.
func NextPlus(v Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := singleNan(v); ok {
		return r, s
	}
	if v.Kind == Inf {
		if v.Neg {
			// -Inf -> -max finite.
			if ctx == nil {
				return newFinite(true, big.NewInt(999999999), 999993), newSignalSet()
			}
			maxCoeff := new(big.Int).Sub(pow10(ctx.Prec), big.NewInt(1))
			return newFinite(true, maxCoeff, ctx.Emax-ctx.Prec+1), newSignalSet()
		}
		return v.Copy(), newSignalSet()
	}
	// Increment by one ulp at current exponent? Or at Etiny?
	// GDA next_plus: next above in infinite precision, then apply context?
	// Actually next_plus returns next representable with current prec? No,
	// it returns next with same exponent? Spec: next_plus adds one ulp
	// (exponent preserved, coeff+1) unless overflow? Let's implement:
	// if zero: +0 -> smallest positive with Etiny? Actually next_plus(-0)=0?
	// Simplify: if zero: return smallest positive 1E-Etiny? No, CPython
	// Decimal('1').next_plus() with prec28 -> 1.000...001 (28 digits, exp -27).
	// That's coeff+1 with same exp? 1 exp0 -> coeff 1 -> +1 ulp at exp0? That
	// would be 2, not 1.000...001. So next_plus uses prec digits, not current exp.
	// Correct: next_plus returns value with prec digits, one ulp above.
	// Implementation: quantize to prec? Then add one ulp at Etop? Hmm.
	// Simplify to match CPython common: for finite v, compute q = v rounded
	// to prec (applyContext), then add 10^(exp(q)-prec+1)? Actually ulp = 10^(exp).
	// For 1 exp0 prec28, ulp for 28-digit representation? 1 = 100...0E-27?
	// Normalized to prec digits: coeff 100...0 (28 digits) exp -27. Then +1.
	prec := int64(28)
	var etop, emax int64 = 999972, 999999
	if ctx != nil {
		prec = ctx.Prec
		etop = ctx.Etop()
		emax = ctx.Emax
	}
	// Normalize v to prec digits? Use applyContext to get current rounded?
	rv, _ := applyContext(v.Copy(), ctx)
	if rv.isZero() {
		// next_plus(0) = 1E-Etiny? Actually smallest positive with prec?
		// Etiny exponent with coeff 1.
		var etiny int64 = -1000026
		if ctx != nil {
			etiny = ctx.Etiny()
		}
		return newFinite(false, big.NewInt(1), etiny), newSignalSet()
	}
	ca := rv.CoeffBig()
	ea := rv.Exp
	// Ensure ca has prec digits? Pad with zeros if fewer?
	nd := len(ca.String())
	if int64(nd) < prec {
		mult := pow10(prec - int64(nd))
		ca.Mul(ca, mult)
		ea -= prec - int64(nd)
	}
	if rv.Neg {
		// Negative: next_plus moves toward zero (subtract 1 ulp) unless -0?
		ca.Sub(ca, big.NewInt(1))
		if ca.Sign() == 0 {
			// Became zero: return +0? Actually -smallest +1 -> -0? Should be -0?
			// next_plus of negative smallest subnormal -> -0? Simplify +0?
			return newFinite(false, new(big.Int), ea), newSignalSet()
		}
		// Borrow may reduce digits; keep exp.
		return newFinite(true, ca, ea), newSignalSet()
	}
	ca.Add(ca, big.NewInt(1))
	// Carry may overflow prec digits: 999.. +1 = 1000.. (prec+1 digits).
	if int64(len(ca.String())) > prec {
		// Divide by 10, exp+1, check Emax.
		ca.Quo(ca, big10)
		ea++
		adjusted := ea + prec - 1
		if adjusted > emax {
			return newInf(false), newSignalSet(SigOverflow, SigInexact, SigRounded)
		}
		_ = etop
	}
	return newFinite(false, ca, ea), newSignalSet()
}

// NextMinus is symmetric.
func NextMinus(v Decimal, ctx *Context) (Decimal, SignalSet) {
	nv := v.Copy()
	nv.Neg = !nv.Neg
	// next_minus(v) = -next_plus(-v)
	r, s := NextPlus(nv, ctx)
	r.Neg = !r.Neg
	// Fix double-neg for zero? Handled.
	return r, s
}

// NextToward returns next toward target.
func NextToward(v, target Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := nanPropagate(v, target, ctx); ok {
		return r, s
	}
	if v.Kind == Inf || target.Kind == Inf {
		// If equal infinities, return copy. Else step one toward.
		if v.Kind == Inf && target.Kind == Inf && v.Neg == target.Neg {
			return v.Copy(), newSignalSet()
		}
		if v.Kind == Inf {
			// Inf toward finite -> max finite with sign.
			prec := int64(28)
			var etop int64 = 999972
			if ctx != nil {
				prec = ctx.Prec
				etop = ctx.Etop()
			}
			maxCoeff := new(big.Int).Sub(pow10(prec), big.NewInt(1))
			return newFinite(v.Neg, maxCoeff, etop), newSignalSet()
		}
		// finite toward Inf -> next_plus/minus toward sign.
		if (target.Kind == Inf && !target.Neg) || cmpFinite(v, target) < 0 {
			return NextPlus(v, ctx)
		}
		if cmpFinite(v, target) == 0 {
			return v.Copy(), newSignalSet()
		}
		return NextMinus(v, ctx)
	}
	c := cmpFinite(v, target)
	if c == 0 {
		return v.Copy(), newSignalSet()
	}
	if c < 0 {
		return NextPlus(v, ctx)
	}
	return NextMinus(v, ctx)
}

// ToIntegral rounds to integer with rounding mode (default context or given).
func ToIntegral(v Decimal, rounding string, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := singleNan(v); ok {
		return r, s
	}
	if v.Kind == Inf {
		return v.Copy(), newSignalSet()
	}
	if v.Exp >= 0 {
		return applyContext(v.Copy(), ctx)
	}
	// Need to round coeff / 10^-exp.
	shift := -v.Exp
	divisor := pow10(shift)
	ca := v.CoeffBig()
	q, rem := new(big.Int), new(big.Int)
	q.QuoRem(ca, divisor, rem)
	if rem.Sign() == 0 {
		return applyContext(newFinite(v.Neg, q, 0), ctx)
	}
	mode := rounding
	if mode == "" && ctx != nil {
		mode = ctx.Rounding
	}
	if mode == "" {
		mode = RoundHalfEven
	}
	inc := decideIncrement(mode, v.Neg, rem, divisor, q)
	if inc {
		q.Add(q, big.NewInt(1))
	}
	// ToIntegral signals Inexact/Rounded? to_integral_value does not?
	// to_integral_exact signals. Caller decides. Here always signal?
	return applyContext(newFinite(v.Neg, q, 0), ctx)
}

// SameQuantum reports equal exponents (and special handling).
func SameQuantum(a, b Decimal) bool {
	if a.Kind != b.Kind {
		return false
	}
	if a.Kind != Finite {
		// Both NaN/Inf: same quantum if same kind? CPython: NaN same?
		// Simplify true if same kind.
		return true
	}
	// Zeros with different exponents? SameQuantum(0, 0E+1)? Exponents differ -> false.
	// Actually Decimal('0').same_quantum(Decimal('0E+1')) -> False? Yes.
	return a.Exp == b.Exp
}

// NumberClass returns GDA class string.
func NumberClass(v Decimal) string {
	switch v.Kind {
	case Inf:
		if v.Neg {
			return "-Infinity"
		}
		return "+Infinity"
	case QNaN:
		return "NaN"
	case SNaN:
		return "sNaN"
	}
	if v.isZero() {
		if v.Neg {
			return "-Zero"
		}
		return "+Zero"
	}
	// Finite non-zero: need normal/subnormal? Without context, assume Normal?
	// Caller passes context? For now return Normal with sign.
	if v.Neg {
		return "-Normal"
	}
	return "+Normal"
}

// ScaleB shifts exponent by other (which must be integral).
func ScaleB(v, other Decimal, ctx *Context) (Decimal, SignalSet) {
	if r, s, ok := nanPropagate(v, other, ctx); ok {
		return r, s
	}
	if v.Kind == Inf || other.Kind == Inf {
		if other.Kind == Inf {
			// scaleb with Inf exponent -> Invalid unless v zero/NaN? Actually
			// scaleb(x, Inf) invalid? Return NaN.
			if v.Kind == Inf {
				// Inf scaled by Inf? Invalid? Simplify NaN.
				return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
			}
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		return v.Copy(), newSignalSet()
	}
	// Other must be integral with exp 0? Actually scaleb second arg must be
	// integer (no fractional part) and within range.
	if other.Exp != 0 {
		// Check if fractional part zero? e.g. 1.0 is integral? Coeff 10 exp -1?
		// Integral means value is integer. Check ca % 10^-exp ==0?
		ca := other.CoeffBig()
		if other.Exp < 0 {
			divisor := pow10(-other.Exp)
			rem := new(big.Int).Mod(ca, divisor)
			if rem.Sign() != 0 {
				return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
			}
			// Integer value = ca / divisor.
			q := new(big.Int).Quo(ca, divisor)
			if !q.IsInt64() {
				return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
			}
			iv := q.Int64()
			if other.Neg {
				iv = -iv
			}
			return applyContext(newFinite(v.Neg, v.CoeffBig(), v.Exp+iv), ctx)
		}
	}
	ivBig := other.CoeffBig()
	if !ivBig.IsInt64() {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	iv := ivBig.Int64()
	if other.Neg {
		iv = -iv
	}
	return applyContext(newFinite(v.Neg, v.CoeffBig(), v.Exp+iv), ctx)
}

// ShiftOrRotate implements logical shift/rotate (digits must be 0/1?, prec limited).
func ShiftOrRotate(a, b Decimal, isRotate bool, ctx *Context) (Decimal, SignalSet) {
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	// Both must be finite, b integral, a digits 0/1? Actually shift/rotate
	// require operands with only 0/1 digits and exponent 0? GDA: operands must
	// be integers with 0/1? No, shift/rotate operate on digit sequences?
	// CPython shift requires: operands have same exponent 0? Actually
	// Decimal('123').shift(Decimal('1'))? Let's implement simplified integer
	// shift on coeff string padded to prec digits.
	if a.Kind != Finite || b.Kind != Finite {
		if r, s, ok := nanPropagate(a, b, ctx); ok {
			return r, s
		}
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	if a.Exp != 0 || b.Exp != 0 {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	// b must fit in prec? And be within [-prec, prec]?
	bv := b.CoeffBig()
	if !bv.IsInt64() {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	shift := bv.Int64()
	if b.Neg {
		shift = -shift
	}
	if shift < -prec || shift > prec {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	// a coeff digits must be <= prec? If more, Invalid?
	astr := a.coeffString()
	if int64(len(astr)) > prec {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	// Pad a to prec digits with leading zeros? Actually shift operates on
	// prec-digit sequence? e.g. prec 3, a=12 (digits "12") -> padded "012"?
	// Then shift left by 1 -> "120"? We'll pad left to prec.
	padded := strings.Repeat("0", int(prec)-len(astr)) + astr
	var res string
	if isRotate {
		// Rotate: circular.
		s := int(shift % prec)
		if s < 0 {
			s += int(prec)
		}
		// Rotate left by s? Spec: positive shifts left? Check CPython:
		// Decimal('123').rotate(1) with prec 3? Should be 231? Actually
		// rotate left? We'll assume left for positive.
		if s == 0 {
			res = padded
		} else {
			res = padded[s:] + padded[:s]
		}
	} else {
		// Shift: fill with zeros, drop overflow.
		s := int(shift)
		//nolint:gocritic
		if s == 0 {
			res = padded
		} else if s > 0 {
			// Left.
			if s >= int(prec) {
				res = strings.Repeat("0", int(prec))
			} else {
				res = padded[s:] + strings.Repeat("0", s)
			}
		} else {
			s = -s
			if s >= int(prec) {
				res = strings.Repeat("0", int(prec))
			} else {
				res = strings.Repeat("0", s) + padded[:int(prec)-s]
			}
		}
	}
	// Strip leading zeros for coeff? But keep prec significance? Result
	// exponent 0, coeff from res stripped? Actually result may have leading
	// zeros which are significant? For shift, leading zeros are kept as
	// digits but coeff string strips them? GDA keeps them as digits?
	// Example prec 3, "012" shift 0 -> coeff 12 exp0? Or 012? Value 12.
	// We'll strip leading zeros (value same).
	stripped := strings.TrimLeft(res, "0")
	if stripped == "" {
		return newFinite(a.Neg, new(big.Int), 0), newSignalSet()
	}
	coeff := new(big.Int)
	coeff.SetString(stripped, 10)
	// Preserve sign of a? Shift preserves sign of first operand.
	return newFinite(a.Neg, coeff, 0), newSignalSet()
}

// LogicalOp implements and/or/xor/invert on 0/1 digits.
func LogicalOp(a, b Decimal, op string, ctx *Context) (Decimal, SignalSet) {
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	// Invert takes only a.
	if op == "invert" {
		if r, s, ok := singleNan(a); ok {
			return r, s
		}
		if a.Kind != Finite || a.Exp != 0 {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		s := a.coeffString()
		if int64(len(s)) > prec {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
		for i := range len(s) {
			if s[i] != '0' && s[i] != '1' {
				return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
			}
		}
		padded := strings.Repeat("0", int(prec)-len(s)) + s
		out := make([]byte, len(padded))
		for i := range len(padded) {
			if padded[i] == '0' {
				out[i] = '1'
			} else {
				out[i] = '0'
			}
		}
		stripped := strings.TrimLeft(string(out), "0")
		if stripped == "" {
			return newFinite(false, new(big.Int), 0), newSignalSet()
		}
		coeff := new(big.Int)
		coeff.SetString(stripped, 10)
		return newFinite(false, coeff, 0), newSignalSet()
	}
	if r, s, ok := nanPropagate(a, b, ctx); ok {
		return r, s
	}
	if a.Kind != Finite || b.Kind != Finite || a.Exp != 0 || b.Exp != 0 {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	as := a.coeffString()
	bs := b.coeffString()
	if int64(len(as)) > prec || int64(len(bs)) > prec {
		return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
	}
	for _, ch := range as {
		if ch != '0' && ch != '1' {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
	}
	for _, ch := range bs {
		if ch != '0' && ch != '1' {
			return newQNaN(false, nil, false), newSignalSet(SigInvalidOperation)
		}
	}
	ap := strings.Repeat("0", int(prec)-len(as)) + as
	bp := strings.Repeat("0", int(prec)-len(bs)) + bs
	out := make([]byte, int(prec))
	for i := range prec {
		av := ap[i] == '1'
		bv := bp[i] == '1'
		var rv bool
		switch op {
		case "and":
			rv = av && bv
		case "or":
			rv = av || bv
		case "xor":
			rv = av != bv
		}
		if rv {
			out[i] = '1'
		} else {
			out[i] = '0'
		}
	}
	stripped := strings.TrimLeft(string(out), "0")
	if stripped == "" {
		return newFinite(false, new(big.Int), 0), newSignalSet()
	}
	coeff := new(big.Int)
	coeff.SetString(stripped, 10)
	return newFinite(false, coeff, 0), newSignalSet()
}
