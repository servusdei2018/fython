package vm

import (
	"github.com/servusdei2018/fython/pkg/decimal"
	"github.com/servusdei2018/fython/pkg/val"
)

func asDecimal(v val.Value) (*decimalNative, bool) {
	if v.Type() != decimalType {
		return nil, false
	}
	if !v.IsInstance() {
		return nil, false
	}
	n := (*decimalNative)(val.AsPointer(v))
	if n.inst.Header.Type != decimalType {
		return nil, false
	}
	return n, true
}

func asDecimalCtx(v val.Value) (*decimalCtxNative, bool) {
	if v.Type() != decimalCtxType {
		return nil, false
	}
	if !v.IsInstance() {
		return nil, false
	}
	n := (*decimalCtxNative)(val.AsPointer(v))
	if n.inst.Header.Type != decimalCtxType {
		return nil, false
	}
	return n, true
}

func newDecimalVal(d decimal.Decimal) val.Value {
	n := &decimalNative{inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: decimalType}, Shape: decimalType.RootShape}, dec: d}
	return val.ObjectVal(&n.inst.Header)
}

func decimalWrapContext(c decimal.Context) val.Value {
	n := &decimalCtxNative{inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: decimalCtxType}, Shape: decimalCtxType.RootShape}, ctx: c}
	v := val.ObjectVal(&n.inst.Header)
	n.flagsObj = decimalFlagsDict(&n.ctx)
	n.trapsObj = decimalTrapsDict(&n.ctx)
	return v
}

func decimalFlagsDict(c *decimal.Context) val.Value {
	d := val.NewDictVal(16).AsDict()
	decimalEachSig(func(sig decimal.Signal, typ *val.PyType) {
		on := false
		if c.Flags != nil {
			on = c.Flags[sig]
		}
		d.Set(val.TypeVal(typ), val.BoolVal(on))
	})
	return val.ObjectVal(&d.Header)
}

func decimalTrapsDict(c *decimal.Context) val.Value {
	d := val.NewDictVal(16).AsDict()
	decimalEachSig(func(sig decimal.Signal, typ *val.PyType) {
		on := false
		if c.Traps != nil {
			on = c.Traps[sig]
		}
		d.Set(val.TypeVal(typ), val.BoolVal(on))
	})
	return val.ObjectVal(&d.Header)
}

func decimalEachSig(fn func(decimal.Signal, *val.PyType)) {
	fn(decimal.SigClamped, decimalClampedType)
	fn(decimal.SigRounded, decimalRoundedType)
	fn(decimal.SigInexact, decimalInexactType)
	fn(decimal.SigSubnormal, decimalSubnormalType)
	fn(decimal.SigUnderflow, decimalUnderflowType)
	fn(decimal.SigOverflow, decimalOverflowType)
	fn(decimal.SigDivisionByZero, decimalDivByZeroType)
	fn(decimal.SigInvalidOperation, decimalInvalidOpType)
	fn(decimal.SigFloatOperation, decimalFloatOpType)
}

func decimalExcForSig(s decimal.Signal) *val.PyType {
	switch s {
	case decimal.SigClamped:
		return decimalClampedType
	case decimal.SigRounded:
		return decimalRoundedType
	case decimal.SigInexact:
		return decimalInexactType
	case decimal.SigSubnormal:
		return decimalSubnormalType
	case decimal.SigUnderflow:
		return decimalUnderflowType
	case decimal.SigOverflow:
		return decimalOverflowType
	case decimal.SigDivisionByZero:
		return decimalDivByZeroType
	case decimal.SigFloatOperation:
		return decimalFloatOpType
	default:
		return decimalInvalidOpType
	}
}
