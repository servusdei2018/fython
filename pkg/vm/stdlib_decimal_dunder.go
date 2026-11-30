package vm

import (
	"github.com/servusdei2018/fython/pkg/decimal"
	"github.com/servusdei2018/fython/pkg/val"
)

func decimalOperand(exec *val.ExecContext, other val.Value, ctxN *decimalCtxNative) (decimal.Decimal, bool, bool) {
	// Returns (dec, isDecimalOrInt, ok). isDecimalOrInt true if other is Decimal/int/bool/BigInt (allowed for arithmetic).
	// For float/Fraction, return (zero, false, true) to signal NotImplemented (ok true but not allowed).
	if n, ok := asDecimal(other); ok {
		return n.dec.Copy(), true, true
	}
	if other.IsBool() || other.IsInt64() || other.Type() == val.BigIntType {
		d, ok := decimalFromIntVal(other)
		if !ok {
			return decimal.Decimal{}, false, false
		}
		return d, true, true
	}
	if other.IsFloat64() || (other.Type() != nil && other.Type().Name == "Fraction") {
		return decimal.Decimal{}, false, true
	}
	return decimal.Decimal{}, false, false
}

func decimalBinop(exec *val.ExecContext, a, b val.Value, op func(x, y decimal.Decimal, ctx *decimal.Context) (decimal.Decimal, decimal.SignalSet)) val.Value {
	an, ok := asDecimal(a)
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	bd, allowed, ok := decimalOperand(exec, b, ctxN)
	if !ok {
		return val.NotImplementedVal()
	}
	if !allowed {
		return val.NotImplementedVal()
	}
	_ = an
	r, sigs := op(an.dec, bd, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalDunderAdd(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	return decimalBinop(exec, args[0], args[1], decimal.Add)
}

func decimalDunderRAdd(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	// __radd__(self, other): self (args[0]) is the right-hand Decimal, other
	// (args[1]) is the left operand. decimalBinop requires its first operand to
	// be the Decimal, so pass self first; addition is commutative.
	return decimalBinop(exec, args[0], args[1], decimal.Add)
}

func decimalDunderSub(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	return decimalBinop(exec, args[0], args[1], decimal.Sub)
}

func decimalDunderRSub(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	// other - self
	an, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	bd, allowed, ok := decimalOperand(exec, args[1], ctxN)
	if !ok {
		return val.NotImplementedVal()
	}
	if !allowed {
		return val.NotImplementedVal()
	}
	r, sigs := decimal.Sub(bd, an.dec, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalDunderMul(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	return decimalBinop(exec, args[0], args[1], decimal.Mul)
}

func decimalDunderRMul(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	return decimalBinop(exec, args[0], args[1], decimal.Mul)
}

func decimalDunderDiv(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	return decimalBinop(exec, args[0], args[1], decimal.Div)
}

func decimalDunderRDiv(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	an, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	bd, allowed, ok := decimalOperand(exec, args[1], ctxN)
	if !ok || !allowed {
		return val.NotImplementedVal()
	}
	r, sigs := decimal.Div(bd, an.dec, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalDunderFloorDiv(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	return decimalBinop(exec, args[0], args[1], decimal.FloorDiv)
}

func decimalDunderRFloorDiv(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	an, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	bd, allowed, ok := decimalOperand(exec, args[1], ctxN)
	if !ok || !allowed {
		return val.NotImplementedVal()
	}
	r, sigs := decimal.FloorDiv(bd, an.dec, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalDunderMod(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	return decimalBinop(exec, args[0], args[1], decimal.Rem)
}

func decimalDunderRMod(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	an, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	bd, allowed, ok := decimalOperand(exec, args[1], ctxN)
	if !ok || !allowed {
		return val.NotImplementedVal()
	}
	r, sigs := decimal.Rem(bd, an.dec, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalDunderDivmod(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	an, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	bd, allowed, ok := decimalOperand(exec, args[1], ctxN)
	if !ok || !allowed {
		return val.NotImplementedVal()
	}
	q, r, sigs := decimal.DivMod(an.dec, bd, ctx)
	qv, ok := decimalApplyResult(exec, ctxN, q, sigs)
	if !ok {
		return val.NoneVal()
	}
	rv, ok := decimalApplyResult(exec, ctxN, r, decimal.SignalSet(0))
	if !ok {
		return val.NoneVal()
	}
	return val.NewTupleVal(qv, rv)
}

func decimalDunderRDivmod(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	// __rdivmod__(self, other): self (args[0]) is the right-hand Decimal, other
	// (args[1]) is the left operand. Compute divmod(other, self) with truncated
	// divide-integer semantics.
	an, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	bd, allowed, ok := decimalOperand(exec, args[1], ctxN)
	if !ok || !allowed {
		return val.NotImplementedVal()
	}
	q, r, sigs := decimal.DivMod(bd, an.dec, ctx)
	qv, ok := decimalApplyResult(exec, ctxN, q, sigs)
	if !ok {
		return val.NoneVal()
	}
	rv, ok := decimalApplyResult(exec, ctxN, r, decimal.SignalSet(0))
	if !ok {
		return val.NoneVal()
	}
	return val.NewTupleVal(qv, rv)
}

func decimalDunderPow(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	an, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	pa := posArgs(args, kwnames)
	// pow(a, b[, mod])
	var bval val.Value
	var modVal val.Value
	hasMod := false
	if len(pa) >= 3 && !pa[2].IsNone() {
		bval = pa[1]
		modVal = pa[2]
		hasMod = true
	} else if v, has := kwArg(args, kwnames, "modulo"); has && !v.IsNone() {
		bval = pa[1]
		modVal = v
		hasMod = true
	} else {
		bval = pa[1]
	}
	bd, allowed, ok := decimalOperand(exec, bval, ctxN)
	if !ok || !allowed {
		return val.NotImplementedVal()
	}
	if hasMod {
		md, allowed2, ok2 := decimalOperand(exec, modVal, ctxN)
		if !ok2 || !allowed2 {
			return val.NotImplementedVal()
		}
		r, sigs := decimal.Power(an.dec, bd, true, md, ctx)
		return mustApply(exec, ctxN, r, sigs)
	}
	r, sigs := decimal.Power(an.dec, bd, false, decimal.Decimal{}, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalDunderRPow(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NotImplementedVal()
	}
	an, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	bd, allowed, ok := decimalOperand(exec, args[1], ctxN)
	if !ok || !allowed {
		return val.NotImplementedVal()
	}
	r, sigs := decimal.Power(bd, an.dec, false, decimal.Decimal{}, ctx)
	return mustApply(exec, ctxN, r, sigs)
}

func decimalNegFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	r := ctxNeg(n.dec)
	rr, sigs := decimal.Apply(r, ctx)
	return mustApply(exec, ctxN, rr, sigs)
}

func decimalPosFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	rr, sigs := decimal.Apply(n.dec.Copy(), ctx)
	return mustApply(exec, ctxN, rr, sigs)
}

func decimalAbsFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimal(args[0])
	if !ok {
		return val.NotImplementedVal()
	}
	ctxN, ctx := decimalActiveCtx(exec)
	rr, sigs := decimal.Apply(ctxAbs(n.dec), ctx)
	return mustApply(exec, ctxN, rr, sigs)
}
