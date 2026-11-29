package vm_test

import "testing"

func TestNumericDescriptors(t *testing.T) {
	code := `
import numbers
from decimal import Decimal
from fractions import Fraction

class MyInt(int):
    pass

for v, expected in [
    (0, 0),
    (5, 5),
    (-7, -7),
    (True, 1),
    (False, 0),
    (MyInt(42), 42),
    (10**30, 10**30),
    (-10**30, -10**30),
]:
    assert v.numerator == expected
    assert v.denominator == 1
    assert v.real == expected
    assert v.imag == 0
    assert v.conjugate() == expected
    assert type(v.numerator) is int or type(v.numerator).__name__ == "bigint"
    assert type(v.denominator) is int
    assert type(v.real) is int or type(v.real).__name__ == "bigint"
    assert type(v.imag) is int
    assert type(v.conjugate()) is int or type(v.conjugate()).__name__ == "bigint"

assert type(True.numerator) is int
assert type(False.numerator) is int
assert type(MyInt(7).numerator) is int
assert type(MyInt(7).real) is int
assert type(MyInt(7).conjugate()) is int
assert int.numerator.__get__(True) == 1
assert type(int.numerator.__get__(True)) is int

try:
    (1).numerator = 2
    raise AssertionError("expected AttributeError")
except AttributeError:
    pass

assert (1.5).real == 1.5
assert (1.5).imag == 0.0
assert (1.5).conjugate() == 1.5
assert (-0.0).real == 0.0
assert (-0.0).imag == 0.0

assert isinstance(1, numbers.Rational)
assert Decimal(1) == 1
assert Fraction(10**30, 3) == Fraction(10**30, 3)
assert hash(Decimal("1.5")) == hash(1.5)
`
	runSnippet(t, code)
}

func TestNumericHashParity(t *testing.T) {
	code := `
from decimal import Decimal
from fractions import Fraction

assert hash(0) == 0
assert hash(1) == 1
assert hash(-1) == -2
assert hash(-2) == -2
assert hash(True) == 1
assert hash(False) == 0
assert hash(2**61 - 1) == 0
assert hash(-(2**61 - 1)) == 0
assert hash(2**61) == 1
assert hash(-(2**61)) == -2
assert hash(2**63 - 1) == 3
assert hash(-(2**63)) == -4
assert hash(2**128) == 64
assert hash(-(2**128)) == -64

# Multi-word bigint boundaries
assert hash(0x3fffffffffffffff3fffffffffffffff) == 9
assert hash(0x3fffffffffffffff3fffffffffffffff3fffffffffffffff) == 73
assert hash(0xffffffffffffffffffffffffffffffff) == 63
assert hash(0xffffffffffffffffffffffffffffffffffffffffffffffff) == 511
assert hash(-0x3fffffffffffffff3fffffffffffffff3fffffffffffffff) == -73
assert hash(-0xffffffffffffffffffffffffffffffffffffffffffffffff) == -511

assert hash(0.0) == 0
assert hash(-0.0) == 0
assert hash(1.0) == 1
assert hash(-1.0) == -2
assert hash(-2.0) == -2
assert hash(1.5) == 1152921504606846977
assert hash(-1.5) == -1152921504606846977
assert hash(1.0 / 3.0) == 768614336404564608
assert hash(5e-324) == 16777216
assert hash(1.7976931348623157e+308) == 2234066890152476671
assert hash(float("inf")) == 314159
assert hash(float("-inf")) == -314159
assert hash(float("nan")) == 0

assert hash(1 + 0j) == 1
assert hash(-1 + 0j) == -2
assert hash(1j) == 1000003
assert hash(1 + 2j) == 2000007
assert hash(-1 - 1j) == -2000008
assert hash(1.5 + 2.5j) == 4611686018429387911
assert hash(complex(0.0, float("inf"))) == 314159942477

assert hash(1.5) == hash(Fraction(3, 2)) == hash(Decimal("1.5"))
assert len({Fraction(3, 2), Decimal("1.5"), 1.5}) == 1
assert len({1, 1.0, True, Decimal(1), Fraction(1, 1), 1 + 0j}) == 1
assert len({-1, -1.0, Decimal(-1), Fraction(-1, 1), -1 + 0j}) == 1

class MyInt(int):
    pass

class CustomNegOne:
    def __hash__(self):
        return -1

class CustomIntSubHash:
    def __hash__(self):
        return MyInt(5)

assert hash(CustomNegOne()) == -2
assert hash(CustomIntSubHash()) == 5
assert len({CustomIntSubHash(): "a"}) == 1
`
	runSnippet(t, code)
}

func TestEnumEqualityAndMatch(t *testing.T) {
	code := `
from enum import Enum, IntEnum, StrEnum, Flag, IntFlag

class Color(Enum):
    RED = 1
    GREEN = 2

class Num(Enum):
    ONE = 1
    TWO = 2

class IColor(IntEnum):
    RED = 1

class INum(IntEnum):
    ONE = 1

class SColor(StrEnum):
    RED = "red"

class SOther(StrEnum):
    RED = "red"

class PStr(Enum):
    RED = "red"

class F1(Flag):
    A = 1
    B = 2

class F2(Flag):
    X = 1
    Y = 2

class IF1(IntFlag):
    A = 1

class CustomEnum(Enum):
    A = 1
    def __eq__(self, other):
        if isinstance(other, int):
            return self.value == other
        return super().__eq__(other)

# Plain Enum vs plain Enum
assert (Color.RED == Color.RED) is True
assert (Color.RED == Num.ONE) is False
assert (Color.RED != Num.ONE) is True
assert (Color.RED == 1) is False
assert (1 == Color.RED) is False

# Plain Enum vs IntEnum
assert (Color.RED == IColor.RED) is False
assert (IColor.RED == Color.RED) is False
assert (Color.RED != IColor.RED) is True
assert (IColor.RED != Color.RED) is True

# IntEnum value equality
assert (IColor.RED == INum.ONE) is True
assert (IColor.RED == 1) is True
assert (1 == IColor.RED) is True
assert (IColor.RED == 1.0) is True
assert (IColor.RED == True) is True

# StrEnum vs StrEnum / str / plain Enum
assert (SColor.RED == SOther.RED) is True
assert (SColor.RED == "red") is True
assert (PStr.RED == SColor.RED) is False
assert (SColor.RED == PStr.RED) is False

# Flag vs Flag / IntFlag
assert (F1.A == F2.X) is False
assert (F1.A == 1) is False
assert (F1.A == IF1.A) is False
assert (IF1.A == F1.A) is False
assert (IF1.A == 1) is True
assert (IF1.A == IColor.RED) is True

# Custom __eq__ on Enum subclass
assert (CustomEnum.A == 1) is True
assert (1 == CustomEnum.A) is True
assert (CustomEnum.A == IColor.RED) is True
assert (IColor.RED == CustomEnum.A) is True

# Non-int Enum must not leak Slots[0] into int()/add/order
for bad_fn in (
    lambda: int(Color.RED),
    lambda: Color.RED + IColor.RED,
    lambda: Color.RED < IColor.RED,
):
    try:
        bad_fn()
        raise AssertionError("expected TypeError")
    except TypeError:
        pass

# match/case value patterns
def classify(v):
    match v:
        case Color.RED:
            return "color_red"
        case Num.ONE:
            return "num_one"
        case _:
            return "other"

assert classify(Color.RED) == "color_red"
assert classify(Num.ONE) == "num_one"
assert classify(IColor.RED) == "other"
assert classify(1) == "other"
`
	runSnippet(t, code)
}

func TestPercentFormattingNumerics(t *testing.T) {
	code := `
from decimal import Decimal
from fractions import Fraction

class OnlyIndex:
    def __index__(self):
        return 42

class OnlyInt:
    def __int__(self):
        return 43

class BothIndexInt:
    def __index__(self):
        return 10
    def __int__(self):
        return 20

class OnlyFloat:
    def __float__(self):
        return 3.25

class BadFloat:
    def __float__(self):
        raise ValueError("boom float")

class BadInt:
    def __int__(self):
        raise ValueError("boom int")

class NotNum:
    pass

# str % formatting
assert "%.2f" % Decimal("1.235") == "1.24"
assert "%d" % Decimal("3") == "3"
assert "%d" % Decimal("3.9") == "3"
assert "%.2f" % Fraction(1, 3) == "0.33"
assert "%d" % Fraction(7, 2) == "3"
assert "%d" % 3.9 == "3"
assert "%d" % OnlyIndex() == "42"
assert "%d" % OnlyInt() == "43"
assert "%d" % BothIndexInt() == "20"
assert "%x" % OnlyIndex() == "2a"
assert "%o" % OnlyIndex() == "52"
assert "%.2f" % OnlyFloat() == "3.25"
assert "%.2f" % OnlyIndex() == "42.00"

# bytes & bytearray % formatting (PEP 461)
assert b"%.2f" % Decimal("1.235") == b"1.24"
assert b"%d" % Decimal("3") == b"3"
assert b"%d" % Decimal("3.9") == b"3"
assert b"%.2f" % Fraction(1, 3) == b"0.33"
assert b"%d" % OnlyIndex() == b"42"
assert b"%d" % OnlyInt() == b"43"
assert b"%x" % OnlyIndex() == b"2a"
assert b"%.2f" % OnlyFloat() == b"3.25"
assert b"%.2f" % OnlyIndex() == b"42.00"
assert bytearray(b"%d") % Decimal("3") == bytearray(b"3")

# Catchable error propagation (zero panics)
for fmt, arg, exc_type in [
    ("%.2f", BadFloat(), ValueError),
    ("%d", BadInt(), ValueError),
    ("%.2f", NotNum(), TypeError),
    ("%d", NotNum(), TypeError),
    ("%.2f", OnlyInt(), TypeError),
    ("%x", OnlyInt(), TypeError),
    ("%x", Decimal("15"), TypeError),
    ("%x", 3.9, TypeError),
    ("%o", Decimal("15"), TypeError),
    ("%d", float("nan"), ValueError),
    ("%d", float("inf"), OverflowError),
    (b"%.2f", NotNum(), TypeError),
    (b"%d", NotNum(), TypeError),
    (b"%x", OnlyInt(), TypeError),
    (b"%x", Decimal("15"), TypeError),
]:
    try:
        _ = fmt % arg
        raise AssertionError("expected error for %r %% %r" % (fmt, type(arg).__name__))
    except exc_type:
        pass
`
	runSnippet(t, code)
}

func TestReflectedMulParity(t *testing.T) {
	code := `
from datetime import timedelta

assert 2 * [1] == [1, 1]
assert 2 * (1,) == (1, 1)
assert 2 * "ab" == "abab"
assert 2 * b"ab" == b"abab"
assert 2 * bytearray(b"a") == bytearray(b"aa")
assert [1] * 2 == [1, 1]
assert (1,) * 2 == (1, 1)
assert "ab" * 2 == "abab"

assert 2 * timedelta(1) == timedelta(days=2)
assert 2.0 * timedelta(1) == timedelta(days=2)
assert timedelta(1) * 2 == timedelta(days=2)
assert timedelta(1) * 2.0 == timedelta(days=2)
assert divmod(timedelta(hours=5), timedelta(hours=2)) == (2, timedelta(hours=1))

class MyVec:
    def __init__(self, v):
        self.v = v
    def __rmul__(self, other):
        return ("rmul", other, self.v)

assert 2 * MyVec(3) == ("rmul", 2, 3)

class MyInt(int):
    def __mul__(self, other):
        return ("mymul", int(self), other)
    __rmul__ = __mul__

assert 2 * MyInt(3) == ("mymul", 3, 2)
assert MyInt(2) * 3 == ("mymul", 2, 3)

class SubFirst(int):
    def __rmul__(self, other):
        return ("subfirst", other, int(self))

assert 2 * SubFirst(3) == ("subfirst", 2, 3)
`
	runSnippet(t, code)
}
