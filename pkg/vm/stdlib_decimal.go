package vm

import (
	"math/big"
	"sync"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/decimal"
	"github.com/servusdei2018/fython/pkg/val"
)

type decimalNative struct {
	inst val.PyInstance
	dec  decimal.Decimal
}

type decimalCtxNative struct {
	inst     val.PyInstance
	ctx      decimal.Context
	flagsObj val.Value
	trapsObj val.Value
	trapsVer uint64
	trapsPtr unsafe.Pointer
}

type decimalLocalCtx struct {
	inst    val.PyInstance
	saved   val.Value
	next    val.Value
	hasNext bool
}

var (
	_ [0 - unsafe.Offsetof(decimalNative{}.inst)]byte
	_ [0 - unsafe.Offsetof(decimalCtxNative{}.inst)]byte
	_ [0 - unsafe.Offsetof(decimalLocalCtx{}.inst)]byte

	decimalOnce sync.Once

	decimalType      *val.PyType
	decimalCtxType   *val.PyType
	decimalTupleType *val.PyType
	decimalLocalType *val.PyType

	decimalExcType           *val.PyType
	decimalClampedType       *val.PyType
	decimalRoundedType       *val.PyType
	decimalInexactType       *val.PyType
	decimalSubnormalType     *val.PyType
	decimalUnderflowType     *val.PyType
	decimalOverflowType      *val.PyType
	decimalDivByZeroType     *val.PyType
	decimalInvalidOpType     *val.PyType
	decimalConversionType    *val.PyType
	decimalDivImpossibleType *val.PyType
	decimalDivUndefinedType  *val.PyType
	decimalFloatOpType       *val.PyType
	decimalInvalidCtxType    *val.PyType

	decimalCtxKey uintptr
	decimalCtxVar val.Value
)

func decimalKeyInit() {
	var k byte
	decimalCtxKey = uintptr(unsafe.Pointer(&k))
}

func initDecimalTypes() {
	decimalOnce.Do(initDecimalTypesBody)
}

func initDecimalTypesBody() {
	decimalKeyInit()
	excBase := val.ExceptionType
	if excBase == nil {
		excBase = val.ObjectType
	}
	arithBase := val.ArithmeticErrorType
	if arithBase == nil {
		arithBase = excBase
	}
	zeroDivBase := val.ZeroDivisionErrorType
	if zeroDivBase == nil {
		zeroDivBase = arithBase
	}
	decimalExcType = val.MustNewType("DecimalException", []*val.PyType{arithBase}, nil)
	decimalExcType.Dict.Set(val.InternString("__module__"), val.InternString("decimal"))
	decimalClampedType = val.MustNewType("Clamped", []*val.PyType{decimalExcType}, nil)
	decimalRoundedType = val.MustNewType("Rounded", []*val.PyType{decimalExcType}, nil)
	decimalInexactType = val.MustNewType("Inexact", []*val.PyType{decimalExcType}, nil)
	decimalSubnormalType = val.MustNewType("Subnormal", []*val.PyType{decimalExcType}, nil)
	decimalInvalidOpType = val.MustNewType("InvalidOperation", []*val.PyType{decimalExcType}, nil)
	decimalConversionType = val.MustNewType("ConversionSyntax", []*val.PyType{decimalInvalidOpType}, nil)
	decimalDivImpossibleType = val.MustNewType("DivisionImpossible", []*val.PyType{decimalInvalidOpType}, nil)
	decimalDivUndefinedType = val.MustNewType("DivisionUndefined", []*val.PyType{decimalInvalidOpType, zeroDivBase}, nil)
	decimalInvalidCtxType = val.MustNewType("InvalidContext", []*val.PyType{decimalInvalidOpType}, nil)
	typeErrBase := val.TypeErrorType
	if typeErrBase == nil {
		typeErrBase = excBase
	}
	decimalFloatOpType = val.MustNewType("FloatOperation", []*val.PyType{decimalExcType, arithBase, typeErrBase}, nil)
	decimalDivByZeroType = val.MustNewType("DivisionByZero", []*val.PyType{decimalExcType, zeroDivBase}, nil)
	decimalOverflowType = val.MustNewType("Overflow", []*val.PyType{decimalInexactType, decimalRoundedType}, nil)
	decimalUnderflowType = val.MustNewType("Underflow", []*val.PyType{decimalInexactType, decimalRoundedType, decimalSubnormalType}, nil)
	for _, t := range []*val.PyType{decimalExcType, decimalClampedType, decimalRoundedType, decimalInexactType, decimalSubnormalType, decimalInvalidOpType, decimalConversionType, decimalDivImpossibleType, decimalDivUndefinedType, decimalInvalidCtxType, decimalFloatOpType, decimalDivByZeroType, decimalOverflowType, decimalUnderflowType} {
		t.Dict.Set(val.InternString("__module__"), val.InternString("decimal"))
	}

	decimalType = val.MustNewType("Decimal", []*val.PyType{val.ObjectType}, nil)
	decimalType.Dict.Set(val.InternString("__module__"), val.InternString("decimal"))
	// Decimal instances are immutable and have no __dict__. Forbid dynamic
	// attributes, and do not set FlagCustomGetAttribute/FlagCustomSetAttr so the
	// attribute and method inline caches handle Decimal (real/imag are regular
	// properties below; ordinary methods see a PIC hit).
	decimalType.Flags |= val.FlagForbidDynamicAttrs
	registerDecimalDict()
	decimalType.SyncDunderSlots()
	decimalType.Slots.TpCall = decimalTpCall
	decimalType.Slots.TpGetAttr = decimalGetAttr
	decimalType.Slots.TpHash = decimalHashSlot
	decimalType.Slots.TpRichCompare = decimalRichCompareSlot
	decimalType.Slots.NbBool = decimalBoolSlot

	decimalCtxType = val.MustNewType("Context", []*val.PyType{val.ObjectType}, nil)
	decimalCtxType.Dict.Set(val.InternString("__module__"), val.InternString("decimal"))
	decimalCtxType.Flags |= val.FlagCustomGetAttribute | val.FlagCustomSetAttr
	decimalCtxType.Slots.TpCall = decimalCtxTpCall
	decimalCtxType.Slots.TpGetAttr = decimalCtxGetAttr
	decimalCtxType.Slots.TpSetAttr = decimalCtxSetAttr
	registerDecimalCtxDict()

	decimalTupleType = val.MustNewType("DecimalTuple", []*val.PyType{val.TupleType}, nil)
	decimalTupleType.Dict.Set(val.InternString("__module__"), val.InternString("decimal"))

	decimalLocalType = val.MustNewType("_localcontext", []*val.PyType{val.ObjectType}, nil)
	decimalLocalType.Dict.Set(val.InternString("__module__"), val.InternString("decimal"))
	decimalLocalType.Dict.Set(val.InternString("__enter__"), val.NewBuiltinFuncVal("__enter__", decimalLocalEnter))
	decimalLocalType.Dict.Set(val.InternString("__exit__"), val.NewBuiltinFuncVal("__exit__", decimalLocalExit))
	decimalLocalType.InvalidateVersion()

	decimalType.InvalidateVersion()
	decimalCtxType.InvalidateVersion()
	decimalTupleType.InvalidateVersion()

	// Direct native numeric slots: these bypass the Python-level dunder
	// trampolines (dunderNb*Slot -> ExecContext.Invoke2) for +, -, * and abs.
	// Assigned after the final InvalidateVersion(), which re-runs
	// syncDunderSlots and would otherwise restore the trampolines.
	decimalType.Slots.NbAdd = decimalNbAdd
	decimalType.Slots.NbSub = decimalNbSub
	decimalType.Slots.NbMul = decimalNbMul
	decimalType.Slots.NbAbs = decimalNbAbs
}

func registerDecimalDict() {
	d := decimalType.Dict
	// __new__ lets Decimal subclasses (class Money(Decimal): pass) build a
	// native-backed instance carrying the parsed value, the same way
	// io.BytesIO.__new__ does. Exact Decimal still constructs through
	// Slots.TpCall == decimalTpCall; this only takes over for heap subclasses,
	// whose NewType nils the inherited TpCall.
	d.Set(val.DunderNew, val.NewBuiltinFuncVal("__new__", decimalDunderNew))
	d.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", decimalReprFn))
	d.Set(val.InternString("__str__"), val.NewBuiltinFuncVal("__str__", decimalStrFn))
	d.Set(val.InternString("__hash__"), val.NewBuiltinFuncVal("__hash__", decimalHashFn))
	d.Set(val.InternString("__bool__"), val.NewBuiltinFuncVal("__bool__", decimalBoolFn))
	d.Set(val.InternString("__int__"), val.NewBuiltinFuncVal("__int__", decimalIntFn))
	d.Set(val.InternString("__float__"), val.NewBuiltinFuncVal("__float__", decimalFloatFn))
	d.Set(val.InternString("__round__"), val.NewBuiltinFuncVal("__round__", decimalRoundFn))
	d.Set(val.InternString("__floor__"), val.NewBuiltinFuncVal("__floor__", decimalFloorFn))
	d.Set(val.InternString("__ceil__"), val.NewBuiltinFuncVal("__ceil__", decimalCeilFn))
	d.Set(val.InternString("__trunc__"), val.NewBuiltinFuncVal("__trunc__", decimalTruncFn))
	d.Set(val.InternString("__complex__"), val.NewBuiltinFuncVal("__complex__", decimalComplexFn))
	d.Set(val.InternString("__copy__"), val.NewBuiltinFuncVal("__copy__", decimalCopyFn))
	d.Set(val.InternString("__deepcopy__"), val.NewBuiltinFuncVal("__deepcopy__", decimalDeepcopyFn))
	d.Set(val.InternString("__reduce__"), val.NewBuiltinFuncVal("__reduce__", decimalReduceFn))
	d.Set(val.InternString("__format__"), val.NewBuiltinFuncVal("__format__", decimalFormatFn))
	d.Set(val.InternString("__eq__"), val.NewBuiltinFuncVal("__eq__", decimalEqFn))
	d.Set(val.InternString("__ne__"), val.NewBuiltinFuncVal("__ne__", decimalNeFn))
	d.Set(val.InternString("__lt__"), val.NewBuiltinFuncVal("__lt__", decimalLtFn))
	d.Set(val.InternString("__le__"), val.NewBuiltinFuncVal("__le__", decimalLeFn))
	d.Set(val.InternString("__gt__"), val.NewBuiltinFuncVal("__gt__", decimalGtFn))
	d.Set(val.InternString("__ge__"), val.NewBuiltinFuncVal("__ge__", decimalGeFn))
	d.Set(val.InternString("__add__"), val.NewBuiltinFuncVal("__add__", decimalDunderAdd))
	d.Set(val.InternString("__radd__"), val.NewBuiltinFuncVal("__radd__", decimalDunderRAdd))
	d.Set(val.InternString("__sub__"), val.NewBuiltinFuncVal("__sub__", decimalDunderSub))
	d.Set(val.InternString("__rsub__"), val.NewBuiltinFuncVal("__rsub__", decimalDunderRSub))
	d.Set(val.InternString("__mul__"), val.NewBuiltinFuncVal("__mul__", decimalDunderMul))
	d.Set(val.InternString("__rmul__"), val.NewBuiltinFuncVal("__rmul__", decimalDunderRMul))
	d.Set(val.InternString("__truediv__"), val.NewBuiltinFuncVal("__truediv__", decimalDunderDiv))
	d.Set(val.InternString("__rtruediv__"), val.NewBuiltinFuncVal("__rtruediv__", decimalDunderRDiv))
	d.Set(val.InternString("__floordiv__"), val.NewBuiltinFuncVal("__floordiv__", decimalDunderFloorDiv))
	d.Set(val.InternString("__rfloordiv__"), val.NewBuiltinFuncVal("__rfloordiv__", decimalDunderRFloorDiv))
	d.Set(val.InternString("__mod__"), val.NewBuiltinFuncVal("__mod__", decimalDunderMod))
	d.Set(val.InternString("__rmod__"), val.NewBuiltinFuncVal("__rmod__", decimalDunderRMod))
	d.Set(val.InternString("__divmod__"), val.NewBuiltinFuncVal("__divmod__", decimalDunderDivmod))
	d.Set(val.InternString("__rdivmod__"), val.NewBuiltinFuncVal("__rdivmod__", decimalDunderRDivmod))
	d.Set(val.InternString("__pow__"), val.NewBuiltinFuncVal("__pow__", decimalDunderPow))
	d.Set(val.InternString("__rpow__"), val.NewBuiltinFuncVal("__rpow__", decimalDunderRPow))
	d.Set(val.InternString("__neg__"), val.NewBuiltinFuncVal("__neg__", decimalNegFn))
	d.Set(val.InternString("__pos__"), val.NewBuiltinFuncVal("__pos__", decimalPosFn))
	d.Set(val.InternString("__abs__"), val.NewBuiltinFuncVal("__abs__", decimalAbsFn))
	// real/imag as properties so plain attribute lookup (and the PIC) resolves
	// them instead of routing every Decimal attribute through a custom
	// __getattribute__. Matches _pydecimal: real returns self, imag is Decimal(0).
	d.Set(val.InternString("real"), val.NewPropertyVal(val.NewBuiltinFuncVal("real", decimalRealGet), val.NoneVal(), val.NoneVal()))
	d.Set(val.InternString("imag"), val.NewPropertyVal(val.NewBuiltinFuncVal("imag", decimalImagGet), val.NoneVal(), val.NoneVal()))
	// Methods
	d.Set(val.InternString("as_tuple"), val.NewBuiltinFuncVal("as_tuple", decimalAsTupleFn))
	d.Set(val.InternString("as_integer_ratio"), val.NewBuiltinFuncVal("as_integer_ratio", decimalAsIntRatioFn))
	d.Set(val.InternString("compare"), val.NewBuiltinFuncVal("compare", decimalCompareFn))
	d.Set(val.InternString("compare_signal"), val.NewBuiltinFuncVal("compare_signal", decimalCompareSignalFn))
	d.Set(val.InternString("compare_total"), val.NewBuiltinFuncVal("compare_total", decimalCompareTotalFn))
	d.Set(val.InternString("compare_total_mag"), val.NewBuiltinFuncVal("compare_total_mag", decimalCompareTotalMagFn))
	d.Set(val.InternString("copy_abs"), val.NewBuiltinFuncVal("copy_abs", decimalCopyAbsFn))
	d.Set(val.InternString("copy_negate"), val.NewBuiltinFuncVal("copy_negate", decimalCopyNegateFn))
	d.Set(val.InternString("copy_sign"), val.NewBuiltinFuncVal("copy_sign", decimalCopySignFn))
	d.Set(val.InternString("exp"), val.NewBuiltinFuncVal("exp", decimalExpFn))
	d.Set(val.InternString("fma"), val.NewBuiltinFuncVal("fma", decimalFmaFn))
	d.Set(val.InternString("is_canonical"), val.NewBuiltinFuncVal("is_canonical", decimalIsCanonicalFn))
	d.Set(val.InternString("is_finite"), val.NewBuiltinFuncVal("is_finite", decimalIsFiniteFn))
	d.Set(val.InternString("is_infinite"), val.NewBuiltinFuncVal("is_infinite", decimalIsInfiniteFn))
	d.Set(val.InternString("is_nan"), val.NewBuiltinFuncVal("is_nan", decimalIsNanFn))
	d.Set(val.InternString("is_normal"), val.NewBuiltinFuncVal("is_normal", decimalIsNormalFn))
	d.Set(val.InternString("is_qnan"), val.NewBuiltinFuncVal("is_qnan", decimalIsQnanFn))
	d.Set(val.InternString("is_signed"), val.NewBuiltinFuncVal("is_signed", decimalIsSignedFn))
	d.Set(val.InternString("is_snan"), val.NewBuiltinFuncVal("is_snan", decimalIsSnanFn))
	d.Set(val.InternString("is_subnormal"), val.NewBuiltinFuncVal("is_subnormal", decimalIsSubnormalFn))
	d.Set(val.InternString("is_zero"), val.NewBuiltinFuncVal("is_zero", decimalIsZeroFn))
	d.Set(val.InternString("ln"), val.NewBuiltinFuncVal("ln", decimalLnFn))
	d.Set(val.InternString("log10"), val.NewBuiltinFuncVal("log10", decimalLog10Fn))
	d.Set(val.InternString("logb"), val.NewBuiltinFuncVal("logb", decimalLogbFn))
	d.Set(val.InternString("logical_and"), val.NewBuiltinFuncVal("logical_and", decimalLogicalAndFn))
	d.Set(val.InternString("logical_invert"), val.NewBuiltinFuncVal("logical_invert", decimalLogicalInvertFn))
	d.Set(val.InternString("logical_or"), val.NewBuiltinFuncVal("logical_or", decimalLogicalOrFn))
	d.Set(val.InternString("logical_xor"), val.NewBuiltinFuncVal("logical_xor", decimalLogicalXorFn))
	d.Set(val.InternString("max"), val.NewBuiltinFuncVal("max", decimalMaxFn))
	d.Set(val.InternString("max_mag"), val.NewBuiltinFuncVal("max_mag", decimalMaxMagFn))
	d.Set(val.InternString("min"), val.NewBuiltinFuncVal("min", decimalMinFn))
	d.Set(val.InternString("min_mag"), val.NewBuiltinFuncVal("min_mag", decimalMinMagFn))
	d.Set(val.InternString("next_minus"), val.NewBuiltinFuncVal("next_minus", decimalNextMinusFn))
	d.Set(val.InternString("next_plus"), val.NewBuiltinFuncVal("next_plus", decimalNextPlusFn))
	d.Set(val.InternString("next_toward"), val.NewBuiltinFuncVal("next_toward", decimalNextTowardFn))
	d.Set(val.InternString("normalize"), val.NewBuiltinFuncVal("normalize", decimalNormalizeFn))
	d.Set(val.InternString("number_class"), val.NewBuiltinFuncVal("number_class", decimalNumberClassFn))
	d.Set(val.InternString("quantize"), val.NewBuiltinFuncVal("quantize", decimalQuantizeFn))
	d.Set(val.InternString("remainder_near"), val.NewBuiltinFuncVal("remainder_near", decimalRemNearFn))
	d.Set(val.InternString("rotate"), val.NewBuiltinFuncVal("rotate", decimalRotateFn))
	d.Set(val.InternString("same_quantum"), val.NewBuiltinFuncVal("same_quantum", decimalSameQuantumFn))
	d.Set(val.InternString("scaleb"), val.NewBuiltinFuncVal("scaleb", decimalScalebFn))
	d.Set(val.InternString("shift"), val.NewBuiltinFuncVal("shift", decimalShiftFn))
	d.Set(val.InternString("sqrt"), val.NewBuiltinFuncVal("sqrt", decimalSqrtFn))
	d.Set(val.InternString("to_eng_string"), val.NewBuiltinFuncVal("to_eng_string", decimalToEngFn))
	d.Set(val.InternString("to_integral"), val.NewBuiltinFuncVal("to_integral", decimalToIntegralFn))
	d.Set(val.InternString("to_integral_exact"), val.NewBuiltinFuncVal("to_integral_exact", decimalToIntegralExactFn))
	d.Set(val.InternString("to_integral_value"), val.NewBuiltinFuncVal("to_integral_value", decimalToIntegralValueFn))
	d.Set(val.InternString("conjugate"), val.NewBuiltinFuncVal("conjugate", decimalConjugateFn))
	d.Set(val.InternString("adjusted"), val.NewBuiltinFuncVal("adjusted", decimalAdjustedFn))
	d.Set(val.InternString("canonical"), val.NewBuiltinFuncVal("canonical", decimalCanonicalFn))
	d.Set(val.InternString("radix"), val.NewBuiltinFuncVal("radix", decimalRadixFn))
	d.Set(val.InternString("from_float"), val.NewBuiltinFuncVal("from_float", decimalFromFloatFn))
	d.Set(val.InternString("from_number"), val.NewBuiltinFuncVal("from_number", decimalFromNumberFn))
}

func (e *Engine) createDecimalModule() val.Value {
	initDecimalTypes()
	modVal := val.NewModuleVal("_decimal", "Pure-Go decimal accelerator")
	mod := modVal.AsModule()
	mod.Dict.Set(val.InternString("Decimal"), val.TypeVal(decimalType))
	mod.Dict.Set(val.InternString("Context"), val.TypeVal(decimalCtxType))
	mod.Dict.Set(val.InternString("DecimalTuple"), val.TypeVal(decimalTupleType))
	mod.Dict.Set(val.InternString("DecimalException"), val.TypeVal(decimalExcType))
	mod.Dict.Set(val.InternString("Clamped"), val.TypeVal(decimalClampedType))
	mod.Dict.Set(val.InternString("Rounded"), val.TypeVal(decimalRoundedType))
	mod.Dict.Set(val.InternString("Inexact"), val.TypeVal(decimalInexactType))
	mod.Dict.Set(val.InternString("Subnormal"), val.TypeVal(decimalSubnormalType))
	mod.Dict.Set(val.InternString("Underflow"), val.TypeVal(decimalUnderflowType))
	mod.Dict.Set(val.InternString("Overflow"), val.TypeVal(decimalOverflowType))
	mod.Dict.Set(val.InternString("DivisionByZero"), val.TypeVal(decimalDivByZeroType))
	mod.Dict.Set(val.InternString("InvalidOperation"), val.TypeVal(decimalInvalidOpType))
	mod.Dict.Set(val.InternString("ConversionSyntax"), val.TypeVal(decimalConversionType))
	mod.Dict.Set(val.InternString("DivisionImpossible"), val.TypeVal(decimalDivImpossibleType))
	mod.Dict.Set(val.InternString("DivisionUndefined"), val.TypeVal(decimalDivUndefinedType))
	mod.Dict.Set(val.InternString("FloatOperation"), val.TypeVal(decimalFloatOpType))
	mod.Dict.Set(val.InternString("InvalidContext"), val.TypeVal(decimalInvalidCtxType))
	mod.Dict.Set(val.InternString("ROUND_CEILING"), val.NewStringVal(decimal.RoundCeiling))
	mod.Dict.Set(val.InternString("ROUND_DOWN"), val.NewStringVal(decimal.RoundDown))
	mod.Dict.Set(val.InternString("ROUND_FLOOR"), val.NewStringVal(decimal.RoundFloor))
	mod.Dict.Set(val.InternString("ROUND_HALF_DOWN"), val.NewStringVal(decimal.RoundHalfDown))
	mod.Dict.Set(val.InternString("ROUND_HALF_EVEN"), val.NewStringVal(decimal.RoundHalfEven))
	mod.Dict.Set(val.InternString("ROUND_HALF_UP"), val.NewStringVal(decimal.RoundHalfUp))
	mod.Dict.Set(val.InternString("ROUND_UP"), val.NewStringVal(decimal.RoundUp))
	mod.Dict.Set(val.InternString("ROUND_05UP"), val.NewStringVal(decimal.Round05Up))
	// MAX_PREC = 10^18-1
	mod.Dict.Set(val.InternString("MAX_PREC"), val.NewBigIntVal(func() *big.Int { v, _ := new(big.Int).SetString("999999999999999999", 10); return v }()))
	mod.Dict.Set(val.InternString("MAX_EMAX"), val.NewBigIntVal(func() *big.Int { v, _ := new(big.Int).SetString("999999999999999999", 10); return v }()))
	mod.Dict.Set(val.InternString("MIN_EMIN"), val.NewBigIntVal(func() *big.Int { v, _ := new(big.Int).SetString("-999999999999999999", 10); return v }()))
	mod.Dict.Set(val.InternString("MIN_ETINY"), val.NewBigIntVal(func() *big.Int { v, _ := new(big.Int).SetString("-1999999999999999997", 10); return v }()))
	mod.Dict.Set(val.InternString("HAVE_THREADS"), val.BoolVal(true))
	mod.Dict.Set(val.InternString("HAVE_CONTEXTVAR"), val.BoolVal(true))
	mod.Dict.Set(val.InternString("__version__"), val.NewStringVal("1.70"))
	mod.Dict.Set(val.InternString("__libmpdec_version__"), val.NewStringVal("4.0.1"))
	mod.Dict.Set(val.InternString("SPEC_VERSION"), val.NewStringVal("1.70"))
	mod.Dict.Set(val.InternString("IEEE_CONTEXT_MAX_BITS"), val.Int64Val(512))
	mod.Dict.Set(val.InternString("DefaultContext"), decimalWrapContext(decimal.DefaultContext()))
	mod.Dict.Set(val.InternString("BasicContext"), decimalWrapContext(decimal.BasicContext()))
	mod.Dict.Set(val.InternString("ExtendedContext"), decimalWrapContext(decimal.ExtendedContext()))
	mod.Dict.Set(val.InternString("getcontext"), val.NewBuiltinFuncVal("getcontext", decimalGetContextFn))
	mod.Dict.Set(val.InternString("setcontext"), val.NewBuiltinFuncVal("setcontext", decimalSetContextFn))
	mod.Dict.Set(val.InternString("localcontext"), val.NewBuiltinFuncVal("localcontext", decimalLocalContextFn))
	mod.Dict.Set(val.InternString("IEEEContext"), val.NewBuiltinFuncVal("IEEEContext", decimalIEEEContextFn))
	mod.Dict.Set(val.InternString("__getattr__"), val.NewBuiltinFuncVal("__getattr__", decimalGetattrFn))
	return modVal
}
