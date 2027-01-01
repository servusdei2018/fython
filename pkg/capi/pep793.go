package capi

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// PEP 793 module slot IDs (CPython 3.15 slots_generated.h).
const (
	pySlotEnd                 uint16 = 0
	pySlotSubslots            uint16 = 92
	pyModCreateCompat         uint16 = 1
	pyModExecCompat           uint16 = 2
	pyModMultipleInterpCompat uint16 = 3
	pyModGILCompat            uint16 = 4
	pyModCreate               uint16 = 84
	pyModExec                 uint16 = 85
	pyModMultipleInterp       uint16 = 86
	pyModGIL                  uint16 = 87
	pyModSlots                uint16 = 94
	pyModName                 uint16 = 100
	pyModDoc                  uint16 = 101
	pyModStateSize            uint16 = 102
	pyModMethods              uint16 = 103
	pyModStateTraverse        uint16 = 104
	pyModStateClear           uint16 = 105
	pyModStateFree            uint16 = 106
	pyModABI                  uint16 = 109
	pyModToken                uint16 = 110
)

// PEP 803 / 3.15 PyABIInfo flags (CPython 3.15 modsupport.h).
const (
	pyABIInfoStable       uint16 = 0x0001
	pyABIInfoGIL          uint16 = 0x0002
	pyABIInfoFreethreaded uint16 = 0x0004
	pyABIInfoInternal     uint16 = 0x0008
)

// Vectorcall flags.
const pyVectorcallArgumentsOffset uint64 = 1 << 63

// Additional method flag for PyCMethod_New (methodobject.h).
const methMethod int32 = 0x0200

// The shim supplies the interpreter sentinel after binding; until then, Go
// callers use this sentinel.
var mainInterpreterSentinel int64
var mainInterpreterFn func() unsafe.Pointer

var (
	modMetaMu  sync.Mutex
	modExecFns = map[uintptr][]uintptr{}
	modTokens  = map[uintptr]uintptr{}
	modFreeFns = map[uintptr]uintptr{}
)

// parsedModuleSlots holds values gathered from a PEP 793 PySlot array.
type parsedModuleSlots struct {
	name      string
	hasName   bool
	doc       string
	hasDoc    bool
	stateSize int64
	methods   unsafe.Pointer
	createFn  unsafe.Pointer
	execFns   []unsafe.Pointer
	token     unsafe.Pointer
	hasToken  bool
	freeFn    unsafe.Pointer
	abiInfo   unsafe.Pointer
}

func parsePySlots(slots unsafe.Pointer, out *parsedModuleSlots, depth int) error {
	if slots == nil || depth > 8 {
		return nil
	}
	const stride = 16
	for i := range 1024 {
		addr := unsafe.Add(slots, i*stride)
		id := *(*uint16)(addr)
		if id == pySlotEnd {
			return nil
		}
		ptr := *(*unsafe.Pointer)(unsafe.Add(addr, 8))
		ival := *(*int64)(unsafe.Add(addr, 8))
		switch id {
		case pySlotSubslots, pyModSlots:
			if ptr != nil {
				if err := parsePySlots(ptr, out, depth+1); err != nil {
					return err
				}
			}
		case pyModName:
			if ptr != nil {
				out.name = GoString(ptr)
				out.hasName = true
			}
		case pyModDoc:
			if ptr != nil {
				out.doc = GoString(ptr)
				out.hasDoc = true
			}
		case pyModStateSize:
			if ival < 0 {
				return fmt.Errorf("negative Py_mod_state_size (got %d)", ival)
			}
			out.stateSize = ival
		case pyModMethods:
			out.methods = ptr
		case pyModCreate, pyModCreateCompat:
			out.createFn = ptr
		case pyModExec, pyModExecCompat:
			if ptr != nil {
				out.execFns = append(out.execFns, ptr)
			}
		case pyModToken:
			out.token = ptr
			out.hasToken = true
		case pyModStateFree:
			out.freeFn = ptr
		case pyModABI:
			out.abiInfo = ptr
		case pyModStateTraverse, pyModStateClear,
			pyModMultipleInterp, pyModMultipleInterpCompat,
			pyModGIL, pyModGILCompat:
			// Accepted; cooperative single-interpreter runtime with single GIL.
		default:
			// Unknown optional slot is ignored; unknown required slot fails.
			flags := *(*uint16)(unsafe.Add(addr, 2))
			if flags&0x0001 == 0 {
				return fmt.Errorf("unsupported PySlot id %d", id)
			}
		}
	}
	return nil
}

// checkABIInfo validates a PyABIInfo pointer when present in Py_mod_abi.
func checkABIInfo(info unsafe.Pointer, modName string) error {
	if info == nil {
		return nil
	}
	major := *(*uint8)(info)
	flags := *(*uint16)(unsafe.Add(info, 2))
	if major != 1 {
		return fmt.Errorf("incompatible PyABIInfo major version %d for module %s", major, modName)
	}
	if flags&pyABIInfoInternal != 0 {
		return fmt.Errorf("internal ABI module %s is not supported", modName)
	}
	if flags&pyABIInfoFreethreaded == 0 && flags&pyABIInfoGIL == 0 {
		return fmt.Errorf("module %s has invalid PyABIInfo threading flags 0x%x", modName, flags)
	}
	_ = pyABIInfoStable
	return nil
}

// PyModule_FromSlotsAndSpec implements PEP 793 module creation from a PySlot array.
func PyModule_FromSlotsAndSpec(slots unsafe.Pointer, spec unsafe.Pointer) unsafe.Pointer {
	if slots == nil {
		pyErrSetTypeError("PyModule_FromSlotsAndSpec called with NULL slots")
		return nil
	}
	var parsed parsedModuleSlots
	if err := parsePySlots(slots, &parsed, 0); err != nil {
		pyErrSetString(val.SystemErrorType, err.Error())
		return nil
	}

	modName := ""
	var specVal val.Value
	hasSpec := false
	if spec != nil {
		specVal = val.ArenaFromStub(spec)
		hasSpec = !specVal.IsNone()
		if hasSpec {
			ctx := CurrentContext()
			var nameVal val.Value
			var rec any
			func() {
				defer func() { rec = recover() }()
				nameVal = val.GetAttrCtx(ctx, specVal, val.NewStringVal("name"))
			}()
			if rec == nil && (ctx == nil || !ctx.HasException()) && nameVal.IsAnyString() {
				modName = nameVal.AsString()
			} else if ctx != nil && ctx.HasException() {
				ctx.ClearException()
			}
		}
	}
	if modName == "" && parsed.hasName {
		modName = parsed.name
	}
	if modName == "" {
		modName = "unnamed"
	}

	if err := checkABIInfo(parsed.abiInfo, modName); err != nil {
		pyErrSetString(val.ImportErrorType, err.Error())
		return nil
	}

	var modVal val.Value
	var modStub unsafe.Pointer
	if parsed.createFn != nil {
		modStub = cCallPtr2(parsed.createFn, spec, nil)
		if modStub == nil {
			if !HasError() {
				pyErrSetString(val.SystemErrorType, "Py_mod_create returned NULL without setting an exception")
			}
			return nil
		}
		modVal = val.ArenaFromStub(modStub)
	} else {
		modVal = val.NewModuleVal(modName, "")
		modStub = val.ArenaToStub(modVal)
	}

	if !modVal.IsModule() {
		// Custom object returned by Py_mod_create; queue no exec slots and return it.
		return modStub
	}

	mod := modVal.AsModule()
	if mod.Name == "" {
		mod.Name = modName
	}
	mod.Dict.Set(val.InternString("__name__"), val.NewStringVal(modName))
	if parsed.hasDoc {
		mod.Dict.Set(val.InternString("__doc__"), val.NewStringVal(parsed.doc))
	}
	if hasSpec {
		mod.Dict.Set(val.InternString("__spec__"), specVal)
	}

	// Allocate module state buffer when requested.
	if parsed.stateSize > 0 {
		buf := make([]byte, parsed.stateSize)
		modMetaMu.Lock()
		modStates[cPtrAddr(modStub)] = buf
		modMetaMu.Unlock()
	}

	// Store token and optional free callback.
	modMetaMu.Lock()
	if parsed.hasToken {
		modTokens[cPtrAddr(modStub)] = cPtrAddr(parsed.token)
	}
	if parsed.freeFn != nil {
		modFreeFns[cPtrAddr(modStub)] = cPtrAddr(parsed.freeFn)
	}
	if len(parsed.execFns) > 0 {
		fns := make([]uintptr, len(parsed.execFns))
		for i, fn := range parsed.execFns {
			fns[i] = cPtrAddr(fn)
		}
		modExecFns[cPtrAddr(modStub)] = fns
	}
	modMetaMu.Unlock()

	if parsed.methods != nil {
		addMethodsFromDef(modVal, mod, parsed.methods)
	}
	return modStub
}

// PyModule_Exec executes queued Py_mod_exec callbacks for module (PEP 793).
func PyModule_Exec(m unsafe.Pointer) int32 {
	if m == nil {
		pyErrSetTypeError("PyModule_Exec called with NULL module")
		return -1
	}
	modMetaMu.Lock()
	fns := modExecFns[cPtrAddr(m)]
	delete(modExecFns, cPtrAddr(m))
	modMetaMu.Unlock()

	for _, fnAddr := range fns {
		if fnAddr == 0 {
			continue
		}
		ret := cCallPtr1I32(cAddrPtr(fnAddr), m)
		if ret != 0 || HasError() {
			return -1
		}
	}
	return 0
}

// PyModule_GetDict returns a borrowed reference to module's __dict__.
func PyModule_GetDict(m unsafe.Pointer) unsafe.Pointer {
	if m == nil {
		pyErrSetTypeError("PyModule_GetDict called with NULL")
		return nil
	}
	v := val.ArenaFromStub(m)
	if !v.IsModule() {
		pyErrSetTypeError("PyModule_GetDict argument must be module")
		return nil
	}
	return val.ArenaBorrowStub(val.DictVal(v.AsModule().Dict))
}

// PyModule_GetNameObject returns a new reference to module's __name__ str.
func PyModule_GetNameObject(m unsafe.Pointer) unsafe.Pointer {
	if m == nil {
		pyErrSetTypeError("PyModule_GetNameObject called with NULL")
		return nil
	}
	v := val.ArenaFromStub(m)
	if !v.IsModule() {
		pyErrSetTypeError("PyModule_GetNameObject argument must be module")
		return nil
	}
	return val.ArenaToStub(val.NewStringVal(v.AsModule().Name))
}

// PyCMethod_New creates a callable function/method object from a PyMethodDef.
// Handles METH_METHOD | METH_FASTCALL | METH_KEYWORDS in addition to standard flags.
func PyCMethod_New(ml unsafe.Pointer, self unsafe.Pointer, module unsafe.Pointer, cls unsafe.Pointer) unsafe.Pointer {
	if ml == nil {
		pyErrSetTypeError("PyCMethod_New called with NULL")
		return nil
	}
	namePtr := *(*unsafe.Pointer)(ml)
	methPtr := *(*unsafe.Pointer)(unsafe.Add(ml, 8))
	flags := *(*int32)(unsafe.Add(ml, 16))
	if flags&methMethod == 0 || cls == nil {
		return PyCFunction_NewEx(ml, self, module)
	}
	name := "pyfunc"
	if namePtr != nil {
		name = GoString(namePtr)
	}
	var selfStub unsafe.Pointer
	if self != nil {
		selfStub = self
	} else {
		selfStub = val.ArenaBorrowStub(val.NoneVal())
	}
	wrapper := func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		release := AcquireGIL(ctx)
		defer release()

		nkw := len(kwnames)
		npos := len(args) - nkw
		if npos < 0 {
			npos = len(args)
			nkw = 0
		}
		stubs := make([]uintptr, len(args))
		for i, a := range args {
			stubs[i] = cPtrAddr(val.ArenaBorrowStub(a))
		}
		var arrPtr unsafe.Pointer
		if len(stubs) > 0 {
			arrPtr = unsafe.Pointer(&stubs[0])
		}
		var kwTupleStub unsafe.Pointer
		if nkw > 0 {
			kwTupleStub = val.ArenaToStub(val.NewTupleVal(kwnames...))
		}
		var res unsafe.Pointer
		var rec any
		func() {
			defer func() { rec = recover() }()
			res = cCallPEP793Meth(methPtr, selfStub, cls, arrPtr, int64(npos), kwTupleStub)
		}()
		if rec != nil {
			if ev, ok := rec.(val.Value); ok {
				SetError(ev)
			} else {
				pyErrSetString(val.RuntimeErrorType, "C method raised")
			}
			return val.NoneVal()
		}
		if res == nil {
			if ctx != nil && ctx.HasException() {
				return val.NoneVal()
			}
			pyErrSetString(val.RuntimeErrorType, "C method returned NULL")
			return val.NoneVal()
		}
		return val.ArenaFromStub(res)
	}
	return val.ArenaToStub(val.NewModuleFuncVal(name, wrapper))
}

// PyDict_Size returns the number of items in dict p.
func PyDict_Size(p unsafe.Pointer) int64 {
	if p == nil {
		pyErrSetTypeError("PyDict_Size called with NULL")
		return -1
	}
	v := val.ArenaFromStub(p)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_Size argument must be dict")
		return -1
	}
	return int64(v.AsDict().Len())
}

// PyErr_GetRaisedException retrieves and clears the active exception.
func PyErr_GetRaisedException() unsafe.Pointer {
	if !HasError() {
		return nil
	}
	exc := ErrOccurred()
	ClearError()
	return val.ArenaToStub(exc)
}

// registerNativeExcCleanup retains a balanced GC cleanup for a KindNative
// exception stub whose +1 ref is owned by Go.
func registerNativeExcCleanup(stub unsafe.Pointer, v val.Value) {
	if stub == nil || v.HeaderPtr() == nil {
		return
	}
	arg := capsuleCleanupArg{stub: cPtrAddr(stub), obj: uintptr(unsafe.Pointer(v.HeaderPtr()))}
	runtime.AddCleanup(v.HeaderPtr(), func(a capsuleCleanupArg) {
		if val.ArenaStubMatchesValueAddr(cAddrPtr(a.stub), a.obj) {
			_Py_DecRef(cAddrPtr(a.stub))
		}
	}, arg)
}

// PyErr_SetRaisedException sets the active exception (stealing a reference).
func PyErr_SetRaisedException(exc unsafe.Pointer) {
	if exc == nil {
		ClearError()
		return
	}
	v := val.ArenaFromStub(exc)
	SetError(v)
	if v.Kind() == val.KindNative && val.ArenaTypeFromShadow(exc) == nil {
		registerNativeExcCleanup(exc, v)
		return
	}
	_Py_DecRef(exc)
}

// PyErr_GivenExceptionMatches reports whether err matches exc (type or tuple of types).
func PyErr_GivenExceptionMatches(err unsafe.Pointer, exc unsafe.Pointer) int32 {
	if err == nil || exc == nil {
		return 0
	}
	errType := val.ArenaTypeFromShadow(err)
	if errType == nil {
		errVal := val.ArenaFromStub(err)
		if errVal.IsType() {
			errType = errVal.AsType()
		} else {
			errType = errVal.Type()
		}
	}
	if errType == nil {
		return 0
	}
	return givenExcMatchesType(errType, exc)
}

func givenExcMatchesType(errType *val.PyType, exc unsafe.Pointer) int32 {
	if t := val.ArenaTypeFromShadow(exc); t != nil {
		if val.IsSubclass(errType, t) {
			return 1
		}
		return 0
	}
	excVal := val.ArenaFromStub(exc)
	if excVal.IsType() {
		if val.IsSubclass(errType, excVal.AsType()) {
			return 1
		}
		return 0
	}
	if excVal.IsTuple() {
		for _, item := range excVal.AsTuple().Items {
			if item.IsType() && val.IsSubclass(errType, item.AsType()) {
				return 1
			}
		}
	}
	return 0
}

// PyErr_NewExceptionWithDoc creates a new exception subclass.
func PyErr_NewExceptionWithDoc(namePtr unsafe.Pointer, docPtr unsafe.Pointer, basePtr unsafe.Pointer, dictPtr unsafe.Pointer) unsafe.Pointer {
	if namePtr == nil {
		pyErrSetTypeError("PyErr_NewExceptionWithDoc called with NULL name")
		return nil
	}
	fullName := GoString(namePtr)
	modName := ""
	typeName := fullName
	if idx := strings.LastIndex(fullName, "."); idx >= 0 {
		modName = fullName[:idx]
		typeName = fullName[idx+1:]
	}
	var baseTypes []*val.PyType
	if basePtr == nil {
		baseTypes = []*val.PyType{val.ExceptionType}
	} else if t := val.ArenaTypeFromShadow(basePtr); t != nil {
		baseTypes = []*val.PyType{t}
	} else {
		bv := val.ArenaFromStub(basePtr)
		switch {
		case bv.IsType():
			baseTypes = []*val.PyType{bv.AsType()}
		case bv.IsTuple():
			for _, elem := range bv.AsTuple().Items {
				if elem.IsType() {
					baseTypes = append(baseTypes, elem.AsType())
				}
			}
		}
	}
	if len(baseTypes) == 0 {
		baseTypes = []*val.PyType{val.ExceptionType}
	}
	var ns *val.PyDict
	if dictPtr != nil {
		dv := val.ArenaFromStub(dictPtr)
		if dv.IsDict() {
			ns = dv.AsDict()
		}
	}
	if ns == nil {
		ns = val.NewDictVal(4).AsDict()
	}
	if modName != "" {
		ns.Set(val.InternString("__module__"), val.NewStringVal(modName))
	}
	if docPtr != nil {
		ns.Set(val.InternString("__doc__"), val.NewStringVal(GoString(docPtr)))
	}
	t, err := val.NewType(typeName, baseTypes, ns)
	if err != nil {
		pyErrSetString(val.TypeErrorType, err.Error())
		return nil
	}
	return val.ArenaToStub(val.TypeVal(t))
}

// PyErr_PrintEx prints and clears the current exception to stderr.
func PyErr_PrintEx(setSysLastVars int32) {
	_ = setSysLastVars
	if !HasError() {
		return
	}
	exc := ErrOccurred()
	ClearError()
	fmt.Fprintf(os.Stderr, "%s\n", exc.String())
}

// PyErr_WriteUnraisable writes an unraisable exception message to stderr and clears the error.
func PyErr_WriteUnraisable(obj unsafe.Pointer) {
	if !HasError() {
		return
	}
	exc := ErrOccurred()
	ClearError()
	label := "<unknown>"
	if obj != nil {
		label = val.ArenaFromStub(obj).String()
	}
	fmt.Fprintf(os.Stderr, "Exception ignored in: %s\n%s\n", label, exc.String())
}

// PyException_GetTraceback returns the exception's __traceback__ (or None).
func PyException_GetTraceback(ex unsafe.Pointer) unsafe.Pointer {
	if ex == nil {
		return val.ArenaBorrowStub(val.NoneVal())
	}
	v := val.ArenaFromStub(ex)
	if v.IsInstance() {
		if tb, ok := v.AsInstance().GetAttr(val.InternString("__traceback__")); ok {
			return val.ArenaToStub(tb)
		}
	}
	return val.ArenaBorrowStub(val.NoneVal())
}

// PyTraceBack_Print is a minimal no-op returning 0.
func PyTraceBack_Print(v unsafe.Pointer, f unsafe.Pointer) int32 {
	_ = v
	_ = f
	return 0
}

// Py_GetConstantBorrowed returns borrowed references to PEP 758/3.13+ constant IDs (object.h:590-599).
func Py_GetConstantBorrowed(constantID uint32) unsafe.Pointer {
	switch constantID {
	case 0: // Py_CONSTANT_NONE
		return val.ArenaBorrowStub(val.NoneVal())
	case 1: // Py_CONSTANT_FALSE
		return val.ArenaBorrowStub(val.BoolVal(false))
	case 2: // Py_CONSTANT_TRUE
		return val.ArenaBorrowStub(val.BoolVal(true))
	case 3: // Py_CONSTANT_ELLIPSIS
		return val.ArenaBorrowStub(val.EllipsisVal())
	case 4: // Py_CONSTANT_NOT_IMPLEMENTED
		return val.ArenaBorrowStub(val.NotImplementedVal())
	case 5: // Py_CONSTANT_ZERO
		return val.ArenaBorrowStub(val.Int64Val(0))
	case 6: // Py_CONSTANT_ONE
		return val.ArenaBorrowStub(val.Int64Val(1))
	case 7: // Py_CONSTANT_EMPTY_STR
		return val.ArenaBorrowStub(val.NewStringVal(""))
	case 8: // Py_CONSTANT_EMPTY_BYTES
		return val.ArenaBorrowStub(val.NewBytesVal(nil))
	case 9: // Py_CONSTANT_EMPTY_TUPLE
		return val.ArenaBorrowStub(val.NewTupleVal())
	default:
		pyErrSetString(val.SystemErrorType, fmt.Sprintf("Py_GetConstantBorrowed: invalid constant_id %d", constantID))
		return nil
	}
}

// ImportFunc is registered by pkg/vm so PyImport_Import works inside C extensions.
var importFuncMu sync.RWMutex
var importFunc func(ctx *val.ExecContext, name string) (val.Value, error)

// SetImportFunc registers the VM import callback used by PyImport_Import.
func SetImportFunc(fn func(ctx *val.ExecContext, name string) (val.Value, error)) {
	importFuncMu.Lock()
	importFunc = fn
	importFuncMu.Unlock()
}

// PyImport_Import imports a module by Python string object name.
func PyImport_Import(nameObj unsafe.Pointer) unsafe.Pointer {
	if nameObj == nil {
		pyErrSetTypeError("PyImport_Import called with NULL")
		return nil
	}
	v := val.ArenaFromStub(nameObj)
	if !v.IsAnyString() {
		pyErrSetTypeError("PyImport_Import argument must be str")
		return nil
	}
	importFuncMu.RLock()
	fn := importFunc
	importFuncMu.RUnlock()
	if fn == nil {
		pyErrSetString(val.ImportErrorType, "import machinery unavailable")
		return nil
	}
	ctx := CurrentContext()
	var mod val.Value
	var impErr error
	var rec any
	func() {
		defer func() { rec = recover() }()
		mod, impErr = fn(ctx, v.AsString())
	}()
	if rec != nil {
		if v.AsString() == "_cffi_backend" {
			return newCffiBackendFallbackStub()
		}
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.ImportErrorType, "import failed for "+v.AsString())
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		if v.AsString() == "_cffi_backend" {
			ctx.ClearException()
			return newCffiBackendFallbackStub()
		}
		return nil
	}
	if impErr != nil {
		if v.AsString() == "_cffi_backend" {
			return newCffiBackendFallbackStub()
		}
		excType := val.ImportErrorType
		msg := impErr.Error()
		if strings.HasPrefix(msg, "ModuleNotFoundError:") && val.ModuleNotFoundErrorType != nil {
			excType = val.ModuleNotFoundErrorType
			msg = strings.TrimSpace(strings.TrimPrefix(msg, "ModuleNotFoundError:"))
		}
		pyErrSetString(excType, msg)
		return nil
	}
	nameStr := v.AsString()
	// If the import hook returned a non-module (e.g. None for an in-progress
	// or already-registered submodule), resolve it directly from sys.modules.
	if !mod.IsModule() {
		if leaf := PyImport_GetModule(nameObj); leaf != nil {
			return leaf
		}
		pyErrSetString(val.ImportErrorType, "No module named '"+nameStr+"'")
		return nil
	}
	// CPython's PyImport_Import("a.b.c") returns the leaf submodule, whereas
	// __import__("a.b.c") with empty fromlist returns the top-level package.
	if strings.ContainsRune(nameStr, '.') && mod.IsModule() && mod.AsModule().Name != nameStr {
		if leaf := PyImport_GetModule(nameObj); leaf != nil {
			return leaf
		}
		cur := mod
		parts := strings.Split(nameStr, ".")
		okSub := true
		for _, part := range parts[1:] {
			var next val.Value
			var subRec any
			func() {
				defer func() { subRec = recover() }()
				next = val.GetAttrCtx(ctx, cur, val.NewStringVal(part))
			}()
			if (subRec != nil || (ctx != nil && ctx.HasException())) && cur.IsModule() {
				if getattrFn, ok := cur.AsModule().Dict.Get(val.InternString("__getattr__")); ok && !getattrFn.IsNone() {
					if ctx != nil && ctx.HasException() {
						ctx.ClearException()
					}
					subRec = nil
					func() {
						defer func() { subRec = recover() }()
						next = ctx.Invoke1(getattrFn, val.NewStringVal(part))
					}()
				}
			}
			if subRec != nil || (ctx != nil && ctx.HasException()) {
				if ctx != nil && ctx.HasException() {
					ctx.ClearException()
				}
				okSub = false
				break
			}
			cur = next
		}
		if okSub {
			mod = cur
		}
	}
	return val.ArenaToStub(mod)
}

// newCffiBackendFallbackStub returns a scoped _cffi_backend stub module solely
// for C extensions (such as cryptography's _rust.abi3t-darwin.so Py_mod_exec)
// when loading the real _cffi_backend extension fails. It is never registered
// in sys.modules, so unrelated Python imports of _cffi_backend still fail.
func newCffiBackendFallbackStub() unsafe.Pointer {
	modVal := val.NewModuleVal("_cffi_backend", "")
	mod := modVal.AsModule()
	mod.Dict.Set(val.InternString("_init_cffi_1_0_external_module"),
		val.NewBuiltinFuncVal("_init_cffi_1_0_external_module", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			opensslMod := val.NewModuleVal("_openssl", "")
			return opensslMod
		}))
	return val.ArenaToStub(modVal)
}

// _Py_IncRef increments an object stub's refcount, preserving immortal sentinels.
func _Py_IncRef(o unsafe.Pointer) {
	if o == nil {
		return
	}
	rc := *(*int64)(o)
	if rc < val.ImmortalRefcnt {
		*(*int64)(o) = rc + 1
	}
}

// Py_DecRef decrements an object stub's refcount for cross-package bridge
// owners that retain a C payload stub directly.
func Py_DecRef(o unsafe.Pointer) { _Py_DecRef(o) }

// _Py_DecRef decrements an object stub's refcount, preserving immortal sentinels and calling _Py_Dealloc at 0.
func _Py_DecRef(o unsafe.Pointer) {
	if o == nil {
		return
	}
	rc := *(*int64)(o)
	if rc >= val.ImmortalRefcnt {
		return
	}
	rc--
	*(*int64)(o) = rc
	if rc <= 0 {
		_Py_Dealloc(o)
	}
}

// PyInterpreterState_Get returns a stable sentinel pointer for the single interpreter.
func PyInterpreterState_Get() unsafe.Pointer {
	if mainInterpreterFn != nil {
		return mainInterpreterFn()
	}
	return unsafe.Pointer(&mainInterpreterSentinel)
}

// PyInterpreterState_GetID returns 0 for the main interpreter.
func PyInterpreterState_GetID(interp unsafe.Pointer) int64 {
	_ = interp
	return 0
}

// Py_IsFinalizing reports whether the interpreter is shutting down (always 0 during runtime).
func Py_IsFinalizing() int32 { return 0 }

// Py_IsInitialized reports whether the interpreter is initialized (always 1 during runtime).
func Py_IsInitialized() int32 { return 1 }

// Py_TYPE returns the shadow PyTypeObject* for o.
func Py_TYPE(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		return nil
	}
	return PyObject_Type(o)
}

// Py_IS_TYPE reports whether o's exact type equals typePtr.
func Py_IS_TYPE(o unsafe.Pointer, typePtr unsafe.Pointer) int32 {
	if o == nil || typePtr == nil {
		return 0
	}
	actual := val.ArenaFromStub(o).Type()
	want := val.ArenaTypeFromShadow(typePtr)
	if actual == nil || want == nil {
		return 0
	}
	if actual == want {
		return 1
	}
	return 0
}

// PyLong_AsUnsignedLongLong converts a Python int stub to uint64.
func PyLong_AsUnsignedLongLong(o unsafe.Pointer) uint64 {
	if o == nil {
		pyErrSetTypeError("PyLong_AsUnsignedLongLong called with NULL")
		return math.MaxUint64
	}
	v := val.ArenaFromStub(o)
	if v.IsBool() {
		if v.AsBool() {
			return 1
		}
		return 0
	}
	if v.IsInt64() {
		i := v.AsInt64()
		if i < 0 {
			pyErrSetOverflow("can't convert negative int to unsigned")
			return math.MaxUint64
		}
		return uint64(i)
	}
	if v.Kind() == val.KindBigInt {
		bi := &v.AsBigInt().Val
		if bi.Sign() < 0 {
			pyErrSetOverflow("can't convert negative int to unsigned")
			return math.MaxUint64
		}
		if !bi.IsUint64() {
			pyErrSetOverflow("int too large to convert to C unsigned long long")
			return math.MaxUint64
		}
		return bi.Uint64()
	}
	pyErrSetTypeError("an integer is required")
	return math.MaxUint64
}

// PyNumber_Index converts an integer-like object to an exact int.
func PyNumber_Index(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyNumber_Index called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if v.IsBool() {
		if v.AsBool() {
			return val.ArenaToStub(val.Int64Val(1))
		}
		return val.ArenaToStub(val.Int64Val(0))
	}
	if v.IsInt64() || v.Kind() == val.KindBigInt {
		return val.ArenaToStub(v)
	}
	ctx := CurrentContext()
	t := v.Type()
	if t == nil {
		pyErrSetTypeError("object cannot be interpreted as an integer")
		return nil
	}
	idxFn, _, ok := t.LookupMRO(val.InternString("__index__"))
	if !ok {
		pyErrSetTypeError("object cannot be interpreted as an integer")
		return nil
	}
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = ctx.Invoke1(idxFn, v)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		}
		return nil
	}
	if HasError() {
		return nil
	}
	if res.IsNone() && !HasError() {
		return nil
	}
	return val.ArenaToStub(res)
}

type activeGetAttrFrame struct {
	obj  val.Value
	name val.Value
}

// activeGetAttrStack tracks active (obj, name) pairs inside a C type's
// tp_getattro slot. Because PyObject_GenericGetAttr in the abi3 shim forwards
// to PyObject_GetAttr, re-entering PyObject_GetAttr for the same (obj, name)
// must fall back to val.ObjectGetAttr instead of recursing infinitely.
// Guarded by the GIL.
var activeGetAttrStack []activeGetAttrFrame

func inActiveGetAttr(obj, name val.Value) bool {
	for _, f := range slices.Backward(activeGetAttrStack) {
		if f.obj == obj && (f.name == name || (f.name.IsAnyString() && name.IsAnyString() && f.name.AsString() == name.AsString())) {
			return true
		}
	}
	return false
}

// PyObject_GetAttr fetches attribute attrName (str object) from o.
func PyObject_GetAttr(o unsafe.Pointer, attrName unsafe.Pointer) unsafe.Pointer {
	if o == nil || attrName == nil {
		pyErrSetTypeError("PyObject_GetAttr called with NULL")
		return nil
	}
	ctx := CurrentContext()
	syncErrorFromTstate()
	v := val.ArenaFromStub(o)
	nv := val.ArenaFromStub(attrName)
	if !nv.IsAnyString() {
		pyErrSetTypeError("attribute name must be string")
		return nil
	}
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		if inActiveGetAttr(v, nv) {
			res = val.ObjectGetAttr(ctx, v, nv)
		} else {
			res = val.GetAttrCtx(ctx, v, nv)
		}
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.AttributeErrorType, "attribute error")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		if v.IsModule() && val.IsInstance(ctx.ActiveException, val.AttributeErrorType) {
			if getattrFn, ok := v.AsModule().Dict.Get(val.InternString("__getattr__")); ok && !getattrFn.IsNone() {
				ctx.ClearException()
				res = ctx.Invoke1(getattrFn, nv)
				if ctx.HasException() {
					return nil
				}
				st := val.ArenaToStub(res)
				syncMethodStub(st, res)
				return st
			}
		}
		return nil
	}
	st := val.ArenaToStub(res)
	syncMethodStub(st, res)
	return st
}

// PyObject_SetAttr sets attribute attrName (str object) on o to valPtr.
func PyObject_SetAttr(o unsafe.Pointer, attrName unsafe.Pointer, valPtr unsafe.Pointer) int32 {
	if o == nil || attrName == nil {
		pyErrSetTypeError("PyObject_SetAttr called with NULL")
		return -1
	}
	ctx := CurrentContext()
	syncErrorFromTstate()
	v := val.ArenaFromStub(o)
	nv := val.ArenaFromStub(attrName)
	if !nv.IsAnyString() {
		pyErrSetTypeError("attribute name must be string")
		return -1
	}
	if valPtr == nil {
		var rec any
		func() {
			defer func() { rec = recover() }()
			val.DelAttrCtx(ctx, v, nv)
		}()
		if rec != nil {
			pyErrSetString(val.RuntimeErrorType, "PyObject_SetAttr(del) panic")
			return -1
		}
		if ctx != nil && ctx.HasException() {
			return -1
		}
		return 0
	}
	newVal := val.ArenaFromStub(valPtr)
	val.ArenaOwnActivate(v)
	var rec any
	func() {
		defer func() { rec = recover() }()
		val.SetAttrCtx(ctx, v, nv, newVal)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		}
		return -1
	}
	if ctx != nil && ctx.HasException() {
		return -1
	}
	return 0
}

// PyObject_SetItem executes o[key] = v.
func PyObject_SetItem(o unsafe.Pointer, key unsafe.Pointer, valPtr unsafe.Pointer) int32 {
	if o == nil || key == nil || valPtr == nil {
		pyErrSetTypeError("PyObject_SetItem called with NULL")
		return -1
	}
	ctx := CurrentContext()
	obj := val.ArenaFromStub(o)
	k := val.ArenaFromStub(key)
	v := val.ArenaFromStub(valPtr)
	if obj.IsDict() && obj.Type() == val.DictType {
		val.ArenaOwnActivate(obj)
		obj.AsDict().Set(k, v)
		return 0
	}
	t := obj.Type()
	if t == nil {
		pyErrSetTypeError("object does not support item assignment")
		return -1
	}
	fn, _, ok := t.LookupMRO(val.InternString("__setitem__"))
	if !ok {
		pyErrSetTypeError("object does not support item assignment")
		return -1
	}
	var rec any
	func() {
		defer func() { rec = recover() }()
		_ = ctx.Invoke3(fn, obj, k, v)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		}
		return -1
	}
	if HasError() {
		return -1
	}
	return 0
}

// PyObject_VectorcallMethod looks up method name on args[0] (self) and calls it.
// Masks PY_VECTORCALL_ARGUMENTS_OFFSET out of nargsf.
func PyObject_VectorcallMethod(nameObj unsafe.Pointer, argsPtr unsafe.Pointer, nargsf uint64, kwnamesPtr unsafe.Pointer) unsafe.Pointer {
	if nameObj == nil || argsPtr == nil {
		pyErrSetTypeError("PyObject_VectorcallMethod called with NULL")
		return nil
	}
	nargs := int(nargsf &^ pyVectorcallArgumentsOffset)
	if nargs < 1 {
		pyErrSetTypeError("PyObject_VectorcallMethod requires at least self")
		return nil
	}
	ctx := CurrentContext()
	syncErrorFromTstate()
	nv := val.ArenaFromStub(nameObj)
	selfPtr := *(*unsafe.Pointer)(argsPtr)
	selfVal := val.ArenaFromStub(selfPtr)

	var kwnames []val.Value
	if kwnamesPtr != nil {
		kwv := val.ArenaFromStub(kwnamesPtr)
		if kwv.IsTuple() {
			kwnames = kwv.AsTuple().Items
		}
	}
	totalArgs := nargs - 1 + len(kwnames)
	callArgs := make([]val.Value, totalArgs)
	for i := range totalArgs {
		ap := *(*unsafe.Pointer)(unsafe.Add(argsPtr, (i+1)*int(unsafe.Sizeof(uintptr(0)))))
		callArgs[i] = val.ArenaFromStub(ap)
	}

	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		meth := val.GetAttrCtx(ctx, selfVal, nv)
		if ctx != nil && ctx.HasException() {
			return
		}
		res = ctx.Call(meth, callArgs, kwnames)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.RuntimeErrorType, "vectorcall method raised")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	return val.ArenaToStub(res)
}

// PyObject_Repr returns repr(o) as a new string stub.
func PyObject_Repr(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		return val.ArenaToStub(val.NewStringVal("<NULL>"))
	}
	ctx := CurrentContext()
	syncErrorFromTstate()
	v := val.ArenaFromStub(o)
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		if ctx != nil && v.IsInstance() {
			if t := v.Type(); t != nil {
				if fn, _, ok := t.LookupMRO(val.InternString("__repr__")); ok {
					res = ctx.Invoke1(fn, v)
					return
				}
			}
		}
		res = val.FormatValueCtx(ctx, v, "", 'r')
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		}
		return nil
	}
	if HasError() {
		return nil
	}
	return val.ArenaToStub(res)
}

// PyObject_Str returns str(o) as a new string stub.
func PyObject_Str(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		return val.ArenaToStub(val.NewStringVal("<NULL>"))
	}
	ctx := CurrentContext()
	syncErrorFromTstate()
	v := val.ArenaFromStub(o)
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = val.FormatValueCtx(ctx, v, "", 's')
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		}
		return nil
	}
	if HasError() {
		return nil
	}
	return val.ArenaToStub(res)
}

// PyType_GetFlags returns tp_flags for typePtr.
func PyType_GetFlags(typePtr unsafe.Pointer) uint64 {
	if typePtr == nil {
		return 0
	}
	// Read tp_flags stored at offset 168 in the shadow/shim type block.
	return *(*uint64)(unsafe.Add(typePtr, 168))
}

// PyType_GetModuleName returns the type's __module__ string.
func PyType_GetModuleName(typePtr unsafe.Pointer) unsafe.Pointer {
	t := val.ArenaTypeFromShadow(typePtr)
	if t == nil {
		pyErrSetTypeError("PyType_GetModuleName argument must be type")
		return nil
	}
	if t.Dict != nil {
		if mv, ok := t.Dict.Get(val.InternString("__module__")); ok && mv.IsAnyString() {
			return val.ArenaToStub(mv)
		}
	}
	return val.ArenaToStub(val.NewStringVal("builtins"))
}

// PyType_GetName returns the type's __name__ string.
func PyType_GetName(typePtr unsafe.Pointer) unsafe.Pointer {
	t := val.ArenaTypeFromShadow(typePtr)
	if t == nil {
		pyErrSetTypeError("PyType_GetName argument must be type")
		return nil
	}
	return val.ArenaToStub(val.NewStringVal(t.Name))
}

// PyType_GetQualName returns the type's __qualname__ string.
func PyType_GetQualName(typePtr unsafe.Pointer) unsafe.Pointer {
	t := val.ArenaTypeFromShadow(typePtr)
	if t == nil {
		pyErrSetTypeError("PyType_GetQualName argument must be type")
		return nil
	}
	if t.Dict != nil {
		if qv, ok := t.Dict.Get(val.InternString("__qualname__")); ok && qv.IsAnyString() {
			return val.ArenaToStub(qv)
		}
	}
	return val.ArenaToStub(val.NewStringVal(t.Name))
}

// PyType_GetSlot returns a slot pointer for a type object.
func PyType_GetSlot(typePtr unsafe.Pointer, slot int32) unsafe.Pointer {
	if typePtr == nil {
		return nil
	}
	ensureGenericTpCallbacks()
	var off int
	switch slot {
	case slot_tp_dealloc:
		off = 48
	case slot_tp_init:
		off = 296
	case slot_tp_alloc:
		off = 304
	case slot_tp_new:
		off = 312
	case slot_tp_free:
		off = 320
	default:
		return nil
	}
	if p := *(*unsafe.Pointer)(unsafe.Add(typePtr, off)); p != nil {
		return p
	}
	var cb uintptr
	switch slot {
	case slot_tp_new:
		cb = genericTpNewCb
	case slot_tp_alloc:
		cb = genericTpAllocCb
	case slot_tp_free:
		cb = genericTpFreeCb
	case slot_tp_init:
		cb = genericTpInitCb
	case slot_tp_dealloc:
		cb = genericTpDeallocCb
	default:
		return nil
	}
	return *(*unsafe.Pointer)(unsafe.Pointer(&cb))
}

// PyUnicode_AsEncodedString encodes a str object into bytes.
func PyUnicode_AsEncodedString(unicode unsafe.Pointer, encodingPtr unsafe.Pointer, errorsPtr unsafe.Pointer) unsafe.Pointer {
	if unicode == nil {
		pyErrSetTypeError("PyUnicode_AsEncodedString called with NULL")
		return nil
	}
	v := val.ArenaFromStub(unicode)
	if !v.IsAnyString() {
		pyErrSetTypeError("PyUnicode_AsEncodedString argument must be str")
		return nil
	}
	enc := "utf-8"
	if encodingPtr != nil {
		enc = strings.ToLower(GoString(encodingPtr))
	}
	_ = errorsPtr
	switch enc {
	case "utf-8", "utf8", "utf_8", "ascii", "latin-1", "latin1", "iso-8859-1":
		return val.ArenaToStub(val.NewBytesVal([]byte(v.AsString())))
	default:
		pyErrSetString(val.ValueErrorType, "unsupported encoding: "+enc)
		return nil
	}
}

// PyUnicodeDecodeError_Create creates a UnicodeDecodeError instance.
func PyUnicodeDecodeError_Create(encodingPtr unsafe.Pointer, objectPtr unsafe.Pointer, length int64, start int64, end int64, reasonPtr unsafe.Pointer) unsafe.Pointer {
	enc := GoString(encodingPtr)
	reason := GoString(reasonPtr)
	var data []byte
	if objectPtr != nil && length > 0 {
		data = GoBytes(objectPtr, length)
	}
	excType := val.UnicodeDecodeErrorType
	if excType == nil {
		excType = val.ValueErrorType
	}
	inst := val.NewException(excType, reason)
	inst.AsInstance().SetAttr(val.InternString("encoding"), val.NewStringVal(enc))
	inst.AsInstance().SetAttr(val.InternString("object"), val.NewBytesVal(data))
	inst.AsInstance().SetAttr(val.InternString("start"), val.Int64Val(start))
	inst.AsInstance().SetAttr(val.InternString("end"), val.Int64Val(end))
	inst.AsInstance().SetAttr(val.InternString("reason"), val.NewStringVal(reason))
	return val.ArenaToStub(inst)
}

// PyUnicode_EqualToUTF8AndSize reports whether unicode equals the UTF-8 byte sequence [str, str+size).
func PyUnicode_EqualToUTF8AndSize(unicode unsafe.Pointer, strPtr unsafe.Pointer, size int64) int32 {
	if unicode == nil || strPtr == nil || size < 0 {
		return 0
	}
	v := val.ArenaFromStub(unicode)
	if !v.IsAnyString() {
		return 0
	}
	s := v.AsString()
	if int64(len(s)) != size {
		return 0
	}
	if size == 0 {
		return 1
	}
	b := GoBytes(strPtr, size)
	if string(b) == s {
		return 1
	}
	return 0
}

// PyUnicode_InternInPlace replaces *stringPtr with an interned string stub.
func PyUnicode_InternInPlace(stringPtr unsafe.Pointer) {
	if stringPtr == nil {
		return
	}
	sp := *(*unsafe.Pointer)(stringPtr)
	if sp == nil {
		return
	}
	v := val.ArenaFromStub(sp)
	if !v.IsAnyString() {
		return
	}
	interned := val.InternString(v.AsString())
	storeCPtr(stringPtr, val.ArenaToStub(interned))
}
