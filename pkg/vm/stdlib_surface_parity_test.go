package vm_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

// runDiffCPython315 executes script under both Fython and CPython 3.15 (when
// python3.15 is installed) and verifies identical stdout.
func runDiffCPython315(t *testing.T, name, script string, extraPaths ...string) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		engine := vm.NewEngine()
		engine.SetCompileHook(compiler.CompileSource)
		if len(extraPaths) > 0 {
			engine.SetSearchPaths(extraPaths)
		}
		v := engine.AcquireVM()
		defer engine.ReleaseVM(v)

		// Redirect sys.stdout to an io.StringIO buffer before running script in
		// its own clean module globals dict.
		setupCO, err := compiler.CompileSourceWithFilename([]byte("import io, sys\n_cap = io.StringIO()\nsys.stdout = _cap\n"), "<setup>")
		if err != nil {
			t.Fatalf("setup compile failed: %v", err)
		}
		setupGlobals := val.NewDictVal(8).AsDict()
		v.RunCodeWithGlobals(setupCO, setupGlobals)

		co, err := compiler.CompileSourceWithFilename([]byte(script), "<diff>")
		if err != nil {
			t.Fatalf("fython compile failed: %v", err)
		}
		modGlobals := val.NewDictVal(32).AsDict()
		v.RunCodeWithGlobals(co, modGlobals)

		readCO, err := compiler.CompileSourceWithFilename([]byte("_out = _cap.getvalue()\n"), "<read>")
		if err != nil {
			t.Fatalf("read compile failed: %v", err)
		}
		v.RunCodeWithGlobals(readCO, setupGlobals)
		outVal, _ := setupGlobals.Get(val.InternString("_out"))
		fyOut := outVal.AsString()

		pyBin, err := exec.LookPath("python3.15")
		if err != nil {
			t.Logf("python3.15 not found on PATH; verified fython execution only")
			return
		}
		cmd := exec.Command(pyBin, "-c", script)
		if len(extraPaths) > 0 {
			env := os.Environ()
			env = append(env, "PYTHONPATH="+strings.Join(extraPaths, string(os.PathListSeparator)))
			cmd.Env = env
		}
		cpyOut, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("python3.15 failed: %v\noutput:\n%s", err, string(cpyOut))
		}
		if fyOut != string(cpyOut) {
			t.Fatalf("CPython 3.15 differential mismatch for %s:\n--- CPython 3.15 ---\n%s\n--- Fython ---\n%s",
				name, string(cpyOut), fyOut)
		}
	})
}

func TestStdlibSurfaceParityDifferential(t *testing.T) {
	runDiffCPython315(t, "ModuleAndFunctionLocals", `
from os.path import *
print("mod_is_globals:", locals() is globals())
print("star_in_locals:", "join" in locals(), "basename" in locals())

g = {}
l = {}
exec("x = 42\nr = locals()", g, l)
print("exec_locals_identity:", l["r"] is l, "x" in l, "x" in g, l["x"])

def fn(a, b=3):
    c = a + b
    d = locals()
    d["mutated"] = 99
    return type(d) is dict, d["a"], d["b"], d["c"], "mutated" in locals()

print("fn_locals:", fn(10))
`)

	runDiffCPython315(t, "EncodingsAndCodecs", `
import codecs
import encodings
import encodings.aliases
import encodings.idna
import encodings.utf_8
import encodings.cp1252
import encodings.shift_jis
import encodings.gb18030
import importlib

print("norm:", encodings.normalize_encoding("UTF-8 sig"), encodings.normalize_encoding("ISO-8859-1"))
print("alias_u8:", encodings.aliases.aliases["u8"])
print("search_latin1:", encodings.search_function("latin1").name)
print("lookup_w1252:", codecs.lookup("windows-1252").name)
print("utf8_mod:", encodings.utf_8.getregentry().name)
print("cp1252_euro:", encodings.cp1252.decoding_table[128])
print("idna_encode:", "bücher.example".encode("idna"))
print("idna_decode:", b"xn--bcher-kva.example".decode("idna"))
print("punycode_rt:", "héllo€".encode("punycode").decode("punycode"))

for enc in [
    "utf-8", "utf-8-sig", "ascii", "latin-1", "utf-16", "utf-16-le", "utf-32",
    "cp1252", "cp437", "iso8859_15", "koi8_r", "mac_roman",
    "raw_unicode_escape", "unicode_escape",
    "shift_jis", "euc_jp", "gb18030", "euc_kr",
]:
    sample = "hello" if enc == "ascii" else "héllo"
    b = sample.encode(enc, "replace")
    print(enc, b.decode(enc))

try:
    "hello".encode("idna", "replace")
except UnicodeError as e:
    print("idna_err:", type(e).__name__)

dec = importlib.import_module("encodings.cp1252").IncrementalDecoder(errors="ignore")
print("inc_dec:", dec.decode(b"\x80hello", final=True))
`)

	runDiffCPython315(t, "TimeAndOperator", `
import time
import operator

t9 = (2020, 1, 2, 3, 4, 5, 3, 2, 0)
print("asctime:", time.asctime(t9))
print("mktime_type:", type(time.mktime(t9)).__name__)
print("ctime_len:", len(time.ctime(0)))
time.tzset()

class Mat:
    def __init__(self, v):
        self.v = v
    def __matmul__(self, other):
        return Mat(self.v * other.v)
    def __imatmul__(self, other):
        self.v *= other.v
        return self
    def __iand__(self, other):
        self.v &= other.v
        return self
    def __ior__(self, other):
        self.v |= other.v
        return self

a, b = Mat(6), Mat(7)
print("matmul:", operator.matmul(a, b).v, operator.__matmul__(a, b).v)
c = operator.imatmul(a, b)
print("imatmul:", c is a, a.v)
d = Mat(0b1100)
operator.iand(d, Mat(0b1010))
operator.ior(d, Mat(0b0001))
print("iand_ior:", d.v)
print("names:", operator.matmul.__name__, operator.imatmul.__name__, operator.iand.__name__, operator.ior.__name__, operator.iadd.__name__)
print("dunders:", operator.__iand__ is operator.iand, operator.__ior__ is operator.ior, operator.__imatmul__ is operator.imatmul)
`)

	runDiffCPython315(t, "ASTCompileSafetyAndEOFDedent", `
import ast

mod = ast.Module(body=[ast.FunctionDef(
    name="<builder:demo>",
    args=ast.arguments(posonlyargs=[], args=[], vararg=None, kwonlyargs=[], kw_defaults=[], kwarg=None, defaults=[]),
    body=[ast.Pass()],
    decorator_list=[],
    returns=None,
    type_comment=None,
    type_params=[],
)], type_ignores=[])
ast.fix_missing_locations(mod)
co = compile(mod, "<synth>", "exec")
ns = {}
exec(co, ns)
print("synth_fn:", "<builder:demo>" in ns)

src = "def f():\n    try:\n        pass\n    except Exception:\n        raise"
co2 = compile(ast.parse(src), "<eof>", "exec")
ns2 = {}
exec(co2, ns2)
print("eof_raise_fn:", callable(ns2["f"]))

src3 = "def g():\n    if True:\n        return"
co3 = compile(ast.parse(src3), "<eof_ret>", "exec")
ns3 = {}
exec(co3, ns3)
print("eof_return:", ns3["g"]())
`)

	runDiffCPython315(t, "SysFlagsAndPlatform", `
import platform
import sys

f = sys.flags
print("flags_is_tuple:", isinstance(f, tuple))
print("flags_len:", len(f), f.n_sequence_fields, f.n_fields, f.n_unnamed_fields)
print("flags_index:", f[0], f[3], f.debug, f.optimize)
print("flags_repr_prefix:", repr(f).startswith("sys.flags(debug="))

class CustomTuple(tuple):
    def __iter__(self):
        yield from (10, 20, 30)

x, y, z = CustomTuple((1, 2))
print("tuple_subclass_unpack:", x, y, z)

p = platform.platform()
print("platform_nonempty:", isinstance(p, str) and len(p) > 0)
u = platform.uname()
a, b, c, d, e, proc = u
print("uname_unpack:", isinstance(a, str) and len(a) > 0)
`)

	runDiffCPython315(t, "SteppedRangeGenericAliasUnicodeBidi", `
import collections.abc
import types
import typing
import unicodedata

r = range(0, 100, 7)
print("range_type:", type(r).__name__, repr(r), len(r), r.start, r.stop, r.step)
print("range_ops:", r[0], r[-1], 14 in r, 15 in r, list(r[:3]), list(reversed(range(0, 10, 3))))
print("range_eq:", range(0, 10, 2) == range(0, 9, 2), range(0, 10, 2) == range(0, 11, 2))

T = typing.TypeVar("T")
ca = collections.abc.Callable[[T], int]
print("callable_ga:", repr(ca[str]))
print("ga_dict_getitem:", "__getitem__" in vars(types.GenericAlias))

U = list[T] | tuple[T, ...]
print("union_sub:", repr(U[int]))

Ø = 123
café = 456
print("unicode_ident:", Ø + café)

print("bidi:", unicodedata.bidirectional("A"), unicodedata.bidirectional("\u05d0"), unicodedata.bidirectional("1"), unicodedata.bidirectional("\u202a"))
print("decomp:", unicodedata.decomposition("é"))
print("combining:", unicodedata.combining("\u0301"), unicodedata.combining("a"))
`)

	// Temp site-packages test for importlib.metadata + PEP 420 namespace packages
	tmpDir := t.TempDir()
	distInfo := filepath.Join(tmpDir, "samplepkg-2.4.1.dist-info")
	if err := os.MkdirAll(distInfo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distInfo, "METADATA"),
		[]byte("Metadata-Version: 2.1\nName: samplepkg\nVersion: 2.4.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distInfo, "entry_points.txt"),
		[]byte("[sample.plugins]\ndemo = samplepkg:main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nsSub := filepath.Join(tmpDir, "nsparent", "nschild")
	if err := os.MkdirAll(nsSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "nsparent", "__init__.py"), []byte("PARENT = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nsSub, "leaf.py"), []byte("VALUE = 77\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runDiffCPython315(t, "ImportlibMetadataAndNamespacePackages", `
import importlib.metadata as md
import nsparent.nschild.leaf as leaf

print("version:", md.version("samplepkg"))
names = sorted(d.metadata["Name"] for d in md.distributions() if d.metadata["Name"] == "samplepkg")
print("dists:", names)
eps = [(ep.name, ep.value) for ep in md.entry_points(group="sample.plugins")]
print("eps:", eps)
print("ns_leaf:", leaf.VALUE)
`, tmpDir)
}

func TestConcurrentInterpretersAndCacheTagSurface(t *testing.T) {
	runSnippet(t, `
import concurrent.futures
import concurrent.interpreters as ci
import sys

assert sys.implementation.cache_tag == "fython-315", sys.implementation.cache_tag
assert issubclass(ci.ExecutionFailed, ci.InterpreterError)
assert issubclass(ci.InterpreterNotFoundError, ci.InterpreterError)
assert issubclass(ci.NotShareableError, TypeError)
assert ci.get_main().id == 0
assert ci.get_current().id == 0
assert ci.is_shareable(42) is True

raised = False
try:
    ci.create()
except ci.InterpreterError:
    raised = True
assert raised, "expected create() to raise InterpreterError"
`)
}
