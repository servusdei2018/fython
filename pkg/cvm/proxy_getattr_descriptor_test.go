//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestProxyGetAttrGoDescriptorOverrideZeroLeak(t *testing.T) {
	_ = val.ArenaBorrowStub(val.NoneVal())
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	v := NewVM()

	// Synthetic Go C-extension base type whose __new__ returns a CInstance
	// typed as the caller's mirrored subclass, matching Cython/C-ext subclass
	// allocation.
	baseType := val.MustNewType("SynGetAttrBase", []*val.PyType{val.ObjectType}, val.NewDictVal(2).AsDict())
	baseType.Basicsize = 16
	baseType.RefreshInstanceFlags()
	baseType.Dict.Set(val.InternString("__new__"), val.NewBuiltinFuncVal("SynGetAttrBase.__new__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			val.RaiseTypeError(ctx, "__new__ expects a type")
			return val.NoneVal()
		}
		return val.NewCInstanceVal(args[0].AsType())
	}))

	// Synthetic Go-side descriptor type (like Cython's CachedProperty) with
	// TpDescrGet so it crosses into CVM as CVM_OBJ_GO_PROXY.
	descrType := val.MustNewType("SynGoDescr", []*val.PyType{val.ObjectType}, val.NewDictVal(2).AsDict())
	descrType.Slots.TpDescrGet = func(ctx *val.ExecContext, descr, obj val.Value, owner *val.PyType) val.Value {
		if obj.IsUnbound() || obj.IsNone() {
			return descr
		}
		if ci := obj.AsCInstance(); ci != nil && ci.Dict != nil {
			if cached, ok := ci.Dict.Get(val.InternString("_cached_shape")); ok {
				return cached
			}
		}
		res := val.NewTupleVal(val.Int64Val(1), val.Int64Val(2))
		if ci := obj.AsCInstance(); ci != nil {
			if ci.Dict == nil {
				ci.Dict = val.NewDictVal(4).AsDict()
			}
			ci.Dict.Set(val.InternString("_cached_shape"), res)
		}
		return res
	}
	descrType.Dict.Set(val.InternString("__new__"), val.NewBuiltinFuncVal("SynGoDescr.__new__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			val.RaiseTypeError(ctx, "__new__ expects a type")
			return val.NoneVal()
		}
		return val.NewInstanceOfType(args[0].AsType())
	}))

	if err := v.SetGlobal("SynGetAttrBase", val.TypeVal(baseType)); err != nil {
		v.Close()
		t.Fatalf("SetGlobal SynGetAttrBase failed: %v", err)
	}
	if err := v.SetGlobal("SynGoDescr", val.TypeVal(descrType)); err != nil {
		v.Close()
		t.Fatalf("SetGlobal SynGoDescr failed: %v", err)
	}

	execPy(t, v, `
class Mid(SynGetAttrBase):
    tag = "mid"

    @property
    def shape(self):
        return (9, 9)

class Sub(Mid):
    shape = SynGoDescr()
    tag = SynGoDescr()

s = Sub.__new__(Sub)
assert s.shape == (1, 2), f"expected (1, 2), got {s.shape!r}"
assert s.shape == (1, 2), f"expected cached (1, 2), got {s.shape!r}"
assert s.tag == (1, 2), f"expected (1, 2), got {s.tag!r}"
assert getattr(s, "shape") == (1, 2)
`)

	v.Close()
	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak after Close: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
