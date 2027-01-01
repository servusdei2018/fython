package capi

import (
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func waitForCustomCount(t *testing.T, arena *val.ShadowArena, wantC int, label string) (int, int, int) {
	t.Helper()
	var afterH, afterC, afterR int
	for range 30 {
		runtime.GC()
		runtime.Gosched()
		afterH, afterC, afterR = arena.LiveCounts()
		if afterC == wantC {
			return afterH, afterC, afterR
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("%s: KindNative custom stub leaked after GC cleanup: wantC=%d got=(%d,%d,%d)",
		label, wantC, afterH, afterC, afterR)
	return afterH, afterC, afterR
}

func makeTestNativeExc(excType *val.PyType) unsafe.Pointer {
	v := val.NewCInstanceVal(excType)
	return val.AllocCInstanceStub(v)
}

func TestNativeExceptionSetRaisedExceptionOwnership(t *testing.T) {
	excType := val.MustNewType("_TestNativeRaisedExc", []*val.PyType{val.ValueErrorType}, nil)
	excType.Native = &val.NativeTypeInfo{}

	var execCtx val.ExecContext
	prev, outer := enterGIL(&execCtx)
	defer leaveGIL(prev, outer)

	arena := val.GetDefaultArena()
	// Warm the type's own shadow block before snapshotting live counts.
	_ = val.ArenaShadowType(excType)
	beforeH, beforeC, beforeR := arena.LiveCounts()

	// Do not retain a *PyCInstance pointer in the test frame, or Go's GC
	// will keep HeaderPtr() reachable and never fire runtime.AddCleanup.
	stub := makeTestNativeExc(excType)
	if rc := *(*int64)(stub); rc != 1 {
		t.Fatalf("expected initial refcnt 1, got %d", rc)
	}

	// PyErr_SetRaisedException steals the caller's single reference.
	PyErr_SetRaisedException(stub)

	if !HasError() {
		t.Fatal("expected active error after PyErr_SetRaisedException")
	}
	// SetError/ctx.Raise retains an extra tstate ref while active.
	if rc := *(*int64)(stub); rc < 1 {
		t.Fatalf("expected stolen refcnt >= 1 while active, got %d", rc)
	}

	caught := ErrOccurred()
	if caught.Kind() != val.KindNative || caught.Type() != excType {
		t.Fatalf("unexpected caught exception: kind=%v type=%v", caught.Kind(), caught.Type())
	}
	if caught.AsCInstance().DeallocCalled {
		t.Fatal("use-after-free: KindNative exception was deallocated while still active")
	}

	ClearError()
	if rc := *(*int64)(stub); rc != 1 {
		t.Fatalf("expected refcnt 1 after ClearError before GC, got %d", rc)
	}
	caught = val.Value{}
	runtime.KeepAlive(caught)

	afterH, afterC, afterR := waitForCustomCount(t, arena, beforeC, "PyErr_SetRaisedException")
	if afterH > beforeH+1 || afterR > beforeR+1 {
		t.Fatalf("unexpected arena growth after PyErr_SetRaisedException: before=(%d,%d,%d) after=(%d,%d,%d)",
			beforeH, beforeC, beforeR, afterH, afterC, afterR)
	}
	t.Logf("PyErr_SetRaisedException counts: before=(%d,%d,%d) after=(%d,%d,%d)",
		beforeH, beforeC, beforeR, afterH, afterC, afterR)
}

func TestNativeExceptionSetObjectOwnership(t *testing.T) {
	excType := val.MustNewType("_TestNativeSetObjExc", []*val.PyType{val.ValueErrorType}, nil)
	excType.Native = &val.NativeTypeInfo{}

	var execCtx val.ExecContext
	prev, outer := enterGIL(&execCtx)
	defer leaveGIL(prev, outer)

	arena := val.GetDefaultArena()
	shadowType := val.ArenaShadowType(excType)
	if shadowType == nil {
		t.Fatal("expected non-nil shadow type for excType")
	}
	beforeH, beforeC, beforeR := arena.LiveCounts()

	stub := makeTestNativeExc(excType)

	// PyErr_SetObject borrows value; caller drops its own ref immediately after.
	PyErr_SetObject(shadowType, stub)
	_Py_DecRef(stub)

	if !HasError() {
		t.Fatal("expected active error after PyErr_SetObject")
	}
	if rc := *(*int64)(stub); rc < 1 {
		t.Fatalf("expected retained refcnt >= 1 after caller Py_DECREF, got %d", rc)
	}

	caught := ErrOccurred()
	if caught.Kind() != val.KindNative || caught.Type() != excType {
		t.Fatalf("unexpected caught exception: kind=%v type=%v", caught.Kind(), caught.Type())
	}
	if caught.AsCInstance().DeallocCalled {
		t.Fatal("use-after-free: KindNative exception was deallocated after caller Py_DECREF")
	}

	ClearError()
	if rc := *(*int64)(stub); rc != 1 {
		t.Fatalf("expected refcnt 1 after ClearError before GC, got %d", rc)
	}
	caught = val.Value{}
	runtime.KeepAlive(caught)

	afterH, afterC, afterR := waitForCustomCount(t, arena, beforeC, "PyErr_SetObject")
	if afterH > beforeH+1 || afterR > beforeR+1 {
		t.Fatalf("unexpected arena growth after PyErr_SetObject: before=(%d,%d,%d) after=(%d,%d,%d)",
			beforeH, beforeC, beforeR, afterH, afterC, afterR)
	}
	t.Logf("PyErr_SetObject counts: before=(%d,%d,%d) after=(%d,%d,%d)",
		beforeH, beforeC, beforeR, afterH, afterC, afterR)
}
