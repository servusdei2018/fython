//go:build cvm && cgo

package cvm

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/capi"
	"github.com/servusdei2018/fython/pkg/val"
)

// TestExtensionBridgeOwnerCleanupZeroLeak exercises the C-extension bridge
// tuple-keyed dictionary cache pattern across forced GC cycles. The dict's
// ownership ledger must keep tuple keys and owner-kind values alive until the
// dict stub is released, then return the arena and VM to zero live objects.
func TestExtensionBridgeOwnerCleanupZeroLeak(t *testing.T) {
	v := NewVM()
	defer v.Close()

	_ = val.ArenaBorrowStub(val.NoneVal())
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	dict := capi.PyDict_New()
	if dict == nil {
		t.Fatal("PyDict_New returned nil")
	}
	itemType := val.ArenaShadowType(val.IntType)
	args := [2]unsafe.Pointer{itemType, itemType}
	key := capi.PyTuple_Pack(2, unsafe.Pointer(&args[0]))
	if key == nil {
		t.Fatal("PyTuple_Pack key returned nil")
	}
	cached := val.NewTupleVal(val.Int64Val(7))
	cachedStub := val.ArenaToStub(cached)
	if rc := capi.PyDict_SetItem(dict, key, cachedStub); rc != 0 {
		t.Fatalf("PyDict_SetItem rc=%d", rc)
	}
	// The dict ledger now owns both the tuple key and the tuple value.
	capi.Py_DecRef(key)
	capi.Py_DecRef(cachedStub)

	for i := 0; i < 64; i++ {
		lookupArgs := [2]unsafe.Pointer{itemType, itemType}
		lookup := capi.PyTuple_Pack(2, unsafe.Pointer(&lookupArgs[0]))
		if lookup == nil {
			t.Fatal("PyTuple_Pack lookup returned nil")
		}
		got := capi.PyDict_GetItemWithError(dict, lookup)
		if got == nil {
			capi.Py_DecRef(lookup)
			t.Fatalf("dict lookup %d missed retained key", i)
		}
		gotVal := val.ArenaFromStub(got)
		if !gotVal.IsTuple() || !gotVal.AsTuple().Items[0].IsInt64() || gotVal.AsTuple().Items[0].AsInt64() != 7 {
			capi.Py_DecRef(lookup)
			t.Fatalf("dict lookup %d returned %v, want (7,)", i, gotVal)
		}
		capi.Py_DecRef(lookup)
		if i%8 == 0 {
			runtime.GC()
		}
	}

	capi.Py_DecRef(dict)
	runtime.GC()
	runtime.Gosched()

	if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
		t.Fatalf("arena counts after dict release = (%d,%d,%d), want (%d,%d,%d)", h, c, r, h0, c0, r0)
	}
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
