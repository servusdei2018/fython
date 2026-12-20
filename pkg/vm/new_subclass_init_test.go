package vm_test

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewSubclassInitAndHelpers(t *testing.T) {
	tmp := t.TempDir()
	oldP := filepath.ToSlash(filepath.Join(tmp, "a", "b", "file.txt"))
	newP := filepath.ToSlash(filepath.Join(tmp, "c", "d", "file.txt"))
	src := `
import inspect, os, sys, gc, weakref

class Base:
    def __new__(cls, *args, **kwargs):
        return object.__new__(Sub)
    def __init__(self, x):
        self.which = "Base"
        self.x = x

class Sub(Base):
    def __init__(self, x):
        self.which = "Sub"
        self.x = x * 2

b = Base(21)
assert type(b) is Sub and b.which == "Sub" and b.x == 42

class BaseNoInit:
    def __new__(cls, *args):
        return object.__new__(SubWithInit)

class SubWithInit(BaseNoInit):
    def __init__(self, x):
        self.val = x + 1

s = BaseNoInit(41)
assert type(s) is SubWithInit and s.val == 42

class NonInst:
    def __new__(cls, *args):
        return 123
    def __init__(self, *args):
        raise RuntimeError("should not run")

assert NonInst(1) == 123

def target(*, codec=None):
    return codec

sig = inspect.signature(target)
p0 = list(sig.parameters.values())[0]
assert p0.kind.name == "KEYWORD_ONLY"
p0r = p0.replace(annotation=sig.empty)
assert p0r.name == "codec"
sig_empty = sig.replace(parameters=[])
assert hasattr(sig_empty.parameters, "values") and len(sig_empty.parameters) == 0

assert sys.getrefcount(object()) >= 2
assert sys.gettrace() is None
assert sys.monitoring.get_tool(0) is None
assert isinstance(gc.get_referrers(b), list)
w = weakref.WeakValueDictionary()
assert isinstance(w.data, dict)
assert set(w) == set()

assert b"ab".capitalize() == b"Ab"
assert b"aB".swapcase() == b"Ab"
assert b"hello world".title() == b"Hello World"
assert b"a\tb".expandtabs(4) == b"a   b"
assert b"abc".islower() and b"ABC".isupper() and b"Hello".istitle()

old_p = "` + oldP + `"
new_p = "` + newP + `"
os.makedirs(os.path.dirname(old_p))
with open(old_p, "w") as f:
    f.write("hi")
os.renames(old_p, new_p)
assert os.path.exists(new_p) and not os.path.exists(os.path.dirname(old_p))
`
	if _, err := os.Stat(tmp); err != nil {
		t.Fatal(err)
	}
	runPySource(t, src)
}
