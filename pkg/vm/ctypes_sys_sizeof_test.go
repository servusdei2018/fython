package vm_test

import (
	"runtime"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/vm"
)

func TestCtypesPrimitiveSizeof(t *testing.T) {
	src := `
import ctypes
assert ctypes.sizeof(ctypes.c_byte) == 1
assert ctypes.sizeof(ctypes.c_ubyte) == 1
assert ctypes.sizeof(ctypes.c_short) == 2
assert ctypes.sizeof(ctypes.c_ushort) == 2
assert ctypes.sizeof(ctypes.c_int) == 4
assert ctypes.sizeof(ctypes.c_uint) == 4
assert ctypes.sizeof(ctypes.c_longlong) == 8
assert ctypes.sizeof(ctypes.c_ulonglong) == 8
assert ctypes.sizeof(ctypes.c_float) == 4
assert ctypes.sizeof(ctypes.c_double) == 8
assert ctypes.sizeof(ctypes.c_bool) == 1
assert ctypes.sizeof(ctypes.c_char) == 1
assert ctypes.sizeof(ctypes.c_void_p) == 8
assert ctypes.sizeof(ctypes.c_wchar) == EXPECTED_WCHAR
`
	wantStr := "4"
	if runtime.GOOS == "windows" {
		wantStr = "2"
	}
	for i := 0; i < len(src); i++ {
		if i+len("EXPECTED_WCHAR") <= len(src) && src[i:i+len("EXPECTED_WCHAR")] == "EXPECTED_WCHAR" {
			src = src[:i] + wantStr + src[i+len("EXPECTED_WCHAR"):]
			break
		}
	}
	code, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	v := vm.NewVM()
	if _, err := v.RunCodeWithLimits(code, vm.RuntimeLimits{}); err != nil {
		t.Fatalf("exec: %v", err)
	}
}

func TestSysGetsizeofSemantics(t *testing.T) {
	src := `
import sys

class NoSizeof:
    def __getattribute__(self, name):
        if name == "__sizeof__":
            raise AttributeError(name)
        return super().__getattribute__(name)

class CustomSizeof:
    def __sizeof__(self):
        return 123

class BoolSizeof:
    def __sizeof__(self):
        return True

class IntSub(int):
    pass

class IntSubSizeof:
    def __sizeof__(self):
        return IntSub(50)

class BadSizeofType:
    def __sizeof__(self):
        return "not an int"

class NegSizeof:
    def __sizeof__(self):
        return -5

class RaisesTypeError:
    def __sizeof__(self):
        raise TypeError("boom")

assert sys.getsizeof(None) >= 0
assert sys.getsizeof(0) >= 0
assert sys.getsizeof(1 << 100) >= 0
assert sys.getsizeof(1.5) >= 0
assert sys.getsizeof(True) >= 0
assert sys.getsizeof("") >= 0
assert sys.getsizeof("hello") >= 0
assert sys.getsizeof(b"abc") >= 0
assert sys.getsizeof([]) >= 0
assert sys.getsizeof([1, 2, 3]) >= 0
assert sys.getsizeof(()) >= 0
assert sys.getsizeof({}) >= 0
assert sys.getsizeof(set()) >= 0
assert sys.getsizeof(object()) >= 0
assert sys.getsizeof(CustomSizeof()) >= 123
assert sys.getsizeof(BoolSizeof()) >= 1
assert sys.getsizeof(IntSubSizeof()) >= 50
assert sys.getsizeof(NoSizeof()) >= 0
assert sys.getsizeof(NoSizeof(), 7) >= 0 and sys.getsizeof(NoSizeof(), 7) != 7
assert sys.getsizeof(BadSizeofType(), 9) == 9
assert sys.getsizeof(RaisesTypeError(), 9) == 9

try:
    sys.getsizeof(BadSizeofType())
    raise AssertionError("expected TypeError for BadSizeofType")
except TypeError:
    pass

try:
    sys.getsizeof(RaisesTypeError())
    raise AssertionError("expected TypeError for RaisesTypeError")
except TypeError:
    pass

try:
    sys.getsizeof(NegSizeof())
    raise AssertionError("expected ValueError for NegSizeof")
except ValueError:
    pass

try:
    sys.getsizeof(NegSizeof(), 9)
    raise AssertionError("expected ValueError for NegSizeof with default")
except ValueError:
    pass
`
	code, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	v := vm.NewVM()
	if _, err := v.RunCodeWithLimits(code, vm.RuntimeLimits{}); err != nil {
		t.Fatalf("exec: %v", err)
	}
}
