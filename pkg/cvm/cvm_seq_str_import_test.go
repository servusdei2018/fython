//go:build cvm && cgo

package cvm

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/vm"
)

func TestCvmSortedMixedSmiAndSliceIndexZeroLeak(t *testing.T) {
	v := NewVM()
	defer func() {
		v.Close()
		if live := v.LiveObjects(); live != 0 {
			t.Fatalf("leaked CVM objects: live=%d", live)
		}
		if handles := v.LiveGoHandles(); handles != 0 {
			t.Fatalf("leaked Go handles: handles=%d", handles)
		}
	}()

	src := `
class IntLike:
    def __init__(self, v):
        self.v = v
    def __lt__(self, other):
        return self.v < int(other)
    def __gt__(self, other):
        return self.v > int(other)
    def __eq__(self, other):
        return self.v == int(other)
    def __int__(self):
        return self.v
    def __index__(self):
        return self.v

s = sorted([IntLike(3), 1, IntLike(2)])
assert [int(x) for x in s] == [1, 2, 3]

arr = [10, 20, 30, 40]
assert arr[slice(IntLike(0), IntLike(2))] == [10, 20]
assert arr[IntLike(1):IntLike(3)] == [20, 30]
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	h, err := v.Exec(co)
	if h != nil {
		h.Release()
	}
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
}

func TestCvmExtensionPrecedenceOverPyZeroLeak(t *testing.T) {
	suffixes := vm.ExtensionSuffixes()
	if len(suffixes) == 0 {
		t.Fatal("expected at least one extension suffix")
	}
	extSuffix := suffixes[0]

	dir1 := t.TempDir()
	dir2 := t.TempDir()

	// Same directory: .so must beat .py
	if err := os.WriteFile(filepath.Join(dir1, "mod_a.py"), []byte("X = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir1, "mod_a"+extSuffix), []byte("fake-so"), 0o644); err != nil {
		t.Fatal(err)
	}
	fp, _, isPkg, isExt, found := findModuleOnSearchPaths([]string{dir1}, "mod_a")
	if !found || isPkg || !isExt || fp != filepath.Join(dir1, "mod_a"+extSuffix) {
		t.Fatalf("same-dir precedence failed: fp=%q isPkg=%v isExt=%v found=%v", fp, isPkg, isExt, found)
	}

	// Earlier sys.path entry .py must beat later sys.path entry .so
	if err := os.WriteFile(filepath.Join(dir1, "mod_b.py"), []byte("X = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "mod_b"+extSuffix), []byte("fake-so"), 0o644); err != nil {
		t.Fatal(err)
	}
	fp2, _, isPkg2, isExt2, found2 := findModuleOnSearchPaths([]string{dir1, dir2}, "mod_b")
	if !found2 || isPkg2 || isExt2 || fp2 != filepath.Join(dir1, "mod_b.py") {
		t.Fatalf("cross-dir precedence failed: fp=%q isPkg=%v isExt=%v found=%v", fp2, isPkg2, isExt2, found2)
	}
}

func TestCvmStrModDictMissingAndStrSubclassZeroLeak(t *testing.T) {
	v := NewVM()
	defer func() {
		v.Close()
		if live := v.LiveObjects(); live != 0 {
			t.Fatalf("leaked CVM objects: live=%d", live)
		}
		if handles := v.LiveGoHandles(); handles != 0 {
			t.Fatalf("leaked Go handles: handles=%d", handles)
		}
	}()

	src := `
class MissingDict(dict):
    def __missing__(self, key):
        return f"missing:{key}"

class SubStr(str):
    pass

res1 = "%(foo)s-%(bar)s" % MissingDict(bar="ok")
assert res1 == "missing:foo-ok"

res2 = "%s" % SubStr("hello")
assert res2 == "hello" and type(res2) is str

res3 = ",".join("%s" % x for x in [SubStr("a"), SubStr("b")])
assert res3 == "a,b"

try:
    "%(foo)" % MissingDict()
    assert False
except ValueError:
    pass
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	h, err := v.Exec(co)
	if h != nil {
		h.Release()
	}
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
}
