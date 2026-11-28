package vm_test

import (
	"testing"
)

func TestArrayParityFixes(t *testing.T) {
	runSnippet(t, `
import array
# slice returns a new array.array with the same typecode (not a list)
a = array.array("i", range(10))
s = a[1:8:2]
assert type(s) is array.array, type(s)
assert s.typecode == "i", s.typecode
assert s.tolist() == [1, 3, 5, 7]
assert list(a[1:8:2]) == [1, 3, 5, 7], list(a[1:8:2])
assert list(a[::-1]) == list(range(9, -1, -1))
# negative steps preserve order and typecode
r = a[::-1]
assert type(r) is array.array
assert r.typecode == "i"
assert r.tolist() == list(range(9, -1, -1))
assert a[9:2:-2].tolist() == [9, 7, 5, 3]
# empty slices and out-of-bounds clamping yield empty same-type arrays
e = a[5:5]
assert type(e) is array.array and e.typecode == "i" and e.tolist() == []
o = a[-100:100]
assert type(o) is array.array and o.tolist() == list(range(10))
# copy isolation: mutating the slice must not affect the source
s2 = a[2:5]
s2[0] = 99
assert a.tolist() == list(range(10)), a.tolist()
assert s2.tolist() == [99, 3, 4]
# tobytes immutability: mutating the array must not mutate prior bytes
b = array.array("i", [1, 2, 3])
snap = b.tobytes()
b[0] = 99
assert snap == array.array("i", [1, 2, 3]).tobytes(), snap
assert b.tobytes() != snap
# bulk paths preserve values
c = array.array("i")
c.extend([4, 5, 6])
c.append(7)
assert c.tolist() == [4, 5, 6, 7]
c.fromlist([8])
assert c.tolist() == [4, 5, 6, 7, 8]
d = array.array("b", b"xy")
e = array.array("b")
e.extend(d.tobytes())
assert e.tolist() == [120, 121]
`)
}
