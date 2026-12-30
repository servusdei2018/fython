//go:build cvm && cgo

package cvm

import (
	"runtime"
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
)

func TestCvmCtypesPrimitiveSizeofZeroLeak(t *testing.T) {
	wantWchar := "4"
	if runtime.GOOS == "windows" {
		wantWchar = "2"
	}
	src := strings.Replace(`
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
`, "EXPECTED_WCHAR", wantWchar, 1)
	if runtime.GOOS == "linux" {
		src += `
fn = ctypes.CDLL(None).gnu_get_libc_version
assert callable(fn)
fn.restype = ctypes.c_char_p
ver = fn()
assert isinstance(ver, bytes) and len(ver) > 0
`
	}
	code, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	v := NewVM()
	if h, err := v.Exec(code); err != nil {
		if h != nil {
			h.Release()
		}
		v.Close()
		t.Fatalf("Exec: %v", err)
	} else if h != nil {
		h.Release()
	}
	v.Close()
	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
}

func TestCvmSysGetsizeofSemanticsZeroLeak(t *testing.T) {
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
	v := NewVM()
	if h, err := v.Exec(code); err != nil {
		if h != nil {
			h.Release()
		}
		v.Close()
		t.Fatalf("Exec: %v", err)
	} else if h != nil {
		h.Release()
	}
	v.Close()
	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
}
