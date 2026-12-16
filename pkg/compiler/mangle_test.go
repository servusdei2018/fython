package compiler

import "testing"

// Private-name mangling: __spam inside a class body (including nested
// functions/comprehensions) binds as _ClassName__spam, must not end in __,
// and the innermost enclosing class supplies the prefix.
func TestStep26NameManglingNamespacePattern(t *testing.T) {
	src := `
class Namespace:
    def __init__(self, **kw):
        object.__setattr__(self, "__attrs", dict(kw))
    def __getattribute__(self, name):
        if name in ("__attrs", "__dict__", "__class__"):
            return object.__getattribute__(self, name)
        attrs = object.__getattribute__(self, "__attrs")
        try:
            return attrs[name]
        except KeyError:
            raise AttributeError(name)
    def __setattr__(self, name, value):
        if name == "__attrs":
            object.__setattr__(self, name, value)
        else:
            object.__getattribute__(self, "__attrs")[name] = value

ns = Namespace(a=1)
ns.b = 2
res = (ns.a, ns.b)
`
	_, v := runPython(t, src)
	resVal, ok := v.GetGlobal("res")
	if !ok || !resVal.IsTuple() {
		t.Fatalf("res = %v, want (1, 2)", resVal)
	}
	items := resVal.AsTuple().Items
	if items[0].AsInt64() != 1 || items[1].AsInt64() != 2 {
		t.Fatalf("res = %v, want (1, 2)", items)
	}
}

func TestStep26NameManglingForms(t *testing.T) {
	src := `
class C:
    __cv = 10
    def __m(self, __p=3):
        return __p
    def call(self):
        return self.__m()
    def kw(self):
        def f(__p=9):
            return __p
        try:
            f(__p=4)
            return "no-error"
        except TypeError:
            return f(_C__p=4)
    def glob(self):
        global __g
        __g = 5
        return __g
c = C()
call_res = c.call()
kw_res = c.kw()
glob_res = c.glob()
g_mangled = globals().get("_C__g")
g_plain = globals().get("__g")
cv_res = c._C__cv
m_name = C.__dict__["_C__m"].__name__
m_qual = C.__dict__["_C__m"].__qualname__
varnames = C.__m if False else C.__dict__["_C__m"].__code__.co_varnames
`
	_, v := runPython(t, src)
	checks := map[string]int64{"call_res": 3, "kw_res": 4, "glob_res": 5, "g_mangled": 5, "cv_res": 10}
	for name, want := range checks {
		got, ok := v.GetGlobal(name)
		if !ok || !got.IsInt64() || got.AsInt64() != want {
			t.Fatalf("%s = %v, want %d", name, got, want)
		}
	}
	if got, _ := v.GetGlobal("g_plain"); !got.IsNone() {
		t.Fatalf("globals()['__g'] = %v, want None", got)
	}
	if got, _ := v.GetGlobal("m_name"); got.AsString() != "__m" {
		t.Fatalf("__name__ = %v, want __m (unmangled)", got)
	}
	if got, _ := v.GetGlobal("m_qual"); got.AsString() != "C.__m" {
		t.Fatalf("__qualname__ = %v, want C.__m (unmangled)", got)
	}
	if got, _ := v.GetGlobal("varnames"); !got.IsTuple() || len(got.AsTuple().Items) < 2 || got.AsTuple().Items[1].AsString() != "_C__p" {
		t.Fatalf("co_varnames = %v, want second entry _C__p", got)
	}
}

func TestStep26NameManglingClassNameForms(t *testing.T) {
	src := `
class Outer:
    class __Inner:
        def m(self):
            self.__y = 2
            return self.__y
        def keys(self):
            return sorted(vars(self))
inner = Outer._Outer__Inner()
inner_res = inner.m()
inner_keys = inner.keys()
inner_name = type(inner).__name__

class _Foo:
    def m(self):
        self.__z = 1
        return self.__z
foo = _Foo()
foo_res = foo.m()
foo_keys = sorted(vars(foo))

class ___:
    def m(self):
        self.__z = 7
        return self.__z
anon = ___()
anon_res = anon.m()
anon_keys = sorted(vars(anon))
`
	_, v := runPython(t, src)
	strs := map[string]string{"inner_name": "__Inner"}
	for name, want := range strs {
		if got, _ := v.GetGlobal(name); got.AsString() != want {
			t.Fatalf("%s = %v, want %s", name, got, want)
		}
	}
	ints := map[string]int64{"inner_res": 2, "foo_res": 1, "anon_res": 7}
	for name, want := range ints {
		if got, _ := v.GetGlobal(name); !got.IsInt64() || got.AsInt64() != want {
			t.Fatalf("%s = %v, want %d", name, got, want)
		}
	}
	keyLists := map[string]string{"inner_keys": "_Inner__y", "foo_keys": "_Foo__z", "anon_keys": "__z"}
	for name, want := range keyLists {
		got, _ := v.GetGlobal(name)
		if !got.IsList() || len(got.AsList().Items) != 1 || got.AsList().Items[0].AsString() != want {
			t.Fatalf("%s = %v, want [%s]", name, got, want)
		}
	}
}

func TestStep26NameManglingComprehensionAndExcept(t *testing.T) {
	src := `
class C:
    def comp(self):
        xs = [__q for __q in range(3)]
        ys = [(__w := i) for i in range(3)]
        return xs, ys, __w
    def exc(self):
        try:
            raise ValueError(1)
        except ValueError as __e:
            pass
        for __i in range(2):
            pass
        import os as __m
        r = (__i, __m.__name__)
        del __i
        return r
c = C()
comp_res = c.comp()
exc_res = c.exc()
`
	_, v := runPython(t, src)
	comp, _ := v.GetGlobal("comp_res")
	items := comp.AsTuple().Items
	if len(items[0].AsList().Items) != 3 || items[2].AsInt64() != 2 {
		t.Fatalf("comp_res = %v", comp)
	}
	exc, _ := v.GetGlobal("exc_res")
	if exc.AsTuple().Items[0].AsInt64() != 1 || exc.AsTuple().Items[1].AsString() != "os" {
		t.Fatalf("exc_res = %v, want (1, 'os')", exc)
	}
}
