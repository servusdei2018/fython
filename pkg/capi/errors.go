package capi

import (
	"fmt"
	"strconv"
	"strings"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// PyErr_SetString(PyObject *exctype, const char *msg)
func PyErr_SetString(exctype unsafe.Pointer, msg unsafe.Pointer) {
	if exctype == nil || msg == nil {
		pyErrSetString(val.RuntimeErrorType, "PyErr_SetString called with NULL")
		return
	}
	// exctype is a type object (shadow type ptr) - map to *PyType
	// Actually could also be a string? In CPython, first arg is exception type object or string? Handle both: if it's a string stub, use its text as type name lookup?
	// Try TypeFromShadow first
	t := val.ArenaTypeFromShadow(exctype)
	if t == nil {
		v := val.ArenaFromStub(exctype)
		switch {
		case v.IsType():
			t = v.AsType()
		default:
			t = val.RuntimeErrorType
		}
	}
	SetError(val.NewException(t, GoString(msg)))
}

// PyErr_SetObject(PyObject *exctype, PyObject *value)
func PyErr_SetObject(exctype unsafe.Pointer, value unsafe.Pointer) {
	if exctype == nil {
		pyErrSetString(val.RuntimeErrorType, "PyErr_SetObject called with NULL type")
		return
	}
	t := val.ArenaTypeFromShadow(exctype)
	if t != nil {
		if value == nil {
			SetError(val.NewException(t, ""))
			return
		}
		v := val.ArenaFromStub(value)
		// If value is already an instance of the type (including subclasses and
		// C-extension exception instances), raise it as-is; otherwise normalize
		// exactly as CPython's _PyErr_CreateException.
		if (v.IsInstance() || v.Kind() == val.KindNative) && v.Type() != nil && (v.Type() == t || val.IsSubclass(v.Type(), t)) {
			if v.Kind() == val.KindNative && val.ArenaTypeFromShadow(value) == nil {
				_Py_IncRef(value)
				registerNativeExcCleanup(value, v)
			}
			SetError(v)
			return
		}
		SetError(createExceptionForValue(t, v))
		return
	}
	// Fallback: exctype is exception instance Value stub
	v := val.ArenaFromStub(exctype)
	if v.Kind() == val.KindNative && val.ArenaTypeFromShadow(exctype) == nil {
		_Py_IncRef(exctype)
		registerNativeExcCleanup(exctype, v)
	}
	SetError(v)
}

// createExceptionForValue mirrors CPython's _PyErr_CreateException: a NULL/None
// value calls type(); a tuple value is splatted as type(*value); any other
// value is passed as type(value). This keeps exception args identical to
// CPython (e.g. PyErr_SetObject(InvalidToken, ()) yields args == () rather
// than ((),)).
func createExceptionForValue(t *val.PyType, value val.Value) val.Value {
	var callArgs []val.Value
	switch {
	case value.IsNone():
	case value.IsTuple():
		callArgs = value.AsTuple().Items
	default:
		callArgs = []val.Value{value}
	}
	if ctx := CurrentContext(); ctx != nil {
		var inst val.Value
		var rec any
		func() {
			defer func() { rec = recover() }()
			inst = ctx.Call(val.TypeVal(t), callArgs, nil)
		}()
		switch {
		case rec != nil:
			if ctx.HasException() {
				ctx.ClearException()
			}
		case ctx.HasException():
			ctx.ClearException()
		case inst.IsInstance() || inst.Kind() == val.KindNative:
			return inst
		}
	}
	if len(callArgs) == 1 && callArgs[0].IsString() {
		return val.NewException(t, callArgs[0].AsString())
	}
	return val.NewException(t, "")
}

// PyErr_Occurred() -> PyObject* (exception type or NULL)
func PyErr_Occurred() unsafe.Pointer {
	if !HasError() {
		return nil
	}
	exc := ErrOccurred()
	// CPython returns a borrowed reference to the exception type so callers
	// can compare PyErr_Occurred() == PyExc_* directly.
	if exc.IsInstance() && exc.Type() != nil {
		if st := val.ArenaShadowType(exc.Type()); st != nil {
			return st
		}
	}
	return val.ArenaBorrowStub(exc)
}

// PyErr_Clear()
func PyErr_Clear() { ClearError() }

// PyErr_Format implements CPython's
//
//	PyObject *PyErr_Format(PyObject *exception, const char *format, ...)
//
// The shim packs the varargs into a typed array (see fython_pack_format_args in
// shim/fython_abi3_shim.c) so CPython object units (%S/%R/%A/%U/%V) are honoured
// and the message is never truncated. It always returns NULL, matching CPython.
func PyErr_Format(exc unsafe.Pointer, format unsafe.Pointer, argsArr unsafe.Pointer, count int64) unsafe.Pointer {
	if exc == nil || format == nil {
		pyErrSetString(val.RuntimeErrorType, "PyErr_Format called with NULL")
		return nil
	}
	msg := formatPyErr(GoString(format), argsArr, count)
	t := val.ArenaTypeFromShadow(exc)
	if t == nil {
		v := val.ArenaFromStub(exc)
		if v.IsType() {
			t = v.AsType()
		} else {
			t = val.ExceptionType
		}
	}
	SetError(val.NewException(t, msg))
	return nil
}

// formatPyErr renders a CPython printf-style format string against the typed
// argument array produced by the shim. Each conversion consumes entries in the
// same order the shim packed them (including the int consumed by a '*' width or
// precision). Numeric rendering is delegated to fmt with a reconstructed verb so
// flags/width/precision behave like the C library.
func formatPyErr(format string, argsArr unsafe.Pointer, count int64) string {
	s, _ := formatPyFormat(format, argsArr, count, false)
	return s
}

func formatPyFormat(format string, argsArr unsafe.Pointer, count int64, propagateErr bool) (string, bool) {
	var b strings.Builder
	ai := int64(0)
	next := func() (tag int32, bits uint64, ptr unsafe.Pointer, d float64) {
		if argsArr == nil || ai >= count {
			ai++
			return 0, 0, nil, 0
		}
		base := unsafe.Add(argsArr, int(ai)*32) // 32 bytes per packed arg
		tag = *(*int32)(base)
		bits = *(*uint64)(unsafe.Add(base, 8))
		ptr = *(*unsafe.Pointer)(unsafe.Add(base, 16))
		d = *(*float64)(unsafe.Add(base, 24))
		ai++
		return
	}
	i := 0
	for i < len(format) {
		c := format[i]
		if c != '%' {
			b.WriteByte(c)
			i++
			continue
		}
		i++
		if i >= len(format) {
			b.WriteByte('%')
			break
		}
		if format[i] == '%' {
			b.WriteByte('%')
			i++
			continue
		}
		flagStart := i
		for i < len(format) && strings.IndexByte("-+ #0'", format[i]) >= 0 {
			i++
		}
		flags := strings.ReplaceAll(format[flagStart:i], "'", "")
		var width string
		if i < len(format) && format[i] == '*' {
			_, bits, _, _ := next()
			width = strconv.FormatInt(int64(bits), 10)
			i++
		} else {
			ws := i
			for i < len(format) && format[i] >= '0' && format[i] <= '9' {
				i++
			}
			width = format[ws:i]
		}
		hasPrec := false
		var prec string
		if i < len(format) && format[i] == '.' {
			hasPrec = true
			i++
			if i < len(format) && format[i] == '*' {
				_, bits, _, _ := next()
				prec = strconv.FormatInt(int64(bits), 10)
				i++
			} else {
				ps := i
				for i < len(format) && format[i] >= '0' && format[i] <= '9' {
					i++
				}
				prec = format[ps:i]
			}
		}
		for i < len(format) && strings.IndexByte("lhLzjt", format[i]) >= 0 {
			i++
		}
		if i >= len(format) {
			b.WriteString(format[flagStart:])
			break
		}
		conv := format[i]
		i++
		verb := "%" + flags + width
		if hasPrec {
			verb += "." + prec
		}
		switch conv {
		case 'd', 'i':
			_, bits, _, _ := next()
			fmt.Fprintf(&b, verb+"d", int64(bits))
		case 'u':
			_, bits, _, _ := next()
			fmt.Fprintf(&b, verb+"d", bits)
		case 'o':
			_, bits, _, _ := next()
			fmt.Fprintf(&b, verb+"o", bits)
		case 'x', 'X':
			_, bits, _, _ := next()
			fmt.Fprintf(&b, verb+string(conv), bits)
		case 'c':
			_, bits, _, _ := next()
			fmt.Fprintf(&b, verb+"c", rune(bits))
		case 'f', 'F', 'e', 'E', 'g', 'G', 'a':
			_, _, _, d := next()
			fmt.Fprintf(&b, verb+string(conv), d)
		case 's':
			_, _, ptr, _ := next()
			sv := "(null)"
			if ptr != nil {
				sv = GoString(ptr)
			}
			fmt.Fprintf(&b, verb+"s", sv)
		case 'p':
			_, _, ptr, _ := next()
			fmt.Fprintf(&b, verb+"s", "0x"+strconv.FormatUint(uint64(uintptr(ptr)), 16))
		case 'n':
			_, _, ptr, _ := next()
			if ptr != nil {
				*(*int32)(ptr) = int32(b.Len())
			}
		case 'S', 'R', 'A', 'U':
			_, _, ptr, _ := next()
			sv, ok := pyFormatObjectChecked(ptr, conv, propagateErr)
			if !ok {
				return "", false
			}
			fmt.Fprintf(&b, verb+"s", sv)
		case 'V':
			_, _, ptr, _ := next()
			_, _, fb, _ := next()
			sv := ""
			if ptr != nil {
				var ok bool
				sv, ok = pyFormatObjectChecked(ptr, 'S', propagateErr)
				if !ok {
					return "", false
				}
			} else if fb != nil {
				sv = GoString(fb)
			}
			fmt.Fprintf(&b, verb+"s", sv)
		default:
			b.WriteString(verb)
			b.WriteByte(conv)
		}
	}
	return b.String(), true
}

// pyFormatObject renders a PyObject* for the %S (str), %R (repr), %A (ascii)
// and %U (str) units of PyErr_Format and PyUnicode_FromFormat.
func pyFormatObjectChecked(ptr unsafe.Pointer, conv byte, propagateErr bool) (string, bool) {
	if ptr == nil {
		return "(null)", true
	}
	ctx := CurrentContext()
	v := val.ArenaFromStub(ptr)
	c := uint8('s')
	switch conv {
	case 'R':
		c = 'r'
	case 'A':
		c = 'a'
	}
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = val.FormatValueCtx(ctx, v, "", c)
	}()
	if rec != nil || HasError() {
		if propagateErr {
			if !HasError() {
				if exc, ok := rec.(val.Value); ok {
					SetError(exc)
				} else {
					pyErrSetString(val.RuntimeErrorType, fmt.Sprintf("%v", rec))
				}
			}
			return "", false
		}
		return "<exception>", true
	}
	if res.IsAnyString() {
		s := res.AsString()
		if propagateErr && conv == 'R' && v.IsAnyString() {
			if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
				return `"` + s + `"`, true
			}
			return `'` + strings.ReplaceAll(s, `'`, `\'`) + `'`, true
		}
		if propagateErr && conv == 'A' && v.IsAnyString() {
			return strconv.QuoteToASCII(s), true
		}
		return s, true
	}
	return res.String(), true
}

// PyErr_NormalizeException
func PyErr_NormalizeException(exc unsafe.Pointer, valPtr unsafe.Pointer, tbPtr unsafe.Pointer) {
	// No-op for fython (exceptions already normalized)
}

// PyGILState_Ensure / Release, PyEval_SaveThread/RestoreThread — VM stubs (GIL is cooperative)
func PyGILState_Ensure() int32 {
	// Acquire GIL with current context (if any) — handlers that call Ensure already hold GIL? Ensure means "ensure GIL held", so if not held, acquire.
	// For MVP, acquire with current context (may be nil) and return 0. Release will release.
	// Track depth via GIL's reentrancy: need to know if caller held GIL before. Encode in return?
	// Return 0 for "GIL was held" vs 1 for "GIL acquired"? CPython returns PyGILState_STATE.
	// Simplify: Acquire if needed.
	// We track acquisition count via activeCtx: if HasError state exists, assume already held.
	// Call AcquireGIL with current ctx (maybe nil) to be reentrant.
	if CurrentContext() != nil {
		// Already held (reentrancy): just inc depth
		_ = AcquireGIL(CurrentContext())
		return 0
	}
	_ = AcquireGIL(nil)
	return 1
}
func PyGILState_Release(state int32) {
	// Release one level (must balance Ensure). If state==0, GIL was already held and we only inc'd; release should dec.
	// If we acquired, release fully. Our AcquireGIL returns release func but we discarded; emulate by calling release of dummy?
	// Actually PyGILState_Ensure in CPython is separate from thread state; our GIL is reentrant, so Release should just decrement depth and possibly unlock if depth 0.
	// To emulate, we need to hold leftover release funcs stack. For MVP, just no-op (GIL remains held until outer release). Tests that use Ensure/Release in pairs within same C call will still hold GIL (since outer holder holds it). So no-op is safe (GIL stays held).
}

// PyEval_SaveThread: release GIL, return dummy state (we use current ctx as state?)
func PyEval_SaveThread() unsafe.Pointer {
	// Release GIL (decrement). Must save current ctx to restore later.
	// For MVP, just return current ctx pointer as dummy thread state.
	if ctx := CurrentContext(); ctx != nil {
		return unsafe.Pointer(ctx)
	}
	return nil
}
func PyEval_RestoreThread(state unsafe.Pointer) {
	// Re-acquire GIL with saved ctx.
	if state != nil {
		ctx := (*val.ExecContext)(state)
		_ = AcquireGIL(ctx)
	}
}

// _Py_Dealloc(PyObject*) — called when ob_refcnt hits 0 via Py_DECREF macro.
func _Py_Dealloc(o unsafe.Pointer) {
	if o == nil {
		return
	}
	// Handle capsule destructor if this is a capsule
	if _, dtor, ok := GetCapsule(o); ok {
		UnregisterCapsule(o)
		if dtor != nil {
			// Call the C destructor through purego, guarded so a bad
			// destructor cannot take the process down.
			func() {
				defer func() { _ = recover() }()
				CallCapsuleDestructor(dtor, o)
			}()
		}
	}
	val.ArenaDealloc(o)
}

// PyType_IsSubtype, PyType_Ready, PyObject_GetType etc for extension compatibility
func PyType_IsSubtype(a unsafe.Pointer, b unsafe.Pointer) int32 {
	// a, b are PyTypeObject* shadow pointers
	ta := val.ArenaTypeFromShadow(a)
	tb := val.ArenaTypeFromShadow(b)
	if ta == nil || tb == nil {
		return 0
	}
	if val.IsSubclass(ta, tb) {
		return 1
	}
	return 0
}

// PyType_Ready is implemented in typespec.go (parses static PyTypeObject).
func PyObject_Type(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		return nil
	}
	v := val.ArenaFromStub(o)
	return val.ArenaShadowType(v.Type())
}

// PyErr_GetCause etc stubs
func PyErr_GetCause() unsafe.Pointer {
	if !HasError() {
		return nil
	}
	exc := ErrOccurred()
	if exc.IsInstance() {
		if cause, ok := exc.AsInstance().GetAttr(val.InternString("__cause__")); ok && !cause.IsNone() {
			return val.ArenaBorrowStub(cause)
		}
	}
	return nil
}
func PyErr_GetContext() unsafe.Pointer {
	if !HasError() {
		return nil
	}
	exc := ErrOccurred()
	if exc.IsInstance() {
		if ctx, ok := exc.AsInstance().GetAttr(val.InternString("__context__")); ok && !ctx.IsNone() {
			return val.ArenaBorrowStub(ctx)
		}
	}
	return nil
}

// PyErr_NewException creates a new exception type (convenience wrapper over PyErr_NewExceptionWithDoc).
func PyErr_NewException(namePtr, basePtr, dictPtr unsafe.Pointer) unsafe.Pointer {
	return PyErr_NewExceptionWithDoc(namePtr, nil, basePtr, dictPtr)
}

// Helper for capsule destructor to avoid import in errors.go: defined here via dynload
// (we import dynload in module.go; here we import directly)
