package vm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestExtensionPrecedenceBeforePyZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	dir := t.TempDir()
	// Single-segment module: both mod.py and mod.so exist -> .so must win.
	if err := os.WriteFile(filepath.Join(dir, "extmod.py"), []byte("FROM_SO = 0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "extmod.so"), []byte{}, 0644); err != nil {
		t.Fatal(err)
	}

	// Dotted package module: pkg/__init__.py + pkg/sub.py + pkg/sub.so -> pkg/sub.so must win.
	pkgDir := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(pkgDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "__init__.py"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sub.py"), []byte("FROM_SO = 0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sub.so"), []byte{}, 0644); err != nil {
		t.Fatal(err)
	}

	engine := NewEngine()
	path1, isPkg1, found1 := engine.findModuleFile("extmod", []string{dir})
	if !found1 || isPkg1 || !strings.HasSuffix(path1, ".so") {
		t.Fatalf("extmod resolved to (%q, isPkg=%v, found=%v), want .so", path1, isPkg1, found1)
	}

	path2, isPkg2, found2 := engine.findModuleFile("pkg.sub", []string{dir})
	if !found2 || isPkg2 || !strings.HasSuffix(path2, ".so") {
		t.Fatalf("pkg.sub resolved to (%q, isPkg=%v, found=%v), want .so", path2, isPkg2, found2)
	}

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
