package vm_test

import "testing"

// TestEphemeralTupleSliceAliasing guards that ephemeral tuple-slice reuse never
// aliases values that outlive the producing site: distinct slices must be
// distinct objects, slices stored/returned/yielded must keep their identity and
// contents, and the LHS of a tuple comparison must not be recycled while a
// custom RHS holds it.
func TestEphemeralTupleSliceAliasing(t *testing.T) {
	runPySource(t, `
# 1. Distinct slices of the same tuple are distinct objects with correct values.
x = (10, 20, 30, 40)
t = x[1:]
u = x[2:]
assert t == (20, 30, 40) and u == (30, 40)
assert t is not u
assert x[1:] is not x[1:]

# 2. Slices stored into containers keep identity and content.
box = []
for i in range(60):
    src = (i, i + 1, i + 2)
    box.append(src[1:])
for i in range(60):
    assert box[i] == (i + 1, i + 2), (i, box[i])
assert box[0] is not box[1]

d = {}
for i in range(60):
    d[i] = (i, i * 2, i * 3)[1:]
for i in range(60):
    assert d[i] == (i * 2, i * 3), (i, d[i])

# 3. Returned slices outlive the producing frame across many calls.
def head(t):
    return t[1:]

kept = [head((i, i + 1, i + 2)) for i in range(120)]
for i in range(120):
    assert kept[i] == (i + 1, i + 2), (i, kept[i])
# interleave calls with different arities
for i in range(120):
    _ = head((0, 1))
assert kept[0] == (1, 2) and kept[119] == (120, 121)

# 4. Nested comprehension slices remain correct.
grid = [(a, b, a + b) for a in range(8) for b in range(8)]
tails = [row[1:] for row in grid]
for idx, row in enumerate(grid):
    assert tails[idx] == (row[1], row[2]), (idx, tails[idx])

# 5. Slices across generator suspension are not recycled.
def gen():
    for i in range(40):
        yield (i, i + 1, i + 2)[1:]

got = list(gen())
for i in range(40):
    assert got[i] == (i + 1, i + 2), (i, got[i])

# 6. LHS of a tuple comparison where the RHS is a slice or global-built tuple.
def lhs_vs_slice(a, b):
    return a[1:] < b[1:]

assert lhs_vs_slice((1, 2, 3), (1, 3, 4)) is True
captured = []

class Cap:
    def __init__(self, tag):
        self.tag = tag
    def __lt__(self, other):
        captured.append(other)
        return True

c = Cap("c")
for i in range(25):
    _ = (c, i) < ((i, i + 1), i + 2)
assert len(captured) == 25
for i in range(25):
    assert captured[i] == (i, i + 1), (i, captured[i])

# 7. Many retained slices keep independent contents.
allv = []
for i in range(200):
    v = (i, i + 1)[1:]
    allv.append(v)
for i in range(200):
    assert allv[i] == (i + 1,), (i, allv[i])
`)
}
