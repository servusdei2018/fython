package vm_test

import (
	"testing"
)

func TestCmathParity(t *testing.T) {
	runPySource(t, `
import cmath
import math

def expect_exc(label, exc_type, fn):
    try:
        r = fn()
    except exc_type:
        return
    except Exception as e:
        raise AssertionError(f"{label}: got {type(e).__name__}: {e}, want {exc_type.__name__}")
    raise AssertionError(f"{label}: returned {r!r}, want {exc_type.__name__}")

def check_sign(label, got, want):
    if got != want:
        raise AssertionError(f"{label}: got {got!r}, want {want!r}")
    if math.copysign(1.0, got) != math.copysign(1.0, want):
        raise AssertionError(f"{label}: sign mismatch got {got!r}, want {want!r}")

# Constants (7)
assert cmath.pi == math.pi
assert cmath.e == math.e
assert cmath.tau == math.tau
assert math.isinf(cmath.inf) and cmath.inf > 0
assert cmath.infj.real == 0.0 and math.isinf(cmath.infj.imag) and cmath.infj.imag > 0
assert math.isnan(cmath.nan)
assert cmath.nanj.real == 0.0 and math.isnan(cmath.nanj.imag)

# Core functions
assert cmath.phase(1 + 0j) == 0.0
assert cmath.polar(1 + 0j) == (1.0, 0.0)
assert cmath.rect(1.0, 0.0) == (1.0 + 0.0j)
assert cmath.isfinite(1 + 2j) and not cmath.isfinite(cmath.infj)
assert cmath.isinf(cmath.infj) and not cmath.isinf(cmath.nanj)
assert cmath.isnan(cmath.nanj) and not cmath.isnan(cmath.infj)
assert cmath.isclose(1 + 1e-10j, 1 + 0j)
assert cmath.isclose(math.inf, math.inf)
assert not cmath.isclose(math.inf, -math.inf)
assert not cmath.isclose(math.nan, math.nan)
assert cmath.isclose(complex(math.inf, 1), complex(math.inf, 1))
assert not cmath.isclose(complex(math.inf, 1), complex(math.inf, 2))
assert cmath.isclose(0.0, 1e-6, abs_tol=1e-5)

# Trig / hyperbolic / exp / log identities
assert cmath.isclose(cmath.exp(cmath.pi * 1j), -1 + 0j)
assert cmath.isclose(cmath.sin(0.5 + 0.25j)**2 + cmath.cos(0.5 + 0.25j)**2, 1 + 0j)
assert cmath.isclose(cmath.tan(0.3 + 0.4j), cmath.sin(0.3 + 0.4j) / cmath.cos(0.3 + 0.4j))
assert cmath.isclose(cmath.cosh(0.5 + 0.25j)**2 - cmath.sinh(0.5 + 0.25j)**2, 1 + 0j)
assert cmath.isclose(cmath.tanh(0.3 + 0.4j), cmath.sinh(0.3 + 0.4j) / cmath.cosh(0.3 + 0.4j))
assert cmath.isclose(cmath.cos(cmath.acos(0.3 + 0.4j)), 0.3 + 0.4j)
assert cmath.isclose(cmath.sin(cmath.asin(0.3 + 0.4j)), 0.3 + 0.4j)
assert cmath.isclose(cmath.tan(cmath.atan(0.3 + 0.4j)), 0.3 + 0.4j)
assert cmath.isclose(cmath.cosh(cmath.acosh(1.3 + 0.4j)), 1.3 + 0.4j)
assert cmath.isclose(cmath.sinh(cmath.asinh(0.3 + 0.4j)), 0.3 + 0.4j)
assert cmath.isclose(cmath.tanh(cmath.atanh(0.3 + 0.4j)), 0.3 + 0.4j)
assert cmath.isclose(cmath.log10(100 + 0j), 2 + 0j)
assert cmath.isclose(cmath.log(8, 2), 3 + 0j)

# Singularity / domain / overflow checks
expect_exc("log(0)", ValueError, lambda: cmath.log(0))
r_log02 = cmath.log(0, 2)
assert math.isinf(r_log02.real) and r_log02.real < 0 and math.isnan(r_log02.imag)
expect_exc("log(1, 1)", ValueError, lambda: cmath.log(1, 1))
expect_exc("log(2, 1)", ValueError, lambda: cmath.log(2, 1))
expect_exc("log(2, 0)", ValueError, lambda: cmath.log(2, 0))
expect_exc("log10(0)", ValueError, lambda: cmath.log10(0))
expect_exc("atanh(1)", ValueError, lambda: cmath.atanh(1))
expect_exc("atanh(-1)", ValueError, lambda: cmath.atanh(-1))
expect_exc("atan(1j)", ValueError, lambda: cmath.atan(1j))
expect_exc("atan(-1j)", ValueError, lambda: cmath.atan(-1j))
expect_exc("exp(1000)", OverflowError, lambda: cmath.exp(1000))
expect_exc("exp(1000+1j)", OverflowError, lambda: cmath.exp(1000 + 1j))
expect_exc("cosh(1000)", OverflowError, lambda: cmath.cosh(1000))
expect_exc("sinh(1000)", OverflowError, lambda: cmath.sinh(1000))

# rect & polar edge cases
assert cmath.rect(math.inf, 0) == complex(math.inf, 0.0)
assert cmath.rect(0, math.inf) == 0j
r_inf_nan = cmath.rect(math.inf, math.nan)
assert math.isinf(r_inf_nan.real) and math.isnan(r_inf_nan.imag)
expect_exc("rect(inf, inf)", ValueError, lambda: cmath.rect(math.inf, math.inf))
expect_exc("rect(1, inf)", ValueError, lambda: cmath.rect(1.0, math.inf))
assert cmath.rect(0, math.nan) == 0j
r_p, phi_p = cmath.polar(complex(math.inf, math.inf))
assert math.isinf(r_p) and cmath.isclose(phi_p, math.pi / 4)
r_p2, phi_p2 = cmath.polar(complex(-math.inf, math.inf))
assert math.isinf(r_p2) and cmath.isclose(phi_p2, 3 * math.pi / 4)
check_sign("polar(0-0j)[1]", cmath.polar(complex(0.0, -0.0))[1], -0.0)
check_sign("polar(-0.0-0.0j)[1]", cmath.polar(complex(-0.0, -0.0))[1], -math.pi)

# isclose errors
expect_exc("isclose neg rel_tol", ValueError, lambda: cmath.isclose(1, 1, rel_tol=-1e-9))
expect_exc("isclose neg abs_tol", ValueError, lambda: cmath.isclose(1, 1, abs_tol=-1.0))
expect_exc("isclose pos tol", TypeError, lambda: cmath.isclose(1, 1, 1e-9))

# Branch cuts (signed zeros)
check_sign("sqrt(-1-0j).imag", cmath.sqrt(complex(-1.0, -0.0)).imag, -1.0)
check_sign("sqrt(-1+0j).imag", cmath.sqrt(complex(-1.0, +0.0)).imag, 1.0)
check_sign("log(-1-0j).imag", cmath.log(complex(-1.0, -0.0)).imag, -math.pi)
check_sign("log(-1+0j).imag", cmath.log(complex(-1.0, +0.0)).imag, math.pi)
check_sign("acos(-1-0j).imag", cmath.acos(complex(-1.0, -0.0)).imag, 0.0)
check_sign("acos(-1+0j).imag", cmath.acos(complex(-1.0, +0.0)).imag, -0.0)
check_sign("asin(-1-0j).imag", cmath.asin(complex(-1.0, -0.0)).imag, -0.0)
check_sign("asin(-1+0j).imag", cmath.asin(complex(-1.0, +0.0)).imag, 0.0)
check_sign("atan(-1-0j).imag", cmath.atan(complex(-1.0, -0.0)).imag, -0.0)
check_sign("atan(-1+0j).imag", cmath.atan(complex(-1.0, +0.0)).imag, 0.0)
check_sign("acosh(-1-0j).imag", cmath.acosh(complex(-1.0, -0.0)).imag, -math.pi)
check_sign("acosh(-1+0j).imag", cmath.acosh(complex(-1.0, +0.0)).imag, math.pi)
check_sign("asinh(-1-0j).imag", cmath.asinh(complex(-1.0, -0.0)).imag, -0.0)
check_sign("asinh(-1+0j).imag", cmath.asinh(complex(-1.0, +0.0)).imag, 0.0)
check_sign("atanh(-0.0-0.0j).imag", cmath.atanh(complex(-0.0, -0.0)).imag, -0.0)
check_sign("phase(-0.0-0.0j)", cmath.phase(complex(-0.0, -0.0)), -math.pi)
check_sign("phase(0.0-0.0j)", cmath.phase(complex(0.0, -0.0)), -0.0)

# Coercion
class OnlyComplex:
    def __complex__(self):
        return 3 + 4j

class RetBadComplex:
    def __complex__(self):
        return 42

class OnlyFloat:
    def __float__(self):
        return 4.0

class OnlyIndex:
    def __index__(self):
        return 4

class NonNum:
    pass

assert cmath.sqrt(4) == (2 + 0j)
assert cmath.sqrt(True) == (1 + 0j)
assert cmath.sqrt(OnlyComplex()) == (2 + 1j)
assert cmath.sqrt(OnlyFloat()) == (2 + 0j)
assert cmath.sqrt(OnlyIndex()) == (2 + 0j)
expect_exc("RetBadComplex", TypeError, lambda: cmath.sqrt(RetBadComplex()))
expect_exc("NonNum", TypeError, lambda: cmath.sqrt(NonNum()))
expect_exc("str", TypeError, lambda: cmath.sqrt("1"))
`)
}
