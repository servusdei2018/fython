package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/vm"
)

func runAsyncPolicyTest(t *testing.T, src string) {
	t.Helper()
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString error: %v\nSource:\n%s", err, src)
	}
	v := vm.NewVM()
	v.RunCode(co)
	if exc := v.LastException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		t.Fatalf("unexpected Python exception: %v", exc)
	}
}

func TestAsyncioPolicyAndRunningLoop(t *testing.T) {
	src := `
import asyncio

assert asyncio._get_running_loop() is None
default_policy = asyncio.get_event_loop_policy()
assert isinstance(default_policy, asyncio.AbstractEventLoopPolicy)

try:
    asyncio.set_event_loop_policy(object())
    assert False, "expected TypeError"
except TypeError:
    pass

created = []

class CustomPolicy(asyncio.AbstractEventLoopPolicy):
    def __init__(self):
        self.loop = None
    def get_event_loop(self):
        if self.loop is None:
            self.loop = self.new_event_loop()
        return self.loop
    def set_event_loop(self, loop):
        self.loop = loop
    def new_event_loop(self):
        lp = default_policy.new_event_loop()
        created.append(lp)
        return lp

cp = CustomPolicy()
asyncio.set_event_loop_policy(cp)
assert asyncio.get_event_loop_policy() is cp

async def inner():
    rl = asyncio._get_running_loop()
    assert rl is not None
    assert rl is asyncio.get_running_loop()
    return 99

res = asyncio.run(inner(), debug=False)
assert res == 99
assert len(created) == 1
assert asyncio._get_running_loop() is None

asyncio.set_event_loop_policy(None)
assert asyncio.get_event_loop_policy() is default_policy
`
	runAsyncPolicyTest(t, src)
}

func TestAsyncioRunCustomLoopFactoryAndSleepDelegation(t *testing.T) {
	src := `
import asyncio

factory_calls = []

def custom_factory():
    lp = asyncio.new_event_loop()
    factory_calls.append(lp)
    return lp

async def work():
    await asyncio.sleep(0)
    return asyncio._get_running_loop()

got_loop = asyncio.run(work(), loop_factory=custom_factory)
assert len(factory_calls) == 1
assert got_loop is factory_calls[0]

# Verify _set_running_loop + asyncio.sleep delegation for a non-_EventLoop loop object.
class MiniFuture:
    def __init__(self):
        self.done_val = None
        self.is_done = False
    def cancelled(self):
        return False
    def set_result(self, v):
        self.done_val = v
        self.is_done = True

class MiniLoop:
    def __init__(self):
        self.soon = []
        self.later = []
    def create_future(self):
        return MiniFuture()
    def call_soon(self, cb, *args):
        self.soon.append((cb, args))
    def call_later(self, delay, cb, *args):
        self.later.append((delay, cb, args))

ml = MiniLoop()
asyncio._set_running_loop(ml)
assert asyncio._get_running_loop() is ml
assert asyncio.get_running_loop() is ml

f0 = asyncio.sleep(0, result="zero")
assert isinstance(f0, MiniFuture)
assert len(ml.soon) == 1
ml.soon[0][0](*ml.soon[0][1])
assert f0.is_done and f0.done_val == "zero"

f1 = asyncio.sleep(0.05, result="later")
assert isinstance(f1, MiniFuture)
assert len(ml.later) == 1
assert ml.later[0][0] == 0.05
ml.later[0][1](*ml.later[0][2])
assert f1.is_done and f1.done_val == "later"

asyncio._set_running_loop(None)
assert asyncio._get_running_loop() is None
`
	runAsyncPolicyTest(t, src)
}
