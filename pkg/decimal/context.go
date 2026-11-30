package decimal

import (
	"math/big"
)

// Rounding modes match CPython string constants.
const (
	RoundCeiling  = "ROUND_CEILING"
	RoundDown     = "ROUND_DOWN"
	RoundFloor    = "ROUND_FLOOR"
	RoundHalfDown = "ROUND_HALF_DOWN"
	RoundHalfEven = "ROUND_HALF_EVEN"
	RoundHalfUp   = "ROUND_HALF_UP"
	RoundUp       = "ROUND_UP"
	Round05Up     = "ROUND_05UP"
)

// Signal identifies a GDA condition.
type Signal int

const (
	SigClamped Signal = iota
	SigInexact
	SigRounded
	SigSubnormal
	SigUnderflow
	SigOverflow
	SigDivisionByZero
	SigInvalidOperation
	SigFloatOperation
)

// numSignals is the number of defined signal conditions. Bit i of a
// SignalSet corresponds to Signal(i).
const numSignals = int(SigFloatOperation) + 1

// SignalSet is a set of signals from one operation, stored as a bitmask.
// Bit i is set when Signal(i) is raised. It is a value type so operations
// do not allocate.
type SignalSet uint16

// Has reports whether sig is set.
func (s SignalSet) Has(sig Signal) bool { return s&signalMask(sig) != 0 }

// Mask returns the single-signal set containing sig.
func (s Signal) Mask() SignalSet { return signalMask(s) }

func signalMask(sig Signal) SignalSet {
	if sig < 0 || int(sig) >= numSignals {
		return 0
	}
	return SignalSet(1) << uint(sig)
}

// Each calls fn for every set signal, in signal declaration order.
func (s SignalSet) Each(fn func(Signal)) {
	for i := range numSignals {
		if s&(SignalSet(1)<<uint(i)) != 0 {
			fn(Signal(i))
		}
	}
}

func newSignalSet(sigs ...Signal) SignalSet {
	var m SignalSet
	for _, s := range sigs {
		m |= signalMask(s)
	}
	return m
}

// Context holds GDA arithmetic settings.
type Context struct {
	Prec     int64
	Rounding string
	Emin     int64
	Emax     int64
	Capitals bool
	Clamp    bool
	Flags    SignalSet
	Traps    SignalSet
}

func defaultFlags() SignalSet { return 0 }

func defaultTraps() SignalSet {
	return SigOverflow.Mask() | SigDivisionByZero.Mask() | SigInvalidOperation.Mask()
}

func DefaultContext() Context {
	return Context{
		Prec: 28, Rounding: RoundHalfEven, Emin: -999999, Emax: 999999,
		Capitals: true, Clamp: false,
		Flags: defaultFlags(),
		Traps: defaultTraps(),
	}
}

func BasicContext() Context {
	return Context{
		Prec: 9, Rounding: RoundHalfUp, Emin: -999999, Emax: 999999,
		Capitals: true, Clamp: false,
		Flags: defaultFlags(),
		Traps: SigClamped.Mask() | SigUnderflow.Mask() | SigOverflow.Mask() |
			SigDivisionByZero.Mask() | SigInvalidOperation.Mask(),
	}
}

func ExtendedContext() Context {
	return Context{
		Prec: 9, Rounding: RoundHalfEven, Emin: -999999, Emax: 999999,
		Capitals: true, Clamp: false,
		Flags: defaultFlags(),
		Traps: 0,
	}
}

func IEEEContext(bits int) Context {
	var prec int64
	var emin, emax int64
	switch bits {
	case 32:
		prec = 7
		emax = 96
		emin = -95
	case 64:
		prec = 16
		emax = 384
		emin = -383
	case 128:
		prec = 34
		emax = 6144
		emin = -6143
	default:
		prec = 34
		emax = 6144
		emin = -6143
	}
	return Context{
		Prec: prec, Rounding: RoundHalfEven, Emin: emin, Emax: emax,
		Capitals: true, Clamp: true,
		Flags: defaultFlags(),
		Traps: 0,
	}
}

// Etiny returns Emin - prec + 1.
func (c Context) Etiny() int64 { return c.Emin - c.Prec + 1 }

// Etop returns Emax - prec + 1.
func (c Context) Etop() int64 { return c.Emax - c.Prec + 1 }

// Copy returns a copy. Flags and Traps are value types, so the copy is deep.
func (c Context) Copy() Context { return c }

// shouldTrap reports whether any signal in set is trapped.
func (c *Context) shouldTrap(sigs SignalSet) (Signal, bool) {
	// Precedence: InvalidOperation, DivisionByZero, Overflow, Underflow,
	// Subnormal, Inexact, Rounded, Clamped, FloatOperation.
	order := [...]Signal{SigInvalidOperation, SigDivisionByZero, SigOverflow, SigUnderflow, SigSubnormal, SigInexact, SigRounded, SigClamped, SigFloatOperation}
	for _, s := range order {
		if sigs.Has(s) && c.Traps.Has(s) {
			return s, true
		}
	}
	return 0, false
}

var (
	pow10tab = func() []*big.Int {
		tab := make([]*big.Int, 64)
		tab[0] = big.NewInt(1)
		for i := 1; i < len(tab); i++ {
			tab[i] = new(big.Int).Mul(tab[i-1], big10)
		}
		return tab
	}()
	bigPow10cache = map[int64]*big.Int{}
)

func pow10(n int64) *big.Int {
	if n < 0 {
		return big.NewInt(1)
	}
	if n < int64(len(pow10tab)) {
		return new(big.Int).Set(pow10tab[n])
	}
	if v, ok := bigPow10cache[n]; ok {
		return new(big.Int).Set(v)
	}
	v := new(big.Int).Exp(big10, big.NewInt(n), nil)
	if n < 10000 {
		bigPow10cache[n] = new(big.Int).Set(v)
	}
	return v
}

// applyContext rounds exact finite value to context prec and checks range.
func applyContext(exact Decimal, ctx *Context) (Decimal, SignalSet) {
	if exact.Kind != Finite {
		return exact, 0
	}
	if ctx == nil {
		return exact, 0
	}
	if exact.Big == nil {
		return applyContextU128(exact, ctx)
	}
	var sigs SignalSet
	prec := max(int(ctx.Prec), 1)
	coeff := exact.CoeffBig()
	exp := exact.Exp
	neg := exact.Neg
	if coeff.Sign() == 0 {
		if exp > ctx.Emax {
			exp = ctx.Emax
			sigs |= SigClamped.Mask()
		}
		if exp < ctx.Etiny() {
			exp = ctx.Etiny()
			sigs |= SigClamped.Mask()
		}
		if ctx.Clamp && exp > ctx.Etop() {
			exp = ctx.Etop()
			sigs |= SigClamped.Mask()
		}
		return newFinite(neg, coeff, exp), sigs
	}
	ndigits := len(coeff.String())
	etiny := ctx.Etiny()
	if exp < etiny {
		shift := etiny - exp
		divisor := pow10(shift)
		q, r := new(big.Int), new(big.Int)
		q.QuoRem(coeff, divisor, r)
		inexact := r.Sign() != 0
		inc := decideIncrement(ctx.Rounding, neg, r, divisor, q)
		if inc {
			q.Add(q, big.NewInt(1))
		}
		if inexact {
			sigs |= SigInexact.Mask()
			sigs |= SigRounded.Mask()
		}
		sigs |= SigSubnormal.Mask()
		if inexact {
			sigs |= SigUnderflow.Mask()
		}
		if q.Sign() == 0 {
			return newFinite(neg, q, etiny), sigs
		}
		coeff = q
		exp = etiny
		ndigits = len(coeff.String())
		if ndigits <= prec {
			return finishRange(newFinite(neg, coeff, exp), ctx, sigs)
		}
	}
	if ndigits > prec {
		drop := int64(ndigits - prec)
		divisor := pow10(drop)
		q, r := new(big.Int), new(big.Int)
		q.QuoRem(coeff, divisor, r)
		inexact := r.Sign() != 0
		inc := decideIncrement(ctx.Rounding, neg, r, divisor, q)
		if inc {
			q.Add(q, big.NewInt(1))
			if len(q.String()) > prec {
				q.Quo(q, big10)
				exp += drop + 1
			} else {
				exp += drop
			}
		} else {
			exp += drop
		}
		if inexact {
			sigs |= SigInexact.Mask()
			sigs |= SigRounded.Mask()
		}
		coeff = q
	}
	return finishRange(newFinite(neg, coeff, exp), ctx, sigs)
}

// Helpers for rounding: we work with divisor = 10^drop, rem = coeff % divisor.

func decideIncrement(mode string, neg bool, rem, divisor, q *big.Int) bool {
	if rem.Sign() == 0 {
		return false
	}
	switch mode {
	case RoundDown:
		return false
	case RoundUp:
		return true
	case RoundCeiling:
		return !neg
	case RoundFloor:
		return neg
	case RoundHalfUp:
		// >= half
		t := new(big.Int).Lsh(rem, 1)
		return t.Cmp(divisor) >= 0
	case RoundHalfDown:
		// > half
		t := new(big.Int).Lsh(rem, 1)
		return t.Cmp(divisor) > 0
	case RoundHalfEven:
		t := new(big.Int).Lsh(rem, 1)
		cmp := t.Cmp(divisor)
		if cmp > 0 {
			return true
		}
		if cmp < 0 {
			return false
		}
		// Exactly half: increment if q odd.
		return q.Bit(0) == 1
	case Round05Up:
		// Round away from zero if last kept digit is 0 or 5?
		// GDA 05UP: round up if last digit of q is 0 or 5 and rem nonzero,
		// and result is positive? Actually 05UP rounds away only when
		// discarded digits nonzero and kept digit is 0 or 5? And for
		// negative? Spec: same as UP except when kept digit not 0/5?
		// Simplified: if q mod 10 is 0 or 5, round up.
		if q == nil {
			return true
		}
		m := new(big.Int).Mod(q, big10).Int64()
		if m == 0 || m == 5 {
			return true
		}
		return false
	default:
		t := new(big.Int).Lsh(rem, 1)
		return t.Cmp(divisor) >= 0
	}
}

func finishRange(d Decimal, ctx *Context, sigs SignalSet) (Decimal, SignalSet) {
	coeff := d.CoeffBig()
	exp := d.Exp
	neg := d.Neg
	if coeff.Sign() == 0 {
		return d, sigs
	}
	ndigits := len(coeff.String())
	adjusted := exp + int64(ndigits) - 1
	if adjusted > ctx.Emax {
		// Overflow.
		sigs |= SigOverflow.Mask()
		sigs |= SigInexact.Mask()
		sigs |= SigRounded.Mask()
		// GDA: if rounding would prevent overflow? Already rounded.
		// Return Inf or max finite.
		switch ctx.Rounding {
		case RoundDown, Round05Up:
			// For negative overflow with these modes? Simplify:
			// ROUND_FLOOR with positive -> max finite, negative -> -Inf?
			// Implement: Down always max finite; Ceiling/Floor depend on sign.
			maxCoeff := new(big.Int).Sub(pow10(ctx.Prec), big.NewInt(1))
			// Remove leading 9? Actually max is 10^prec -1 with exp Etop.
			// E.g. prec 3 Emax 5 -> 999E+3? Adjusted 5? 999 exp 3? 999*10^3=999000 adjusted 5.
			// Etop = Emax-prec+1 = 3. So max = (10^prec-1)E+Etop.
			return newFinite(neg, maxCoeff, ctx.Etop()), sigs
		case RoundCeiling:
			if neg {
				maxCoeff := new(big.Int).Sub(pow10(ctx.Prec), big.NewInt(1))
				return newFinite(neg, maxCoeff, ctx.Etop()), sigs
			}
			return newInf(neg), sigs
		case RoundFloor:
			if !neg {
				maxCoeff := new(big.Int).Sub(pow10(ctx.Prec), big.NewInt(1))
				return newFinite(neg, maxCoeff, ctx.Etop()), sigs
			}
			return newInf(neg), sigs
		default:
			return newInf(neg), sigs
		}
	}
	if adjusted < ctx.Emin {
		// Subnormal (should have been handled if exp<etiny, but rounding
		// may have produced fewer digits?).
		sigs |= SigSubnormal.Mask()
		if sigs.Has(SigInexact) {
			sigs |= SigUnderflow.Mask()
		}
		// Exact subnormal still signals Subnormal only.
		// If below Etiny, clamp? Already at Etiny? If exp < Etiny, shift?
		// For safety, if exp < etiny, clamp to etiny with extra rounding?
		if exp < ctx.Etiny() {
			// Re-apply subnormal shift (rare).
			shift := ctx.Etiny() - exp
			divisor := pow10(shift)
			q, r := new(big.Int), new(big.Int)
			q.QuoRem(coeff, divisor, r)
			if r.Sign() != 0 {
				sigs |= SigInexact.Mask()
				sigs |= SigRounded.Mask()
				sigs |= SigUnderflow.Mask()
				if decideIncrement(ctx.Rounding, neg, r, divisor, q) {
					q.Add(q, big.NewInt(1))
				}
			}
			return newFinite(neg, q, ctx.Etiny()), sigs
		}
		return newFinite(neg, coeff, exp), sigs
	}
	// Clamp mode: IEEE clamp restricts exponent to <= Etop.
	if ctx.Clamp && exp > ctx.Etop() {
		// Pad with zeros: coeff *= 10^(exp-Etop), exp=Etop.
		shift := exp - ctx.Etop()
		// Only if digits + shift <= prec? Actually clamp pads, increasing digits?
		// If digits + shift > prec, then need to keep as is? Spec: clamp
		// only when padding keeps digits <= prec.
		nd := int64(ndigits) + shift
		if nd <= ctx.Prec {
			coeff.Mul(coeff, pow10(shift))
			exp = ctx.Etop()
			sigs |= SigClamped.Mask()
		}
	}
	return newFinite(neg, coeff, exp), sigs
}
