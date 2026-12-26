package vm_test

import "testing"

func TestClassStarredBasesUnpacking(t *testing.T) {
	runSnippet(t, `
class Mixin:
    pass

bases1 = (ValueError,)
bases2 = [KeyError, LookupError]
empty = ()

class A(*bases1):
    pass

class B(Mixin, *bases1):
    pass

class C(*bases1, *bases2):
    pass

class D(*empty):
    pass

class Meta(type):
    pass

class E(*bases1, metaclass=Meta):
    pass

gen_bases = (x for x in (RuntimeError,))
class F(*gen_bases):
    pass

assert [c.__name__ for c in A.__mro__] == ['A', 'ValueError', 'Exception', 'BaseException', 'object']
assert [c.__name__ for c in B.__mro__] == ['B', 'Mixin', 'ValueError', 'Exception', 'BaseException', 'object']
assert [c.__name__ for c in C.__mro__] == ['C', 'ValueError', 'KeyError', 'LookupError', 'Exception', 'BaseException', 'object']
assert [c.__name__ for c in D.__mro__] == ['D', 'object']
assert [c.__name__ for c in E.__mro__] == ['E', 'ValueError', 'Exception', 'BaseException', 'object']
assert type(E).__name__ == 'Meta'
assert [c.__name__ for c in F.__mro__] == ['F', 'RuntimeError', 'Exception', 'BaseException', 'object']
assert issubclass(A, ValueError)
assert issubclass(B, Mixin) and issubclass(B, ValueError)
assert issubclass(C, ValueError) and issubclass(C, KeyError)
assert issubclass(F, RuntimeError)
`)
}
