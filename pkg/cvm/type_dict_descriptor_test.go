//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestTypeDictDescriptorZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	beforeH, beforeC, beforeR := arena.LiveCounts()

	src := `
class Plain:
    pass

class Slotted:
    __slots__ = ("x",)

assert "__dict__" in type.__dict__
assert "__dict__" in Plain.__dict__
assert "__dict__" not in Slotted.__dict__

cls_dict = type.__dict__["__dict__"].__get__(Plain)
assert cls_dict is Plain.__dict__

desc = cls_dict["__dict__"]
p = Plain()
p.a = 10
d = desc.__get__(p)
assert d["a"] == 10
desc.__set__(p, {"b": 20})
assert p.b == 20 and not hasattr(p, "a")
res = True
`
	v := NewVM()
	_ = execPy(t, v, src)
	h, ok := v.GetGlobal("res")
	if !ok {
		v.Close()
		t.Fatal("missing res global")
	}
	res := h.ToGo()
	h.Release()
	if res != true {
		v.Close()
		t.Fatalf("res = %#v, want true", res)
	}

	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("cvm leak: LiveObjects=%d", got)
	}
	afterH, afterC, afterR := arena.LiveCounts()
	if afterH != beforeH || afterC != beforeC || afterR != beforeR {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", beforeH, beforeC, beforeR, afterH, afterC, afterR)
	}
}
