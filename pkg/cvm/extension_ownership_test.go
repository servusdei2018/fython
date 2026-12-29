//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestExtOwnershipRollbackZeroLeak(t *testing.T) {
	v := NewVM()
	defer v.Close()

	if v.extOwnedAny.Load() {
		t.Fatal("fresh VM has extOwnedAny set")
	}

	rollback := v.markExtOwned("extpkg.sub")
	if !v.extOwned["extpkg"] || !v.extOwnedAny.Load() {
		t.Fatal("markExtOwned did not record the top-level package")
	}
	rollback()
	if v.extOwned["extpkg"] || v.extOwnedAny.Load() {
		t.Fatal("markExtOwned rollback did not clear the ownership mark")
	}

	// A second mark while the first is active must not let the second
	// rollback clear ownership that the first still holds.
	r1 := v.markExtOwned("extpkg.a")
	r2 := v.markExtOwned("extpkg.b")
	r2()
	if !v.extOwned["extpkg"] || !v.extOwnedAny.Load() {
		t.Fatal("nested markExtOwned rollback cleared an active owner")
	}
	r1()
	if v.extOwned["extpkg"] || v.extOwnedAny.Load() {
		t.Fatal("outer markExtOwned rollback did not clear ownership")
	}

	extRollback := recordNativeExtModule("extpkg.ext")
	if !isUnderNativeExtModule("extpkg.ext.child") {
		t.Fatal("recordNativeExtModule did not mark the extension module")
	}
	extRollback()
	if isUnderNativeExtModule("extpkg.ext.child") {
		t.Fatal("recordNativeExtModule rollback did not clear the mark")
	}
}

func TestGoComplexToCvmZeroLeak(t *testing.T) {
	v := NewVM()
	z := val.NewComplexVal(1.5, -2.5)

	cv := v.goValToCvmWithSyncs(z, "", "", nil)
	gv := v.cvmValToGoVal(cv, nil)
	if !gv.IsComplex() {
		enqueueDecref(cleanupArg{vm: v, val: cv})
		v.drainPendingDecrefs()
		v.Close()
		t.Fatalf("round-tripped complex kind = %v", gv.Kind())
	}
	cx := gv.AsComplex()
	if cx.Real != 1.5 || cx.Imag != -2.5 {
		enqueueDecref(cleanupArg{vm: v, val: cv})
		v.drainPendingDecrefs()
		v.Close()
		t.Fatalf("round-tripped complex = (%v, %v), want (1.5, -2.5)", cx.Real, cx.Imag)
	}
	enqueueDecref(cleanupArg{vm: v, val: cv})
	v.drainPendingDecrefs()

	if err := v.SetGlobal("z", z); err != nil {
		v.Close()
		t.Fatalf("SetGlobal: %v", err)
	}
	execPy(t, v, "res = z\n")
	h, ok := v.GetGlobal("res")
	if !ok {
		v.Close()
		t.Fatal("missing res")
	}
	got := v.cvmValToGoVal(h.val, nil)
	h.Release()
	if !got.IsComplex() || got.AsComplex().Real != 1.5 || got.AsComplex().Imag != -2.5 {
		v.Close()
		t.Fatalf("z = %v, want (1.5-2.5i)", got)
	}

	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
