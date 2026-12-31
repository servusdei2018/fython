package capi

import (
	"math"
	"math/big"
	"slices"
	"strings"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// PyLong_FromLong etc. — handlers are C-callable via purego callbacks.
// Signatures use int64 for C long (64-bit on linux/darwin).
func PyLong_FromLong(v int64) unsafe.Pointer {
	if v >= math.MinInt32 && v <= math.MaxInt32 {
		// still use Int64Val (fython unifies) — value identity preserved via map key.
		return val.ArenaToStub(val.Int64Val(v))
	}
	// CPython would create value; for small ints also Int64Val.
	return val.ArenaToStub(val.Int64Val(v))
}
func PyLong_FromLongLong(v int64) unsafe.Pointer {
	return val.ArenaToStub(val.Int64Val(v))
}
func PyLong_FromUnsignedLongLong(v uint64) unsafe.Pointer {
	if v <= uint64(math.MaxInt64) {
		return val.ArenaToStub(val.Int64Val(int64(v)))
	}
	bi := new(big.Int).SetUint64(v)
	return val.ArenaToStub(val.NewBigIntVal(bi))
}
func PyLong_FromSsize_t(v int64) unsafe.Pointer {
	return val.ArenaToStub(val.Int64Val(v))
}

func toInt64Checked(v val.Value) (int64, bool, string) {
	if v.IsInt64() || v.IsBool() {
		return v.AsInt64(), true, ""
	}
	if v.Kind() == val.KindBigInt {
		bi := &v.AsBigInt().Val
		if !bi.IsInt64() {
			return 0, false, "OverflowError"
		}
		return bi.Int64(), true, ""
	}
	// Accept int subclasses (e.g. IntEnum / IntFlag) via _value_ or __index__.
	if v.IsInstance() {
		if t := v.Type(); t != nil && val.IsSubclass(t, val.IntType) {
			if inst := v.AsInstance(); inst != nil {
				if vv, ok := inst.GetAttr(val.InternString("_value_")); ok {
					if vv.IsInt64() || vv.IsBool() {
						return vv.AsInt64(), true, ""
					}
					if vv.Kind() == val.KindBigInt {
						bi := &vv.AsBigInt().Val
						if !bi.IsInt64() {
							return 0, false, "OverflowError"
						}
						return bi.Int64(), true, ""
					}
				}
			}
		}
	}
	// CPython PyLong_AsLong accepts objects implementing __index__.
	ctx := CurrentContext()
	if ctx != nil {
		if t := v.Type(); t != nil {
			if fn, _, ok := t.LookupMRO(val.InternString("__index__")); ok {
				var res val.Value
				var hadRes bool
				func() {
					defer func() { _ = recover() }()
					res = ctx.Invoke1(fn, v)
					hadRes = true
				}()
				if hadRes && !ctx.HasException() {
					if res.IsInt64() || res.IsBool() {
						return res.AsInt64(), true, ""
					}
					if res.Kind() == val.KindBigInt {
						bi := &res.AsBigInt().Val
						if !bi.IsInt64() {
							return 0, false, "OverflowError"
						}
						return bi.Int64(), true, ""
					}
				}
			}
		}
	}
	return 0, false, "TypeError"
}

func PyLong_AsLong(o unsafe.Pointer) int64 {
	if o == nil {
		pyErrSetTypeError("PyLong_AsLong called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	i, ok, kind := toInt64Checked(v)
	if !ok {
		if kind == "OverflowError" {
			pyErrSetOverflow("Python int too large to convert to C long")
		} else {
			pyErrSetTypeError("'int' object expected")
		}
		return -1
	}
	return i
}
func PyLong_AsLongLong(o unsafe.Pointer) int64 { return PyLong_AsLong(o) }
func PyLong_AsSsize_t(o unsafe.Pointer) int64  { return PyLong_AsLong(o) }

func PyLong_AsSize_t(o unsafe.Pointer) uint64 {
	if o == nil {
		pyErrSetTypeError("PyLong_AsSize_t called with NULL")
		return math.MaxUint64
	}
	v := val.ArenaFromStub(o)
	if v.IsInt64() || v.IsBool() {
		n := v.AsInt64()
		if n < 0 {
			pyErrSetOverflow("can't convert negative int to unsigned")
			return math.MaxUint64
		}
		return uint64(n)
	}
	if v.Kind() == val.KindBigInt {
		bi := &v.AsBigInt().Val
		if bi.Sign() < 0 {
			pyErrSetOverflow("can't convert negative int to unsigned")
			return math.MaxUint64
		}
		if !bi.IsUint64() {
			pyErrSetOverflow("Python int too large to convert to C size_t")
			return math.MaxUint64
		}
		return bi.Uint64()
	}
	pyErrSetTypeError("'int' object expected")
	return math.MaxUint64
}

func PyLong_AsUnsignedLong(o unsafe.Pointer) uint64 {
	return PyLong_AsSize_t(o)
}

// pyLongAsOverflow converts an integer for the C long and long long APIs.
// It reports overflow through overflowPtr and leaves other errors pending.
func pyLongAsOverflow(o unsafe.Pointer, overflowPtr unsafe.Pointer) (int64, bool) {
	if overflowPtr != nil {
		*(*int32)(overflowPtr) = 0
	}
	if o == nil {
		pyErrSetTypeError("integer conversion called with NULL")
		return -1, false
	}
	index := PyNumber_Index(o)
	if index == nil {
		return -1, false
	}
	defer _Py_DecRef(index)
	value := val.ArenaFromStub(index)
	if value.IsInt64() || value.IsBool() {
		return value.AsInt64(), true
	}
	if value.Kind() != val.KindBigInt {
		pyErrSetTypeError("__index__ returned non-integer")
		return -1, false
	}
	integer := &value.AsBigInt().Val
	if integer.IsInt64() {
		return integer.Int64(), true
	}
	if overflowPtr != nil {
		if integer.Sign() < 0 {
			*(*int32)(overflowPtr) = -1
		} else {
			*(*int32)(overflowPtr) = 1
		}
	}
	return -1, true
}

// PyLong_AsLongAndOverflow converts to a C long and reports overflow through
// overflowPtr.
func PyLong_AsLongAndOverflow(o unsafe.Pointer, overflowPtr unsafe.Pointer) int64 {
	value, _ := pyLongAsOverflow(o, overflowPtr)
	return value
}

// PyLong_AsLongLongAndOverflow converts to a signed 64-bit integer and reports
// overflow through overflowPtr without raising OverflowError.
func PyLong_AsLongLongAndOverflow(o unsafe.Pointer, overflowPtr unsafe.Pointer) int64 {
	value, _ := pyLongAsOverflow(o, overflowPtr)
	return value
}

func PyLong_AsInt(o unsafe.Pointer) int32 {
	v := PyLong_AsLong(o)
	if v == -1 && HasError() {
		return -1
	}
	if v < math.MinInt32 || v > math.MaxInt32 {
		pyErrSetOverflow("Python int too large to convert to C int")
		return -1
	}
	return int32(v)
}

func PyLong_FromString(strPtr unsafe.Pointer, pendPtr unsafe.Pointer, base int32) unsafe.Pointer {
	if strPtr == nil {
		pyErrSetTypeError("PyLong_FromString called with NULL")
		return nil
	}
	raw := GoString(strPtr)
	trimmed := strings.TrimSpace(raw)
	if base == 0 || (base >= 2 && base <= 36) {
		bi, ok := new(big.Int).SetString(strings.ReplaceAll(trimmed, "_", ""), int(base))
		if !ok {
			pyErrSetValueError("invalid literal for int()")
			return nil
		}
		if pendPtr != nil {
			*(*uintptr)(pendPtr) = uintptr(strPtr) + uintptr(len(raw))
		}
		if bi.IsInt64() {
			return val.ArenaToStub(val.Int64Val(bi.Int64()))
		}
		return val.ArenaToStub(val.NewBigIntVal(bi))
	}
	pyErrSetValueError("int() base must be >= 2 and <= 36, or 0")
	return nil
}

func PyLong_FromUnicodeObject(uPtr unsafe.Pointer, base int32) unsafe.Pointer {
	if uPtr == nil {
		pyErrSetTypeError("PyLong_FromUnicodeObject called with NULL")
		return nil
	}
	v := val.ArenaFromStub(uPtr)
	if !v.IsAnyString() {
		pyErrSetTypeError("PyLong_FromUnicodeObject argument must be str")
		return nil
	}
	raw := strings.TrimSpace(strings.ReplaceAll(v.AsString(), "_", ""))
	if base != 0 && (base < 2 || base > 36) {
		pyErrSetValueError("int() base must be >= 2 and <= 36, or 0")
		return nil
	}
	bi, ok := new(big.Int).SetString(raw, int(base))
	if !ok {
		pyErrSetValueError("invalid literal for int()")
		return nil
	}
	if bi.IsInt64() {
		return val.ArenaToStub(val.Int64Val(bi.Int64()))
	}
	return val.ArenaToStub(val.NewBigIntVal(bi))
}

func PyBool_FromLong(v int64) unsafe.Pointer {
	if v != 0 {
		return val.ArenaBorrowStub(val.BoolVal(true))
	}
	return val.ArenaBorrowStub(val.BoolVal(false))
}

// Float / Complex
func PyFloat_FromDouble(v float64) unsafe.Pointer {
	return val.ArenaToStub(val.Float64Val(v))
}

// PyFloat_AsDouble — out-pointer form for purego (float returns unsupported in callbacks).
// Shim's PyFloat_AsDouble allocates storage and calls this to obtain the double.
func PyFloat_AsDoublePtr(o unsafe.Pointer, out unsafe.Pointer) {
	if out == nil {
		return
	}
	*((*float64)(out)) = -1.0
	if o == nil {
		pyErrSetTypeError("PyFloat_AsDouble called with NULL")
		return
	}
	v := val.ArenaFromStub(o)
	if v.IsFloat64() {
		*((*float64)(out)) = v.AsFloat64()
		return
	}
	if v.IsInt64() || v.IsBool() {
		*((*float64)(out)) = float64(v.AsInt64())
		return
	}
	if v.Kind() == val.KindBigInt {
		f, _ := v.AsBigInt().Val.Float64()
		*((*float64)(out)) = f
		return
	}
	// CPython's PyFloat_Check accepts float subclasses.
	if v.IsInstance() {
		inst := v.AsInstance()
		if inst.Header.Type != nil && val.IsSubclass(inst.Header.Type, val.FloatType) &&
			len(inst.Slots) > 0 && inst.Slots[0].IsFloat64() {
			*((*float64)(out)) = inst.Slots[0].AsFloat64()
			return
		}
	}
	// CPython falls back to nb_float (__float__), then nb_index (__index__).
	// This is required for numeric extension scalars (e.g. numpy.float64,
	// numpy.int64) that are not built-in float/int instances.
	ctx := CurrentContext()
	t := v.Type()
	if t != nil {
		if fn, _, ok := t.LookupMRO(val.InternString("__float__")); ok {
			if ctx == nil {
				pyErrSetTypeError("PyFloat_AsDouble called without execution context")
				return
			}
			var res val.Value
			var rec any
			func() {
				defer func() { rec = recover() }()
				res = ctx.Invoke1(fn, v)
			}()
			if rec != nil {
				if ev, ok := rec.(val.Value); ok {
					SetError(ev)
				} else {
					pyErrSetTypeError("__float__ failed")
				}
				return
			}
			if ctx.HasException() {
				return
			}
			if res.IsFloat64() {
				*((*float64)(out)) = res.AsFloat64()
				return
			}
			if res.IsInstance() {
				ri := res.AsInstance()
				if ri.Header.Type != nil && val.IsSubclass(ri.Header.Type, val.FloatType) &&
					len(ri.Slots) > 0 && ri.Slots[0].IsFloat64() {
					*((*float64)(out)) = ri.Slots[0].AsFloat64()
					return
				}
			}
			typeName := "object"
			if res.Type() != nil {
				typeName = res.Type().Name
			}
			pyErrSetTypeError("__float__ returned non-float (type " + typeName + ")")
			return
		}
		if _, _, ok := t.LookupMRO(val.InternString("__index__")); ok {
			idx := PyNumber_Index(o)
			if idx == nil {
				return
			}
			iv := val.ArenaFromStub(idx)
			switch {
			case iv.IsInt64() || iv.IsBool():
				*((*float64)(out)) = float64(iv.AsInt64())
			case iv.Kind() == val.KindBigInt:
				f, _ := iv.AsBigInt().Val.Float64()
				*((*float64)(out)) = f
			default:
				typeName := "object"
				if iv.Type() != nil {
					typeName = iv.Type().Name
				}
				pyErrSetTypeError("__index__ returned non-int (type " + typeName + ")")
			}
			_Py_DecRef(idx)
			return
		}
	}
	typeName := "object"
	if t != nil {
		typeName = t.Name
	}
	pyErrSetTypeError("must be real number, not " + typeName)
}

// Backwards-compat wrapper kept for direct Go callers (not used as callback).
func PyFloat_AsDouble(o unsafe.Pointer) float64 {
	var out float64
	PyFloat_AsDoublePtr(o, unsafe.Pointer(&out))
	return out
}
func PyComplex_FromDoubles(re, im float64) unsafe.Pointer {
	return val.ArenaToStub(val.NewComplexVal(re, im))
}

func PyComplex_RealAsDoublePtr(o unsafe.Pointer, out unsafe.Pointer) {
	if out == nil {
		return
	}
	*((*float64)(out)) = -1.0
	if o == nil {
		pyErrSetTypeError("PyComplex_RealAsDouble called with NULL")
		return
	}
	v := val.ArenaFromStub(o)
	if v.IsComplex() {
		*((*float64)(out)) = v.AsComplex().Real
		return
	}
	PyFloat_AsDoublePtr(o, out)
}

func PyComplex_ImagAsDoublePtr(o unsafe.Pointer, out unsafe.Pointer) {
	if out == nil {
		return
	}
	*((*float64)(out)) = -1.0
	if o == nil {
		pyErrSetTypeError("PyComplex_ImagAsDouble called with NULL")
		return
	}
	v := val.ArenaFromStub(o)
	if v.IsComplex() {
		*((*float64)(out)) = v.AsComplex().Imag
		return
	}
	if v.IsFloat64() || v.IsInt64() || v.IsBool() || v.Kind() == val.KindBigInt {
		*((*float64)(out)) = 0.0
		return
	}
	var scratch float64
	PyFloat_AsDoublePtr(o, unsafe.Pointer(&scratch))
	if HasError() {
		return
	}
	*((*float64)(out)) = 0.0
}

func PyLong_FromInt32(v int32) unsafe.Pointer {
	return val.ArenaToStub(val.Int64Val(int64(v)))
}

func PyLong_FromUInt32(v uint32) unsafe.Pointer {
	return val.ArenaToStub(val.Int64Val(int64(v)))
}

const (
	pyAsNativeBytesBigEndian      = 0
	pyAsNativeBytesLittleEndian   = 1
	pyAsNativeBytesNativeEndian   = 3
	pyAsNativeBytesUnsignedBuffer = 4
	pyAsNativeBytesRejectNegative = 8
	pyAsNativeBytesAllowIndex     = 16
)

func toBigIntForNativeBytes(v val.Value, allowIndex bool) (*big.Int, bool) {
	if v.IsInt64() || v.IsBool() {
		return big.NewInt(v.AsInt64()), true
	}
	if v.Kind() == val.KindBigInt {
		return new(big.Int).Set(&v.AsBigInt().Val), true
	}
	if allowIndex {
		ctx := CurrentContext()
		if ctx != nil {
			if t := v.Type(); t != nil {
				if fn, _, ok := t.LookupMRO(val.InternString("__index__")); ok {
					var res val.Value
					var rec any
					func() {
						defer func() { rec = recover() }()
						res = ctx.Invoke1(fn, v)
					}()
					if rec == nil && !ctx.HasException() {
						if res.IsInt64() || res.IsBool() {
							return big.NewInt(res.AsInt64()), true
						}
						if res.Kind() == val.KindBigInt {
							return new(big.Int).Set(&res.AsBigInt().Val), true
						}
					}
				}
			}
		}
	}
	return nil, false
}

func PyLong_AsNativeBytes(o unsafe.Pointer, buffer unsafe.Pointer, nBytes int64, flags int32) int64 {
	if o == nil {
		pyErrSetTypeError("PyLong_AsNativeBytes called with NULL")
		return -1
	}
	if flags == -1 {
		flags = pyAsNativeBytesNativeEndian | pyAsNativeBytesAllowIndex
	}
	allowIndex := (flags & pyAsNativeBytesAllowIndex) != 0
	bi, ok := toBigIntForNativeBytes(val.ArenaFromStub(o), allowIndex)
	if !ok {
		pyErrSetTypeError("integer expected")
		return -1
	}
	negative := bi.Sign() < 0
	unsignedBuf := (flags & pyAsNativeBytesUnsignedBuffer) != 0
	rejectNeg := (flags & pyAsNativeBytesRejectNegative) != 0
	if negative && (rejectNeg || unsignedBuf) {
		pyErrSetOverflow("can't convert negative int to unsigned")
		return -1
	}
	littleEndian := (flags & 3) != pyAsNativeBytesBigEndian // 1 or 3 (arm64/x86_64 native is little-endian)

	var needed int
	switch {
	case bi.Sign() == 0:
		needed = 1
	case unsignedBuf:
		needed = (bi.BitLen() + 7) / 8
	case !negative:
		// Signed non-negative: need extra byte if top bit would be 1.
		needed = (bi.BitLen() + 8) / 8
	default:
		// Signed negative two's complement: -(bi + 1) bitlen + 1 sign bit.
		tmp := new(big.Int).Add(bi, big.NewInt(1))
		tmp.Neg(tmp)
		needed = (tmp.BitLen() + 8) / 8
	}
	if nBytes <= 0 || buffer == nil {
		return int64(needed)
	}

	out := unsafe.Slice((*byte)(buffer), int(nBytes))
	if !negative {
		for i := range out {
			out[i] = 0
		}
		mag := bi.Bytes() // big-endian
		if littleEndian {
			for i := 0; i < len(mag) && i < len(out); i++ {
				out[i] = mag[len(mag)-1-i]
			}
		} else {
			for i := 0; i < len(mag) && i < len(out); i++ {
				out[len(out)-1-i] = mag[len(mag)-1-i]
			}
		}
	} else {
		// Two's complement for negative bi into len(out) bytes: (1 << (8*n)) + bi
		mod := new(big.Int).Lsh(big.NewInt(1), uint(len(out)*8))
		twos := new(big.Int).Add(mod, bi)
		if twos.Sign() < 0 {
			// Truncate to low len(out) bytes
			mask := new(big.Int).Sub(mod, big.NewInt(1))
			twos.And(bi, mask)
		}
		mag := twos.Bytes()
		for i := range out {
			out[i] = 0xff
		}
		if littleEndian {
			for i := range out {
				if i < len(mag) {
					out[i] = mag[len(mag)-1-i]
				} else {
					out[i] = 0
				}
			}
		} else {
			for i := range out {
				if i < len(mag) {
					out[len(out)-1-i] = mag[len(mag)-1-i]
				} else {
					out[len(out)-1-i] = 0
				}
			}
		}
	}
	return int64(needed)
}

func PyLong_FromNativeBytes(buffer unsafe.Pointer, nBytes uint64, flags int32) unsafe.Pointer {
	if nBytes == 0 {
		return val.ArenaToStub(val.Int64Val(0))
	}
	if buffer == nil {
		pyErrSetTypeError("PyLong_FromNativeBytes called with NULL buffer")
		return nil
	}
	if flags == -1 {
		flags = pyAsNativeBytesNativeEndian
	}
	src := unsafe.Slice((*byte)(buffer), int(nBytes))
	littleEndian := (flags & 3) != pyAsNativeBytesBigEndian
	unsignedBuf := (flags & pyAsNativeBytesUnsignedBuffer) != 0

	be := make([]byte, len(src))
	if littleEndian {
		for i := range src {
			be[len(src)-1-i] = src[i]
		}
	} else {
		copy(be, src)
	}
	bi := new(big.Int).SetBytes(be)
	if !unsignedBuf && len(be) > 0 && (be[0]&0x80) != 0 {
		mod := new(big.Int).Lsh(big.NewInt(1), uint(len(be)*8))
		bi.Sub(bi, mod)
	}
	if bi.IsInt64() {
		return val.ArenaToStub(val.Int64Val(bi.Int64()))
	}
	return val.ArenaToStub(val.NewBigIntVal(bi))
}

// PyLong_ExportMeta implements PEP 757 metadata query:
// returns 0 if obj fits in int64 (writes *outI64),
// returns 1 if obj requires base-2^30 digits (writes *outNeg, *outNdigits),
// returns -1 on error (sets TypeError).
func PyLong_ExportMeta(o unsafe.Pointer, outI64, outNeg, outNdigits unsafe.Pointer) int32 {
	if o == nil {
		pyErrSetTypeError("PyLong_Export called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	if v.IsInt64() || v.IsBool() {
		if outI64 != nil {
			*((*int64)(outI64)) = v.AsInt64()
		}
		return 0
	}
	if v.Kind() == val.KindBigInt {
		bi := &v.AsBigInt().Val
		if bi.IsInt64() {
			if outI64 != nil {
				*((*int64)(outI64)) = bi.Int64()
			}
			return 0
		}
		neg := int32(0)
		if bi.Sign() < 0 {
			neg = 1
		}
		nd := int64((bi.BitLen() + 29) / 30)
		if nd == 0 {
			nd = 1
		}
		if outNeg != nil {
			*((*int32)(outNeg)) = neg
		}
		if outNdigits != nil {
			*((*int64)(outNdigits)) = nd
		}
		return 1
	}
	pyErrSetTypeError("PyLong_Export expects an int")
	return -1
}

// PyLong_ExportDigits writes base-2^30 little-endian uint32 digits into buf.
func PyLong_ExportDigits(o unsafe.Pointer, buf unsafe.Pointer, ndigits int64) int32 {
	if o == nil || buf == nil || ndigits <= 0 {
		return -1
	}
	v := val.ArenaFromStub(o)
	if v.Kind() != val.KindBigInt {
		return -1
	}
	tmp := new(big.Int).Abs(&v.AsBigInt().Val)
	mask := big.NewInt((1 << 30) - 1)
	rem := new(big.Int)
	out := unsafe.Slice((*uint32)(buf), int(ndigits))
	for i := range out {
		rem.And(tmp, mask)
		out[i] = uint32(rem.Uint64())
		tmp.Rsh(tmp, 30)
	}
	return 0
}

// PyLong_FromBase30 constructs an int from little-endian base-2^30 uint32 digits.
func PyLong_FromBase30(negative int32, digits unsafe.Pointer, ndigits int64) unsafe.Pointer {
	if ndigits <= 0 || digits == nil {
		return val.ArenaToStub(val.Int64Val(0))
	}
	src := unsafe.Slice((*uint32)(digits), int(ndigits))
	bi := new(big.Int)
	for _, d := range slices.Backward(src) {
		bi.Lsh(bi, 30)
		bi.Or(bi, big.NewInt(int64(d)))
	}
	if negative != 0 && bi.Sign() != 0 {
		bi.Neg(bi)
	}
	if bi.IsInt64() {
		return val.ArenaToStub(val.Int64Val(bi.Int64()))
	}
	return val.ArenaToStub(val.NewBigIntVal(bi))
}

// PyLong_AsByteArray implements CPython 3.13+'s 6-argument _PyLong_AsByteArray.
func PyLong_AsByteArray(vPtr, bufPtr unsafe.Pointer, n uint64, littleEndian, isSigned, withExceptions int32) int32 {
	if vPtr == nil || (n > 0 && bufPtr == nil) {
		if withExceptions != 0 {
			pyErrSetTypeError("_PyLong_AsByteArray called with NULL")
		}
		return -1
	}
	v := val.ArenaFromStub(vPtr)
	var out []byte
	if n > 0 {
		out = unsafe.Slice((*byte)(bufPtr), int(n))
	}
	if v.IsBool() || v.IsInt64() {
		var iv int64
		if v.IsBool() {
			if v.AsBool() {
				iv = 1
			}
		} else {
			iv = v.AsInt64()
		}
		if isSigned == 0 {
			if iv < 0 {
				if withExceptions != 0 {
					pyErrSetString(val.OverflowErrorType, "can't convert negative int to unsigned")
				}
				return -1
			}
			u := uint64(iv)
			if n == 0 {
				if u != 0 {
					if withExceptions != 0 {
						pyErrSetString(val.OverflowErrorType, "int too big to convert")
					}
					return -1
				}
				return 0
			}
			if n < 8 && (u>>(8*n)) != 0 {
				if withExceptions != 0 {
					pyErrSetString(val.OverflowErrorType, "int too big to convert")
				}
				return -1
			}
			clear(out)
			if littleEndian != 0 {
				limit := min(int(n), 8)
				for i := range limit {
					out[i] = byte(u >> (8 * i))
				}
			} else {
				limit := min(int(n), 8)
				for i := range limit {
					out[int(n)-1-i] = byte(u >> (8 * i))
				}
			}
			return 0
		}
		if n == 0 {
			if iv != 0 {
				if withExceptions != 0 {
					pyErrSetString(val.OverflowErrorType, "int too big to convert")
				}
				return -1
			}
			return 0
		}
		if n < 8 {
			minV := -(int64(1) << (8*n - 1))
			maxV := (int64(1) << (8*n - 1)) - 1
			if iv < minV || iv > maxV {
				if withExceptions != 0 {
					pyErrSetString(val.OverflowErrorType, "int too big to convert")
				}
				return -1
			}
		}
		var fill byte
		if iv < 0 {
			fill = 0xFF
		}
		for i := range out {
			out[i] = fill
		}
		u := uint64(iv)
		limit := min(int(n), 8)
		if littleEndian != 0 {
			for i := range limit {
				out[i] = byte(u >> (8 * i))
			}
		} else {
			for i := range limit {
				out[int(n)-1-i] = byte(u >> (8 * i))
			}
		}
		return 0
	}
	if v.Kind() != val.KindBigInt {
		if withExceptions != 0 {
			pyErrSetTypeError("_PyLong_AsByteArray expects an int")
		}
		return -1
	}
	bi := &v.AsBigInt().Val
	if n == 0 {
		if bi.Sign() != 0 {
			if withExceptions != 0 {
				pyErrSetString(val.OverflowErrorType, "int too big to convert")
			}
			return -1
		}
		return 0
	}
	bits := int(n) * 8
	var mag *big.Int
	if bi.Sign() < 0 {
		if isSigned == 0 {
			if withExceptions != 0 {
				pyErrSetString(val.OverflowErrorType, "can't convert negative int to unsigned")
			}
			return -1
		}
		twos := new(big.Int).Add(bi, new(big.Int).Lsh(big.NewInt(1), uint(bits)))
		if twos.Sign() < 0 || twos.Bit(bits-1) == 0 {
			if withExceptions != 0 {
				pyErrSetString(val.OverflowErrorType, "int too big to convert")
			}
			return -1
		}
		mag = twos
	} else {
		maxBits := bits
		if isSigned != 0 {
			maxBits = bits - 1
		}
		if bi.BitLen() > maxBits {
			if withExceptions != 0 {
				pyErrSetString(val.OverflowErrorType, "int too big to convert")
			}
			return -1
		}
		mag = bi
	}
	mag.FillBytes(out)
	if littleEndian != 0 {
		slices.Reverse(out)
	}
	return 0
}

// Aliases for registry convenience.
var (
	_ = PyLong_FromLong
)
