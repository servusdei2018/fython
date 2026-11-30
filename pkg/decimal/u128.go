package decimal

import "math/bits"

// This file implements a zero-allocation fast path for coefficients that fit
// in 128 bits (Decimal.Big == nil). Values that need more than 128 bits fall
// back to the math/big path in context.go / ops.go / ops2.go.

// u128 is an unsigned 128-bit integer.
type u128 struct {
	hi, lo uint64
}

func u128FromU64(v uint64) u128 { return u128{lo: v} }

func (a u128) isZero() bool { return a.hi == 0 && a.lo == 0 }

func (a u128) cmp(b u128) int {
	switch {
	case a.hi != b.hi:
		if a.hi < b.hi {
			return -1
		}
		return 1
	case a.lo != b.lo:
		if a.lo < b.lo {
			return -1
		}
		return 1
	}
	return 0
}

// add returns a+b and whether the sum overflowed 128 bits.
func (a u128) add(b u128) (u128, bool) {
	lo, c := bits.Add64(a.lo, b.lo, 0)
	hi, c2 := bits.Add64(a.hi, b.hi, c)
	return u128{hi, lo}, c2 != 0
}

// inc returns a+1.
func (a u128) inc() u128 {
	lo, c := bits.Add64(a.lo, 1, 0)
	return u128{a.hi + c, lo}
}

// sub returns a-b, assuming a >= b.
func (a u128) sub(b u128) u128 {
	lo, borrow := bits.Sub64(a.lo, b.lo, 0)
	hi, _ := bits.Sub64(a.hi, b.hi, borrow)
	return u128{hi, lo}
}

func (a u128) shl(n uint) u128 {
	switch {
	case n == 0:
		return a
	case n >= 128:
		return u128{}
	case n >= 64:
		return u128{a.lo << (n - 64), 0}
	default:
		return u128{a.hi<<n | a.lo>>(64-n), a.lo << n}
	}
}

func (a u128) bitLen() int {
	if a.hi != 0 {
		return 64 + bits.Len64(a.hi)
	}
	return bits.Len64(a.lo)
}

func (a u128) bit(n uint) uint {
	if n < 64 {
		return uint(a.lo>>n) & 1
	}
	if n < 128 {
		return uint(a.hi>>(n-64)) & 1
	}
	return 0
}

// mul returns the full 256-bit product as (lo, hi).
func (a u128) mul(b u128) (lo, hi u128) {
	h0, l0 := bits.Mul64(a.lo, b.lo)
	h1, l1 := bits.Mul64(a.lo, b.hi)
	h2, l2 := bits.Mul64(a.hi, b.lo)
	h3, l3 := bits.Mul64(a.hi, b.hi)

	mid, c1 := bits.Add64(l1, l2, 0)
	mid, c2 := bits.Add64(mid, h0, 0)

	high, c3 := bits.Add64(h1, h2, 0)
	high, c4 := bits.Add64(high, l3, 0)
	high, c5 := bits.Add64(high, c1, 0)
	high, c6 := bits.Add64(high, c2, 0)
	highHi := h3 + c3 + c4 + c5 + c6

	return u128{mid, l0}, u128{highHi, high}
}

// divmodPow10 returns (c/10^k, c%10^k) for k >= 0.
func divmodPow10(c u128, k int64) (u128, u128) {
	switch {
	case k <= 0:
		return c, u128{}
	case k > 38:
		return u128{}, c
	}
	return divmodU128(c, pow10U128[k])
}

// divmodU128 returns (a/b, a%b) for b != 0.
func divmodU128(a, b u128) (q, r u128) {
	if b.hi == 0 {
		// 64-bit divisor: two 64-bit division steps, no 128-bit loop.
		qhi, rhi := bits.Div64(0, a.hi, b.lo)
		qlo, rlo := bits.Div64(rhi, a.lo, b.lo)
		return u128{qhi, qlo}, u128{lo: rlo}
	}
	for i := a.bitLen() - 1; i >= 0; i-- {
		r = r.shl(1)
		if a.bit(uint(i)) != 0 {
			r.lo |= 1
		}
		if r.cmp(b) >= 0 {
			r = r.sub(b)
			if i < 64 {
				q.lo |= 1 << uint(i)
			} else {
				q.hi |= 1 << uint(i-64)
			}
		}
	}
	return q, r
}

// mulPow10 returns c*10^k, or ok=false when the product exceeds 128 bits.
func mulPow10(c u128, k int64) (u128, bool) {
	switch {
	case k <= 0:
		return c, true
	case k > 38:
		return u128{}, false
	}
	lo, hi := c.mul(pow10U128[k])
	if !hi.isZero() {
		return u128{}, false
	}
	return lo, true
}

// pow10U128 holds 10^0 .. 10^38, the largest power of ten that fits in 128 bits.
var pow10U128 = func() [39]u128 {
	var t [39]u128
	t[0] = u128FromU64(1)
	for i := 1; i < len(t); i++ {
		lo, _ := t[i-1].mul(u128FromU64(10))
		t[i] = lo
	}
	return t
}()

func pow10u128(k int64) u128 {
	if k < 0 {
		return u128FromU64(1)
	}
	if k > 38 {
		return u128{}
	}
	return pow10U128[k]
}

// digitsU64 returns the number of decimal digits in v (0 has 1 digit).
func digitsU64(v uint64) int {
	n := 1
	for v >= 10 {
		v /= 10
		n++
	}
	return n
}

// digitsU128 returns the number of decimal digits in a (a > 0).
func digitsU128(a u128) int {
	if a.hi == 0 {
		return digitsU64(a.lo)
	}
	lo, hi := 0, 38
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if pow10U128[mid].cmp(a) <= 0 {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo + 1
}

func newFiniteU128(neg bool, c u128, exp int64) Decimal {
	return Decimal{Neg: neg, Kind: Finite, Exp: exp, Hi: c.hi, Lo: c.lo}
}

// halfCmp compares 2*rem against divisor. divisorFits is false when the true
// divisor exceeds 128 bits, in which case 2*rem < divisor always holds.
func halfCmp(rem, divisor u128, divisorFits bool) int {
	if !divisorFits {
		return -1
	}
	if rem.hi>>63 != 0 {
		return 1
	}
	return rem.shl(1).cmp(divisor)
}

// decideIncrementU128 mirrors decideIncrement for the u128 fast path.
func decideIncrementU128(mode string, neg bool, rem, divisor u128, divisorFits bool, q u128) bool {
	if rem.isZero() {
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
		return halfCmp(rem, divisor, divisorFits) >= 0
	case RoundHalfDown:
		return halfCmp(rem, divisor, divisorFits) > 0
	case RoundHalfEven:
		c := halfCmp(rem, divisor, divisorFits)
		if c > 0 {
			return true
		}
		if c < 0 {
			return false
		}
		return q.lo&1 == 1
	case Round05Up:
		var m uint64
		if q.hi == 0 {
			m = q.lo % 10
		} else {
			_, r := divmodU128(q, u128FromU64(10))
			m = r.lo
		}
		return m == 0 || m == 5
	default:
		return halfCmp(rem, divisor, divisorFits) >= 0
	}
}

// applyContextU128 rounds a finite value whose coefficient fits in 128 bits,
// without allocating. It mirrors applyContext exactly; callers must guarantee
// exact.Big == nil and exact.Kind == Finite.
func applyContextU128(exact Decimal, ctx *Context) (Decimal, SignalSet) {
	if ctx == nil {
		// Mirror applyContext: a nil context means exact arithmetic with no
		// rounding or range checks. Callers such as Rem/Mul/Add pass nil to
		// request unrounded intermediate results.
		return exact, 0
	}
	var sigs SignalSet
	prec := max(int(ctx.Prec), 1)
	c := u128{exact.Hi, exact.Lo}
	exp := exact.Exp
	neg := exact.Neg

	if c.isZero() {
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
		return newFiniteU128(neg, c, exp), sigs
	}

	ndigits := digitsU128(c)
	etiny := ctx.Etiny()
	if exp < etiny {
		shift := etiny - exp
		q, r := divmodPow10(c, shift)
		inexact := !r.isZero()
		if decideIncrementU128(ctx.Rounding, neg, r, pow10u128(shift), shift <= 38, q) {
			q = q.inc()
		}
		if inexact {
			sigs |= SigInexact.Mask()
			sigs |= SigRounded.Mask()
		}
		sigs |= SigSubnormal.Mask()
		if inexact {
			sigs |= SigUnderflow.Mask()
		}
		if q.isZero() {
			return newFiniteU128(neg, q, etiny), sigs
		}
		c = q
		exp = etiny
		ndigits = digitsU128(c)
		if ndigits <= prec {
			return finishRangeU128(newFiniteU128(neg, c, exp), ctx, sigs)
		}
	}
	if ndigits > prec {
		drop := int64(ndigits - prec)
		divisor := pow10U128[drop]
		q, r := divmodU128(c, divisor)
		inexact := !r.isZero()
		if decideIncrementU128(ctx.Rounding, neg, r, divisor, true, q) {
			q = q.inc()
			if digitsU128(q) > prec {
				q, _ = divmodU128(q, u128FromU64(10))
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
		c = q
	}
	return finishRangeU128(newFiniteU128(neg, c, exp), ctx, sigs)
}

// finishRangeU128 mirrors finishRange for coefficients that fit in 128 bits.
// The rare overflow branch delegates to the big path for exact semantics.
func finishRangeU128(d Decimal, ctx *Context, sigs SignalSet) (Decimal, SignalSet) {
	c := u128{d.Hi, d.Lo}
	if c.isZero() {
		return d, sigs
	}
	ndigits := digitsU128(c)
	adjusted := d.Exp + int64(ndigits) - 1
	if adjusted > ctx.Emax {
		return finishRange(d, ctx, sigs)
	}
	if adjusted < ctx.Emin {
		sigs |= SigSubnormal.Mask()
		if sigs.Has(SigInexact) {
			sigs |= SigUnderflow.Mask()
		}
		if d.Exp < ctx.Etiny() {
			shift := ctx.Etiny() - d.Exp
			q, r := divmodPow10(c, shift)
			if !r.isZero() {
				sigs |= SigInexact.Mask()
				sigs |= SigRounded.Mask()
				sigs |= SigUnderflow.Mask()
				if decideIncrementU128(ctx.Rounding, d.Neg, r, pow10u128(shift), shift <= 38, q) {
					q = q.inc()
				}
			}
			return newFiniteU128(d.Neg, q, ctx.Etiny()), sigs
		}
		return d, sigs
	}
	if ctx.Clamp && d.Exp > ctx.Etop() {
		shift := d.Exp - ctx.Etop()
		nd := int64(ndigits) + shift
		if nd <= ctx.Prec {
			if m, ok := mulPow10(c, shift); ok {
				return newFiniteU128(d.Neg, m, ctx.Etop()), sigs | SigClamped.Mask()
			}
			// Clamped coefficient exceeds 128 bits; use the big path.
			return finishRange(d, ctx, sigs)
		}
	}
	return d, sigs
}

// addFiniteU128 computes a+b for finite operands whose coefficients fit in 128
// bits. ok=false means the caller must fall back to the big path.
func addFiniteU128(a, b Decimal, ctx *Context) (Decimal, SignalSet, bool) {
	ca := u128{a.Hi, a.Lo}
	cb := u128{b.Hi, b.Lo}
	exp := a.Exp
	switch {
	case a.Exp > b.Exp:
		// Scale a down to b's exponent.
		m, ok := mulPow10(ca, a.Exp-b.Exp)
		if !ok {
			return Decimal{}, 0, false
		}
		ca = m
		exp = b.Exp
	case b.Exp > a.Exp:
		// Scale b down to a's exponent.
		m, ok := mulPow10(cb, b.Exp-a.Exp)
		if !ok {
			return Decimal{}, 0, false
		}
		cb = m
		exp = a.Exp
	}

	var sum u128
	neg := a.Neg
	switch {
	case a.Neg == b.Neg:
		s, overflow := ca.add(cb)
		if overflow {
			return Decimal{}, 0, false
		}
		sum = s
	case ca.cmp(cb) >= 0:
		sum = ca.sub(cb)
		neg = a.Neg
	default:
		sum = cb.sub(ca)
		neg = b.Neg
	}
	r, sigs := applyContextU128(newFiniteU128(neg, sum, exp), ctx)
	return r, sigs, true
}

// quantizeU128 mirrors the finite/finite branch of Quantize for 128-bit
// coefficients. ok=false means the caller must fall back to the big path.
func quantizeU128(v, target Decimal, ctx *Context) (Decimal, SignalSet, bool) {
	tExp := target.Exp
	ea := v.Exp
	c := u128{v.Hi, v.Lo}

	var coeff u128
	var inexact bool
	switch {
	case ea == tExp:
		coeff = c
	case ea > tExp:
		m, ok := mulPow10(c, ea-tExp)
		if !ok {
			return Decimal{}, 0, false
		}
		coeff = m
	default:
		shift := tExp - ea
		q, r := divmodPow10(c, shift)
		coeff = q
		inexact = !r.isZero()
		if inexact {
			rounding := RoundHalfEven
			if ctx != nil {
				rounding = ctx.Rounding
			}
			if decideIncrementU128(rounding, v.Neg, r, pow10u128(shift), shift <= 38, q) {
				coeff = q.inc()
			}
		}
	}

	nd := digitsU128(coeff)
	if coeff.isZero() {
		nd = 1
	}
	prec := int64(28)
	if ctx != nil {
		prec = ctx.Prec
	}
	if int64(nd) > prec {
		return newQNaN(false, nil, false), SigInvalidOperation.Mask(), true
	}
	if ctx != nil {
		if tExp > ctx.Emax || tExp < ctx.Etiny() {
			return newQNaN(false, nil, false), SigInvalidOperation.Mask(), true
		}
	}
	var sigs SignalSet
	if inexact {
		sigs |= SigInexact.Mask()
		sigs |= SigRounded.Mask()
	}
	return newFiniteU128(v.Neg, coeff, tExp), sigs, true
}
