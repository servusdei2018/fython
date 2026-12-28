package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

func TestFloatLiteralNoFractionExponentZeroLeak(t *testing.T) {
	src := []byte("x = 1.e-5\ny = 2.E+3\ns = '1.e-5'\n")
	norm := vm.NormalizePythonSource(src)
	if string(norm) != "x = 1.0e-5\ny = 2.0E+3\ns = '1.e-5'\n" {
		t.Fatalf("normalized source = %q", norm)
	}
	co, err := compiler.CompileSource(norm)
	if err != nil {
		t.Fatalf("compile normalized source: %v", err)
	}
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()
	eng := vm.NewEngine()
	v := eng.AcquireVM()
	v.RunCode(co)
	exc := v.UnhandledException()
	if !exc.IsNone() && exc.HeaderPtr() != nil {
		msg := v.FormatException(exc)
		eng.ReleaseVM(v)
		t.Fatalf("python exception: %s", msg)
	}
	x, ok := v.GetGlobal("x")
	if !ok || !x.IsFloat64() || x.AsFloat64() != 1e-5 {
		eng.ReleaseVM(v)
		t.Fatalf("x = %v, %v; want 1e-5", x, ok)
	}
	y, ok := v.GetGlobal("y")
	if !ok || !y.IsFloat64() || y.AsFloat64() != 2000.0 {
		eng.ReleaseVM(v)
		t.Fatalf("y = %v, %v; want 2000.0", y, ok)
	}
	s, ok := v.GetGlobal("s")
	if !ok || !s.IsAnyString() || s.AsString() != "1.e-5" {
		eng.ReleaseVM(v)
		t.Fatalf("s = %v, %v; want literal string", s, ok)
	}
	eng.ReleaseVM(v)
	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
