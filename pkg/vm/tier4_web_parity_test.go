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

// TestTier4SysIntMaxStrDigitsAndOperatorParity covers pure-Go
// sys.get_int_max_str_digits / set_int_max_str_digits validation, operator
// dunder dispatch (including __length_hint__), and indirect weakref.ref calls.
func TestTier4SysIntMaxStrDigitsAndOperatorParity(t *testing.T) {
	runSnippet(t, `
import operator, sys, weakref

assert sys.get_int_max_str_digits() == 4300
sys.set_int_max_str_digits(0)
assert sys.get_int_max_str_digits() == 0
sys.set_int_max_str_digits(1000)
assert sys.get_int_max_str_digits() == 1000
for bad in (-1, 1, 639):
    try:
        sys.set_int_max_str_digits(bad)
        raise AssertionError(f"expected ValueError for {bad}")
    except ValueError:
        pass
try:
    sys.set_int_max_str_digits(10 ** 10)
    raise AssertionError("expected OverflowError")
except OverflowError:
    pass
try:
    sys.set_int_max_str_digits("bad")
    raise AssertionError("expected TypeError")
except TypeError:
    pass
sys.set_int_max_str_digits(4300)

class CustomOps:
    def __truediv__(self, other):
        return ("truediv", other)
    def __floordiv__(self, other):
        return ("floordiv", other)
    def __mod__(self, other):
        return ("mod", other)
    def __pow__(self, other):
        return ("pow", other)
    def __invert__(self):
        return "invert"
    def __length_hint__(self):
        return 7

class CustomLen:
    def __len__(self):
        return 5

c = CustomOps()
assert operator.truediv(c, 3) == ("truediv", 3)
assert operator.floordiv(c, 3) == ("floordiv", 3)
assert operator.mod(c, 3) == ("mod", 3)
assert operator.pow(c, 2) == ("pow", 2)
assert operator.invert(c) == "invert"
assert operator.length_hint(c, 0) == 7
assert operator.length_hint(CustomLen(), 0) == 5

def target():
    return 42

r = weakref.ref
w1 = weakref.ref(target, None)
w2 = r(target, None)
assert w1() is target
assert w2() is target
`)
}

func TestTier4PureGoTailAndArgCountParity(t *testing.T) {
	runSnippet(t, `
import io, sys

# dict subclass with custom __hash__ must be usable as dict/set key
class FrozenLikeDict(dict):
    def __hash__(self):
        return hash(tuple(sorted(self.items())))

fd = FrozenLikeDict(a=1, b=2)
assert len({fd}) == 1
assert {fd: "ok"}[FrozenLikeDict(a=1, b=2)] == "ok"

# descriptor-based __class__ spoofing (LocalProxy style)
class ClassProxyDesc:
    def __get__(self, obj, objtype=None):
        if obj is None:
            return self
        return type(obj._val)

class Proxy:
    __class__ = ClassProxyDesc()
    def __init__(self, v):
        self._val = v

assert isinstance(Proxy(42), int)
assert isinstance(Proxy([]), list)
assert not isinstance(Proxy("hi"), int)

# int() enforces sys.set_int_max_str_digits
sys.set_int_max_str_digits(640)
try:
    int("1" * 641)
    raise AssertionError("expected ValueError for 641 digits")
except ValueError:
    pass
assert int("1" * 640) > 0
sys.set_int_max_str_digits(4300)

# BytesIO.closed and StringIO TextIOBase inheritance
bio = io.BytesIO(b"abc")
assert bio.closed is False
bio.close()
assert bio.closed is True
assert issubclass(io.StringIO, io.TextIOBase)
assert isinstance(io.StringIO("x"), io.TextIOBase)

# co_argcount excludes kwonly args even when **kw is present
def copy_like(self, *, schema=None, **kw):
    return self
co = copy_like.__code__
assert co.co_argcount == 1
assert co.co_kwonlyargcount == 1
assert len(co.co_varnames) == 3
`)
}
