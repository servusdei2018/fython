package capi

import (
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

// METH flags (CPython methodobject.h)
const (
	METH_VARARGS  = 0x0001
	METH_KEYWORDS = 0x0002
	METH_NOARGS   = 0x0004
	METH_O        = 0x0008
	METH_CLASS    = 0x0010
	METH_STATIC   = 0x0020
	METH_FASTCALL = 0x0080
)

// WrapPyCFunction creates a fython builtin function Value that invokes the C function at cfnAddr.
// selfVal is the module (or object) self for module functions.
// namePtr is C string pointer for method name.
func WrapPyCFunction(cfn unsafe.Pointer, flags int32, selfVal val.Value, namePtr unsafe.Pointer) val.Value {
	name := "pyfunc"
	if namePtr != nil {
		name = GoString(namePtr)
	}
	cAddr := cfn

	// Register the purego trampoline once per method wrapper instead of on every call.
	var (
		fnFastCallKw func(self unsafe.Pointer, args unsafe.Pointer, nargs int64, kwnames unsafe.Pointer) unsafe.Pointer
		fnFastCall   func(self unsafe.Pointer, args unsafe.Pointer, nargs int64) unsafe.Pointer
		fnVarargsKw  func(self unsafe.Pointer, args unsafe.Pointer, kwargs unsafe.Pointer) unsafe.Pointer
		fnVarargs    func(self unsafe.Pointer, args unsafe.Pointer) unsafe.Pointer
		fnNoargs     func(self unsafe.Pointer, ignored unsafe.Pointer) unsafe.Pointer
		fnO          func(self unsafe.Pointer, arg unsafe.Pointer) unsafe.Pointer
	)
	if cAddr != nil {
		switch {
		case flags&METH_FASTCALL != 0 && flags&METH_KEYWORDS != 0:
			dynload.RegisterFunc(&fnFastCallKw, uintptr(cAddr))
		case flags&METH_FASTCALL != 0:
			dynload.RegisterFunc(&fnFastCall, uintptr(cAddr))
		case flags&METH_KEYWORDS != 0:
			dynload.RegisterFunc(&fnVarargsKw, uintptr(cAddr))
		case flags&METH_VARARGS != 0:
			dynload.RegisterFunc(&fnVarargs, uintptr(cAddr))
		case flags&METH_NOARGS != 0:
			dynload.RegisterFunc(&fnNoargs, uintptr(cAddr))
		case flags&METH_O != 0:
			dynload.RegisterFunc(&fnO, uintptr(cAddr))
		default:
			dynload.RegisterFunc(&fnVarargs, uintptr(cAddr))
		}
	}

	wrapper := func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		// Take the Virtual GIL and bind ctx so C-API handlers (SetError etc.) operate on the correct ExecContext.
		release := AcquireGIL(ctx)
		defer release()

		// Cython's CythonUnboundCMethod wraps an unbound method (such as
		// dict.items) and strips args[0] when dispatching to a PyCFunction_Type
		// target. Dispatch directly through ctx.Call so args[0] (the instance)
		// is preserved for descriptor/builtin methods.
		if name == "CythonUnboundCMethod" && len(args) >= 1 && !selfVal.IsNone() && ctx != nil {
			return ctx.Call(selfVal, args, kwnames)
		}

		// Borrow selfStub on demand from the Go-retained selfVal so it stays
		// valid even after C callers Py_DECREF their original self reference
		// without permanently pinning a shadow arena refcount.
		selfStub := val.ArenaBorrowStub(selfVal)

		var resultStub unsafe.Pointer
		var recovered any

		func() {
			defer func() { recovered = recover() }()
			switch {
			case fnFastCallKw != nil:
				resultStub = invokeFastCallKeywords(fnFastCallKw, selfStub, args, kwnames)
			case fnFastCall != nil:
				resultStub = invokeFastCall(fnFastCall, selfStub, args)
			case fnVarargsKw != nil:
				resultStub = invokeVarargsKeywords(fnVarargsKw, selfStub, args, kwnames)
			case fnNoargs != nil:
				resultStub = fnNoargs(selfStub, val.ArenaBorrowStub(val.NoneVal()))
			case fnO != nil:
				if len(args) != 1 {
					CurrentContext().Raise(val.NewTypeError("expected exactly 1 argument"))
					return
				}
				resultStub = fnO(selfStub, val.ArenaBorrowStub(args[0]))
			case fnVarargs != nil:
				resultStub = invokeVarargs(fnVarargs, selfStub, args)
			}
		}()
		if recovered != nil {
			if ev, ok := recovered.(val.Value); ok {
				SetError(ev)
			} else {
				pyErrSetString(val.RuntimeErrorType, "C function raised")
			}
			return val.NoneVal()
		}
		if resultStub == nil {
			if CurrentContext() != nil && CurrentContext().HasException() {
				// Return None as placeholder; VM will see exception via HasException and unwind.
				return val.NoneVal()
			}
			// No exception set but NULL returned — treat as RuntimeError
			pyErrSetString(val.RuntimeErrorType, "C function returned NULL")
			return val.NoneVal()
		}
		return val.ArenaFromStub(resultStub)
	}

	// Use NewModuleFuncVal for module functions (no binding) — correct for PyMethodDef on modules.
	// For methods on types, caller should convert to bound? Module functions are always NoBind.
	return val.NewModuleFuncVal(name, wrapper)
}

func invokeVarargs(fn func(self unsafe.Pointer, args unsafe.Pointer) unsafe.Pointer, selfStub unsafe.Pointer, args []val.Value) unsafe.Pointer {
	tupVal := val.NewTupleVal(args...)
	tupStub := val.ArenaToStub(tupVal)
	return fn(selfStub, tupStub)
}
func invokeVarargsKeywords(fn func(self unsafe.Pointer, args unsafe.Pointer, kwargs unsafe.Pointer) unsafe.Pointer, selfStub unsafe.Pointer, args []val.Value, kwnames []val.Value) unsafe.Pointer {
	nkw := len(kwnames)
	npos := len(args) - nkw
	var posArgs []val.Value
	var kwDict *val.PyDict
	if npos < 0 {
		posArgs = args
		kwDict = val.NewDictVal(0).AsDict()
	} else {
		posArgs = args[:npos]
		kwDict = val.NewDictVal(nkw).AsDict()
		for i, kn := range kwnames {
			kwDict.Set(kn, args[npos+i])
		}
	}
	posTuple := val.NewTupleVal(posArgs...)
	posStub := val.ArenaToStub(posTuple)
	kwStub := val.ArenaToStub(val.DictVal(kwDict))
	return fn(selfStub, posStub, kwStub)
}
func invokeFastCall(fn func(self unsafe.Pointer, args unsafe.Pointer, nargs int64) unsafe.Pointer, selfStub unsafe.Pointer, args []val.Value) unsafe.Pointer {
	var stackBuf [8]unsafe.Pointer
	var stubs []unsafe.Pointer
	if len(args) <= len(stackBuf) {
		stubs = stackBuf[:len(args)]
	} else {
		stubs = make([]unsafe.Pointer, len(args))
	}
	for i, a := range args {
		stubs[i] = val.ArenaBorrowStub(a)
	}
	var arrPtr unsafe.Pointer
	if len(stubs) > 0 {
		arrPtr = unsafe.Pointer(&stubs[0])
	}
	return fn(selfStub, arrPtr, int64(len(args)))
}
func invokeFastCallKeywords(fn func(self unsafe.Pointer, args unsafe.Pointer, nargs int64, kwnames unsafe.Pointer) unsafe.Pointer, selfStub unsafe.Pointer, args []val.Value, kwnames []val.Value) unsafe.Pointer {
	nkw := len(kwnames)
	npos := len(args) - nkw
	if npos < 0 {
		npos = len(args)
		nkw = 0
	}
	var stackBuf [8]unsafe.Pointer
	var stubs []unsafe.Pointer
	if len(args) <= len(stackBuf) {
		stubs = stackBuf[:len(args)]
	} else {
		stubs = make([]unsafe.Pointer, len(args))
	}
	for i, a := range args {
		stubs[i] = val.ArenaBorrowStub(a)
	}
	var arrPtr unsafe.Pointer
	if len(stubs) > 0 {
		arrPtr = unsafe.Pointer(&stubs[0])
	}
	var kwTupleStub unsafe.Pointer
	if nkw > 0 {
		t := val.NewTupleVal(kwnames...)
		kwTupleStub = val.ArenaToStub(t)
	}
	return fn(selfStub, arrPtr, int64(npos), kwTupleStub)
}

// CallCapsuleDestructor calls a capsule destructor C function: void (*)(PyObject*)
// Exported for errors.go _Py_Dealloc.
func CallCapsuleDestructor(dtor unsafe.Pointer, caps unsafe.Pointer) {
	var fn func(caps unsafe.Pointer)
	dynload.RegisterFunc(&fn, uintptr(dtor))
	fn(caps)
}

// PyCFunction_NewEx(PyMethodDef *ml, PyObject *self, PyObject *module) -> PyObject*
func PyCFunction_NewEx(ml unsafe.Pointer, self unsafe.Pointer, module unsafe.Pointer) unsafe.Pointer {
	if ml == nil {
		pyErrSetTypeError("PyCFunction_NewEx called with NULL")
		return nil
	}
	// Parse PyMethodDef at ml
	namePtr := *(*unsafe.Pointer)(ml)
	methPtr := *(*unsafe.Pointer)(unsafe.Add(ml, 8))
	flags := *(*int32)(unsafe.Add(ml, 16))
	var selfVal val.Value
	if self != nil {
		selfVal = val.ArenaFromStub(self)
	} else {
		// Self may be NULL for free functions; use None
		selfVal = val.NoneVal()
	}
	fnVal := WrapPyCFunction(methPtr, flags, selfVal, namePtr)
	return val.ArenaToStub(fnVal)
}
