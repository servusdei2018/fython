//go:build cvm && cgo

package cvm

import (
	"testing"
)

func TestImportBasicStdlibAndCompileExec(t *testing.T) {
	v := NewVM()

	execPy(t, v, `
import sys
import time
import math
import itertools
import re
import heapq
import bisect

# Repeated import hits C-native sys.modules fast path (0 CGO crossings).
import math as m2
same_math = (math is m2)

sqrt_val = int(math.sqrt(144))
chain_val = list(itertools.chain([1, 2], [3, 4]))
re_hit = re.search(r"(\d+)", "abc123def").group(1)

h = [4, 1, 7]
heapq.heapify(h)
heapq.heappush(h, 0)
h_pop = heapq.heappop(h)

b_idx = bisect.bisect_left([10, 20, 30, 40], 25)

# Dynamic compile / exec / eval natively in CvmVM
ns = {}
code = compile("def make_sum(a, b):\n    return a + b\nval = make_sum(19, 23)\n", "<dyn>", "exec")
exec(code, ns)
dyn_val = ns["val"]
eval_val = eval("dyn_val * 2")
`)

	check := func(name string, want any) {
		t.Helper()
		h, ok := v.GetGlobal(name)
		if !ok {
			t.Fatalf("missing global %s", name)
		}
		got := h.ToGo()
		h.Release()
		if got != want {
			t.Fatalf("%s = %#v (%T), want %#v (%T)", name, got, got, want, want)
		}
	}

	check("same_math", true)
	check("sqrt_val", int64(12))
	check("re_hit", "123")
	check("h_pop", int64(0))
	check("b_idx", int64(2))
	check("dyn_val", int64(42))
	check("eval_val", int64(84))

	v.Close()
	if v.LiveObjects() != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", v.LiveObjects())
	}
}

func TestImportPurePythonStdlibModules(t *testing.T) {
	modules := []string{
		"json",
		"collections",
		"functools",
		"enum",
		"dataclasses",
		"typing",
		"pathlib",
	}
	for _, mod := range modules {
		t.Run(mod, func(t *testing.T) {
			v := NewVM()
			defer func() {
				v.Close()
				if v.LiveObjects() != 0 {
					t.Errorf("module %s: LiveObjects after Close = %d, want 0", mod, v.LiveObjects())
				}
			}()
			execPy(t, v, "import "+mod+"\n")
		})
	}
}

func TestSourceNormalizeFloatLiteralNoFractionExponentZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, `
ns = {}
code = compile("x = 1.e-5\ny = 2.E+3\n", "<norm>", "exec")
exec(code, ns)
norm_x = ns["x"]
norm_y = ns["y"]
`)
	check := func(name string, want float64) {
		t.Helper()
		h, ok := v.GetGlobal(name)
		if !ok {
			t.Fatalf("missing global %s", name)
		}
		got := h.ToGo()
		h.Release()
		if got != want {
			t.Fatalf("%s = %#v (%T), want %#v", name, got, got, want)
		}
	}
	check("norm_x", 1e-5)
	check("norm_y", 2000.0)
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}

func TestPEP695TypeAliasBuiltinZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, `
type A[T] = list[T]
type B[T: int] = list[T]
class Box[T]:
    pass
alias = A[int]
pep695_ok = (alias.__origin__ is A and alias.__args__ == (int,) and len(A.__type_params__) == 1 and len(B.__type_params__) == 1 and len(Box.__parameters__) == 1 and Box.__parameters__[0].__name__ == "T")
`)
	h, ok := v.GetGlobal("pep695_ok")
	if !ok {
		v.Close()
		t.Fatal("missing pep695_ok")
	}
	got := h.ToGo()
	h.Release()
	if got != true {
		v.Close()
		t.Fatalf("pep695_ok = %#v, want true", got)
	}
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
