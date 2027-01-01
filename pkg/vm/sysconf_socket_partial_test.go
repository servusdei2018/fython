package vm_test

import (
	"runtime"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/vm"
)

func TestSysconfAndPartialDoc(t *testing.T) {
	code := `
import os
import posix
import socket
import functools

assert hasattr(os, "sysconf")
assert hasattr(os, "sysconf_names")
assert hasattr(posix, "sysconf")
assert hasattr(posix, "sysconf_names")

clk = os.sysconf("SC_CLK_TCK")
assert isinstance(clk, int) and clk > 0
ps = os.sysconf("SC_PAGESIZE")
assert isinstance(ps, int) and ps > 0
assert os.sysconf("SC_PAGE_SIZE") == ps
onln = os.sysconf("SC_NPROCESSORS_ONLN")
assert isinstance(onln, int) and onln >= 1
omax = os.sysconf("SC_OPEN_MAX")
assert isinstance(omax, int) and omax > 0

for k in ("SC_CLK_TCK", "SC_PAGESIZE", "SC_PAGE_SIZE", "SC_NPROCESSORS_ONLN", "SC_OPEN_MAX"):
    assert k in os.sysconf_names
    assert os.sysconf(os.sysconf_names[k]) == os.sysconf(k)
    assert posix.sysconf(posix.sysconf_names[k]) == posix.sysconf(k)

try:
    os.sysconf("SC_NO_SUCH_NAME_XYZ")
    assert False, "expected ValueError"
except ValueError:
    pass

try:
    os.sysconf(-99999)
    assert False, "expected OSError"
except OSError:
    pass

try:
    os.sysconf(1.5)
    assert False, "expected TypeError"
except TypeError:
    pass

def add(a, b):
    return a + b

p = functools.partial(add, 2)
assert p(3) == 5
assert p.func is add
assert p.args == (2,)
assert p.keywords == {}
p.__doc__ = "custom partial doc"
assert p.__doc__ == "custom partial doc"
assert p.__dict__["__doc__"] == "custom partial doc"

try:
    p.func = int
    assert False, "expected AttributeError"
except AttributeError:
    pass
`
	if runtime.GOOS == "linux" {
		code += `
assert hasattr(socket, "AF_PACKET")
assert isinstance(socket.AF_PACKET, int) and socket.AF_PACKET > 0
`
	}

	co, err := compiler.CompileString(code)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	eng := vm.NewEngine()
	eng.SetCompileHook(compiler.CompileSource)
	v := eng.AcquireVM()
	defer eng.ReleaseVM(v)
	v.RunCode(co)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		t.Fatalf("unhandled exception: %s", v.FormatException(exc))
	}
}
