//go:build cvm && cgo

package cvm

import (
	"fmt"
	"runtime"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestValueProxyCacheOwnsRefRepro verifies that valueProxyCache keeps the
// cached CvmGoProxy alive after the caller drops its own reference.
func TestValueProxyCacheOwnsRefRepro(t *testing.T) {
	v := NewVM()
	defer v.Close()
	pv := val.NewBuiltinFuncVal("cached_fn", func(ctx *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.NoneVal()
	})
	v.RegisterGoValue("cached_fn", pv, "testmod", "cached_fn")
	v.handleMu.Lock()
	ent, ok := v.valueProxyCache[unsafe.Pointer(pv.HeaderPtr())]
	v.handleMu.Unlock()
	if !ok {
		t.Fatal("proxy not cached")
	}
	beforeKind, beforeRc := cvmValKind(ent.cv), cvmValRefcnt(ent.cv)
	liveBefore := v.LiveObjects()
	if err := v.SetGlobal("cached_fn", nil); err != nil {
		t.Fatal(err)
	}
	afterKind, afterRc := cvmValKind(ent.cv), cvmValRefcnt(ent.cv)
	liveAfter := v.LiveObjects()
	if afterKind != 5 || afterRc == 0 || liveAfter != liveBefore {
		t.Fatalf("cached CvmGoProxy was freed while still cached: before kind=%d rc=%d live=%d; after kind=%d rc=%d live=%d",
			beforeKind, beforeRc, liveBefore, afterKind, afterRc, liveAfter)
	}
}

// TestSharedBufferReleaseDefersCvmDecref verifies that a borrowed CVM buffer's
// release hook (which may run on a Go cleanup goroutine) only enqueues the
// owner decref; the CVM is mutated later on the VM thread by
// drainPendingDecrefs. Calling cvm_decref directly from the cleanup goroutine
// races with the main thread's slab allocator and corrupts the freelist.
func TestSharedBufferReleaseDefersCvmDecref(t *testing.T) {
	v := NewVM()
	defer v.Close()
	execPy(t, v, "ba = bytearray(b'abcdef')\n")
	h, ok := v.GetGlobal("ba")
	if !ok {
		t.Fatal("missing ba")
	}
	cv := h.val
	// Borrow the backing store as Go does when a native extension receives a
	// CVM bytearray. cvm_shared_buffer_info takes an owner reference.
	gv := v.cvmValToGoVal(cv, nil)
	runtime.KeepAlive(gv)
	// Drop the Python global and the Handle reference; only the shared-buffer
	// owner ref remains.
	execPy(t, v, "ba = None\n")
	h.Release()

	v.pendingMu.Lock()
	if len(v.pendingSharedBuffers) != 1 {
		v.pendingMu.Unlock()
		t.Fatalf("pendingSharedBuffers = %d, want 1", len(v.pendingSharedBuffers))
	}
	var release func()
	for _, fn := range v.pendingSharedBuffers {
		release = fn
	}
	v.pendingMu.Unlock()

	liveBefore := v.LiveObjects()
	release() // simulate the Go cleanup goroutine invoking the hook
	if got := v.pendingDecrefN.Load(); got != 1 {
		t.Fatalf("pendingDecrefN after release = %d, want 1", got)
	}
	v.drainPendingDecrefs()
	if got := v.LiveObjects(); got != liveBefore-1 {
		t.Fatalf("drainPendingDecrefs did not release owner: live_objects %d -> %d, want %d",
			liveBefore, got, liveBefore-1)
	}
	if got := v.pendingDecrefN.Load(); got != 0 {
		t.Fatalf("pendingDecrefN after drain = %d, want 0", got)
	}
}

// TestSharedBufferReleaseCloseZeroLeak verifies that Close drains owner refs
// enqueued by shared-buffer release hooks and leaves no live CVM objects.
func TestSharedBufferReleaseCloseZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, "ba = bytearray(b'abcdef')\n")
	h, ok := v.GetGlobal("ba")
	if !ok {
		v.Close()
		t.Fatal("missing ba")
	}
	cv := h.val
	gv := v.cvmValToGoVal(cv, nil)
	runtime.KeepAlive(gv)
	execPy(t, v, "ba = None\n")
	h.Release()
	// Leave the shared-buffer release hook pending: Close must invoke it and
	// drain the resulting pending decref before destroying the VM.
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
}

// TestTypeCacheRetainsCvmTypes verifies that registering a Go mirror for a
// CVM type keeps the CVM type alive after the Python-side references drop.
func TestTypeCacheRetainsCvmTypes(t *testing.T) {
	v := NewVM()
	defer v.Close()
	execPy(t, v, "class MirrorRetainTest:\n    pass\n")
	h, ok := v.GetGlobal("MirrorRetainTest")
	if !ok {
		t.Fatal("missing MirrorRetainTest")
	}
	cv := h.val
	if cvmValKind(cv) != 24 {
		h.Release()
		t.Fatalf("MirrorRetainTest kind = %d, want TYPE", cvmValKind(cv))
	}
	ct := unsafe.Pointer(uintptr(cv))
	gt := v.mirroredGoTypeForCvm(ct)
	if gt == nil {
		h.Release()
		t.Fatal("mirroredGoTypeForCvm returned nil")
	}
	h.Release()
	// Drop the Python global and force a full GC cycle; the mirror cache must
	// still own a reference to the CVM type.
	execPy(t, v, "MirrorRetainTest = None\n")
	v.GCCollect()
	if got := v.mirroredGoTypeForCvm(ct); got != gt {
		t.Fatalf("mirror type changed after GC: got %p, want %p", got, gt)
	}
	if rc := cvmValRefcnt(cv); rc == 0 {
		t.Fatalf("retained CVM type refcnt = 0 after GC")
	}
}

// TestDictMirrorCacheSyncsBothWays verifies that a cached Go dict mirror is
// reused while the CVM dict version is unchanged, that Go-side mutations are
// written back to the CVM dict, and that a CVM-side mutation invalidates the
// cached mirror.
func TestDictMirrorCacheSyncsBothWays(t *testing.T) {
	v := NewVM()
	defer v.Close()
	execPy(t, v, "d = {'a': 1}\n")
	h, ok := v.GetGlobal("d")
	if !ok {
		t.Fatal("missing d")
	}
	cv := h.val

	var syncs []mutContainerSync
	gd := v.cvmValToGoVal(cv, &syncs)
	if gd.Kind() != val.KindDict {
		t.Fatalf("dict conversion kind = %v, want dict", gd.Kind())
	}
	gd.AsDict().Set(val.InternString("b"), val.Int64Val(2))
	v.flushMutSyncs(syncs)
	execPy(t, v, "assert d['b'] == 2, d\n")

	var syncs2 []mutContainerSync
	gd2 := v.cvmValToGoVal(cv, &syncs2)
	if gd2.HeaderPtr() != gd.HeaderPtr() {
		t.Fatal("unchanged CVM dict did not reuse cached Go mirror")
	}
	v.flushMutSyncs(syncs2)

	// Mutate the CVM dict directly; the version bump must invalidate the cache.
	execPy(t, v, "d['c'] = 3\n")
	var syncs3 []mutContainerSync
	gd3 := v.cvmValToGoVal(cv, &syncs3)
	if gd3.HeaderPtr() == gd.HeaderPtr() {
		t.Fatal("CVM-side mutation did not invalidate cached Go mirror")
	}
	if got, ok := gd3.AsDict().Get(val.InternString("c")); !ok || got.AsInt64() != 3 {
		t.Fatalf("reconverted dict missing c=3: ok=%v got=%v", ok, got)
	}
	v.flushMutSyncs(syncs3)
	h.Release()
}

// TestDictMirrorCacheBoundedZeroLeak verifies that the dict mirror cache is
// bounded and that Close releases all retained CVM dict references.
func TestDictMirrorCacheBoundedZeroLeak(t *testing.T) {
	v := NewVM()
	for i := range cvmDictMirrorCacheLimit + 20 {
		execPy(t, v, fmt.Sprintf("d%d = {'k': %d}\n", i, i))
		h, ok := v.GetGlobal(fmt.Sprintf("d%d", i))
		if !ok {
			v.Close()
			t.Fatalf("missing d%d", i)
		}
		var syncs []mutContainerSync
		v.cvmValToGoVal(h.val, &syncs)
		v.flushMutSyncs(syncs)
		h.Release()
	}
	v.pendingMu.Lock()
	cached := len(v.dictMirrorCache)
	v.pendingMu.Unlock()
	if cached != cvmDictMirrorCacheLimit {
		v.Close()
		t.Fatalf("dictMirrorCache len = %d, want %d", cached, cvmDictMirrorCacheLimit)
	}
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
}
