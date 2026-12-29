//go:build cvm && cgo

package cvm

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestCvmExcBackrefsFastGateZeroLeak verifies the cvmExcBackrefsActive gate is
// set under pendingMu when a backref is recorded, gates the pendingMu lookup
// without changing ref ownership, and is cleared by Close.
func TestCvmExcBackrefsFastGateZeroLeak(t *testing.T) {
	v := NewVM()
	if v.cvmExcBackrefsActive.Load() {
		v.Close()
		t.Fatal("fresh VM has cvmExcBackrefsActive set")
	}

	exc := val.NewException(val.ValueErrorType, "backref-exc")
	if exc.HeaderPtr() == nil {
		v.Close()
		t.Fatal("NewException returned nil header")
	}

	cv := v.newCvmString("backref-string")
	if cv == 0 {
		v.Close()
		t.Fatal("newCvmString returned 0")
	}
	v.rememberCvmExc(exc, cv)
	// Drop our creation reference; the backref map now owns one reference.
	enqueueDecref(cleanupArg{vm: v, val: cv})
	v.drainPendingDecrefs()
	if !v.cvmExcBackrefsActive.Load() {
		v.Close()
		t.Fatal("cvmExcBackrefsActive not set after rememberCvmExc")
	}
	v.pendingMu.Lock()
	_, inMap := v.cvmExcBackrefs[unsafe.Pointer(exc.HeaderPtr())]
	v.pendingMu.Unlock()
	if !inMap {
		v.Close()
		t.Fatal("exception backref missing from map")
	}

	// The gated lookup must return the stored CvmValue with a new reference.
	got := v.goValToCvmWithSyncs(exc, "", "", nil)
	if got != cv {
		enqueueDecref(cleanupArg{vm: v, val: got})
		v.drainPendingDecrefs()
		v.Close()
		t.Fatalf("goValToCvmWithSyncs backref = %d, want %d", uint64(got), uint64(cv))
	}
	enqueueDecref(cleanupArg{vm: v, val: got})
	v.drainPendingDecrefs()

	// Re-remembering the same exception must not double-incref or clear the flag.
	v.rememberCvmExc(exc, cv)
	if !v.cvmExcBackrefsActive.Load() {
		v.Close()
		t.Fatal("cvmExcBackrefsActive cleared after duplicate rememberCvmExc")
	}

	v.Close()
	if v.cvmExcBackrefsActive.Load() {
		t.Fatal("cvmExcBackrefsActive still set after Close")
	}
	// rememberCvmExc after Close must not reactivate the gate.
	v.rememberCvmExc(exc, cv)
	if v.cvmExcBackrefsActive.Load() {
		t.Fatal("rememberCvmExc after Close reactivated the gate")
	}
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}

// TestPropagateGoCtxExcFastGateZeroLeak verifies exception propagation still
// works when no CVM exception backrefs are active (the fast-gate skip path).
func TestPropagateGoCtxExcFastGateZeroLeak(t *testing.T) {
	v := NewVM()
	if v.cvmExcBackrefsActive.Load() {
		v.Close()
		t.Fatal("fresh VM has cvmExcBackrefsActive set")
	}
	ctx := &val.ExecContext{}
	exc := val.NewException(val.ValueErrorType, "backref-ctx")
	ctx.Raise(exc)
	if !ctx.HasException() {
		v.Close()
		t.Fatal("ctx.Raise did not set exception")
	}
	propagateGoCtxExcToCvm(v.cvm, ctx)
	if ctx.HasException() {
		v.Close()
		t.Fatal("propagateGoCtxExcToCvm did not clear ctx exception")
	}

	v.Close()
	if v.cvmExcBackrefsActive.Load() {
		t.Fatal("cvmExcBackrefsActive set after Close")
	}
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
