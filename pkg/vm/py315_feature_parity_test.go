package vm_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

func compileParityCode(src, _ string) (*vm.CodeObject, error) {
	arena := compiler.NewASTArena(len(src))
	p := compiler.NewParser([]byte(src), arena)
	if _, err := p.ParseModule(); err != nil {
		return nil, err
	}
	return compiler.Compile([]byte(src), arena)
}

func runParityCode(t *testing.T, code string) {
	t.Helper()
	co, err := compileParityCode(code, "<parity_test>")
	if err != nil {
		t.Fatalf("compile error: %v", err)
	}
	eng := vm.NewEngine()
	v := eng.NewVM()
	_ = v.RunCode(co)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		msg := exc.String()
		if exc.IsInstance() {
			if args, ok := exc.AsInstance().GetAttr(val.InternString("args")); ok {
				msg = args.String()
			}
		}
		t.Fatalf("unhandled python exception: %s: %s", exc.Type().Name, msg)
	}
}

func TestPEP814FrozenDictHashAndUnion(t *testing.T) {
	code := `
import types

fd1 = frozendict({"a": 1, "b": 2})
fd2 = frozendict({"b": 2, "a": 1})
assert fd1 == fd2
assert hash(fd1) == hash(fd2)
assert hash(fd1) == hash(fd1)  # cached hash stable

# Usable as dict keys and set members
outer = {fd1: "ok"}
assert outer[fd2] == "ok"
assert len({fd1, fd2}) == 1
assert hash(frozendict()) == hash(frozendict({}))

# Unhashable value raises TypeError
try:
    hash(frozendict({"a": [1, 2]}))
    assert False, "expected TypeError for unhashable value"
except TypeError:
    pass

# Guardrail: MappingProxyType remains unhashable while frozendict({}) hashes cleanly
try:
    hash(types.MappingProxyType({}))
    assert False, "expected TypeError for MappingProxyType"
except TypeError:
    pass

# Union operators and return types
d = {"b": 99, "c": 3}
u1 = fd1 | d
assert type(u1) is frozendict and u1 == {"a": 1, "b": 99, "c": 3}

u2 = d | fd1
assert type(u2) is dict and u2 == {"b": 2, "c": 3, "a": 1}

u3 = fd1 | frozendict({"b": 7, "d": 4})
assert type(u3) is frozendict and u3 == {"a": 1, "b": 7, "d": 4}

# Direct dunder checks
assert fd1.__or__(123) is NotImplemented
assert fd1.__ror__(123) is NotImplemented
assert type(fd1.__ror__(d)) is dict
assert type(d.__or__(fd1)) is dict
assert type(d.__ror__(fd1)) is frozendict

# In-place |=
d_mut = {"a": 1}
d_mut |= frozendict({"b": 2})
assert type(d_mut) is dict and d_mut == {"a": 1, "b": 2}

fd_var = frozendict({"a": 1})
fd_var |= {"b": 2}
assert type(fd_var) is frozendict and fd_var == {"a": 1, "b": 2}

# Subclass return types match CPython 3.15.2
class SubFD(frozendict):
    pass

class SubD(dict):
    pass

sfd = SubFD({"a": 1})
sd = SubD({"b": 2})
assert type(sfd | d) is frozendict
assert type(d | sfd) is dict
assert type(sfd | sd) is frozendict
assert type(sd | sfd) is dict
`
	runParityCode(t, code)
}

func TestPEP661SentinelAndPickleProtocols(t *testing.T) {
	code := `
import copy
import pickle
import sys
import types

MISSING = sentinel("MISSING")
CUSTOM = sentinel("CUSTOM", repr="<custom>")

assert MISSING.__name__ == "MISSING"
assert MISSING.__module__ == "__main__"
assert repr(MISSING) == "MISSING"
assert repr(CUSTOM) == "<custom>"
assert CUSTOM.__name__ == "CUSTOM"
assert CUSTOM.__module__ == "__main__"

# Read-only attributes and no __dict__
for attr in ("__name__", "__module__"):
    try:
        setattr(MISSING, attr, "X")
        assert False, f"expected AttributeError setting {attr}"
    except AttributeError:
        pass

try:
    MISSING.extra = 1
    assert False, "expected AttributeError setting dynamic attr"
except AttributeError:
    pass

# Identity preservation under copy and deepcopy
assert copy.copy(MISSING) is MISSING
assert copy.deepcopy(MISSING) is MISSING

# __reduce__ returns sentinel name
assert MISSING.__reduce__() == "MISSING"

# Custom module capture
m = types.ModuleType("sentinel_test_mod")
sys.modules["sentinel_test_mod"] = m
exec('S_MOD = sentinel("S_MOD")', m.__dict__)
assert m.S_MOD.__name__ == "S_MOD"
assert m.S_MOD.__module__ == "sentinel_test_mod"

# Pickle roundtrip across ALL protocols 0..5 for sentinel (identity preserved)
for proto in range(pickle.HIGHEST_PROTOCOL + 1):
    data = pickle.dumps(MISSING, protocol=proto)
    assert pickle.loads(data) is MISSING, f"sentinel identity lost at protocol {proto}"
    data_m = pickle.dumps(m.S_MOD, protocol=proto)
    assert pickle.loads(data_m) is m.S_MOD, f"module sentinel identity lost at protocol {proto}"

# Custom class and object() pickling across ALL protocols 0..5 (copyreg.__newobj__ resolution)
class Box:
    def __init__(self, x=0):
        self.x = x

sys.modules["__main__"].Box = Box
b = Box(42)
for proto in range(pickle.HIGHEST_PROTOCOL + 1):
    b2 = pickle.loads(pickle.dumps(b, protocol=proto))
    assert type(b2) is Box and b2.x == 42, f"Box roundtrip failed at protocol {proto}"
    o2 = pickle.loads(pickle.dumps(object(), protocol=proto))
    assert type(o2) is object, f"object() roundtrip failed at protocol {proto}"
`
	runParityCode(t, code)
}

func TestPEP661SentinelPickleBoundedMemory(t *testing.T) {
	code := `
import pickle

BOUNDED = sentinel("BOUNDED")
for _ in range(20):
    for proto in range(pickle.HIGHEST_PROTOCOL + 1):
        assert pickle.loads(pickle.dumps(BOUNDED, protocol=proto)) is BOUNDED
`
	co, err := compileParityCode(code, "<sentinel_mem_test>")
	if err != nil {
		t.Fatalf("compile error: %v", err)
	}
	eng := vm.NewEngine()
	v := eng.NewVM()

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	_ = v.RunCode(co)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		msg := exc.String()
		if exc.IsInstance() {
			if args, ok := exc.AsInstance().GetAttr(val.InternString("args")); ok {
				msg = args.String()
			}
		}
		t.Fatalf("unhandled python exception: %s: %s", exc.Type().Name, msg)
	}

	runtime.ReadMemStats(&after)
	allocDelta := after.TotalAlloc - before.TotalAlloc
	const maxAllowed = 64 * 1024 * 1024 // 64 MiB generous upper bound vs 26 GB OOM regression
	if allocDelta > maxAllowed {
		t.Fatalf("sentinel pickling allocated %d bytes (exceeds bound %d bytes)", allocDelta, maxAllowed)
	}
}

func TestPEP810LazyImportScopeRules(t *testing.T) {
	disallowed := []struct {
		name    string
		src     string
		wantSub string
	}{
		{"in_def", "def f():\n    lazy import math\n", "lazy import not allowed inside functions"},
		{"in_async_def", "async def f():\n    lazy import math\n", "lazy import not allowed inside functions"},
		{"in_class", "class C:\n    lazy import math\n", "lazy import not allowed inside classes"},
		{"in_try", "try:\n    lazy import math\nexcept Exception:\n    pass\n", "lazy import not allowed inside try/except blocks"},
		{"in_except", "try:\n    pass\nexcept Exception:\n    lazy import math\n", "lazy import not allowed inside try/except blocks"},
		{"in_finally", "try:\n    pass\nfinally:\n    lazy import math\n", "lazy import not allowed inside try/except blocks"},
		{"in_try_else", "try:\n    pass\nexcept Exception:\n    pass\nelse:\n    lazy import math\n", "lazy import not allowed inside try/except blocks"},
		{"star_import", "lazy from math import *\n", "lazy from ... import * is not allowed"},
		{"future_import", "lazy from __future__ import annotations\n", "lazy from __future__ import is not allowed"},
	}
	for _, tc := range disallowed {
		t.Run(tc.name, func(t *testing.T) {
			_, err := compileParityCode(tc.src, "<lazy_scope>")
			if err == nil {
				t.Fatalf("expected SyntaxError for %s, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}

	allowed := `
import sys, types
if True:
    lazy import json
for _ in [1]:
    lazy from math import sqrt
assert "json" not in sys.modules
assert isinstance(globals()["json"], types.LazyImportType)
assert json.loads("[1, 2]") == [1, 2]
assert "json" in sys.modules
assert sqrt(9) == 3.0
`
	runParityCode(t, allowed)
}

func TestPEP810LazyImportsCLIAndEnv(t *testing.T) {
	// 1. -X lazy_imports=all makes top-level imports lazy, EXCEPT inside try/except (Guardrail 1)
	stdout, stderr, code := runFythonCLI(t, "", nil, "-X", "lazy_imports=all", "-c", `
import sys, types
import json
assert sys.flags.lazy_imports == 1
assert sys.get_lazy_imports() == "all"
assert "json" not in sys.modules
assert isinstance(globals()["json"], types.LazyImportType)

caught = False
try:
    import nonexistent_module_for_lazy_try_test
except ImportError:
    caught = True
assert caught, "try/except ImportError must stay eager under -X lazy_imports=all"

assert json.loads('{"k": 1}') == {"k": 1}
assert "json" in sys.modules
print("ALL_OK")
`)
	if code != 0 || !strings.Contains(stdout, "ALL_OK") {
		t.Fatalf("-X lazy_imports=all failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// 2. -X lazy_imports=normal keeps regular imports eager
	stdout, stderr, code = runFythonCLI(t, "", nil, "-X", "lazy_imports=normal", "-c", `
import sys
import json
assert sys.flags.lazy_imports == -1
assert sys.get_lazy_imports() == "normal"
assert "json" in sys.modules
print("NORMAL_OK")
`)
	if code != 0 || !strings.Contains(stdout, "NORMAL_OK") {
		t.Fatalf("-X lazy_imports=normal failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// 3. Strict CPython 3.15.2 parity: -X lazy_imports=none and PYTHON_LAZY_IMPORTS=none fail
	_, stderr, code = runFythonCLI(t, "", nil, "-X", "lazy_imports=none", "-c", "pass")
	if code == 0 {
		t.Fatalf("expected non-zero exit for -X lazy_imports=none, got 0")
	}
	if !strings.Contains(stderr, "expected 'all' or 'normal'") {
		t.Fatalf("unexpected stderr for -X lazy_imports=none: %q", stderr)
	}

	_, stderr, code = runFythonCLI(t, "", []string{"PYTHON_LAZY_IMPORTS=none"}, "-c", "pass")
	if code == 0 {
		t.Fatalf("expected non-zero exit for PYTHON_LAZY_IMPORTS=none, got 0")
	}
	if !strings.Contains(stderr, "expected 'all' or 'normal'") {
		t.Fatalf("unexpected stderr for PYTHON_LAZY_IMPORTS=none: %q", stderr)
	}

	// 4. PYTHON_LAZY_IMPORTS=all works and is ignored under -E
	stdout, stderr, code = runFythonCLI(t, "", []string{"PYTHON_LAZY_IMPORTS=all"}, "-c", `
import sys, json
assert sys.flags.lazy_imports == 1
assert "json" not in sys.modules
print("ENV_ALL_OK")
`)
	if code != 0 || !strings.Contains(stdout, "ENV_ALL_OK") {
		t.Fatalf("PYTHON_LAZY_IMPORTS=all failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	stdout, stderr, code = runFythonCLI(t, "", []string{"PYTHON_LAZY_IMPORTS=all"}, "-E", "-c", `
import sys, json
assert sys.flags.lazy_imports == -1
assert "json" in sys.modules
print("ENV_IGNORED_OK")
`)
	if code != 0 || !strings.Contains(stdout, "ENV_IGNORED_OK") {
		t.Fatalf("-E ignore PYTHON_LAZY_IMPORTS failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// 5. sys.set_lazy_imports runtime toggling and validation
	runParityCode(t, `
import sys
assert sys.get_lazy_imports() == "normal"
sys.set_lazy_imports("all")
assert sys.get_lazy_imports() == "all"
sys.set_lazy_imports("normal")
assert sys.get_lazy_imports() == "normal"
try:
    sys.set_lazy_imports("none")
    assert False, "expected ValueError"
except ValueError:
    pass
`)
}

func TestPEP829StartStartupFiles(t *testing.T) {
	venvRoot := t.TempDir()
	sitePkgs := filepath.Join(venvRoot, "lib", "python3.15", "site-packages")
	extraSrc := filepath.Join(venvRoot, "extra_src")
	if err := os.MkdirAll(sitePkgs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extraSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(venvRoot, "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Module living in extraSrc (added via myhook.pth path line) to prove paths
	// are added to sys.path BEFORE .start entry points execute.
	hookPy := `
import sys

def init():
    sys._start_events = getattr(sys, "_start_events", []) + ["init"]

class Holder:
    @staticmethod
    def boot():
        sys._start_events = getattr(sys, "_start_events", []) + ["boot"]
`
	if err := os.WriteFile(filepath.Join(extraSrc, "pkg_start_hook.py"), []byte(hookPy), 0o644); err != nil {
		t.Fatal(err)
	}

	// myhook.pth has BOTH a path line (must still apply!) and an import line (must be SUPPRESSED by myhook.start!)
	myhookPth := extraSrc + "\nimport sys; sys._suppressed_pth_ran = True\n"
	if err := os.WriteFile(filepath.Join(sitePkgs, "myhook.pth"), []byte(myhookPth), 0o644); err != nil {
		t.Fatal(err)
	}
	myhookStart := "\ufeff# PEP 829 startup file\npkg_start_hook:init\npkg_start_hook:Holder.boot\n"
	if err := os.WriteFile(filepath.Join(sitePkgs, "myhook.start"), []byte(myhookStart), 0o644); err != nil {
		t.Fatal(err)
	}

	// Empty .start file must still suppress matching .pth import line
	if err := os.WriteFile(filepath.Join(sitePkgs, "empty_sup.pth"), []byte("import sys; sys._empty_sup_pth_ran = True\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sitePkgs, "empty_sup.start"), []byte("# comment only\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Standalone .pth without matching .start must still run its import line
	if err := os.WriteFile(filepath.Join(sitePkgs, "plain.pth"), []byte("import sys; sys._plain_pth_ran = True\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runFythonCLI(t, "", []string{"VIRTUAL_ENV=" + venvRoot}, "-c", `
import sys
assert getattr(sys, "_start_events", None) == ["init", "boot"], sys.__dict__.get("_start_events")
assert getattr(sys, "_suppressed_pth_ran", False) is False
assert getattr(sys, "_empty_sup_pth_ran", False) is False
assert getattr(sys, "_plain_pth_ran", False) is True
print("PEP829_OK")
`)
	if code != 0 || !strings.Contains(stdout, "PEP829_OK") {
		t.Fatalf("PEP 829 .start test failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestMathIntegerSubmodule(t *testing.T) {
	code := `
import math
import sys

assert hasattr(math, "integer")
assert "math.integer" in sys.modules

import math.integer as mi
assert mi is math.integer
assert mi is sys.modules["math.integer"]

from math.integer import comb, factorial, gcd, isqrt, lcm, perm

assert gcd(48, 18) == 6
assert lcm(12, 18) == 36
assert isqrt(17) == 4
assert factorial(5) == 120
assert comb(10, 3) == 120
assert comb(5, 0) == 1
assert comb(5, 5) == 1
assert comb(5, 6) == 0
assert perm(10, 3) == 720
assert perm(5, 0) == 1
assert perm(5, 6) == 0
assert perm(5) == factorial(5)
assert perm(5, None) == factorial(5)
assert perm(25, None) == factorial(25)

# bool and __index__ support
class Idx:
    def __init__(self, v):
        self.v = v
    def __index__(self):
        return self.v

assert comb(True, False) == 1
assert comb(True, True) == 1
assert perm(True, True) == 1
assert perm(False, None) == 1
assert comb(Idx(10), Idx(3)) == 120
assert perm(Idx(6), Idx(2)) == 30
assert perm(Idx(5), None) == 120

# Large arbitrary-precision results
assert comb(100, 50) == 100891344545564193334812497256
assert perm(30, 10) == 109027350432000

# Negative ValueError checks
for fn, args in [
    (comb, (-1, 2)),
    (comb, (2, -1)),
    (perm, (-1,)),
    (perm, (-1, None)),
    (perm, (5, -1)),
]:
    try:
        fn(*args)
        assert False, f"expected ValueError for {fn}{args}"
    except ValueError:
        pass

# Non-integer TypeError checks
for fn, args in [
    (comb, (5.0, 2)),
    (comb, (5, "2")),
    (perm, (5.5, 2)),
    (perm, (5, 2.0)),
]:
    try:
        fn(*args)
        assert False, f"expected TypeError for {fn}{args}"
    except TypeError:
        pass
`
	runParityCode(t, code)
}
