package vm_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestDictLiteralFusedRangesPreserveOrder builds dict literals of every size in
// 6..32 (spanning the 16-slot / 32-slot fused bundles and the initTable growth
// path) and verifies exact length, values, and PEP 468 insertion order.
func TestDictLiteralFusedRangesPreserveOrder(t *testing.T) {
	var sb strings.Builder
	for n := 6; n <= 32; n++ {
		fmt.Fprintf(&sb, "d%d = {", n)
		for i := range n {
			if i > 0 {
				sb.WriteString(", ")
			}
			fmt.Fprintf(&sb, "%q: %d", fmt.Sprintf("k%02d", i), i*7)
		}
		sb.WriteString("}\n")
		fmt.Fprintf(&sb, "assert len(d%d) == %d\n", n, n)
		fmt.Fprintf(&sb, "assert list(d%d.keys()) == [", n)
		for i := range n {
			if i > 0 {
				sb.WriteString(", ")
			}
			fmt.Fprintf(&sb, "%q", fmt.Sprintf("k%02d", i))
		}
		sb.WriteString("]\n")
		for i := range n {
			fmt.Fprintf(&sb, "assert d%d[%q] == %d\n", n, fmt.Sprintf("k%02d", i), i*7)
		}
	}
	eng, v := runPySource(t, sb.String())
	defer eng.ReleaseVM(v)
}

// TestDictKwAndUnpackPresizeRanges exercises dict(k=v) keyword construction and
// multi-source **-unpack (opBuildMapUnpack) across the fused 6..20 sizes,
// checking values, ordering, overwrite precedence, and delete/reinsert order.
func TestDictKwAndUnpackPresizeRanges(t *testing.T) {
	eng, v := runPySource(t, `
kw20 = dict(k00=0, k01=1, k02=2, k03=3, k04=4, k05=5, k06=6, k07=7, k08=8, k09=9,
            k10=10, k11=11, k12=12, k13=13, k14=14, k15=15, k16=16, k17=17, k18=18, k19=19)
assert len(kw20) == 20
assert list(kw20.keys()) == ["k%02d" % i for i in range(20)]
assert kw20["k19"] == 19

src = {"k%02d" % i: i for i in range(12)}
assert dict(**src) == src
assert list(dict(**src).keys()) == list(src.keys())

a = {i: i for i in range(8)}
b = {i + 100: i for i in range(9)}
m = {**a, **b}
assert len(m) == 17
assert list(m.keys()) == list(range(8)) + list(range(100, 109))
assert m[100] == 0 and m[7] == 7

over = {"x": 1, "y": 2}
over2 = {"y": 20, "z": 30}
mo = {**over, **over2}
assert mo == {"x": 1, "y": 20, "z": 30}
assert list(mo.keys()) == ["x", "y", "z"]

e = {"a": 1, "b": 2, "c": 3, "d": 4, "e": 5, "f": 6, "g": 7}
del e["c"]
e["c"] = 33
assert list(e.keys()) == ["a", "b", "d", "e", "f", "g", "c"]

# A comprehension producing a fused 6..20 dict must agree with the literal.
comp = {("k%02d" % i): i for i in range(15)}
lit = {"k00": 0, "k01": 1, "k02": 2, "k03": 3, "k04": 4, "k05": 5, "k06": 6, "k07": 7,
       "k08": 8, "k09": 9, "k10": 10, "k11": 11, "k12": 12, "k13": 13, "k14": 14}
assert comp == lit
assert list(comp.keys()) == list(lit.keys())
`)
	defer eng.ReleaseVM(v)
}
