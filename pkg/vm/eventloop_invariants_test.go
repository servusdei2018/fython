package vm_test

import (
	"testing"
)

func TestTypePrepareAndAsyncgenHooks(t *testing.T) {
	src := `
import sys

ns = type.__prepare__('Sample', (object,))
assert type(ns) is dict and ns == {}

h0 = sys.get_asyncgen_hooks()
assert h0.firstiter is None and h0.finalizer is None
assert len(h0) == 2

def f1(agen): pass
def f2(agen): pass

sys.set_asyncgen_hooks(f1)
h1 = sys.get_asyncgen_hooks()
assert h1.firstiter is f1 and h1.finalizer is None

sys.set_asyncgen_hooks(finalizer=f2)
h2 = sys.get_asyncgen_hooks()
assert h2.firstiter is f1 and h2.finalizer is f2

sys.set_asyncgen_hooks(firstiter=None)
h3 = sys.get_asyncgen_hooks()
assert h3.firstiter is None and h3.finalizer is f2

sys.set_asyncgen_hooks(None, None)
h4 = sys.get_asyncgen_hooks()
assert h4.firstiter is None and h4.finalizer is None

result = "OK"
`
	_, v := runPy(t, src)
	if got := getGlobal(t, v, "result").AsString(); got != "OK" {
		t.Fatalf("got %q, want OK", got)
	}
}

func TestCoroutineSendRaisesStopIteration(t *testing.T) {
	src := `
async def value_coro():
    return 42

c = value_coro()
send_fn = getattr(c, "send")
try:
    send_fn(None)
    raise AssertionError("expected StopIteration")
except StopIteration as e:
    assert e.value == 42
result = "OK"
`
	_, v := runPy(t, src)
	if got := getGlobal(t, v, "result").AsString(); got != "OK" {
		t.Fatalf("got %q, want OK", got)
	}
}

func TestExternalEventLoopTaskAndGatherParity(t *testing.T) {
	src := `
import asyncio, contextvars

class MiniLoop:
    def __init__(self):
        self._ready = []
        self._closed = False
    def create_future(self):
        return _MiniFuture(self)
    def call_soon(self, cb, *args):
        self._ready.append((cb, args))
    def create_task(self, coro, *, name=None, context=None):
        return asyncio.Task(coro, loop=self, name=name, context=context)
    def run_until_complete(self, aw):
        if not hasattr(aw, 'add_done_callback'):
            aw = asyncio.ensure_future(aw, loop=self)
        while not aw.done() and self._ready:
            cb, args = self._ready.pop(0)
            cb(*args)
        assert aw.done()
        return aw.result()

class _MiniFuture:
    def __init__(self, loop):
        self._loop = loop
        self._done = False
        self._res = None
        self._exc = None
        self._cbs = []
    def done(self): return self._done
    def result(self):
        if self._exc is not None:
            raise self._exc
        return self._res
    def exception(self): return self._exc
    def set_result(self, v):
        self._res = v
        self._done = True
        for cb in list(self._cbs):
            self._loop.call_soon(cb, self)
    def set_exception(self, e):
        self._exc = e
        self._done = True
        for cb in list(self._cbs):
            self._loop.call_soon(cb, self)
    def add_done_callback(self, cb):
        if self._done:
            self._loop.call_soon(cb, self)
        else:
            self._cbs.append(cb)

cv = contextvars.ContextVar("cv", default="init")
cv.set("outer")

async def worker(tag, val):
    cv.set(val)
    return (tag, cv.get())

loop = MiniLoop()
t1 = loop.create_task(worker("a", 1))
t2 = loop.create_task(worker("b", 2))
result = repr(([loop.run_until_complete(t1), loop.run_until_complete(t2)], cv.get()))
`
	_, v := runPy(t, src)
	got := getGlobal(t, v, "result").AsString()
	want := "([('a', 1), ('b', 2)], 'outer')"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
