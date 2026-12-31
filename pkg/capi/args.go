package capi

import (
	"math/big"
	"slices"
	"strings"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// PyArg_ParseTuple and related — called via shim with pre-collected varargs array.
// Shim protocol: handler(argsStub, fmtPtr, outArrPtr) where outArr is array of MAX=32 void*.
// Handler parses format to know how many to consume; extra slots are garbage and ignored.
// Returns 1 on success, 0 on failure (with exception set).

const maxVarArgs = 32

const formatUnitChars = "bBhHiIlLkKqQnNfdpOsYyzUtESc"

type formatUnit struct {
	conv      byte
	checkType bool // true for O! (expects an extra PyTypeObject* slot before PyObject**)
	converter bool // true for O& (expects converter fn + address slots)
	hasHash   bool // true for s#/y#/z# (extra Py_ssize_t* length output)
	hasStar   bool // true for s*/y*/z* (Py_buffer* output)
	group     *formatSpec
}

type formatSpec struct {
	units       []formatUnit
	reqCount    int
	hasOptional bool
}

func parseFormatSpec(format string, pos *int, stopAtParen bool) formatSpec {
	spec := formatSpec{}
	seenOpt := false
	for *pos < len(format) {
		c := format[*pos]
		if c == ':' || c == ';' {
			*pos = len(format)
			break
		}
		if c == ')' {
			(*pos)++
			if stopAtParen {
				break
			}
			continue
		}
		if c == '|' {
			spec.hasOptional = true
			seenOpt = true
			(*pos)++
			continue
		}
		if c == ' ' || c == '$' {
			(*pos)++
			continue
		}
		if c == '(' {
			(*pos)++
			sub := parseFormatSpec(format, pos, true)
			spec.units = append(spec.units, formatUnit{group: &sub})
			if !seenOpt {
				spec.reqCount++
			}
			continue
		}
		if c == 'O' && *pos+1 < len(format) && format[*pos+1] == '&' {
			spec.units = append(spec.units, formatUnit{conv: 'O', converter: true})
			if !seenOpt {
				spec.reqCount++
			}
			*pos += 2
			continue
		}
		if c == 'O' && *pos+1 < len(format) && format[*pos+1] == '!' {
			spec.units = append(spec.units, formatUnit{conv: 'O', checkType: true})
			if !seenOpt {
				spec.reqCount++
			}
			*pos += 2
			continue
		}
		if strings.ContainsRune(formatUnitChars, rune(c)) {
			u := formatUnit{conv: c}
			if *pos+1 < len(format) {
				switch format[*pos+1] {
				case '#':
					u.hasHash = true
					(*pos)++
				case '*':
					u.hasStar = true
					(*pos)++
				}
			}
			spec.units = append(spec.units, u)
			if !seenOpt {
				spec.reqCount++
			}
			(*pos)++
			continue
		}
		(*pos)++
	}
	return spec
}

func parseFormatUnits(format string) (units []formatUnit, reqCount int, hasOptional bool) {
	pos := 0
	spec := parseFormatSpec(format, &pos, false)
	return spec.units, spec.reqCount, spec.hasOptional
}

func unpackTuple(argsVal val.Value, format string, outPtrs []unsafe.Pointer) bool {
	pos := 0
	spec := parseFormatSpec(format, &pos, false)
	outIdx := 0
	return unpackSpec(argsVal, spec, outPtrs, &outIdx)
}

func unpackSpec(argsVal val.Value, spec formatSpec, outPtrs []unsafe.Pointer, outIdx *int) bool {
	items := []val.Value{}
	if argsVal.IsTuple() {
		items = argsVal.AsTuple().Items
	} else if argsVal.IsList() {
		items = argsVal.AsList().Items
	}
	if !spec.hasOptional && len(items) != len(spec.units) {
		pyErrSetTypeError("function takes exactly " + itoa(len(spec.units)) + " argument(s) (" + itoa(len(items)) + " given)")
		return false
	}
	if spec.hasOptional && len(items) > len(spec.units) {
		pyErrSetTypeError("too many arguments")
		return false
	}
	if spec.hasOptional && len(items) < spec.reqCount {
		pyErrSetTypeError("not enough arguments")
		return false
	}
	for i, u := range spec.units {
		if i >= len(items) {
			break
		}
		if u.group != nil {
			var groupVal val.Value
			switch {
			case items[i].IsTuple():
				groupVal = items[i]
			case items[i].IsList():
				groupVal = val.NewTupleVal(items[i].AsList().Items...)
			default:
				pyErrSetTypeError("argument must be tuple")
				return false
			}
			if !unpackSpec(groupVal, *u.group, outPtrs, outIdx) {
				return false
			}
			continue
		}
		if u.converter {
			if *outIdx+1 >= len(outPtrs) {
				pyErrSetTypeError("missing output pointer for O&")
				return false
			}
			convPtr := outPtrs[*outIdx]
			addr := outPtrs[*outIdx+1]
			*outIdx += 2
			if convPtr == nil || addr == nil {
				pyErrSetTypeError("NULL output pointer for O&")
				return false
			}
			objStub := val.ArenaToStub(items[i])
			rc := cCallPtr2I32(convPtr, objStub, addr)
			_Py_DecRef(objStub)
			if rc == 0 {
				return false
			}
			continue
		}
		if u.checkType {
			if *outIdx+1 >= len(outPtrs) {
				pyErrSetTypeError("missing output pointer for O!")
				return false
			}
			typePtr := outPtrs[*outIdx]
			objOut := outPtrs[*outIdx+1]
			*outIdx += 2
			if typePtr == nil || objOut == nil {
				pyErrSetTypeError("NULL output pointer for O!")
				return false
			}
			expected := val.ArenaTypeFromShadow(typePtr)
			if expected == nil {
				if tv := val.ArenaFromStub(typePtr); tv.IsType() {
					expected = tv.AsType()
				}
			}
			if expected != nil && !val.IsInstance(items[i], expected) {
				pyErrSetTypeError("argument must be " + expected.Name + ", not " + items[i].Type().Name)
				return false
			}
			storeCPtr(objOut, val.ArenaBorrowStub(items[i]))
			continue
		}
		if *outIdx >= len(outPtrs) {
			break
		}
		out := outPtrs[*outIdx]
		(*outIdx)++
		if out == nil {
			pyErrSetTypeError("NULL output pointer")
			return false
		}
		if u.hasStar {
			if !convertBuffer(items[i], u.conv, out) {
				return false
			}
			continue
		}
		if u.hasHash {
			if *outIdx >= len(outPtrs) {
				pyErrSetTypeError("missing length output pointer")
				return false
			}
			lenOut := outPtrs[*outIdx]
			(*outIdx)++
			if lenOut == nil {
				pyErrSetTypeError("NULL length output pointer")
				return false
			}
			if !convertHash(items[i], u.conv, out, lenOut) {
				return false
			}
			continue
		}
		if !convertOne(items[i], u.conv, out) {
			return false
		}
	}
	return true
}

func asInt64(v val.Value) (int64, bool) {
	if v.IsInt64() || v.IsBool() {
		return v.AsInt64(), true
	}
	if v.Kind() == val.KindBigInt && v.AsBigInt().Val.IsInt64() {
		return v.AsBigInt().Val.Int64(), true
	}
	// Accept int subclasses (e.g. IntEnum) that carry their integer payload
	// in _value_, matching CPython's PyLong_AsLong behavior.
	if v.IsInstance() {
		if t := v.Type(); t != nil && val.IsSubclass(t, val.IntType) {
			if inst := v.AsInstance(); inst != nil {
				if vv, ok := inst.GetAttr(val.InternString("_value_")); ok {
					if vv.IsInt64() || vv.IsBool() {
						return vv.AsInt64(), true
					}
					if vv.Kind() == val.KindBigInt && vv.AsBigInt().Val.IsInt64() {
						return vv.AsBigInt().Val.Int64(), true
					}
				}
			}
		}
	}
	// Accept objects implementing __index__ (including IntEnum / IntFlag).
	inStub := val.ArenaToStub(v)
	idx := PyNumber_Index(inStub)
	_Py_DecRef(inStub)
	if idx == nil {
		return 0, false
	}
	defer _Py_DecRef(idx)
	iv := val.ArenaFromStub(idx)
	if iv.IsInt64() || iv.IsBool() {
		return iv.AsInt64(), true
	}
	if iv.Kind() == val.KindBigInt && iv.AsBigInt().Val.IsInt64() {
		return iv.AsBigInt().Val.Int64(), true
	}
	return 0, false
}

func convertHash(v val.Value, conv byte, out, lenOut unsafe.Pointer) bool {
	if conv == 'z' && v.IsNone() {
		storeCPtr(out, nil)
		*(*int64)(lenOut) = 0
		return true
	}
	switch conv {
	case 'y':
		if !v.IsBytes() {
			pyErrSetTypeError("a bytes-like object is required")
			return false
		}
		stub := val.ArenaBorrowStub(v)
		storeCPtr(out, val.ArenaStubUTF8(stub))
		*(*int64)(lenOut) = int64(len(v.AsBytes().Data))
		return true
	case 's', 'z':
		if v.IsAnyString() {
			stub := val.ArenaBorrowStub(v)
			storeCPtr(out, val.ArenaStubUTF8(stub))
			*(*int64)(lenOut) = int64(len(v.AsString()))
			return true
		}
		if v.IsBytes() {
			stub := val.ArenaBorrowStub(v)
			storeCPtr(out, val.ArenaStubUTF8(stub))
			*(*int64)(lenOut) = int64(len(v.AsBytes().Data))
			return true
		}
		pyErrSetTypeError("expected string or bytes")
		return false
	default:
		pyErrSetTypeError("unsupported format unit")
		return false
	}
}

// convertBuffer fills a caller-provided Py_buffer* (80 bytes on 64-bit) for
// s*/y*/z*. The view owns an arena reference until the caller invokes
// PyBuffer_Release, matching CPython's buffer protocol ownership.
func convertBuffer(v val.Value, conv byte, out unsafe.Pointer) bool {
	if conv == 'z' && v.IsNone() {
		for i := 0; i < 80; i += 8 {
			*(*uint64)(unsafe.Add(out, i)) = 0
		}
		return true
	}
	var objStub unsafe.Pointer
	switch conv {
	case 'y':
		if !v.IsBytes() && !v.IsByteArray() && !v.IsMemoryView() {
			pyErrSetTypeError("a bytes-like object is required")
			return false
		}
		objStub = val.ArenaToStub(v)
	case 's', 'z':
		switch {
		case v.IsAnyString():
			// s*/z* encode str to UTF-8 into a temporary bytes object owned
			// by the Py_buffer until PyBuffer_Release.
			bv := val.NewBytesVal([]byte(v.AsString()))
			objStub = val.ArenaToStub(bv)
		case v.IsBytes() || v.IsByteArray() || v.IsMemoryView():
			objStub = val.ArenaToStub(v)
		default:
			pyErrSetTypeError("expected string or bytes-like object")
			return false
		}
	default:
		pyErrSetTypeError("unsupported buffer format unit")
		return false
	}
	// PyObject_GetBuffer acquires its own owned reference to the buffer owner
	// (released by PyBuffer_Release); drop the temporary reference we took to
	// hand the object across the C boundary so the net count is zero.
	rc := PyObject_GetBuffer(objStub, out, 0)
	_Py_DecRef(objStub)
	return rc == 0
}

func convertOne(v val.Value, conv byte, out unsafe.Pointer) bool {
	switch conv {
	case 'L': // long long
		if n, ok := asInt64(v); ok {
			*(*int64)(out) = n
			return true
		}
		if !HasError() {
			pyErrSetTypeError("expected int")
		}
		return false
	case 'l', 'n', 'N': // long / Py_ssize_t
		if n, ok := asInt64(v); ok {
			*(*int64)(out) = n
			return true
		}
		if !HasError() {
			pyErrSetTypeError("expected int")
		}
		return false
	case 'i': // int (32)
		if n, ok := asInt64(v); ok {
			*(*int32)(out) = int32(n)
			return true
		}
		if !HasError() {
			pyErrSetTypeError("expected int")
		}
		return false
	case 'b': // unsigned char
		if n, ok := asInt64(v); ok {
			*(*uint8)(out) = uint8(n)
			return true
		}
		if !HasError() {
			pyErrSetTypeError("expected int")
		}
		return false
	case 'p': // bool predicate -> int
		stub := val.ArenaToStub(v)
		rc := PyObject_IsTrue(stub)
		_Py_DecRef(stub)
		if rc < 0 {
			return false
		}
		*(*int32)(out) = rc
		return true
	case 'B': // unsigned char
		if n, ok := asInt64(v); ok {
			*(*uint8)(out) = uint8(n & 0xFF)
			return true
		}
		if !HasError() {
			pyErrSetTypeError("expected int")
		}
		return false
	case 'h': // short
		if n, ok := asInt64(v); ok {
			*(*int16)(out) = int16(n)
			return true
		}
		if !HasError() {
			pyErrSetTypeError("expected int")
		}
		return false
	case 'H':
		if n, ok := asInt64(v); ok {
			*(*uint16)(out) = uint16(n)
			return true
		}
		if !HasError() {
			pyErrSetTypeError("expected int")
		}
		return false
	case 'I': // unsigned int
		if n, ok := asInt64(v); ok {
			*(*uint32)(out) = uint32(n & 0xFFFFFFFF)
			return true
		}
		if !HasError() {
			pyErrSetTypeError("expected int")
		}
		return false
	case 'K': // unsigned long long
		if v.IsInt64() || v.IsBool() {
			*(*uint64)(out) = uint64(v.AsInt64())
			return true
		}
		if v.Kind() == val.KindBigInt {
			*(*uint64)(out) = v.AsBigInt().Val.Uint64()
			return true
		}
		if n, ok := asInt64(v); ok {
			*(*uint64)(out) = uint64(n)
			return true
		}
		if !HasError() {
			pyErrSetTypeError("expected int")
		}
		return false
	case 'k': // unsigned long
		return convertOne(v, 'K', out)
	case 'Q': // unsigned long long variant
		return convertOne(v, 'K', out)
	case 'q': // signed long long
		return convertOne(v, 'L', out)
	case 'f', 'd': // float / double (d is double, f is float) — go handlers store float64
		// Out is double* for 'd', float* for 'f'
		if v.IsFloat64() {
			if conv == 'f' {
				*((*float32)(out)) = float32(v.AsFloat64())
			} else {
				*((*float64)(out)) = v.AsFloat64()
			}
			return true
		}
		if v.IsInt64() || v.IsBool() {
			f := float64(v.AsInt64())
			if conv == 'f' {
				*((*float32)(out)) = float32(f)
			} else {
				*((*float64)(out)) = f
			}
			return true
		}
		pyErrSetTypeError("expected float")
		return false
	case 'O': // PyObject*
		storeCPtr(out, val.ArenaBorrowStub(v))
		return true
	case 's', 'z': // string -> const char*
		if conv == 'z' && v.IsNone() {
			storeCPtr(out, nil)
			return true
		}
		if !v.IsAnyString() && !v.IsBytes() {
			pyErrSetTypeError("expected string")
			return false
		}
		stub := val.ArenaBorrowStub(v)
		storeCPtr(out, val.ArenaStubUTF8(stub))
		return true
	case 'y': // read-only bytes -> const char*
		if !v.IsBytes() {
			pyErrSetTypeError("a bytes-like object is required")
			return false
		}
		stub := val.ArenaBorrowStub(v)
		storeCPtr(out, val.ArenaStubUTF8(stub))
		return true
	case 'S': // bytes object -> borrowed PyObject*
		if !v.IsBytes() {
			pyErrSetTypeError("argument must be bytes")
			return false
		}
		storeCPtr(out, val.ArenaBorrowStub(v))
		return true
	case 'U': // unicode object -> borrowed PyObject*
		if !v.IsAnyString() {
			pyErrSetTypeError("argument must be str")
			return false
		}
		storeCPtr(out, val.ArenaBorrowStub(v))
		return true
	case 'E': // like O with exception handling; treat as O
		storeCPtr(out, val.ArenaBorrowStub(v))
		return true
	case 't': // text buffer
		return convertOne(v, 's', out)
	case 'c': // char (int)
		if v.IsInt64() || v.IsBool() {
			*((*int32)(out)) = int32(v.AsInt64())
			return true
		}
		if v.IsAnyString() && len(v.AsString()) == 1 {
			*((*int32)(out)) = int32(v.AsString()[0])
			return true
		}
		pyErrSetTypeError("expected char/int")
		return false
	default:
		pyErrSetTypeError("unsupported format unit")
		return false
	}
}

// C pointer array reader that avoids unsafe.Slice on C memory (checkptr safe).
func readPtrArray(base unsafe.Pointer, n int) []unsafe.Pointer {
	out := make([]unsafe.Pointer, n)
	for i := range n {
		out[i] = *(*unsafe.Pointer)(unsafe.Add(base, i*8))
	}
	return out
}

// readPtrArrayUntilNil reads a NULL-terminated C pointer array without
// touching slots past the terminator (which may hold unrelated stack data).
func readPtrArrayUntilNil(base unsafe.Pointer, max int) []unsafe.Pointer {
	out := make([]unsafe.Pointer, 0, max)
	for i := range max {
		p := *(*unsafe.Pointer)(unsafe.Add(base, i*8))
		if p == nil {
			break
		}
		out = append(out, p)
	}
	return out
}

// formatOutputCount returns the number of output-pointer varargs consumed by
// the parsed format units (O& and O! consume two slots each; s#/y#/z# consume
// an extra length-pointer slot).
func formatOutputCount(units []formatUnit) int {
	n := 0
	for _, u := range units {
		if u.group != nil {
			n += formatOutputCount(u.group.units)
			continue
		}
		if u.converter || u.checkType {
			n += 2
		} else {
			n++
			if u.hasHash {
				n++
			}
		}
	}
	return n
}

func PyArg_ParseTuple(args unsafe.Pointer, format unsafe.Pointer, outArr unsafe.Pointer) int32 {
	if args == nil || format == nil || outArr == nil {
		pyErrSetTypeError("PyArg_ParseTuple called with NULL")
		return 0
	}
	argsVal := val.ArenaFromStub(args)
	if !argsVal.IsTuple() {
		pyErrSetTypeError("function argument must be a tuple")
		return 0
	}
	formatStr := GoString(format)
	units, _, _ := parseFormatUnits(formatStr)
	outPtrs := readPtrArray(outArr, min(formatOutputCount(units), maxVarArgs))
	if unpackTuple(argsVal, formatStr, outPtrs) {
		return 1
	}
	return 0
}

func PyArg_ParseTupleAndKeywords(args unsafe.Pointer, kwargs unsafe.Pointer, format unsafe.Pointer, kwlist unsafe.Pointer, outArr unsafe.Pointer) int32 {
	if args == nil || format == nil || outArr == nil {
		pyErrSetTypeError("PyArg_ParseTupleAndKeywords called with NULL")
		return 0
	}
	argsVal := val.ArenaFromStub(args)
	if !argsVal.IsTuple() {
		pyErrSetTypeError("function argument must be a tuple")
		return 0
	}
	formatStr := GoString(format)
	units, _, hasOptional := parseFormatUnits(formatStr)
	outPtrs := readPtrArray(outArr, min(formatOutputCount(units), maxVarArgs))
	if kwargs != nil && kwlist != nil {
		var ok bool
		argsVal, ok = mergeKeywordArgs(argsVal, kwargs, kwlist, units, hasOptional)
		if !ok {
			return 0
		}
	}
	if unpackTuple(argsVal, formatStr, outPtrs) {
		return 1
	}
	return 0
}

// mergeKeywordArgs keeps the rare keyword path out of the positional fast
// path's stack frame.
//
//go:noinline
func mergeKeywordArgs(argsVal val.Value, kwargs unsafe.Pointer, kwlist unsafe.Pointer, units []formatUnit, hasOptional bool) (val.Value, bool) {
	kwVal := val.ArenaFromStub(kwargs)
	if !kwVal.IsDict() {
		return argsVal, true
	}
	// kwlist: array of char* until NULL
	var names []string
	for _, p := range readPtrArrayUntilNil(kwlist, maxVarArgs) {
		names = append(names, GoString(p))
	}
	dmap := make(map[string]val.Value)
	for _, it := range kwVal.AsDict().Items() {
		if it.Key.IsAnyString() {
			dmap[it.Key.AsString()] = it.Value
		}
	}
	// Check unknown kwargs
	for k := range dmap {
		if !slices.Contains(names, k) {
			pyErrSetTypeError("got an unexpected keyword argument '" + k + "'")
			return argsVal, false
		}
	}
	items := argsVal.AsTuple().Items
	extended := make([]val.Value, 0, len(units))
	extended = append(extended, items...)
	for idx := len(items); idx < len(units); idx++ {
		kwName := ""
		if idx < len(names) {
			kwName = names[idx]
		}
		if v, ok := dmap[kwName]; ok {
			extended = append(extended, v)
		} else if !hasOptional {
			extended = append(extended, val.NoneVal())
		} else {
			break
		}
	}
	return val.NewTupleVal(extended...), true
}

// PyArg_UnpackTuple implements the CPython signature
//
//	int PyArg_UnpackTuple(PyObject *args, const char *name,
//	                      Py_ssize_t min, Py_ssize_t max, ...)
//
// where the varargs are PyObject** out-parameters. It validates the tuple length
// against [min, max] and stores a borrowed reference for each item.
func PyArg_UnpackTuple(args unsafe.Pointer, name unsafe.Pointer, min int64, max int64, outArr unsafe.Pointer) int32 {
	if args == nil || outArr == nil {
		pyErrSetTypeError("PyArg_UnpackTuple called with NULL")
		return 0
	}
	argsVal := val.ArenaFromStub(args)
	if !argsVal.IsTuple() {
		pyErrSetTypeError("argument list must be a tuple")
		return 0
	}
	items := argsVal.AsTuple().Items
	n := int64(len(items))
	if n < min || n > max {
		nm := ""
		if name != nil {
			nm = GoString(name)
		}
		switch {
		case min == max:
			pyErrSetTypeError(nm + " expected " + itoa(int(min)) + ", got " + itoa(int(n)))
		case n < min:
			pyErrSetTypeError(nm + " expected at least " + itoa(int(min)) + ", got " + itoa(int(n)))
		default:
			pyErrSetTypeError(nm + " expected at most " + itoa(int(max)) + ", got " + itoa(int(n)))
		}
		return 0
	}
	for i := int64(0); i < n && i < maxVarArgs; i++ {
		out := *(*unsafe.Pointer)(unsafe.Add(outArr, int(i)*8))
		if out == nil {
			continue
		}
		storeCPtr(out, val.ArenaBorrowStub(items[i]))
	}
	return 1
}

// Py_BuildValue via shim: handler(formatPtr, argsArrPtr, count) computes result.
// Shim collects typed args into struct array: each elem is { int tag; uint64 bits; unsafe.Pointer ptr; double f; }
// But Go handler signature we request from shim is (format unsafe.Pointer, argsArr unsafe.Pointer, count int64) unsafe.Pointer.
func Py_BuildValue(format unsafe.Pointer, argsArr unsafe.Pointer, count int64) unsafe.Pointer {
	if format == nil {
		pyErrSetTypeError("Py_BuildValue called with NULL format")
		return nil
	}
	formatStr := GoString(format)
	result, stolen, ok := buildValue(formatStr, argsArr, count)
	if !ok {
		for _, s := range stolen {
			_Py_DecRef(s)
		}
		return nil
	}
	stub := val.ArenaToStub(result)
	// 'N' steals the caller's reference. The returned stub now owns it, so
	// release the stolen input references after materializing the result.
	for _, s := range stolen {
		_Py_DecRef(s)
	}
	return stub
}

func buildValue(format string, argsArr unsafe.Pointer, count int64) (val.Value, []unsafe.Pointer, bool) {
	return buildValueInternal(format, argsArr, count, false)
}

func buildValueInternal(format string, argsArr unsafe.Pointer, count int64, forceTuple bool) (val.Value, []unsafe.Pointer, bool) {
	// argsArr is array of buildArg (32 bytes each: tag int32, padding, bits uint64, ptr, double overlap?) Define layout in shim.
	// Layout: struct BuildArg { int tag; int _pad; uint64 bits; const void* ptr; double d; } but expand to 32B: tag(4)+pad(4)+bits(8)+ptr(8)+d(8)
	// Shim fills accordingly. Go reads tag/bits/ptr.
	type buildArg struct {
		Tag  int32
		_    int32
		Bits uint64
		Ptr  unsafe.Pointer
		D    float64
	}
	_ = buildArg{}
	get := func(i int64) (tag int32, bits uint64, ptr unsafe.Pointer, d float64) {
		if argsArr == nil || i >= count {
			return 0, 0, nil, 0
		}
		base := unsafe.Add(argsArr, int(i)*32) // 32 bytes per arg as per shim
		tag = *(*int32)(base)
		bits = *(*uint64)(unsafe.Add(base, 8))
		ptr = *(*unsafe.Pointer)(unsafe.Add(base, 16))
		d = *(*float64)(unsafe.Add(base, 24))
		return
	}
	// Parse format char by char, consuming args.
	var stack []val.Value
	var stolen []unsafe.Pointer
	argIdx := int64(0)
	s := format
	i := 0
	for i < len(s) {
		c := s[i]
		if c == '%' && i+1 < len(s) && s[i+1] == '%' {
			// not valid for BuildValue; treat as error
			pyErrSetTypeError("invalid format")
			return val.NoneVal(), stolen, false
		}
		if strings.ContainsRune("bBhHiIlLkKn", rune(c)) {
			_, bits, _, _ := get(argIdx)
			argIdx++
			switch c {
			case 'I', 'H', 'k', 'K':
				// unsigned — treat as int64 if fits else bigint
				if bits <= uint64(maxInt64) {
					stack = append(stack, val.Int64Val(int64(bits)))
				} else {
					stack = append(stack, val.NewBigIntVal(new(big.Int).SetUint64(bits)))
				}
			default:
				stack = append(stack, val.Int64Val(int64(bits)))
			}
			i++
			continue
		}
		if c == 'p' {
			_, bits, _, _ := get(argIdx)
			argIdx++
			stack = append(stack, val.BoolVal(bits != 0))
			i++
			continue
		}
		if c == 'c' {
			_, bits, _, _ := get(argIdx)
			argIdx++
			stack = append(stack, val.NewStringVal(string(rune(byte(bits)))))
			i++
			continue
		}
		if c == 'f' || c == 'd' {
			_, _, _, d := get(argIdx)
			argIdx++
			stack = append(stack, val.Float64Val(d))
			i++
			continue
		}
		if c == 'O' {
			_, _, ptr, _ := get(argIdx)
			argIdx++
			if ptr == nil {
				stack = append(stack, val.NoneVal())
			} else {
				stack = append(stack, val.ArenaFromStub(ptr))
			}
			i++
			continue
		}
		if c == 's' || c == 'z' || c == 'y' || c == 'Y' {
			_, _, ptr, _ := get(argIdx)
			if i+1 < len(s) && s[i+1] == '#' {
				_, bitsLen, _, _ := get(argIdx + 1)
				argIdx += 2
				n := int64(bitsLen)
				switch {
				case ptr == nil:
					if c == 'z' {
						stack = append(stack, val.NoneVal())
					} else {
						pyErrSetTypeError("NULL string")
						return val.NoneVal(), stolen, false
					}
				case c == 'y' || c == 'Y':
					stack = append(stack, val.NewBytesVal(GoBytes(ptr, n)))
				default:
					stack = append(stack, val.NewStringVal(string(GoBytes(ptr, n))))
				}
				i += 2
				continue
			}
			argIdx++
			if ptr == nil {
				if c == 'z' {
					stack = append(stack, val.NoneVal())
				} else {
					pyErrSetTypeError("NULL string")
					return val.NoneVal(), stolen, false
				}
			} else {
				str := GoString(ptr)
				stack = append(stack, val.NewStringVal(str))
			}
			i++
			continue
		}
		if c == 'S' || c == 'T' {
			// S: bytes object? T: ?
			_, _, ptr, _ := get(argIdx)
			argIdx++
			if ptr != nil {
				stack = append(stack, val.ArenaFromStub(ptr))
			} else {
				stack = append(stack, val.NoneVal())
			}
			i++
			continue
		}
		if c == 'N' {
			// 'N' is a PyObject* whose reference is stolen by Py_BuildValue.
			// Record the input stub so Py_BuildValue can release the stolen
			// reference after materializing the result.
			_, _, ptr, _ := get(argIdx)
			argIdx++
			if ptr != nil {
				stack = append(stack, val.ArenaFromStub(ptr))
				stolen = append(stolen, ptr)
			} else {
				stack = append(stack, val.NoneVal())
			}
			i++
			continue
		}
		if c == '(' {
			// Tuple until ')'
			// Find matching )
			depth := 1
			j := i + 1
			for j < len(s) && depth > 0 {
				if s[j] == '(' {
					depth++
				} else if s[j] == ')' {
					depth--
					if depth == 0 {
						break
					}
				}
				j++
			}
			if depth != 0 {
				pyErrSetTypeError("unmatched '(' in format")
				return val.NoneVal(), stolen, false
			}
			innerFmt := s[i+1 : j]
			innerCount := countBuildUnits(innerFmt)
			subArgs := unsafe.Add(argsArr, int(argIdx)*32)
			innerVal, innerStolen, ok := buildValueAt(innerFmt, subArgs, innerCount)
			if !ok {
				stolen = append(stolen, innerStolen...)
				return val.NoneVal(), stolen, false
			}
			stolen = append(stolen, innerStolen...)
			argIdx += innerCount
			stack = append(stack, innerVal)
			i = j + 1
			continue
		}
		if c == ']' || c == '[' || c == '{' || c == '}' || c == ';' || c == ':' || c == ',' || c == ' ' {
			i++
			continue
		}
		// Unknown unit -> error
		pyErrSetTypeError("unsupported format character")
		return val.NoneVal(), stolen, false
	}
	// BuildValue returns single object: if stack has 1 element, return it; if 0, return None; if >1, return tuple? Actually CPython returns tuple when format contains multiple units without enclosing parens? E.g., Py_BuildValue("ll", a,b) returns tuple? No, CPython docs: "If format contains no conversion, returns None. If single conversion, returns that object. Otherwise returns tuple." Implement.
	if forceTuple {
		if len(stack) == 0 {
			return val.EmptyTupleVal(), stolen, true
		}
		return val.NewTupleVal(stack...), stolen, true
	}
	if len(stack) == 0 {
		return val.NoneVal(), stolen, true
	}
	if len(stack) == 1 {
		return stack[0], stolen, true
	}
	return val.NewTupleVal(stack...), stolen, true
}

func buildValueAt(format string, argsArr unsafe.Pointer, count int64) (val.Value, []unsafe.Pointer, bool) {
	// Parenthesized group: always return a tuple (even for 0 or 1 items).
	return buildValueInternal(format, argsArr, count, true)
}

func countBuildUnits(format string) int64 {
	n := int64(0)
	for i := 0; i < len(format); i++ {
		c := format[i]
		if c == '(' || c == ')' || c == '[' || c == ']' || c == '{' || c == '}' || c == ';' || c == ':' || c == ',' || c == ' ' {
			continue
		}
		if !strings.ContainsRune("bBhHiIlLkKqQnNfdpOsYyzUtESc", rune(c)) {
			continue
		}
		n++
		if i+1 < len(format) && format[i+1] == '#' {
			// s#/y#/z# consume a pointer plus a Py_ssize_t length.
			n++
			i++
		} else if i+1 < len(format) && format[i+1] == '*' {
			i++
		}
	}
	return n
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	b := []byte{}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

const maxInt64 = int64(^uint64(0) >> 1)
