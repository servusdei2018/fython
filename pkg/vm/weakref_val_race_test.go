package vm_test

import (
	"sync"
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestNewWeakRefValHeaderGuard(t *testing.T) {
	ref := &val.PyWeakRef{}
	first := val.NewWeakRefVal(ref)
	if first.Type() != val.WeakRefType {
		t.Fatalf("initial weakref type = %v, want ReferenceType", first.Type())
	}
	var wg sync.WaitGroup
	bad := make(chan struct{}, 1)
	const workers = 8
	const iters = 500
	for range workers {
		wg.Go(func() {
			for range iters {
				v := val.NewWeakRefVal(ref)
				if v.Type() != val.WeakRefType {
					select {
					case bad <- struct{}{}:
					default:
					}
				}
			}
		})
	}
	wg.Wait()
	close(bad)
	if len(bad) != 0 {
		t.Fatalf("weakref header guard changed type under concurrent reads")
	}
}
