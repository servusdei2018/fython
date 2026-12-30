//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestCvmTypeIdentityAndCExtBaseGuardZeroLeak(t *testing.T) {
	v := NewVM()

	// Verify goTypeForCvmType maps complex and bytes to their Go builtin types
	// when crossing the CVM -> Go boundary.
	var gotComplex, gotBytes *val.PyType
	capture := val.NewBuiltinFuncVal("capture_types", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 2 {
			t.Fatalf("capture_types got %d args, want 2", len(args))
		}
		if args[0].IsType() {
			gotComplex = args[0].AsType()
		}
		if args[1].IsType() {
			gotBytes = args[1].AsType()
		}
		return val.NoneVal()
	})
	if err := v.SetGlobal("capture_types", capture); err != nil {
		v.Close()
		t.Fatalf("SetGlobal capture_types: %v", err)
	}

	// Build a Go builtin-style type with Basicsize > 16 and InstanceAlloc != nil:
	// RefreshInstanceFlags and cExtBaseForCvmType must NOT treat it as a C-extension base.
	builtinAllocType, err := val.NewType("BuiltinAllocSample", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		v.Close()
		t.Fatalf("NewType BuiltinAllocSample: %v", err)
	}
	builtinAllocType.Basicsize = 64
	builtinAllocType.InstanceAlloc = func(tp *val.PyType) val.Value {
		inst := val.NewInstanceOfType(val.ObjectType)
		inst.AsInstance().Header.Type = tp
		return inst
	}
	builtinAllocType.RefreshInstanceFlags()
	if (builtinAllocType.Flags & val.FlagHasCExtBase) != 0 {
		v.Close()
		t.Fatalf("builtinAllocType unexpectedly got FlagHasCExtBase")
	}

	// Build a true C-extension base with Basicsize > 16 and InstanceAlloc == nil:
	// RefreshInstanceFlags MUST mark it with FlagHasCExtBase.
	cextType, err := val.NewType("CExtBaseSample", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		v.Close()
		t.Fatalf("NewType CExtBaseSample: %v", err)
	}
	cextType.Basicsize = 64
	cextType.RefreshInstanceFlags()
	if (cextType.Flags & val.FlagHasCExtBase) == 0 {
		v.Close()
		t.Fatalf("cextType expected FlagHasCExtBase")
	}

	var gotBuiltinInstType, gotCExtInstType *val.PyType
	checkInst := val.NewBuiltinFuncVal("check_inst", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 2 {
			t.Fatalf("check_inst got %d args, want 2", len(args))
		}
		gotBuiltinInstType = args[0].Type()
		gotCExtInstType = args[1].Type()
		return val.NoneVal()
	})
	if err := v.SetGlobal("BuiltinAllocSample", val.TypeVal(builtinAllocType)); err != nil {
		v.Close()
		t.Fatalf("SetGlobal BuiltinAllocSample: %v", err)
	}
	if err := v.SetGlobal("CExtBaseSample", val.TypeVal(cextType)); err != nil {
		v.Close()
		t.Fatalf("SetGlobal CExtBaseSample: %v", err)
	}
	if err := v.SetGlobal("check_inst", checkInst); err != nil {
		v.Close()
		t.Fatalf("SetGlobal check_inst: %v", err)
	}

	execPy(t, v, `
capture_types(complex, bytes)

class SubBuiltinAlloc(BuiltinAllocSample):
    pass

class SubCExt(CExtBaseSample):
    pass

a = SubBuiltinAlloc()
b = SubCExt()
check_inst(a, b)
ok_a = isinstance(a, BuiltinAllocSample)
ok_b = isinstance(b, CExtBaseSample)
`)

	if gotComplex != val.ComplexType {
		v.Close()
		t.Fatalf("complex bridged to %v, want %v", gotComplex, val.ComplexType)
	}
	if gotBytes != val.BytesType {
		v.Close()
		t.Fatalf("bytes bridged to %v, want %v", gotBytes, val.BytesType)
	}
	if gotBuiltinInstType == nil || (gotBuiltinInstType.Flags&val.FlagHasCExtBase) != 0 {
		v.Close()
		t.Fatalf("SubBuiltinAlloc unexpectedly marked FlagHasCExtBase: %v", gotBuiltinInstType)
	}
	if gotCExtInstType == nil || (gotCExtInstType.Flags&val.FlagHasCExtBase) == 0 {
		v.Close()
		t.Fatalf("SubCExt missing FlagHasCExtBase: %v", gotCExtInstType)
	}

	for _, name := range []string{"ok_a", "ok_b"} {
		h, ok := v.GetGlobal(name)
		if !ok {
			v.Close()
			t.Fatalf("missing global %s", name)
		}
		got := h.ToGo()
		h.Release()
		if got != true {
			v.Close()
			t.Fatalf("%s = %#v, want true", name, got)
		}
	}

	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
