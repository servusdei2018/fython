package capi

import (
	"errors"
	"strings"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

type contractContextVar struct {
	Header     val.ObjectHeader
	Default    val.Value
	HasDefault bool
	Value      val.Value
	HasValue   bool
}

func contractContextVarModule() val.Value {
	typ := val.MustNewType("ContractContextVar", []*val.PyType{val.ObjectType}, nil)
	typ.Dict.Set(val.InternString("get"), val.NewBuiltinFuncVal("get", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		obj := (*contractContextVar)(unsafe.Pointer(args[0].HeaderPtr()))
		if len(args) >= 2 {
			if obj.HasValue {
				return obj.Value
			}
			return args[1]
		}
		if obj.HasValue {
			return obj.Value
		}
		if obj.HasDefault {
			return obj.Default
		}
		ctx.Raise(val.NewException(val.LookupErrorType, "unset"))
		return val.NoneVal()
	}))
	typ.Dict.Set(val.InternString("set"), val.NewBuiltinFuncVal("set", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		obj := (*contractContextVar)(unsafe.Pointer(args[0].HeaderPtr()))
		obj.Value = args[1]
		obj.HasValue = true
		return val.NewStringVal("token")
	}))
	constructor := val.NewBuiltinFuncVal("ContextVar", func(ctx *val.ExecContext, _ val.Value, args []val.Value, names []val.Value) val.Value {
		obj := &contractContextVar{
			Header:  val.ObjectHeader{Kind: val.KindNative, Type: typ},
			Default: val.NoneVal(),
		}
		if len(names) > 0 {
			obj.Default = args[len(args)-len(names)]
			obj.HasDefault = true
		} else if len(args) > 1 {
			obj.Default = args[1]
			obj.HasDefault = true
		}
		return val.ObjectVal(&obj.Header)
	})
	module := val.NewModuleVal("_contextvars", "")
	module.AsModule().Dict.Set(val.InternString("ContextVar"), constructor)
	return module
}

func setupContextVarContract(t *testing.T) {
	t.Helper()
	module := contractContextVarModule()
	importFuncMu.Lock()
	oldImport := importFunc
	importFunc = func(_ *val.ExecContext, name string) (val.Value, error) {
		if name != "_contextvars" {
			return val.NoneVal(), errors.New("unexpected module " + name)
		}
		return module, nil
	}
	importFuncMu.Unlock()
	t.Cleanup(func() {
		importFuncMu.Lock()
		importFunc = oldImport
		importFuncMu.Unlock()
	})
	EnableGIL()
	release := AcquireGIL(&val.ExecContext{})
	t.Cleanup(release)
	PyErr_Clear()
}

func TestContextVarContractZeroLeak(t *testing.T) {
	setupContextVarContract(t)
	arena := val.GetDefaultArena()

	// Initialize lazy imports and type metadata before measuring live objects.
	warm := PyContextVar_New(CString("warm"), nil)
	if warm == nil {
		t.Fatal("warm PyContextVar_New failed")
	}
	_Py_DecRef(warm)
	PyErr_Clear()
	h0, c0, r0 := arena.LiveCounts()

	var owned []unsafe.Pointer
	cleanup := func() {
		for _, stub := range owned {
			_Py_DecRef(stub)
		}
		owned = nil
		PyErr_Clear()
	}
	defer cleanup()

	varStub := PyContextVar_New(CString("contract"), nil)
	if varStub == nil {
		t.Fatal("PyContextVar_New failed")
	}
	owned = append(owned, varStub)
	defaultStub := val.ArenaToStub(val.NewStringVal("default"))
	owned = append(owned, defaultStub)

	var out unsafe.Pointer
	if rc := PyContextVar_Get(varStub, nil, unsafe.Pointer(&out)); rc != 0 || out != nil {
		t.Fatalf("unset get rc=%d out=%p, want 0/NULL", rc, out)
	}
	if rc := PyContextVar_Get(varStub, defaultStub, unsafe.Pointer(&out)); rc != 0 || out != defaultStub {
		t.Fatalf("explicit default rc=%d out=%p, want default %p", rc, out, defaultStub)
	}
	_Py_DecRef(out)

	valueStub := val.ArenaToStub(val.NewStringVal("stored"))
	owned = append(owned, valueStub)
	token := PyContextVar_Set(varStub, valueStub)
	if token == nil {
		t.Fatal("PyContextVar_Set failed")
	}
	_Py_DecRef(token)
	if rc := PyContextVar_Get(varStub, nil, unsafe.Pointer(&out)); rc != 0 || out == nil {
		t.Fatalf("stored get rc=%d out=%p", rc, out)
	}
	if got := val.ArenaFromStub(out).AsString(); got != "stored" {
		t.Fatalf("stored get = %q, want stored", got)
	}
	_Py_DecRef(out)

	defaultVar := PyContextVar_New(CString("with_default"), defaultStub)
	if defaultVar == nil {
		t.Fatal("PyContextVar_New with default failed")
	}
	owned = append(owned, defaultVar)
	if rc := PyContextVar_Get(defaultVar, nil, unsafe.Pointer(&out)); rc != 0 || out != defaultStub {
		t.Fatalf("variable default rc=%d out=%p, want %p", rc, out, defaultStub)
	}
	_Py_DecRef(out)
	explicitStub := val.ArenaToStub(val.NewStringVal("explicit"))
	owned = append(owned, explicitStub)
	if rc := PyContextVar_Get(defaultVar, explicitStub, unsafe.Pointer(&out)); rc != 0 || out != explicitStub {
		t.Fatalf("explicit default precedence rc=%d out=%p, want %p", rc, out, explicitStub)
	}
	_Py_DecRef(out)
	token = PyContextVar_Set(defaultVar, valueStub)
	if token == nil {
		t.Fatal("PyContextVar_Set with explicit default failed")
	}
	_Py_DecRef(token)
	if rc := PyContextVar_Get(defaultVar, explicitStub, unsafe.Pointer(&out)); rc != 0 || out == nil || val.ArenaFromStub(out).AsString() != "stored" {
		t.Fatalf("stored value with explicit default rc=%d out=%p", rc, out)
	}
	_Py_DecRef(out)

	cleanup()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("contextvar arena counts changed: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestVectorcallCallContractZeroLeak(t *testing.T) {
	EnableGIL()
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	PyErr_Clear()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	fn := val.NewBuiltinFuncVal("contract_add", func(ctx *val.ExecContext, _ val.Value, args []val.Value, names []val.Value) val.Value {
		positional := args
		if len(names) > 0 {
			positional = args[:len(args)-len(names)]
		}
		var total int64
		for _, arg := range positional {
			total += arg.AsInt64()
		}
		for i, name := range names {
			if name.AsString() == "scale" {
				total *= args[len(positional)+i].AsInt64()
			}
		}
		return val.Int64Val(total)
	})
	fnStub := val.ArenaToStub(fn)
	tupleStub := val.ArenaToStub(val.NewTupleVal(val.Int64Val(2), val.Int64Val(3)))
	dict := val.NewDictVal(1).AsDict()
	dict.Set(val.InternString("scale"), val.Int64Val(4))
	dictStub := val.ArenaToStub(val.DictVal(dict))
	var plain unsafe.Pointer
	defer func() {
		_Py_DecRef(fnStub)
		_Py_DecRef(tupleStub)
		_Py_DecRef(dictStub)
		if plain != nil {
			_Py_DecRef(plain)
		}
		PyErr_Clear()
	}()

	result := PyVectorcall_Call(fnStub, tupleStub, dictStub)
	if result == nil {
		t.Fatal("PyVectorcall_Call failed")
	}
	if got := PyLong_AsLong(result); got != 20 {
		t.Fatalf("vectorcall result = %d, want 20", got)
	}
	_Py_DecRef(result)

	plain = val.ArenaToStub(val.NewCInstanceVal(val.ObjectType))
	if result := PyVectorcall_Call(plain, nil, nil); result != nil {
		_Py_DecRef(result)
		t.Fatal("non-vectorcallable object unexpectedly succeeded")
	}
	if !HasError() {
		t.Fatal("non-vectorcallable object did not set an exception")
	}
	exc := ErrOccurred()
	if exc.Type() != val.TypeErrorType {
		t.Fatalf("unexpected exception type %v", exc.Type())
	}
	instance := exc.AsInstanceChecked()
	if instance == nil {
		t.Fatalf("vectorcall exception is not an instance: %v", exc)
	}
	args, ok := val.ExceptionArgs(instance)
	if !ok || !args.IsTuple() || len(args.AsTuple().Items) != 1 {
		t.Fatalf("vectorcall exception args = %v, want one message", args)
	}
	message := args.AsTuple().Items[0]
	if !message.IsAnyString() || !strings.Contains(message.AsString(), "does not support vectorcall") {
		t.Fatalf("vectorcall error = %q", message.String())
	}
	PyErr_Clear()

	// Release the test references and clear the pointers so deferred cleanup
	// does not release them again.
	_Py_DecRef(fnStub)
	_Py_DecRef(tupleStub)
	_Py_DecRef(dictStub)
	_Py_DecRef(plain)
	fnStub, tupleStub, dictStub, plain = nil, nil, nil, nil
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("vectorcall arena counts changed: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestInterpreterDescriptorAndVariableObjectContracts(t *testing.T) {
	handle := foundationOpenShim(t)
	foundationWarmup()
	var mainInterp func() unsafe.Pointer
	var getInterp func() unsafe.Pointer
	var threadInterp func(unsafe.Pointer) unsafe.Pointer
	var threadState func() unsafe.Pointer
	foundationBind(t, handle, "PyInterpreterState_Main", &mainInterp)
	foundationBind(t, handle, "PyInterpreterState_Get", &getInterp)
	foundationBind(t, handle, "PyThreadState_GetInterpreter", &threadInterp)
	foundationBind(t, handle, "PyThreadState_Get", &threadState)
	main := mainInterp()
	if main == nil || getInterp() != main || threadInterp(nil) != main {
		t.Fatalf("interpreter sentinels differ: main=%p get=%p thread=%p", main, getInterp(), threadInterp(nil))
	}
	if got := PyInterpreterState_Get(); got != main {
		t.Fatalf("Go interpreter sentinel = %p, want %p", got, main)
	}
	tstate := threadState()
	if got := *(*unsafe.Pointer)(unsafe.Add(tstate, 16)); got != main {
		t.Fatalf("dummy tstate interp = %p, want %p", got, main)
	}

	for name, typ := range map[string]*val.PyType{
		"PyGetSetDescr_Type": getGetSetDescrShimType(),
		"PyMemberDescr_Type": getMemberDescrShimType(),
	} {
		address, err := dynload.Sym(handle, name)
		if err != nil || address == 0 {
			t.Fatalf("missing %s: %v", name, err)
		}
		ptr := *(*unsafe.Pointer)(unsafe.Pointer(&address))
		if got := *(*int64)(unsafe.Add(ptr, 32)); got != 48 {
			t.Fatalf("%s basicsize = %d, want 48", name, got)
		}
		if val.ArenaTypeFromShadow(ptr) != typ {
			t.Fatalf("%s is not aliased to its descriptor type", name)
		}
	}

	var initVar func(unsafe.Pointer, unsafe.Pointer, int64) unsafe.Pointer
	var newVar func(unsafe.Pointer, int64) unsafe.Pointer
	foundationBind(t, handle, "PyObject_InitVar", &initVar)
	foundationBind(t, handle, "_PyObject_NewVar", &newVar)
	typ := val.MustNewType("ContractVarObject", []*val.PyType{val.ObjectType}, nil)
	typ.Basicsize = 24
	typ.Native = &val.NativeTypeInfo{}
	typ.RefreshInstanceFlags()
	typeStub := val.ArenaToStub(val.TypeVal(typ))
	defer func() { _Py_DecRef(typeStub) }()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()
	obj := val.ArenaToStub(val.NewCInstanceVal(typ))
	if got := initVar(obj, typeStub, 5); got != obj {
		t.Fatalf("PyObject_InitVar returned %p, want %p", got, obj)
	}
	if got := *(*int64)(unsafe.Add(obj, 16)); got != 5 {
		t.Fatalf("PyObject_InitVar ob_size = %d, want 5", got)
	}
	_Py_DecRef(obj)
	newObj := newVar(typeStub, 3)
	if newObj == nil {
		t.Fatal("_PyObject_NewVar failed")
	}
	if got := *(*int64)(unsafe.Add(newObj, 16)); got != 3 {
		t.Fatalf("_PyObject_NewVar ob_size = %d, want 3", got)
	}
	_Py_DecRef(newObj)
	if got := newVar(typeStub, -1); got != nil {
		_Py_DecRef(got)
		t.Fatal("negative _PyObject_NewVar size succeeded")
	}
	PyErr_Clear()
	_Py_DecRef(typeStub)
	typeStub = nil
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("variable-object arena counts changed: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestUniqueReferencedTemporaryConservativeZeroLeak(t *testing.T) {
	EnableGIL()
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	PyErr_Clear()
	warm := PyLong_FromLong(0)
	_Py_DecRef(warm)
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	obj := PyLong_FromLong(7)
	if obj == nil {
		t.Fatal("PyLong_FromLong failed")
	}
	if got := PyUnstable_Object_IsUniqueReferencedTemporary(obj); got != 0 {
		_Py_DecRef(obj)
		t.Fatalf("unique-temporary result = %d, want conservative 0", got)
	}
	if got := PyUnstable_Object_IsUniqueReferencedTemporary(nil); got != 0 {
		_Py_DecRef(obj)
		t.Fatalf("NULL unique-temporary result = %d, want conservative 0", got)
	}
	_Py_DecRef(obj)
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("unique-temporary arena counts changed: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestSectionCSymbolsPresent(t *testing.T) {
	handle := foundationOpenShim(t)
	for _, name := range []string{
		"PyArg_VaParseTupleAndKeywords", "PyContextVar_New", "PyContextVar_Get",
		"PyContextVar_Set", "PyVectorcall_Call", "PyUnstable_Object_IsUniqueReferencedTemporary",
		"PyObject_InitVar", "_PyObject_NewVar", "PyInterpreterState_Main",
		"PyGetSetDescr_Type", "PyMemberDescr_Type",
	} {
		address, err := dynload.Sym(handle, name)
		if err != nil || address == 0 {
			t.Errorf("symbol %s missing: %v", name, err)
		}
	}
}
