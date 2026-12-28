//go:build !linux && !darwin

package val

import (
	"sync"
	"unsafe"
)

// byteMapping describes an anonymous mapping that backs a Python buffer.
// Platforms without anonymous mappings never create one.
type byteMapping struct {
	base *byte
	size int
}

// allocZeroedBytes returns a zero-initialised buffer of n bytes.
//
// Platforms without anonymous mappings always allocate on the Go heap.
func allocZeroedBytes(n int) ([]byte, *byteMapping) {
	return make([]byte, n), nil
}

// attachByteMapping is a no-op on platforms without anonymous mappings.
func attachByteMapping[T any](obj *T, m *byteMapping) {}

var (
	offHeapMu   sync.Mutex
	offHeapKeep = make(map[uintptr][]byte)
)

// AllocOffHeap returns zeroed off-heap memory of n bytes. The caller must
// release it with FreeOffHeap.
func AllocOffHeap(n int) unsafe.Pointer {
	if n <= 0 {
		n = 1
	}
	b := make([]byte, n)
	p := unsafe.Pointer(&b[0])
	offHeapMu.Lock()
	offHeapKeep[uintptr(p)] = b
	offHeapMu.Unlock()
	return p
}

// FreeOffHeap releases memory returned by AllocOffHeap.
func FreeOffHeap(p unsafe.Pointer, n int) {
	if p == nil {
		return
	}
	offHeapMu.Lock()
	delete(offHeapKeep, uintptr(p))
	offHeapMu.Unlock()
}
