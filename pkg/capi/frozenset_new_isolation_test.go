//go:build cgo

package capi

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestFrozenSetNewIsolationFromEmptySingleton(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	fs := PyFrozenSet_New(nil)
	if fs == nil {
		t.Fatal("PyFrozenSet_New(nil) returned nil")
	}
	k := val.ArenaToStub(val.NewStringVal("alpha"))
	if rc := PySet_Add(fs, k); rc != 0 {
		t.Fatalf("PySet_Add on fresh PyFrozenSet_New(nil) returned %d, want 0", rc)
	}
	if got := PySet_Contains(fs, k); got != 1 {
		t.Fatalf("PySet_Contains(fs, 'alpha') = %d, want 1", got)
	}

	// Canonical empty frozenset singleton must remain empty.
	empty := val.NewFrozenSetVal()
	if got := empty.AsSet().Len(); got != 0 {
		t.Fatalf("canonical empty frozenset corrupted: len=%d, want 0", got)
	}

	// Direct PySet_Add on the canonical empty singleton must be rejected.
	sharedStub := val.ArenaToStub(empty)
	if rc := PySet_Add(sharedStub, k); rc == 0 {
		t.Fatal("PySet_Add on canonical empty frozenset unexpectedly succeeded")
	}
	PyErr_Clear()
	_Py_DecRef(sharedStub)
	_Py_DecRef(k)
	_Py_DecRef(fs)

	if got := val.NewFrozenSetVal().AsSet().Len(); got != 0 {
		t.Fatalf("canonical empty frozenset len after test = %d, want 0", got)
	}

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("frozenset isolation leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
