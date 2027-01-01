//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
)

func TestAbstractEventLoopPolicySubclassRoundTripZeroLeak(t *testing.T) {
	v := NewVM()
	defer func() {
		v.Close()
		if live := v.LiveObjects(); live != 0 {
			t.Fatalf("leaked CVM objects: live=%d", live)
		}
		if handles := v.LiveGoHandles(); handles != 0 {
			t.Fatalf("leaked Go handles: handles=%d", handles)
		}
	}()

	src := `
import asyncio

class CustomPolicy(asyncio.AbstractEventLoopPolicy):
    def new_event_loop(self):
        return "custom-loop"

asyncio.set_event_loop_policy(CustomPolicy())
got = asyncio.get_event_loop_policy()
assert type(got) is CustomPolicy, f"expected CustomPolicy, got {type(got)!r}"
loop = asyncio.new_event_loop()
assert loop == "custom-loop", f"expected 'custom-loop', got {loop!r}"
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	h, err := v.Exec(co)
	if h != nil {
		h.Release()
	}
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
}
