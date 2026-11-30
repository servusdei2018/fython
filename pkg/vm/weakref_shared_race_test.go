package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestWeakrefSharedMarkRaceSafety runs Python worker threads that repeatedly
// read a module's globals while another thread keeps creating weak references
// whose callback is defined in that same module. Creating such a reference
// marks the callback's globals dictionary shared from the allocating thread,
// while the readers probe the shared marker on every global lookup. Under
// -race this verifies the shared marker and the sparse-index width stay
// synchronized, since both are packed into one atomic word.
func TestWeakrefSharedMarkRaceSafety(t *testing.T) {
	eng, v := runPySource(t, `
import threading
import weakref

payload = list(range(64))

class Token:
    pass

def helper(i):
    return i

def on_death(ref):
    payload.append(0)
    del payload[-1]

readings = [0] * 2

def reader(idx):
    local = 0
    for i in range(3000):
        local += payload[i % 64]
        local += helper(i % 8)
        local += len(payload)
    readings[idx] = local

def allocator():
    for _ in range(1500):
        t = Token()
        r = weakref.ref(t, on_death)
        del r
        del t

threads = [
    threading.Thread(target=reader, args=(0,)),
    threading.Thread(target=reader, args=(1,)),
    threading.Thread(target=allocator),
]
for th in threads:
    th.start()
for th in threads:
    th.join()

ok = all(r > 0 for r in readings)
`)
	defer eng.ReleaseVM(v)
	got, ok := v.Globals().Get(val.InternString("ok"))
	if !ok || !got.IsBool() || !got.AsBool() {
		t.Fatalf("weakref shared-mark race test failed: ok=%v", got)
	}
}
