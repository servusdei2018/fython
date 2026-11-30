package vm_test

import "testing"

// TestCompareDenseRunsAcrossOps drives tuple/list rich comparison through the
// VM so the dense primitive-run path in compareSliceRich is exercised for
// all six operators over int, str, bool/int, nested-tuple, length-mismatch,
// BigInt, and custom __eq__/__lt__ payloads.
func TestCompareDenseRunsAcrossOps(t *testing.T) {
	eng, v := runPySource(t, `
class C:
    def __init__(self, v): self.v = v
    def __eq__(self, o): return isinstance(o, C) and self.v == o.v
    def __ne__(self, o): return not (self == o)
    def __lt__(self, o): return isinstance(o, C) and self.v < o.v
    def __le__(self, o): return isinstance(o, C) and self.v <= o.v
    def __gt__(self, o): return isinstance(o, C) and self.v > o.v
    def __ge__(self, o): return isinstance(o, C) and self.v >= o.v

def all6(a, b, eq, lt):
    assert (a == b) == eq, ("==", a, b)
    assert (a != b) == (not eq), ("!=", a, b)
    assert (a < b) == lt, ("<", a, b)
    assert (a <= b) == (lt or eq), ("<=", a, b)
    assert (a > b) == ((not lt) and (not eq)), (">", a, b)
    assert (a >= b) == (not lt), (">=", a, b)

all6((1, 2, 3), (1, 2, 3), True, False)
all6((1, 2, 3), (1, 2, 4), False, True)
all6([1, 2, 3], [1, 2, 4], False, True)
all6((), (), True, False)

all6(("a", "b"), ("a", "b"), True, False)
all6(("a", "b"), ("a", "c"), False, True)
all6(["apple", "banana"], ["apple", "banana"], True, False)

all6((True, 1), (1, True), True, False)
all6((False,), (0,), True, False)
assert (False,) < (1,)

all6((1, "x", (2, 3)), (1, "x", (2, 3)), True, False)
all6((1, "x", (2, 3)), (1, "x", (2, 4)), False, True)
all6((1, "x", (2, 3)), (1, "y", (1, 1)), False, True)

all6((1, 2), (1, 2, 3), False, True)
all6((1, 2, 3), (1, 2), False, False)

all6((C(1),), (C(1),), True, False)
all6((C(1),), (C(2),), False, True)

B = 2 ** 200
all6((B, 1), (B, 1), True, False)
all6((1,), (B,), False, True)

# Documented divergence: fython stores floats inline, so a same-object NaN
# cannot be distinguished from a distinct one; (nan,) == (nan,) is False here
# whereas CPython returns True for the identical object. NaN never orders.
nan = float("nan")
assert (nan,) != (nan,)
assert not ((nan,) < (nan,))
assert not ((nan,) <= (nan,))
assert not ((nan,) > (nan,))
assert not ((nan,) >= (nan,))
`)
	defer eng.ReleaseVM(v)
}
