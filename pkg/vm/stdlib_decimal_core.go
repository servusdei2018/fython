package vm

import (
	"math"
	"math/big"
	"strings"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/decimal"
	"github.com/servusdei2018/fython/pkg/val"
)

func decimalActiveCtx(exec *val.ExecContext) (*decimalCtxNative, *decimal.Context) {
	vm := exec.VM.(*VM)
	act := vm.ActiveContext()
	if vm.decimalCtxCache != nil && vm.decimalCtxHost == act {
		return vm.decimalCtxCache, &vm.decimalCtxCache.ctx
	}
	if v, ok := act.Get(decimalCtxKey); ok {
		if n, ok := asDecimalCtx(v); ok {
			vm.decimalCtxCache = n
			vm.decimalCtxHost = act
			return n, &n.ctx
		}
	}
	c := decimal.DefaultContext()
	n := &decimalCtxNative{inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: decimalCtxType}, Shape: decimalCtxType.RootShape}, ctx: c}
	w := val.ObjectVal(&n.inst.Header)
	act.Set(decimalCtxKey, decimalCtxVar, w)
	vm.decimalCtxCache = n
	vm.decimalCtxHost = act
	return n, &n.ctx
}

// invalidateDecimalCtx drops the memoized active decimal context. Call after
// any write to the decimal ContextVar binding on the current *val.PyContext
// (setcontext / localcontext), since the host pointer is unchanged.
func (vm *VM) invalidateDecimalCtx() {
	vm.decimalCtxCache = nil
	vm.decimalCtxHost = nil
}

// decimalRefreshFlags rewrites an already-materialized flags dict from the
// context's flag bitmask. A nil flagsObj means ctx.flags has never been read;
// the bitmask alone is authoritative until a read materializes the dict.
func decimalRefreshFlags(n *decimalCtxNative) {
	if n.flagsObj.IsDict() {
		d := n.flagsObj.AsDict()
		decimalEachSig(func(sig decimal.Signal, typ *val.PyType) {
			d.Set(val.TypeVal(typ), val.BoolVal(n.ctx.Flags.Has(sig)))
		})
	}
}

// decimalRefreshTraps rewrites an already-materialized traps dict from the
// context's trap bitmask.
func decimalRefreshTraps(n *decimalCtxNative) {
	if n.trapsObj.IsDict() {
		d := n.trapsObj.AsDict()
		decimalEachSig(func(sig decimal.Signal, typ *val.PyType) {
			d.Set(val.TypeVal(typ), val.BoolVal(n.ctx.Traps.Has(sig)))
		})
	}
}

// decimalRecordFlags merges sigs into the context flag bitmask. When new flags
// appear and a flags dict has already been materialized, the dict is kept live
// so a cached reference (f = ctx.flags) observes the change. No dict writes
// happen once a flag is already set, or before ctx.flags is first read.
func decimalRecordFlags(n *decimalCtxNative, sigs decimal.SignalSet) {
	if sigs == 0 {
		return
	}
	newlySet := sigs &^ n.ctx.Flags
	n.ctx.Flags |= sigs
	if newlySet != 0 && n.flagsObj.IsDict() {
		decimalRefreshFlags(n)
	}
}

func decimalSyncTraps(n *decimalCtxNative) {
	if !n.trapsObj.IsDict() {
		// ctx.traps has never been materialized; the bitmask is authoritative.
		return
	}
	d := n.trapsObj.AsDict()
	ptr := unsafe.Pointer(d)
	ver := d.VersionTag
	if n.trapsPtr == ptr && n.trapsVer == ver {
		return
	}
	var t decimal.SignalSet
	decimalEachSig(func(sig decimal.Signal, typ *val.PyType) {
		if v, ok := d.Get(val.TypeVal(typ)); ok && v.IsTruthy() {
			t |= sig.Mask()
		}
	})
	n.ctx.Traps = t
	n.trapsPtr = ptr
	n.trapsVer = ver
	// InvalidOperation traps also cover ConversionSyntax etc (same signal).
}

func decimalApplyResult(exec *val.ExecContext, n *decimalCtxNative, res decimal.Decimal, sigs decimal.SignalSet) (val.Value, bool) {
	decimalSyncTraps(n)
	decimalRecordFlags(n, sigs)
	if trapSig, ok := n.ctx.ShouldTrap(sigs); ok {
		excType := decimalExcForSig(trapSig)
		// Choose more specific InvalidOperation subtype when relevant.
		if trapSig == decimal.SigInvalidOperation {
			excType = decimalInvalidOpType
		}
		msg := "[" + excType.Name + "]"
		exec.Raise(val.NewException(excType, msg))
		return val.NoneVal(), false
	}
	return newDecimalVal(res), true
}

func decimalFromVal(exec *val.ExecContext, v val.Value, allowFloat bool, ctxN *decimalCtxNative) (decimal.Decimal, bool) {
	if n, ok := asDecimal(v); ok {
		return n.dec.Copy(), true
	}
	if v.IsBool() {
		if v.AsBool() {
			d, _ := decimal.Parse("1")
			return d, true
		}
		d, _ := decimal.Parse("0")
		return d, true
	}
	if v.IsInt64() {
		s := itoa(int(v.AsInt64()))
		// itoa handles int; for int64 use format.
		if v.AsInt64() < 0 {
			d, _ := decimal.Parse(formatInt64(v.AsInt64()))
			return d, true
		}
		_ = s
		d, _ := decimal.Parse(formatInt64(v.AsInt64()))
		return d, true
	}
	if v.Type() == val.BigIntType {
		bi := val.ToBigInt(v)
		s := bi.String()
		d, _ := decimal.Parse(s)
		return d, true
	}
	if v.IsFloat64() {
		f := v.AsFloat64()
		if math.IsInf(f, 1) {
			d, _ := decimal.Parse("Infinity")
			return d, true
		}
		if math.IsInf(f, -1) {
			d, _ := decimal.Parse("-Infinity")
			return d, true
		}
		if math.IsNaN(f) {
			d, _ := decimal.Parse("NaN")
			return d, true
		}
		// FloatOperation trap?
		if ctxN != nil {
			decimalSyncTraps(ctxN)
			if ctxN.ctx.Traps.Has(decimal.SigFloatOperation) {
				decimalRecordFlags(ctxN, decimal.SigFloatOperation.Mask())
				exec.Raise(val.NewException(decimalFloatOpType, "[FloatOperation]"))
				return decimal.Decimal{}, false
			}
			decimalRecordFlags(ctxN, decimal.SigFloatOperation.Mask())
		}
		return decimalFromFloatExact(f)
	}
	if v.IsAnyString() {
		s := v.AsString()
		d, err := decimal.Parse(s)
		if err != nil {
			if ctxN != nil {
				decimalRecordFlags(ctxN, decimal.SigInvalidOperation.Mask())
				decimalSyncTraps(ctxN)
				if ctxN.ctx.Traps.Has(decimal.SigInvalidOperation) {
					exec.Raise(val.NewException(decimalConversionType, "["+s+"]"))
					return decimal.Decimal{}, false
				}
			}
			exec.Raise(val.NewException(decimalConversionType, "["+s+"]"))
			return decimal.Decimal{}, false
		}
		return d, true
	}
	if v.IsTuple() {
		items := v.AsTuple().Items
		if len(items) != 3 {
			exec.Raise(val.NewException(val.TypeErrorType, "Decimal tuple must have 3 elements"))
			return decimal.Decimal{}, false
		}
		return decimalFromTuple(exec, items)
	}
	if v.IsList() {
		items := v.AsList().Items
		if len(items) != 3 {
			exec.Raise(val.NewException(val.TypeErrorType, "Decimal tuple must have 3 elements"))
			return decimal.Decimal{}, false
		}
		return decimalFromTuple(exec, items)
	}
	exec.Raise(val.NewException(val.TypeErrorType, "conversion from "+typeNameOf(v)+" to Decimal is not supported"))
	return decimal.Decimal{}, false
}

func formatInt64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	var u uint64
	if neg {
		u = uint64(-(n + 1)) + 1
	} else {
		u = uint64(n)
	}
	var buf [24]byte
	i := len(buf)
	for u > 0 {
		i--
		buf[i] = byte('0' + u%10)
		u /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func decimalFromFloatExact(f float64) (decimal.Decimal, bool) {
	if math.IsInf(f, 1) {
		d, _ := decimal.Parse("Infinity")
		return d, true
	}
	if math.IsInf(f, -1) {
		d, _ := decimal.Parse("-Infinity")
		return d, true
	}
	if math.IsNaN(f) {
		d, _ := decimal.Parse("NaN")
		return d, true
	}
	r := new(big.Rat).SetFloat64(f)
	if r == nil {
		d, _ := decimal.Parse("0")
		return d, true
	}
	num := r.Num()
	den := r.Denom()
	// den is power of two.
	// n = log2(den)
	n := 0
	tmp := new(big.Int).Set(den)
	for tmp.Cmp(big.NewInt(1)) > 0 {
		tmp.Rsh(tmp, 1)
		n++
	}
	// coeff = |num| * 5^n, exp = -n
	fivePow := new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(n)), nil)
	coeff := new(big.Int).Mul(new(big.Int).Abs(num), fivePow)
	neg := num.Sign() < 0
	s := coeff.String()
	if neg {
		s = "-" + s
	}
	if n > 0 {
		// Insert decimal point n from right? Build string coeff E -n? Use coeff with exp.
		// decimal.Parse handles "1.23E-10" but our coeff may be large.
		// Build as digits with exponent: coeff *10^-n.
		if neg {
			s = s[1:]
			d, _ := decimal.Parse(s)
			// Adjust exp.
			dd := d
			dd.Exp = int64(-n)
			dd.Neg = true
			// Rebuild via parse of coeff string + exp? Use internal? Simulate:
			// newFinite equivalent: parse coeff then set exp.
			// Easiest: parse s then adjust Exp.
			parsed, _ := decimal.Parse(s)
			parsed.Exp = int64(-n)
			parsed.Neg = true
			_ = dd
			return parsed, true
		}
		parsed, _ := decimal.Parse(s)
		parsed.Exp = int64(-n)
		return parsed, true
	}
	d, _ := decimal.Parse(s)
	return d, true
}

func decimalFromTuple(exec *val.ExecContext, items []val.Value) (decimal.Decimal, bool) {
	// items: sign (0/1), digits (tuple/list of ints), exponent (int or 'n'/'N'/'F').
	signV, digitsV, expV := items[0], items[1], items[2]
	sign, ok := intOf(exec, signV)
	if !ok || (sign != 0 && sign != 1) {
		exec.Raise(val.NewException(val.TypeErrorType, "DecimalTuple sign must be 0 or 1"))
		return decimal.Decimal{}, false
	}
	neg := sign == 1
	// digits
	var digits []val.Value
	//nolint:gocritic
	if digitsV.IsTuple() {
		digits = digitsV.AsTuple().Items
	} else if digitsV.IsList() {
		digits = digitsV.AsList().Items
	} else {
		exec.Raise(val.NewException(val.TypeErrorType, "DecimalTuple digits must be tuple or list"))
		return decimal.Decimal{}, false
	}
	var digitStr strings.Builder
	for _, d := range digits {
		n, ok := intOf(exec, d)
		if !ok || n < 0 || n > 9 {
			exec.Raise(val.NewException(val.TypeErrorType, "DecimalTuple digits must be 0-9"))
			return decimal.Decimal{}, false
		}
		digitStr.WriteByte(byte('0' + n))
	}
	ds := digitStr.String()
	// exponent
	if expV.IsAnyString() {
		e := expV.AsString()
		if e == "n" {
			s := "NaN"
			if ds != "" {
				s += strings.TrimLeft(ds, "0")
				if s == "NaN" {
					s = "NaN"
				}
			}
			if neg {
				s = "-" + s
			}
			d, _ := decimal.Parse(s)
			return d, true
		}
		if e == "N" {
			s := "sNaN"
			if ds != "" {
				trim := strings.TrimLeft(ds, "0")
				if trim != "" {
					s += trim
				}
			}
			if neg {
				s = "-" + s
			}
			d, _ := decimal.Parse(s)
			return d, true
		}
		if e == "F" {
			s := "Infinity"
			if neg {
				s = "-" + s
			}
			d, _ := decimal.Parse(s)
			return d, true
		}
		exec.Raise(val.NewException(val.TypeErrorType, "DecimalTuple exponent string must be 'n', 'N' or 'F'"))
		return decimal.Decimal{}, false
	}
	exp, ok := intOf(exec, expV)
	if !ok {
		// BigInt exponent?
		if expV.Type() == val.BigIntType {
			bi := val.ToBigInt(expV)
			if !bi.IsInt64() {
				exec.Raise(val.NewException(val.ValueErrorType, "DecimalTuple exponent out of range"))
				return decimal.Decimal{}, false
			}
			exp = bi.Int64()
			ok = true
		}
	}
	if !ok {
		exec.Raise(val.NewException(val.TypeErrorType, "DecimalTuple exponent must be int or string"))
		return decimal.Decimal{}, false
	}
	if ds == "" {
		// No digits: value zero? For finite, empty digits means 0? Actually DecimalTuple with empty digits and int exponent?
		// Treat as 0.
		d, _ := decimal.Parse("0")
		d.Exp = exp
		d.Neg = neg
		return d, true
	}
	// Strip leading zeros? Keep significance? Tuple digits include leading zeros? e.g. (0,(0,),-100)? Keep as is.
	// decimal.Parse will strip leading zeros, but exponent must adjust? No: digits (0,0,1) exp -2? Value 001*10^-2 = 0.01? Stripping leading zeros changes value? Actually leading zeros don't affect value (001 = 1). So fine.
	trimmed := strings.TrimLeft(ds, "0")
	if trimmed == "" {
		d, _ := decimal.Parse("0")
		d.Exp = exp
		d.Neg = neg
		return d, true
	}
	// Build number string: trimmed with exp.
	// If exp >=0, append zeros; else insert decimal.
	var s string
	if exp >= 0 {
		s = trimmed + strings.Repeat("0", int(exp))
	} else {
		need := int(-exp)
		if len(trimmed) > need {
			s = trimmed[:len(trimmed)-need] + "." + trimmed[len(trimmed)-need:]
		} else {
			s = "0." + strings.Repeat("0", need-len(trimmed)) + trimmed
		}
	}
	if neg {
		s = "-" + s
	}
	d, err := decimal.Parse(s)
	if err != nil {
		exec.Raise(val.NewException(decimalConversionType, "["+s+"]"))
		return decimal.Decimal{}, false
	}
	// Preserve exponent exactly? Our construction via string may normalize exponent? e.g. digits (1,2,0) exp -2 -> s "1.20" -> parse gives coeff 120 exp -2 correct.
	// For digits with trailing zeros and exp, s preserves? Yes.
	// But for exp>=0 case, s loses significance info (e.g. digits (1,) exp 3 -> s "1000" -> parse gives coeff 1000 exp 0, not coeff 1 exp 3). Need to preserve.
	// Handle exp>=0 by constructing directly: coeff = trimmed, exp = exp.
	if exp >= 0 && len(trimmed) > 0 {
		coeff := new(big.Int)
		coeff.SetString(trimmed, 10)
		// Rebuild with correct exp: need to use decimal internal? Use Parse of coeff + "E+exp".
		es := trimmed + "E+" + formatInt64(exp)
		if neg {
			es = "-" + es
		}
		dd, _ := decimal.Parse(es)
		return dd, true
	}
	return d, true
}

func decimalTpCall(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	pa := posArgs(args, kwnames)
	var ctxN *decimalCtxNative
	var ctx *decimal.Context
	// Active context for rounding.
	acN, ac := decimalActiveCtx(exec)
	_ = acN
	ctx = ac
	_ = ctx
	if len(pa) == 0 {
		// Decimal() -> 0
		d, _ := decimal.Parse("0")
		r, sigs := decimal.ApplyForTest(d, ctx)
		_ = sigs
		_ = r
		// Actually Decimal() with no args returns 0 without context? Apply? Just 0.
		return newDecimalVal(d)
	}
	// Keyword context?
	if v, ok := kwArg(args, kwnames, "context"); ok {
		if n, ok := asDecimalCtx(v); ok {
			ctxN = n
			ctx = &n.ctx
		} else {
			exec.Raise(val.NewException(val.TypeErrorType, "context must be a Context"))
			return val.NoneVal()
		}
	} else {
		ctxN, ctx = acN, ac
	}
	v := pa[0]
	if len(pa) > 1 && ctxN == acN {
		// Second positional is context?
		if n, ok := asDecimalCtx(pa[1]); ok {
			ctxN = n
			ctx = &n.ctx
		}
	}
	// If v is Decimal, return copy with context?
	if n, ok := asDecimal(v); ok {
		if ctxN != nil {
			r, sigs := decimal.ApplyForTest(n.dec, ctx)
			_ = sigs
			// Apply context rounding? Decimal(Decimal) applies context? Yes.
			rr, ok := decimalApplyChecked(exec, ctxN, r, sigs)
			if !ok {
				return val.NoneVal()
			}
			return rr
		}
		return newDecimalVal(n.dec.Copy())
	}
	d, ok := decimalFromVal(exec, v, true, ctxN)
	if !ok {
		return val.NoneVal()
	}
	// Apply context? Constructor applies context to finite values? Yes, Decimal(str) rounds to context prec? Actually Decimal('1.23456789') with prec 3 rounds? Yes, constructor applies context.
	if d.Kind == decimal.Finite {
		r, sigs := decimal.ApplyForTest(d, ctx)
		_ = r
		_ = sigs
		rr, ok := decimalApplyChecked(exec, ctxN, r, sigs)
		if !ok {
			return val.NoneVal()
		}
		return rr
	}
	return newDecimalVal(d)
}

// decimalDunderNew backs Decimal.__new__. Exact Decimal is constructed through
// Slots.TpCall == decimalTpCall; a heap subclass loses the inherited TpCall in
// NewType, so its construction arrives here. We reuse decimalTpCall to parse and
// context-round the value, then rewrap the exact result with the subclass type
// so asDecimal can recover the coefficient from the same decimalNative layout.
func decimalDunderNew(exec *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	cls := decimalType
	var ctorArgs []val.Value
	if len(args) > 0 && args[0].IsType() {
		cls = args[0].AsType()
		ctorArgs = args[1:]
	} else {
		ctorArgs = args
	}
	res := decimalTpCall(exec, callable, ctorArgs, kwnames)
	if exec.HasException() {
		return val.NoneVal()
	}
	if cls == decimalType {
		return res
	}
	n, ok := asDecimal(res)
	if !ok {
		return res
	}
	shape := cls.RootShape
	if shape == nil {
		shape = decimalType.RootShape
	}
	sn := &decimalNative{
		inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: cls}, Shape: shape},
		dec:  n.dec.Copy(),
	}
	return val.ObjectVal(&sn.inst.Header)
}

func decimalApplyChecked(exec *val.ExecContext, n *decimalCtxNative, res decimal.Decimal, sigs decimal.SignalSet) (val.Value, bool) {
	return decimalApplyResult(exec, n, res, sigs)
}
