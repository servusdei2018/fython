package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

// runDecimal executes a Python program and requires it to complete without an
// unhandled exception. Assertions live inside the program so failures show the
// CPython-parity expectation.
func runDecimal(t *testing.T, code string) {
	t.Helper()
	e := vm.NewEngine()
	e.SetCompileHook(compiler.CompileSource)
	v := e.AcquireVM()
	defer e.ReleaseVM(v)
	v.SetGlobal("__name__", val.NewStringVal("__main__"))
	co, err := compiler.CompileSourceWithFilename([]byte(code), "<decimal-test>")
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	v.RunCode(co)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		t.Fatalf("unhandled exception:\n%s\n%s", v.FormatException(exc), code)
	}
}

func TestDecimalAttributeDispatch(t *testing.T) {
	runDecimal(t, `
from decimal import Decimal

# Decimal is immutable and has no __dict__: dynamic attributes are rejected.
d = Decimal("1.5")
try:
    d.x = 1
    raise AssertionError("Decimal accepted a dynamic attribute")
except AttributeError:
    pass

# A Python subclass still supports attributes.
class Money(Decimal):
    pass
m = Money("1.5")
m.x = 1
assert m.x == 1

# real returns self; imag is a Decimal zero. Subclasses inherit both via MRO.
assert d.real is d
assert d.imag == Decimal(0) and type(d.imag) is Decimal
assert m.real is m
assert m.imag == Decimal(0) and type(m.imag) is Decimal
`)
}

func TestDecimalNbSlotReflectedDispatch(t *testing.T) {
	runDecimal(t, `
from decimal import Decimal
from fractions import Fraction

assert Decimal("1.5") + 2 == Decimal("3.5")
assert Decimal("1.5") * 2 == Decimal("3.0")
assert Decimal("3") - Decimal("1.5") == Decimal("1.5")
assert abs(Decimal("-1.5")) == Decimal("1.5")

# The native slots must yield NotImplemented for unsupported operands so the
# reflected path stays intact (float/Fraction -> TypeError).
for bad in (2.0, Fraction(1, 2)):
    try:
        Decimal("1.5") + bad
        raise AssertionError("expected TypeError for %r" % (bad,))
    except TypeError:
        pass

# Reflected dispatch is preserved: a right operand with __radd__ gets its turn.
class Weird:
    def __radd__(self, other):
        return "weird"
assert Decimal("1") + Weird() == "weird"

class Sub(Decimal):
    def __radd__(self, other):
        return "subradd"
assert Decimal("1") + Sub("2") == "subradd"
`)
}

func TestDecimalActiveContextCacheInvalidation(t *testing.T) {
	runDecimal(t, `
from decimal import Decimal, getcontext, Context, localcontext

getcontext().prec = 28
c = Context(prec=5, rounding="ROUND_DOWN")
with localcontext(c):
    assert getcontext().prec == 5
    assert str(Decimal(1) / Decimal(3)) == "0.33333"
assert getcontext().prec == 28

# setcontext must also invalidate the memoized active context.
c2 = Context(prec=9)
saved = getcontext()
from decimal import setcontext
setcontext(c2)
assert getcontext().prec == 9
assert str(Decimal(1) / Decimal(3)) == "0.333333333"
setcontext(saved)
assert getcontext().prec == 28
`)
}
