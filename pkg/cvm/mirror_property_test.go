//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestMirroredGoTypePropertyDispatch(t *testing.T) {
	v := NewVM()

	// Create a synthetic Go base type whose __new__ returns a Go instance typed
	// as the caller's mirrored subclass (matching C-extension subclass allocation).
	baseType := val.MustNewType("SynPropBase", []*val.PyType{val.ObjectType}, val.NewDictVal(2).AsDict())
	baseType.Dict.Set(val.InternString("__new__"), val.NewBuiltinFuncVal("SynPropBase.__new__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			val.RaiseTypeError(ctx, "__new__ expects a type")
			return val.NoneVal()
		}
		return val.NewInstanceOfType(args[0].AsType())
	}))

	if err := v.SetGlobal("SynPropBase", val.TypeVal(baseType)); err != nil {
		v.Close()
		t.Fatalf("SetGlobal failed: %v", err)
	}

	execPy(t, v, `
class Sub(SynPropBase):
    @property
    def answer(self):
        return 42

    def setter_only(self, val):
        pass
    write_only = property(None, setter_only)

s = Sub.__new__(Sub)
got_answer = s.answer
try:
    _ = s.write_only
    got_unreadable = "NO_ERR"
except AttributeError:
    got_unreadable = "ATTR_ERR"
`)

	hAns, ok := v.GetGlobal("got_answer")
	if !ok {
		v.Close()
		t.Fatal("missing global got_answer")
	}
	gotAns := hAns.ToGo()
	hAns.Release()
	if gotAns != int64(42) {
		v.Close()
		t.Fatalf("Sub.answer returned %v (%T), want 42", gotAns, gotAns)
	}

	hUnr, ok := v.GetGlobal("got_unreadable")
	if !ok {
		v.Close()
		t.Fatal("missing global got_unreadable")
	}
	gotUnr := hUnr.ToGo()
	hUnr.Release()
	if gotUnr != "ATTR_ERR" {
		v.Close()
		t.Fatalf("Sub.write_only returned %v (%T), want ATTR_ERR", gotUnr, gotUnr)
	}

	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak detected after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}
