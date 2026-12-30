package val

import (
	"runtime"
	"testing"
	"time"
	"unsafe"
)

// TestOwnerLedgerAddressReuseKeepsRetainedChildStub reproduces the Go GC
// cleanup ABA hazard in the shadow-arena ownership ledger. A hidden owner
// tuple retains a KindNative child stub and then becomes unreachable. Its
// runtime.AddCleanup callback is queued but blocked on the arena lock while a
// new tuple is allocated at the same header address. The new tuple retains a
// child stub of its own. The stale cleanup must not release the new owner's
// retained child stub.
func TestOwnerLedgerAddressReuseKeepsRetainedChildStub(t *testing.T) {
	arena := NewShadowArena()
	_ = arena.ToStub(NoneVal()) // initialize immortal singletons
	prevActive := arenaOwnershipActive.Swap(true)
	defer arenaOwnershipActive.Store(prevActive)
	h0, c0, r0 := arena.LiveCounts()

	payloadType := MustNewType("OwnerLedgerReusePayload", []*PyType{ObjectType}, nil)
	payloadType.Basicsize = 32
	nativeChild := NewCInstanceVal(payloadType)

	// Build the old hidden owner and activate it so its ledger retains the
	// KindNative child. The owner itself has no stub, so after this helper
	// returns only its pending GC cleanup keeps the ledger address in use.
	var oldAddr uintptr
	var oldLedger *ownerLedger
	var nativeStub uintptr
	func() {
		prev := arenaOwnershipActive.Swap(false)
		oldOwner := NewTupleVal(nativeChild)
		arenaOwnershipActive.Store(true)
		_ = prev
		arena.activateOwner(oldOwner)
		oldAddr = uintptr(unsafe.Pointer(oldOwner.HeaderPtr()))
		arena.mu.Lock()
		oldLedger = arena.ledger[oldAddr]
		if oldLedger != nil {
			for child, cr := range oldLedger.children {
				if child.Kind() == KindNative {
					nativeStub = cr.stub
					break
				}
			}
		}
		arena.mu.Unlock()
	}()
	if oldAddr == 0 || nativeStub == 0 {
		t.Fatalf("old owner ledger not created: addr=%#x nativeStub=%#x", oldAddr, nativeStub)
	}

	// Child tuple owned by the replacement owner. Its C reference is dropped
	// after the owner retains it, leaving the owner's ledger as the only ref.
	child := NewTupleVal(Int64Val(7))
	childStub := arena.ToStub(child)
	if rc := *(*int64)(childStub); rc != 1 {
		t.Fatalf("child stub refcount = %d, want 1", rc)
	}

	// Block the cleanup goroutine on arena.mu while forcing GC so the old
	// owner is collected and its cleanup is queued.
	arena.mu.Lock()
	runtime.GC()
	runtime.GC()

	// Allocate same-sized 1-element tuples until the allocator reuses the old
	// owner's header address, then retain child in the new owner's ledger.
	var newOwner Value
	for range 200000 {
		candidate := NewTupleVal(child)
		if uintptr(unsafe.Pointer(candidate.HeaderPtr())) == oldAddr {
			newOwner = candidate
			break
		}
	}
	if newOwner.ptr == nil {
		arena.mu.Unlock()
		t.Fatal("allocator did not reuse old owner header address")
	}
	arena.reconcileOwnerLocked(newOwner, map[Value]int{child: 1})
	if rc := *(*int64)(childStub); rc != 2 {
		arena.mu.Unlock()
		t.Fatalf("child stub refcount after owner retain = %d, want 2", rc)
	}
	// Simulate C releasing its new reference while retaining a borrowed
	// pointer to the child stub (as numpy's dtype cache does).
	*(*int64)(childStub) = 1
	arena.mu.Unlock()

	// Wait for the old owner's cleanup to finish, including its post-lock
	// releaseStubRefs calls. After the fix the stale cleanup releases its own
	// KindNative child stub; before the fix it releases the adopted child stub.
	// DeallocStub removes the customStubs entry only after the release finishes.
	deadline := time.Now().Add(5 * time.Second)
	for {
		arena.mu.Lock()
		_, nativeAlive := arena.customStubs[nativeStub]
		_, childAlive := arena.customStubs[uintptr(childStub)]
		done := !nativeAlive || !childAlive
		arena.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("old owner cleanup did not run")
		}
		runtime.Gosched()
	}

	// The stale cleanup must not have released the replacement owner's
	// retained child stub. A freed tuple stub resolves its length as a handle
	// index, corrupting lookups (length 1 resolves to True).
	if rc := *(*int64)(childStub); rc != 1 {
		t.Fatalf("retained child stub refcount after stale cleanup = %d, want 1", rc)
	}
	if got := arena.FromStub(childStub); !got.IsTuple() || got != child {
		t.Fatalf("retained child stub corrupted after stale cleanup: got %v, want %v", got, child)
	}

	// Release the replacement owner's retained reference and verify no leaks.
	arena.OwnClear(newOwner)
	arena.drainPendingDealloc()
	if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
		t.Fatalf("arena counts after cleanup = (%d,%d,%d), want (%d,%d,%d)", h, c, r, h0, c0, r0)
	}
}
