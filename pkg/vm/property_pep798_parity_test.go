package vm_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestPropertySubclassAndRuntimeParity(t *testing.T) {
	prevMT := val.IsMultiThreaded()
	t.Cleanup(func() { val.SetMultiThreaded(prevMT) })
	runDiffCPython315(t, "PropertySubclassing", `
class CachedProp(property):
    def __init__(self, fget, name=None, doc=None):
        super().__init__(fget, doc=doc)
        self.__name__ = name or fget.__name__
        self.calls = 0

    def __get__(self, obj, owner=None):
        if obj is None:
            return self
        if self.__name__ not in obj.__dict__:
            self.calls += 1
            obj.__dict__[self.__name__] = self.fget(obj)
        return obj.__dict__[self.__name__]

    def __set__(self, obj, value):
        obj.__dict__[self.__name__] = value

    def __delete__(self, obj):
        obj.__dict__.pop(self.__name__, None)

class Box:
    @CachedProp
    def value(self):
        """computed value"""
        return 21 * 2

b = Box()
print("first:", b.value, Box.value.calls, Box.value.__doc__, Box.value.__name__)
print("cached:", b.value, Box.value.calls)
b.value = 99
print("overridden:", b.value)
del b.value
print("recomputed:", b.value, Box.value.calls)

class SubProp(property):
    pass

sp = SubProp(lambda self: 1)
sp2 = sp.setter(lambda self, v: None)
print("setter_preserves_subclass:", type(sp2) is SubProp)

try:
    property(lambda self: 1).extra = 5
except AttributeError:
    print("plain_property_no_dict: True")
`)

	runDiffCPython315(t, "MethodRemoveAndFileOpenSemantics", `
import io
import os
import tempfile

names = ["z", "file_input", "a"]
names.sort()
names.remove("file_input")
names.insert(0, "file_input")
print("list_remove:", names)

s = {"x", "y"}
s.remove("x")
print("set_remove:", sorted(s))

try:
    os.remove("/tmp/nonexistent_fython_parity_probe_file_12345")
except FileNotFoundError:
    print("os_remove_missing: FileNotFoundError")

d = tempfile.mkdtemp()
try:
    try:
        io.open(d, "rb")
    except IsADirectoryError:
        print("open_dir: IsADirectoryError")

    target = os.path.join(d, "custom.txt")
    called = []
    def my_opener(path, flags):
        called.append(os.path.basename(path))
        return os.open(path, flags | os.O_CREAT, 0o600)
    with io.open(target, "w", opener=my_opener) as f:
        f.write("hello")
    with io.open(target, "r") as f:
        print("opener_rt:", called, f.read())
    os.remove(target)
finally:
    os.rmdir(d)
`)

	tmpDir := t.TempDir()
	innerMod := filepath.Join(tmpDir, "inner_catch.py")
	if err := os.WriteFile(innerMod, []byte(`
try:
    import nonexistent_optional_dep_xyz
except ImportError:
    nonexistent_optional_dep_xyz = None
VALUE = ("ok", nonexistent_optional_dep_xyz is None)
`), 0o644); err != nil {
		t.Fatal(err)
	}
	outerMod := filepath.Join(tmpDir, "outer_uncaught.py")
	if err := os.WriteFile(outerMod, []byte(`
import nonexistent_hard_dep_xyz
`), 0o644); err != nil {
		t.Fatal(err)
	}

	runDiffCPython315(t, "ImportExceptionHygieneAndMarshalCode", `
import marshal
import inner_catch

print("inner_caught:", inner_catch.VALUE)
try:
    import outer_uncaught
except ModuleNotFoundError as e:
    print("outer_exc:", type(e).__name__, "nonexistent_hard_dep_xyz" in str(e))

src = """
def check(x):
    try:
        if x in {"a", "b"}:
            return 1
        raise KeyError("miss")
    except KeyError:
        return 2
"""
co = compile(src, "<m>", "exec")
co2 = marshal.loads(marshal.dumps(co))
ns = {}
exec(co2, ns)
print("marshal_rt:", ns["check"]("a"), ns["check"]("z"))
`, tmpDir)

	runDiffCPython315(t, "AsyncioSurfaceAndCrossThreadRunner", `
import asyncio
import asyncio.base_events
import asyncio.subprocess
import threading
import types

print("exports:",
    hasattr(asyncio, "AbstractEventLoop"),
    hasattr(asyncio, "BaseEventLoop"),
    hasattr(asyncio, "Protocol"),
    hasattr(asyncio, "Transport"),
    hasattr(asyncio, "eager_task_factory"),
    isinstance(asyncio.eager_task_factory.__code__, types.CodeType),
    hasattr(asyncio.base_events, "_run_until_complete_cb"),
    hasattr(asyncio.subprocess, "SubprocessStreamProtocol"),
)
print("ga_callable:", list[int]([1, 2, 3]))

main_tid = threading.get_ident()
results = {}
ready = threading.Event()
done = threading.Event()
loop_box = []
stop_ev_box = []

def bg_worker():
    with asyncio.Runner() as runner:
        async def body():
            loop = asyncio.get_running_loop()
            loop_box.append(loop)
            ev = asyncio.Event()
            stop_ev_box.append(ev)
            results["bg_tid_diff"] = threading.get_ident() != main_tid
            async def noop():
                await asyncio.sleep(0)
            t = loop.create_task(noop())
            cb_ran = []
            t.add_done_callback(lambda fut: cb_ran.append(fut.done()))
            await t
            await asyncio.sleep(0)
            results["cb_ran"] = cb_ran
            ready.set()
            await ev.wait()
            return "finished"
        results["ret"] = runner.run(body())
    done.set()

th = threading.Thread(target=bg_worker)
th.start()
ready.wait(timeout=15)
try:
    asyncio.get_running_loop()
    results["main_has_loop"] = True
except RuntimeError:
    results["main_has_loop"] = False
loop_box[0].call_soon_threadsafe(stop_ev_box[0].set)
done.wait(timeout=15)
th.join(timeout=15)
print("runner:", results["bg_tid_diff"], results["main_has_loop"], results["cb_ran"], results["ret"])
`)
}

func TestPEP798ComprehensionUnpackingParity(t *testing.T) {
	runDiffCPython315(t, "PEP798UnpackingAllForms", `
import ast
import asyncio

xs = [[1, 2], [], [3, 4]]
print("list_comp:", [*x for x in xs])
print("set_comp:", sorted({*x for x in [[1, 2], [2, 3], [3, 4]]}))
print("dict_comp:", {**d for d in [{"a": 1, "b": 2}, {"b": 20, "c": 3}]})
print("gen_exp:", list((*x for x in xs)))
print("call_gen_exp:", list(*x for x in xs))

# Nested for and if filters (stack depth alignment)
matrix = [[[1, 2], [3]], [[4, 5], [6]]]
print("nested_list:", [*c for row in matrix for c in row if len(c) > 1])
print("nested_set:", sorted({*c for row in matrix for c in row if sum(c) >= 3}))
dmat = [[{"a": 1}, {"b": 2}], [{"b": 9}, {"c": 3}]]
print("nested_dict:", {**d for row in dmat for d in row if len(d) == 1})
print("nested_gen:", list((*c for row in matrix for c in row if len(c) == 2)))

# Mapping-only semantics for {**d for d in ds}: non-mapping must raise TypeError
try:
    _ = {**x for x in [[("a", 1)]]}
    print("non_mapping_err: NONE")
except TypeError:
    print("non_mapping_err: TypeError")

# Async comprehensions
async def run_async():
    async def agen(items):
        for it in items:
            yield it
    a = [*x async for x in agen([[1, 2], [3]])]
    b_set = {*x async for x in agen([[1, 2], [2, 3]])}
    b = sorted(b_set)
    c = {**d async for d in agen([{"x": 1}, {"y": 2}])}
    d = []
    async for v in (*x async for x in agen([[7, 8], [9]])):
        d.append(v)
    print("async_pep798:", a, b, c, d)

asyncio.run(run_async())

# AST parse -> unparse -> compile round-trip
for expr in [
    "[*x for x in [[1, 2], [3]]]",
    "{*x for x in [[1, 2], [2, 3]]}",
    "{**d for d in [{'a': 1}, {'b': 2}]}",
    "list((*x for x in [[1, 2], [3]]))",
    "list(*x for x in [[1, 2], [3]])",
]:
    tree = ast.parse(expr, mode="eval")
    rt = ast.unparse(tree)
    v1 = eval(compile(tree, "<ast>", "eval"))
    v2 = eval(compile(ast.parse(rt, mode="eval"), "<rt>", "eval"))
    print("ast_rt:", v1 == v2, sorted(v1) if isinstance(v1, set) else v1)

# Invalid positions must raise SyntaxError
for bad in [
    "[**d for d in ds]",
    "{*x: 1 for x in xs}",
    "{1: *x for x in xs}",
    "f(1, *x for x in xs)",
]:
    try:
        compile(bad, "<bad>", "eval")
        print("bad_ok:", bad)
    except SyntaxError:
        print("bad_syntax_err:", bad)
`)
}
