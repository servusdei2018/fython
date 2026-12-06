//go:build cvm && cgo

package cvm

import (
	"os"
	"path/filepath"
	"testing"
)

func findVenvSitePackages(t *testing.T) string {
	t.Helper()
	candidates := []string{
		filepath.Join("..", "..", "benchmarks", ".venv", "lib"),
	}
	for _, base := range candidates {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				sp := filepath.Join(base, e.Name(), "site-packages")
				if st, err := os.Stat(sp); err == nil && st.IsDir() {
					abs, err := filepath.Abs(sp)
					if err == nil {
						return abs
					}
					return sp
				}
			}
		}
	}
	return ""
}

func TestBytesByteArrayAndMemoryViewZeroCopy(t *testing.T) {
	v := NewVM()
	defer func() {
		v.Close()
		if got := v.LiveObjects(); got != 0 {
			t.Errorf("LiveObjects after Close = %d, want 0", got)
		}
	}()

	src := `
b = b"hello world"
assert len(b) == 11
assert b[0] == 104
assert b[6:] == b"world"
assert b.decode("utf-8") == "hello world"
assert "abc".encode("utf-8") == b"abc"

ba = bytearray(b"abcdef")
ba[1] = 66
assert bytes(ba) == b"aBcdef"

mv = memoryview(b)
assert len(mv) == 11
sub = mv[6:11]
assert len(sub) == 5
assert sub[0] == 119
assert sub.tobytes() == b"world"

# 1MB zero-copy slicing test
big = b"x" * (1024 * 1024)
bmv = memoryview(big)
s1 = bmv[100:200]
s2 = s1[10:20]
res = (len(bmv), len(s1), len(s2), s2[0])
`
	execPy(t, v, src)
	h, ok := v.GetGlobal("res")
	if !ok {
		t.Fatal("missing res")
	}
	defer h.Release()
	got, ok := h.ToGo().([]any)
	if !ok || len(got) != 4 || got[0] != int64(1048576) || got[1] != int64(100) || got[2] != int64(10) || got[3] != int64(120) {
		t.Fatalf("unexpected res: %#v", h.ToGo())
	}
}

func TestBuiltinSubclassingAndDunders(t *testing.T) {
	v := NewVM()
	defer func() {
		v.Close()
		if got := v.LiveObjects(); got != 0 {
			t.Errorf("LiveObjects after Close = %d, want 0", got)
		}
	}()

	src := `
class Markup(str):
    def __new__(cls, base=""):
        return str.__new__(cls, base)
    def __html__(self):
        return self

m = Markup("<b>hi</b>")
assert isinstance(m, str)
assert isinstance(m, Markup)
assert m.upper() == "<B>HI</B>"
assert len(m) == 9
assert m == "<b>hi</b>"

class Point(tuple):
    def __new__(cls, x, y):
        return tuple.__new__(cls, (x, y))

p = Point(3, 4)
assert isinstance(p, tuple) and isinstance(p, Point)
assert p[0] == 3 and p[1] == 4 and len(p) == 2

class MyDict(dict):
    def __setitem__(self, k, v):
        super().__setitem__(k, v * 2)

d = MyDict()
d["a"] = 5
assert isinstance(d, dict) and isinstance(d, MyDict)
assert d["a"] == 10

class MyInt(int):
    pass

mi = MyInt(42)
assert isinstance(mi, int) and isinstance(mi, MyInt)
assert mi + 8 == 50

class MyError(ValueError):
    pass

caught = False
try:
    raise MyError("boom")
except ValueError as e:
    caught = isinstance(e, MyError) and isinstance(e, ValueError)
assert caught
res = True
`
	execPy(t, v, src)
	h, ok := v.GetGlobal("res")
	if !ok || h.ToGo() != true {
		t.Fatalf("expected res == true, got %#v", h)
	}
	h.Release()
}

func TestContextManagersPatternMatchingAndAsyncAwait(t *testing.T) {
	v := NewVM()
	defer func() {
		v.Close()
		if got := v.LiveObjects(); got != 0 {
			t.Errorf("LiveObjects after Close = %d, want 0", got)
		}
	}()

	src := `
import asyncio

events = []

class Ctx:
    def __enter__(self):
        events.append("enter")
        return 7
    def __exit__(self, exc_type, exc_val, exc_tb):
        events.append("exit")
        return False

with Ctx() as val:
    events.append(val)

assert events == ["enter", 7, "exit"]

def classify(x):
    match x:
        case [a, b]:
            return ("seq", a + b)
        case {"k": v}:
            return ("map", v)
        case _:
            return ("other", x)

assert classify([10, 20]) == ("seq", 30)
assert classify({"k": 99}) == ("map", 99)
assert classify("z") == ("other", "z")

async def add_async(a, b):
    return a + b

async def main():
    x = await add_async(19, 23)
    return x

async_res = asyncio.run(main())
assert async_res == 42
`
	execPy(t, v, src)
	h, ok := v.GetGlobal("async_res")
	if !ok || h.ToGo() != int64(42) {
		t.Fatalf("expected async_res == 42, got %#v", h)
	}
	h.Release()
}

func TestImportThirdPartyPackagesFromVenv(t *testing.T) {
	sitePkg := findVenvSitePackages(t)
	if sitePkg == "" {
		t.Skip("benchmarks/.venv not found")
	}
	pkgs := []string{
		"markupsafe",
		"packaging",
		"attrs",
		"click",
		"jinja2",
		"rich",
	}
	for _, pkg := range pkgs {
		t.Run(pkg, func(t *testing.T) {
			v := NewVM()
			v.PrependSysPath(sitePkg)
			defer func() {
				v.Close()
				if got := v.LiveObjects(); got != 0 {
					t.Errorf("package %s: LiveObjects after Close = %d, want 0", pkg, got)
				}
			}()
			execPy(t, v, "import "+pkg+"\n")
		})
	}
}
