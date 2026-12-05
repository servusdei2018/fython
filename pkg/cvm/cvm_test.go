//go:build cvm && cgo

package cvm_test

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/cvm"
)

func runCPython(t *testing.T, src string) string {
	t.Helper()
	pyBin, err := filepath.Abs(filepath.Join("..", "..", "benchmarks", ".venv", "bin", "python"))
	if err != nil {
		t.Fatalf("resolve python path: %v", err)
	}
	cmd := exec.Command(pyBin, "-c", src)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("CPython failed: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func formatPyVal(x any) string {
	switch v := x.(type) {
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	case int64:
		return fmt.Sprintf("%d", v)
	case float64:
		return fmt.Sprintf("%g", v)
	case string:
		return v
	case []any:
		parts := make([]string, len(v))
		for i, e := range v {
			parts[i] = formatPyVal(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return fmt.Sprintf("%v", v)
	}
}

func runCVMWithPrint(t *testing.T, src string) (string, *cvm.VM) {
	t.Helper()
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	v := cvm.NewVM()
	var buf bytes.Buffer
	v.RegisterBuiltin("print", func(_ *cvm.VM, args []any) (any, error) {
		parts := make([]string, len(args))
		for i, a := range args {
			parts[i] = formatPyVal(a)
		}
		buf.WriteString(strings.Join(parts, " "))
		buf.WriteByte('\n')
		return nil, nil
	})

	h, err := v.Exec(co)
	if err != nil {
		v.Close()
		t.Fatalf("cvm.Exec failed: %v", err)
	}
	h.Release()
	return strings.TrimSpace(buf.String()), v
}

func TestCPythonParityArithmeticAndSMIOverflow(t *testing.T) {
	src := `
a = 1 << 59
b = a + a
c = (1 << 60) + 1
d = -(1 << 60) - 1
e = (7 * 6 - 10) + (-5 * 3)
print(a, b, c, d, e, c > a, d < 0, b == (1 << 60))
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityStrings(t *testing.T) {
	src := `
s0 = ""
s1 = "abc"
s2 = "fython"
s3 = "longer_heap_string"
s4 = s1 + s2
s5 = s2 + "_" + s3
print(s0 == "", s1 == "abc", s2 == "fython", s4, s5, s4 == "abcfython", not s0, not s1)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityContainers(t *testing.T) {
	src := `
t = (10, 20, 30)
xs = [1, 2, 3]
xs[1] = 99
d = {"k1": 100, "long_key_name": 200}
d["k2"] = xs[1] + t[-1]
print(t[0], t[-1], xs[0], xs[1], xs[-1], d["k1"], d["long_key_name"], d["k2"])
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityRecursion(t *testing.T) {
	src := `
def fib(n):
    if n < 2:
        return n
    return fib(n - 1) + fib(n - 2)

def fact(n):
    if n <= 1:
        return 1
    return n * fact(n - 1)

print(fib(15), fact(12))
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestGoProxyBuiltinAndExceptionPropagation(t *testing.T) {
	v := cvm.NewVM()
	defer v.Close()

	v.RegisterBuiltin("add_scaled", func(_ *cvm.VM, args []any) (any, error) {
		if len(args) != 2 {
			return nil, errors.New("TypeError: expected 2 args")
		}
		a, ok1 := args[0].(int64)
		b, ok2 := args[1].(int64)
		if !ok1 || !ok2 {
			return nil, errors.New("TypeError: expected ints")
		}
		return a*10 + b, nil
	})
	v.RegisterBuiltin("boom", func(_ *cvm.VM, _ []any) (any, error) {
		return nil, errors.New("ValueError: boom from go")
	})

	co, err := compiler.CompileString(`res = add_scaled(4, 2)`)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	h, err := v.Exec(co)
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
	h.Release()

	resH, ok := v.GetGlobal("res")
	if !ok {
		t.Fatalf("expected global res")
	}
	if got := resH.ToGo(); got != int64(42) {
		t.Fatalf("res = %v, want 42", got)
	}
	resH.Release()

	coErr, err := compiler.CompileString(`x = boom()`)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	if _, err := v.Exec(coErr); err == nil || !strings.Contains(err.Error(), "ValueError: boom from go") {
		t.Fatalf("expected ValueError from Go callback, got: %v", err)
	}
}

func TestCycleCollectionAndHandleCleanup(t *testing.T) {
	v := cvm.NewVM()

	// Create self-referential list & dict cycles inside Python, then clear globals.
	src := `
def make_cycles():
    a = [0]
    a[0] = a
    d = {"self": 0}
    d["self"] = d
    return 1

out = make_cycles()
`
	co, err := compiler.CompileString(src)
	if err != nil {
		v.Close()
		t.Fatalf("compile failed: %v", err)
	}
	h, err := v.Exec(co)
	if err != nil {
		v.Close()
		t.Fatalf("Exec failed: %v", err)
	}
	h.Release()

	// Exercise runtime.AddCleanup fallback on an unreleased Handle.
	func() {
		unreleased, ok := v.GetGlobal("out")
		if !ok || unreleased.ToGo() != int64(1) {
			t.Fatalf("expected out == 1")
		}
		_ = unreleased
	}()
	runtime.GC()
	runtime.GC()

	collected := v.GCCollect()
	if collected < 2 {
		v.Close()
		t.Fatalf("expected >= 2 cyclic objects collected, got %d", collected)
	}

	v.Close()
	if live := v.LiveGoHandles(); live != 0 {
		t.Fatalf("expected 0 live Go handles after Close, got %d", live)
	}
}
