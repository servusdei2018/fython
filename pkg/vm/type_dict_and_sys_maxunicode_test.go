package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestTypeDictDescriptorAndSysMaxunicodeZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	beforeH, beforeC, beforeR := arena.LiveCounts()

	runSnippet(t, `
import sys
import types

assert sys.maxunicode == 1114111

class Plain:
    pass

class Slotted:
    __slots__ = ("x",)

assert "__dict__" in type.__dict__
assert "__dict__" in Plain.__dict__
assert "__dict__" not in Slotted.__dict__

cls_dict = type.__dict__["__dict__"].__get__(Plain)
assert cls_dict == Plain.__dict__

desc = cls_dict["__dict__"]
p = Plain()
p.a = 42
d = desc.__get__(p)
assert d["a"] == 42
desc.__set__(p, {"b": 99})
assert p.b == 99 and not hasattr(p, "a")

dyn = types.new_class("DynPlain", (object,))
assert "__dict__" in dyn.__dict__
di = dyn()
di.z = 7
assert dyn.__dict__["__dict__"].__get__(di)["z"] == 7
`)

	afterH, afterC, afterR := arena.LiveCounts()
	if afterH != beforeH || afterC != beforeC || afterR != beforeR {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", beforeH, beforeC, beforeR, afterH, afterC, afterR)
	}
}
