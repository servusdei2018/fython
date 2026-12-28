package capi

import (
	"runtime"
	"slices"
	"unsafe"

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

	wrapper := func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		// Take the Virtual GIL and bind ctx so C-API handlers (SetError etc.) operate on the correct ExecContext.
		prev, outer := enterGIL(ctx)
		defer leaveGIL(prev, outer)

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
		var tempStubs []unsafe.Pointer
		var recovered any

		func() {
			defer func() { recovered = recover() }()
			if cAddr == nil {
				return
			}
			switch {
			case flags&METH_FASTCALL != 0 && flags&METH_KEYWORDS != 0:
				resultStub, tempStubs = invokeFastCallKeywordsPtr(cAddr, selfStub, args, kwnames)
			case flags&METH_FASTCALL != 0:
				resultStub = invokeFastCallPtr(cAddr, selfStub, args)
			case flags&METH_KEYWORDS != 0:
				resultStub, tempStubs = invokeVarargsKeywordsPtr(cAddr, selfStub, args, kwnames)
			case flags&METH_NOARGS != 0:
				resultStub = cCallPtr2(cAddr, selfStub, val.ArenaBorrowStub(val.NoneVal()))
			case flags&METH_O != 0:
				if len(args) != 1 {
					CurrentContext().Raise(val.NewTypeError("expected exactly 1 argument"))
					return
				}
				resultStub = cCallPtr2(cAddr, selfStub, val.ArenaBorrowStub(args[0]))
			default:
				resultStub, tempStubs = invokeVarargsPtr(cAddr, selfStub, args)
			}
		}()
		if recovered != nil {
			releaseTempStubs(tempStubs)
			if ev, ok := recovered.(val.Value); ok {
				SetError(ev)
			} else {
				pyErrSetString(val.RuntimeErrorType, "C function raised")
			}
			return val.NoneVal()
		}
		if resultStub == nil {
			releaseTempStubs(tempStubs)
			if CurrentContext() != nil && CurrentContext().HasException() {
				// Return None as placeholder; VM will see exception via HasException and unwind.
				return val.NoneVal()
			}
			// No exception set but NULL returned — treat as RuntimeError
			pyErrSetString(val.RuntimeErrorType, "C function returned NULL")
			return val.NoneVal()
		}
		return finishCResult(resultStub, tempStubs)
	}

	// Use NewModuleFuncVal for module functions (no binding) — correct for PyMethodDef on modules.
	// For methods on types, caller should convert to bound? Module functions are always NoBind.
	return val.NewModuleFuncVal(name, wrapper)
}

func releaseTempStubs(tempStubs []unsafe.Pointer) {
	for _, ts := range tempStubs {
		if ts != nil {
			_Py_DecRef(ts)
		}
	}
}

type capsuleCleanupArg struct {
	stub unsafe.Pointer
	obj  uintptr
}

func finishCResult(resultStub unsafe.Pointer, tempStubs []unsafe.Pointer) val.Value {
	resultVal := val.ArenaFromStub(resultStub)
	releaseTempStubs(tempStubs)
	if resultVal.Kind() != val.KindNative && val.ArenaTypeFromShadow(resultStub) == nil {
		isTemp := slices.Contains(tempStubs, resultStub)
		if !isTemp {
			if _, _, isCapsule := GetCapsule(resultStub); isCapsule && resultVal.HeaderPtr() != nil {
				// A C function returned a new reference to a capsule. Transfer
				// that reference to the Go capsule object so its destructor
				// cannot run while Python/Go still holds the capsule (e.g. in a
				// ContextVar or container). The cleanup releases it on GC if the
				// stub is still the live reverse stub for this object.
				arg := capsuleCleanupArg{stub: resultStub, obj: uintptr(unsafe.Pointer(resultVal.HeaderPtr()))}
				runtime.AddCleanup(resultVal.HeaderPtr(), func(a capsuleCleanupArg) {
					if val.ArenaStubMatchesValueAddr(a.stub, a.obj) {
						_Py_DecRef(a.stub)
					}
				}, arg)
			} else {
				_Py_DecRef(resultStub)
			}
		}
	}
	return resultVal
}

func invokeVarargsPtr(cAddr unsafe.Pointer, selfStub unsafe.Pointer, args []val.Value) (unsafe.Pointer, []unsafe.Pointer) {
	tupVal := val.NewTupleVal(args...)
	tupStub := val.ArenaToStub(tupVal)
	return cCallPtr2(cAddr, selfStub, tupStub), []unsafe.Pointer{tupStub}
}
func invokeVarargsKeywordsPtr(cAddr unsafe.Pointer, selfStub unsafe.Pointer, args []val.Value, kwnames []val.Value) (unsafe.Pointer, []unsafe.Pointer) {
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
	return cCallPtr3(cAddr, selfStub, posStub, kwStub), []unsafe.Pointer{posStub, kwStub}
}
func invokeFastCallPtr(cAddr unsafe.Pointer, selfStub unsafe.Pointer, args []val.Value) unsafe.Pointer {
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
	return cCallFastCall(cAddr, selfStub, arrPtr, int64(len(args)))
}
func invokeFastCallKeywordsPtr(cAddr unsafe.Pointer, selfStub unsafe.Pointer, args []val.Value, kwnames []val.Value) (unsafe.Pointer, []unsafe.Pointer) {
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
	var tempStubs []unsafe.Pointer
	if nkw > 0 {
		t := val.NewTupleVal(kwnames...)
		kwTupleStub = val.ArenaToStub(t)
		tempStubs = []unsafe.Pointer{kwTupleStub}
	}
	return cCallFastCallKw(cAddr, selfStub, arrPtr, int64(npos), kwTupleStub), tempStubs
}

// CallCapsuleDestructor calls a capsule destructor C function: void (*)(PyObject*)
// Exported for errors.go _Py_Dealloc.
func CallCapsuleDestructor(dtor unsafe.Pointer, caps unsafe.Pointer) {
	cCallPtr1Void(dtor, caps)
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
