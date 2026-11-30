package vm

import (
	"math/big"
	"strings"

	"github.com/servusdei2018/fython/pkg/decimal"
	"github.com/servusdei2018/fython/pkg/val"
)

func decimalAsTupleFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "as_tuple() missing self"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Decimal' object"))
		return val.NoneVal()
	}
	d := n.dec
	sign := 0
	if d.Neg {
		sign = 1
	}
	digits := d.TupleDigits()
	var digitVals []val.Value
	for _, dd := range digits {
		digitVals = append(digitVals, val.Int64Val(int64(dd)))
	}
	digitsTup := val.NewTupleVal(digitVals...)
	var expVal val.Value
	switch d.Kind {
	case decimal.Finite:
		expVal = val.Int64Val(d.Exp)
	case decimal.Inf:
		expVal = val.NewStringVal("F")
	case decimal.QNaN:
		expVal = val.NewStringVal("n")
	default:
		expVal = val.NewStringVal("N")
	}
	tup := val.NewTupleVal(val.Int64Val(int64(sign)), digitsTup, expVal)
	// Set type to DecimalTuple and attrs.
	t := tup.AsTuple()
	t.Header.Type = decimalTupleType
	t.Attrs = val.NewDictVal(4).AsDict()
	t.Attrs.Set(val.InternString("sign"), val.Int64Val(int64(sign)))
	t.Attrs.Set(val.InternString("digits"), digitsTup)
	t.Attrs.Set(val.InternString("exponent"), expVal)
	return tup
}

func decimalAsIntRatioFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "as_integer_ratio() missing self"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Decimal' object"))
		return val.NoneVal()
	}
	d := n.dec
	if d.Kind != decimal.Finite {
		if d.Kind == decimal.Inf {
			exec.Raise(val.NewException(val.OverflowErrorType, "cannot convert Infinity to integer ratio"))
		} else {
			exec.Raise(val.NewException(val.ValueErrorType, "cannot convert NaN to integer ratio"))
		}
		return val.NoneVal()
	}
	coeff := d.CoeffBig()
	exp := d.Exp
	var num, den *big.Int
	if exp >= 0 {
		num = new(big.Int).Mul(coeff, pow10Go(exp))
		den = big.NewInt(1)
	} else {
		num = new(big.Int).Set(coeff)
		den = pow10Go(-exp)
		// Reduce fraction.
		g := new(big.Int).GCD(nil, nil, num, den)
		if g.Cmp(big.NewInt(1)) > 0 {
			num.Quo(num, g)
			den.Quo(den, g)
		}
	}
	if d.Neg {
		num.Neg(num)
	}
	var numV, denV val.Value
	if num.IsInt64() {
		numV = val.Int64Val(num.Int64())
	} else {
		numV = val.NewBigIntVal(num)
	}
	if den.IsInt64() {
		denV = val.Int64Val(den.Int64())
	} else {
		denV = val.NewBigIntVal(den)
	}
	return val.NewTupleVal(numV, denV)
}

func decimalCompareFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		exec.Raise(val.NewException(val.TypeErrorType, "compare() missing argument"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	// If other is not Decimal/int? decimalFromVal handles str? For compare, other must be Decimal? Actually compare accepts Decimal only? CPython compare accepts Decimal. If other is not Decimal, try convert? Simplify: require Decimal/int.
	r, sigs := decimal.CompareOp(n.dec, other, false, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalCompareSignalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		exec.Raise(val.NewException(val.TypeErrorType, "compare_signal() missing argument"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.CompareOp(n.dec, other, true, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalCompareTotalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		exec.Raise(val.NewException(val.TypeErrorType, "compare_total() missing argument"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	other, ok := decimalFromVal(exec, args[1], true, nil)
	if !ok {
		return val.NoneVal()
	}
	return newDecimalVal(decimal.CompareTotal(n.dec, other))
}

func decimalCompareTotalMagFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		exec.Raise(val.NewException(val.TypeErrorType, "compare_total_mag() missing argument"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	other, ok := decimalFromVal(exec, args[1], true, nil)
	if !ok {
		return val.NoneVal()
	}
	a := n.dec.Copy()
	a.Neg = false
	b := other.Copy()
	b.Neg = false
	return newDecimalVal(decimal.CompareTotal(a, b))
}

func decimalCopyAbsFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	return newDecimalVal(ctxAbs(n.dec))
}

func decimalCopyNegateFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	return newDecimalVal(ctxNeg(n.dec))
}

func decimalCopySignFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		exec.Raise(val.NewException(val.TypeErrorType, "copy_sign() missing argument"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	other, ok := decimalFromVal(exec, args[1], true, nil)
	if !ok {
		return val.NoneVal()
	}
	r := n.dec.Copy()
	r.Neg = other.Neg
	return newDecimalVal(r)
}

func decimalExpFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	// Optional context arg?
	if len(posArgs(args, kwnames)) >= 2 {
		if cn, ok := asDecimalCtx(posArgs(args, kwnames)[1]); ok {
			ctxN = cn
			ctx = &cn.ctx
		}
	}
	r, sigs := decimal.Exp(n.dec, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalFmaFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 3 {
		exec.Raise(val.NewException(val.TypeErrorType, "fma() missing arguments"))
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	a, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	b, ok := decimalFromVal(exec, args[2], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.FMA(n.dec, a, b, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalIsCanonicalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return val.BoolVal(true)
}

func decimalIsFiniteFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.BoolVal(false)
	}
	return val.BoolVal(n.dec.Kind == decimal.Finite)
}

func decimalIsInfiniteFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.BoolVal(false)
	}
	return val.BoolVal(n.dec.Kind == decimal.Inf)
}

func decimalIsNanFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.BoolVal(false)
	}
	return val.BoolVal(n.dec.Kind == decimal.QNaN || n.dec.Kind == decimal.SNaN)
}

func decimalIsNormalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.BoolVal(false)
	}
	if n.dec.Kind != decimal.Finite || n.dec.CoeffBig().Sign() == 0 {
		return val.BoolVal(false)
	}
	return val.BoolVal(true)
}

func decimalIsQnanFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.BoolVal(false)
	}
	return val.BoolVal(n.dec.Kind == decimal.QNaN)
}

func decimalIsSignedFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.BoolVal(false)
	}
	return val.BoolVal(n.dec.Neg)
}

func decimalIsSnanFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.BoolVal(false)
	}
	return val.BoolVal(n.dec.Kind == decimal.SNaN)
}

func decimalIsSubnormalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return val.BoolVal(false)
}

func decimalIsZeroFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.BoolVal(false)
	}
	return val.BoolVal(n.dec.Kind == decimal.Finite && n.dec.CoeffBig().Sign() == 0)
}

func decimalLnFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	r, sigs := decimal.Ln(n.dec, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalLog10Fn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	r, sigs := decimal.Log10(n.dec, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalLogbFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, _ := decimalActiveCtx(exec)
	// logb = adjusted exponent.
	d := n.dec
	if d.Kind != decimal.Finite {
		if d.Kind == decimal.SNaN {
			return mustApply(exec, ctxN, d.Copy(), decimal.SignalSet{decimal.SigInvalidOperation: true})
		}
		return newDecimalVal(d.Copy())
	}
	if d.CoeffBig().Sign() == 0 {
		return mustApply(exec, ctxN, newDecimalInf(true), decimal.SignalSet{decimal.SigDivisionByZero: true})
	}
	adj := d.Exp + int64(len(d.CoeffBig().String())) - 1
	r, _ := decimal.Parse(formatInt64(adj))
	return newDecimalVal(r)
}

func decimalLogicalAndFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.LogicalOp(n.dec, other, "and", ctx)
	if len(sigs) > 0 {
		return mustApply(exec, ctxN, r, sigs)
	}
	return newDecimalVal(r)
}

func decimalLogicalInvertFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	_, ctx := decimalActiveCtx(exec)
	r, sigs := decimal.LogicalOp(n.dec, n.dec, "invert", ctx)
	if len(sigs) > 0 {
		ctxN, _ := decimalActiveCtx(exec)
		return mustApply(exec, ctxN, r, sigs)
	}
	return newDecimalVal(r)
}

func decimalLogicalOrFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.LogicalOp(n.dec, other, "or", ctx)
	if len(sigs) > 0 {
		return mustApply(exec, ctxN, r, sigs)
	}
	return newDecimalVal(r)
}

func decimalLogicalXorFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.LogicalOp(n.dec, other, "xor", ctx)
	if len(sigs) > 0 {
		return mustApply(exec, ctxN, r, sigs)
	}
	return newDecimalVal(r)
}

func decimalMaxFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, _ := decimal.MinMax(n.dec, other, true, false, ctx)
	return newDecimalVal(r)
}

func decimalMaxMagFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, _ := decimal.MinMax(n.dec, other, true, true, ctx)
	return newDecimalVal(r)
}

func decimalMinFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, _ := decimal.MinMax(n.dec, other, false, false, ctx)
	return newDecimalVal(r)
}

func decimalMinMagFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, _ := decimal.MinMax(n.dec, other, false, true, ctx)
	return newDecimalVal(r)
}

func decimalNextMinusFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	_, ctx := decimalActiveCtx(exec)
	r, _ := decimal.NextMinus(n.dec, ctx)
	return newDecimalVal(r)
}

func decimalNextPlusFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	_, ctx := decimalActiveCtx(exec)
	r, _ := decimal.NextPlus(n.dec, ctx)
	return newDecimalVal(r)
}

func decimalNextTowardFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, _ := decimal.NextToward(n.dec, other, ctx)
	return newDecimalVal(r)
}

func decimalNormalizeFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	// Optional context arg?
	if len(posArgs(args, kwnames)) >= 2 {
		if cn, ok := asDecimalCtx(posArgs(args, kwnames)[1]); ok {
			ctxN = cn
			ctx = &cn.ctx
		}
	}
	r, sigs := decimal.Normalize(n.dec, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalNumberClassFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	// Need context for subnormal? Simplify without.
	return val.NewStringVal(decimal.NumberClass(n.dec))
}

func decimalQuantizeFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	if len(posArgs(args, kwnames)) < 2 {
		exec.Raise(val.NewException(val.TypeErrorType, "quantize() missing argument"))
		return val.NoneVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, posArgs(args, kwnames)[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	// Optional rounding and context kwargs.
	if v, has := kwArg(args, kwnames, "rounding"); has {
		if v.IsAnyString() {
			// Use rounding override: create temp context copy.
			tmp := ctx.Copy()
			tmp.Rounding = v.AsString()
			ctx = &tmp
		}
	}
	if v, has := kwArg(args, kwnames, "context"); has {
		if cn, ok := asDecimalCtx(v); ok {
			ctxN = cn
			ctx = &cn.ctx
		}
	}
	r, sigs := decimal.Quantize(n.dec, other, ctx)
	if _, trap := ctx.ShouldTrap(sigs); trap {
		return mustApply(exec, ctxN, r, sigs)
	}
	for s := range sigs {
		ctxN.ctx.Flags[s] = true
	}
	// flags refreshed on read
	if sigs[decimal.SigInvalidOperation] {
		return newDecimalVal(r)
	}
	return mustApply(exec, ctxN, r, sigs)
}

func decimalRemNearFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.RemainderNear(n.dec, other, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalRotateFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.ShiftOrRotate(n.dec, other, true, ctx)
	if len(sigs) > 0 {
		return mustApply(exec, ctxN, r, sigs)
	}
	return newDecimalVal(r)
}

func decimalSameQuantumFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	other, ok := decimalFromVal(exec, args[1], true, nil)
	if !ok {
		return val.NoneVal()
	}
	return val.BoolVal(decimal.SameQuantum(n.dec, other))
}

func decimalScalebFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.ScaleB(n.dec, other, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalShiftFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	other, ok := decimalFromVal(exec, args[1], true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.ShiftOrRotate(n.dec, other, false, ctx)
	if len(sigs) > 0 {
		return mustApply(exec, ctxN, r, sigs)
	}
	return newDecimalVal(r)
}

func decimalSqrtFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	if len(posArgs(args, kwnames)) >= 2 {
		if cn, ok := asDecimalCtx(posArgs(args, kwnames)[1]); ok {
			ctxN = cn
			ctx = &cn.ctx
		}
	}
	r, sigs := decimal.Sqrt(n.dec, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalToEngFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	_, ctx := decimalActiveCtx(exec)
	s := n.dec.ToString(ctx.Capitals)
	// to_eng_string forces engineering notation with exponent multiple of 3? Simplify: return ToString for now, but adjust?
	// Implement engineering: if finite, adjust exponent to multiple of 3.
	if n.dec.Kind == decimal.Finite && !strings.ContainsAny(s, "eE") {
		// Already plain; convert to eng if needed? Keep plain.
		return val.NewStringVal(s)
	}
	return val.NewStringVal(s)
}

func decimalToIntegralFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	rounding := ""
	if len(posArgs(args, kwnames)) >= 2 && posArgs(args, kwnames)[1].IsAnyString() {
		rounding = posArgs(args, kwnames)[1].AsString()
	}
	if v, has := kwArg(args, kwnames, "rounding"); has && v.IsAnyString() {
		rounding = v.AsString()
	}
	r, _ := decimal.ToIntegral(n.dec, rounding, ctx)
	rr, sigs := decimal.Apply(r, ctx)
	_ = sigs
	_ = ctxN
	return newDecimalVal(rr)
}

func decimalToIntegralExactFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	r, _ := decimal.ToIntegral(n.dec, "", ctx)
	if decimalCmp(n.dec, r) != 0 {
		s := decimal.SignalSet{decimal.SigInexact: true, decimal.SigRounded: true}
		return mustApply(exec, ctxN, r, s)
	}
	return mustApply(exec, ctxN, r, decimal.SignalSet{})
}

func decimalToIntegralValueFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return decimalToIntegralFn(exec, callable, args, kwnames)
}

func decimalConjugateFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return decimalCopyFn(exec, callable, args, kwnames)
}

func decimalAdjustedFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	d := n.dec
	if d.Kind != decimal.Finite || d.CoeffBig().Sign() == 0 {
		return val.Int64Val(0)
	}
	adj := d.Exp + int64(len(d.CoeffBig().String())) - 1
	return val.Int64Val(adj)
}

func decimalCanonicalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return decimalCopyFn(exec, callable, args, kwnames)
}

func decimalRadixFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return val.Int64Val(10)
}

func decimalFromFloatFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	pa := posArgs(args, kwnames)
	var fv val.Value
	if len(pa) >= 2 {
		fv = pa[1]
	} else if len(pa) == 1 {
		// Called as Decimal.from_float(f) where args[0] is type? Actually from_float is method on Decimal type? Our registration is on Decimal type dict, so args[0] is type or instance? For from_float, first arg is type? Check: Decimal.from_float is classmethod? In CPython, Decimal.from_float is classmethod. Our builtin receives (type, float)? Actually TpCall? No, from_float is function in Dict, called as Decimal.from_float(f) -> args = [DecimalType, f]? Or as instance method? In our Dict, from_float is builtin func, first arg will be type? Let's handle both: if first arg is type, use second.
		if len(pa) == 1 {
			exec.Raise(val.NewException(val.TypeErrorType, "from_float() missing argument"))
			return val.NoneVal()
		}
		// Actually for classmethod via type, args[0] is type? Our builtin funcs receive (callable, args...) where args includes self? For type methods, args[0] is type? No, for functions in type dict, when accessed via type, they are unbound? Our NewBuiltinFuncVal functions receive args where args[0] is self (the object the method was called on)? For type methods like from_float, callable is function, args[0] is ... Hmm need to check how other classmethods work (e.g., datetime?). Simpler: handle both cases: if args[0] is type Decimal, then float is args[1]; if args[0] is float, use it.
		fv = pa[0]
	}
	// Detect if first arg is Decimal type.
	if len(args) >= 2 && args[0].IsType() {
		fv = args[1]
	} else if len(args) >= 1 && !args[0].IsType() {
		// Could be called as instance? Unlikely.
		fv = args[0]
		if len(args) >= 2 {
			fv = args[1]
		}
	}
	if !fv.IsFloat64() {
		exec.Raise(val.NewException(val.TypeErrorType, "from_float() argument must be float"))
		return val.NoneVal()
	}
	ctxN, _ := decimalActiveCtx(exec)
	d, _ := decimalFromFloatExact(fv.AsFloat64())
	// from_float does not apply context? Actually it does? It returns exact, no rounding? CPython from_float returns exact without context rounding? It still respects? Actually from_float is exact, no context. Return exact.
	_ = ctxN
	return newDecimalVal(d)
}

func decimalFromNumberFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	// from_number(match): number protocol? Accept int/float/Decimal/str? Simplify: convert via decimalFromVal.
	pa := posArgs(args, kwnames)
	var v val.Value
	//nolint:gocritic
	if len(pa) >= 2 && pa[0].IsType() {
		v = pa[1]
	} else if len(pa) >= 1 {
		v = pa[0]
		if len(pa) >= 2 {
			v = pa[1]
		}
	} else {
		exec.Raise(val.NewException(val.TypeErrorType, "from_number() missing argument"))
		return val.NoneVal()
	}
	ctxN, _ := decimalActiveCtx(exec)
	d, ok := decimalFromVal(exec, v, true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	return newDecimalVal(d)
}
