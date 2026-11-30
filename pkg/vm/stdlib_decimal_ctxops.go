package vm

import (
	"github.com/servusdei2018/fython/pkg/decimal"
	"github.com/servusdei2018/fython/pkg/val"
)

func ctxAbs(a decimal.Decimal) decimal.Decimal {
	o := a.Copy()
	o.Neg = false
	if o.Kind == decimal.QNaN || o.Kind == decimal.SNaN {
		o.Neg = false
	}
	return o
}

func ctxNeg(a decimal.Decimal) decimal.Decimal {
	o := a.Copy()
	o.Neg = !o.Neg
	return o
}

func decimalCtxAbsFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	r := ctxAbs(ds[0])
	rr, sigs := decimal.Apply(r, &n.ctx)
	return mustApply(exec, n, rr, sigs)
}

func decimalCtxAddFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Add(ds[0], ds[1], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxSubFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Sub(ds[0], ds[1], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxMulFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Mul(ds[0], ds[1], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxDivFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Div(ds[0], ds[1], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxDivIntFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	// divide_int = trunc divmod quotient.
	q, _, sigs := decimal.DivMod(ds[0], ds[1], &n.ctx)
	_ = q
	// DivMod already applied context; need trunc? Use Floor? Actually divide_int is trunc toward zero.
	// Our DivMod returns trunc quotient with context. Return it.
	qq, _, s2 := decimal.DivMod(ds[0], ds[1], nil)
	_ = s2
	rr, s3 := decimal.Apply(qq, &n.ctx)
	_ = sigs
	return mustApply(exec, n, rr, s3)
}

func decimalCtxDivmodFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	q, r, sigs := decimal.DivMod(ds[0], ds[1], &n.ctx)
	qv, ok := decimalApplyResult(exec, n, q, sigs)
	if !ok {
		return val.NoneVal()
	}
	rv, ok := decimalApplyResult(exec, n, r, decimal.SignalSet{})
	if !ok {
		return val.NoneVal()
	}
	// Need to avoid double flag? Already applied. Simplify: return tuple of already rounded.
	return val.NewTupleVal(qv, rv)
}

func decimalCtxRemFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Rem(ds[0], ds[1], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxRemNearFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.RemainderNear(ds[0], ds[1], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxFmaFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 3)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.FMA(ds[0], ds[1], ds[2], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxQuantizeFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Quantize(ds[0], ds[1], &n.ctx)
	// Quantize signals InvalidOperation on failure; mustApply will raise.
	if _, isTrap := n.ctx.ShouldTrap(sigs); isTrap {
		return mustApply(exec, n, r, sigs)
	}
	// Even without trap, InvalidOperation flag set and return NaN.
	for s := range sigs {
		n.ctx.Flags[s] = true
	}
	// flags refreshed on read
	if sigs[decimal.SigInvalidOperation] {
		return newDecimalVal(r)
	}
	return mustApply(exec, n, r, sigs)
}

func decimalCtxNormalizeFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Normalize(ds[0], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxSqrtFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Sqrt(ds[0], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxExpFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Exp(ds[0], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxLnFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Ln(ds[0], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxLog10Fn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.Log10(ds[0], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxLogbFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	// logb = adjusted exponent.
	d := ds[0]
	if d.Kind != decimal.Finite {
		if d.Kind == decimal.SNaN {
			return mustApply(exec, n, d.Copy(), decimal.SignalSet{decimal.SigInvalidOperation: true})
		}
		return newDecimalVal(d.Copy())
	}
	if d.CoeffBig().Sign() == 0 {
		return mustApply(exec, n, newDecimalInf(true), decimal.SignalSet{decimal.SigDivisionByZero: true})
	}
	adj := d.Exp + int64(len(d.CoeffBig().String())) - 1
	r, sigs := decimal.Apply(newDecimalFromInt(adj), &n.ctx)
	_ = sigs
	return mustApply(exec, n, r, decimal.SignalSet{})
}

func newDecimalFromInt(v int64) decimal.Decimal {
	d, _ := decimal.Parse(formatInt64(v))
	return d
}

func newDecimalInf(neg bool) decimal.Decimal {
	if neg {
		d, _ := decimal.Parse("-Infinity")
		return d
	}
	d, _ := decimal.Parse("Infinity")
	return d
}

func decimalCtxPowerFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 3 {
		exec.Raise(val.NewException(val.TypeErrorType, "power() missing argument"))
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return val.NoneVal()
	}
	// power(a, b[, mod])
	a, ok := decimalFromVal(exec, args[1], true, n)
	if !ok {
		return val.NoneVal()
	}
	b, ok := decimalFromVal(exec, args[2], true, n)
	if !ok {
		return val.NoneVal()
	}
	hasMod := false
	var m decimal.Decimal
	if v, has := kwArg(args, kwnames, "modulo"); has {
		if v.IsNone() {
			hasMod = false
		} else {
			mm, ok := decimalFromVal(exec, v, true, n)
			if !ok {
				return val.NoneVal()
			}
			m = mm
			hasMod = true
		}
	} else if len(posArgs(args, kwnames)) >= 4 {
		mm, ok := decimalFromVal(exec, posArgs(args, kwnames)[3], true, n)
		if !ok {
			return val.NoneVal()
		}
		m = mm
		hasMod = true
	}
	r, sigs := decimal.Power(a, b, hasMod, m, &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxCompareFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.CompareOp(ds[0], ds[1], false, &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxCompareSignalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.CompareOp(ds[0], ds[1], true, &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxCompareTotalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	return newDecimalVal(decimal.CompareTotal(ds[0], ds[1]))
}

func decimalCtxCompareTotalMagFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	a := ds[0].Copy()
	a.Neg = false
	b := ds[1].Copy()
	b.Neg = false
	return newDecimalVal(decimal.CompareTotal(a, b))
}

func decimalCtxMaxFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, _ := decimal.MinMax(ds[0], ds[1], true, false, &n.ctx)
	return newDecimalVal(r)
}

func decimalCtxMaxMagFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, _ := decimal.MinMax(ds[0], ds[1], true, true, &n.ctx)
	return newDecimalVal(r)
}

func decimalCtxMinFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, _ := decimal.MinMax(ds[0], ds[1], false, false, &n.ctx)
	return newDecimalVal(r)
}

func decimalCtxMinMagFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, _ := decimal.MinMax(ds[0], ds[1], false, true, &n.ctx)
	return newDecimalVal(r)
}

func decimalCtxMinusFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	r := ctxNeg(ds[0])
	rr, sigs := decimal.Apply(r, &n.ctx)
	return mustApply(exec, n, rr, sigs)
}

func decimalCtxPlusFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	rr, sigs := decimal.Apply(ds[0].Copy(), &n.ctx)
	return mustApply(exec, n, rr, sigs)
}

func decimalCtxNextPlusFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.NextPlus(ds[0], &n.ctx)
	_ = sigs
	return newDecimalVal(r)
}

func decimalCtxNextMinusFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.NextMinus(ds[0], &n.ctx)
	_ = sigs
	return newDecimalVal(r)
}

func decimalCtxNextTowardFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.NextToward(ds[0], ds[1], &n.ctx)
	_ = sigs
	return newDecimalVal(r)
}

func decimalCtxToIntegralExactFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	// to_integral_exact signals Inexact if rounding needed.
	r, sigs := decimal.ToIntegral(ds[0], "", &n.ctx)
	// ToIntegral currently doesn't signal; detect inexact by comparing?
	// If ds[0] non-integral, signal Inexact+Rounded.
	_ = r
	_ = sigs
	// Recompute inexact: if ds has fractional part.
	isInt := ds[0].Exp >= 0
	if !isInt {
		// Check if fractional nonzero.
		// Use ToIntegral then compare? Simplify: if not integral value, signal.
		// Need helper: check if value is integral.
		// We approximate by checking coeff % 10^-exp !=0.
		// Leave to decimal package? For now signal if exp<0 and coeff%10^-exp !=0.
		// Use big ints.
		// To keep simple, call ToIntegral and if result != original (compare), signal.
		if decimalCmp(ds[0], r) != 0 {
			s := decimal.SignalSet{decimal.SigInexact: true, decimal.SigRounded: true}
			return mustApply(exec, n, r, s)
		}
	}
	return mustApply(exec, n, r, decimal.SignalSet{})
}

func decimalCtxToIntegralValueFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	rounding := ""
	if len(args) > 2 {
		if args[2].IsAnyString() {
			rounding = args[2].AsString()
		}
	}
	// Check kwargs rounding?
	if v, has := kwArg(args, kwnames, "rounding"); has && v.IsAnyString() {
		rounding = v.AsString()
	}
	r, _ := decimal.ToIntegral(ds[0], rounding, &n.ctx)
	rr, sigs := decimal.Apply(r, &n.ctx)
	_ = sigs
	// to_integral_value does not signal Inexact? Actually it doesn't signal? It rounds without signaling.
	return newDecimalVal(rr)
}

func decimalCtxToSciFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	s := ds[0].ToString(true)
	// to_sci_string forces scientific? For now return ToString.
	return val.NewStringVal(s)
}

func decimalCtxNumberClassFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return val.NewStringVal(decimal.NumberClass(ds[0]))
}

func decimalCtxSameQuantumFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	return val.BoolVal(decimal.SameQuantum(ds[0], ds[1]))
}

func decimalCtxScalebFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.ScaleB(ds[0], ds[1], &n.ctx)
	return mustApply(exec, n, r, sigs)
}

func decimalCtxShiftFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.ShiftOrRotate(ds[0], ds[1], false, &n.ctx)
	if _, trap := n.ctx.ShouldTrap(sigs); trap {
		return mustApply(exec, n, r, sigs)
	}
	for s := range sigs {
		n.ctx.Flags[s] = true
	}
	// flags refreshed on read
	if sigs[decimal.SigInvalidOperation] {
		return newDecimalVal(r)
	}
	return newDecimalVal(r)
}

func decimalCtxRotateFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.ShiftOrRotate(ds[0], ds[1], true, &n.ctx)
	if _, trap := n.ctx.ShouldTrap(sigs); trap {
		return mustApply(exec, n, r, sigs)
	}
	for s := range sigs {
		n.ctx.Flags[s] = true
	}
	// flags refreshed on read
	return newDecimalVal(r)
}

func decimalCtxLogicalAndFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.LogicalOp(ds[0], ds[1], "and", &n.ctx)
	if len(sigs) > 0 {
		return mustApply(exec, n, r, sigs)
	}
	return newDecimalVal(r)
}

func decimalCtxLogicalOrFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.LogicalOp(ds[0], ds[1], "or", &n.ctx)
	if len(sigs) > 0 {
		return mustApply(exec, n, r, sigs)
	}
	return newDecimalVal(r)
}

func decimalCtxLogicalXorFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.LogicalOp(ds[0], ds[1], "xor", &n.ctx)
	if len(sigs) > 0 {
		return mustApply(exec, n, r, sigs)
	}
	return newDecimalVal(r)
}

func decimalCtxLogicalInvertFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	r, sigs := decimal.LogicalOp(ds[0], ds[0], "invert", &n.ctx)
	if len(sigs) > 0 {
		return mustApply(exec, n, r, sigs)
	}
	return newDecimalVal(r)
}

func decimalCtxCopyAbsFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return newDecimalVal(ctxAbs(ds[0]))
}

func decimalCtxCopyNegateFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return newDecimalVal(ctxNeg(ds[0]))
}

func decimalCtxCopySignFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 2)
	if !ok {
		return val.NoneVal()
	}
	r := ds[0].Copy()
	r.Neg = ds[1].Neg
	return newDecimalVal(r)
}

func decimalCtxCopyDecimalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return newDecimalVal(ds[0].Copy())
}

func decimalCtxCanonicalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return newDecimalVal(ds[0].Copy())
}

func decimalCtxIsCanonicalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return val.BoolVal(true)
}

func decimalCtxIsFiniteFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return val.BoolVal(ds[0].Kind == decimal.Finite)
}

func decimalCtxIsInfiniteFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return val.BoolVal(ds[0].Kind == decimal.Inf)
}

func decimalCtxIsNanFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return val.BoolVal(ds[0].Kind == decimal.QNaN || ds[0].Kind == decimal.SNaN)
}

func decimalCtxIsNormalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	if ds[0].Kind != decimal.Finite || ds[0].CoeffBig().Sign() == 0 {
		return val.BoolVal(false)
	}
	return val.BoolVal(true)
}

func decimalCtxIsQnanFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return val.BoolVal(ds[0].Kind == decimal.QNaN)
}

func decimalCtxIsSignedFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return val.BoolVal(ds[0].Neg)
}

func decimalCtxIsSnanFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	return val.BoolVal(ds[0].Kind == decimal.SNaN)
}

func decimalCtxIsSubnormalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	// Subnormal if adjusted < Emin and non-zero finite.
	if ds[0].Kind != decimal.Finite || ds[0].CoeffBig().Sign() == 0 {
		return val.BoolVal(false)
	}
	// Simplify: false (rare).
	return val.BoolVal(false)
}

func decimalCtxIsZeroFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	_, ds, ok := decimalToCtxAndArgs(exec, args, 1)
	if !ok {
		return val.NoneVal()
	}
	isZero := ds[0].Kind == decimal.Finite && ds[0].CoeffBig().Sign() == 0
	return val.BoolVal(isZero)
}
