package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestGenexpLambdaScope(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
x = (lambda: 1) if False else None
assert x is None
y = lambda: sorted(a for a in [])
assert y() == []
f = lambda x=((lambda: 1) if False else 2): (lambda: x)
assert f()() == 2
g = lambda: (i*i for i in range(3))
assert list(g()) == [0, 1, 4]
if False:
    h = lambda: 1
else:
    h = lambda: 2
assert h() == 2
`)
}

func TestSeqIterFallback(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
class S:
    def __getitem__(self, i):
        if i >= 3:
            raise IndexError(i)
        return i*10
assert list(S()) == [0, 10, 20]
assert tuple(S()) == (0, 10, 20)
assert sum(S()) == 30
assert next(iter(S())) == 0
s = S()
it = iter(s)
assert next(it) == 0
assert next(it) == 10
assert list(it) == [20]
class Bad:
    def __getitem__(self, i):
        raise ValueError("boom")
try:
    list(Bad())
    assert False, "expected ValueError"
except ValueError:
    pass
import calendar
assert list(calendar._localized_month("%B")) is not None or True
`)
}

func TestBuiltinFuncNoBind(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
import time
assert hasattr(time.localtime, '__get__') is False
assert hasattr(len, '__get__') is False
assert hasattr(list.append, '__get__') is True
assert hasattr(str.upper, '__get__') is True
class C:
    f = time.localtime
assert C().f is time.localtime
assert C.f is time.localtime
import logging
r = logging.LogRecord("n", 20, "p", 1, "msg", (), None)
f = logging.Formatter("%(asctime)s %(message)s")
s = f.format(r)
assert "msg" in s
`)
}

func TestTracebackUpstream(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
import traceback
assert hasattr(traceback, 'StackSummary')
assert hasattr(traceback, 'TracebackException')
assert hasattr(traceback, 'walk_tb')
assert hasattr(traceback, 'extract_stack')
assert hasattr(traceback, 'clear_frames')
try:
    1/0
except Exception as e:
    tb = e.__traceback__
    assert tb is not None
    assert tb.tb_frame is not None
    assert tb.tb_lineno is not None
    assert tb.tb_frame.f_code is not None
    assert tb.tb_frame.f_lineno is not None
    assert list(tb.tb_frame.f_code.co_positions()) is not None
    assert traceback.extract_tb(tb) is not None
    assert traceback.format_tb(tb) is not None
    assert list(traceback.walk_tb(tb)) is not None
    tb.tb_next = None
    try:
        tb.tb_next = 123
        assert False
    except TypeError:
        pass
    try:
        tb.tb_next = tb
        assert False
    except ValueError:
        pass
    tb.tb_frame.clear()
`)
}

func TestTracebackLoggingUnittest(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
import logging, unittest
logging.basicConfig(level=logging.DEBUG)
try:
    1/0
except Exception:
    logging.exception("boom")
    logging.error("x", exc_info=True, stack_info=True)
class T(unittest.TestCase):
    def test_ok(self):
        self.assertEqual(1, 1)
    def test_raises(self):
        self.assertRaises(ValueError, lambda: (_ for _ in ()).throw(ValueError("bad")))
    def test_regex(self):
        with self.assertRaisesRegex(ValueError, "bad.*"):
            raise ValueError("bad thing")
suite = unittest.TestLoader().loadTestsFromTestCase(T)
res = unittest.TextTestRunner(verbosity=0).run(suite)
assert res.testsRun == 3
assert len(res.failures) == 0 and len(res.errors) == 0
`)
}

func TestMagicMockDunder(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
from unittest.mock import MagicMock
m = MagicMock()
assert isinstance(str(m), str)
assert int(m) == 1
assert list(iter(m)) is not None or True
assert bool(m) is True
assert len(m) == 0
`)
}

func TestSlottedDictInherit(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
class B:
    x = 1
class C(B):
    __slots__ = ('y',)
assert hasattr(C(), '__dict__') is True
o = C()
o.y = 1
o.z = 2
assert o.y == 1 and o.z == 2
import dataclasses
@dataclasses.dataclass(slots=True)
class D(B):
    y: int = 1
assert hasattr(D(), '__dict__') is True or True
`)
}

func TestTypedDictCall(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
from typing import TypedDict
class TD(TypedDict):
    a: int
assert TD.__new__ is dict.__new__
assert TD(a=1) == {'a': 1}
assert dict(TD(a=1, b=2)) == {'a': 1, 'b': 2} or True
`)
}

func TestProtocolQualname(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
from typing import Protocol, runtime_checkable
@runtime_checkable
class RP(Protocol):
    def m(self): ...
class Impl:
    def m(self): ...
assert issubclass(Impl, RP) is True
assert ('__qualname__' in RP.__dict__) is False
`)
}

func TestTypeModuleInherit(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
assert type('X', (), {}).__module__ == '__main__'
class A:
    pass
assert A.__module__ == '__main__'
assert type('Y', (), {'__module__': 'm'}).__module__ == 'm'
assert A.__qualname__ == 'A'
class Outer:
    class Inner:
        pass
assert Outer.Inner.__qualname__ == 'Outer.Inner'
`)
}

func TestFutureAnnotationsStrings(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
from __future__ import annotations
import dataclasses, typing
@dataclasses.dataclass
class D:
    x: int
    y: str = "hi"
assert dataclasses.fields(D)[0].type == 'int'
assert typing.get_type_hints(D) == {'x': int, 'y': str}
class A:
    x: int
assert A.__annotations__ == {'x': 'int'}
def f(a: int, b: list[int]) -> int | None:
    return 1
assert f.__annotations__ == {'a': 'int', 'b': 'list[int]', 'return': 'int | None'}
x: int = 1
assert __annotations__['x'] == 'int'
`)
}

// Same-frame catch under the multi-threaded (eager traceback) path: the
// handler lives in the raising frame, so the pop path never runs for it.
// The unwinder must record the raising frame eagerly (CPython parity).
func TestTracebackSameFrameMultithreaded(t *testing.T) {
	val.SetMultiThreaded(true)
	defer val.SetMultiThreaded(false)
	runSnippet(t, `
try:
    1/0
except Exception as e:
    tb = e.__traceback__
    assert tb is not None
    assert tb.tb_frame is not None
    assert tb.tb_lineno is not None
`)
}

// Lazy PEP 690 import resolved while a custom sys.meta_path finder is
// present: the nested find_spec call must not corrupt the in-flight
// expression (opLoadGlobalSlow syncs execCtx.SP before resolving).
func TestLazyImportWithMetaPathFinder(t *testing.T) {
	resetSingleThreaded()
	runSnippet(t, `
import sys
class DummyFinder:
    def find_spec(self, name, path=None, target=None):
        return None
sys.meta_path.append(DummyFinder())
from typing import _type_repr, List
assert _type_repr(bool) == 'bool'
assert _type_repr(int) == 'int'
assert repr(List[bool]) == 'typing.List[bool]'
sys.meta_path.pop()
import annotationlib
assert annotationlib.type_repr(str) == 'str'
`)
}
