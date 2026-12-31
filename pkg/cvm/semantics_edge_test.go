//go:build cvm && cgo

package cvm

import (
	"fmt"
	"testing"
)

func assertGlobalStr(t *testing.T, v *VM, name, want string) {
	t.Helper()
	h, ok := v.GetGlobal(name)
	if !ok {
		t.Fatalf("missing global %q", name)
	}
	goVal := h.ToGo()
	h.Release()
	var got string
	switch x := goVal.(type) {
	case bool:
		if x {
			got = "True"
		} else {
			got = "False"
		}
	default:
		got = fmt.Sprint(x)
	}
	if got != want {
		t.Fatalf("global %q = %q, want %q", name, got, want)
	}
}

func TestPropertyKeywordsAndErrorsZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, `
class Box:
    def _get(self):
        return self._x
    def _set(self, val):
        self._x = val
    def _del(self):
        del self._x
    x = property(doc="box value", fdel=_del, fset=_set, fget=_get)

b = Box()
b.x = 42
got_val = b.x
got_doc = Box.x.__doc__
del b.x
try:
    _ = b.x
    del_ok = False
except AttributeError:
    del_ok = True

try:
    property(lambda s: 1, fget=lambda s: 2)
    dup_err = ""
except TypeError as e:
    dup_err = str(e)

try:
    property(bogus=1)
    bad_kw_err = ""
except TypeError as e:
    bad_kw_err = str(e)
`)
	assertGlobalStr(t, v, "got_val", "42")
	assertGlobalStr(t, v, "got_doc", "box value")
	assertGlobalStr(t, v, "del_ok", "True")
	assertGlobalStr(t, v, "dup_err", "property() got multiple values for argument 'fget'")
	assertGlobalStr(t, v, "bad_kw_err", "'bogus' is an invalid keyword argument for property()")
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}

func TestSequenceGetitemCustomIndexZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, `
class Idx:
    def __init__(self, n):
        self.n = n
    def __index__(self):
        return self.n

class BadIdx:
    def __index__(self):
        return "nope"

class BoomIdx:
    def __index__(self):
        raise ValueError("boom")

i = Idx(1)
r_tup = (10, 20, 30)[i]
r_lst = [10, 20, 30][i]
r_str = "abc"[i]
r_tm = tuple.__getitem__((10, 20, 30), i)
r_lm = list.__getitem__([10, 20, 30], i)
r_sm = str.__getitem__("abc", i)

bad_err = ""
try:
    tuple.__getitem__((10, 20, 30), BadIdx())
except TypeError as e:
    bad_err = str(e)

boom_err = ""
try:
    list.__getitem__([10, 20, 30], BoomIdx())
except ValueError as e:
    boom_err = str(e)

str_boom_err = ""
try:
    str.__getitem__("abc", BoomIdx())
except ValueError as e:
    str_boom_err = str(e)
`)
	assertGlobalStr(t, v, "r_tup", "20")
	assertGlobalStr(t, v, "r_lst", "20")
	assertGlobalStr(t, v, "r_str", "b")
	assertGlobalStr(t, v, "r_tm", "20")
	assertGlobalStr(t, v, "r_lm", "20")
	assertGlobalStr(t, v, "r_sm", "b")
	assertGlobalStr(t, v, "bad_err", "__index__ returned non-int")
	assertGlobalStr(t, v, "boom_err", "boom")
	assertGlobalStr(t, v, "str_boom_err", "boom")
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}

func TestCompareJumpCustomTruthyAndExcZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, `
class TruthyBox:
    def __init__(self, flag):
        self.flag = flag
    def __bool__(self):
        return self.flag

class BombBox:
    def __bool__(self):
        raise RuntimeError("bool boom")

class Num:
    def __init__(self, val):
        self.val = val
    def __le__(self, other):
        return TruthyBox(True)
    def __lt__(self, other):
        return BombBox()

a = Num(1)
b = Num(2)
cond = (a <= b)
v_var = "TRUE" if cond else "FALSE"
v_cmp = "TRUE" if (a <= b) else "FALSE"
v_not = "TRUE" if not (a <= b) else "FALSE"

exc_msg = ""
try:
    if a < b:
        pass
except RuntimeError as e:
    exc_msg = str(e)
`)
	assertGlobalStr(t, v, "v_var", "TRUE")
	assertGlobalStr(t, v, "v_cmp", "TRUE")
	assertGlobalStr(t, v, "v_not", "FALSE")
	assertGlobalStr(t, v, "exc_msg", "bool boom")
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}

func TestComplexFloatFormatZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, `
z1 = 0.0 + 1.0j
z2 = 1.5 - 2.5j
f1 = format(z1, ".1f")
f2 = f"{z1:.1f}"
f3 = format(z1, "+.1f")
f4 = format(z2, ".2e")
f5 = format(z1, ".2g")
pct_err = ""
try:
    format(z1, ".1%")
except ValueError as e:
    pct_err = str(e)
`)
	assertGlobalStr(t, v, "f1", "0.0+1.0j")
	assertGlobalStr(t, v, "f2", "0.0+1.0j")
	assertGlobalStr(t, v, "f3", "+0.0+1.0j")
	assertGlobalStr(t, v, "f4", "1.50e+00-2.50e+00j")
	assertGlobalStr(t, v, "f5", "0+1j")
	assertGlobalStr(t, v, "pct_err", "Unknown format code '%' for object of type 'complex'")
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
