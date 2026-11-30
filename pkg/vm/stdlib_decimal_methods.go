package vm

import (
	"math"
	"math/big"

	"github.com/servusdei2018/fython/pkg/decimal"
	"github.com/servusdei2018/fython/pkg/val"
)

func decimalReprFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NewStringVal("Decimal('0')")
	}
	n, ok := asDecimal(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Decimal' object"))
		return val.NoneVal()
	}
	_, ctx := decimalActiveCtx(exec)
	s := n.dec.ToString(ctx.Capitals)
	return val.NewStringVal("Decimal('" + s + "')")
}

func decimalStrFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NewStringVal("0")
	}
	n, ok := asDecimal(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Decimal' object"))
		return val.NoneVal()
	}
	_, ctx := decimalActiveCtx(exec)
	return val.NewStringVal(n.dec.ToString(ctx.Capitals))
}

func decimalHashFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor '__hash__' needs an argument"))
		return val.NoneVal()
	}
	return decimalHashSlot(exec, args[0])
}

func decimalBoolFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.BoolVal(false)
	}
	return decimalBoolSlot(exec, args[0])
}

func decimalIntFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor '__int__' needs an argument"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor '__int__' requires a 'Decimal' object"))
		return val.NoneVal()
	}
	d := n.dec
	if d.Kind == decimal.QNaN || d.Kind == decimal.SNaN {
		exec.Raise(val.NewException(val.ValueErrorType, "cannot convert NaN to integer"))
		return val.NoneVal()
	}
	if d.Kind == decimal.Inf {
		exec.Raise(val.NewException(val.OverflowErrorType, "cannot convert Infinity to integer"))
		return val.NoneVal()
	}
	// Truncate toward zero.
	trunc, _ := decimal.ToIntegral(d, decimal.RoundDown, nil)
	bi, ok := decimalToBigInt(trunc)
	if !ok {
		exec.Raise(val.NewException(val.ValueErrorType, "cannot convert to integer"))
		return val.NoneVal()
	}
	if bi.IsInt64() {
		return val.Int64Val(bi.Int64())
	}
	return val.NewBigIntVal(bi)
}

func decimalToBigInt(d decimal.Decimal) (*big.Int, bool) {
	if d.Kind != decimal.Finite {
		return nil, false
	}
	ca := d.CoeffBig()
	if d.Exp >= 0 {
		ca.Mul(ca, pow10Go(d.Exp))
	} else {
		div := pow10Go(-d.Exp)
		// Truncate? For __int__, already truncated, so divisible.
		ca.Quo(ca, div)
	}
	if d.Neg {
		ca.Neg(ca)
	}
	return ca, true
}

func decimalFloatFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor '__float__' needs an argument"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor '__float__' requires a 'Decimal' object"))
		return val.NoneVal()
	}
	d := n.dec
	if d.Kind == decimal.Inf {
		if d.Neg {
			return val.Float64Val(math.Inf(-1))
		}
		return val.Float64Val(math.Inf(1))
	}
	if d.Kind == decimal.QNaN || d.Kind == decimal.SNaN {
		return val.Float64Val(math.NaN())
	}
	// Convert via string to float.
	s := d.ToString(true)
	var f float64
	_, ok2 := parseFloat(s, &f)
	if !ok2 {
		// Fallback via big.Float.
		f = decimalToFloatViaBig(d)
	}
	// Overflow to inf? Python float(Decimal('1e1000')) -> inf? Actually raises Overflow? No, float() returns inf.
	return val.Float64Val(f)
}

func parseFloat(s string, out *float64) (int, bool) {
	// Use standard parsing with handling of E.
	// Simple: use fmt? Avoid fmt? Use manual? Use math/big? Use strings + big.Float.
	// Use big.Float then Float64.
	bf, _, err := big.ParseFloat(s, 10, 53, big.ToNearestEven)
	if err != nil {
		return 0, false
	}
	f64, _ := bf.Float64()
	*out = f64
	return len(s), true
}

func decimalToFloatViaBig(d decimal.Decimal) float64 {
	s := d.ToString(true)
	bf, _, err := big.ParseFloat(s, 10, 53, big.ToNearestEven)
	if err != nil {
		return math.NaN()
	}
	f, _ := bf.Float64()
	return f
}

func decimalRoundFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "__round__ missing self"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	pa := posArgs(args, kwnames)
	ndigits := int64(0)
	hasND := false
	if len(pa) >= 2 && !pa[1].IsNone() {
		nd, ok := decimalIntArg(exec, pa[1])
		if !ok {
			return val.NoneVal()
		}
		ndigits = nd
		hasND = true
	} else if v, has := kwArg(args, kwnames, "ndigits"); has && !v.IsNone() {
		nd, ok := decimalIntArg(exec, v)
		if !ok {
			return val.NoneVal()
		}
		ndigits = nd
		hasND = true
	}
	_, ctx := decimalActiveCtx(exec)
	if !hasND {
		r, _ := decimal.ToIntegral(n.dec, decimal.RoundHalfEven, ctx)
		bi, ok := decimalToBigInt(r)
		if !ok {
			exec.Raise(val.NewException(val.ValueErrorType, "cannot round NaN"))
			return val.NoneVal()
		}
		if bi.IsInt64() {
			return val.Int64Val(bi.Int64())
		}
		return val.NewBigIntVal(bi)
	}
	var target decimal.Decimal
	if ndigits >= 0 {
		s := "1E-" + formatInt64(ndigits)
		if ndigits == 0 {
			s = "1"
		}
		if ndigits < 0 {
			s = "1E+" + formatInt64(-ndigits)
		}
		t, _ := decimal.Parse(s)
		target = t
	} else {
		s := "1E+" + formatInt64(-ndigits)
		t, _ := decimal.Parse(s)
		target = t
	}
	r, sigs := decimal.Quantize(n.dec, target, ctx)
	_ = sigs
	return newDecimalVal(r)
}

func decimalFloorFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	r, _ := decimal.ToIntegral(n.dec, decimal.RoundFloor, nil)
	bi, _ := decimalToBigInt(r)
	if bi.IsInt64() {
		return val.Int64Val(bi.Int64())
	}
	return val.NewBigIntVal(bi)
}

func decimalCeilFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	r, _ := decimal.ToIntegral(n.dec, decimal.RoundCeiling, nil)
	bi, _ := decimalToBigInt(r)
	if bi.IsInt64() {
		return val.Int64Val(bi.Int64())
	}
	return val.NewBigIntVal(bi)
}

func decimalTruncFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	r, _ := decimal.ToIntegral(n.dec, decimal.RoundDown, nil)
	bi, _ := decimalToBigInt(r)
	if bi.IsInt64() {
		return val.Int64Val(bi.Int64())
	}
	return val.NewBigIntVal(bi)
}

func decimalComplexFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	fv := decimalToFloatViaBig(n.dec)
	// Return complex via val.NewComplexVal? Check API.
	return val.NewComplexVal(fv, 0)
}

func decimalCopyFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	if _, ok := asDecimal(args[0]); !ok {
		return val.NotImplementedVal()
	}
	// Decimal is immutable: CPython's __copy__/__deepcopy__ return self, for
	// both exact Decimal and subclasses.
	return args[0]
}

func decimalDeepcopyFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return decimalCopyFn(exec, callable, args, kwnames)
}

func decimalReduceFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	_, ctx := decimalActiveCtx(exec)
	s := n.dec.ToString(ctx.Capitals)
	// Preserve the concrete type so copy/pickle reconstruct a Decimal subclass
	// instead of collapsing it to Decimal (matching CPython).
	t := args[0].Type()
	if t == nil || !val.IsSubclass(t, decimalType) {
		t = decimalType
	}
	return val.NewTupleVal(val.TypeVal(t), val.NewTupleVal(val.NewStringVal(s)))
}

func decimalFormatFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NewStringVal("")
	}
	n, ok := asDecimal(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor '__format__' requires a 'Decimal' object"))
		return val.NoneVal()
	}
	spec := ""
	if len(posArgs(args, kwnames)) >= 2 {
		sv := posArgs(args, kwnames)[1]
		if !sv.IsAnyString() {
			exec.Raise(val.NewException(val.TypeErrorType, "format spec must be str"))
			return val.NoneVal()
		}
		spec = sv.AsString()
	}
	_, ctx := decimalActiveCtx(exec)
	out, ok := decimal.Format(n.dec, spec, ctx)
	if !ok {
		exec.Raise(val.NewException(val.ValueErrorType, "Invalid format specifier '"+spec+"' for object of type 'Decimal'"))
		return val.NoneVal()
	}
	return val.NewStringVal(out)
}

func decimalEqFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.BoolVal(false)
	}
	return decimalRichCompareSlot(exec, args[0], args[1], int(val.CmpEQ))
}

func decimalNeFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.BoolVal(true)
	}
	return decimalRichCompareSlot(exec, args[0], args[1], int(val.CmpNEQ))
}

func decimalLtFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	// For ordering with incompatible types, return NotImplemented (will raise TypeError).
	a, aok := asDecimal(args[0])
	_ = a
	_ = aok
	b := args[1]
	if _, ok := asDecimal(b); ok {
		return decimalRichCompareSlot(exec, args[0], args[1], int(val.CmpLT))
	}
	if b.IsInt64() || b.IsBool() || b.Type() == val.BigIntType || b.IsFloat64() {
		return decimalRichCompareSlot(exec, args[0], args[1], int(val.CmpLT))
	}
	if b.Type() != nil && b.Type().Name == "Fraction" {
		r, ok := decimalCmpFraction(exec, a.dec, b, int(val.CmpLT))
		if ok {
			return r
		}
	}
	return val.NotImplementedVal()
}

func decimalLeFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	a, _ := asDecimal(args[0])
	b := args[1]
	if _, ok := asDecimal(b); ok {
		return decimalRichCompareSlot(exec, args[0], args[1], int(val.CmpLTE))
	}
	if b.IsInt64() || b.IsBool() || b.Type() == val.BigIntType || b.IsFloat64() {
		return decimalRichCompareSlot(exec, args[0], args[1], int(val.CmpLTE))
	}
	if b.Type() != nil && b.Type().Name == "Fraction" {
		r, ok := decimalCmpFraction(exec, a.dec, b, int(val.CmpLTE))
		if ok {
			return r
		}
	}
	return val.NotImplementedVal()
}

func decimalGtFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	a, _ := asDecimal(args[0])
	b := args[1]
	if _, ok := asDecimal(b); ok {
		return decimalRichCompareSlot(exec, args[0], args[1], int(val.CmpGT))
	}
	if b.IsInt64() || b.IsBool() || b.Type() == val.BigIntType || b.IsFloat64() {
		return decimalRichCompareSlot(exec, args[0], args[1], int(val.CmpGT))
	}
	if b.Type() != nil && b.Type().Name == "Fraction" {
		r, ok := decimalCmpFraction(exec, a.dec, b, int(val.CmpGT))
		if ok {
			return r
		}
	}
	return val.NotImplementedVal()
}

func decimalGeFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	a, _ := asDecimal(args[0])
	b := args[1]
	if _, ok := asDecimal(b); ok {
		return decimalRichCompareSlot(exec, args[0], args[1], int(val.CmpGTE))
	}
	if b.IsInt64() || b.IsBool() || b.Type() == val.BigIntType || b.IsFloat64() {
		return decimalRichCompareSlot(exec, args[0], args[1], int(val.CmpGTE))
	}
	if b.Type() != nil && b.Type().Name == "Fraction" {
		r, ok := decimalCmpFraction(exec, a.dec, b, int(val.CmpGTE))
		if ok {
			return r
		}
	}
	return val.NotImplementedVal()
}
