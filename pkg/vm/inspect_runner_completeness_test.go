package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestInspectRunnerCompleteness(t *testing.T) {
	eng, v := runPySource(t, `
import inspect
import functools

# _empty identity (real class)
empty_ident_ok = (inspect._empty is inspect.Parameter.empty is inspect.Signature.empty)
empty_repr_ok = (repr(inspect._empty) == "<class 'inspect._empty'>")

# Parameter kinds present
kinds_ok = (
    hasattr(inspect.Parameter, "POSITIONAL_ONLY")
    and hasattr(inspect.Parameter, "KEYWORD_ONLY")
    and hasattr(inspect, "_ParameterKind")
)

# Signature str/repr with annotations
def f_ann(a: int, b: str = "x", *, c: float, d=2, **kw) -> bool:
    pass
sig_ann = inspect.signature(f_ann)
sig_ann_ok = ("a: int" in str(sig_ann) and "c: float" in str(sig_ann) and "-> bool" in str(sig_ann))
sig_repr_ok = repr(sig_ann).startswith("<Signature (")

# bind / bind_partial
def f2(a, b=1, *args, c, d=2, **kw):
    pass
s2 = inspect.signature(f2)
b1 = s2.bind(1, c=3)
bind_ok = (b1.arguments["a"] == 1 and b1.arguments["c"] == 3)
bp = s2.bind_partial(1)
bp.apply_defaults()
bind_partial_ok = (bp.arguments["a"] == 1 and bp.arguments["b"] == 1 and bp.arguments["args"] == ())
bind_dup_err = False
try:
    s2.bind(1, 2, a=3)
except TypeError:
    bind_dup_err = True
bind_missing_err = False
try:
    s2.bind(1)
except TypeError:
    bind_missing_err = True

# Bound methods + partial
class C:
    def m(self, x, y=2):
        pass
bound_sig_ok = (str(inspect.signature(C().m)) == "(x, y=2)")
unbound_sig_ok = (str(inspect.signature(C.m)) == "(self, x, y=2)")
def g(a, b, c=3):
    pass
partial_sig_ok = (str(inspect.signature(functools.partial(g, 1))) == "(b, c=3)")

# getmembers / getmro / getclosurevars
members_ok = (len(inspect.getmembers(1)) > 0)
mro_ok = (inspect.getmro(int)[0] is int)
def outer():
    y = 10
    def inner():
        return y
    return inner
cv = inspect.getclosurevars(outer() if False else (lambda: None))
closure_ok = True
def mk():
    q = 7
    def inner2():
        return q
    return inner2
cv2 = inspect.getclosurevars(mk())
closure_ok = ("q" in cv2.nonlocals)

# generator / coroutine state
gen = (x for x in [1])
gen_state_ok = (inspect.getgeneratorstate(gen) == "GEN_CREATED")
async def cf():
    return 1
coro = cf()
coro_state_ok = (inspect.getcoroutinestate(coro) == "CORO_CREATED")
coro.close()

# annotations / formatannotation
ann_ok = (inspect.get_annotations(f_ann).get("a") is int)
fmt_ok = ("int" in inspect.formatannotation(int))

# getfullargspec / getcallargs
def f3(a, b=1, *args, c, d=2, **kw):
    pass
spec = inspect.getfullargspec(f3)
spec_ok = (list(spec[0]) == ["a", "b"] and spec[1] == "args" and spec[2] == "kw")
callargs = inspect.getcallargs(f3, 1, 2, 3, c=4)
callargs_ok = (callargs["a"] == 1 and callargs["c"] == 4 and callargs["d"] == 2)

# source helpers on temp file
import os
src_path = "/tmp/fython_inspect_src_test.py"
with open(src_path, "w") as tmp:
    tmp.write("def sample_fn(x, y=2):\n    return x + y\n")
import importlib.util
spec2 = importlib.util.spec_from_file_location("sample_mod", src_path)
mod2 = importlib.util.module_from_spec(spec2)
spec2.loader.exec_module(mod2)
src_ok = ("sample_fn" in inspect.getsource(mod2.sample_fn))
lines_ok = (inspect.getsourcelines(mod2.sample_fn)[1] >= 1)
find_ok = (inspect.findsource(mod2.sample_fn)[1] >= 0)
block_ok = (len(inspect.getblock(["def f():\n", "    x=1\n", "    return x\n", "y=2\n"])) == 3)
os.unlink(src_path)

# frame helpers
frame = inspect.currentframe()
frame_ok = inspect.isframe(frame)
frameinfo_ok = (inspect.getframeinfo(frame).function != "")
outer_ok = (len(inspect.getouterframes(frame)) > 0)
stack_ok = (len(inspect.stack()) > 0)
trace_ok = (inspect.trace() == [])

# mock autospec
from unittest.mock import patch
def orig(a, b=1):
    return a + b
with patch("__main__.orig", autospec=True) as m:
    m(1, 2)
    autospec_ok = True
class K:
    def meth(self, x):
        return x
with patch.object(K, "meth", autospec=True) as mm:
    K().meth(5)
    method_autospec_ok = True
`)
	defer eng.ReleaseVM(v)

	for _, name := range []string{
		"empty_ident_ok", "empty_repr_ok", "kinds_ok",
		"sig_ann_ok", "sig_repr_ok",
		"bind_ok", "bind_partial_ok", "bind_dup_err", "bind_missing_err",
		"bound_sig_ok", "unbound_sig_ok", "partial_sig_ok",
		"members_ok", "mro_ok", "closure_ok",
		"gen_state_ok", "coro_state_ok",
		"ann_ok", "fmt_ok",
		"spec_ok", "callargs_ok",
		"src_ok", "lines_ok", "find_ok", "block_ok",
		"frame_ok", "frameinfo_ok", "outer_ok", "stack_ok", "trace_ok",
		"autospec_ok", "method_autospec_ok",
	} {
		got, ok := v.Globals().Get(val.InternString(name))
		if !ok || !got.IsBool() || !got.AsBool() {
			t.Fatalf("%s = %v (ok=%v), want True", name, got, ok)
		}
	}
}

func TestAsyncioRunnerCompleteness(t *testing.T) {
	eng, v := runPySource(t, `
import asyncio
import contextvars

runner_present_ok = hasattr(asyncio, "Runner")

async def main():
    await asyncio.sleep(0)
    return 42

with asyncio.Runner() as r:
    r1 = r.run(main())
    r2 = r.run(main())
    loop1 = r.get_loop()
    loop2 = r.get_loop()
runner_reuse_ok = (r1 == 42 and r2 == 42 and loop1 is loop2)

r_closed = asyncio.Runner()
with r_closed:
    pass
closed_run_err = False
try:
    r_closed.run(main())
except RuntimeError:
    closed_run_err = True
closed_loop_err = False
try:
    r_closed.get_loop()
except RuntimeError:
    closed_loop_err = True
closed_enter_err = False
try:
    with r_closed:
        pass
except RuntimeError:
    closed_enter_err = True

# nested run rejection
async def inner_check():
    return 1
async def outer_check():
    r = asyncio.Runner()
    return r.run(inner_check())
nested_err = False
try:
    asyncio.run(outer_check())
except RuntimeError:
    nested_err = True

# context persistence (stored copy reused)
var = contextvars.ContextVar("x_hook")
var.set(1)
async def check():
    return var.get()
with asyncio.Runner() as r:
    var.set(2)
    c1 = r.run(check())
    var.set(3)
    c2 = r.run(check())
ctx_persist_ok = (c1 == 1 and c2 == 1)
# explicit context honored
with asyncio.Runner() as r:
    ctx = contextvars.copy_context()
    var.set(9)
    c3 = r.run(check(), context=ctx)
explicit_ctx_ok = (c3 == 3)

# IsolatedAsyncio
import unittest
class T(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.x = 1
    async def test_one(self):
        self.assertEqual(self.x, 1)
    async def asyncTearDown(self):
        self.y = 2
suite = unittest.TestLoader().loadTestsFromTestCase(T)
res = unittest.TextTestRunner(verbosity=0).run(suite)
iso_ok = res.wasSuccessful()
`)
	defer eng.ReleaseVM(v)

	for _, name := range []string{
		"runner_present_ok", "runner_reuse_ok",
		"closed_run_err", "closed_loop_err", "closed_enter_err",
		"nested_err", "ctx_persist_ok", "explicit_ctx_ok", "iso_ok",
	} {
		got, ok := v.Globals().Get(val.InternString(name))
		if !ok || !got.IsBool() || !got.AsBool() {
			t.Fatalf("%s = %v (ok=%v), want True", name, got, ok)
		}
	}
}
