package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

func TestOPCallNativeTypeUsesConstructorNotInstanceTpCall(t *testing.T) {
	// Static native type (FlagHeapType == 0, Native != nil) that defines
	// instance __call__ (TpCall). Calling the type via OP_CALL must route
	// through TypeType.Slots.TpCall (__new__/__init__), never invoking the
	// instance TpCall directly on the type object.
	callableType := val.MustNewType("NativeCallable", []*val.PyType{val.ObjectType}, nil)
	callableType.Native = &val.NativeTypeInfo{}
	callableType.Flags &^= val.FlagHeapType
	calledOnType := false
	calledOnInst := false
	callableType.Slots.TpCall = func(ctx *val.ExecContext, self val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if self.IsType() {
			calledOnType = true
			ctx.Raise(val.NewException(val.TypeErrorType, "instance TpCall invoked on type object"))
			return val.NoneVal()
		}
		calledOnInst = true
		return val.Int64Val(42)
	}
	callableType.Dict.Set(val.DunderCall, val.NewBuiltinFuncVal("__call__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if args[0].IsType() {
			calledOnType = true
			ctx.Raise(val.NewException(val.TypeErrorType, "instance __call__ invoked on type object"))
			return val.NoneVal()
		}
		calledOnInst = true
		return val.Int64Val(42)
	}))

	e := vm.NewEngine()
	e.SetCompileHook(compiler.CompileSource)
	v := e.AcquireVM()
	defer e.ReleaseVM(v)
	v.SetGlobal("NativeCallable", val.TypeVal(callableType))

	code := `
f = NativeCallable
obj = f()
assert type(obj) is NativeCallable
assert obj() == 42
def make(cls):
    return cls()
obj2 = make(f)
assert type(obj2) is NativeCallable
assert obj2() == 42
`
	co, err := compiler.CompileSourceWithFilename([]byte(code), "<native_tpcall>")
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	v.RunCode(co)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		t.Fatalf("unhandled exception: %s", v.FormatException(exc))
	}
	if calledOnType {
		t.Fatal("OP_CALL invoked instance TpCall directly on type object")
	}
	if !calledOnInst {
		t.Fatal("instance call did not invoke TpCall")
	}
}
