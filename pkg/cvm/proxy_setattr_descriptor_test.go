//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestProxySetAttrDescriptorZeroLeak(t *testing.T) {
	_ = val.ArenaBorrowStub(val.NoneVal())
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	v := NewVM()

	// Synthetic Go base type whose __new__ returns a Go instance typed as the
	// caller's mirrored subclass (without a CVM mirror backref), matching
	// functools.partial / C-extension subclass allocation.
	baseType := val.MustNewType("SynSetAttrBase", []*val.PyType{val.ObjectType}, val.NewDictVal(2).AsDict())
	baseType.Dict.Set(val.InternString("__new__"), val.NewBuiltinFuncVal("SynSetAttrBase.__new__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			val.RaiseTypeError(ctx, "__new__ expects a type")
			return val.NoneVal()
		}
		return val.NewInstanceOfType(args[0].AsType())
	}))

	if err := v.SetGlobal("SynSetAttrBase", val.TypeVal(baseType)); err != nil {
		v.Close()
		t.Fatalf("SetGlobal failed: %v", err)
	}

	execPy(t, v, `
class DataDescr:
    def __init__(self):
        self.log = []

    def __get__(self, obj, owner=None):
        if obj is None:
            return self
        return getattr(obj, "_dd_val", None)

    def __set__(self, obj, value):
        self.log.append(("set", value))
        obj._dd_val = value

class NonDataDescr:
    def __get__(self, obj, owner=None):
        return "from_descr"

class Sub(SynSetAttrBase):
    dd = DataDescr()
    nd = NonDataDescr()

    @property
    def prop(self):
        return getattr(self, "_prop", None)

    @prop.setter
    def prop(self, value):
        self._prop = value

    @property
    def readonly(self):
        return 99

s = Sub.__new__(Sub)
s._prop = "init"
s.prop = "updated"
assert s._prop == "updated"
assert "prop" not in s.__dict__

ro_err = False
try:
    s.readonly = 123
except AttributeError:
    ro_err = True
assert ro_err

s.dd = "hello"
assert s._dd_val == "hello"
assert Sub.dd.log == [("set", "hello")]
assert "dd" not in s.__dict__

s.nd = "shadow"
assert s.nd == "shadow"
assert s.__dict__["nd"] == "shadow"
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
