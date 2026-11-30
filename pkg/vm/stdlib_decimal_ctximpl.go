package vm

import (
	"github.com/servusdei2018/fython/pkg/decimal"
	"github.com/servusdei2018/fython/pkg/val"
)

func decimalCtxTpCall(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	pa := posArgs(args, kwnames)
	c := decimal.DefaultContext()
	if len(pa) > 0 {
		// Context(prec=..., rounding=..., ...) or copy? First arg may be existing Context? Actually Context() takes kwargs only.
		// If first arg is Context, copy? CPython Context() with no args creates default; with kwargs sets.
		// Handle kwargs below.
		_ = pa
	}
	// Parse kwargs.
	n := &decimalCtxNative{inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: decimalCtxType}, Shape: decimalCtxType.RootShape}, ctx: c}
	w := val.ObjectVal(&n.inst.Header)
	// Apply kwargs via SetAttr logic.
	for _, kn := range kwnames {
		name := kn.AsString()
		v, _ := kwArg(args, kwnames, name)
		if !decimalCtxSetField(exec, n, name, v) {
			return val.NoneVal()
		}
	}
	// Positional prec? CPython Context(prec=None, rounding=None, ...) allows positional? Yes Context(prec=28, ...) but also positional? Actually Context takes kwargs only? Support first positional as prec?
	if len(pa) > 0 {
		// If single positional and it's a Context? Copy? Else treat as prec?
		if len(pa) == 1 {
			if cn, ok := asDecimalCtx(pa[0]); ok {
				n.ctx = cn.ctx.Copy()
			} else if pa[0].IsInt64() || pa[0].IsBool() {
				prec, _ := intOf(exec, pa[0])
				if prec < 1 || prec > 999999999999999999 {
					exec.Raise(val.NewException(val.ValueErrorType, "valid range for prec is 1..MAX_PREC"))
					return val.NoneVal()
				}
				n.ctx.Prec = prec
			} else if !pa[0].IsNone() {
				exec.Raise(val.NewException(val.TypeErrorType, "Context() takes no positional arguments"))
				return val.NoneVal()
			}
		} else {
			exec.Raise(val.NewException(val.TypeErrorType, "Context() takes at most 1 positional argument"))
			return val.NoneVal()
		}
	}
	n.flagsObj = decimalFlagsDict(&n.ctx)
	n.trapsObj = decimalTrapsDict(&n.ctx)
	return w
}

func decimalCtxSetField(exec *val.ExecContext, n *decimalCtxNative, name string, v val.Value) bool {
	switch name {
	case "prec":
		prec, ok := intOf(exec, v)
		if !ok {
			if v.Type() == val.BigIntType {
				bi := val.ToBigInt(v)
				if bi.IsInt64() {
					prec = bi.Int64()
					ok = true
				}
			}
		}
		if !ok {
			exec.Raise(val.NewException(val.TypeErrorType, "prec must be int"))
			return false
		}
		if prec < 1 || prec > 999999999999999999 {
			exec.Raise(val.NewException(val.ValueErrorType, "valid range for prec is 1..MAX_PREC"))
			return false
		}
		n.ctx.Prec = prec
	case "rounding":
		if !v.IsAnyString() {
			exec.Raise(val.NewException(val.TypeErrorType, "rounding must be a string"))
			return false
		}
		s := v.AsString()
		switch s {
		case decimal.RoundCeiling, decimal.RoundDown, decimal.RoundFloor, decimal.RoundHalfDown, decimal.RoundHalfEven, decimal.RoundHalfUp, decimal.RoundUp, decimal.Round05Up:
			n.ctx.Rounding = s
		default:
			exec.Raise(val.NewException(val.ValueErrorType, "invalid rounding mode"))
			return false
		}
	case "Emin":
		e, ok := decimalIntField(exec, v)
		if !ok {
			return false
		}
		n.ctx.Emin = e
	case "Emax":
		e, ok := decimalIntField(exec, v)
		if !ok {
			return false
		}
		n.ctx.Emax = e
	case "capitals":
		n.ctx.Capitals = v.IsTruthy()
	case "clamp":
		// clamp is 0/1 int or bool.
		//nolint:gocritic
		if v.IsBool() {
			n.ctx.Clamp = v.AsBool()
		} else if v.IsInt64() {
			nv := v.AsInt64()
			if nv != 0 && nv != 1 {
				exec.Raise(val.NewException(val.ValueErrorType, "clamp must be 0 or 1"))
				return false
			}
			n.ctx.Clamp = nv == 1
		} else {
			exec.Raise(val.NewException(val.TypeErrorType, "clamp must be 0 or 1"))
			return false
		}
	case "flags":
		// Expect dict mapping signal type -> bool? Or list? In CPython, flags is dict, assignment replaces? Actually Context(flags=[...])? Simplify: if dict, parse; if list, set those true?
		if !decimalParseSignalDict(exec, v, n.ctx.Flags) {
			return false
		}
	case "traps":
		if !decimalParseSignalDict(exec, v, n.ctx.Traps) {
			return false
		}
		// Refresh trapsObj after?
		n.trapsObj = decimalTrapsDict(&n.ctx)
		return true
	default:
		exec.Raise(val.NewException(val.AttributeErrorType, "'Context' object has no attribute '"+name+"'"))
		return false
	}
	// Refresh dict objects for flags/traps? flagsObj/trapsObj are separate dicts; but prec etc don't affect them.
	return true
}

func decimalIntField(exec *val.ExecContext, v val.Value) (int64, bool) {
	if v.IsInt64() || v.IsBool() {
		return v.AsInt64(), true
	}
	if v.Type() == val.BigIntType {
		bi := val.ToBigInt(v)
		if bi.IsInt64() {
			return bi.Int64(), true
		}
		exec.Raise(val.NewException(val.ValueErrorType, "Emin/Emax out of range"))
		return 0, false
	}
	if n, ok := intOf(exec, v); ok {
		return n, true
	}
	exec.Raise(val.NewException(val.TypeErrorType, "Emin/Emax must be int"))
	return 0, false
}

func decimalParseSignalDict(exec *val.ExecContext, v val.Value, out map[decimal.Signal]bool) bool {
	if v.IsDict() {
		d := v.AsDict()
		// Iterate entries: keys are exception types, values bool.
		// Use generic iteration via Items? PyDict has Entries? Use Get for each known type.
		decimalEachSig(func(sig decimal.Signal, typ *val.PyType) {
			k := val.TypeVal(typ)
			if vv, ok := d.Get(k); ok {
				out[sig] = vv.IsTruthy()
			}
		})
		// Also handle ConversionSyntax etc mapping to InvalidOperation?
		// Keys may be ConversionSyntax etc which map to InvalidOperation signal.
		// If those keys present, set InvalidOperation accordingly? Simplify: if any InvalidOperation subtype key present and true, set InvalidOperation true? But CPython treats them separately? Actually flags dict has separate entries for each signal type, including ConversionSyntax? In probe, flags had InvalidOperation, FloatOperation, DivisionByZero, Overflow, Underflow, Subnormal, Inexact, Rounded, Clamped (9 entries). No separate ConversionSyntax entry? Traps had InvalidOperation, DivisionByZero, Overflow. So only 9 signals, not subtypes. Subtypes share InvalidOperation signal. So ignore subtype keys for flags? But user may set flags[ConversionSyntax]=... Should map to InvalidOperation? Implement: check all exception types that map to signal.
		for _, t := range []*val.PyType{decimalConversionType, decimalDivImpossibleType, decimalDivUndefinedType, decimalInvalidCtxType} {
			k := val.TypeVal(t)
			if vv, ok := d.Get(k); ok {
				out[decimal.SigInvalidOperation] = vv.IsTruthy()
			}
		}
		return true
	}
	if v.IsList() || v.IsTuple() {
		// List of types? Not standard. Ignore.
		exec.Raise(val.NewException(val.TypeErrorType, "flags/traps must be dict"))
		return false
	}
	exec.Raise(val.NewException(val.TypeErrorType, "flags/traps must be dict"))
	return false
}

func decimalCtxGetAttr(exec *val.ExecContext, obj, name val.Value) val.Value {
	n, ok := asDecimalCtx(obj)
	if !ok {
		return val.ObjectGetAttr(exec, obj, name)
	}
	if !name.IsAnyString() {
		return val.ObjectGetAttr(exec, obj, name)
	}
	s := name.AsString()
	switch s {
	case "prec":
		return val.Int64Val(n.ctx.Prec)
	case "rounding":
		return val.NewStringVal(n.ctx.Rounding)
	case "Emin":
		return val.Int64Val(n.ctx.Emin)
	case "Emax":
		return val.Int64Val(n.ctx.Emax)
	case "capitals":
		if n.ctx.Capitals {
			return val.Int64Val(1)
		}
		return val.Int64Val(0)
	case "clamp":
		if n.ctx.Clamp {
			return val.Int64Val(1)
		}
		return val.Int64Val(0)
	case "flags":
		decimalRefreshFlags(n) // keep fresh on read
		return n.flagsObj
	case "traps":
		return n.trapsObj
	case "Etiny":
		return val.Int64Val(n.ctx.Etiny())
	case "Etop":
		return val.Int64Val(n.ctx.Etop())
	}
	return val.ObjectGetAttr(exec, obj, name)
}

func decimalCtxSetAttr(exec *val.ExecContext, obj, name, value val.Value) val.Value {
	n, ok := asDecimalCtx(obj)
	if !ok {
		// Fallback to default setattr?
		exec.Raise(val.NewException(val.AttributeErrorType, "cannot set attribute"))
		return val.NoneVal()
	}
	if !name.IsAnyString() {
		exec.Raise(val.NewException(val.TypeErrorType, "attribute name must be string"))
		return val.NoneVal()
	}
	s := name.AsString()
	if s == "flags" {
		if !value.IsDict() {
			exec.Raise(val.NewException(val.TypeErrorType, "flags must be dict"))
			return val.NoneVal()
		}
		if !decimalParseSignalDict(exec, value, n.ctx.Flags) {
			return val.NoneVal()
		}
		n.flagsObj = value
		return val.NoneVal()
	}
	if s == "traps" {
		if !value.IsDict() {
			exec.Raise(val.NewException(val.TypeErrorType, "traps must be dict"))
			return val.NoneVal()
		}
		if n.ctx.Traps == nil {
			n.ctx.Traps = map[decimal.Signal]bool{}
		}
		if !decimalParseSignalDict(exec, value, n.ctx.Traps) {
			return val.NoneVal()
		}
		n.trapsObj = value
		return val.NoneVal()
	}
	if !decimalCtxSetField(exec, n, s, value) {
		return val.NoneVal()
	}
	// Refresh flags/traps dicts if needed? prec etc don't affect dict objects, but ensure trapsObj sync? No.
	return val.NoneVal()
}

func registerDecimalCtxDict() {
	d := decimalCtxType.Dict
	d.Set(val.InternString("clear_flags"), val.NewBuiltinFuncVal("clear_flags", decimalCtxClearFlagsFn))
	d.Set(val.InternString("clear_traps"), val.NewBuiltinFuncVal("clear_traps", decimalCtxClearTrapsFn))
	d.Set(val.InternString("copy"), val.NewBuiltinFuncVal("copy", decimalCtxCopyFn))
	d.Set(val.InternString("Etiny"), val.NewBuiltinFuncVal("Etiny", decimalCtxEtinyFn))
	d.Set(val.InternString("Etop"), val.NewBuiltinFuncVal("Etop", decimalCtxEtopFn))
	d.Set(val.InternString("__copy__"), val.NewBuiltinFuncVal("__copy__", decimalCtxCopyFn))
	d.Set(val.InternString("__deepcopy__"), val.NewBuiltinFuncVal("__deepcopy__", decimalCtxCopyFn))
	d.Set(val.InternString("__reduce__"), val.NewBuiltinFuncVal("__reduce__", decimalCtxReduceFn))
	// Arithmetic and other Context methods.
	d.Set(val.InternString("abs"), val.NewBuiltinFuncVal("abs", decimalCtxAbsFn))
	d.Set(val.InternString("add"), val.NewBuiltinFuncVal("add", decimalCtxAddFn))
	d.Set(val.InternString("subtract"), val.NewBuiltinFuncVal("subtract", decimalCtxSubFn))
	d.Set(val.InternString("multiply"), val.NewBuiltinFuncVal("multiply", decimalCtxMulFn))
	d.Set(val.InternString("divide"), val.NewBuiltinFuncVal("divide", decimalCtxDivFn))
	d.Set(val.InternString("divide_int"), val.NewBuiltinFuncVal("divide_int", decimalCtxDivIntFn))
	d.Set(val.InternString("divmod"), val.NewBuiltinFuncVal("divmod", decimalCtxDivmodFn))
	d.Set(val.InternString("remainder"), val.NewBuiltinFuncVal("remainder", decimalCtxRemFn))
	d.Set(val.InternString("remainder_near"), val.NewBuiltinFuncVal("remainder_near", decimalCtxRemNearFn))
	d.Set(val.InternString("fma"), val.NewBuiltinFuncVal("fma", decimalCtxFmaFn))
	d.Set(val.InternString("quantize"), val.NewBuiltinFuncVal("quantize", decimalCtxQuantizeFn))
	d.Set(val.InternString("normalize"), val.NewBuiltinFuncVal("normalize", decimalCtxNormalizeFn))
	d.Set(val.InternString("sqrt"), val.NewBuiltinFuncVal("sqrt", decimalCtxSqrtFn))
	d.Set(val.InternString("exp"), val.NewBuiltinFuncVal("exp", decimalCtxExpFn))
	d.Set(val.InternString("ln"), val.NewBuiltinFuncVal("ln", decimalCtxLnFn))
	d.Set(val.InternString("log10"), val.NewBuiltinFuncVal("log10", decimalCtxLog10Fn))
	d.Set(val.InternString("logb"), val.NewBuiltinFuncVal("logb", decimalCtxLogbFn))
	d.Set(val.InternString("power"), val.NewBuiltinFuncVal("power", decimalCtxPowerFn))
	d.Set(val.InternString("compare"), val.NewBuiltinFuncVal("compare", decimalCtxCompareFn))
	d.Set(val.InternString("compare_signal"), val.NewBuiltinFuncVal("compare_signal", decimalCtxCompareSignalFn))
	d.Set(val.InternString("compare_total"), val.NewBuiltinFuncVal("compare_total", decimalCtxCompareTotalFn))
	d.Set(val.InternString("compare_total_mag"), val.NewBuiltinFuncVal("compare_total_mag", decimalCtxCompareTotalMagFn))
	d.Set(val.InternString("max"), val.NewBuiltinFuncVal("max", decimalCtxMaxFn))
	d.Set(val.InternString("max_mag"), val.NewBuiltinFuncVal("max_mag", decimalCtxMaxMagFn))
	d.Set(val.InternString("min"), val.NewBuiltinFuncVal("min", decimalCtxMinFn))
	d.Set(val.InternString("min_mag"), val.NewBuiltinFuncVal("min_mag", decimalCtxMinMagFn))
	d.Set(val.InternString("minus"), val.NewBuiltinFuncVal("minus", decimalCtxMinusFn))
	d.Set(val.InternString("plus"), val.NewBuiltinFuncVal("plus", decimalCtxPlusFn))
	d.Set(val.InternString("next_plus"), val.NewBuiltinFuncVal("next_plus", decimalCtxNextPlusFn))
	d.Set(val.InternString("next_minus"), val.NewBuiltinFuncVal("next_minus", decimalCtxNextMinusFn))
	d.Set(val.InternString("next_toward"), val.NewBuiltinFuncVal("next_toward", decimalCtxNextTowardFn))
	d.Set(val.InternString("to_integral_exact"), val.NewBuiltinFuncVal("to_integral_exact", decimalCtxToIntegralExactFn))
	d.Set(val.InternString("to_integral_value"), val.NewBuiltinFuncVal("to_integral_value", decimalCtxToIntegralValueFn))
	d.Set(val.InternString("to_sci_string"), val.NewBuiltinFuncVal("to_sci_string", decimalCtxToSciFn))
	d.Set(val.InternString("number_class"), val.NewBuiltinFuncVal("number_class", decimalCtxNumberClassFn))
	d.Set(val.InternString("same_quantum"), val.NewBuiltinFuncVal("same_quantum", decimalCtxSameQuantumFn))
	d.Set(val.InternString("scaleb"), val.NewBuiltinFuncVal("scaleb", decimalCtxScalebFn))
	d.Set(val.InternString("shift"), val.NewBuiltinFuncVal("shift", decimalCtxShiftFn))
	d.Set(val.InternString("rotate"), val.NewBuiltinFuncVal("rotate", decimalCtxRotateFn))
	d.Set(val.InternString("logical_and"), val.NewBuiltinFuncVal("logical_and", decimalCtxLogicalAndFn))
	d.Set(val.InternString("logical_or"), val.NewBuiltinFuncVal("logical_or", decimalCtxLogicalOrFn))
	d.Set(val.InternString("logical_xor"), val.NewBuiltinFuncVal("logical_xor", decimalCtxLogicalXorFn))
	d.Set(val.InternString("logical_invert"), val.NewBuiltinFuncVal("logical_invert", decimalCtxLogicalInvertFn))
	d.Set(val.InternString("copy_abs"), val.NewBuiltinFuncVal("copy_abs", decimalCtxCopyAbsFn))
	d.Set(val.InternString("copy_negate"), val.NewBuiltinFuncVal("copy_negate", decimalCtxCopyNegateFn))
	d.Set(val.InternString("copy_sign"), val.NewBuiltinFuncVal("copy_sign", decimalCtxCopySignFn))
	d.Set(val.InternString("copy_decimal"), val.NewBuiltinFuncVal("copy_decimal", decimalCtxCopyDecimalFn))
	d.Set(val.InternString("canonical"), val.NewBuiltinFuncVal("canonical", decimalCtxCanonicalFn))
	d.Set(val.InternString("is_canonical"), val.NewBuiltinFuncVal("is_canonical", decimalCtxIsCanonicalFn))
	d.Set(val.InternString("is_finite"), val.NewBuiltinFuncVal("is_finite", decimalCtxIsFiniteFn))
	d.Set(val.InternString("is_infinite"), val.NewBuiltinFuncVal("is_infinite", decimalCtxIsInfiniteFn))
	d.Set(val.InternString("is_nan"), val.NewBuiltinFuncVal("is_nan", decimalCtxIsNanFn))
	d.Set(val.InternString("is_normal"), val.NewBuiltinFuncVal("is_normal", decimalCtxIsNormalFn))
	d.Set(val.InternString("is_qnan"), val.NewBuiltinFuncVal("is_qnan", decimalCtxIsQnanFn))
	d.Set(val.InternString("is_signed"), val.NewBuiltinFuncVal("is_signed", decimalCtxIsSignedFn))
	d.Set(val.InternString("is_snan"), val.NewBuiltinFuncVal("is_snan", decimalCtxIsSnanFn))
	d.Set(val.InternString("is_subnormal"), val.NewBuiltinFuncVal("is_subnormal", decimalCtxIsSubnormalFn))
	d.Set(val.InternString("is_zero"), val.NewBuiltinFuncVal("is_zero", decimalCtxIsZeroFn))
	d.Set(val.InternString("create_decimal"), val.NewBuiltinFuncVal("create_decimal", decimalCtxCreateDecimalFn))
	d.Set(val.InternString("create_decimal_from_float"), val.NewBuiltinFuncVal("create_decimal_from_float", decimalCtxCreateFromFloatFn))
	d.Set(val.InternString("prec"), val.NewPropertyVal(val.NewBuiltinFuncVal("prec_get", decimalCtxPrecGet), val.NewBuiltinFuncVal("prec_set", decimalCtxPrecSet), val.NoneVal()))
	d.Set(val.InternString("rounding"), val.NewPropertyVal(val.NewBuiltinFuncVal("rounding_get", decimalCtxRoundingGet), val.NewBuiltinFuncVal("rounding_set", decimalCtxRoundingSet), val.NoneVal()))
	d.Set(val.InternString("Emin"), val.NewPropertyVal(val.NewBuiltinFuncVal("Emin_get", decimalCtxEminGet), val.NewBuiltinFuncVal("Emin_set", decimalCtxEminSet), val.NoneVal()))
	d.Set(val.InternString("Emax"), val.NewPropertyVal(val.NewBuiltinFuncVal("Emax_get", decimalCtxEmaxGet), val.NewBuiltinFuncVal("Emax_set", decimalCtxEmaxSet), val.NoneVal()))
	d.Set(val.InternString("capitals"), val.NewPropertyVal(val.NewBuiltinFuncVal("capitals_get", decimalCtxCapitalsGet), val.NewBuiltinFuncVal("capitals_set", decimalCtxCapitalsSet), val.NoneVal()))
	d.Set(val.InternString("clamp"), val.NewPropertyVal(val.NewBuiltinFuncVal("clamp_get", decimalCtxClampGet), val.NewBuiltinFuncVal("clamp_set", decimalCtxClampSet), val.NoneVal()))
}

func decimalGetContextFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	n, _ := decimalActiveCtx(exec)
	// flags refreshed on read
	return val.ObjectVal(&n.inst.Header)
}

func decimalSetContextFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	pa := posArgs(args, kwnames)
	if len(pa) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "setcontext() missing required argument: 'context'"))
		return val.NoneVal()
	}
	cn, ok := asDecimalCtx(pa[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "context must be a Context"))
		return val.NoneVal()
	}
	vm := exec.VM.(*VM)
	act := vm.ActiveContext()
	act.Set(decimalCtxKey, decimalCtxVar, val.ObjectVal(&cn.inst.Header))
	return val.NoneVal()
}

func decimalLocalContextFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	pa := posArgs(args, kwnames)
	var base *decimalCtxNative
	if len(pa) > 0 && !pa[0].IsNone() {
		if cn, ok := asDecimalCtx(pa[0]); ok {
			// Copy.
			cp := cn.ctx.Copy()
			base = &decimalCtxNative{inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: decimalCtxType}, Shape: decimalCtxType.RootShape}, ctx: cp}
			w := val.ObjectVal(&base.inst.Header)
			base.flagsObj = decimalFlagsDict(&base.ctx)
			base.trapsObj = decimalTrapsDict(&base.ctx)
			_ = w
		} else {
			exec.Raise(val.NewException(val.TypeErrorType, "localcontext() argument must be Context or None"))
			return val.NoneVal()
		}
	} else {
		cur, _ := decimalActiveCtx(exec)
		cp := cur.ctx.Copy()
		base = &decimalCtxNative{inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: decimalCtxType}, Shape: decimalCtxType.RootShape}, ctx: cp}
		w := val.ObjectVal(&base.inst.Header)
		base.flagsObj = decimalFlagsDict(&base.ctx)
		base.trapsObj = decimalTrapsDict(&base.ctx)
		_ = w
	}
	// Apply kwargs.
	for _, kn := range kwnames {
		name := kn.AsString()
		v, _ := kwArg(args, kwnames, name)
		if !decimalCtxSetField(exec, base, name, v) {
			return val.NoneVal()
		}
	}
	base.flagsObj = decimalFlagsDict(&base.ctx)
	base.trapsObj = decimalTrapsDict(&base.ctx)
	// Wrap in local manager.
	lm := &decimalLocalCtx{inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: decimalLocalType}, Shape: decimalLocalType.RootShape}, next: val.ObjectVal(&base.inst.Header), hasNext: true}
	// Save current active for enter/exit.
	cur, _ := decimalActiveCtx(exec)
	lm.saved = val.ObjectVal(&cur.inst.Header)
	return val.ObjectVal(&lm.inst.Header)
}

func decimalLocalEnter(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "__enter__() missing self"))
		return val.NoneVal()
	}
	lm := (*decimalLocalCtx)(val.AsPointer(args[0]))
	vm := exec.VM.(*VM)
	act := vm.ActiveContext()
	// Save current.
	if cur, ok := act.Get(decimalCtxKey); ok {
		lm.saved = cur
	}
	act.Set(decimalCtxKey, decimalCtxVar, lm.next)
	// Return the context object.
	return lm.next
}

func decimalLocalExit(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "__exit__() missing self"))
		return val.NoneVal()
	}
	lm := (*decimalLocalCtx)(val.AsPointer(args[0]))
	vm := exec.VM.(*VM)
	act := vm.ActiveContext()
	act.Set(decimalCtxKey, decimalCtxVar, lm.saved)
	return val.BoolVal(false)
}

func decimalIEEEContextFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	pa := posArgs(args, kwnames)
	if len(pa) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "IEEEContext() missing required argument: 'bits'"))
		return val.NoneVal()
	}
	bits, ok := intOf(exec, pa[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "bits must be int"))
		return val.NoneVal()
	}
	if bits != 32 && bits != 64 && bits != 128 {
		exec.Raise(val.NewException(val.ValueErrorType, "bits must be 32, 64 or 128"))
		return val.NoneVal()
	}
	return decimalWrapContext(decimal.IEEEContext(int(bits)))
}

func decimalCtxClearFlagsFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "clear_flags() missing self"))
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return val.NoneVal()
	}
	for k := range n.ctx.Flags {
		n.ctx.Flags[k] = false
	}
	// flags refreshed on read
	return val.NoneVal()
}

func decimalCtxClearTrapsFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "clear_traps() missing self"))
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return val.NoneVal()
	}
	for k := range n.ctx.Traps {
		n.ctx.Traps[k] = false
	}
	// Refresh traps dict.
	n.trapsObj = decimalTrapsDict(&n.ctx)
	return val.NoneVal()
}

func decimalCtxCopyFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "copy() missing self"))
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return val.NoneVal()
	}
	return decimalWrapContext(n.ctx.Copy())
}

func decimalCtxEtinyFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return val.NoneVal()
	}
	return val.Int64Val(n.ctx.Etiny())
}

func decimalCtxEtopFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return val.NoneVal()
	}
	return val.Int64Val(n.ctx.Etop())
}

func decimalCtxReduceFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	// Return (Context, (prec, rounding, ...))? Simplify: (type, ()) and rely on copy? Actually pickle of Context not critical.
	// Return (Context, ()) to allow copy.
	return val.NewTupleVal(val.TypeVal(decimalCtxType), val.NewTupleVal())
}

func decimalCtxCreateDecimalFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		exec.Raise(val.NewException(val.TypeErrorType, "create_decimal() missing argument"))
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return val.NoneVal()
	}
	d, ok2 := decimalFromVal(exec, args[1], true, n)
	if !ok2 {
		return val.NoneVal()
	}
	if d.Kind == decimal.Finite {
		r, sigs := decimal.Apply(d, &n.ctx)
		return mustApply(exec, n, r, sigs)
	}
	return newDecimalVal(d)
}

func decimalCtxCreateFromFloatFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		exec.Raise(val.NewException(val.TypeErrorType, "create_decimal_from_float() missing argument"))
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return val.NoneVal()
	}
	fv := args[1]
	if !fv.IsFloat64() {
		exec.Raise(val.NewException(val.TypeErrorType, "argument must be float"))
		return val.NoneVal()
	}
	d, _ := decimalFromFloatExact(fv.AsFloat64())
	if d.Kind == decimal.Finite {
		r, sigs := decimal.Apply(d, &n.ctx)
		return mustApply(exec, n, r, sigs)
	}
	return newDecimalVal(d)
}

func mustApply(exec *val.ExecContext, n *decimalCtxNative, r decimal.Decimal, sigs decimal.SignalSet) val.Value {
	v, ok := decimalApplyResult(exec, n, r, sigs)
	if !ok {
		return val.NoneVal()
	}
	return v
}

func decimalIntArg(exec *val.ExecContext, v val.Value) (int64, bool) {
	if v.IsInt64() || v.IsBool() {
		return v.AsInt64(), true
	}
	if v.Type() == val.BigIntType {
		bi := val.ToBigInt(v)
		if bi.IsInt64() {
			return bi.Int64(), true
		}
		exec.Raise(val.NewException(val.ValueErrorType, "int too large"))
		return 0, false
	}
	n, ok := intOf(exec, v)
	return n, ok
}

func decimalToCtxAndArgs(exec *val.ExecContext, args []val.Value, need int) (*decimalCtxNative, []decimal.Decimal, bool) {
	if len(args) < 1 {
		exec.Raise(val.NewException(val.TypeErrorType, "missing self"))
		return nil, nil, false
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return nil, nil, false
	}
	if len(args)-1 < need {
		exec.Raise(val.NewException(val.TypeErrorType, "missing argument"))
		return nil, nil, false
	}
	outs := make([]decimal.Decimal, 0, need)
	for i := 1; i <= need; i++ {
		d, ok := decimalFromVal(exec, args[i], true, n)
		if !ok {
			return nil, nil, false
		}
		outs = append(outs, d)
	}
	return n, outs, true
}
func decimalGetattrFn(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	pa := posArgs(args, kwnames)
	if len(pa) < 1 || !pa[0].IsAnyString() {
		exec.Raise(val.NewException(val.TypeErrorType, "__getattr__() argument must be str"))
		return val.NoneVal()
	}
	name := pa[0].AsString()
	if name == "__version__" {
		return val.NewStringVal("1.70")
	}
	exec.Raise(val.NewException(val.AttributeErrorType, "module '_decimal' has no attribute '"+name+"'"))
	return val.NoneVal()
}

func decimalCtxPrecGet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return val.NoneVal()
	}
	return val.Int64Val(n.ctx.Prec)
}
func decimalCtxPrecSet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		exec.Raise(val.NewException(val.TypeErrorType, "prec setter missing value"))
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Context' object"))
		return val.NoneVal()
	}
	prec, ok := decimalIntArg(exec, args[1])
	if !ok {
		return val.NoneVal()
	}
	if prec < 1 || prec > 999999999999999999 {
		exec.Raise(val.NewException(val.ValueErrorType, "valid range for prec is 1..MAX_PREC"))
		return val.NoneVal()
	}
	n.ctx.Prec = prec
	return val.NoneVal()
}
func decimalCtxRoundingGet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		return val.NoneVal()
	}
	return val.NewStringVal(n.ctx.Rounding)
}
func decimalCtxRoundingSet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		return val.NoneVal()
	}
	v := args[1]
	if !v.IsAnyString() {
		exec.Raise(val.NewException(val.TypeErrorType, "rounding must be a string"))
		return val.NoneVal()
	}
	switch v.AsString() {
	case decimal.RoundCeiling, decimal.RoundDown, decimal.RoundFloor, decimal.RoundHalfDown, decimal.RoundHalfEven, decimal.RoundHalfUp, decimal.RoundUp, decimal.Round05Up:
		n.ctx.Rounding = v.AsString()
	default:
		exec.Raise(val.NewException(val.ValueErrorType, "invalid rounding mode"))
	}
	return val.NoneVal()
}
func decimalCtxEminGet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		return val.NoneVal()
	}
	return val.Int64Val(n.ctx.Emin)
}
func decimalCtxEminSet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		return val.NoneVal()
	}
	e, ok := decimalIntField(exec, args[1])
	if !ok {
		return val.NoneVal()
	}
	n.ctx.Emin = e
	return val.NoneVal()
}
func decimalCtxEmaxGet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		return val.NoneVal()
	}
	return val.Int64Val(n.ctx.Emax)
}
func decimalCtxEmaxSet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		return val.NoneVal()
	}
	e, ok := decimalIntField(exec, args[1])
	if !ok {
		return val.NoneVal()
	}
	n.ctx.Emax = e
	return val.NoneVal()
}
func decimalCtxCapitalsGet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		return val.NoneVal()
	}
	if n.ctx.Capitals {
		return val.Int64Val(1)
	}
	return val.Int64Val(0)
}
func decimalCtxCapitalsSet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		return val.NoneVal()
	}
	n.ctx.Capitals = args[1].IsTruthy()
	return val.NoneVal()
}
func decimalCtxClampGet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		return val.NoneVal()
	}
	if n.ctx.Clamp {
		return val.Int64Val(1)
	}
	return val.Int64Val(0)
}
func decimalCtxClampSet(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.NoneVal()
	}
	n, ok := asDecimalCtx(args[0])
	if !ok {
		return val.NoneVal()
	}
	v := args[1]
	if v.IsBool() {
		n.ctx.Clamp = v.AsBool()
		return val.NoneVal()
	}
	if v.IsInt64() {
		nv := v.AsInt64()
		if nv != 0 && nv != 1 {
			exec.Raise(val.NewException(val.ValueErrorType, "clamp must be 0 or 1"))
			return val.NoneVal()
		}
		n.ctx.Clamp = nv == 1
		return val.NoneVal()
	}
	exec.Raise(val.NewException(val.TypeErrorType, "clamp must be 0 or 1"))
	return val.NoneVal()
}
