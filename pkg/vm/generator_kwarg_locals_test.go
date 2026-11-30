package vm_test

import "testing"

// TestGeneratorKwargCallPreservesLocals is a regression guard for a stack
// bookkeeping bug: a bound native method (or builtin) called with keyword
// arguments inside a generator unwraps and may grow the generator's private
// stack. The unwrap grew the backing slice but the OP_CALL_KW helper reported
// ctlNext, so the interpreter loop kept a stale stackPtr/locals pointing at the
// released (and cleared) old buffer while cold helpers read the new one. Every
// generator local was then corrupted after the call.
func TestGeneratorKwargCallPreservesLocals(t *testing.T) {
	runPySource(t, `
# 1. Bound native method with keyword argument, before the yield.
def g_sort_reverse():
    a = 11
    [3, 1, 2].sort(reverse=True)
    yield a

assert list(g_sort_reverse()) == [11]

def g_sort_key():
    a = 11
    ys = [3, 1, 2]
    ys.sort(key=lambda x: -x)
    yield a
    yield ys

assert list(g_sort_key()) == [11, [3, 2, 1]]

def g_split_kw():
    a = 11
    s = "a,b,c"
    parts = s.split(",", maxsplit=1)
    yield (a, parts)

assert list(g_split_kw()) == [(11, ['a', 'b,c'])]

# 2. Several locals stay intact around the kwarg call, including one after it.
def g_many_locals():
    a = 11
    b = 22
    xs = [3, 1, 2]
    xs.sort(reverse=True)
    yield (a, b, xs)
    c = 33
    "x,y".split(",", maxsplit=1)
    yield (a, b, c, xs)

assert list(g_many_locals()) == [(11, 22, [3, 2, 1]), (11, 22, 33, [3, 2, 1])]

# 3. Kwarg call after a suspension (resume path).
def g_kw_after_yield():
    a = 11
    yield ("first", a)
    [3, 1, 2].sort(reverse=True)
    yield ("second", a)

assert list(g_kw_after_yield()) == [('first', 11), ('second', 11)]

# 4. Control: a bound native call with no keyword arguments never grows the
# stack through the unwrap and must keep working.
def g_setdefault():
    a = 11
    d = {}
    d.setdefault('x', 1)
    yield a

assert list(g_setdefault()) == [11]

# 5. yield from chain: every delegated level keeps its locals.
def inner():
    a = 11
    [3, 1, 2].sort(reverse=True)
    yield a

def middle():
    m = 22
    yield from inner()
    yield m

def outer():
    o = 33
    yield from middle()
    "p q r".split(" ", maxsplit=2)
    yield o

assert list(outer()) == [11, 22, 33]

# 6. Nested comprehension inside a generator still sees all locals.
def g_comp():
    a = 11
    parts = "a b c".split()
    xs = [w for w in parts]
    ys = [x for x in xs if x < "c"]
    yield (a, xs, ys)

assert list(g_comp()) == [(11, ['a', 'b', 'c'], ['a', 'b'])]
`)
}

// TestAsyncGeneratorKwargCallPreservesLocals covers the coroutine and async
// generator frame variants of the same grow-in-unwrap hazard.
func TestAsyncGeneratorKwargCallPreservesLocals(t *testing.T) {
	runPySource(t, `
import asyncio

async def coro():
    a = 11
    [3, 1, 2].sort(reverse=True)
    await asyncio.sleep(0)
    return a

async def agen():
    a = 11
    [3, 1, 2].sort(reverse=True)
    yield a
    b = 22
    "x,y".split(",", maxsplit=1)
    await asyncio.sleep(0)
    yield b
    yield a + b

async def main():
    assert await coro() == 11
    seen = []
    async for v in agen():
        seen.append(v)
    assert seen == [11, 22, 33]
    comp = [v async for v in agen()]
    assert comp == [11, 22, 33]
    return True

assert asyncio.run(main()) is True
`)
}
