package vm_test

import "testing"

// TestTier4AsyncComprehensionAndBoundIterator verifies async comprehensions
// inside call arguments and Go-proxy bound iterator methods stored on classes.
func TestTier4AsyncComprehensionAndBoundIterator(t *testing.T) {
	runSnippet(t, `
import asyncio, itertools, threading

async def agen():
    for i in range(4):
        yield i

async def main():
    assert list([x async for x in agen()]) == [0, 1, 2, 3]
    assert sum([x async for x in agen()]) == 6
    assert {x: x * x async for x in agen()} == {0: 0, 1: 1, 2: 4, 3: 9}
    assert {x async for x in agen()} == {0, 1, 2, 3}
    assert [str(x) async for x in agen() if x % 2 == 0] == ["0", "2"]
    assert len([x async for x in agen()]) == 4
    assert list([x * 2 async for x in agen()]) == [0, 2, 4, 6]

    class Counter:
        tick = itertools.count().__next__

    c = Counter()
    assert Counter.tick() == 0
    assert c.tick() == 1
    assert Counter.tick() == 2
    assert c.tick() == 3

asyncio.run(main())

seen = []
def worker():
    seen.append("done")
th = threading.Thread(target=worker)
th.start()
th.join()
assert not th.is_alive()
assert seen == ["done"]
`)
}

// TestTier4ContextVarsGather verifies ContextVar isolation across asyncio
// tasks and restoration in the parent context.
func TestTier4ContextVarsGather(t *testing.T) {
	runSnippet(t, `
import asyncio, contextvars

var = contextvars.ContextVar("var", default=1)

async def worker(v):
    var.set(v)
    await asyncio.sleep(0)
    return var.get()

async def main():
    assert var.get() == 1
    a, b = await asyncio.gather(worker(2), worker(3))
    assert (a, b, var.get()) == (2, 3, 1)

asyncio.run(main())
`)
}
