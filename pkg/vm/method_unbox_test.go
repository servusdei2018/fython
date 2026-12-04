package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

func TestMethodUnboxFycVersion(t *testing.T) {
	if vm.FycVersion != 14 {
		t.Fatalf("FycVersion = %d, want 14", vm.FycVersion)
	}
}

func TestMethodUnboxRewriteVerification(t *testing.T) {
	eng, v := runPySource(t, `
class Box:
    def add(self, a, b=0, *, c=0):
        return a + b + c

    def var(self, *args, **kwargs):
        return (args, kwargs)

def helper():
    return 1

def call_kw_fast(o, x):
    return o.add(x, b=2, c=3)

def call_kw_only(o):
    return o.add(a=1, b=2, c=3)

def call_kw_plain_attr(o, x):
    return (o,)[0].add(x, b=2, c=3)

def call_kw_impure(o):
    return o.add(helper(), b=2)

def call_ex_nonconst_map(o, k, v):
    return o.var(**{k: v})

b = Box()
for _ in range(30):
    assert call_kw_fast(b, 10) == 15
    assert call_kw_only(b) == 6
    assert call_kw_plain_attr(b, 10) == 15
    assert call_kw_impure(b) == 3
    assert call_ex_nonconst_map(b, "z", 9) == ((), {"z": 9})
`)
	defer eng.ReleaseVM(v)

	getCO := func(name string) *vm.CodeObject {
		t.Helper()
		fnVal, ok := v.Globals().Get(val.InternString(name))
		if !ok || !fnVal.IsFunction() {
			t.Fatalf("missing function %q", name)
		}
		return vm.AsCodeObject(fnVal.AsFunction().Code)
	}

	hasOp := func(code []uint32, target vm.Opcode) bool {
		for _, w := range code {
			if vm.DecodeOpcode(w) == target {
				return true
			}
		}
		return false
	}

	for _, name := range []string{"call_kw_fast", "call_kw_only", "call_kw_plain_attr"} {
		co := getCO(name)
		active := co.Active()
		if !hasOp(active, vm.OP_LOAD_METHOD) || !hasOp(active, vm.OP_CALL_METHOD_KW) {
			t.Fatalf("%s: expected OP_LOAD_METHOD and OP_CALL_METHOD_KW in active stream", name)
		}
	}

	if hasOp(getCO("call_kw_impure").Active(), vm.OP_CALL_METHOD_KW) {
		t.Fatalf("call_kw_impure: impure arg call must not rewrite to OP_CALL_METHOD_KW")
	}
	if hasOp(getCO("call_ex_nonconst_map").Active(), vm.OP_CALL_METHOD_EX) {
		t.Fatalf("call_ex_nonconst_map: non-const BUILD_MAP must not rewrite to OP_CALL_METHOD_EX")
	}

	// Verify OP_CALL_FUNCTION_EX -> OP_CALL_METHOD_EX rewrite on pure spans,
	// MaxStackSize immutability, and direct execution for bound Python methods,
	// bound built-in methods, and unbound callables.
	keysTuple := val.NewTupleVal(val.InternString("b"), val.InternString("c"))
	coEx := &vm.CodeObject{
		Name:         "call_ex_const_map",
		NumLocals:    3,
		NumParams:    3,
		MaxStackSize: 5,
		Consts: []val.Value{
			val.InternString("add"), // 0
			val.Int64Val(2),         // 1
			val.Int64Val(3),         // 2
			keysTuple,               // 3
		},
		Code: []uint32{
			vm.Encode(vm.OP_LOAD_FAST_ATTR, 0, 0),      // 0: o.add
			vm.Encode(vm.OP_NOP, 0, 0),                 // 1: trailer -> OP_LOAD_METHOD
			vm.Encode(vm.OP_LOAD_FAST, 0, 1),           // 2: x
			vm.Encode(vm.OP_BUILD_TUPLE, 0, 1),         // 3: (x,)
			vm.Encode(vm.OP_LOAD_CONST, 0, 1),          // 4: 2
			vm.Encode(vm.OP_LOAD_CONST, 0, 2),          // 5: 3
			vm.Encode(vm.OP_LOAD_CONST, 0, 3),          // 6: ("b", "c")
			vm.Encode(vm.OP_BUILD_CONST_KEY_MAP, 0, 2), // 7: {"b": 2, "c": 3}
			vm.Encode(vm.OP_CALL_FUNCTION_EX, 1, 0),    // 8: -> OP_CALL_METHOD_EX
			vm.Encode(vm.OP_RETURN, 0, 0),              // 9
		},
	}
	coEx.Init()
	origMaxStack := coEx.MaxStackSize
	vm.OptimizeCodeObject(coEx)
	if coEx.MaxStackSize != origMaxStack {
		t.Fatalf("OptimizeCodeObject mutated MaxStackSize: got %d, want %d", coEx.MaxStackSize, origMaxStack)
	}
	activeEx := coEx.Active()
	if vm.DecodeOpcode(activeEx[0]) != vm.OP_LOAD_FAST ||
		vm.DecodeOpcode(activeEx[1]) != vm.OP_LOAD_METHOD ||
		vm.DecodeOpcode(activeEx[8]) != vm.OP_CALL_METHOD_EX {
		t.Fatalf("unexpected rewritten opcodes: [0]=%s [1]=%s [8]=%s",
			vm.DecodeOpcode(activeEx[0]), vm.DecodeOpcode(activeEx[1]), vm.DecodeOpcode(activeEx[8]))
	}
	boxVal, _ := v.Globals().Get(val.InternString("b"))
	fnEx := val.NewFunctionValWithGlobals("call_ex_const_map", val.ObjectVal(&coEx.Header), nil, v.Globals())
	resEx := v.Vectorcall(fnEx, []val.Value{boxVal, val.Int64Val(10), val.NoneVal()}, nil)
	if !resEx.IsInt64() || resEx.AsInt64() != 15 {
		t.Fatalf("OP_CALL_METHOD_EX on Python method = %v, want 15", resEx)
	}

	// Built-in method via OP_CALL_METHOD_EX (str.split(*(",",), **{"maxsplit": 1})).
	coBuiltinEx := &vm.CodeObject{
		Name:         "call_ex_builtin",
		NumLocals:    3,
		NumParams:    3,
		MaxStackSize: 4,
		Consts: []val.Value{
			val.InternString("split"), // 0
		},
		Code: []uint32{
			vm.Encode(vm.OP_LOAD_FAST, 0, 0),        // 0: s
			vm.Encode(vm.OP_LOAD_ATTR, 0, 0),        // 1: .split -> OP_LOAD_METHOD
			vm.Encode(vm.OP_LOAD_FAST, 0, 1),        // 2: args
			vm.Encode(vm.OP_LOAD_FAST, 0, 2),        // 3: kw
			vm.Encode(vm.OP_CALL_FUNCTION_EX, 1, 0), // 4: -> OP_CALL_METHOD_EX
			vm.Encode(vm.OP_RETURN, 0, 0),           // 5
		},
	}
	coBuiltinEx.Init()
	vm.OptimizeCodeObject(coBuiltinEx)
	if vm.DecodeOpcode(coBuiltinEx.Active()[1]) != vm.OP_LOAD_METHOD ||
		vm.DecodeOpcode(coBuiltinEx.Active()[4]) != vm.OP_CALL_METHOD_EX {
		t.Fatalf("expected OP_LOAD_METHOD + OP_CALL_METHOD_EX for builtin ex call")
	}
	fnBuiltinEx := val.NewFunctionValWithGlobals("call_ex_builtin", val.ObjectVal(&coBuiltinEx.Header), nil, v.Globals())
	kwDict := val.NewDictVal(1)
	kwDict.AsDict().Set(val.InternString("maxsplit"), val.Int64Val(1))
	splitRes := v.Vectorcall(fnBuiltinEx, []val.Value{
		val.InternString("a,b,c"),
		val.NewTupleVal(val.InternString(",")),
		kwDict,
	}, nil)
	if !splitRes.IsList() || len(splitRes.AsList().Items) != 2 ||
		splitRes.AsList().Items[0].AsString() != "a" ||
		splitRes.AsList().Items[1].AsString() != "b,c" {
		t.Fatalf("OP_CALL_METHOD_EX on str.split = %v, want ['a', 'b,c']", splitRes)
	}
}

func TestMethodUnboxAllCallableKindsParity(t *testing.T) {
	const src = `
import asyncio
import csv
import datetime
import io
import json
import zlib

class Base:
    def base_m(self, x, *, scale=1):
        return (self.tag, x * scale)

    def base_ex(self, *args, **kw):
        return (self.tag, args, sorted(kw.items()))

class Child(Base):
    def __init__(self, tag):
        self.tag = tag

    def normal(self, a, b=2, *, c=3):
        return (self.tag, a, b, c)

    def varargs(self, a, *rest, k=10, **extra):
        return (self.tag, a, rest, k, sorted(extra.items()))

    def make_closure_method(self, bias):
        def inner(x, *, mult=1):
            return (self.tag, (x + bias) * mult)
        return inner

    def gen(self, n, *, step=1):
        for i in range(0, n, step):
            yield (self.tag, i)

    async def coro(self, x, *, add=1):
        return (self.tag, x + add)

    async def agen(self, n, *, step=1):
        for i in range(0, n, step):
            yield (self.tag, i)

    @staticmethod
    def sm(x, *, y=5):
        return ("sm", x + y)

    @classmethod
    def cm(cls, x, *, y=5):
        return (cls.__name__, x + y)

    def call_super_kw(self, x):
        return super().base_m(x, scale=3)

    def call_super_ex(self, args, kw):
        return super().base_ex(*args, **kw)

class CallableObj:
    def __init__(self, prefix):
        self.prefix = prefix

    def __call__(self, x, *, suffix="!"):
        return f"{self.prefix}:{x}{suffix}"

class Holder:
    def __init__(self):
        self.cls = CallableObj
        self.callable_inst = CallableObj("hi")

    @property
    def prop_fn(self):
        return lambda x, *, k=1: x * k

    @property
    def prop_bound(self):
        return Child("prop").normal

def exercise_all():
    c = Child("c")
    h = Holder()
    cl = c.make_closure_method(5)
    h.closure_fn = cl

    out = []
    for _ in range(25):
        r1 = c.normal(1, c=9)
        r2 = c.varargs(1, 2, 3, k=4, z=5)
        r3 = h.closure_fn(3, mult=4)
        r4 = list(c.gen(5, step=2))
        r5 = Child.sm(7, y=8)
        r6 = c.sm(7, y=8)
        r7 = Child.cm(7, y=8)
        r8 = c.cm(7, y=8)
        r9 = c.call_super_kw(4)
        r10 = c.call_super_ex((1, 2), {"a": 3})
        r11 = h.cls("ok")
        r12 = h.callable_inst(42, suffix="?")
        r13 = h.prop_fn(6, k=7)
        r14 = h.prop_bound(10, c=20)

        # Built-ins with kwargs and *args/**kw
        s = "a,b,c,d"
        r15 = s.split(sep=",", maxsplit=2)
        r16 = s.split(*(",",), **{"maxsplit": 1})
        lst = [3, 1, 2]
        lst.sort(reverse=True)
        r17 = list(lst)
        lst2 = [3, 1, 2]
        lst2.sort(*(), **{"reverse": True})
        r18 = list(lst2)
        d = {"x": 1}
        d.update(y=2, z=3)
        r19 = sorted(d.items())
        r20 = json.dumps({"b": 1, "a": 2}, sort_keys=True)

        # Embedded native instances with custom TpGetAttr
        dt = datetime.datetime(2025, 1, 2, 3, 4, 5)
        r21 = dt.replace(year=2026, minute=30).isoformat()
        td = datetime.timedelta(days=1, seconds=30)
        r22 = td.total_seconds()
        raw = zlib.compress(b"hello world")
        dec = zlib.decompressobj()
        r23 = dec.decompress(raw, max_length=5)
        rdr = csv.reader(io.StringIO("a,b\n1,2\n"))
        r24 = (next(rdr), rdr.line_num)

        out = [r1, r2, r3, r4, r5, r6, r7, r8, r9, r10, r11.prefix, r12, r13, r14, r15, r16, r17, r18, r19, r20, r21, r22, r23, r24]

    async def run_async():
        a1 = await c.coro(10, add=5)
        a2 = [item async for item in c.agen(4, step=2)]
        return (a1, a2)

    out.append(asyncio.run(run_async()))
    return out

for item in exercise_all():
    print(repr(item))
`
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("mismatch vs CPython 3.15.2:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestMethodUnboxPolymorphicCallSiteParity(t *testing.T) {
	const src = `
class BoundCls:
    def __init__(self, tag):
        self.tag = tag
    def m(self, x, *, k=1):
        return ("bound", self.tag, x + k)

class StaticCls:
    @staticmethod
    def m(x, *, k=1):
        return ("static", x + k)

class ClassMethodCls:
    @classmethod
    def m(cls, x, *, k=1):
        return ("classmethod", cls.__name__, x + k)

class PropCls:
    @property
    def m(self):
        return lambda x, *, k=1: ("prop", x + k)

class VarKwCls:
    def m(self, x, **kw):
        return ("varkw", x, sorted(kw.items()))

class CallableAttr:
    def __call__(self, x, *, k=1):
        return ("callable", x + k)

def call_kw(o, x):
    return o.m(x, k=10)

def call_ex(o, args, kw):
    return o.m(*args, **kw)

shadowed = BoundCls("shadow")
shadowed.m = lambda x, *, k=1: ("shadowed", x + k)

callable_holder = BoundCls("call")
callable_holder.m = CallableAttr()

targets = [
    BoundCls("b1"),
    StaticCls(),
    shadowed,
    ClassMethodCls(),
    PropCls(),
    VarKwCls(),
    callable_holder,
]

# Warm past tier2 threshold with alternating bound/unbound targets at the SAME site.
for r in range(25):
    for obj in targets:
        res_kw = call_kw(obj, r)
        res_ex = call_ex(obj, (r,), {"k": 10})
        if r == 24:
            print("KW", repr(res_kw))
            print("EX", repr(res_ex))

# Verify TypeError arity mismatch at the same polymorphic site.
class BadArity:
    def m(self, x):
        return x

class BadStatic:
    @staticmethod
    def m(x):
        return x

for bad in (BadArity(), BadStatic()):
    try:
        call_kw(bad, 1)
    except TypeError as e:
        print("ERR_KW", type(e).__name__, "'k'" in str(e))
    try:
        call_ex(bad, (1,), {"k": 10})
    except TypeError as e:
        print("ERR_EX", type(e).__name__, "'k'" in str(e))
`
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("mismatch vs CPython 3.15.2:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestMethodUnboxTypeErrorArityParity(t *testing.T) {
	const src = `
class Target:
    def m(self, a, b, *, c):
        return (a, b, c)

    @staticmethod
    def sm(a, b, *, c):
        return (a, b, c)

def call_missing_pos(o):
    return o.m(c=1)

def call_missing_kwonly(o):
    return o.m(1, 2)

def call_too_many(o):
    return o.m(1, 2, 3, c=4)

def call_unexpected_kw(o):
    return o.m(1, 2, c=3, extra=4)

def call_dup_arg(o):
    return o.m(1, a=2, b=3, c=4)

def call_ex_bad_kw_key(o, args, kw):
    return o.m(*args, **kw)

def call_sm_missing_pos(o):
    return o.sm(c=1)

def call_sm_unexpected_kw(o):
    return o.sm(1, 2, c=3, extra=4)

t = Target()
# Warm the functions past tier2 threshold.
for _ in range(25):
    for fn in (call_missing_pos, call_missing_kwonly, call_too_many, call_unexpected_kw, call_dup_arg, call_sm_missing_pos, call_sm_unexpected_kw):
        try:
            fn(t)
        except TypeError:
            pass
    try:
        call_ex_bad_kw_key(t, (1, 2), {123: 3})
    except TypeError:
        pass

# Compare both CPython TypeError parity and exact equivalence with non-unboxed calls.
for name, fn, ref in [
    ("missing_pos", call_missing_pos, lambda o: (o.m)(c=1)),
    ("missing_kwonly", call_missing_kwonly, lambda o: (o.m)(1, 2)),
    ("too_many", call_too_many, lambda o: (o.m)(1, 2, 3, c=4)),
    ("unexpected_kw", call_unexpected_kw, lambda o: (o.m)(1, 2, c=3, extra=4)),
    ("dup_arg", call_dup_arg, lambda o: (o.m)(1, a=2, b=3, c=4)),
    ("sm_missing_pos", call_sm_missing_pos, lambda o: (o.sm)(c=1)),
    ("sm_unexpected_kw", call_sm_unexpected_kw, lambda o: (o.sm)(1, 2, c=3, extra=4)),
]:
    msg_unboxed = None
    msg_ref = None
    try:
        fn(t)
    except TypeError as e:
        msg_unboxed = str(e)
    try:
        ref(t)
    except TypeError as e:
        msg_ref = str(e)
    assert msg_unboxed is not None and msg_unboxed == msg_ref, (name, msg_unboxed, msg_ref)
    print(name, "TypeError", msg_unboxed == msg_ref)

try:
    call_ex_bad_kw_key(t, (1, 2), {123: 3})
except TypeError as e:
    print("bad_kw_key", str(e))
`
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("TypeError arity mismatch vs CPython 3.15.2:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestMethodUnboxExceptionTableAndTracebackParity(t *testing.T) {
	const src = `
class HasMethod:
    def m(self, x, *, k=1):
        return x + k

class MissingMethod:
    pass

def invoke_attr_err(o, x):
    try:
        return o.m(x, k=2)
    except AttributeError as e:
        tb = e.__traceback__
        return ("attr", tb.tb_lineno)

def invoke_arg_err(o):
    try:
        return o.m(undefined_global_arg, k=2)
    except NameError as e:
        tb = e.__traceback__
        return ("name", tb.tb_lineno)

def invoke_ex_attr_err(o, args, kw):
    try:
        return o.m(*args, **kw)
    except AttributeError as e:
        tb = e.__traceback__
        return ("ex_attr", tb.tb_lineno)

good = HasMethod()
bad = MissingMethod()
for _ in range(25):
    assert invoke_attr_err(good, 3) == 5
    r1 = invoke_attr_err(bad, 3)
    r2 = invoke_arg_err(good)
    assert invoke_ex_attr_err(good, (3,), {"k": 2}) == 5
    r3 = invoke_ex_attr_err(bad, (3,), {"k": 2})

print(r1)
print(r2)
print(r3)
`
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("traceback parity mismatch vs CPython 3.15.2:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestMethodUnboxEvalOrderMutationAndRecursionParity(t *testing.T) {
	const src = `
events = []

class Mutator:
    def m(self, x, *, k=1):
        return ("old", x, k)

    def f(self, n, *, k=0):
        if n <= 0:
            return k
        return self.f(n - 1, k=self.f(n - 2, k=k + 1))

    def gen_step(self, n, *, mul=2):
        for i in range(n):
            yield i * mul

def mutate(o):
    o.m = lambda x, *, k=1: ("new", x, k)
    events.append("mutated")
    return 7

def side_effect():
    events.append("side_effect")
    return 99

def run_mutation():
    o = Mutator()
    r1 = o.m(mutate(o), k=3)
    r2 = o.m(5, k=4)
    return (r1, r2)

def run_missing(o):
    try:
        return o.missing(side_effect(), k=1)
    except AttributeError:
        return "missing_caught"

def run_recurse(o, n):
    return o.f(n, k=1)

def run_gen_with_yield(o, n):
    total = 0
    for v in o.gen_step(n, mul=3):
        yield v
        total += v
    yield total

m = Mutator()
for _ in range(25):
    res_mut = run_mutation()
    res_miss = run_missing(m)
    res_rec = run_recurse(m, 5)
    res_gen = list(run_gen_with_yield(m, 4))

print("MUT", res_mut)
print("MISS", res_miss)
print("REC", res_rec)
print("GEN", res_gen)
print("SIDE_EFFECT_COUNT", events.count("side_effect"))
`
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("eval-order/mutation/recursion mismatch vs CPython 3.15.2:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestMethodUnboxZeroBoundMethodAlloc(t *testing.T) {
	eng, v := runPySource(t, `
class Acc:
    def add(self, a, *, b=0):
        return a + b

def run_kw(o, x):
    return o.add(x, b=7)

acc = Acc()
for _ in range(30):
    assert run_kw(acc, 5) == 12
`)
	defer eng.ReleaseVM(v)

	fnVal, ok := v.Globals().Get(val.InternString("run_kw"))
	if !ok {
		t.Fatal("missing run_kw")
	}
	accVal, ok := v.Globals().Get(val.InternString("acc"))
	if !ok {
		t.Fatal("missing acc")
	}
	args := []val.Value{accVal, val.Int64Val(5)}
	allocs := testing.AllocsPerRun(200, func() {
		res := v.Vectorcall(fnVal, args, nil)
		if res.AsInt64() != 12 {
			t.Fatalf("got %v, want 12", res)
		}
	})
	if allocs != 0 {
		t.Fatalf("unboxed OP_CALL_METHOD_KW allocated %.2f times per run, want 0", allocs)
	}
}
