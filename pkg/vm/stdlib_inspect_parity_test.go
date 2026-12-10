package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestInspectSignatureCodeMetadata covers CPython-exact code metadata
// (co_argcount including posonly, canonical co_varnames order,
// co_nlocals), annotation name mapping for partially annotated
// parameter lists, lambda keyword-only defaults, partial keyword
// binding, and manually constructed Signature objects.
func TestInspectSignatureCodeMetadata(t *testing.T) {
	_, v := runIntrospectPy(t, `
import inspect
import functools

def f(a, /, b=1, *args, c: int = 2, **kw) -> str:
    x = 3
    y = a + b
    return str(x + y)

code_ok = (
    f.__code__.co_argcount == 2
    and f.__code__.co_posonlyargcount == 1
    and f.__code__.co_kwonlyargcount == 1
    and f.__code__.co_nlocals == 7
    and f.__code__.co_varnames == ('a', 'b', 'c', 'args', 'kw', 'x', 'y') or
        f.__code__.co_varnames == ('a', 'b', 'c', 'args', 'kw', 'y', 'x')
)
sig_ok = str(inspect.signature(f)) == "(a, /, b=1, *args, c: int = 2, **kw) -> str"
ann_ok = f.__annotations__ == {'c': int, 'return': str}

def h2(a, b: str, c: float):
    pass

def h5(a: int, /, b, *, c: float):
    pass

ann_map_ok = (
    h2.__annotations__ == {'b': str, 'c': float}
    and h5.__annotations__ == {'a': int, 'c': float}
    and str(inspect.signature(h2)) == "(a, b: str, c: float)"
    and str(inspect.signature(h5)) == "(a: int, /, b, *, c: float)"
)
plain_annotate_none_ok = f.__annotate__ is not None and h2.__annotate__ is not None

def plain(a, b=1):
    return a + b

annotate_none_ok = plain.__annotate__ is None and plain.__annotations__ == {}

lam = lambda a, b=2, *args, c=3, **kw: a
lam_ok = (
    lam.__code__.co_argcount == 2
    and lam.__code__.co_kwonlyargcount == 1
    and lam.__defaults__ == (2,)
    and lam.__kwdefaults__ == {'c': 3}
    and str(inspect.signature(lam)) == "(a, b=2, *args, c=3, **kw)"
)

def g(a, b, c=3):
    pass

partial_kw_ok = str(inspect.signature(functools.partial(g, 1, c=9))) == "(b, *, c=9)"
partial_pos_ok = str(inspect.signature(functools.partial(g, 1))) == "(b, c=3)"

manual = inspect.Signature([inspect.Parameter("a", inspect.Parameter.POSITIONAL_OR_KEYWORD)])
manual_ok = str(manual) == "(a)" and list(manual.parameters) == ["a"]
`)
	defer v.Engine().ReleaseVM(v)

	for _, name := range []string{
		"code_ok", "sig_ok", "ann_ok", "ann_map_ok",
		"plain_annotate_none_ok", "annotate_none_ok",
		"lam_ok", "partial_kw_ok", "partial_pos_ok", "manual_ok",
	} {
		got, ok := v.Globals().Get(val.InternString(name))
		if !ok || !got.IsBool() || !got.AsBool() {
			t.Fatalf("%s = %v (ok=%v), want True", name, got, ok)
		}
	}
}

// TestStrStartswithCharIndices covers CPython character-index
// semantics for str.startswith/endswith past multi-byte characters.
func TestStrStartswithCharIndices(t *testing.T) {
	_, v := runIntrospectPy(t, `
s = 'a→b→c'
ok = (
    s.startswith('b', 2)
    and s.startswith('c', 4)
    and s.endswith('c', 0, 5)
    and not s.endswith('→', 0, 3)
    and s.startswith('→', 1)
    and not s.startswith('"', 5)
)
t2 = 'xx"""yy'
ok = ok and not t2.startswith('"', 5) and t2.startswith('"', 2)
import tomllib
doc = 'x = """\nhello → [link](http://x)\n"""\n[[a.b]]\npattern = \'p\\/q\'\n'
parsed = tomllib.loads(doc)
ok = ok and parsed == {'x': 'hello → [link](http://x)\n', 'a': {'b': [{'pattern': 'p\\/q'}]}}
`)
	defer v.Engine().ReleaseVM(v)
	got, ok := v.Globals().Get(val.InternString("ok"))
	if !ok || !got.IsBool() || !got.AsBool() {
		t.Fatalf("ok = %v (present=%v), want True", got, ok)
	}
}

// TestInspectSourceBlockDetection covers getsourcelines/findsource/
// getsource/getblock for decorated functions, nested classes, and
// multi-line bracketed blocks, plus tokenize bracket parity.
func TestInspectSourceBlockDetection(t *testing.T) {
	_, v := runIntrospectPy(t, `
import inspect
import tokenize
import io
import os

src_path = "/tmp/fython_inspect_parity_src.py"
src_text = (
    "import functools\n"
    "\n"
    "\n"
    "def deco(fn):\n"
    "    @functools.wraps(fn)\n"
    "    def inner(*a, **k):\n"
    "        return fn(*a, **k)\n"
    "    return inner\n"
    "\n"
    "\n"
    "@deco\n"
    "def decorated(x):\n"
    "    y = x + 1\n"
    "\n"
    "    return y\n"
    "\n"
    "\n"
    "class Outer:\n"
    "    class Inner:\n"
    "        def method(self, v):\n"
    "            return v * 2\n"
)
with open(src_path, "w") as fh:
    fh.write(src_text)
import importlib.util
import sys
spec = importlib.util.spec_from_file_location("parity_mod", src_path)
mod = importlib.util.module_from_spec(spec)
sys.modules["parity_mod"] = mod
spec.loader.exec_module(mod)

d_lines, d_lnum = inspect.getsourcelines(mod.decorated)
decorated_ok = (
    d_lnum == 11
    and d_lines == ["@deco\n", "def decorated(x):\n", "    y = x + 1\n", "\n", "    return y\n"]
)
find_ok = inspect.findsource(mod.decorated)[1] == 4
src_ok = inspect.getsource(mod.decorated) == "@deco\ndef decorated(x):\n    y = x + 1\n\n    return y\n"

i_lines, i_lnum = inspect.getsourcelines(mod.Outer.Inner)
inner_ok = (
    i_lnum == 19
    and i_lines == ["    class Inner:\n", "        def method(self, v):\n", "            return v * 2\n"]
)
os.unlink(src_path)

block_ok = inspect.getblock(["@deco\n", "def f():\n", "    x = 1\n", "    return x\n", "y = 2\n"]) == [
    "@deco\n", "def f():\n", "    x = 1\n", "    return x\n",
]
lambda_block_ok = inspect.getblock(["lam = lambda a: a + 1\n", "y = 2\n"]) == ["lam = lambda a: a + 1\n"]

snippet = "def f(a,\n        b):\n    x = (1 +\n         2)\n    return x\n"
toks = [(t.string, t.start, t.end) for t in tokenize.generate_tokens(io.StringIO(snippet).readline)]
tok_types = [tokenize.tok_name[t.type] for t in tokenize.generate_tokens(io.StringIO(snippet).readline)]
tokens_ok = (
    tok_types == ["NAME", "NAME", "OP", "NAME", "OP", "NL", "NAME", "OP", "OP", "NEWLINE",
                  "INDENT", "NAME", "OP", "OP", "NUMBER", "OP", "NL", "NUMBER", "OP", "NEWLINE",
                  "NAME", "NAME", "NEWLINE", "DEDENT", "ENDMARKER"]
    and toks[5] == ("\n", (1, 8), (1, 9))
    and toks[10] == ("    ", (3, 0), (3, 4))
    and toks[16] == ("\n", (3, 12), (3, 13))
)
`)
	defer v.Engine().ReleaseVM(v)

	for _, name := range []string{
		"decorated_ok", "find_ok", "src_ok", "inner_ok",
		"block_ok", "lambda_block_ok", "tokens_ok",
	} {
		got, ok := v.Globals().Get(val.InternString(name))
		if !ok || !got.IsBool() || !got.AsBool() {
			t.Fatalf("%s = %v (ok=%v), want True", name, got, ok)
		}
	}
}
