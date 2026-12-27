package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestDispatchTableCompleteAndNonNil(t *testing.T) {
	table := BuildDispatchTable()
	if len(table) != 277 {
		t.Fatalf("BuildDispatchTable len = %d, want 277", len(table))
	}
	for i, fn := range table {
		if fn == 0 {
			t.Fatalf("dispatch slot %d is nil", i)
		}
	}
	if hasDirectCgoTrampolines != hasDirectCgoCalls {
		t.Fatalf("build flag mismatch: hasDirectCgoTrampolines=%v hasDirectCgoCalls=%v",
			hasDirectCgoTrampolines, hasDirectCgoCalls)
	}
}

func TestDynamicCallbackTablesNonNil(t *testing.T) {
	alloc, free, tpNew, tpInit, dealloc, repr, str, hash, iterNext, descrGet := initGenericTpCallbackPtrs()
	tpPtrs := []uintptr{alloc, free, tpNew, tpInit, dealloc, repr, str, hash, iterNext, descrGet}
	for i, p := range tpPtrs {
		if p == 0 {
			t.Fatalf("generic tp callback %d is nil", i)
		}
	}

	d0, d1, d2, d3, d4, d5, d6, d7, d8 := initDateTimeCAPICallbackPtrs()
	dtPtrs := []uintptr{d0, d1, d2, d3, d4, d5, d6, d7, d8}
	for i, p := range dtPtrs {
		if p == 0 {
			t.Fatalf("datetime callback %d is nil", i)
		}
	}
}

func TestTrampolineABIRoundTripZeroLeak(t *testing.T) {
	ctx := &val.ExecContext{}
	rel := AcquireGIL(ctx)
	defer rel()

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// Integer ABI round-trip via C-API handler.
	iStub := PyLong_FromLong(42)
	if iStub == nil {
		t.Fatal("PyLong_FromLong returned nil")
	}
	if got := PyLong_AsLong(iStub); got != 42 {
		t.Fatalf("PyLong_AsLong = %d, want 42", got)
	}
	// Pointer-return ABI round-trip.
	if Py_TYPE(iStub) == nil {
		t.Fatal("Py_TYPE returned nil")
	}
	_Py_DecRef(iStub)

	// Double ABI round-trip.
	fStub := PyFloat_FromDouble(3.5)
	if fStub == nil {
		t.Fatal("PyFloat_FromDouble returned nil")
	}
	var dOut float64
	PyFloat_AsDoublePtr(fStub, unsafe.Pointer(&dOut))
	if dOut != 3.5 {
		t.Fatalf("PyFloat_AsDoublePtr = %v, want 3.5", dOut)
	}
	_Py_DecRef(fStub)

	// Complex double-pair ABI round-trip.
	cStub := PyComplex_FromDoubles(1.5, -2.5)
	if cStub == nil {
		t.Fatal("PyComplex_FromDoubles returned nil")
	}
	_Py_DecRef(cStub)

	// Error propagation across C-API boundary.
	PyErr_Clear()
	if HasError() {
		t.Fatal("expected no error after PyErr_Clear")
	}
	pyErrSetValueError("trampoline test error")
	if !HasError() {
		t.Fatal("expected active error after pyErrSetValueError")
	}
	PyErr_Clear()
	if HasError() {
		t.Fatal("expected cleared error")
	}

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak detected: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
