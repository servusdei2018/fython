package val

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

func RaiseTypeError(ctx *ExecContext, msg string) Value {
	if ctx != nil {
		ctx.Raise(NewTypeError(msg))
		return NoneVal()
	}
	ctx.Raise(NewException(TypeErrorType, msg))
	return NoneVal()
}

func RaiseValueError(ctx *ExecContext, msg string) Value {
	if ctx != nil {
		ctx.Raise(NewValueError(msg))
		return NoneVal()
	}
	ctx.Raise(NewException(ValueErrorType, msg))
	return NoneVal()
}

func RaiseKeyError(ctx *ExecContext, key Value) Value {
	if ctx != nil {
		ctx.Raise(NewKeyError(key))
		return NoneVal()
	}
	ctx.Raise(NewKeyError(key))
	return NoneVal()
}

func RaiseIndexError(ctx *ExecContext, msg string) Value {
	if ctx != nil {
		ctx.Raise(NewIndexError(msg))
		return NoneVal()
	}
	ctx.Raise(NewException(IndexErrorType, msg))
	return NoneVal()
}

func RaiseAttributeError(ctx *ExecContext, targetType *PyType, name Value) Value {
	if ctx != nil {
		ctx.Raise(NewLazyAttributeErrorCtx(ctx, targetType, InternValue(name)))
		return NoneVal()
	}
	tpName := "object"
	if targetType != nil {
		tpName = targetType.Name
	}
	ctx.Raise(NewException(AttributeErrorType, "'"+tpName+"' object has no attribute '"+InternValue(name).AsString()+"'"))
	return NoneVal()
}

func RaiseAttributeErrorMsg(ctx *ExecContext, msg string) Value {
	if ctx != nil {
		ctx.Raise(NewAttributeError(msg))
		return NoneVal()
	}
	ctx.Raise(NewException(AttributeErrorType, msg))
	return NoneVal()
}

func RaiseStopIteration(ctx *ExecContext, val Value) Value {
	if ctx != nil {
		ctx.Raise(NewStopIteration(val))
		return NoneVal()
	}
	ctx.Raise(NewStopIteration(val))
	return NoneVal()
}

func RaiseRuntimeError(ctx *ExecContext, msg string) Value {
	if ctx != nil {
		ctx.Raise(NewRuntimeError(msg))
		return NoneVal()
	}
	ctx.Raise(NewException(RuntimeErrorType, msg))
	return NoneVal()
}

func RaiseZeroDivisionError(ctx *ExecContext, msg string) Value {
	if ctx != nil {
		ctx.Raise(NewZeroDivisionError(msg))
		return NoneVal()
	}
	ctx.Raise(NewException(ZeroDivisionErrorType, msg))
	return NoneVal()
}

func RaiseOverflowError(ctx *ExecContext, msg string) Value {
	if ctx != nil {
		ctx.Raise(NewOverflowError(msg))
		return NoneVal()
	}
	ctx.Raise(NewException(OverflowErrorType, msg))
	return NoneVal()
}

func RaiseImportError(ctx *ExecContext, msg string) Value {
	if ctx != nil {
		ctx.Raise(NewImportError(msg))
		return NoneVal()
	}
	ctx.Raise(NewException(ImportErrorType, msg))
	return NoneVal()
}

func RaiseException(ctx *ExecContext, cls *PyType, msg string) Value {
	if ctx != nil {
		ctx.Raise(NewException(cls, msg))
		return NoneVal()
	}
	ctx.Raise(NewException(cls, msg))
	return NoneVal()
}

func RaiseExceptionVal(ctx *ExecContext, exc Value) Value {
	if ctx != nil {
		ctx.Raise(exc)
		return NoneVal()
	}
	panic(exc)
}

func raiseTypeError(ctx *ExecContext, msg string) Value {
	return RaiseTypeError(ctx, msg)
}

func raiseZeroDivisionError(ctx *ExecContext, msg string) Value {
	return RaiseZeroDivisionError(ctx, msg)
}

func raiseOverflowError(ctx *ExecContext, msg string) Value {
	return RaiseOverflowError(ctx, msg)
}

func raiseValueError(ctx *ExecContext, msg string) Value {
	return RaiseValueError(ctx, msg)
}

// Add performs overflow-safe Python addition (a + b) without an explicit VM context.
func Add(a, b Value) Value {
	return AddCtx(nil, a, b)
}

// AddCtx performs overflow-safe Python addition (a + b) with VM callback context for NbAdd slots.
// Fast path: int64 + int64 with bitwise overflow check (0 allocations when non-overflowing).
// Overflow spill path: promotes to *PyBigInt on signed 64-bit overflow.
// Mixed int/float path: coerces KindInt64 to float64 when paired with KindFloat64.
// Polymorphic fallback: invokes a.Type().Slots.NbAdd directly without string dunder lookup.
func AddCtx(ctx *ExecContext, a, b Value) Value {
	if a.ptr == &tagInt64 && b.ptr == &tagInt64 {
		ai := int64(a.num)
		bi := int64(b.num)
		sum := ai + bi
		if ((ai ^ sum) & (bi ^ sum)) >= 0 {
			return Value{num: uint64(sum), ptr: &tagInt64}
		}
		return addInt64Overflow(ai, bi)
	}

	if a.ptr == &tagFloat64 && b.ptr == &tagFloat64 {
		return Float64Val(math.Float64frombits(a.num) + math.Float64frombits(b.num))
	}
	if a.ptr == &tagInt64 && b.ptr == &tagFloat64 {
		return Float64Val(float64(int64(a.num)) + math.Float64frombits(b.num))
	}
	if a.ptr == &tagFloat64 && b.ptr == &tagInt64 {
		return Float64Val(math.Float64frombits(a.num) + float64(int64(b.num)))
	}

	return addSlow(ctx, a, b)
}

//go:noinline
func addInt64Overflow(ai, bi int64) Value {
	obj := &PyBigInt{
		Header: ObjectHeader{Kind: KindBigInt, Type: BigIntType},
	}
	var bigA, bigB big.Int
	bigA.SetInt64(ai)
	bigB.SetInt64(bi)
	obj.Val.Add(&bigA, &bigB)
	return Value{num: 0, ptr: &obj.Header}
}

//go:noinline
func addSlow(ctx *ExecContext, a, b Value) Value {
	aType := a.Type()
	bType := b.Type()
	isStrictSub := aType != bType && IsSubclass(bType, aType)

	// 1. Subclass reflected precedence
	if isStrictSub && bType.dunderRAdd.ptr != nil {
		res := ctx.Invoke2(bType.dunderRAdd, b, a)
		if !res.IsNotImplemented() {
			return res
		}
	}

	// 2. Forward __add__
	if nbAdd := aType.Slots.NbAdd; nbAdd != nil {
		res := nbAdd(ctx, a, b)
		if !res.IsNotImplemented() {
			return res
		}
	} else if aType.dunderAdd.ptr != nil {
		res := ctx.Invoke2(aType.dunderAdd, a, b)
		if !res.IsNotImplemented() {
			return res
		}
	}

	// 3. Reflected __radd__
	if !isStrictSub && bType.dunderRAdd.ptr != nil {
		res := ctx.Invoke2(bType.dunderRAdd, b, a)
		if !res.IsNotImplemented() {
			return res
		}
	}

	if a.IsAnyString() {
		return raiseTypeError(ctx, "can only concatenate str (not \""+bType.Name+"\") to str")
	}
	if a.IsList() {
		return raiseTypeError(ctx, "can only concatenate list (not \""+bType.Name+"\") to list")
	}

	return raiseTypeError(ctx, "unsupported operand type(s) for +: '"+aType.Name+"' and '"+bType.Name+"'")
}

func numericNbAdd(ctx *ExecContext, a, b Value) Value {
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		ai := int64(a.num)
		bi := int64(b.num)
		sum := ai + bi
		if ((ai ^ sum) & (bi ^ sum)) >= 0 {
			return Value{num: uint64(sum), ptr: &tagInt64}
		}
		return addInt64Overflow(ai, bi)
	}
	if (a.ptr == &tagFloat64 || b.ptr == &tagFloat64) &&
		(a.ptr == &tagInt64 || a.ptr == &tagBool || a.ptr == &tagFloat64 || a.ptr.Kind == KindBigInt) &&
		(b.ptr == &tagInt64 || b.ptr == &tagBool || b.ptr == &tagFloat64 || b.ptr.Kind == KindBigInt) {
		return Float64Val(toFloat64(a) + toFloat64(b))
	}
	if (a.ptr.Kind == KindBigInt || a.ptr == &tagInt64 || a.ptr == &tagBool) &&
		(b.ptr.Kind == KindBigInt || b.ptr == &tagInt64 || b.ptr == &tagBool) {
		var la, lb [4]uint64
		if unsignedLimbs(a, &la) && unsignedLimbs(b, &lb) {
			var out [4]uint64
			var carry uint64
			c0, c1 := bits.Add64(la[0], lb[0], 0)
			out[0] = c0
			c1a, c2 := bits.Add64(la[1], lb[1], c1)
			out[1] = c1a
			c2a, c3 := bits.Add64(la[2], lb[2], c2)
			out[2] = c2a
			c3a, c4 := bits.Add64(la[3], lb[3], c3)
			out[3] = c3a
			carry = c4
			_ = carry
			if carry == 0 {
				return limbsToValue(&out)
			}
		}
		obj := &PyBigInt{Header: ObjectHeader{Kind: KindBigInt, Type: BigIntType}}
		var tmpA, tmpB big.Int
		bigA, bigB := bigIntPair(a, b, &tmpA, &tmpB)
		obj.Val.Add(bigA, bigB)
		return Value{num: 0, ptr: &obj.Header}
	}
	if r, ok := complexBinaryAny('+', a, b); ok {
		return r
	}
	return NotImplementedVal()
}

func strNbAdd(ctx *ExecContext, a, b Value) Value {
	if a.IsAnyString() && b.IsAnyString() {
		return ConcatStrings(a, b)
	}
	return NotImplementedVal()
}

func listNbAdd(ctx *ExecContext, a, b Value) Value {
	if a.ptr.Kind == KindList && b.ptr.Kind == KindList {
		la := a.AsList().CopyItems()
		lb := b.AsList().CopyItems()
		merged := make([]Value, len(la)+len(lb))
		copy(merged, la)
		copy(merged[len(la):], lb)
		return NewListVal(merged...)
	}
	return NotImplementedVal()
}

// Sub performs overflow-safe Python subtraction (a - b) without an explicit VM context.
func Sub(a, b Value) Value {
	return SubCtx(nil, a, b)
}

// SubCtx performs overflow-safe Python subtraction (a - b) with VM callback context for NbSub slots.
func SubCtx(ctx *ExecContext, a, b Value) Value {
	if a.ptr == &tagInt64 && b.ptr == &tagInt64 {
		ai := int64(a.num)
		bi := int64(b.num)
		diff := ai - bi
		if ((ai ^ bi) & (ai ^ diff)) >= 0 {
			return Value{num: uint64(diff), ptr: &tagInt64}
		}
		return subInt64Overflow(ai, bi)
	}

	if a.ptr == &tagFloat64 && b.ptr == &tagFloat64 {
		return Float64Val(math.Float64frombits(a.num) - math.Float64frombits(b.num))
	}
	if a.ptr == &tagInt64 && b.ptr == &tagFloat64 {
		return Float64Val(float64(int64(a.num)) - math.Float64frombits(b.num))
	}
	if a.ptr == &tagFloat64 && b.ptr == &tagInt64 {
		return Float64Val(math.Float64frombits(a.num) - float64(int64(b.num)))
	}

	return subSlow(ctx, a, b)
}

//go:noinline
func subInt64Overflow(ai, bi int64) Value {
	obj := &PyBigInt{
		Header: ObjectHeader{Kind: KindBigInt, Type: BigIntType},
	}
	var bigA, bigB big.Int
	bigA.SetInt64(ai)
	bigB.SetInt64(bi)
	obj.Val.Sub(&bigA, &bigB)
	return Value{num: 0, ptr: &obj.Header}
}

//go:noinline
func subSlow(ctx *ExecContext, a, b Value) Value {
	if a.IsSet() && b.IsSet() {
		return a.AsSet().Difference(b.AsSet())
	}
	aType := a.Type()
	bType := b.Type()
	isStrictSub := aType != bType && IsSubclass(bType, aType)

	// 1. Subclass reflected precedence
	if isStrictSub && bType.dunderRSub.ptr != nil {
		res := ctx.Invoke2(bType.dunderRSub, b, a)
		if !res.IsNotImplemented() {
			return res
		}
	}

	// 2. Forward __sub__
	if nbSub := aType.Slots.NbSub; nbSub != nil {
		res := nbSub(ctx, a, b)
		if !res.IsNotImplemented() {
			return res
		}
	} else if aType.dunderSub.ptr != nil {
		res := ctx.Invoke2(aType.dunderSub, a, b)
		if !res.IsNotImplemented() {
			return res
		}
	}

	// 3. Reflected __rsub__
	if !isStrictSub && bType.dunderRSub.ptr != nil {
		res := ctx.Invoke2(bType.dunderRSub, b, a)
		if !res.IsNotImplemented() {
			return res
		}
	}

	return raiseTypeError(ctx, "unsupported operand type(s) for -: '"+aType.Name+"' and '"+bType.Name+"'")
}

func numericNbSub(ctx *ExecContext, a, b Value) Value {
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		ai := int64(a.num)
		bi := int64(b.num)
		diff := ai - bi
		if ((ai ^ bi) & (ai ^ diff)) >= 0 {
			return Value{num: uint64(diff), ptr: &tagInt64}
		}
		return subInt64Overflow(ai, bi)
	}
	if (a.ptr == &tagFloat64 || b.ptr == &tagFloat64) &&
		(a.ptr == &tagInt64 || a.ptr == &tagBool || a.ptr == &tagFloat64 || a.ptr.Kind == KindBigInt) &&
		(b.ptr == &tagInt64 || b.ptr == &tagBool || b.ptr == &tagFloat64 || b.ptr.Kind == KindBigInt) {
		return Float64Val(toFloat64(a) - toFloat64(b))
	}
	if (a.ptr.Kind == KindBigInt || a.ptr == &tagInt64 || a.ptr == &tagBool) &&
		(b.ptr.Kind == KindBigInt || b.ptr == &tagInt64 || b.ptr == &tagBool) {
		var la, lb [4]uint64
		if unsignedLimbs(a, &la) && unsignedLimbs(b, &lb) && cmpLimbs(&la, &lb) >= 0 {
			var out [4]uint64
			b0, b1 := bits.Sub64(la[0], lb[0], 0)
			out[0] = b0
			b1a, b2 := bits.Sub64(la[1], lb[1], b1)
			out[1] = b1a
			b2a, b3 := bits.Sub64(la[2], lb[2], b2)
			out[2] = b2a
			b3a, _ := bits.Sub64(la[3], lb[3], b3)
			out[3] = b3a
			return limbsToValue(&out)
		}
		obj := &PyBigInt{Header: ObjectHeader{Kind: KindBigInt, Type: BigIntType}}
		var tmpA, tmpB big.Int
		bigA, bigB := bigIntPair(a, b, &tmpA, &tmpB)
		obj.Val.Sub(bigA, bigB)
		return Value{num: 0, ptr: &obj.Header}
	}
	if r, ok := complexBinaryAny('-', a, b); ok {
		return r
	}
	return NotImplementedVal()
}

// Mul performs overflow-safe Python multiplication (a * b) without an explicit VM context.
func Mul(a, b Value) Value {
	return MulCtx(nil, a, b)
}

// MulCtx performs overflow-safe Python multiplication (a * b) with VM callback context for NbMul slots.
func MulCtx(ctx *ExecContext, a, b Value) Value {
	if a.ptr == &tagInt64 && b.ptr == &tagInt64 {
		ai := int64(a.num)
		bi := int64(b.num)
		hi, lo := mul64Signed(ai, bi)
		// Signed 128-bit result fits in int64 iff hi == (int64(lo) >> 63).
		if hi == (int64(lo) >> 63) {
			return Value{num: lo, ptr: &tagInt64}
		}
		return mulInt64Overflow(ai, bi)
	}

	if a.ptr == &tagFloat64 && b.ptr == &tagFloat64 {
		return Float64Val(math.Float64frombits(a.num) * math.Float64frombits(b.num))
	}
	if a.ptr == &tagInt64 && b.ptr == &tagFloat64 {
		return Float64Val(float64(int64(a.num)) * math.Float64frombits(b.num))
	}
	if a.ptr == &tagFloat64 && b.ptr == &tagInt64 {
		return Float64Val(math.Float64frombits(a.num) * float64(int64(b.num)))
	}

	return mulSlow(ctx, a, b)
}

// mul64Signed computes the 128-bit signed product of a and b using math/bits.Mul64.
func mul64Signed(a, b int64) (hi int64, lo uint64) {
	uHi, uLo := bits.Mul64(uint64(a), uint64(b))
	hi = int64(uHi)
	if a < 0 {
		hi -= b
	}
	if b < 0 {
		hi -= a
	}
	return hi, uLo
}

//go:noinline
func mulInt64Overflow(ai, bi int64) Value {
	obj := &PyBigInt{
		Header: ObjectHeader{Kind: KindBigInt, Type: BigIntType},
	}
	var bigA, bigB big.Int
	bigA.SetInt64(ai)
	bigB.SetInt64(bi)
	obj.Val.Mul(&bigA, &bigB)
	return Value{num: 0, ptr: &obj.Header}
}

//go:noinline
func mulReflectedNative(ctx *ExecContext, a, b Value, bType *PyType) Value {
	// Only native order-tolerant slots (str/bytes/bytearray) reach here:
	// b defines no forward __mul__, so Slots.NbMul is the native
	// implementation accepting (left, right) in either order.
	if nbMul := bType.Slots.NbMul; nbMul != nil {
		return nbMul(ctx, a, b)
	}
	return NotImplementedVal()
}

//go:noinline
func mulReflectedDunder(ctx *ExecContext, b, a Value, bType *PyType) Value {
	if bType.dunderRMul.ptr != nil {
		return ctx.Invoke2(bType.dunderRMul, b, a)
	}
	return NotImplementedVal()
}

//go:noinline
func mulSlow(ctx *ExecContext, a, b Value) Value {
	aType := a.Type()
	bType := b.Type()
	isStrictSub := aType != bType && IsSubclass(bType, aType)

	// 1. Subclass reflected precedence
	if isStrictSub && bType.dunderRMul.ptr != nil {
		res := ctx.Invoke2(bType.dunderRMul, b, a)
		if !res.IsNotImplemented() {
			return res
		}
	}

	// 2. Forward __mul__
	if nbMul := aType.Slots.NbMul; nbMul != nil {
		res := nbMul(ctx, a, b)
		if !res.IsNotImplemented() {
			return res
		}
	} else if aType.dunderMul.ptr != nil {
		res := ctx.Invoke2(aType.dunderMul, a, b)
		if !res.IsNotImplemented() {
			return res
		}
	}

	// 3. Reflected __rmul__
	if !isStrictSub {
		// Hazard: bType.Slots.NbMul may be the dunder trampoline
		// dispatching on a.Type().dunderMul (wrong operand) when b
		// defines __mul__. Only call the slot when b has no forward
		// __mul__ (native order-tolerant slot such as str/bytes).
		if bType.dunderMul.ptr == nil {
			if res := mulReflectedNative(ctx, a, b, bType); !res.IsNotImplemented() {
				return res
			}
		}
		if res := mulReflectedDunder(ctx, b, a, bType); !res.IsNotImplemented() {
			return res
		}
	}

	return raiseTypeError(ctx, "unsupported operand type(s) for *: '"+aType.Name+"' and '"+bType.Name+"'")
}

func numericNbMul(ctx *ExecContext, a, b Value) Value {
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		ai := int64(a.num)
		bi := int64(b.num)
		hi, lo := mul64Signed(ai, bi)
		if hi == (int64(lo) >> 63) {
			return Value{num: lo, ptr: &tagInt64}
		}
		return mulInt64Overflow(ai, bi)
	}
	if (a.ptr == &tagFloat64 || b.ptr == &tagFloat64) &&
		(a.ptr == &tagInt64 || a.ptr == &tagBool || a.ptr == &tagFloat64 || a.ptr.Kind == KindBigInt) &&
		(b.ptr == &tagInt64 || b.ptr == &tagBool || b.ptr == &tagFloat64 || b.ptr.Kind == KindBigInt) {
		return Float64Val(toFloat64(a) * toFloat64(b))
	}
	if (a.ptr.Kind == KindBigInt || a.ptr == &tagInt64 || a.ptr == &tagBool) &&
		(b.ptr.Kind == KindBigInt || b.ptr == &tagInt64 || b.ptr == &tagBool) {
		obj := &PyBigInt{Header: ObjectHeader{Kind: KindBigInt, Type: BigIntType}}
		var tmpA, tmpB big.Int
		bigA, bigB := bigIntPair(a, b, &tmpA, &tmpB)
		obj.Val.Mul(bigA, bigB)
		return Value{num: 0, ptr: &obj.Header}
	}
	if r, ok := complexBinaryAny('*', a, b); ok {
		return r
	}
	return NotImplementedVal()
}

// LessThan performs Python less-than comparison (a < b) and returns a KindBool Value.
const (
	CmpLT uint8 = iota
	CmpLTE
	CmpEQ
	CmpNEQ
	CmpGT
	CmpGTE
	CmpIN
	CmpNOTIN
	CmpIS
	CmpISNOT
)

// RichCompare performs complete Python 3 rich comparisons (a <op> b)
// with subclass reflected precedence and NotImplemented fallback.
func getCompareDunder(tp *PyType, operation uint8) Value {
	if tp == nil {
		return Value{}
	}
	switch operation {
	case CmpLT:
		return tp.dunderLt
	case CmpLTE:
		return tp.dunderLe
	case CmpEQ:
		return tp.dunderEq
	case CmpNEQ:
		return tp.dunderNe
	case CmpGT:
		return tp.dunderGt
	case CmpGTE:
		return tp.dunderGe
	}
	return Value{}
}

func invokeCompareDunder(ctx *ExecContext, fn, self, other Value, tp *PyType) Value {
	if fn.IsFunction() {
		return ctx.Invoke2(fn, self, other)
	}
	if fn.IsBuiltinFunc() {
		if fn.AsBuiltinFunc().NoBind {
			return ctx.Invoke1(fn, other)
		}
		return ctx.Invoke2(fn, self, other)
	}
	if descrGet := fn.Type().Slots.TpDescrGet; descrGet != nil {
		bound := descrGet(ctx, fn, self, tp)
		return ctx.Invoke1(bound, other)
	}
	return ctx.Invoke2(fn, self, other)
}

func RichCompare(ctx *ExecContext, a, b Value, op uint8) Value {
	// Fast path for identical integers
	if a.ptr == &tagInt64 && b.ptr == &tagInt64 {
		ai := int64(a.num)
		bi := int64(b.num)
		switch op {
		case CmpLT:
			return BoolVal(ai < bi)
		case CmpLTE:
			return BoolVal(ai <= bi)
		case CmpEQ:
			return BoolVal(ai == bi)
		case CmpNEQ:
			return BoolVal(ai != bi)
		case CmpGT:
			return BoolVal(ai > bi)
		case CmpGTE:
			return BoolVal(ai >= bi)
		case CmpIS:
			return BoolVal(ai == bi)
		case CmpISNOT:
			return BoolVal(ai != bi)
		}
	}

	// Fast path for unboxed int64/bool pairs (avoids big.NewInt allocation)
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		ai := int64(a.num)
		bi := int64(b.num)
		switch op {
		case CmpLT:
			return BoolVal(ai < bi)
		case CmpLTE:
			return BoolVal(ai <= bi)
		case CmpEQ:
			return BoolVal(ai == bi)
		case CmpNEQ:
			return BoolVal(ai != bi)
		case CmpGT:
			return BoolVal(ai > bi)
		case CmpGTE:
			return BoolVal(ai >= bi)
		case CmpIS:
			return BoolVal(a.ptr == b.ptr && a.num == b.num)
		case CmpISNOT:
			return BoolVal(a.ptr != b.ptr || a.num != b.num)
		}
	}

	if isAnyInt(a) && isAnyInt(b) {
		var la, lb [4]uint64
		if unsignedLimbs(a, &la) && unsignedLimbs(b, &lb) {
			cmp := cmpLimbs(&la, &lb)
			switch op {
			case CmpLT:
				return BoolVal(cmp < 0)
			case CmpLTE:
				return BoolVal(cmp <= 0)
			case CmpEQ:
				return BoolVal(cmp == 0)
			case CmpNEQ:
				return BoolVal(cmp != 0)
			case CmpGT:
				return BoolVal(cmp > 0)
			case CmpGTE:
				return BoolVal(cmp >= 0)
			}
		}
		var tmpA, tmpB big.Int
		bigA, bigB := bigIntPair(a, b, &tmpA, &tmpB)
		cmp := bigA.Cmp(bigB)
		switch op {
		case CmpLT:
			return BoolVal(cmp < 0)
		case CmpLTE:
			return BoolVal(cmp <= 0)
		case CmpEQ:
			return BoolVal(cmp == 0)
		case CmpNEQ:
			return BoolVal(cmp != 0)
		case CmpGT:
			return BoolVal(cmp > 0)
		case CmpGTE:
			return BoolVal(cmp >= 0)
		}
	}

	// Identity comparisons: IS, IS_NOT
	if op == CmpIS {
		return BoolVal(a.ptr == b.ptr && a.num == b.num)
	}
	if op == CmpISNOT {
		return BoolVal(a.ptr != b.ptr || a.num != b.num)
	}

	// Containment tests: IN, NOT_IN
	if op == CmpIN {
		return InCtx(ctx, a, b)
	}
	if op == CmpNOTIN {
		return NotInCtx(ctx, a, b)
	}

	if op == CmpEQ || op == CmpNEQ {
		if a.Kind() == KindMappingProxy {
			a = a.AsMappingProxy().Mapping
		}
		if b.Kind() == KindMappingProxy {
			b = b.AsMappingProxy().Mapping
		}
	}

	if a.ptr.Kind == KindComplex || b.ptr.Kind == KindComplex {
		if r, ok := complexCompare(a, b, op); ok {
			return r
		}
	}

	aType := a.Type()
	bType := b.Type()

	var reflectedOp uint8
	switch op {
	case CmpLT:
		reflectedOp = CmpGT
	case CmpLTE:
		reflectedOp = CmpGTE
	case CmpEQ:
		reflectedOp = CmpEQ
	case CmpNEQ:
		reflectedOp = CmpNEQ
	case CmpGT:
		reflectedOp = CmpLT
	case CmpGTE:
		reflectedOp = CmpLTE
	}

	if aType == bType {
		// Exact concrete same-type fast path: skip IsSubclass and avoid
		// duplicate reflected dunder lookup for symmetric == / !=.
		if fn := getCompareDunder(aType, op); fn.ptr != nil {
			res := invokeCompareDunder(ctx, fn, a, b, aType)
			if !res.IsNotImplemented() {
				return res
			}
		}
		if reflectedOp != op {
			if rFn := getCompareDunder(bType, reflectedOp); rFn.ptr != nil {
				res := invokeCompareDunder(ctx, rFn, b, a, bType)
				if !res.IsNotImplemented() {
					return res
				}
			}
		}
	} else {
		isStrictSub := IsSubclass(bType, aType)

		// 1. If b is a strict subclass of a and defines the reflected comparison, try b first!
		if isStrictSub {
			if rFn := getCompareDunder(bType, reflectedOp); rFn.ptr != nil {
				res := invokeCompareDunder(ctx, rFn, b, a, bType)
				if !res.IsNotImplemented() {
					return res
				}
			}
		}

		// 2. Try a's comparison operator
		if fn := getCompareDunder(aType, op); fn.ptr != nil {
			res := invokeCompareDunder(ctx, fn, a, b, aType)
			if !res.IsNotImplemented() {
				return res
			}
		}

		// 3. Try b's reflected comparison operator (if not tried already)
		if !isStrictSub {
			if rFn := getCompareDunder(bType, reflectedOp); rFn.ptr != nil {
				res := invokeCompareDunder(ctx, rFn, b, a, bType)
				if !res.IsNotImplemented() {
					return res
				}
			}
		}
	}

	// 4. Primitive / Built-in type fallbacks
	if a.ptr == &tagFloat64 || b.ptr == &tagFloat64 || a.ptr == &tagInt64 || b.ptr == &tagInt64 || a.ptr.Kind == KindBigInt || b.ptr.Kind == KindBigInt {
		if (a.ptr == &tagFloat64 || a.ptr == &tagInt64 || a.ptr == &tagBool || a.ptr.Kind == KindBigInt) &&
			(b.ptr == &tagFloat64 || b.ptr == &tagInt64 || b.ptr == &tagBool || b.ptr.Kind == KindBigInt) {
			af := toFloat64(a)
			bf := toFloat64(b)
			switch op {
			case CmpLT:
				return BoolVal(af < bf)
			case CmpLTE:
				return BoolVal(af <= bf)
			case CmpEQ:
				return BoolVal(af == bf)
			case CmpNEQ:
				return BoolVal(af != bf)
			case CmpGT:
				return BoolVal(af > bf)
			case CmpGTE:
				return BoolVal(af >= bf)
			}
		}
	}

	if (a.ptr == &tagInlineStr || a.ptr.Kind == KindString) &&
		(b.ptr == &tagInlineStr || b.ptr.Kind == KindString) {
		switch op {
		case CmpLT:
			return BoolVal(StringCompare(a, b) < 0)
		case CmpLTE:
			return BoolVal(StringCompare(a, b) <= 0)
		case CmpEQ:
			return BoolVal(StringEquals(a, b))
		case CmpNEQ:
			return BoolVal(!StringEquals(a, b))
		case CmpGT:
			return BoolVal(StringCompare(a, b) > 0)
		case CmpGTE:
			return BoolVal(StringCompare(a, b) >= 0)
		}
	}

	if isBytesLike(a) && isBytesLike(b) {
		return bytesOrderRichCompare(a, b, op)
	}

	// Python data model: if __ne__ is not defined, delegate != to negated ==
	if op == CmpNEQ && ((aType != nil && aType.dunderEq.ptr != nil) || (bType != nil && bType.dunderEq.ptr != nil)) {
		return BoolVal(!RichCompare(ctx, a, b, CmpEQ).IsTruthy())
	}

	if a.ptr.Kind == KindTuple && b.ptr.Kind == KindTuple {
		return compareSliceRich(ctx, a.AsTuple().Items, b.AsTuple().Items, op)
	}
	if a.ptr.Kind == KindList && b.ptr.Kind == KindList {
		return compareSliceRich(ctx, a.AsList().Items, b.AsList().Items, op)
	}
	if a.ptr.Kind == KindSet && b.ptr.Kind == KindSet {
		sa := a.AsSet()
		sb := b.AsSet()
		switch op {
		case CmpEQ:
			return BoolVal(sa.Len() == sb.Len() && sa.IsSubset(sb))
		case CmpNEQ:
			return BoolVal(sa.Len() != sb.Len() || !sa.IsSubset(sb))
		case CmpLTE:
			return BoolVal(sa.IsSubset(sb))
		case CmpLT:
			return BoolVal(sa.Len() < sb.Len() && sa.IsSubset(sb))
		case CmpGTE:
			return BoolVal(sb.IsSubset(sa))
		case CmpGT:
			return BoolVal(sa.Len() > sb.Len() && sb.IsSubset(sa))
		}
	}

	// 5. Final fallback for EQ / NEQ uses structural/identity equality
	if op == CmpEQ {
		return BoolVal(equalsStructural(a, b))
	}
	if op == CmpNEQ {
		return BoolVal(!equalsStructural(a, b))
	}

	opSymbols := [...]string{"<", "<=", "==", "!=", ">", ">="}
	symbol := "comparison"
	if int(op) < len(opSymbols) {
		symbol = opSymbols[op]
	}
	return raiseTypeError(ctx, "'"+symbol+"' not supported between instances of '"+aType.Name+"' and '"+bType.Name+"'")
}

// CompareTuplesFast compares two exact PyTuple values (Header.Type == TupleType)
// for op <= CmpGTE without entering RichCompare's dunder lookup.
func CompareTuplesFast(ctx *ExecContext, a, b Value, op uint8) Value {
	return compareSliceRich(ctx, a.AsTuple().Items, b.AsTuple().Items, op)
}

func cmpOrderedInt(c int, op uint8) bool {
	switch op {
	case CmpLT:
		return c < 0
	case CmpLTE:
		return c <= 0
	case CmpGT:
		return c > 0
	case CmpGTE:
		return c >= 0
	}
	return false
}

// sentinelKind identifies no-slot ordering singletons used in version keys.
// Returns 1 for the upper sentinel, -1 for the lower sentinel, 0 otherwise.
func sentinelKind(v Value) int8 {
	if v.ptr == nil || v.ptr.Kind != KindInstance {
		return 0
	}
	t := v.Type()
	if t == nil {
		return 0
	}
	if t.Name != "InfinityType" && t.Name != "NegativeInfinityType" {
		return 0
	}
	if len(v.AsInstance().Slots) != 0 {
		return 0
	}
	if t.Name == "InfinityType" {
		return 1
	}
	return -1
}

// sentinelCmp orders sentinels against each other and ordinary values without
// invoking Python dunders. Upper sentinel sorts after everything except itself;
// lower sentinel sorts before everything except itself.
func sentinelCmp(aKind, bKind int8, op uint8) (bool, bool) {
	if aKind == 0 && bKind == 0 {
		return false, false
	}
	if aKind != 0 && bKind != 0 {
		if aKind == bKind {
			switch op {
			case CmpEQ, CmpLTE, CmpGTE:
				return true, true
			case CmpNEQ, CmpLT, CmpGT:
				return false, true
			}
			return false, false
		}
		switch op {
		case CmpEQ:
			return false, true
		case CmpNEQ:
			return true, true
		case CmpLT, CmpLTE:
			return aKind < bKind, true
		case CmpGT, CmpGTE:
			return aKind > bKind, true
		}
		return false, false
	}
	if aKind == 1 || bKind == -1 {
		switch op {
		case CmpEQ:
			return false, true
		case CmpNEQ:
			return true, true
		case CmpLT, CmpLTE:
			return false, true
		case CmpGT, CmpGTE:
			return true, true
		}
		return false, false
	}
	if aKind == -1 || bKind == 1 {
		switch op {
		case CmpEQ:
			return false, true
		case CmpNEQ:
			return true, true
		case CmpLT, CmpLTE:
			return true, true
		case CmpGT, CmpGTE:
			return false, true
		}
		return false, false
	}
	return false, false
}

// isExactStrVal reports whether v is an inline or exact-str heap string, the
// two representations whose UTF-8 bytes compare in code-point order.
func isExactStrVal(v Value) bool {
	p := v.ptr
	return p == &tagInlineStr || (p != nil && p.Kind == KindString && p.Type == StrType)
}

func compareSliceRich(ctx *ExecContext, ia, ib []Value, op uint8) Value {
	switch op {
	case CmpEQ:
		if len(ia) != len(ib) {
			return BoolVal(false)
		}
		i := 0
		// Dense primitive-run fast path: consume leading runs of equal
		// non-float values, int/bool pairs, and exact-str pairs directly,
		// falling back to the general loop on the first non-primitive or
		// mismatched element.
		for i < len(ia) {
			ea, eb := ia[i], ib[i]
			if ea == eb {
				if ea.ptr != &tagFloat64 {
					i++
					continue
				}
				break
			}
			pa, pb := ea.ptr, eb.ptr
			aInt := pa == &tagInt64 || pa == &tagBool
			bInt := pb == &tagInt64 || pb == &tagBool
			if aInt && bInt {
				if int64(ea.num) != int64(eb.num) {
					return BoolVal(false)
				}
				i++
				continue
			}
			if aInt || bInt || pa == &tagFloat64 || pb == &tagFloat64 {
				break
			}
			if isExactStrVal(ea) && isExactStrVal(eb) {
				if !StringEquals(ea, eb) {
					return BoolVal(false)
				}
				i++
				continue
			}
			break
		}
		for ; i < len(ia); i++ {
			ea, eb := ia[i], ib[i]
			if ea == eb && ea.ptr != &tagFloat64 {
				continue
			}
			if ea.IsNone() && eb.IsNone() {
				continue
			}
			if (ea.ptr == &tagInt64 || ea.ptr == &tagBool) && (eb.ptr == &tagInt64 || eb.ptr == &tagBool) {
				if int64(ea.num) != int64(eb.num) {
					return BoolVal(false)
				}
				continue
			}
			if ea.ptr == &tagFloat64 && eb.ptr == &tagFloat64 {
				if math.Float64frombits(ea.num) != math.Float64frombits(eb.num) {
					return BoolVal(false)
				}
				continue
			}
			if ea.ptr != nil && eb.ptr != nil && ea.ptr.Kind == KindString && eb.ptr.Kind == KindString &&
				(ea.ptr.Flags&FlagInterned) != 0 && (eb.ptr.Flags&FlagInterned) != 0 {
				if ea.ptr != eb.ptr {
					return BoolVal(false)
				}
				continue
			}
			if (ea.ptr == &tagInlineStr || (ea.ptr.Kind == KindString && ea.ptr.Type == StrType)) &&
				(eb.ptr == &tagInlineStr || (eb.ptr.Kind == KindString && eb.ptr.Type == StrType)) {
				if !StringEquals(ea, eb) {
					return BoolVal(false)
				}
				continue
			}
			if (ea.ptr == &tagNone || ea.ptr == &tagBool) && (eb.ptr == &tagNone || eb.ptr == &tagBool) {
				return BoolVal(false)
			}
			if ea.ptr.Kind == KindTuple && eb.ptr.Kind == KindTuple && ea.ptr.Type == TupleType && eb.ptr.Type == TupleType {
				res := compareSliceRich(ctx, ea.AsTuple().Items, eb.AsTuple().Items, CmpEQ)
				if ctx != nil && ctx.HasException() {
					return Value{}
				}
				if !res.IsTruthy() {
					return BoolVal(false)
				}
				continue
			}
			if (ea.ptr != nil && ea.ptr.Kind == KindInstance) || (eb.ptr != nil && eb.ptr.Kind == KindInstance) {
				if ak, bk := sentinelKind(ea), sentinelKind(eb); ak != 0 || bk != 0 {
					if res, ok := sentinelCmp(ak, bk, CmpEQ); ok {
						if !res {
							return BoolVal(false)
						}
						continue
					}
				}
			}
			res := RichCompare(ctx, ea, eb, CmpEQ)
			if ctx != nil && ctx.HasException() {
				return Value{}
			}
			if !res.IsTruthy() {
				return BoolVal(false)
			}
		}
		return BoolVal(true)
	case CmpNEQ:
		eq := compareSliceRich(ctx, ia, ib, CmpEQ)
		if ctx != nil && ctx.HasException() {
			return Value{}
		}
		return BoolVal(!eq.IsTruthy())
	case CmpLT, CmpLTE, CmpGT, CmpGTE:
		minLen := min(len(ia), len(ib))
		i := 0
		// Dense primitive-run fast path: compare leading runs of equal
		// non-float values, int/bool pairs, and exact-str pairs directly,
		// falling back to the general loop on the first non-primitive or
		// mismatched element. UTF-8 byte order equals code-point order, so
		// str-str pairs compare without rune decoding.
		for i < minLen {
			ea, eb := ia[i], ib[i]
			if ea == eb {
				if ea.ptr != &tagFloat64 {
					i++
					continue
				}
				break
			}
			pa, pb := ea.ptr, eb.ptr
			aInt := pa == &tagInt64 || pa == &tagBool
			bInt := pb == &tagInt64 || pb == &tagBool
			if aInt && bInt {
				ai, bi := int64(ea.num), int64(eb.num)
				if ai != bi {
					if ai < bi {
						return BoolVal(cmpOrderedInt(-1, op))
					}
					return BoolVal(cmpOrderedInt(1, op))
				}
				i++
				continue
			}
			if aInt || bInt || pa == &tagFloat64 || pb == &tagFloat64 {
				break
			}
			if isExactStrVal(ea) && isExactStrVal(eb) {
				c := StringCompare(ea, eb)
				if c == 0 {
					i++
					continue
				}
				return BoolVal(cmpOrderedInt(c, op))
			}
			break
		}
		for ; i < minLen; i++ {
			ea, eb := ia[i], ib[i]
			if ea == eb && ea.ptr != &tagFloat64 {
				continue
			}
			if ea.IsNone() && eb.IsNone() {
				continue
			}
			if (ea.ptr == &tagInt64 || ea.ptr == &tagBool) && (eb.ptr == &tagInt64 || eb.ptr == &tagBool) {
				ai, bi := int64(ea.num), int64(eb.num)
				if ai == bi {
					continue
				}
				switch op {
				case CmpLT:
					return BoolVal(ai < bi)
				case CmpLTE:
					return BoolVal(ai <= bi)
				case CmpGT:
					return BoolVal(ai > bi)
				case CmpGTE:
					return BoolVal(ai >= bi)
				}
			}
			if ea.ptr == &tagFloat64 && eb.ptr == &tagFloat64 {
				af, bf := math.Float64frombits(ea.num), math.Float64frombits(eb.num)
				if af == bf {
					continue
				}
				switch op {
				case CmpLT:
					return BoolVal(af < bf)
				case CmpLTE:
					return BoolVal(af <= bf)
				case CmpGT:
					return BoolVal(af > bf)
				case CmpGTE:
					return BoolVal(af >= bf)
				}
			}
			if (ea.ptr == &tagInlineStr || (ea.ptr.Kind == KindString && ea.ptr.Type == StrType)) &&
				(eb.ptr == &tagInlineStr || (eb.ptr.Kind == KindString && eb.ptr.Type == StrType)) {
				c := StringCompare(ea, eb)
				if c == 0 {
					continue
				}
				return BoolVal(cmpOrderedInt(c, op))
			}
			if ea.ptr.Kind == KindTuple && eb.ptr.Kind == KindTuple && ea.ptr.Type == TupleType && eb.ptr.Type == TupleType {
				eq := compareSliceRich(ctx, ea.AsTuple().Items, eb.AsTuple().Items, CmpEQ)
				if ctx != nil && ctx.HasException() {
					return Value{}
				}
				if !eq.IsTruthy() {
					return compareSliceRich(ctx, ea.AsTuple().Items, eb.AsTuple().Items, op)
				}
				continue
			}
			if (ea.ptr != nil && ea.ptr.Kind == KindInstance) || (eb.ptr != nil && eb.ptr.Kind == KindInstance) {
				if ak, bk := sentinelKind(ea), sentinelKind(eb); ak != 0 || bk != 0 {
					if res, ok := sentinelCmp(ak, bk, op); ok {
						return BoolVal(res)
					}
				}
			}
			eq := RichCompare(ctx, ea, eb, CmpEQ)
			if ctx != nil && ctx.HasException() {
				return Value{}
			}
			if !eq.IsTruthy() {
				return RichCompare(ctx, ea, eb, op)
			}
		}
		switch op {
		case CmpLT:
			return BoolVal(len(ia) < len(ib))
		case CmpLTE:
			return BoolVal(len(ia) <= len(ib))
		case CmpGT:
			return BoolVal(len(ia) > len(ib))
		case CmpGTE:
			return BoolVal(len(ia) >= len(ib))
		}
	}
	return BoolVal(false)
}

func LessThan(a, b Value) Value {
	return RichCompare(nil, a, b, CmpLT)
}

// GreaterThan performs Python greater-than comparison (a > b).
func GreaterThan(a, b Value) Value {
	return RichCompare(nil, a, b, CmpGT)
}

// LessOrEqual performs Python less-or-equal comparison (a <= b).
func LessOrEqual(a, b Value) Value {
	return RichCompare(nil, a, b, CmpLTE)
}

// GreaterOrEqual performs Python greater-or-equal comparison (a >= b).
func GreaterOrEqual(a, b Value) Value {
	return RichCompare(nil, a, b, CmpGTE)
}

// NotEquals performs Python inequality comparison (a != b).
func NotEquals(a, b Value) Value {
	return RichCompare(nil, a, b, CmpNEQ)
}

// GetItemCtx evaluates obj[key] via MpSubscript or SqItem type slots.
func GetItemCtx(ctx *ExecContext, obj, key Value) Value {
	tp := obj.Type()
	if tp.Slots.MpSubscript != nil {
		return tp.Slots.MpSubscript(ctx, obj, key)
	}
	if tp.Slots.SqItem != nil {
		return tp.Slots.SqItem(ctx, obj, key)
	}
	if fn, _, ok := tp.LookupMRO(DunderGetItem); ok {
		return ctx.Invoke2(fn, obj, key)
	}
	return raiseTypeError(ctx, "'"+tp.Name+"' object is not subscriptable")
}

// SetItemCtx evaluates obj[key] = value via MpAssSubscript or SqAssItem type slots.
func SetItemCtx(ctx *ExecContext, obj, key, value Value) {
	tp := obj.Type()
	if tp.Slots.MpAssSubscript != nil {
		tp.Slots.MpAssSubscript(ctx, obj, key, value)
		return
	}
	if tp.Slots.SqAssItem != nil {
		tp.Slots.SqAssItem(ctx, obj, key, value)
		return
	}
	raiseTypeError(ctx, "'"+tp.Name+"' object does not support item assignment")
}

// GetAttrCtx evaluates obj.name via TpGetAttr type slot.
func GetAttrCtx(ctx *ExecContext, obj, name Value) Value {
	tp := obj.Type()
	if tp.Slots.TpGetAttr != nil {
		return tp.Slots.TpGetAttr(ctx, obj, name)
	}
	return objectGetAttr(ctx, obj, name)
}

// ObjectGetAttr performs default attribute lookup and does not re-enter TpGetAttr.
// Custom TpGetAttr slots call this for names they do not handle themselves.
func ObjectGetAttr(ctx *ExecContext, obj, name Value) Value {
	return objectGetAttr(ctx, obj, name)
}

// SetAttrCtx evaluates obj.name = value via TpSetAttr type slot.
func SetAttrCtx(ctx *ExecContext, obj, name, value Value) {
	tp := obj.Type()
	if tp.Slots.TpSetAttr != nil {
		tp.Slots.TpSetAttr(ctx, obj, name, value)
		return
	}
	objectSetAttr(ctx, obj, name, value)
}

// DelAttrCtx deletes obj.name via standard Python attribute deletion semantics.
func DelAttrCtx(ctx *ExecContext, obj, name Value) {
	objectDelAttr(ctx, obj, name)
}

func isAnyInt(v Value) bool {
	return v.ptr == &tagInt64 || v.ptr == &tagBool || (v.ptr != nil && v.ptr.Kind == KindBigInt)
}

// IsAnyInt reports whether v is an integer (int64, bool, or BigInt).
func IsAnyInt(v Value) bool {
	return isAnyInt(v)
}

func toBigInt(v Value) *big.Int {
	if v.ptr != nil && v.ptr.Kind == KindBigInt {
		return &v.AsBigInt().Val
	}
	if v.ptr == &tagInt64 || v.ptr == &tagBool {
		return big.NewInt(int64(v.num))
	}
	panic("val: cannot convert value to big.Int")
}

// bigIntOf resolves v to *big.Int without heap allocation for int64/bool,
// writing into tmp. For BigInt it returns the live value pointer.
func bigIntOf(v Value, tmp *big.Int) *big.Int {
	if v.ptr != nil && v.ptr.Kind == KindBigInt {
		return &v.AsBigInt().Val
	}
	return tmp.SetInt64(int64(v.num))
}

// bigIntPair resolves a,b to *big.Int using stack temporaries, avoiding the
// two big.NewInt heap allocations that toBigInt performs for int64 operands.
func bigIntPair(a, b Value, tmpA, tmpB *big.Int) (*big.Int, *big.Int) {
	return bigIntOf(a, tmpA), bigIntOf(b, tmpB)
}

// unsignedLimbs extracts non-negative v into 4 little-endian uint64 limbs.
// Reports false when v is negative or exceeds 256 bits.
func unsignedLimbs(v Value, out *[4]uint64) bool {
	if v.ptr == &tagInt64 || v.ptr == &tagBool {
		iv := int64(v.num)
		if iv < 0 {
			return false
		}
		out[0], out[1], out[2], out[3] = uint64(iv), 0, 0, 0
		return true
	}
	if v.ptr != nil && v.ptr.Kind == KindBigInt {
		bi := &v.AsBigInt().Val
		if bi.Sign() < 0 || bi.BitLen() > 256 {
			return false
		}
		words := bi.Bits()
		for i := range out {
			if i < len(words) {
				out[i] = uint64(words[i])
			} else {
				out[i] = 0
			}
		}
		return true
	}
	return false
}

// limbsToValue converts unsigned 4-limb magnitude to Int64 or BigInt.
func limbsToValue(limbs *[4]uint64) Value {
	if limbs[3] == 0 && limbs[2] == 0 && limbs[1] == 0 && limbs[0] <= math.MaxInt64 {
		return Int64Val(int64(limbs[0]))
	}
	obj := &PyBigInt{Header: ObjectHeader{Kind: KindBigInt, Type: BigIntType}}
	var words [4]big.Word
	for i := range limbs {
		words[i] = big.Word(limbs[i])
	}
	n := 4
	for n > 0 && words[n-1] == 0 {
		n--
	}
	obj.Val.SetBits(words[:n])
	return Value{num: 0, ptr: &obj.Header}
}

func cmpLimbs(a, b *[4]uint64) int {
	for i := 3; i >= 0; i-- {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

// ToBigInt converts an integer-like value to *big.Int.
func ToBigInt(v Value) *big.Int {
	return toBigInt(v)
}

func toFloat64(v Value) float64 {
	if v.ptr == &tagFloat64 {
		return math.Float64frombits(v.num)
	}
	if v.ptr == &tagInt64 || v.ptr == &tagBool {
		return float64(int64(v.num))
	}
	if v.ptr.Kind == KindBigInt {
		f, _ := new(big.Float).SetInt(&v.AsBigInt().Val).Float64()
		return f
	}
	panic("val: cannot convert value to float64")
}

// FloorDiv performs Python floor division (a // b).
func FloorDiv(a, b Value) Value {
	return FloorDivCtx(nil, a, b)
}

// FloorDivCtx performs Python floor division (a // b) with VM execution context.
func FloorDivCtx(ctx *ExecContext, a, b Value) Value {
	if a.Kind() == KindComplex || b.Kind() == KindComplex {
		return raiseTypeError(ctx, "can't take floor of complex number")
	}
	aType := a.Type()
	bType := b.Type()
	isStrictSub := aType != bType && IsSubclass(bType, aType)
	if isStrictSub {
		if fn, _, ok := bType.LookupMRO(DunderRFloordiv); ok {
			res := ctx.Invoke2(fn, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		ai := int64(a.num)
		bi := int64(b.num)
		if bi == 0 {
			return raiseZeroDivisionError(ctx, "integer division or modulo by zero")
		}
		res := ai / bi
		rem := ai % bi
		if (rem != 0) && ((ai < 0) != (bi < 0)) {
			res--
		}
		return Int64Val(res)
	}
	if a.ptr == &tagFloat64 || b.ptr == &tagFloat64 {
		af := toFloat64(a)
		bf := toFloat64(b)
		if bf == 0 {
			return raiseZeroDivisionError(ctx, "float floor division by zero")
		}
		return Float64Val(math.Floor(af / bf))
	}
	if isIntKind(a) && isIntKind(b) {
		var tmpA, tmpB big.Int
		ba, bb := bigIntPair(a, b, &tmpA, &tmpB)
		if bb.Sign() == 0 {
			return raiseZeroDivisionError(ctx, "integer division or modulo by zero")
		}
		q, _ := bigFloorDivMod(ba, bb)
		return normBig(q)
	}
	if fn, _, ok := aType.LookupMRO(strFloordiv); ok {
		res := ctx.Invoke2(fn, a, b)
		if !res.IsNotImplemented() {
			return res
		}
	}
	if !isStrictSub {
		if fn, _, ok := bType.LookupMRO(DunderRFloordiv); ok {
			res := ctx.Invoke2(fn, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "unsupported operand type(s) for //: '"+aType.Name+"' and '"+bType.Name+"'")
}

// TrueDiv performs Python true division (a / b).
func TrueDiv(a, b Value) Value {
	return TrueDivCtx(nil, a, b)
}

// TrueDivCtx performs Python true division (a / b) with VM execution context.
func TrueDivCtx(ctx *ExecContext, a, b Value) Value {
	aType := a.Type()
	bType := b.Type()
	isStrictSub := aType != bType && IsSubclass(bType, aType)
	if isStrictSub {
		if fn, _, ok := bType.LookupMRO(DunderRTruediv); ok {
			res := ctx.Invoke2(fn, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	if a.Kind() == KindComplex || b.Kind() == KindComplex {
		ar, ai, ok1 := toComplexParts(a)
		br, bi, ok2 := toComplexParts(b)
		if ok1 && ok2 {
			if br == 0 && bi == 0 {
				return raiseZeroDivisionError(ctx, "division by zero")
			}
			r, i := complexDiv(ar, ai, br, bi)
			return NewComplexVal(r, i)
		}
	}
	if (isNumberKind(a) || isIntKind(a)) && (isNumberKind(b) || isIntKind(b)) {
		bf := toFloat64(b)
		if bf == 0 {
			return raiseZeroDivisionError(ctx, "division by zero")
		}
		af := toFloat64(a)
		return Float64Val(af / bf)
	}
	if fn, _, ok := aType.LookupMRO(strTruediv); ok {
		res := ctx.Invoke2(fn, a, b)
		if !res.IsNotImplemented() {
			return res
		}
	}
	if !isStrictSub {
		if fn, _, ok := bType.LookupMRO(DunderRTruediv); ok {
			res := ctx.Invoke2(fn, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "unsupported operand type(s) for /: '"+aType.Name+"' and '"+bType.Name+"'")
}

// Mod performs Python modulo operation (a % b).
func Mod(a, b Value) Value {
	return ModCtx(nil, a, b)
}

// ModCtx performs Python modulo operation (a % b) with VM execution context.
func ModCtx(ctx *ExecContext, a, b Value) Value {
	if a.IsAnyString() && a.Type() == StrType {
		return formatStringModCtx(ctx, a.AsString(), b)
	}
	if a.IsBytes() {
		return formatBytesModCtx(ctx, a.AsBytes().Data, b, false)
	}
	if a.IsByteArray() {
		return formatBytesModCtx(ctx, a.AsByteArray().Bytes(), b, true)
	}
	if a.Kind() == KindComplex || b.Kind() == KindComplex {
		return raiseTypeError(ctx, "can't take modulo of complex number")
	}
	aType := a.Type()
	bType := b.Type()
	isStrictSub := aType != bType && IsSubclass(bType, aType)
	if isStrictSub {
		if fn, _, ok := bType.LookupMRO(DunderRMod); ok {
			res := ctx.Invoke2(fn, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	if a.IsAnyString() {
		if fn, _, ok := aType.LookupMRO(strMod); ok {
			res := ctx.Invoke2(fn, a, b)
			if !res.IsNotImplemented() {
				return res
			}
		}
		return formatStringModCtx(ctx, a.AsString(), b)
	}
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		ai := int64(a.num)
		bi := int64(b.num)
		if bi == 0 {
			return raiseZeroDivisionError(ctx, "integer modulo by zero")
		}
		rem := ai % bi
		if (rem != 0) && ((rem < 0) != (bi < 0)) {
			rem += bi
		}
		return Int64Val(rem)
	}
	if a.ptr == &tagFloat64 || b.ptr == &tagFloat64 {
		af := toFloat64(a)
		bf := toFloat64(b)
		if bf == 0 {
			return raiseZeroDivisionError(ctx, "float modulo by zero")
		}
		rem := math.Mod(af, bf)
		if (rem != 0) && ((rem < 0) != (bf < 0)) {
			rem += bf
		}
		return Float64Val(rem)
	}
	if isIntKind(a) && isIntKind(b) {
		var tmpA, tmpB big.Int
		ba, bb := bigIntPair(a, b, &tmpA, &tmpB)
		if bb.Sign() == 0 {
			return raiseZeroDivisionError(ctx, "integer modulo by zero")
		}
		_, r := bigFloorDivMod(ba, bb)
		return normBig(r)
	}
	if fn, _, ok := aType.LookupMRO(strMod); ok {
		res := ctx.Invoke2(fn, a, b)
		if !res.IsNotImplemented() {
			return res
		}
	}
	if !isStrictSub {
		if fn, _, ok := bType.LookupMRO(DunderRMod); ok {
			res := ctx.Invoke2(fn, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "unsupported operand type(s) for %: '"+aType.Name+"' and '"+bType.Name+"'")
}

// Pow performs Python exponentiation (a ** b).
func Pow(a, b Value) Value {
	return PowCtx(nil, a, b)
}

// PowCtx performs Python exponentiation (a ** b) with VM execution context.
func PowCtx(ctx *ExecContext, a, b Value) Value {
	aType := a.Type()
	bType := b.Type()
	isStrictSub := aType != bType && IsSubclass(bType, aType)
	if isStrictSub {
		if fn, _, ok := bType.LookupMRO(DunderRPow); ok {
			res := ctx.Invoke2(fn, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		ai := int64(a.num)
		bi := int64(b.num)
		if bi >= 0 && bi <= 62 {
			res := int64(1)
			base := ai
			exp := bi
			overflow := false
			for exp > 0 {
				if exp&1 != 0 {
					hi, lo := mul64Signed(res, base)
					if hi != (int64(lo) >> 63) {
						overflow = true
						break
					}
					res = int64(lo)
				}
				exp >>= 1
				if exp > 0 {
					hi, lo := mul64Signed(base, base)
					if hi != (int64(lo) >> 63) {
						overflow = true
						break
					}
					base = int64(lo)
				}
			}
			if !overflow {
				return Int64Val(res)
			}
		}
	}
	aInt, bInt := isIntKind(a), isIntKind(b)
	if aInt && bInt {
		var tmpA, tmpB big.Int
		ba, bb := bigIntPair(a, b, &tmpA, &tmpB)
		if bb.Sign() >= 0 {
			if !bb.IsInt64() {
				switch {
				case ba.Sign() == 0:
					return Int64Val(0)
				case ba.IsInt64() && ba.Int64() == 1:
					return Int64Val(1)
				case ba.IsInt64() && ba.Int64() == -1:
					if bb.Bit(0) == 0 {
						return Int64Val(1)
					}
					return Int64Val(-1)
				}
				return raiseOverflowError(ctx, "exponent too large")
			}
			if int64(ba.BitLen())*bb.Int64() > 1<<26 {
				return raiseOverflowError(ctx, "result of exponentiation is too large")
			}
			return normBig(new(big.Int).Exp(ba, bb, nil))
		}
		if ba.Sign() == 0 {
			return raiseZeroDivisionError(ctx, "zero to a negative power")
		}
	}
	if a.Kind() == KindComplex || b.Kind() == KindComplex {
		ar, ai, ok1 := toComplexParts(a)
		br, bi, ok2 := toComplexParts(b)
		if !ok1 || !ok2 {
			return raiseTypeError(ctx, "unsupported operand type(s) for ** or pow(): '"+a.Type().Name+"' and '"+b.Type().Name+"'")
		}
		if ar == 0 && ai == 0 && (bi != 0 || br < 0) {
			return raiseZeroDivisionError(ctx, "zero to a negative or complex power")
		}
		r, i := complexPowParts(ar, ai, br, bi)
		if math.IsInf(r, 0) || math.IsInf(i, 0) {
			if !math.IsInf(ar, 0) && !math.IsInf(ai, 0) && !math.IsInf(br, 0) && !math.IsInf(bi, 0) {
				return raiseOverflowError(ctx, "complex exponentiation")
			}
		}
		return NewComplexVal(r, i)
	}
	if !isNumberKind(a) || !isNumberKind(b) {
		if fn, _, ok := aType.LookupMRO(strPow); ok {
			res := ctx.Invoke2(fn, a, b)
			if !res.IsNotImplemented() {
				return res
			}
		}
		if !isStrictSub {
			if fn, _, ok := bType.LookupMRO(DunderRPow); ok {
				res := ctx.Invoke2(fn, b, a)
				if !res.IsNotImplemented() {
					return res
				}
			}
		}
		return raiseTypeError(ctx, "unsupported operand type(s) for ** or pow(): '"+a.Type().Name+"' and '"+b.Type().Name+"'")
	}
	af := toFloat64(a)
	bf := toFloat64(b)
	if af == 0 && bf < 0 {
		return raiseZeroDivisionError(ctx, "zero to a negative power")
	}
	if af < 0 && !math.IsInf(bf, 0) && bf != math.Floor(bf) {
		return complexPow(Float64Val(af), Float64Val(bf))
	}
	return Float64Val(math.Pow(af, bf))
}

func isIntKind(v Value) bool {
	return v.ptr == &tagInt64 || v.ptr == &tagBool || v.ptr.Kind == KindBigInt
}

func isNumberKind(v Value) bool {
	return isIntKind(v) || v.ptr == &tagFloat64
}

// normBig converts a big.Int to an unboxed int64 when it fits.
func normBig(x *big.Int) Value {
	if x.IsInt64() {
		return Int64Val(x.Int64())
	}
	return NewBigIntVal(x)
}

// Is performs Python identity comparison (a is b).
func Is(a, b Value) Value {
	return BoolVal(a.ptr == b.ptr && a.num == b.num)
}

// IsNot performs Python inverted identity comparison (a is not b).
func IsNot(a, b Value) Value {
	return BoolVal(a.ptr != b.ptr || a.num != b.num)
}

// In performs Python containment test (item in container).
func In(item, container Value) Value {
	return InCtx(nil, item, container)
}

// InCtx performs Python containment test (item in container) with an optional ExecContext.
func InCtx(ctx *ExecContext, item, container Value) Value {
	cType := container.Type()
	if container.IsSet() && (cType == SetType || cType == FrozenSetType) {
		return BoolVal(container.AsSet().Contains(item))
	}
	if container.IsList() && cType == ListType {
		items := container.AsList().CopyItems()
		if (item.IsInlineStr() || item.IsInt64()) && slices.Contains(items, item) {
			return BoolVal(true)
		}
		for i := range items {
			if items[i] == item {
				return BoolVal(true)
			}
			var eq bool
			if ctx != nil {
				r := RichCompare(ctx, items[i], item, CmpEQ)
				if ctx.HasException() {
					return NoneVal()
				}
				eq = r.IsTruthy()
			} else {
				eq = Equals(items[i], item)
			}
			if eq {
				return BoolVal(true)
			}
		}
		return BoolVal(false)
	}
	if container.IsTuple() && cType == TupleType {
		items := container.AsTuple().Items
		if (item.IsInlineStr() || item.IsInt64()) && slices.Contains(items, item) {
			return BoolVal(true)
		}
		for i := range items {
			if items[i] == item {
				return BoolVal(true)
			}
			var eq bool
			if ctx != nil {
				r := RichCompare(ctx, items[i], item, CmpEQ)
				if ctx.HasException() {
					return NoneVal()
				}
				eq = r.IsTruthy()
			} else {
				eq = Equals(items[i], item)
			}
			if eq {
				return BoolVal(true)
			}
		}
		return BoolVal(false)
	}
	if container.IsDict() && cType == DictType {
		_, ok := container.AsDict().Get(item)
		return BoolVal(ok)
	}
	if container.IsDictView() {
		res := dictViewContains(ctx, container.AsDictView(), item)
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		return BoolVal(res)
	}
	if container.IsAnyString() && cType == StrType {
		if !item.IsAnyString() {
			return raiseTypeError(ctx, "'in <string>' requires string as left operand, not "+item.Type().Name)
		}
		return BoolVal(StringContains(container, item))
	}
	if cType != nil {
		invokeContains := func(fn Value) Value {
			if descrGet := fn.Type().Slots.TpDescrGet; descrGet != nil {
				bound := descrGet(ctx, fn, container, cType)
				return ctx.Invoke1(bound, item)
			}
			return ctx.Invoke2(fn, container, item)
		}
		if cType.dunderContains.ptr != nil {
			if cType.dunderContains.IsNone() {
				return raiseTypeError(ctx, "argument of type '"+cType.Name+"' is not iterable")
			}
			res := invokeContains(cType.dunderContains)
			return BoolVal(res.IsTruthy())
		}
		if fn, _, ok := cType.LookupMRO(DunderContains); ok {
			if fn.IsNone() {
				return raiseTypeError(ctx, "argument of type '"+cType.Name+"' is not iterable")
			}
			res := invokeContains(fn)
			return BoolVal(res.IsTruthy())
		}
	}
	if container.IsBytes() || container.IsByteArray() || container.IsMemoryView() {
		var buf []byte
		switch {
		case container.IsBytes():
			buf = container.AsBytes().Data
		case container.IsByteArray():
			buf = container.AsByteArray().Bytes()
		default:
			buf = container.AsMemoryView().Bytes()
		}
		if item.IsInt64() {
			v := item.AsInt64()
			if v < 0 || v > 255 {
				return raiseValueError(ctx, "byte must be in range(0, 256)")
			}
			return BoolVal(bytes.IndexByte(buf, byte(v)) >= 0)
		}
		if item.IsBytes() {
			return BoolVal(bytes.Contains(buf, item.AsBytes().Data))
		}
		if item.IsByteArray() {
			return BoolVal(bytes.Contains(buf, item.AsByteArray().Bytes()))
		}
		return raiseTypeError(ctx, "a bytes-like object is required, not '"+item.Type().Name+"'")
	}
	if ctx == nil && AcquireExecContextHook != nil {
		var release func()
		ctx, release = AcquireExecContextHook()
		defer release()
	}
	var it Value
	if cType != nil && cType.Slots.TpIter != nil {
		it = cType.Slots.TpIter(ctx, container)
	} else {
		it = NewIterVal(container)
	}
	if ctx != nil && ctx.HasException() {
		return BoolVal(false)
	}
	itNext := it.Type().Slots.TpIterNext
	if itNext == nil {
		typeName := "object"
		if cType != nil {
			typeName = cType.Name
		}
		return raiseTypeError(ctx, "argument of type '"+typeName+"' is not iterable")
	}
	for {
		elem, status := itNext(ctx, it)
		if status == IterError || (ctx != nil && ctx.HasException()) {
			return BoolVal(false)
		}
		if status == IterExhausted {
			return BoolVal(false)
		}
		if elem == item {
			return BoolVal(true)
		}
		var eq bool
		if ctx != nil {
			r := RichCompare(ctx, elem, item, CmpEQ)
			if ctx.HasException() {
				return BoolVal(false)
			}
			eq = r.IsTruthy()
		} else {
			eq = Equals(elem, item)
		}
		if eq {
			return BoolVal(true)
		}
	}
}

// NotIn performs Python inverted containment test (item not in container).
func NotIn(item, container Value) Value {
	return NotInCtx(nil, item, container)
}

// NotInCtx performs Python inverted containment test (item not in container) with an optional ExecContext.
func NotInCtx(ctx *ExecContext, item, container Value) Value {
	res := InCtx(ctx, item, container)
	if ctx != nil && ctx.HasException() {
		return BoolVal(false)
	}
	return BoolVal(!res.AsBool())
}

// resolveSliceIndex converts a non-None slice bound/step to an int, invoking
// __index__() on non-integer objects when ctx is provided.
func resolveSliceIndex(ctx *ExecContext, v Value, isStep bool) (int, error) {
	if v.IsInt64() {
		return int(v.AsInt64()), nil
	}
	if v.IsBool() {
		if v.AsBool() {
			return 1, nil
		}
		return 0, nil
	}
	if v.IsBigInt() {
		bi := &v.AsBigInt().Val
		if bi.IsInt64() {
			return int(bi.Int64()), nil
		}
		if isStep {
			if bi.Sign() < 0 {
				return math.MinInt / 2, nil
			}
			return math.MaxInt / 2, nil
		}
		if bi.Sign() < 0 {
			return math.MinInt, nil
		}
		return math.MaxInt, nil
	}
	if ctx != nil && v.HeaderPtr() != nil && v.Type() != nil {
		if idxFn, _, ok := v.Type().LookupMRO(strIndex); ok {
			res := ctx.Invoke1(idxFn, v)
			if ctx.HasException() {
				return 0, errors.New(PyStr(ctx, ctx.ActiveException))
			}
			if res.IsInt64() {
				return int(res.AsInt64()), nil
			}
			if res.IsBool() {
				if res.AsBool() {
					return 1, nil
				}
				return 0, nil
			}
			if res.IsBigInt() {
				bi := &res.AsBigInt().Val
				if bi.IsInt64() {
					return int(bi.Int64()), nil
				}
				if isStep {
					if bi.Sign() < 0 {
						return math.MinInt / 2, nil
					}
					return math.MaxInt / 2, nil
				}
				if bi.Sign() < 0 {
					return math.MinInt, nil
				}
				return math.MaxInt, nil
			}
			tpName := "object"
			if rtp := res.Type(); rtp != nil {
				tpName = rtp.Name
			}
			return 0, errors.New("TypeError: __index__ returned non-int (type " + tpName + ")")
		}
	}
	return 0, errors.New("TypeError: slice indices must be integers or None or have an __index__ method")
}

// NormalizeSliceIndices normalizes slice start, stop, step for a sequence of the given length according to PEP / Python slice semantics.
func NormalizeSliceIndices(startVal, stopVal, stepVal Value, length int) (start, stop, step, sliceLen int, err error) {
	return NormalizeSliceIndicesCtx(nil, startVal, stopVal, stepVal, length)
}

// NormalizeSliceIndicesCtx normalizes slice start, stop, step for a sequence of
// the given length, invoking __index__() on non-int64 bounds when ctx is non-nil.
func NormalizeSliceIndicesCtx(ctx *ExecContext, startVal, stopVal, stepVal Value, length int) (start, stop, step, sliceLen int, err error) {
	step = 1
	if !stepVal.IsNone() && stepVal.ptr != nil {
		step, err = resolveSliceIndex(ctx, stepVal, true)
		if err != nil {
			return 0, 0, 0, 0, err
		}
		if step == 0 {
			return 0, 0, 0, 0, errors.New("ValueError: slice step cannot be zero")
		}
	}

	if step > 0 {
		if startVal.IsNone() || startVal.ptr == nil {
			start = 0
		} else {
			start, err = resolveSliceIndex(ctx, startVal, false)
			if err != nil {
				return 0, 0, 0, 0, err
			}
			if start < 0 {
				start += length
				if start < 0 {
					start = 0
				}
			} else if start > length {
				start = length
			}
		}

		if stopVal.IsNone() || stopVal.ptr == nil {
			stop = length
		} else {
			stop, err = resolveSliceIndex(ctx, stopVal, false)
			if err != nil {
				return 0, 0, 0, 0, err
			}
			if stop < 0 {
				stop += length
				if stop < 0 {
					stop = 0
				}
			} else if stop > length {
				stop = length
			}
		}

		if start >= stop {
			sliceLen = 0
		} else {
			sliceLen = (stop - start + step - 1) / step
		}
	} else {
		// Negative step
		if startVal.IsNone() || startVal.ptr == nil {
			start = length - 1
		} else {
			start, err = resolveSliceIndex(ctx, startVal, false)
			if err != nil {
				return 0, 0, 0, 0, err
			}
			if start < 0 {
				start += length
				if start < -1 {
					start = -1
				}
			} else if start >= length {
				start = length - 1
			}
		}

		if stopVal.IsNone() || stopVal.ptr == nil {
			stop = -1
		} else {
			stop, err = resolveSliceIndex(ctx, stopVal, false)
			if err != nil {
				return 0, 0, 0, 0, err
			}
			if stop < 0 {
				stop += length
				if stop < -1 {
					stop = -1
				}
			} else if stop >= length {
				stop = length - 1
			}
		}

		if start <= stop {
			sliceLen = 0
		} else {
			sliceLen = (stop - start + step + 1) / step
		}
	}

	return start, stop, step, sliceLen, nil
}

// BitAnd performs Python bitwise and (a & b).
func BitAnd(ctx *ExecContext, a, b Value) Value {
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		return Int64Val(int64(a.num) & int64(b.num))
	}
	if isAnyInt(a) && isAnyInt(b) {
		var la, lb [4]uint64
		if unsignedLimbs(a, &la) && unsignedLimbs(b, &lb) {
			var out [4]uint64
			for i := range out {
				out[i] = la[i] & lb[i]
			}
			return limbsToValue(&out)
		}
		var tmpA, tmpB big.Int
		bigA, bigB := bigIntPair(a, b, &tmpA, &tmpB)
		return normBig(new(big.Int).And(bigA, bigB))
	}
	if a.IsSet() && b.IsSet() {
		return a.AsSet().Intersection(b.AsSet())
	}
	if m, _, ok := a.Type().LookupMRO(strAnd); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, a, b)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	if m, _, ok := b.Type().LookupMRO(DunderRAnd); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "unsupported operand type(s) for &: '"+a.Type().Name+"' and '"+b.Type().Name+"'")
}

// UnionOrHook builds a PEP 604 union when both operands are unionable.
// The VM installs this once the native Union type exists. A false ok
// means the operands are not union members and BitOr should continue
// with the normal __or__ lookup.
var UnionOrHook func(ctx *ExecContext, a, b Value) (Value, bool)

// isFrozenDict reports whether v is a frozendict (or frozendict subclass) instance.
func isFrozenDict(v Value) bool {
	if !v.IsMappingProxy() {
		return false
	}
	tp := v.Type()
	return tp != nil && FrozenDictType != nil && (tp == FrozenDictType || IsSubclass(tp, FrozenDictType))
}

// extractDictBacking returns the backing *PyDict for a dict or frozendict.
func extractDictBacking(v Value) (*PyDict, bool) {
	if v.IsDict() {
		return v.AsDict(), true
	}
	if isFrozenDict(v) && v.AsMappingProxy().Mapping.IsDict() {
		return v.AsMappingProxy().Mapping.AsDict(), true
	}
	return nil, false
}

// mergeMappingUnion merges left and right (dict or frozendict) into either a
// frozendict (asFrozen=true) or a dict (asFrozen=false), with right-hand keys winning.
func mergeMappingUnion(left, right Value, asFrozen bool) Value {
	da, okA := extractDictBacking(left)
	db, okB := extractDictBacking(right)
	if !okA || !okB {
		return NotImplementedVal()
	}
	merged := NewDictVal(da.Len() + db.Len())
	md := merged.AsDict()
	da.ForEachActive(func(k, v Value) bool {
		md.Set(k, v)
		return true
	})
	db.ForEachActive(func(k, v Value) bool {
		md.Set(k, v)
		return true
	})
	if asFrozen {
		return NewFrozenDictVal(merged)
	}
	return merged
}

// BitOr performs Python bitwise or (a | b).
func BitOr(ctx *ExecContext, a, b Value) Value {
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		return Int64Val(int64(a.num) | int64(b.num))
	}
	if isAnyInt(a) && isAnyInt(b) {
		var la, lb [4]uint64
		if unsignedLimbs(a, &la) && unsignedLimbs(b, &lb) {
			var out [4]uint64
			for i := range out {
				out[i] = la[i] | lb[i]
			}
			return limbsToValue(&out)
		}
		var tmpA, tmpB big.Int
		bigA, bigB := bigIntPair(a, b, &tmpA, &tmpB)
		return normBig(new(big.Int).Or(bigA, bigB))
	}
	if a.IsSet() && b.IsSet() {
		return a.AsSet().Union(b.AsSet())
	}
	if UnionOrHook != nil {
		if v, ok := UnionOrHook(ctx, a, b); ok {
			return v
		}
	} else if a.IsType() || b.IsType() {
		nameA := a.Type().Name
		if a.IsType() {
			nameA = a.AsType().Name
		}
		nameB := b.Type().Name
		if b.IsType() {
			nameB = b.AsType().Name
		}
		u := MustNewType(nameA+" | "+nameB, []*PyType{ObjectType}, nil)
		return TypeVal(u)
	}
	if a.IsDict() && b.IsDict() && a.Type() == DictType && b.Type() == DictType {
		da := a.AsDict()
		db := b.AsDict()
		merged := NewDictVal(da.Len() + db.Len())
		md := merged.AsDict()
		if da.Live == nil && db.Live == nil && !da.IsShared() && !db.IsShared() && !MultiThreadedFlag.Load() {
			if sp := da.split; sp != nil {
				sk := sp.keys
				for i := range sk.Count {
					md.putUniqueHashed(sk.Keys[i], sp.vals[i], sk.Hashes[i])
				}
			} else {
				for i := range da.Entries {
					e := &da.Entries[i]
					if e.Active {
						md.putUniqueHashed(e.Key, e.Value, e.Hash)
					}
				}
			}
			if sp := db.split; sp != nil {
				sk := sp.keys
				for i := range sk.Count {
					md.PutNewHashed(sk.Keys[i], sp.vals[i], sk.Hashes[i])
				}
			} else {
				for i := range db.Entries {
					e := &db.Entries[i]
					if e.Active {
						md.PutNewHashed(e.Key, e.Value, e.Hash)
					}
				}
			}
		} else {
			da.ForEachActive(func(k, v Value) bool {
				md.Set(k, v)
				return true
			})
			db.ForEachActive(func(k, v Value) bool {
				md.Set(k, v)
				return true
			})
		}
		return merged
	}
	if m, _, ok := a.Type().LookupMRO(strOr); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, a, b)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	if (a.IsDict() || isFrozenDict(a)) && (b.IsDict() || isFrozenDict(b)) {
		return mergeMappingUnion(a, b, isFrozenDict(a))
	}
	if m, _, ok := b.Type().LookupMRO(DunderROr); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "unsupported operand type(s) for |: '"+a.Type().Name+"' and '"+b.Type().Name+"'")
}

// BitXor performs Python bitwise xor (a ^ b).
func BitXor(ctx *ExecContext, a, b Value) Value {
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		return Int64Val(int64(a.num) ^ int64(b.num))
	}
	if isAnyInt(a) && isAnyInt(b) {
		var la, lb [4]uint64
		if unsignedLimbs(a, &la) && unsignedLimbs(b, &lb) {
			var out [4]uint64
			for i := range out {
				out[i] = la[i] ^ lb[i]
			}
			return limbsToValue(&out)
		}
		var tmpA, tmpB big.Int
		bigA, bigB := bigIntPair(a, b, &tmpA, &tmpB)
		return normBig(new(big.Int).Xor(bigA, bigB))
	}
	if a.IsSet() && b.IsSet() {
		return a.AsSet().SymmetricDifference(b.AsSet())
	}
	if m, _, ok := a.Type().LookupMRO(strXor); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, a, b)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	if m, _, ok := b.Type().LookupMRO(DunderRXor); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "unsupported operand type(s) for ^: '"+a.Type().Name+"' and '"+b.Type().Name+"'")
}

// InPlaceOr performs Python in-place bitwise/set OR (a |= b).
// Mutable sets mutate in place; frozensets fall back to binary BitOr.
func InPlaceOr(ctx *ExecContext, a, b Value) Value {
	if a.IsSet() && !a.AsSet().isFrozen() {
		if b.IsSet() {
			a.AsSet().UpdateFromSet(b.AsSet())
			return a
		}
		return raiseTypeError(ctx, "unsupported operand type(s) for |=: '"+a.Type().Name+"' and '"+b.Type().Name+"'")
	}
	if aType := a.Type(); aType != nil && aType.dunderIOr.ptr != nil && ctx != nil {
		res := ctx.Invoke2(aType.dunderIOr, a, b)
		if ctx.HasException() || !res.IsNotImplemented() {
			return res
		}
	}
	return BitOr(ctx, a, b)
}

// InPlaceAnd performs Python in-place bitwise/set AND (a &= b).
// Mutable sets mutate in place; frozensets fall back to binary BitAnd.
func InPlaceAnd(ctx *ExecContext, a, b Value) Value {
	if a.IsSet() && !a.AsSet().isFrozen() {
		if b.IsSet() {
			a.AsSet().IntersectionUpdateFromSet(b.AsSet())
			return a
		}
		return raiseTypeError(ctx, "unsupported operand type(s) for &=: '"+a.Type().Name+"' and '"+b.Type().Name+"'")
	}
	if aType := a.Type(); aType != nil && aType.dunderIAnd.ptr != nil && ctx != nil {
		res := ctx.Invoke2(aType.dunderIAnd, a, b)
		if ctx.HasException() || !res.IsNotImplemented() {
			return res
		}
	}
	return BitAnd(ctx, a, b)
}

// InPlaceSub performs Python in-place subtraction/set difference (a -= b).
// Mutable sets mutate in place; frozensets fall back to binary SubCtx.
func InPlaceSub(ctx *ExecContext, a, b Value) Value {
	if a.IsSet() && !a.AsSet().isFrozen() {
		if b.IsSet() {
			a.AsSet().DifferenceUpdateFromSet(b.AsSet())
			return a
		}
		return raiseTypeError(ctx, "unsupported operand type(s) for -=: '"+a.Type().Name+"' and '"+b.Type().Name+"'")
	}
	if aType := a.Type(); aType != nil && aType.dunderISub.ptr != nil && ctx != nil {
		res := ctx.Invoke2(aType.dunderISub, a, b)
		if ctx.HasException() || !res.IsNotImplemented() {
			return res
		}
	}
	return SubCtx(ctx, a, b)
}

// InPlaceXor performs Python in-place bitwise/set XOR (a ^= b).
// Mutable sets mutate in place; frozensets fall back to binary BitXor.
func InPlaceXor(ctx *ExecContext, a, b Value) Value {
	if a.IsSet() && !a.AsSet().isFrozen() {
		if b.IsSet() {
			a.AsSet().SymmetricDifferenceUpdateFromSet(b.AsSet())
			return a
		}
		return raiseTypeError(ctx, "unsupported operand type(s) for ^=: '"+a.Type().Name+"' and '"+b.Type().Name+"'")
	}
	if aType := a.Type(); aType != nil && aType.dunderIXor.ptr != nil && ctx != nil {
		res := ctx.Invoke2(aType.dunderIXor, a, b)
		if ctx.HasException() || !res.IsNotImplemented() {
			return res
		}
	}
	return BitXor(ctx, a, b)
}

// LShift performs Python left shift (a << b).
func LShift(ctx *ExecContext, a, b Value) Value {
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		shift := int64(b.num)
		if shift < 0 {
			return raiseValueError(ctx, "negative shift count")
		}
		val := int64(a.num)
		if shift < 62 && val != 0 {
			res := val << uint(shift)
			if (res >> uint(shift)) == val {
				return Int64Val(res)
			}
		} else if shift == 0 || val == 0 {
			return a
		}
		res := new(big.Int).Lsh(big.NewInt(val), uint(shift))
		return normBig(res)
	}
	if isAnyInt(a) && isAnyInt(b) {
		var tmpB big.Int
		biB := bigIntOf(b, &tmpB)
		if biB.Sign() < 0 {
			return raiseValueError(ctx, "negative shift count")
		}
		if !biB.IsUint64() {
			return raiseValueError(ctx, "shift count too large")
		}
		var tmpA big.Int
		res := new(big.Int).Lsh(bigIntOf(a, &tmpA), uint(biB.Uint64()))
		return normBig(res)
	}
	if m, _, ok := a.Type().LookupMRO(strLshift); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, a, b)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	if m, _, ok := b.Type().LookupMRO(DunderRLShift); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "unsupported operand type(s) for <<: '"+a.Type().Name+"' and '"+b.Type().Name+"'")
}

// RShift performs Python right shift (a >> b).
func RShift(ctx *ExecContext, a, b Value) Value {
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		shift := int64(b.num)
		if shift < 0 {
			return raiseValueError(ctx, "negative shift count")
		}
		val := int64(a.num)
		if shift < 64 {
			return Int64Val(val >> uint(shift))
		}
		if val < 0 {
			return Int64Val(-1)
		}
		return Int64Val(0)
	}
	if isAnyInt(a) && isAnyInt(b) {
		var tmpA, tmpB big.Int
		biB := bigIntOf(b, &tmpB)
		if biB.Sign() < 0 {
			return raiseValueError(ctx, "negative shift count")
		}
		if !biB.IsUint64() {
			if bigIntOf(a, &tmpA).Sign() < 0 {
				return Int64Val(-1)
			}
			return Int64Val(0)
		}
		res := new(big.Int).Rsh(bigIntOf(a, &tmpA), uint(biB.Uint64()))
		return normBig(res)
	}
	if m, _, ok := a.Type().LookupMRO(strRshift); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, a, b)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	if m, _, ok := b.Type().LookupMRO(DunderRRShift); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "unsupported operand type(s) for >>: '"+a.Type().Name+"' and '"+b.Type().Name+"'")
}

func unwrapInstanceInt(a Value) (int64, bool) {
	if a.IsInstance() && a.Type() != nil && IsSubclass(a.Type(), IntType) {
		inst := a.AsInstance()
		if len(inst.Slots) > 0 && inst.Slots[0].IsInt64() {
			return inst.Slots[0].AsInt64(), true
		}
		if v, ok := inst.GetAttr(strValue); ok && v.IsInt64() {
			return v.AsInt64(), true
		}
		if v, ok := inst.GetAttr(strPrimAttr); ok && v.IsInt64() {
			return v.AsInt64(), true
		}
	}
	return 0, false
}

// Invert performs Python bitwise invert (~a).
func Invert(ctx *ExecContext, a Value) Value {
	if a.ptr == &tagInt64 || a.ptr == &tagBool {
		return Int64Val(^int64(a.num))
	}
	if n, ok := unwrapInstanceInt(a); ok {
		return Int64Val(^n)
	}
	if isAnyInt(a) {
		var tmpA, tmpOne big.Int
		bi := bigIntOf(a, &tmpA)
		res := new(big.Int).Add(bi, tmpOne.SetInt64(1))
		res.Neg(res)
		return normBig(res)
	}
	if m, _, ok := a.Type().LookupMRO(strInvert); ok {
		if ctx != nil {
			res := ctx.Invoke1(m, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "bad operand type for unary ~: '"+a.Type().Name+"'")
}

// Positive performs Python unary positive (+a).
func Positive(ctx *ExecContext, a Value) Value {
	if a.ptr == &tagInt64 || a.ptr == &tagBool {
		return Int64Val(int64(a.num))
	}
	if n, ok := unwrapInstanceInt(a); ok {
		return Int64Val(n)
	}
	if a.ptr == &tagFloat64 {
		return a
	}
	if a.IsComplex() {
		return a
	}
	if isAnyInt(a) {
		return a
	}
	if m, _, ok := a.Type().LookupMRO(strPos); ok {
		if ctx != nil {
			res := ctx.Invoke1(m, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "bad operand type for unary +: '"+a.Type().Name+"'")
}

// Negative performs Python unary negative (-a).
func Negative(ctx *ExecContext, a Value) Value {
	if a.ptr == &tagInt64 {
		return Int64Val(-int64(a.num))
	}
	if a.ptr == &tagBool {
		return Int64Val(-int64(a.num))
	}
	if n, ok := unwrapInstanceInt(a); ok {
		return Int64Val(-n)
	}
	if a.ptr == &tagFloat64 {
		return Float64Val(-math.Float64frombits(a.num))
	}
	if a.IsComplex() {
		c := a.AsComplex()
		return NewComplexVal(-c.Real, -c.Imag)
	}
	if isAnyInt(a) {
		var tmpA big.Int
		return normBig(new(big.Int).Neg(bigIntOf(a, &tmpA)))
	}
	if m, _, ok := a.Type().LookupMRO(strNeg); ok {
		if ctx != nil {
			res := ctx.Invoke1(m, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "bad operand type for unary -: '"+a.Type().Name+"'")
}

// MatMul performs Python matrix multiplication (a @ b).
func MatMul(ctx *ExecContext, a, b Value) Value {
	if m, _, ok := a.Type().LookupMRO(strMatmul); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, a, b)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	if m, _, ok := b.Type().LookupMRO(DunderRMatMul); ok {
		if ctx != nil {
			res := ctx.Invoke2(m, b, a)
			if !res.IsNotImplemented() {
				return res
			}
		}
	}
	return raiseTypeError(ctx, "unsupported operand type(s) for @: '"+a.Type().Name+"' and '"+b.Type().Name+"'")
}

type pctSpec struct {
	left  bool
	plus  bool
	space bool
	zero  bool
	alt   bool
	width int // -1 if unspecified
	prec  int // -1 if unspecified
}

func parsePctSpec(spec string) (pctSpec, bool) {
	ps := pctSpec{width: -1, prec: -1}
	i := 0
	n := len(spec)
	for i < n {
		switch spec[i] {
		case '-':
			ps.left = true
			i++
		case '+':
			ps.plus = true
			i++
		case ' ':
			ps.space = true
			i++
		case '0':
			ps.zero = true
			i++
		case '#':
			ps.alt = true
			i++
		default:
			goto widthDone
		}
	}
widthDone:
	if i < n && spec[i] >= '0' && spec[i] <= '9' {
		w := 0
		for i < n && spec[i] >= '0' && spec[i] <= '9' {
			w = w*10 + int(spec[i]-'0')
			if w > 1<<20 {
				return ps, false
			}
			i++
		}
		ps.width = w
	}
	if i < n && spec[i] == '.' {
		i++
		p := 0
		for i < n && spec[i] >= '0' && spec[i] <= '9' {
			p = p*10 + int(spec[i]-'0')
			if p > 1<<20 {
				return ps, false
			}
			i++
		}
		ps.prec = p
	}
	if i != n {
		return ps, false
	}
	return ps, true
}

func appendPadBytes(buf []byte, ch byte, count int) []byte {
	for range count {
		buf = append(buf, ch)
	}
	return buf
}

func appendPctInt64(buf []byte, n int64, convType byte, ps pctSpec) []byte {
	neg := n < 0
	var u uint64
	if neg {
		u = uint64(-n)
	} else {
		u = uint64(n)
	}
	base := 10
	switch convType {
	case 'x', 'X':
		base = 16
	case 'o':
		base = 8
	}
	var numBuf [32]byte
	digits := strconv.AppendUint(numBuf[:0], u, base)
	if convType == 'X' {
		for k := range digits {
			if digits[k] >= 'a' && digits[k] <= 'f' {
				digits[k] -= 'a' - 'A'
			}
		}
	}
	if u == 0 && ps.prec == 0 {
		digits = digits[:0]
	}
	var sign byte
	switch {
	case neg:
		sign = '-'
	case ps.plus:
		sign = '+'
	case ps.space:
		sign = ' '
	}
	var prefix string
	if ps.alt {
		switch convType {
		case 'x':
			prefix = "0x"
		case 'X':
			prefix = "0X"
		case 'o':
			prefix = "0o"
		}
	}
	precZeros := 0
	if ps.prec > len(digits) {
		precZeros = ps.prec - len(digits)
	}
	if ps.alt && convType == 'o' && len(digits) == 0 && precZeros == 0 {
		// CPython: "%#.0o" % 0 == "0o0"
		precZeros = 1
	}
	signLen := 0
	if sign != 0 {
		signLen = 1
	}
	contentLen := signLen + len(prefix) + precZeros + len(digits)
	pad := 0
	if ps.width > contentLen {
		pad = ps.width - contentLen
	}
	// Explicit precision or left-align overrides the '0' flag.
	zeroPad := ps.zero && !ps.left && ps.prec < 0
	if !ps.left && !zeroPad && pad > 0 {
		buf = appendPadBytes(buf, ' ', pad)
	}
	if sign != 0 {
		buf = append(buf, sign)
	}
	if prefix != "" {
		buf = append(buf, prefix...)
	}
	if zeroPad && pad > 0 {
		buf = appendPadBytes(buf, '0', pad)
	}
	if precZeros > 0 {
		buf = appendPadBytes(buf, '0', precZeros)
	}
	buf = append(buf, digits...)
	if ps.left && pad > 0 {
		buf = appendPadBytes(buf, ' ', pad)
	}
	return buf
}

func appendPctFloat64(buf []byte, fVal float64, convType byte, ps pctSpec) []byte {
	upper := convType == 'F' || convType == 'E' || convType == 'G'
	var sign byte
	var body []byte
	var numBuf [64]byte
	isSpecial := false
	switch {
	case math.IsNaN(fVal):
		isSpecial = true
		if ps.plus {
			sign = '+'
		} else if ps.space {
			sign = ' '
		}
		if upper {
			body = append(numBuf[:0], "NAN"...)
		} else {
			body = append(numBuf[:0], "nan"...)
		}
	case math.IsInf(fVal, 0):
		isSpecial = true
		switch {
		case math.IsInf(fVal, -1):
			sign = '-'
		case ps.plus:
			sign = '+'
		case ps.space:
			sign = ' '
		}
		if upper {
			body = append(numBuf[:0], "INF"...)
		} else {
			body = append(numBuf[:0], "inf"...)
		}
	default:
		neg := math.Signbit(fVal)
		af := math.Abs(fVal)
		switch {
		case neg:
			sign = '-'
		case ps.plus:
			sign = '+'
		case ps.space:
			sign = ' '
		}
		prec := ps.prec
		if prec < 0 {
			prec = 6
		}
		switch convType {
		case 'f', 'F':
			body = strconv.AppendFloat(numBuf[:0], af, 'f', prec, 64)
			if ps.alt && prec == 0 {
				body = append(body, '.')
			}
		case 'e', 'E':
			body = strconv.AppendFloat(numBuf[:0], af, 'e', prec, 64)
			if ps.alt && prec == 0 {
				if ei := bytes.IndexByte(body, 'e'); ei >= 0 {
					body = append(body, 0)
					copy(body[ei+1:], body[ei:])
					body[ei] = '.'
				}
			}
		case 'g', 'G':
			if prec == 0 {
				prec = 1
			}
			if ps.alt {
				body = append(numBuf[:0], floatBody(af, 'g', prec, true, false)...)
			} else {
				body = strconv.AppendFloat(numBuf[:0], af, 'g', prec, 64)
			}
		}
		if upper {
			for k := range body {
				if body[k] >= 'a' && body[k] <= 'z' {
					body[k] -= 'a' - 'A'
				}
			}
		}
	}
	signLen := 0
	if sign != 0 {
		signLen = 1
	}
	contentLen := signLen + len(body)
	pad := 0
	if ps.width > contentLen {
		pad = ps.width - contentLen
	}
	zeroPad := ps.zero && !ps.left && !isSpecial
	if !ps.left && !zeroPad && pad > 0 {
		buf = appendPadBytes(buf, ' ', pad)
	}
	if sign != 0 {
		buf = append(buf, sign)
	}
	if zeroPad && pad > 0 {
		buf = appendPadBytes(buf, '0', pad)
	}
	buf = append(buf, body...)
	if ps.left && pad > 0 {
		buf = appendPadBytes(buf, ' ', pad)
	}
	return buf
}

func formatStringModCtx(ctx *ExecContext, fmtStr string, arg Value) Value {
	var items []Value
	var singleItem [1]Value
	var argDict *PyDict

	hasPositional := false
	for j := 0; j < len(fmtStr); j++ {
		if fmtStr[j] == '%' {
			if j+1 < len(fmtStr) && fmtStr[j+1] == '%' {
				j++
				continue
			}
			if j+1 < len(fmtStr) && fmtStr[j+1] == '(' {
				// mapping key
			} else {
				hasPositional = true
			}
		}
	}

	switch {
	case arg.IsTuple():
		items = arg.AsTuple().Items
	case arg.IsDict() && !hasPositional:
		argDict = arg.AsDict()
	default:
		singleItem[0] = arg
		items = singleItem[:]
	}

	var stackBuf [128]byte
	var buf []byte
	if len(fmtStr)+32 <= len(stackBuf) {
		buf = stackBuf[:0]
	} else {
		buf = make([]byte, 0, len(fmtStr)+32)
	}
	itemIdx := 0
	i := 0
	n := len(fmtStr)
	hasAnyMapKey := false

	for i < n {
		litStart := i
		for i < n && fmtStr[i] != '%' {
			i++
		}
		if i > litStart {
			buf = append(buf, fmtStr[litStart:i]...)
		}
		if i >= n {
			break
		}
		if i+1 < n && fmtStr[i+1] == '%' {
			buf = append(buf, '%')
			i += 2
			continue
		}
		i++ // skip '%'

		// Check for mapping key: %(name)...
		var mapKey string
		hasMapKey := false
		if i < n && fmtStr[i] == '(' {
			startKey := i + 1
			closeIdx := strings.IndexByte(fmtStr[startKey:], ')')
			if closeIdx >= 0 {
				mapKey = fmtStr[startKey : startKey+closeIdx]
				hasMapKey = true
				hasAnyMapKey = true
				i = startKey + closeIdx + 1
			}
		}

		// Flags / width / precision: e.g. -0+ #, width, .prec, *
		startSpec := i
		hasStar := false
		for i < n && (fmtStr[i] == '-' || fmtStr[i] == '+' || fmtStr[i] == '0' || fmtStr[i] == ' ' || fmtStr[i] == '#' || (fmtStr[i] >= '0' && fmtStr[i] <= '9') || fmtStr[i] == '.' || fmtStr[i] == '*') {
			if fmtStr[i] == '*' {
				hasStar = true
			}
			i++
		}
		if i >= n {
			return raiseValueError(ctx, "incomplete format")
		}
		specifier := fmtStr[startSpec:i]
		convType := fmtStr[i]
		i++

		if hasStar {
			for strings.Contains(specifier, "*") {
				if itemIdx >= len(items) {
					return raiseTypeError(ctx, "not enough arguments for format string")
				}
				starVal := items[itemIdx]
				itemIdx++
				if !starVal.IsInt64() && !starVal.IsBool() {
					return raiseTypeError(ctx, "* wants int")
				}
				starInt := starVal.AsInt64()
				specifier = strings.Replace(specifier, "*", strconv.FormatInt(starInt, 10), 1)
			}
		}

		var val Value
		if hasMapKey {
			switch {
			case argDict != nil && arg.Type() == DictType:
				var ok bool
				val, ok = argDict.Get(InternString(mapKey))
				if !ok {
					ctx.Raise(NewKeyError(NewStringVal(mapKey)))
					return NoneVal()
				}
			case argDict != nil:
				val = GetItemCtx(ctx, arg, InternString(mapKey))
				if ctx != nil && ctx.HasException() {
					return NoneVal()
				}
			case arg.IsInstance():
				if _, _, ok := arg.Type().LookupMRO(DunderGetItem); !ok {
					return raiseTypeError(ctx, "format requires a mapping")
				}
				val = GetItemCtx(ctx, arg, NewStringVal(mapKey))
				if ctx != nil && ctx.HasException() {
					return NoneVal()
				}
			default:
				return raiseTypeError(ctx, "format requires a mapping")
			}
		} else {
			if itemIdx >= len(items) {
				return raiseTypeError(ctx, "not enough arguments for format string")
			}
			val = items[itemIdx]
			itemIdx++
		}

		// Fast direct-to-buffer paths for common format specifiers.
		switch convType {
		case 's':
			if specifier == "" {
				switch {
				case val.IsAnyString():
					buf, _ = AppendValueBytes(buf, val)
				case val.IsInt64():
					buf = strconv.AppendInt(buf, val.AsInt64(), 10)
				case val.IsBool():
					if val.AsBool() {
						buf = append(buf, "True"...)
					} else {
						buf = append(buf, "False"...)
					}
				case val.IsFloat64():
					buf = AppendFloatRepr(buf, val.AsFloat64())
				case val.IsNone():
					buf = append(buf, "None"...)
				default:
					buf = append(buf, modConvert(ctx, val, PyStr)...)
				}
				continue
			}
			var rendered string
			if val.IsAnyString() {
				rendered = val.AsString()
			} else {
				rendered = modConvert(ctx, val, PyStr)
			}
			buf = append(buf, fmt.Sprintf("%"+specifier+"s", rendered)...)
			continue
		case 'r':
			rendered := modConvert(ctx, val, PyRepr)
			if specifier != "" {
				rendered = fmt.Sprintf("%"+specifier+"s", rendered)
			}
			buf = append(buf, rendered...)
			continue
		case 'a':
			rendered := asciiEscape(modConvert(ctx, val, PyRepr))
			if specifier != "" {
				rendered = fmt.Sprintf("%"+specifier+"s", rendered)
			}
			buf = append(buf, rendered...)
			continue
		case 'd', 'i', 'u', 'x', 'X', 'o':
			if val.IsInt64() || val.IsBool() {
				if ps, ok := parsePctSpec(specifier); ok {
					buf = appendPctInt64(buf, val.AsInt64(), convType, ps)
					continue
				}
			}
			verb := convType
			if verb == 'i' || verb == 'u' {
				verb = 'd'
			}
			strictIndex := convType == 'o' || convType == 'x' || convType == 'X'
			intVal, ok := pctArgToInt(ctx, val, convType, strictIndex)
			if !ok {
				return NoneVal()
			}
			if intVal.IsInt64() || intVal.IsBool() {
				if ps, ok := parsePctSpec(specifier); ok {
					buf = appendPctInt64(buf, intVal.AsInt64(), convType, ps)
					continue
				}
				buf = append(buf, fmt.Sprintf("%"+specifier+string(verb), intVal.AsInt64())...)
				continue
			}
			buf = append(buf, fmt.Sprintf("%"+specifier+string(verb), toBigInt(intVal))...)
			continue
		case 'f', 'F', 'e', 'E', 'g', 'G':
			var fVal float64
			switch {
			case val.IsFloat64():
				fVal = val.AsFloat64()
			case val.IsInt64() || val.IsBool():
				fVal = float64(val.AsInt64())
			default:
				var ok bool
				fVal, ok = pctArgToFloat64(ctx, val, convType)
				if !ok {
					return NoneVal()
				}
			}
			if ps, ok := parsePctSpec(specifier); ok {
				buf = appendPctFloat64(buf, fVal, convType, ps)
				continue
			}
			buf = append(buf, fmt.Sprintf("%"+specifier+string(convType), fVal)...)
			continue
		case 'c':
			switch {
			case val.IsAnyString():
				buf, _ = AppendValueBytes(buf, val)
			case val.IsInt64():
				buf = utf8.AppendRune(buf, rune(val.AsInt64()))
			default:
				return raiseTypeError(ctx, "%c requires int or char")
			}
			continue
		default:
			buf = append(buf, val.String()...)
		}
	}

	if !hasAnyMapKey && itemIdx < len(items) {
		return raiseTypeError(ctx, "not all arguments converted during string formatting")
	}

	return NewStringFromBytes(buf)
}

// modConvert renders v with fn, borrowing a VM context only when no active
// ExecContext was supplied.
func modConvert(ctx *ExecContext, v Value, fn func(*ExecContext, Value) string) string {
	if ctx != nil && ctx.CallHook != nil {
		return fn(ctx, v)
	}
	if AcquireExecContextHook != nil {
		tmpCtx, release := AcquireExecContextHook()
		defer release()
		return fn(tmpCtx, v)
	}
	return fn(ctx, v)
}

//go:noinline
func pctTypeName(v Value) string {
	if tp := v.Type(); tp != nil {
		return tp.Name
	}
	return "object"
}

//go:noinline
func invokeUnaryDunderPct(ctx *ExecContext, obj, dunder Value) (Value, bool, bool) {
	tp := obj.Type()
	if tp == nil {
		return NoneVal(), false, false
	}
	fn, _, ok := tp.LookupMRO(dunder)
	if !ok || fn.IsNone() || fn.HeaderPtr() == nil {
		return NoneVal(), false, false
	}
	run := func(useCtx *ExecContext) (Value, bool) {
		var res Value
		if descrGet := fn.Type().Slots.TpDescrGet; descrGet != nil {
			bound := descrGet(useCtx, fn, obj, tp)
			if useCtx != nil && useCtx.HasException() {
				return NoneVal(), true
			}
			res = useCtx.Invoke0(bound)
		} else {
			res = useCtx.Invoke1(fn, obj)
		}
		if useCtx != nil && useCtx.HasException() {
			return NoneVal(), true
		}
		return res, false
	}
	if ctx != nil && ctx.CallHook != nil {
		res, hadExc := run(ctx)
		return res, true, hadExc
	}
	if AcquireExecContextHook != nil {
		tmpCtx, release := AcquireExecContextHook()
		defer release()
		res, hadExc := run(tmpCtx)
		if hadExc && ctx != nil {
			ctx.Raise(tmpCtx.ActiveException)
			tmpCtx.ClearException()
		}
		return res, true, hadExc
	}
	if ctx != nil {
		res, hadExc := run(ctx)
		return res, true, hadExc
	}
	return NoneVal(), false, false
}

//go:noinline
func pctExtractIntResult(v Value) (Value, bool) {
	if v.IsInt64() || v.IsBool() || v.Kind() == KindBigInt {
		return v, true
	}
	if v.IsInstance() {
		inst := v.AsInstance()
		if inst.Header.Type != nil && (inst.Header.Type.Flags&FlagIsIntSub) != 0 && len(inst.Slots) > 0 {
			inner := inst.Slots[0]
			if inner.IsInt64() || inner.IsBool() || inner.Kind() == KindBigInt {
				return inner, true
			}
		}
	}
	return NoneVal(), false
}

// pctArgToFloat64 converts a non-exact %f/%F/%e/%E/%g/%G argument via CPython's
// PyNumber_Float protocol (__float__, then __index__), raising catchable Python
// exceptions through ctx instead of panicking.
//
//go:noinline
func pctArgToFloat64(ctx *ExecContext, v Value, convType byte) (float64, bool) {
	if v.IsFloat64() {
		return v.AsFloat64(), true
	}
	if v.IsInt64() || v.IsBool() {
		return float64(v.AsInt64()), true
	}
	if v.Kind() == KindBigInt {
		f, _ := new(big.Float).SetInt(&v.AsBigInt().Val).Float64()
		if math.IsInf(f, 0) {
			raiseOverflowError(ctx, "int too large to convert to float")
			return 0, false
		}
		return f, true
	}
	if v.IsInstance() {
		inst := v.AsInstance()
		if inst.Header.Type != nil && IsSubclass(inst.Header.Type, FloatType) &&
			len(inst.Slots) > 0 && inst.Slots[0].IsFloat64() {
			return inst.Slots[0].AsFloat64(), true
		}
	}
	if res, found, hadExc := invokeUnaryDunderPct(ctx, v, strFloat); found {
		if hadExc {
			return 0, false
		}
		if res.IsFloat64() {
			return res.AsFloat64(), true
		}
		if res.IsInstance() {
			inst := res.AsInstance()
			if inst.Header.Type != nil && IsSubclass(inst.Header.Type, FloatType) &&
				len(inst.Slots) > 0 && inst.Slots[0].IsFloat64() {
				return inst.Slots[0].AsFloat64(), true
			}
		}
		raiseTypeError(ctx, "__float__ returned non-float (type "+pctTypeName(res)+")")
		return 0, false
	}
	if res, found, hadExc := invokeUnaryDunderPct(ctx, v, strIndex); found {
		if hadExc {
			return 0, false
		}
		iv, ok := pctExtractIntResult(res)
		if !ok {
			raiseTypeError(ctx, "__index__ returned non-int (type "+pctTypeName(res)+")")
			return 0, false
		}
		if iv.Kind() == KindBigInt {
			f, _ := new(big.Float).SetInt(&iv.AsBigInt().Val).Float64()
			if math.IsInf(f, 0) {
				raiseOverflowError(ctx, "int too large to convert to float")
				return 0, false
			}
			return f, true
		}
		return float64(iv.AsInt64()), true
	}
	raiseTypeError(ctx, "must be real number, not "+pctTypeName(v))
	return 0, false
}

// pctArgToInt converts a %d/%i/%u (strictIndex=false: __int__ then __index__)
// or %o/%x/%X (strictIndex=true: __index__ only) argument via CPython's numeric
// protocol, raising catchable Python exceptions through ctx.
//
//go:noinline
func pctArgToInt(ctx *ExecContext, v Value, convType byte, strictIndex bool) (Value, bool) {
	if iv, ok := pctExtractIntResult(v); ok {
		return iv, true
	}
	if !strictIndex {
		if v.IsFloat64() {
			f := v.AsFloat64()
			if math.IsNaN(f) {
				raiseValueError(ctx, "cannot convert float NaN to integer")
				return NoneVal(), false
			}
			if math.IsInf(f, 0) {
				raiseOverflowError(ctx, "cannot convert float infinity to integer")
				return NoneVal(), false
			}
			bi, _ := new(big.Float).SetFloat64(f).Int(nil)
			return normBig(bi), true
		}
		if res, found, hadExc := invokeUnaryDunderPct(ctx, v, strInt); found {
			if hadExc {
				return NoneVal(), false
			}
			iv, ok := pctExtractIntResult(res)
			if !ok {
				raiseTypeError(ctx, "__int__ returned non-int (type "+pctTypeName(res)+")")
				return NoneVal(), false
			}
			return iv, true
		}
	}
	if res, found, hadExc := invokeUnaryDunderPct(ctx, v, strIndex); found {
		if hadExc {
			return NoneVal(), false
		}
		iv, ok := pctExtractIntResult(res)
		if !ok {
			raiseTypeError(ctx, "__index__ returned non-int (type "+pctTypeName(res)+")")
			return NoneVal(), false
		}
		return iv, true
	}
	if strictIndex {
		raiseTypeError(ctx, "%"+string(convType)+" format: an integer is required, not "+pctTypeName(v))
	} else {
		raiseTypeError(ctx, "%"+string(convType)+" format: a real number is required, not "+pctTypeName(v))
	}
	return NoneVal(), false
}

// bigFloorDivMod returns Python floor division and modulo for big integers.
func bigFloorDivMod(a, b *big.Int) (*big.Int, *big.Int) {
	if b.Sign() == 0 {
		panic("vm: ZeroDivisionError: integer division or modulo by zero")
	}
	q, r := new(big.Int).QuoRem(a, b, new(big.Int))
	if r.Sign() != 0 && (r.Sign() < 0) != (b.Sign() < 0) {
		q.Sub(q, big.NewInt(1))
		r.Add(r, b)
	}
	return q, r
}

func init() {
	if ByteArrayType == nil {
		return
	}
	ByteArrayType.Dict.Set(InternString("__delitem__"), NewBuiltinFuncVal("__delitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewTypeError("descriptor '__delitem__' of 'bytearray' object needs an argument"))
			return NoneVal()
		}
		if !args[0].IsByteArray() {
			ctx.Raise(NewTypeError("descriptor '__delitem__' requires a 'bytearray' object"))
			return NoneVal()
		}
		ba := args[0].AsByteArray()
		key := args[1]
		if key.IsInt64() {
			n := len(ba.Bytes())
			idx := int(key.AsInt64())
			if idx < 0 {
				idx += n
			}
			if idx < 0 || idx >= n {
				ctx.Raise(NewIndexError("bytearray index out of range"))
				return NoneVal()
			}
			ba.SetBytes(append(ba.Bytes()[:idx], ba.Bytes()[idx+1:]...))
			return NoneVal()
		}
		if key.IsSlice() {
			sl := key.AsSlice()
			start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(ba.Bytes()))
			if err != nil {
				ctx.Raise(NewValueError(err.Error()))
				return NoneVal()
			}
			if sliceLen == 0 {
				return NoneVal()
			}
			if step == 1 {
				ba.SetBytes(append(ba.Bytes()[:start], ba.Bytes()[stop:]...))
				return NoneVal()
			}
			del := make([]bool, len(ba.Bytes()))
			cur := start
			for range sliceLen {
				del[cur] = true
				cur += step
			}
			dst := 0
			for i, b := range ba.Bytes() {
				if !del[i] {
					ba.Bytes()[dst] = b
					dst++
				}
			}
			ba.SetBytes(ba.Bytes()[:dst])
			return NoneVal()
		}
		ctx.Raise(NewTypeError("bytearray indices must be integers or slices, not " + key.Type().Name))
		return NoneVal()
	}))
}
