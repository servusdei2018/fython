//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestCvmToGoDescriptorBridgeZeroLeak(t *testing.T) {
	v := NewVM()

	execPy(t, v, `
class Box:
    tag = "box"
    @classmethod
    def make(cls, x):
        return (cls.tag, x)
    @staticmethod
    def add(a, b):
        return a + b

cm = Box.__dict__["make"]
sm = Box.__dict__["add"]
`)

	cmH, ok := v.GetGlobal("cm")
	if !ok {
		t.Fatal("missing global cm")
	}
	cmVal := v.cvmValToGoVal(cmH.val, nil)
	cmH.Release()
	if cmVal.Kind() != val.KindClassMethod {
		t.Fatalf("cm bridged kind = %v, want KindClassMethod", cmVal.Kind())
	}
	if cmVal.AsClassMethod().Callable.IsNone() {
		t.Fatal("cm callable must not be None")
	}

	smH, ok := v.GetGlobal("sm")
	if !ok {
		t.Fatal("missing global sm")
	}
	smVal := v.cvmValToGoVal(smH.val, nil)
	smH.Release()
	if smVal.Kind() != val.KindStaticMethod {
		t.Fatalf("sm bridged kind = %v, want KindStaticMethod", smVal.Kind())
	}
	if smVal.AsStaticMethod().Callable.IsNone() {
		t.Fatal("sm callable must not be None")
	}

	// Slice repr includes start, stop, and step, including None values.
	execPy(t, v, `
s1 = repr(slice(None, None, None))
s2 = repr(slice(1, 2, None))
s3 = repr(slice(None, None, -1))
`)
	for _, tc := range []struct {
		name string
		want string
	}{
		{"s1", "slice(None, None, None)"},
		{"s2", "slice(1, 2, None)"},
		{"s3", "slice(None, None, -1)"},
	} {
		h, ok := v.GetGlobal(tc.name)
		if !ok {
			t.Fatalf("missing global %s", tc.name)
		}
		got := h.ToGo()
		h.Release()
		if got != tc.want {
			t.Fatalf("%s = %#v, want %q", tc.name, got, tc.want)
		}
	}

	execPy(t, v, `cm = None; sm = None`)
	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}
