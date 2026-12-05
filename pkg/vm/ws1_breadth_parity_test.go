package vm_test

import (
	"os"
	"path/filepath"
	"testing"
)

// Workstream 1 breadth/parity differential tests. Each source is executed by
// both Fython (runPyAndCapture) and the reference CPython 3.15.2 (runCPython3);
// their stdout must match byte-for-byte. These cover the four WS1 fixes:
//
//  1. PEP 560 __mro_entries__ dispatch for parametrised generic/ABC bases.
//  2. dir(cls) / __dir__ excluding metaclass-only attributes.
//  3. staticmethod/classmethod descriptor metadata.
//  4. Native-extension loader selection / missing-shim ImportError.

func assertParity(t *testing.T, src string) {
	t.Helper()
	got := runPyAndCapture(t, src)
	want := runCPython3(t, src)
	if got != want {
		t.Fatalf("Fython/CPython divergence\n--- Fython ---\n%s\n--- CPython ---\n%s\n--- source ---\n%s", got, want, src)
	}
}

// TestWS1GenericBaseMroEntriesParity exercises parametrised generic/ABC bases.
// Before the fix, `class C(Generic[K,V], MutableMapping[K,V])` aborted with
// "TypeError: __mro_entries__ must return a tuple" because the membership test
// inside typing's __mro_entries__ re-entered Python without publishing the
// interpreter stack pointer, clobbering the caller's locals.
func TestWS1GenericBaseMroEntriesParity(t *testing.T) {
	const src = `
import typing
import collections.abc

K = typing.TypeVar("K")
V = typing.TypeVar("V")

class OnlyHolder(typing.MutableMapping[K, V]):
    pass

class Both(typing.Generic[K, V], typing.MutableMapping[K, V]):
    pass

print([c.__name__ for c in OnlyHolder.__mro__])
print([c.__name__ for c in Both.__mro__])
print(issubclass(OnlyHolder, collections.abc.MutableMapping))
print(issubclass(Both, typing.Generic), issubclass(Both, collections.abc.Mapping))

# The exact statement shape that used to be mis-compiled: a membership test
# over a tuple containing an object whose __eq__ returns NotImplemented,
# followed by a for/else over a slice of that tuple.
alias = typing.MutableMapping[K, V]

def probe(self, bases):
    res = []
    if self.__origin__ not in bases:
        res.append("X")
    for b in bases[1:]:
        pass
    else:
        res.append("Y")
    return res

print(probe(alias, (alias,)))
print(probe(alias, ()))
`
	assertParity(t, src)
}

// TestWS1DirClassParity verifies dir() on a class object is exactly the union
// of its MRO dictionaries and never leaks metaclass-only names such as mro.
func TestWS1DirClassParity(t *testing.T) {
	const src = `
class Base:
    base_attr = 1

class Meta(type):
    def meta_m(self):
        pass

class X(Base, metaclass=Meta):
    x_attr = 2
    @staticmethod
    def sm():
        pass
    @classmethod
    def cm(cls):
        pass

print("mro" in dir(X), "meta_m" in dir(X), "__subclasses__" in dir(X), "__call__" in dir(X))
print("x_attr" in dir(X), "base_attr" in dir(X), "sm" in dir(X), "cm" in dir(X))
print("mro" in dir(object), "mro" in dir(type))
print("mro" in dir(X()))

class Plain:
    y = 1

print("mro" in dir(Plain), "y" in dir(Plain))
print(sorted(n for n in dir(X) if n == "mro"))
`
	assertParity(t, src)
}

// TestWS1StaticmethodClassmethodMetadataParity checks the CPython 3.10+
// descriptor metadata that pytest uses when introspecting decorated fixtures.
func TestWS1StaticmethodClassmethodMetadataParity(t *testing.T) {
	const src = `
class C:
    @staticmethod
    def sm():
        "smdoc"

    @classmethod
    def cm(cls):
        "cmdoc"

for label in ("sm", "cm"):
    d = C.__dict__[label]
    print(label, d.__name__, d.__qualname__, repr(d.__doc__))
    print(label, d.__annotations__, d.__wrapped__ is d.__func__)

print("sm callable:", callable(C.__dict__["sm"]))
print("sm direct call:", repr(C.__dict__["sm"]()))
print("static via class:", C().sm is C.sm)
print("classmethod binds to class:", C().cm.__self__ is C)

# @fixture-style stacking: staticmethod under another decorator.
def wrapper(fn):
    return fn

class D:
    @wrapper
    @staticmethod
    def stacked():
        return 7

print("stacked name:", D.__dict__["stacked"].__name__)
print("stacked call:", D.stacked())
`
	assertParity(t, src)
}

// TestWS1ExtensionLoaderSelectionParity verifies that spec_from_file_location
// chooses the extension loader for a native suffix instead of handing the file
// to SourceFileLoader (which would try to parse the .so as Python source).
func TestWS1ExtensionLoaderSelectionParity(t *testing.T) {
	const src = `
import importlib.util
for name in ("probe.cpython-315-x86_64-linux-gnu.so", "probe.abi3.so", "probe.py"):
    spec = importlib.util.spec_from_file_location("probe", "/tmp/" + name)
    print(name, type(spec.loader).__name__)
`
	assertParity(t, src)
}

// TestWS1MissingShimRaisesImportError proves that importing a native module
// without the ABI shim fails with a catchable ImportError (never a RuntimeError
// or a SyntaxError), so optional C-extension fallbacks such as
// `try: from ._speedups import x except ImportError:` keep working.
func TestWS1MissingShimRaisesImportError(t *testing.T) {
	dir := t.TempDir()
	suffix := ".cpython-315-x86_64-linux-gnu.so"
	target := filepath.Join(dir, "ws1_bogus_ext"+suffix)
	// ELF-ish garbage: a valid file the loader will dlopen and fail on (or, with
	// no shim, report as disabled) — either way it must surface as ImportError.
	if err := os.WriteFile(target, []byte("\x7fELF not a real module"), 0o644); err != nil {
		t.Fatal(err)
	}

	src := `
import sys
sys.path.insert(0, ` + goString(dir) + `)
try:
    import ws1_bogus_ext
    print("IMPORTED")
except ImportError:
    print("ImportError")
except Exception as exc:
    print("OTHER", type(exc).__name__)
`
	got := runPyAndCapture(t, src)
	if got != "ImportError\n" {
		t.Fatalf("importing a native extension without the shim should raise ImportError, got %q", got)
	}
}

// goString renders a Go string as a double-quoted Python string literal.
func goString(s string) string {
	out := make([]byte, 0, len(s)+2)
	out = append(out, '"')
	for i := range len(s) {
		c := s[i]
		switch c {
		case '\\', '"':
			out = append(out, '\\', c)
		default:
			out = append(out, c)
		}
	}
	out = append(out, '"')
	return string(out)
}
