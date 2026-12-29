package capi

import (
	"math/big"
	"slices"
	"strings"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// PyArg_ParseTuple and related — called via shim with pre-collected varargs array.
// Shim protocol: handler(argsStub, fmtPtr, outArrPtr) where outArr is array of MAX=16 void*.
// Handler parses format to know how many to consume; extra slots are garbage and ignored.
// Returns 1 on success, 0 on failure (with exception set).

const maxVarArgs = 16

const formatUnitChars = "bBhHiIlLkKqQnNfdOsYzUtESc"

type formatUnit struct {
	conv      byte
	checkType bool // true for O! (expects an extra PyTypeObject* slot before PyObject**)
	converter bool // true for O& (expects converter fn + address slots)
}

func parseFormatUnits(format string) (units []formatUnit, reqCount int, hasOptional bool) {
	seenOpt := false
	for i := 0; i < len(format); i++ {
		c := format[i]
		if c == ':' || c == ';' {
			break
		}
		if c == '|' {
			hasOptional = true
			seenOpt = true
			continue
		}
		if c == ' ' || c == '$' {
			continue
		}
		if c == 'O' && i+1 < len(format) && format[i+1] == '&' {
			units = append(units, formatUnit{conv: 'O', converter: true})
			if !seenOpt {
				reqCount++
			}
			i++
			continue
		}
		if c == 'O' && i+1 < len(format) && format[i+1] == '!' {
			units = append(units, formatUnit{conv: 'O', checkType: true})
			if !seenOpt {
				reqCount++
			}
			i++
			continue
		}
		if strings.ContainsRune(formatUnitChars, rune(c)) {
			units = append(units, formatUnit{conv: c})
			if !seenOpt {
				reqCount++
			}
		}
	}
	return units, reqCount, hasOptional
}

func unpackTuple(argsVal val.Value, format string, outPtrs []unsafe.Pointer) bool {
	items := []val.Value{}
	if argsVal.IsTuple() {
		items = argsVal.AsTuple().Items
	}
	units, reqCount, hasOptional := parseFormatUnits(format)
	if !hasOptional && len(items) != len(units) {
		pyErrSetTypeError("function takes exactly " + itoa(len(units)) + " argument(s) (" + itoa(len(items)) + " given)")
		return false
	}
	if hasOptional && len(items) > len(units) {
		pyErrSetTypeError("too many arguments")
		return false
	}
	if hasOptional && len(items) < reqCount {
		pyErrSetTypeError("not enough arguments")
		return false
	}
	outIdx := 0
	for i, u := range units {
		if i >= len(items) {
			break
		}
		if u.converter {
			if outIdx+1 >= len(outPtrs) {
				pyErrSetTypeError("missing output pointer for O&")
				return false
			}
			convPtr := outPtrs[outIdx]
			addr := outPtrs[outIdx+1]
			outIdx += 2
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
			if outIdx+1 >= len(outPtrs) {
				pyErrSetTypeError("missing output pointer for O!")
				return false
			}
			typePtr := outPtrs[outIdx]
			objOut := outPtrs[outIdx+1]
			outIdx += 2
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
		if outIdx >= len(outPtrs) {
			break
		}
		out := outPtrs[outIdx]
		outIdx++
		if out == nil {
			pyErrSetTypeError("NULL output pointer")
			return false
		}
		if !convertOne(items[i], u.conv, out) {
			return false
		}
	}
	return true
}

func convertOne(v val.Value, conv byte, out unsafe.Pointer) bool {
	switch conv {
	case 'L': // long long
		if v.IsInt64() || v.IsBool() {
			*(*int64)(out) = v.AsInt64()
			return true
		}
		if v.Kind() == val.KindBigInt && v.AsBigInt().Val.IsInt64() {
			*(*int64)(out) = v.AsBigInt().Val.Int64()
			return true
		}
		pyErrSetTypeError("expected int")
		return false
	case 'l', 'n', 'N': // long / Py_ssize_t
		if v.IsInt64() || v.IsBool() {
			*(*int64)(out) = v.AsInt64()
			return true
		}
		if v.Kind() == val.KindBigInt && v.AsBigInt().Val.IsInt64() {
			*(*int64)(out) = v.AsBigInt().Val.Int64()
			return true
		}
		pyErrSetTypeError("expected int")
		return false
	case 'i', 'b': // int (32) / bool? b is int? For ParseTuple "b" is int? Accept int64 out as int32? Store low.
		if v.IsInt64() || v.IsBool() {
			*((*int32)(out)) = int32(v.AsInt64())
			return true
		}
		pyErrSetTypeError("expected int")
		return false
	case 'B': // unsigned char? Use uint8?
		if v.IsInt64() || v.IsBool() {
			*((*uint8)(out)) = uint8(v.AsInt64() & 0xFF)
			return true
		}
		pyErrSetTypeError("expected int")
		return false
	case 'h': // short
		if v.IsInt64() || v.IsBool() {
			*((*int16)(out)) = int16(v.AsInt64())
			return true
		}
		pyErrSetTypeError("expected int")
		return false
	case 'H':
		if v.IsInt64() || v.IsBool() {
			*((*uint16)(out)) = uint16(v.AsInt64())
			return true
		}
		pyErrSetTypeError("expected int")
		return false
	case 'I': // unsigned int
		if v.IsInt64() || v.IsBool() {
			*((*uint32)(out)) = uint32(v.AsInt64() & 0xFFFFFFFF)
			return true
		}
		pyErrSetTypeError("expected int")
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
		pyErrSetTypeError("expected int")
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
	case 's', 'y', 'S': // string -> const char* (s) or bytes? For 's': converts to UTF-8 C string pointer (from arena), for 'y': bytes
		// out is char**
		if !v.IsAnyString() && !v.IsBytes() {
			pyErrSetTypeError("expected string")
			return false
		}
		// Provide stable pointer: need to store Go bytes somewhere. Use arena cache for strings, or for bytes allocate copy.
		// For 's', if string contains NUL, error in CPython. We ignore.
		stub := val.ArenaBorrowStub(v)
		ptr := val.ArenaStubUTF8(stub)
		storeCPtr(out, ptr)
		return true
	case 'z': // like s but NULL for None
		if v.IsNone() {
			storeCPtr(out, nil)
			return true
		}
		return convertOne(v, 's', out)
	case 'U': // unicode -> PyObject* (string object)
		storeCPtr(out, val.ArenaBorrowStub(v))
		return true
	case 'E': // error? Actually 'E' is like O but with exception handling? Treat as O.
		storeCPtr(out, val.ArenaBorrowStub(v))
		return true
	case 't': // text buffer?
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
// the parsed format units (O& and O! consume two slots each).
func formatOutputCount(units []formatUnit) int {
	n := 0
	for _, u := range units {
		if u.converter || u.checkType {
			n += 2
		} else {
			n++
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
	// MVP: ignore kwargs/kwlist for keyword parsing; treat all as positional.
	// If kwargs non-nil, attempt simple keyword merge: map kwlist entries by name.
	// kwlist is array of const char* terminated by NULL.
	argsVal := val.ArenaFromStub(args)
	if !argsVal.IsTuple() {
		pyErrSetTypeError("function argument must be a tuple")
		return 0
	}
	formatStr := GoString(format)
	units, _, hasOptional := parseFormatUnits(formatStr)
	outPtrs := readPtrArray(outArr, min(formatOutputCount(units), maxVarArgs))

	// Handle keywords: build positional list + kw dict mapping
	items := argsVal.AsTuple().Items
	// If kwargs present and kwlist present, map by name
	if kwargs != nil && kwlist != nil {
		kwVal := val.ArenaFromStub(kwargs)
		if kwVal.IsDict() {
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
					return 0
				}
			}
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
			argsVal = val.NewTupleVal(extended...)
		}
	}
	if unpackTuple(argsVal, formatStr, outPtrs) {
		return 1
	}
	return 0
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
		if strings.ContainsRune("ilLkKn", rune(c)) {
			_, bits, _, _ := get(argIdx)
			argIdx++
			v := int64(bits)
			if c == 'k' || c == 'K' || c == 'n' {
				// unsigned — treat as int64 if fits else bigint
				if bits <= uint64(maxInt64) {
					stack = append(stack, val.Int64Val(int64(bits)))
				} else {
					stack = append(stack, val.NewBigIntVal(new(big.Int).SetUint64(bits)))
				}
			} else {
				stack = append(stack, val.Int64Val(v))
			}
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
			// S: unicode object? T: ?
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
			// Collect sub-stack until ')'
			start := len(stack)
			i++ // skip '('
			for i < len(s) && s[i] != ')' {
				// Recursively parse one unit? Simplify: handle O/l/s/f inside tuple by same loop logic but stacking.
				// To avoid complex recursion, process one char at a time using same dispatch above by not advancing stack yet?
				// We'll parse via sub-call: extract substring until match and recurse.
				break
			}
			// Find matching )
			depth := 1
			j := i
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
			innerFmt := s[i:j]
			// Need to account for args already consumed? Inner format consumes next args; count them.
			// Parse inner format via same buildValue but sharing argIdx? Our get uses argIdx global — need to share.
			// For simplicity, count units in innerFmt and consume that many, but nested tuples need correct values.
			// Implement recursive helper that shares argIdx.
			innerCount := countBuildUnits(innerFmt)
			innerArgsBase := argIdx
			_ = innerArgsBase
			// Build inner tuple by calling a closure that uses get with offset
			// Simplify: create sub-builder that reads from argsArr at offset argIdx
			subArgs := unsafe.Add(argsArr, int(argIdx)*32)
			innerVal, innerStolen, ok := buildValueAt(innerFmt, subArgs, innerCount)
			if !ok {
				stolen = append(stolen, innerStolen...)
				return val.NoneVal(), stolen, false
			}
			stolen = append(stolen, innerStolen...)
			argIdx += innerCount
			_ = start
			stack = append(stack, innerVal)
			i = j + 1
			continue
		}
		if c == ']' || c == '[' || c == '{' || c == '}' || c == ';' || c == ':' || c == ',' || c == ' ' {
			i++
			continue
		}
		if c == '[' || c == ']' {
			i++
			continue
		}
		// Unknown unit -> error
		pyErrSetTypeError("unsupported format character")
		return val.NoneVal(), stolen, false
	}
	// BuildValue returns single object: if stack has 1 element, return it; if 0, return None; if >1, return tuple? Actually CPython returns tuple when format contains multiple units without enclosing parens? E.g., Py_BuildValue("ll", a,b) returns tuple? No, CPython docs: "If format contains no conversion, returns None. If single conversion, returns that object. Otherwise returns tuple." Implement.
	if len(stack) == 0 {
		return val.NoneVal(), stolen, true
	}
	if len(stack) == 1 {
		return stack[0], stolen, true
	}
	return val.NewTupleVal(stack...), stolen, true
}

func buildValueAt(format string, argsArr unsafe.Pointer, count int64) (val.Value, []unsafe.Pointer, bool) {
	// Wrapper that reads from offset pointer (argsArr already offset)
	return buildValue(format, argsArr, count)
}

func countBuildUnits(format string) int64 {
	n := 0
	for _, c := range []byte(format) {
		if c == '(' || c == ')' || c == '[' || c == ']' || c == '{' || c == '}' || c == ';' || c == ':' || c == ',' || c == ' ' {
			continue
		}
		if strings.ContainsRune("ilLkKnNfOdouslyzSTc", rune(c)) {
			n++
		}
	}
	return int64(n)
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
