package vm_test

import (
	"testing"
)

func TestGeneratorStackReuseStress(t *testing.T) {
	runSnippet(t, `
def gen(n):
    for i in range(n):
        yield i * 2

# list/tuple/sum/join drains
assert list(gen(100)) == [i*2 for i in range(100)]
assert tuple(gen(50)) == tuple(i*2 for i in range(50))
assert sum(gen(100)) == sum(i*2 for i in range(100))
assert "".join(str(x) for x in gen(20)) == "".join(str(i*2) for i in range(20))

# yield from delegation chain
def inner(n):
    for i in range(n):
        yield i
def outer(n):
    yield from inner(n)
assert list(outer(100)) == list(range(100))

# exception + close paths recycle only on terminal state
def exc_gen():
    try:
        yield 1
        yield 2
    except GeneratorExit:
        raise
g = exc_gen()
assert next(g) == 1
g.close()
try:
    next(g)
    raise AssertionError("closed gen should raise")
except StopIteration:
    pass

def throw_gen():
    try:
        yield 1
    except ValueError as e:
        yield f"caught:{e}"
g2 = throw_gen()
assert next(g2) == 1
assert g2.throw(ValueError("x")) == "caught:x"

# traceback/frame inspection while suspended must not recycle
import traceback
def tb_gen():
    yield 1
    yield 2
g3 = tb_gen()
assert next(g3) == 1
tb = traceback.extract_stack()
assert tb is not None
assert list(g3) == [2]

# many small generators stress pool tiers
for _ in range(500):
    assert list(gen(10)) == [i*2 for i in range(10)]
`)
}

func TestAsyncGenYieldFromReuse(t *testing.T) {
	runSnippet(t, `
import asyncio

async def agen(n):
    for i in range(n):
        yield i

async def main():
    out = []
    async for x in agen(50):
        out.append(x)
    assert out == list(range(50))
    # asyncgen asend/athrow/aclose paths
    ag = agen(5)
    assert await ag.asend(None) == 0
    assert await ag.asend(None) == 1
    await ag.aclose()
    return True

assert asyncio.run(main()) is True

# sync yield-from with send
def inner():
    x = yield 1
    yield x + 1
def outer():
    yield from inner()
g = outer()
assert next(g) == 1
assert g.send(10) == 11
`)
}
