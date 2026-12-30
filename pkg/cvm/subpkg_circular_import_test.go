//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestSubpkgCircularImportMidInitBypass(t *testing.T) {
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

	// Simulate an ext-owned package whose subpackage is mid-init in goVM.modules
	// (present on the Go host, not yet materialized into CVM sys.modules).
	rollback := v.markExtOwned("fakepkg")
	defer rollback()

	goVM, _ := v.ensureGoHost()
	subMod := val.NewModuleVal("fakepkg.sub", "")
	sysMod, err := goVM.ImportModule("sys", 0, true, nil)
	if err != nil {
		t.Fatalf("goVM.ImportModule(sys) failed: %v", err)
	}
	modsVal, ok := sysMod.AsModule().Dict.Get(val.InternString("modules"))
	if !ok || !modsVal.IsDict() {
		t.Fatalf("sys.modules missing on Go host")
	}
	modsVal.AsDict().Set(val.NewStringVal("fakepkg.sub"), subMod)
	defer modsVal.AsDict().Delete(val.NewStringVal("fakepkg.sub"))

	hv, wrapped := v.hostImportModuleForGo("fakepkg.sub")
	if wrapped {
		t.Fatalf("expected mid-init go-host module to bypass CVM wrapping, got wrapped=true hv=%v", hv)
	}
	if !hv.IsNone() {
		t.Fatalf("expected NoneVal when bypassing wrapping, got %v", hv)
	}
}

func TestSubpkgCircularImportPreservesNonModuleNotFound(t *testing.T) {
	src := `
import sys, types

class _BrokenFinder:
    def find_spec(self, fullname, path, target=None):
        if fullname == "extpkg.broken":
            raise RuntimeError("boom during subpkg import")
        return None

pkg = types.ModuleType("extpkg")
pkg.__path__ = []
pkg.__package__ = "extpkg"
sys.modules["extpkg"] = pkg
sys.meta_path.insert(0, _BrokenFinder())
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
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

	h, err := v.Exec(co)
	if err != nil {
		t.Fatalf("setup exec failed: %v", err)
	}
	if h != nil {
		h.Release()
	}

	rollback := v.markExtOwned("extpkg")
	defer rollback()

	hv, wrapped := v.hostImportModuleForGo("extpkg.broken")
	if wrapped || !hv.IsNone() {
		t.Fatalf("expected (None, false) on failed subpkg import, got (%v, %v)", hv, wrapped)
	}
	excType, hasExc := v.pendingExcType()
	if !hasExc {
		t.Fatalf("expected non-ModuleNotFoundError exception to remain pending on CVM")
	}
	if excType != "RuntimeError" {
		v.clearPendingExc()
		t.Fatalf("pending exception type = %q, want RuntimeError", excType)
	}
	v.clearPendingExc()
}

func TestSubpkgCircularImportClearsModuleNotFound(t *testing.T) {
	src := `
import sys, types
pkg = types.ModuleType("extpkg_miss")
pkg.__path__ = []
pkg.__package__ = "extpkg_miss"
sys.modules["extpkg_miss"] = pkg
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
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

	h, err := v.Exec(co)
	if err != nil {
		t.Fatalf("setup exec failed: %v", err)
	}
	if h != nil {
		h.Release()
	}

	rollback := v.markExtOwned("extpkg_miss")
	defer rollback()

	hv, wrapped := v.hostImportModuleForGo("extpkg_miss.nope")
	if wrapped || !hv.IsNone() {
		t.Fatalf("expected (None, false) on missing subpkg import, got (%v, %v)", hv, wrapped)
	}
	if excType, hasExc := v.pendingExcType(); hasExc {
		v.clearPendingExc()
		t.Fatalf("expected ModuleNotFoundError to be cleared, got pending %q", excType)
	}
}
