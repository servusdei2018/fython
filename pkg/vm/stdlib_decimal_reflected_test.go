package vm_test

import "testing"

// TestDecimalReflectedOps covers int/bool/BigInt on the left of every Decimal
// arithmetic operator (__radd__ through __rpow__), preserving argument order
// for the non-commutative ones.
func TestDecimalReflectedOps(t *testing.T) {
	runDecimal(t, `
from decimal import Decimal
D = Decimal

assert 1 + D("0.5") == D("1.5")
assert 1 - D("0.25") == D("0.75")
assert 2 * D("0.5") == D("1.0")
assert 1 / D("4") == D("0.25")
assert 7 // D("2") == D("3")
assert 7 % D("4") == D("3")
assert divmod(7, D("4")) == (D("1"), D("3"))
assert 2 ** D("3") == D("8")

assert True + D("0.5") == D("1.5")
assert True - D("0.25") == D("0.75")
assert True * D("0.5") == D("0.5")
assert True / D("4") == D("0.25")
assert True // D("2") == D("0")
assert True % D("4") == D("1")
assert divmod(True, D("4")) == (D("0"), D("1"))
assert True ** D("3") == D("1")

B = 10 ** 20
assert B + D("0.5") == D("100000000000000000000.5")
assert B - D("0.25") == D("99999999999999999999.75")
assert B * D("0.5") == D("50000000000000000000.0")
assert B / D("4") == D("25000000000000000000")
assert B // D("3") == D("33333333333333333333")
assert B % D("7") == D("2")
assert divmod(B, D("4")) == (D("25000000000000000000"), D("0"))
assert B ** D("3") == D("1.000000000000000000000000000E+60")

# Forward dispatch is unchanged.
assert D("0.5") + 1 == D("1.5")
assert D("3") - D("1.5") == D("1.5")
assert D("3") % D("2") == D("1")
`)
}

// TestDecimalReflectedRejectsFloatFraction keeps float/Fraction Decimal
// interop a hard TypeError in both directions.
func TestDecimalReflectedRejectsFloatFraction(t *testing.T) {
	runDecimal(t, `
from decimal import Decimal
from fractions import Fraction
for bad in (2.0, Fraction(1, 2)):
    try:
        Decimal("1.5") + bad
        raise AssertionError("forward accepted %r" % (bad,))
    except TypeError:
        pass
    try:
        bad + Decimal("1.5")
        raise AssertionError("reflected accepted %r" % (bad,))
    except TypeError:
        pass
`)
}

// TestDecimalDivmodDispatch checks the generic divmod data-model dispatch:
// Decimal truncating divide-integer, native //+% fallback, and the
// __divmod__/__rdivmod__ protocol for user classes.
func TestDecimalDivmodDispatch(t *testing.T) {
	runDecimal(t, `
from decimal import Decimal
from datetime import timedelta
D = Decimal

assert divmod(D("7"), 4) == (D("1"), D("3"))
assert divmod(7, D("4")) == (D("1"), D("3"))
assert divmod(D("-7"), D("4")) == (D("-1"), D("-3"))
assert divmod(7, D("-4")) == (D("-1"), D("3"))
assert D("-7") // D(4) == D("-1")
assert D("-7") % D(4) == D("-3")

# Native types that only implement // and % still dispatch through them.
assert divmod(timedelta(hours=5), timedelta(hours=2)) == (2, timedelta(hours=1))

class Both:
    def __divmod__(self, other):
        return ("fwd", other)
    def __rdivmod__(self, other):
        return ("rev", other)
assert divmod(Both(), 1) == ("fwd", 1)
assert divmod(1, Both()) == ("rev", 1)

# A subclass that overloads __rdivmod__ takes reflected precedence.
class Base:
    def __divmod__(self, other):
        return "base-fwd"
class Sub(Base):
    def __rdivmod__(self, other):
        return "sub-rev"
assert divmod(Base(), Sub()) == "sub-rev"

# A subclass that merely inherits __rdivmod__ keeps forward precedence.
class Inherit(Both):
    pass
b = Both()
i = Inherit()
res = divmod(b, i)
assert res[0] == "fwd" and res[1] is i
	`)
}

// TestDecimalSubclass covers native-backed Decimal subclasses: construction
// (including super().__new__), repr/str/format/hash, arithmetic, attributes,
// and copy/reduce.
func TestDecimalSubclass(t *testing.T) {
	runDecimal(t, `
from decimal import Decimal, InvalidOperation
D = Decimal

class Money(Decimal):
    pass

m = Money("1.5")
assert type(m).__name__ == "Money"
assert isinstance(m, Decimal)
assert str(m) == "1.5"
assert repr(m) == "Decimal('1.5')"
assert format(m, ".2f") == "1.50"
assert format(m, ",.2f") == "1.50"
assert hash(m) == hash(D("1.5")) == hash(1.5)
assert m == D("1.5")
assert m + 1 == D("2.5")
assert 1 + m == D("2.5")
assert m - 1 == D("0.5")
assert m * 2 == D("3.0")
assert m // D("1") == D("1")
assert m % D("1") == D("0.5")
assert divmod(m, D("1")) == (D("1"), D("0.5"))
assert m.real is m
assert m.imag == D(0) and type(m.imag) is Decimal

# Subclasses keep a working attribute store.
m.x = 1
assert m.x == 1

# super().__new__(cls, value) constructs the native value.
class Sub(Decimal):
    def __new__(cls, value="0"):
        return super().__new__(cls, value)
s = Sub("2.5")
assert type(s) is Sub
assert s == D("2.5")
assert s + 1 == D("3.5")
assert Sub() == D("0")

import copy
assert copy.copy(m) is m
assert copy.deepcopy(m) is m
red = m.__reduce__()
assert red[0] is Money and red[1] == ("1.5",)

# Invalid input raises the Decimal conversion error rather than being dropped.
try:
    Money("not-a-number")
    raise AssertionError("invalid Decimal subclass value accepted")
except InvalidOperation:
    pass
`)
}
