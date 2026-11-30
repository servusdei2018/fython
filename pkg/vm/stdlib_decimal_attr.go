package vm

import (
	"math"
	"math/big"

	"github.com/servusdei2018/fython/pkg/decimal"
	"github.com/servusdei2018/fython/pkg/val"
)

// decimalGetAttr is the TpGetAttr fallback for Decimal. real/imag are also
// registered as properties (so the normal attribute PIC resolves them); this
// keeps the slow path consistent with those descriptors.
func decimalGetAttr(exec *val.ExecContext, obj, name val.Value) val.Value {
	if name.IsAnyString() {
		s := name.AsString()
		if s == "real" {
			if _, ok := asDecimal(obj); ok {
				return obj
			}
		}
		if s == "imag" {
			if _, ok := asDecimal(obj); ok {
				return newDecimalZeroVal()
			}
		}
	}
	return val.ObjectGetAttr(exec, obj, name)
}

// Direct native numeric slots. Each returns NotImplementedVal for unsupported
// right operands (float, Fraction) and for non-Decimal receivers so the
// polymorphic fallbacks in pkg/val keep their reflected dispatch.
func decimalNbAdd(exec *val.ExecContext, a, b val.Value) val.Value {
	return decimalBinop(exec, a, b, decimal.Add)
}

func decimalNbSub(exec *val.ExecContext, a, b val.Value) val.Value {
	return decimalBinop(exec, a, b, decimal.Sub)
}

func decimalNbMul(exec *val.ExecContext, a, b val.Value) val.Value {
	return decimalBinop(exec, a, b, decimal.Mul)
}

func decimalNbAbs(exec *val.ExecContext, a val.Value) val.Value {
	n, ok := asDecimal(a)
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	rr, sigs := decimal.Apply(ctxAbs(n.dec), ctx)
	return mustApply(exec, ctxN, rr, sigs)
}

func decimalRealGet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	return args[0]
}

func decimalImagGet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return newDecimalZeroVal()
}

func newDecimalZeroVal() val.Value {
	return newDecimalVal(decimal.Decimal{Kind: decimal.Finite})
}

func decimalBoolSlot(exec *val.ExecContext, v val.Value) val.Value {
	if n, ok := asDecimal(v); ok {
		if n.dec.Kind != decimal.Finite {
			return val.BoolVal(true)
		}
		zero := n.dec.CoeffBig().Sign() == 0
		// Big may be nil with hi/lo? CoeffBig handles. Use isZero via string? Use CoeffBig.
		if n.dec.Big == nil && n.dec.Hi == 0 && n.dec.Lo == 0 {
			zero = true
		}
		return val.BoolVal(!zero)
	}
	return val.BoolVal(true)
}

func decimalHashSlot(exec *val.ExecContext, v val.Value) val.Value {
	n, ok := asDecimal(v)
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor '__hash__' requires a 'Decimal' object"))
		return val.NoneVal()
	}
	d := n.dec
	if d.Kind == decimal.SNaN {
		exec.Raise(val.NewException(decimalFloatOpType, "Cannot hash a signaling NaN value"))
		// CPython raises TypeError with DecimalException? Actually sNaN hash raises TypeError.
		// Our FloatOperation type inherits TypeError, so isinstance TypeError holds.
		// But message expects TypeError; ensure TypeError? FloatOperation is subclass of TypeError, ok.
		return val.NoneVal()
	}
	if d.Kind == decimal.QNaN {
		// Pointer-based hash like CPython.
		ptr := uint64(uintptr(val.AsPointer(v)))
		// Mix to 64-bit signed, avoid -1.
		h := int64(ptr >> 3)
		if h == -1 {
			h = -2
		}
		return val.Int64Val(h)
	}
	if d.Kind == decimal.Inf {
		if d.Neg {
			return val.Int64Val(-314159)
		}
		return val.Int64Val(314159)
	}
	// Finite: hash as fraction.
	h := decimalHashFraction(d)
	return val.Int64Val(h)
}

func decimalHashFraction(d decimal.Decimal) int64 {
	const P int64 = 2305843009213693951
	Pbig := big.NewInt(P)
	coeff := d.CoeffBig()
	exp := d.Exp
	var num, den *big.Int
	if exp >= 0 {
		num = new(big.Int).Mul(coeff, pow10Go(exp))
		den = big.NewInt(1)
	} else {
		num = new(big.Int).Set(coeff)
		den = pow10Go(-exp)
	}
	if num.Sign() == 0 {
		return 0
	}
	neg := d.Neg
	// num positive for mod.
	numMod := new(big.Int).Mod(num, Pbig)
	denMod := new(big.Int).Mod(den, Pbig)
	// denMod inverse mod P (P prime, den not multiple of P unless den%P==0? Handle 0? If den%P==0, inverse doesn't exist; CPython uses... den=10^k, P=2^61-1, 10 and P coprime? 10^(...) mod P never 0 since P prime not dividing 10. So invertible.
	expM := new(big.Int).Sub(Pbig, big.NewInt(2))
	inv := new(big.Int).Exp(denMod, expM, Pbig)
	h := new(big.Int).Mul(numMod, inv)
	h.Mod(h, Pbig)
	hi := h.Int64()
	if neg {
		hi = -hi
		if hi == 0 {
			return 0
		}
	}
	if hi == -1 {
		return -2
	}
	return hi
}

func pow10Go(n int64) *big.Int {
	if n <= 0 {
		return big.NewInt(1)
	}
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(n), nil)
}

func decimalRichCompareSlot(exec *val.ExecContext, a, b val.Value, op int) val.Value {
	// op is val.Cmp* int? Use val.CmpEQ etc.
	// Try decimal exact compare for Decimal vs Decimal/int/float/bool/BigInt/Fraction.
	an, aIsDec := asDecimal(a)
	if !aIsDec {
		return val.NotImplementedVal()
	}
	// If b is Decimal, compare.
	if bn, ok := asDecimal(b); ok {
		c := decimalCmp(an.dec, bn.dec)
		return val.BoolVal(compareOpResult(c, op))
	}
	// int/bool/BigInt
	if b.IsInt64() || b.IsBool() || b.Type() == val.BigIntType {
		bd, ok := decimalFromIntVal(b)
		if !ok {
			return val.NotImplementedVal()
		}
		c := decimalCmp(an.dec, bd)
		return val.BoolVal(compareOpResult(c, op))
	}
	// float
	if b.IsFloat64() {
		f := b.AsFloat64()
		if math.IsNaN(f) {
			// Decimal vs NaN: != is True, == False, ordering? CPython: Decimal('1') < float('nan')? Returns False? Actually comparisons with NaN return False except != True.
			// For float NaN, Decimal.__eq__ returns False, __ne__ True, ordering False? Python returns False for <, >, etc? Actually float NaN comparisons return False.
			// Implement: EQ False, NE True, others False? But should not raise.
			switch op {
			case int(val.CmpEQ):
				return val.BoolVal(false)
			case int(val.CmpNEQ):
				return val.BoolVal(true)
			default:
				return val.BoolVal(false)
			}
		}
		bd, _ := decimalFromFloatExact(f)
		c := decimalCmp(an.dec, bd)
		// NaN already handled. Inf handled via exact decimal conversion? float Inf -> Decimal Inf, compare works.
		return val.BoolVal(compareOpResult(c, op))
	}
	// Fraction or other with numerator/denominator? Try to detect Fraction by type name.
	if b.Type() != nil && b.Type().Name == "Fraction" {
		c, ok := decimalCmpFraction(exec, an.dec, b, op)
		if ok {
			return c
		}
		return val.NotImplementedVal()
	}
	return val.NotImplementedVal()
}

func decimalCmp(a, b decimal.Decimal) int {
	// Returns -1/0/1, with NaN handling: NaN comparisons are unordered (return 2?).
	// For richcompare, NaN == NaN is False, != True, ordering False.
	// Caller must handle NaN specially. This helper returns 0 for equal finite, else -1/1.
	// If either is NaN, return 2 sentinel? Simplify: handle in caller.
	if a.Kind == decimal.QNaN || a.Kind == decimal.SNaN || b.Kind == decimal.QNaN || b.Kind == decimal.SNaN {
		return 2
	}
	if a.Kind == decimal.Inf || b.Kind == decimal.Inf {
		if a.Kind == decimal.Inf && b.Kind == decimal.Inf {
			if a.Neg == b.Neg {
				return 0
			}
			if a.Neg {
				return -1
			}
			return 1
		}
		if a.Kind == decimal.Inf {
			if a.Neg {
				return -1
			}
			return 1
		}
		if b.Neg {
			return 1
		}
		return -1
	}
	// Both finite.
	// Use decimal.CompareOp? Implement via cmpFinite logic duplicated here via decimal package? Use exported? We have no export; replicate via string? Use decimal package CompareOp? That returns Decimal, not int. Use internal via ops? We can call decimal.Add? Simpler: use decimal package's compare via a helper we add? For now implement here with big ints.
	return cmpDecimalFinite(a, b)
}

func cmpDecimalFinite(a, b decimal.Decimal) int {
	// Align exponents.
	ca := a.CoeffBig()
	cb := b.CoeffBig()
	ea, eb := a.Exp, b.Exp
	if ea < eb {
		cb.Mul(cb, pow10Go(eb-ea))
	} else if eb < ea {
		ca.Mul(ca, pow10Go(ea-eb))
	}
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

func compareOpResult(c int, op int) bool {
	if c == 2 {
		// NaN unordered.
		return op == int(val.CmpNEQ)
	}
	switch op {
	case int(val.CmpEQ):
		return c == 0
	case int(val.CmpNEQ):
		return c != 0
	case int(val.CmpLT):
		return c < 0
	case int(val.CmpLTE):
		return c <= 0
	case int(val.CmpGT):
		return c > 0
	case int(val.CmpGTE):
		return c >= 0
	}
	return false
}

func decimalFromIntVal(v val.Value) (decimal.Decimal, bool) {
	if v.IsBool() {
		if v.AsBool() {
			d, _ := decimal.Parse("1")
			return d, true
		}
		d, _ := decimal.Parse("0")
		return d, true
	}
	if v.IsInt64() {
		d, _ := decimal.Parse(formatInt64(v.AsInt64()))
		return d, true
	}
	if v.Type() == val.BigIntType {
		bi := val.ToBigInt(v)
		d, _ := decimal.Parse(bi.String())
		return d, true
	}
	return decimal.Decimal{}, false
}

func decimalCmpFraction(exec *val.ExecContext, a decimal.Decimal, frac val.Value, op int) (val.Value, bool) {
	// Get numerator/denominator.
	numV := val.GetAttrCtx(exec, frac, val.InternString("numerator"))
	if exec.HasException() {
		exec.ClearException()
		return val.NoneVal(), false
	}
	denV := val.GetAttrCtx(exec, frac, val.InternString("denominator"))
	if exec.HasException() {
		exec.ClearException()
		return val.NoneVal(), false
	}
	var numBI, denBI *big.Int
	//nolint:gocritic
	if numV.IsInt64() || numV.IsBool() {
		numBI = big.NewInt(numV.AsInt64())
	} else if numV.Type() == val.BigIntType {
		numBI = new(big.Int).Set(val.ToBigInt(numV))
	} else {
		return val.NoneVal(), false
	}
	//nolint:gocritic
	if denV.IsInt64() || denV.IsBool() {
		denBI = big.NewInt(denV.AsInt64())
	} else if denV.Type() == val.BigIntType {
		denBI = new(big.Int).Set(val.ToBigInt(denV))
	} else {
		return val.NoneVal(), false
	}
	// Compare a (coeff*10^exp) vs num/den.
	// Cross-multiply: coeff*10^exp*den vs num (with sign).
	coeff := a.CoeffBig()
	exp := a.Exp
	neg := a.Neg
	// Left = sign*coeff*10^exp, Right = num/den.
	// Compare Left*den vs num (if exp>=0) or Left vs num/den?
	// General: compare sign*coeff*den*10^exp vs num if exp>=0,
	// else sign*coeff*den vs num*10^-exp.
	var left, right *big.Int
	if exp >= 0 {
		left = new(big.Int).Mul(coeff, pow10Go(exp))
		left.Mul(left, denBI)
		right = new(big.Int).Set(numBI)
		// right positive? num may be negative. left positive.
		// Apply sign to left.
		if neg {
			left.Neg(left)
		}
	} else {
		left = new(big.Int).Mul(coeff, denBI)
		if neg {
			left.Neg(left)
		}
		right = new(big.Int).Mul(numBI, pow10Go(-exp))
	}
	c := left.Cmp(right)
	// NaN? a finite, so no NaN.
	var res bool
	switch op {
	case int(val.CmpEQ):
		res = c == 0
	case int(val.CmpNEQ):
		res = c != 0
	case int(val.CmpLT):
		res = c < 0
	case int(val.CmpLTE):
		res = c <= 0
	case int(val.CmpGT):
		res = c > 0
	case int(val.CmpGTE):
		res = c >= 0
	default:
		return val.NoneVal(), false
	}
	return val.BoolVal(res), true
}
