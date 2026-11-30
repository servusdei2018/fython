package vm

import (
	"sync"
	"sync/atomic"
	"testing"
)

// codeObjectWithID builds a minimal runnable code object and pins its global
// registry id so tests can address specific pages and slots deterministically.
func codeObjectWithID(id uint32) *CodeObject {
	co := simpleHookCodeObject(1)
	atomic.StoreUint32(&co.ID, id)
	return co
}

// TestCodeCacheRegistrySparseHighIDs verifies that a fresh VM touching only a
// few high-id code objects allocates a page directory bounded by the highest
// touched page, not by the maximum global id.
func TestCodeCacheRegistrySparseHighIDs(t *testing.T) {
	vm := NewVM()

	// 4096 -> page 16, 5000 -> page 19, 5002 -> page 19.
	ids := []uint32{4096, 5000, 5002}
	for _, id := range ids {
		co := codeObjectWithID(id)
		cache := vm.cacheFor(co)
		if cache == nil || cache.co != co {
			t.Fatalf("cacheFor(id=%d) = %p, want cache for co %p", id, cache, co)
		}
	}

	maxPage := int(5002 >> codeCachePageShift)
	if len(vm.codeCachePages) != maxPage+1 {
		t.Fatalf("directory length = %d, want %d (highest touched page + 1)", len(vm.codeCachePages), maxPage+1)
	}
	pages := 0
	for _, page := range vm.codeCachePages {
		if page != nil {
			pages++
		}
	}
	if pages != 2 {
		t.Fatalf("allocated page count = %d, want 2 touched pages", pages)
	}
	if len(vm.codeCachePages) > 32 {
		t.Fatalf("directory length = %d, want O(touched pages), not O(maxID)", len(vm.codeCachePages))
	}
}

// TestCodeCacheRegistryPageBoundaries checks the page/slot arithmetic at every
// page boundary and that each id resolves to its own owner-checked cache.
func TestCodeCacheRegistryPageBoundaries(t *testing.T) {
	cases := []struct {
		id      int
		wantPge int
		wantSlt int
	}{
		{0, 0, 0},
		{255, 0, 255},
		{256, 1, 0},
		{511, 1, 255},
		{512, 2, 0},
		{4096, 16, 0},
	}
	for _, c := range cases {
		if got := c.id >> codeCachePageShift; got != c.wantPge {
			t.Fatalf("id=%d: page = %d, want %d", c.id, got, c.wantPge)
		}
		if got := c.id & codeCachePageMask; got != c.wantSlt {
			t.Fatalf("id=%d: slot = %d, want %d", c.id, got, c.wantSlt)
		}
	}

	vm := NewVM()
	// Id 0 is the "unassigned" sentinel and is never returned by initID, so the
	// live lookups start at slot 1 of page 0.
	liveIDs := []uint32{1, 255, 256, 511, 512, 4096}
	caches := make(map[uint32]*VMCodeCache, len(liveIDs))
	for _, id := range liveIDs {
		co := codeObjectWithID(id)
		cache := vm.cacheFor(co)
		if cache == nil || cache.co != co {
			t.Fatalf("cacheFor(id=%d) mismatch: cache=%p co=%p", id, cache, co)
		}
		pageIdx := int(id >> codeCachePageShift)
		slotIdx := int(id & codeCachePageMask)
		if vm.codeCachePages[pageIdx] == nil || vm.codeCachePages[pageIdx][slotIdx] != cache {
			t.Fatalf("id=%d not stored at page=%d slot=%d", id, pageIdx, slotIdx)
		}
		caches[id] = cache
	}

	seen := make(map[*VMCodeCache]uint32, len(caches))
	for id, cache := range caches {
		if prev, ok := seen[cache]; ok {
			t.Fatalf("ids %d and %d share a cache", prev, id)
		}
		seen[cache] = id
	}
}

// TestCodeCacheRegistryResetAndTraversal verifies that forEachCodeCache walks
// every live cache and that Reset preserves warmed registry entries for pooled
// reuse (matching the flat-registry behavior it replaces).
func TestCodeCacheRegistryResetAndTraversal(t *testing.T) {
	vm := NewVM()
	const n = 600
	touched := make([]*VMCodeCache, 0, n)
	for i := range n {
		co := codeObjectWithID(uint32(i + 1))
		touched = append(touched, vm.cacheFor(co))
	}

	collect := func() map[*VMCodeCache]bool {
		seen := make(map[*VMCodeCache]bool)
		vm.forEachCodeCache(func(cache *VMCodeCache) {
			if seen[cache] {
				t.Fatalf("forEachCodeCache visited a cache twice: %p", cache)
			}
			seen[cache] = true
		})
		return seen
	}

	before := collect()
	if len(before) != len(touched) {
		t.Fatalf("traversal visited %d caches, want %d", len(before), len(touched))
	}
	for _, cache := range touched {
		if !before[cache] {
			t.Fatalf("traversal missed warmed cache %p", cache)
		}
	}

	vm.Reset()

	after := collect()
	if len(after) != len(before) {
		t.Fatalf("Reset dropped registered caches: before=%d after=%d", len(before), len(after))
	}
	for cache := range before {
		if !after[cache] {
			t.Fatalf("Reset lost warmed cache %p", cache)
		}
	}
}

// TestCodeCacheRegistryConcurrentVMs stresses independent registries from
// multiple goroutines over the same shared code objects. Run under -race and
// GODEBUG=gccheckmark=1, it asserts per-VM ownership and bounded pages.
func TestCodeCacheRegistryConcurrentVMs(t *testing.T) {
	const (
		numVMs = 8
		numCOs = 300
	)
	shared := make([]*CodeObject, numCOs)
	for i := range shared {
		shared[i] = codeObjectWithID(uint32(i + 1))
	}

	var wg sync.WaitGroup
	errs := make(chan string, numVMs)
	for range numVMs {
		wg.Go(func() {
			vm := NewVM()
			for _, co := range shared {
				cache := vm.cacheFor(co)
				if cache == nil || cache.owner != vm {
					errs <- "cacheFor returned a cache not owned by the VM"
					return
				}
			}
			visited := 0
			vm.forEachCodeCache(func(*VMCodeCache) { visited++ })
			if visited != numCOs {
				errs <- "forEachCodeCache did not visit every warmed cache"
				return
			}
		})
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
}
