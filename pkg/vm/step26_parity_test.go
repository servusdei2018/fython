package vm_test

import "testing"

func TestStep26ArrayRepr(t *testing.T) {
	runSnippet(t, `
from array import array
assert repr(array("i", [1, 2])) == "array('i', [1, 2])", repr(array("i", [1, 2]))
assert str(array("i", [1, 2])) == "array('i', [1, 2])"
assert repr(array("d", [])) == "array('d')"
assert repr(array("b", b"xy")) == "array('b', [120, 121])"
`)
}

func TestStep26MarshalCodeRoundTrip(t *testing.T) {
	runSnippet(t, `
import marshal
src = "def f(a, b=2):\n    return a + b\n"
co2 = marshal.loads(marshal.dumps(compile(src, "", "exec")))
ns = {}
exec(co2, ns)
assert ns["f"](40) == 42
src2 = "def outer():\n    def inner(x):\n        return x * 3\n    return inner\n"
ns2 = {}
exec(marshal.loads(marshal.dumps(compile(src2, "", "exec"))), ns2)
assert ns2["outer"]()(14) == 42
`)
}

func TestStep26FdopenAndEncoding(t *testing.T) {
	runSnippet(t, `
import os, tempfile
d = tempfile.mkdtemp()
p = os.path.join(d, "x.txt")
try:
    with open(p, "w", encoding="ascii") as fh:
        fh.write("café")
    raise AssertionError("ascii write should have raised")
except UnicodeEncodeError:
    pass
with open(p, "w", encoding="latin-1") as fh:
    fh.write("café")
assert open(p, encoding="latin-1").read() == "café"
with open(p, "w", encoding="ascii", errors="replace") as fh:
    fh.write("café")
assert open(p, "rb").read() == b"caf?"
try:
    open(p, "wb", encoding="utf-8")
    raise AssertionError("binary+encoding should have raised")
except ValueError:
    pass
try:
    open(p, "w", encoding="bogus-xyz")
    raise AssertionError("bogus encoding should have raised")
except LookupError:
    pass
try:
    open(p, "w", encoding="ascii", errors="bogus-handler").write("é")
    raise AssertionError("bogus handler should have raised")
except LookupError:
    pass
fd = os.open(p, os.O_RDWR | os.O_CREAT | os.O_TRUNC)
fh = os.fdopen(fd, "w+", encoding="utf-8")
fh.write("héllo")
fh.seek(0)
assert fh.read() == "héllo"
fh.close()
fd = os.open(p, os.O_RDWR)
fh = os.fdopen(fd, "r+", closefd=False)
fh.write("HI")
fh.close()
assert os.fstat(fd) is not None
os.close(fd)
try:
    os.fdopen(0, mode="q")
    raise AssertionError("bad mode should have raised")
except ValueError:
    pass
tf = tempfile.TemporaryFile(mode="w+", encoding="ascii")
try:
    tf.write("é")
    raise AssertionError("TemporaryFile ascii write should have raised")
except UnicodeEncodeError:
    pass
finally:
    tf.close()
`)
}

func TestStep26WithTraceback(t *testing.T) {
	runSnippet(t, `
seen = []
class CM:
    def __enter__(self):
        return self
    def __exit__(self, et, ev, tb):
        seen.append((et.__name__ if et else None, tb is not None, tb.tb_lineno if tb else None))
        return False
try:
    with CM():
        raise ValueError("boom")
except ValueError:
    pass
assert seen[0][0] == "ValueError" and seen[0][1] is True and isinstance(seen[0][2], int), seen
import types
class CM2:
    def __enter__(self):
        return self
    def __exit__(self, et, ev, tb):
        assert isinstance(tb, types.TracebackType), tb
        return True
with CM2():
    raise RuntimeError("x")
`)
}

func TestStep26ZipSequentialAndImport(t *testing.T) {
	runSnippet(t, `
import zipfile, zipimport, os, tempfile
d = tempfile.mkdtemp()
for trial in range(3):
    path = os.path.join(d, "a%d.zip" % trial)
    with zipfile.ZipFile(path, "w") as z:
        z.writestr("mod.py", "VALUE = %d\n" % trial)
zi = zipimport.zipimporter(os.path.join(d, "a1.zip"))
mod = zi.load_module("mod")
assert mod.VALUE == 1, mod.VALUE
with zipfile.ZipFile(os.path.join(d, "a2.zip")) as z:
    assert z.read("mod.py") == b"VALUE = 2\n"
`)
}

func TestStep26EvalStrictness(t *testing.T) {
	runSnippet(t, `
def probe(fn):
    try:
        fn()
        return "OK"
    except Exception as e:
        return type(e).__name__
assert probe(lambda: compile("False )", "", "eval")) == "SyntaxError"
assert probe(lambda: compile(" 1+1", "", "eval")) == "IndentationError"
assert probe(lambda: compile(r'"\x"', "", "eval")) == "SyntaxError"
assert probe(lambda: b"\\x".decode("unicode_escape")) == "UnicodeDecodeError"
assert eval("\n1+1\n\n") == 2
`)
}
