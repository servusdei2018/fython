package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

func runAsyncioSubclassZeroLeak(t *testing.T, src string) {
	t.Helper()
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	engine := vm.NewEngine()
	engine.SetCompileHook(compiler.CompileSource)
	v := engine.AcquireVM()
	v.SetGlobal("__name__", val.NewStringVal("__main__"))
	v.RunCode(co)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		msg := v.FormatException(exc)
		engine.ReleaseVM(v)
		t.Fatalf("python exception:\n%s\n%s", msg, src)
	}
	engine.ReleaseVM(v)

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestAsyncioAbstractEventLoopSubclassDoesNotCorruptGoLoop(t *testing.T) {
	runAsyncioSubclassZeroLeak(t, `
import asyncio

class CustomLoop(asyncio.AbstractEventLoop):
    def __init__(self):
        self.pad = [1, 2, 3, 4]
        self.tag = "custom-loop"

    def get_debug(self):
        return False

loop = CustomLoop()
assert isinstance(loop, asyncio.AbstractEventLoop)

# Setting a Python/C-ext subclass of AbstractEventLoop must NOT cast its
# payload to *pyEventLoop or clobber vm.eventLoop with garbage pointers.
asyncio.set_event_loop(loop)
asyncio._set_running_loop(loop)
try:
    assert asyncio.get_running_loop() is loop
    fut = asyncio.Future()
    seen = []
    fut.add_done_callback(lambda f: seen.append(f.result()))
    fut.set_result("ok")
    assert seen == ["ok"]
finally:
    asyncio._set_running_loop(None)
    asyncio.set_event_loop(None)
`)
}
