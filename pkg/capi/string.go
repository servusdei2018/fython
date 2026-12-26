package capi

import (
	"strings"
	"unicode/utf8"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func PyUnicode_FromString(p unsafe.Pointer) unsafe.Pointer {
	if p == nil {
		pyErrSetTypeError("PyUnicode_FromString called with NULL")
		return nil
	}
	s := GoString(p)
	return val.ArenaToStub(val.NewStringVal(s))
}

func PyUnicode_FromStringAndSize(p unsafe.Pointer, size int64) unsafe.Pointer {
	if p == nil {
		if size < 0 {
			pyErrSetTypeError("PyUnicode_FromStringAndSize called with NULL and negative size")
			return nil
		}
		// CPython: NULL with size allocates empty? Actually NULL means "create from no data" -> empty string
		// For bytes, NULL+size allocates size zeros. For unicode, treat as empty.
		return val.ArenaToStub(val.NewStringVal(""))
	}
	if size < 0 {
		s := GoString(p)
		return val.ArenaToStub(val.NewStringVal(s))
	}
	b := GoBytes(p, size)
	return val.ArenaToStub(val.NewStringVal(string(b)))
}

// PyUnicode_FromFormat formats a CPython printf-style string using the typed
// argument array packed by shim/fython_abi3_shim.c and returns a new str.
func PyUnicode_FromFormat(format unsafe.Pointer, argsArr unsafe.Pointer, count int64) unsafe.Pointer {
	if format == nil {
		pyErrSetString(val.RuntimeErrorType, "PyUnicode_FromFormat called with NULL")
		return nil
	}
	s, ok := formatPyFormat(GoString(format), argsArr, count, true)
	if !ok {
		return nil
	}
	return val.ArenaToStub(val.NewStringVal(s))
}

func PyUnicode_AsUTF8(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyUnicode_AsUTF8 called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if !v.IsAnyString() {
		pyErrSetTypeError("PyUnicode_AsUTF8 argument must be str")
		return nil
	}
	return val.ArenaStubUTF8(o)
}

func PyUnicode_AsUTF8AndSize(o unsafe.Pointer, sizePtr unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyUnicode_AsUTF8AndSize called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if !v.IsAnyString() {
		pyErrSetTypeError("PyUnicode_AsUTF8AndSize argument must be str")
		return nil
	}
	if sizePtr != nil {
		*((*int64)(sizePtr)) = int64(v.StringByteLen())
	}
	return val.ArenaStubUTF8(o)
}

func PyBytes_FromStringAndSize(p unsafe.Pointer, size int64) unsafe.Pointer {
	if p == nil {
		if size < 0 {
			pyErrSetTypeError("PyBytes_FromStringAndSize called with NULL and negative size")
			return nil
		}
		b := make([]byte, size, size+1)
		return val.ArenaToStub(val.NewBytesVal(b))
	}
	if size < 0 {
		// size -1? CPython requires size >=0? Treat -1 as strlen
		s := GoString(p)
		return val.ArenaToStub(val.NewBytesVal([]byte(s)))
	}
	b := GoBytes(p, size)
	// GoBytes returns copy; ensure non-nil for size 0
	if b == nil {
		b = []byte{}
	}
	return val.ArenaToStub(val.NewBytesVal(b))
}

func PyBytes_AsString(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyBytes_AsString called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if !v.IsBytes() && !v.IsByteArray() && !v.IsMemoryView() {
		pyErrSetTypeError("PyBytes_AsString argument must be bytes-like")
		return nil
	}
	return val.ArenaStubUTF8(o)
}

func PyBytes_Size(o unsafe.Pointer) int64 {
	if o == nil {
		pyErrSetTypeError("PyBytes_Size called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	switch {
	case v.IsBytes():
		return int64(len(v.AsBytes().Data))
	case v.IsByteArray():
		return int64(len(v.AsByteArray().Data))
	case v.IsMemoryView():
		return int64(len(v.AsMemoryView().Buf))
	default:
		pyErrSetTypeError("PyBytes_Size argument must be bytes-like")
		return -1
	}
}

func PyUnicode_InternFromString(sPtr unsafe.Pointer) unsafe.Pointer {
	if sPtr == nil {
		pyErrSetTypeError("PyUnicode_InternFromString called with NULL")
		return nil
	}
	return val.ArenaToStub(val.InternString(GoString(sPtr)))
}

func PyBytes_FromObject(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyBytes_FromObject called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if v.IsBytes() {
		return val.ArenaToStub(v)
	}
	if v.IsByteArray() {
		src := v.AsByteArray().Data
		cp := make([]byte, len(src))
		copy(cp, src)
		return val.ArenaToStub(val.NewBytesVal(cp))
	}
	if v.IsMemoryView() {
		src := v.AsMemoryView().Buf
		cp := make([]byte, len(src))
		copy(cp, src)
		return val.ArenaToStub(val.NewBytesVal(cp))
	}
	if v.IsInt64() {
		n := v.AsInt64()
		if n < 0 {
			pyErrSetValueError("negative count")
			return nil
		}
		return val.ArenaToStub(val.NewBytesVal(make([]byte, n)))
	}
	ctx := CurrentContext()
	if ctx != nil {
		var out val.Value
		var rec any
		func() {
			defer func() { rec = recover() }()
			out = ctx.Call(val.TypeVal(val.BytesType), []val.Value{v}, nil)
		}()
		if rec != nil {
			if ev, ok := rec.(val.Value); ok {
				SetError(ev)
			} else {
				pyErrSetTypeError("cannot convert object to bytes")
			}
			return nil
		}
		if ctx.HasException() {
			return nil
		}
		return val.ArenaToStub(out)
	}
	pyErrSetTypeError("cannot convert object to bytes")
	return nil
}

func PyUnicode_FromKindAndData(kind int32, buf unsafe.Pointer, size int64) unsafe.Pointer {
	if size < 0 {
		pyErrSetValueError("size must be positive")
		return nil
	}
	if size == 0 {
		return val.ArenaToStub(val.NewStringVal(""))
	}
	if buf == nil {
		pyErrSetTypeError("PyUnicode_FromKindAndData called with NULL buffer")
		return nil
	}
	switch kind {
	case 1:
		b := unsafe.Slice((*byte)(buf), size)
		var sb strings.Builder
		sb.Grow(int(size))
		for _, c := range b {
			sb.WriteRune(rune(c))
		}
		return val.ArenaToStub(val.NewStringVal(sb.String()))
	case 2:
		u16 := unsafe.Slice((*uint16)(buf), size)
		var sb strings.Builder
		sb.Grow(int(size) * 2)
		for _, c := range u16 {
			sb.WriteRune(rune(c))
		}
		return val.ArenaToStub(val.NewStringVal(sb.String()))
	case 4:
		u32 := unsafe.Slice((*uint32)(buf), size)
		var sb strings.Builder
		sb.Grow(int(size) * 3)
		for _, c := range u32 {
			if c > utf8.MaxRune {
				pyErrSetValueError("character not in range(0x110000)")
				return nil
			}
			sb.WriteRune(rune(c))
		}
		return val.ArenaToStub(val.NewStringVal(sb.String()))
	default:
		pyErrSetValueError("invalid kind parameter")
		return nil
	}
}

func PyUnicode_FromObject(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyUnicode_FromObject called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if v.IsAnyString() {
		return val.ArenaToStub(v)
	}
	pyErrSetTypeError("Can't convert object to str implicitly")
	return nil
}

func PyUnicode_GetLength(o unsafe.Pointer) int64 {
	if o == nil {
		pyErrSetTypeError("PyUnicode_GetLength called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	if !v.IsAnyString() {
		pyErrSetTypeError("PyUnicode_GetLength argument must be str")
		return -1
	}
	return int64(v.StringLen())
}

func PyUnicode_Join(sepPtr, seqPtr unsafe.Pointer) unsafe.Pointer {
	if sepPtr == nil || seqPtr == nil {
		pyErrSetTypeError("PyUnicode_Join called with NULL")
		return nil
	}
	sep := val.ArenaFromStub(sepPtr)
	if !sep.IsAnyString() {
		pyErrSetTypeError("PyUnicode_Join separator must be str")
		return nil
	}
	iterPtr := PyObject_GetIter(seqPtr)
	if iterPtr == nil {
		return nil
	}
	defer _Py_DecRef(iterPtr)
	var parts []string
	for {
		var itemPtr unsafe.Pointer
		st := PyIter_NextItem(iterPtr, unsafe.Pointer(&itemPtr))
		if st == 0 {
			break
		}
		if st < 0 {
			return nil
		}
		it := val.ArenaFromStub(itemPtr)
		if !it.IsAnyString() {
			_Py_DecRef(itemPtr)
			pyErrSetTypeError("sequence item: expected str instance")
			return nil
		}
		parts = append(parts, it.AsString())
		_Py_DecRef(itemPtr)
	}
	return val.ArenaToStub(val.NewStringVal(strings.Join(parts, sep.AsString())))
}

func PyUnicode_Substring(strPtr unsafe.Pointer, start, end int64) unsafe.Pointer {
	if strPtr == nil {
		pyErrSetTypeError("PyUnicode_Substring called with NULL")
		return nil
	}
	v := val.ArenaFromStub(strPtr)
	var s string
	switch {
	case v.IsAnyString():
		s = v.AsString()
	case v.IsInstance() && v.Type() != nil && val.IsSubclass(v.Type(), val.StrType) && len(v.AsInstance().Slots) > 0 && v.AsInstance().Slots[0].IsAnyString():
		s = v.AsInstance().Slots[0].AsString()
	default:
		pyErrSetTypeError("PyUnicode_Substring argument must be str")
		return nil
	}
	if start < 0 || end < 0 {
		pyErrSetValueError("string index out of range")
		return nil
	}
	runes := []rune(s)
	n := int64(len(runes))
	if start > n {
		start = n
	}
	if end > n {
		end = n
	}
	if end <= start {
		return val.ArenaToStub(val.NewStringVal(""))
	}
	return val.ArenaToStub(val.NewStringVal(string(runes[start:end])))
}

func PyUnicode_Concat(leftPtr, rightPtr unsafe.Pointer) unsafe.Pointer {
	if leftPtr == nil || rightPtr == nil {
		pyErrSetTypeError("PyUnicode_Concat called with NULL")
		return nil
	}
	l := val.ArenaFromStub(leftPtr)
	r := val.ArenaFromStub(rightPtr)
	if !l.IsAnyString() || !r.IsAnyString() {
		pyErrSetTypeError("can only concatenate str to str")
		return nil
	}
	return val.ArenaToStub(val.NewStringVal(l.AsString() + r.AsString()))
}

func PyUnicode_DecodeLatin1(sPtr unsafe.Pointer, length int64, _ unsafe.Pointer) unsafe.Pointer {
	if length < 0 {
		pyErrSetValueError("negative size")
		return nil
	}
	if sPtr == nil || length == 0 {
		return val.ArenaToStub(val.NewStringVal(""))
	}
	b := unsafe.Slice((*byte)(sPtr), length)
	var sb strings.Builder
	sb.Grow(int(length))
	for _, c := range b {
		sb.WriteRune(rune(c))
	}
	return val.ArenaToStub(val.NewStringVal(sb.String()))
}

func PyUnicode_DecodeUTF8(sPtr unsafe.Pointer, length int64, errorsPtr unsafe.Pointer) unsafe.Pointer {
	if length < 0 {
		pyErrSetValueError("negative size")
		return nil
	}
	if sPtr == nil || length == 0 {
		return val.ArenaToStub(val.NewStringVal(""))
	}
	b := GoBytes(sPtr, length)
	if utf8.Valid(b) {
		return val.ArenaToStub(val.NewStringVal(string(b)))
	}
	mode := "strict"
	if errorsPtr != nil {
		mode = GoString(errorsPtr)
	}
	switch mode {
	case "ignore":
		var sb strings.Builder
		for i := 0; i < len(b); {
			r, sz := utf8.DecodeRune(b[i:])
			if r != utf8.RuneError || sz > 1 {
				sb.WriteRune(r)
			}
			i += sz
		}
		return val.ArenaToStub(val.NewStringVal(sb.String()))
	case "replace":
		return val.ArenaToStub(val.NewStringVal(strings.ToValidUTF8(string(b), "\uFFFD")))
	case "surrogateescape":
		var sb strings.Builder
		sb.Grow(len(b))
		for i := 0; i < len(b); {
			r, sz := utf8.DecodeRune(b[i:])
			if r == utf8.RuneError && sz == 1 && b[i] >= 0x80 {
				sb.WriteRune(rune(0xDC00 + int(b[i])))
			} else {
				sb.WriteRune(r)
			}
			i += sz
		}
		return val.ArenaToStub(val.NewStringVal(sb.String()))
	default:
		pyErrSetString(val.UnicodeDecodeErrorType, "'utf-8' codec can't decode byte")
		return nil
	}
}

func PyUnicode_FromOrdinal(ordinal int32) unsafe.Pointer {
	if ordinal < 0 || ordinal > 0x10FFFF {
		pyErrSetValueError("chr() arg not in range(0x110000)")
		return nil
	}
	return val.ArenaToStub(val.NewStringVal(string(ordinal)))
}

func PyUnicode_FindChar(strPtr unsafe.Pointer, ch uint32, start, end int64, direction int32) int64 {
	if strPtr == nil {
		pyErrSetTypeError("PyUnicode_FindChar called with NULL")
		return -2
	}
	v := val.ArenaFromStub(strPtr)
	if !v.IsAnyString() {
		pyErrSetTypeError("PyUnicode_FindChar argument must be str")
		return -2
	}
	runes := []rune(v.AsString())
	n := int64(len(runes))
	if start < 0 {
		start += n
		if start < 0 {
			start = 0
		}
	}
	if end < 0 {
		end += n
		if end < 0 {
			end = 0
		}
	}
	if start > n {
		start = n
	}
	if end > n {
		end = n
	}
	target := rune(ch)
	if direction > 0 {
		for i := start; i < end; i++ {
			if runes[i] == target {
				return i
			}
		}
	} else {
		for i := end - 1; i >= start; i-- {
			if runes[i] == target {
				return i
			}
		}
	}
	return -1
}

func PyUnicode_CopyCharacters(toPtr unsafe.Pointer, toStart int64, fromPtr unsafe.Pointer, fromStart, howMany int64) int64 {
	if toPtr == nil || fromPtr == nil {
		pyErrSetTypeError("PyUnicode_CopyCharacters called with NULL")
		return -1
	}
	if howMany == 0 {
		return 0
	}
	if toStart < 0 || fromStart < 0 || howMany < 0 {
		pyErrSetValueError("negative index in PyUnicode_CopyCharacters")
		return -1
	}
	fv := val.ArenaFromStub(fromPtr)
	if !fv.IsAnyString() {
		pyErrSetTypeError("PyUnicode_CopyCharacters from must be str")
		return -1
	}
	fr := []rune(fv.AsString())
	if fromStart+howMany > int64(len(fr)) {
		howMany = int64(len(fr)) - fromStart
		if howMany < 0 {
			return 0
		}
	}
	state := *(*uint32)(unsafe.Add(toPtr, 0x20))
	kind := (state >> 2) & 7
	var data unsafe.Pointer
	switch {
	case state&(1<<5) == 0:
		data = *(*unsafe.Pointer)(unsafe.Add(toPtr, 0x38))
	case state&(1<<6) != 0:
		data = unsafe.Add(toPtr, 0x28)
	default:
		data = unsafe.Add(toPtr, 0x38)
	}
	if data == nil {
		return -1
	}
	switch kind {
	case 1:
		dst := unsafe.Slice((*byte)(data), int(toStart+howMany))
		for i := range howMany {
			r := fr[fromStart+i]
			if r > 0xFF {
				pyErrSetValueError("character exceeds destination kind")
				return -1
			}
			dst[toStart+i] = byte(r)
		}
	case 2:
		dst := unsafe.Slice((*uint16)(data), int(toStart+howMany))
		for i := range howMany {
			r := fr[fromStart+i]
			if r > 0xFFFF {
				pyErrSetValueError("character exceeds destination kind")
				return -1
			}
			dst[toStart+i] = uint16(r)
		}
	case 4:
		dst := unsafe.Slice((*uint32)(data), int(toStart+howMany))
		for i := range howMany {
			dst[toStart+i] = uint32(fr[fromStart+i])
		}
	default:
		return -1
	}
	return howMany
}

func PyBytes_Resize(pvPtr unsafe.Pointer, newSize int64) int32 {
	if pvPtr == nil {
		pyErrSetString(val.SystemErrorType, "_PyBytes_Resize called with NULL")
		return -1
	}
	old := *(*unsafe.Pointer)(pvPtr)
	if old == nil || newSize < 0 {
		if old != nil {
			_Py_DecRef(old)
			*(*unsafe.Pointer)(pvPtr) = nil
		}
		pyErrSetString(val.SystemErrorType, "bad argument to internal function _PyBytes_Resize")
		return -1
	}
	np, ok := val.ArenaResizeBytesStub(old, int(newSize))
	if !ok {
		_Py_DecRef(old)
		*(*unsafe.Pointer)(pvPtr) = nil
		pyErrSetString(val.SystemErrorType, "_PyBytes_Resize expects a bytes object")
		return -1
	}
	if np != old {
		*(*unsafe.Pointer)(pvPtr) = np
		_Py_DecRef(old)
	}
	return 0
}
