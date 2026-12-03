package vm_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

func runPyAndCapture(t *testing.T, src string) string {
	t.Helper()
	eng := vm.NewEngine()
	eng.SetCompileHook(compiler.CompileSource)
	v := eng.AcquireVM()
	defer eng.ReleaseVM(v)

	setupCO, err := compiler.CompileString("import io, sys\n__cap_buf__ = io.StringIO()\nsys.stdout = __cap_buf__\n")
	if err != nil {
		t.Fatalf("setup compile error: %v", err)
	}
	v.RunCode(setupCO)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		t.Fatalf("setup exception: %s", v.FormatException(exc))
	}

	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("compile error: %v", err)
	}
	v.RunCode(co)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		t.Fatalf("unhandled exception: %s", v.FormatException(exc))
	}

	readCO, err := compiler.CompileString("__cap_out__ = __cap_buf__.getvalue()\n")
	if err != nil {
		t.Fatalf("read compile error: %v", err)
	}
	v.RunCode(readCO)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		t.Fatalf("read exception: %s", v.FormatException(exc))
	}
	outVal, ok := v.Globals().Get(val.InternString("__cap_out__"))
	if !ok || !outVal.IsAnyString() {
		t.Fatalf("missing captured output")
	}
	return outVal.AsString()
}

func runCPython3(t *testing.T, src string) string {
	t.Helper()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found in PATH")
	}
	cmd := exec.Command(pyBin, "-c", src)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python3 failed: %v\noutput:\n%s", err, string(out))
	}
	return string(out)
}

func TestAttrMissFycVersionUnchanged(t *testing.T) {
	if vm.FycVersion != 14 {
		t.Fatalf("FycVersion = %d, want 14", vm.FycVersion)
	}
}

func TestAttrMissBuiltinAndInstanceParity(t *testing.T) {
	const src = `
class Plain:
    def __init__(self, v):
        self.present = v

def probe_hasattr(obj):
    return hasattr(obj, "no_such_attr_alpha")

def probe_getattr3(obj, default):
    return getattr(obj, "no_such_attr_beta", default)

def probe_getattr2(obj):
    try:
        return getattr(obj, "no_such_attr_gamma")
    except AttributeError:
        return "caught2"

def probe_load_fast_attr(obj):
    try:
        return obj.no_such_attr_delta
    except AttributeError:
        return "caught_fast"

def probe_load_attr_expr(box):
    try:
        return box[0].no_such_attr_eps
    except AttributeError:
        return "caught_expr"

def probe_empty_except(obj):
    out = "default"
    try:
        out = obj.no_such_attr_zeta
    except AttributeError:
        pass
    return out

objs = [
    {"k": 1},
    "hello_world",
    12345,
    [1, 2, 3],
    (1, 2, 3),
    None,
    Plain(99),
]

for _ in range(80):
    for o in objs:
        assert probe_hasattr(o) is False, o
        assert probe_getattr3(o, "def") == "def", o
        assert probe_getattr2(o) == "caught2", o
        assert probe_load_fast_attr(o) == "caught_fast", o
        assert probe_load_attr_expr([o]) == "caught_expr", o
        assert probe_empty_except(o) == "default", o

# Synthetic attributes must never be cached as missing.
p = Plain(7)
for _ in range(40):
    assert hasattr(p, "__dict__") is True
    assert hasattr(p, "__class__") is True
    assert hasattr(p, "__doc__") is True
    assert getattr(p, "__class__") is Plain
    assert getattr(p, "__dict__")["present"] == 7
    assert getattr(123, "__class__") is int
    assert getattr("abc", "__doc__") == str.__doc__
    assert getattr((1, 2), "__class__") is tuple
    assert getattr({"a": 1}, "__class__") is dict

print("OK_BUILTINS_AND_INSTANCES")
`
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("output mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestAttrMissBaseClassInvalidation(t *testing.T) {
	const src = `
class Base1:
    pass

class Sub1(Base1):
    pass

def read_attr(o):
    try:
        return o.dyn_attr
    except AttributeError:
        return "MISS"

def read_hasattr(o):
    return hasattr(o, "dyn_attr")

def read_getattr3(o):
    return getattr(o, "dyn_attr", "MISS3")

def read_getattr2(o):
    try:
        return getattr(o, "dyn_attr")
    except AttributeError:
        return "MISS2"

s1 = Sub1()
for _ in range(60):
    assert read_attr(s1) == "MISS"
    assert read_hasattr(s1) is False
    assert read_getattr3(s1) == "MISS3"
    assert read_getattr2(s1) == "MISS2"

# Mutating Base1 must invalidate cached misses on Sub1 instances.
Base1.dyn_attr = 42
for _ in range(20):
    assert read_attr(s1) == 42
    assert read_hasattr(s1) is True
    assert read_getattr3(s1) == 42
    assert read_getattr2(s1) == 42

# Base.__getattr__ invalidation.
class Base2:
    pass

class Sub2(Base2):
    pass

def read_ga(o):
    try:
        return o.virtual_field
    except AttributeError:
        return "MISS_GA"

s2 = Sub2()
for _ in range(60):
    assert read_ga(s2) == "MISS_GA"
    assert hasattr(s2, "virtual_field") is False
    assert getattr(s2, "virtual_field", "DEF") == "DEF"

Base2.__getattr__ = lambda self, name: "from_getattr:" + name
for _ in range(20):
    assert read_ga(s2) == "from_getattr:virtual_field"
    assert hasattr(s2, "virtual_field") is True
    assert getattr(s2, "virtual_field", "DEF") == "from_getattr:virtual_field"

# Base.__getattribute__ invalidation.
class Base3:
    pass

class Sub3(Base3):
    pass

def read_gattr(o):
    try:
        return o.hooked_field
    except AttributeError:
        return "MISS_GATTR"

s3 = Sub3()
for _ in range(60):
    assert read_gattr(s3) == "MISS_GATTR"
    assert hasattr(s3, "hooked_field") is False

def custom_getattribute(self, name):
    if name == "hooked_field":
        return "from_getattribute"
    return object.__getattribute__(self, name)

Base3.__getattribute__ = custom_getattribute
for _ in range(20):
    assert read_gattr(s3) == "from_getattribute"
    assert hasattr(s3, "hooked_field") is True

print("OK_BASE_INVALIDATION")
`
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("output mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestAttrMissShapeTransitionAndDeletedSlot(t *testing.T) {
	const src = `
class Box:
    pass

def get_x(o):
    try:
        return o.x
    except AttributeError:
        return "NO_X"

# 1. Dynamic obj.x = 1 shape transition invalidates miss.
a = Box()
for _ in range(60):
    assert get_x(a) == "NO_X"
    assert hasattr(a, "x") is False
    assert getattr(a, "x", -1) == -1
a.x = 1
for _ in range(20):
    assert get_x(a) == 1
    assert hasattr(a, "x") is True
    assert getattr(a, "x", -1) == 1

# 2. Deleted-slot non-caching: del b1.x must not poison b2 with same shape.
b1 = Box()
b2 = Box()
b1.x = 10
b2.x = 20
del b1.x
for _ in range(60):
    assert get_x(b1) == "NO_X"
    assert get_x(b2) == 20
    assert hasattr(b1, "x") is False
    assert hasattr(b2, "x") is True
    assert getattr(b1, "x", -1) == -1
    assert getattr(b2, "x", -1) == 20

# 3. dict subclass with custom instance attributes.
class CustomDict(dict):
    pass

d1 = CustomDict({"a": 1})
d2 = CustomDict({"b": 2})
d2.extra = "yes"
for _ in range(60):
    assert hasattr(d1, "extra") is False
    assert hasattr(d2, "extra") is True
    assert getattr(d1, "extra", None) is None
    assert getattr(d2, "extra", None) == "yes"
    try:
        _ = d1.extra
        assert False
    except AttributeError:
        pass
    assert d2.extra == "yes"

d1.extra = "now_present"
assert hasattr(d1, "extra") is True
assert d1.extra == "now_present"

print("OK_SHAPE_AND_SUBCLASS")
`
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("output mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestAttrMissDynamicNamePICParity(t *testing.T) {
	const src = `
class Holder:
    def __init__(self):
        self.alpha_long_attr_name = 101
        self.beta_long_attr_name = 202

def dyn_getattr(o, name):
    return getattr(o, name, "MISSING")

def dyn_hasattr(o, name):
    return hasattr(o, name)

def dyn_getattr2(o, name):
    try:
        return getattr(o, name)
    except AttributeError:
        return "ERR:" + name

h = Holder()
d = {"k": 1}

# Distinct heap string allocations with equal and distinct contents.
names = [
    "".join(["alpha", "_long_", "attr_name"]),
    "".join(["missing", "_long_", "attr_one"]),
    "".join(["beta", "_long_", "attr_name"]),
    "".join(["missing", "_long_", "attr_two"]),
]

for i in range(80):
    nm_present = "alpha" + "_long_" + "attr_name" + ""
    nm_missing_same = "".join(["missing", "_long_", "attr_one"])
    nm_missing_diff = "missing_long_attr_" + ("one" if i % 2 == 0 else "two")
    assert dyn_getattr(h, nm_present) == 101
    assert dyn_getattr(h, nm_missing_same) == "MISSING"
    assert dyn_getattr(h, nm_missing_diff) == "MISSING"
    assert dyn_hasattr(h, nm_present) is True
    assert dyn_hasattr(h, nm_missing_same) is False
    assert dyn_hasattr(h, nm_missing_diff) is False
    assert dyn_getattr2(h, nm_present) == 101
    assert dyn_getattr2(h, nm_missing_same) == "ERR:missing_long_attr_one"
    assert dyn_getattr2(d, nm_missing_same) == "ERR:missing_long_attr_one"
    for n in names:
        r = dyn_getattr(h, n)
        if n == "alpha_long_attr_name":
            assert r == 101
        elif n == "beta_long_attr_name":
            assert r == 202
        else:
            assert r == "MISSING"

print("OK_DYNAMIC_NAMES")
`
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("output mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestAttrMissExceptionAndTracebackParity(t *testing.T) {
	const src = `
import sys

class Item:
    pass

# 1. except AttributeError: pass (Tier A)
def tier_a(o):
    x = 1
    try:
        x = o.nope_a
    except AttributeError:
        pass
    return x

# 2. except AttributeError: sys.exc_info() (Tier B)
def tier_b_exc_info(o):
    try:
        return o.nope_b
    except AttributeError:
        et, ev, tb = sys.exc_info()
        return (et.__name__, "nope_b" in str(ev), tb is not None, tb.tb_lineno)

# 3. except AttributeError as e: (Tier B with binding; survives except block)
def tier_b_as_e(o):
    saved = None
    try:
        return getattr(o, "nope_c")
    except AttributeError as e:
        saved = e
        inside_line = e.__traceback__.tb_lineno
    return (type(saved).__name__, "nope_c" in str(saved), saved.__traceback__ is not None, inside_line, saved.__traceback__.tb_lineno)

# 4. except AttributeError: raise (bare reraise inside Tier B)
def tier_b_reraise(o):
    try:
        return o.nope_d
    except AttributeError:
        raise

# 5. except Exception: pass
def catch_exception(o):
    res = "ok"
    try:
        res = o.nope_e
    except Exception:
        pass
    return res

# 6. except AttributeError: local = default (exercises Tier-2 POP_LOAD_FAST fusion)
def tier_b_pop_load_fast(o, fallback):
    try:
        val = o.nope_f
    except AttributeError:
        val = fallback
    return val

# 7. try / except / finally
def try_except_finally(o):
    log = []
    try:
        _ = o.nope_g
    except AttributeError:
        pass
    finally:
        log.append("fin")
    return log

it = Item()
for _ in range(60):
    assert tier_a(it) == 1
    assert tier_a("s") == 1
    info = tier_b_exc_info(it)
    assert info[0] == "AttributeError" and info[1] is True and info[2] is True
    bound = tier_b_as_e(it)
    assert bound[0] == "AttributeError" and bound[1] is True and bound[2] is True and bound[3] == bound[4]
    assert catch_exception(it) == "ok"
    assert tier_b_pop_load_fast(it, 777) == 777
    assert tier_b_pop_load_fast(123, 888) == 888
    assert try_except_finally(it) == ["fin"]

# Verify reraise preserves exception type and traceback line.
try:
    tier_b_reraise(it)
    assert False
except AttributeError as err:
    tb = err.__traceback__
    lines = []
    while tb is not None:
        lines.append(tb.tb_lineno)
        tb = tb.tb_next
    print("RERAISE_LINES", lines)

print("EXC_INFO", tier_b_exc_info(it))
print("AS_E", tier_b_as_e(it))

# 8. Shadowing AttributeError in module globals must NOT catch builtin AttributeError!
class CustomErr(Exception):
    pass

def shadow_test(o):
    try:
        return o.nope_shadow
    except AttributeError:
        return "WRONG"

# Warm with real AttributeError first.
for _ in range(40):
    assert shadow_test(it) == "WRONG"

AttributeError = CustomErr
try:
    shadow_test(it)
    assert False, "shadowed AttributeError should not have caught real AttributeError"
except Exception as e:
    print("SHADOW_CAUGHT", type(e).__name__)
finally:
    del AttributeError

# Verify real AttributeError works again after restoring global.
assert shadow_test(it) == "WRONG"
print("SHADOW_RESTORED")
`
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("output mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestAttrMissLastIConsistency(t *testing.T) {
	// Verify that f_lasti and tb_lineno are identical between the first (cold)
	// miss and subsequent (cached fast-path) misses on both LOAD_ATTR and getattr.
	const src = `
import sys

class Obj:
    pass

def via_attr(o):
    try:
        return o.no_attr
    except AttributeError:
        _, _, tb = sys.exc_info()
        return (tb.tb_lineno, tb.tb_lasti, tb.tb_frame.f_lasti)

def via_getattr(o):
    try:
        return getattr(o, "no_attr")
    except AttributeError:
        _, _, tb = sys.exc_info()
        return (tb.tb_lineno, tb.tb_lasti, tb.tb_frame.f_lasti)

o = Obj()
first_attr = via_attr(o)
first_ga = via_getattr(o)
for _ in range(60):
    assert via_attr(o) == first_attr, (via_attr(o), first_attr)
    assert via_getattr(o) == first_ga, (via_getattr(o), first_ga)

# Also test exact builtin receiver.
first_str = via_attr("abc")
for _ in range(60):
    assert via_attr("abc") == first_str
print("OK_LASTI")
`
	got := strings.TrimSpace(runPyAndCapture(t, src))
	if got != "OK_LASTI" {
		t.Fatalf("got %q, want OK_LASTI", got)
	}
}

func TestAttrMissSettraceIfAvailable(t *testing.T) {
	const src = `
import sys
if not hasattr(sys, "settrace"):
    print("NO_SETTRACE")
else:
    events = []
    def tracer(frame, event, arg):
        if event == "exception":
            events.append(arg[0].__name__)
        return tracer
    class C:
        pass
    c = C()
    def f(o):
        try:
            _ = o.missing_traced
        except AttributeError:
            pass
    for _ in range(40):
        f(c)
    sys.settrace(tracer)
    try:
        f(c)
    finally:
        sys.settrace(None)
    assert "AttributeError" in events, events
    print("SETTRACE_OK")
`
	got := strings.TrimSpace(runPyAndCapture(t, src))
	if got != "NO_SETTRACE" && got != "SETTRACE_OK" {
		t.Fatalf("unexpected output: %q", got)
	}
}
