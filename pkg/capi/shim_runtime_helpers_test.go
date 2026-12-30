package capi

import (
	"errors"
	"math"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

const (
	testDTSFSign     int32 = 0x01
	testDTSFAddDot0  int32 = 0x02
	testDTSFAlt      int32 = 0x04
	testDTSFNoNeg0   int32 = 0x08
	testDTSTFinite   int32 = 0
	testDTSTInfinite int32 = 1
	testDTSTNaN      int32 = 2
)

func cStringFromPtr(p unsafe.Pointer) string {
	if p == nil {
		return ""
	}
	var b []byte
	for i := 0; ; i++ {
		c := *(*byte)(unsafe.Add(p, i))
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}

func TestShimUnicodeErrorAndInPlaceLshiftZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	addr, err := dynload.Sym(handle, "PyExc_UnicodeError")
	if err != nil || addr == 0 {
		t.Fatalf("PyExc_UnicodeError symbol lookup failed: addr=%x err=%v", addr, err)
	}
	symPtr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
	gotExc := *(*unsafe.Pointer)(symPtr)
	wantExc := val.ArenaShadowType(val.UnicodeErrorType)
	if gotExc == nil || gotExc != wantExc {
		t.Fatalf("PyExc_UnicodeError = %p, want %p", gotExc, wantExc)
	}

	importFuncMu.RLock()
	oldImport := importFunc
	importFuncMu.RUnlock()
	defer func() {
		importFuncMu.Lock()
		importFunc = oldImport
		importFuncMu.Unlock()
	}()

	var calls []string
	opMod := val.NewModuleVal("operator", "")
	opMod.AsModule().Dict.Set(val.InternString("ilshift"), val.NewBuiltinFuncVal("operator.ilshift", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		calls = append(calls, "ilshift")
		if len(args) != 2 {
			return val.Int64Val(-1)
		}
		return val.Int64Val(args[0].AsInt64() << args[1].AsInt64())
	}))
	SetImportFunc(func(_ *val.ExecContext, name string) (val.Value, error) {
		if name == "operator" {
			return opMod, nil
		}
		return val.NoneVal(), errors.New("no module named " + name)
	})

	var ilshift func(a, b unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyNumber_InPlaceLshift", &ilshift)

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	a := PyLong_FromLong(3)
	b := PyLong_FromLong(4)
	res := ilshift(a, b)
	if res == nil {
		_Py_DecRef(a)
		_Py_DecRef(b)
		t.Fatalf("PyNumber_InPlaceLshift returned nil: %v", ErrOccurred())
	}
	if got := PyLong_AsLong(res); got != 48 {
		_Py_DecRef(res)
		_Py_DecRef(a)
		_Py_DecRef(b)
		t.Fatalf("PyNumber_InPlaceLshift(3, 4) = %d, want 48", got)
	}
	if len(calls) != 1 || calls[0] != "ilshift" {
		t.Fatalf("operator calls = %v, want [ilshift]", calls)
	}
	_Py_DecRef(res)
	_Py_DecRef(a)
	_Py_DecRef(b)
	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestShimDoubleToStringContract(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	var doubleToStr func(v float64, fmtCode byte, prec int32, flags int32, typ *int32) unsafe.Pointer
	var memFree func(p unsafe.Pointer)
	foundationBind(t, handle, "PyOS_double_to_string", &doubleToStr)
	foundationBind(t, handle, "PyMem_Free", &memFree)

	cases := []struct {
		name     string
		v        float64
		fmtCode  byte
		prec     int32
		flags    int32
		want     string
		wantType int32
	}{
		{"normal_f", 3.25, 'f', 2, 0, "3.25", testDTSTFinite},
		{"sign_pos", 42.0, 'g', 6, testDTSFSign, "+42", testDTSTFinite},
		{"add_dot_0", 5.0, 'g', 6, testDTSFAddDot0, "5.0", testDTSTFinite},
		{"neg_zero_keep", math.Copysign(0, -1), 'g', 6, testDTSFAddDot0, "-0.0", testDTSTFinite},
		{"neg_zero_strip", math.Copysign(0, -1), 'g', 6, testDTSFNoNeg0 | testDTSFAddDot0, "0.0", testDTSTFinite},
		{"neg_zero_sign", math.Copysign(0, -1), 'f', 1, testDTSFNoNeg0 | testDTSFSign, "+0.0", testDTSTFinite},
		{"nan_lower", math.NaN(), 'g', 6, 0, "nan", testDTSTNaN},
		{"nan_upper", math.NaN(), 'G', 6, 0, "NAN", testDTSTNaN},
		{"pos_inf", math.Inf(1), 'g', 6, testDTSFSign, "+inf", testDTSTInfinite},
		{"neg_inf_upper", math.Inf(-1), 'F', 6, 0, "-INF", testDTSTInfinite},
		{"repr_int", 7.0, 'r', -1, testDTSFAddDot0, "7.0", testDTSTFinite},
	}

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()
	for _, tc := range cases {
		var dt int32 = -1
		p := doubleToStr(tc.v, tc.fmtCode, tc.prec, tc.flags, &dt)
		if p == nil {
			t.Fatalf("%s: PyOS_double_to_string returned NULL", tc.name)
		}
		got := cStringFromPtr(p)
		memFree(p)
		if got != tc.want || dt != tc.wantType {
			t.Fatalf("%s: got (%q, type=%d), want (%q, type=%d)", tc.name, got, dt, tc.want, tc.wantType)
		}
	}
	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestShimObjectReallocContract(t *testing.T) {
	handle := foundationOpenShim(t)

	var objRealloc func(p unsafe.Pointer, size uintptr) unsafe.Pointer
	var objFree func(p unsafe.Pointer)
	foundationBind(t, handle, "PyObject_Realloc", &objRealloc)
	foundationBind(t, handle, "PyObject_Free", &objFree)

	p := objRealloc(nil, 16)
	if p == nil {
		t.Fatalf("PyObject_Realloc(NULL, 16) returned NULL")
	}
	*(*uint64)(p) = 0x123456789abcdef0

	p = objRealloc(p, 64)
	if p == nil {
		t.Fatalf("PyObject_Realloc grow returned NULL")
	}
	if got := *(*uint64)(p); got != 0x123456789abcdef0 {
		objFree(p)
		t.Fatalf("PyObject_Realloc grow corrupted payload: got %x", got)
	}

	p = objRealloc(p, 8)
	if p == nil {
		t.Fatalf("PyObject_Realloc shrink returned NULL")
	}
	if got := *(*uint64)(p); got != 0x123456789abcdef0 {
		objFree(p)
		t.Fatalf("PyObject_Realloc shrink corrupted payload: got %x", got)
	}

	z := objRealloc(p, 0)
	if z == nil {
		t.Fatalf("PyObject_Realloc(ptr, 0) returned NULL, want non-NULL")
	}
	objFree(z)
}

func TestShimStateModuleRegistryZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	var addMod func(m, def unsafe.Pointer) int32
	var findMod func(def unsafe.Pointer) unsafe.Pointer
	var remMod func(def unsafe.Pointer) int32
	foundationBind(t, handle, "PyState_AddModule", &addMod)
	foundationBind(t, handle, "PyState_FindModule", &findMod)
	foundationBind(t, handle, "PyState_RemoveModule", &remMod)

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	var dummyDef [16]uintptr
	defPtr := unsafe.Pointer(&dummyDef[0])
	if got := findMod(defPtr); got != nil {
		t.Fatalf("PyState_FindModule(unregistered) = %p, want nil", got)
	}

	mod := val.ArenaToStub(val.NewModuleVal("state_test_mod", ""))
	defer func() {
		_ = remMod(defPtr)
		_Py_DecRef(mod)
	}()

	if rc := addMod(mod, defPtr); rc != 0 {
		t.Fatalf("PyState_AddModule failed: %d", rc)
	}
	if got := findMod(defPtr); got != mod {
		t.Fatalf("PyState_FindModule(registered) = %p, want %p", got, mod)
	}
	if rc := remMod(defPtr); rc != 0 {
		t.Fatalf("PyState_RemoveModule failed: %d", rc)
	}
	if got := findMod(defPtr); got != nil {
		t.Fatalf("PyState_FindModule(after remove) = %p, want nil", got)
	}
	_ = remMod(defPtr)
	_Py_DecRef(mod)
	// Prevent double-decref in defer.
	mod = nil
	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestShimUnicodeLocaleRoundTripZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	var decodeLocale func(s, errs unsafe.Pointer) unsafe.Pointer
	var encodeLocale func(u, errs unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyUnicode_DecodeLocale", &decodeLocale)
	foundationBind(t, handle, "PyUnicode_EncodeLocale", &encodeLocale)

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	inBytes := []byte("hello café\x00")
	errs := []byte("strict\x00")
	u := decodeLocale(unsafe.Pointer(&inBytes[0]), unsafe.Pointer(&errs[0]))
	if u == nil {
		t.Fatalf("PyUnicode_DecodeLocale returned nil: %v", ErrOccurred())
	}
	b := encodeLocale(u, unsafe.Pointer(&errs[0]))
	if b == nil {
		_Py_DecRef(u)
		t.Fatalf("PyUnicode_EncodeLocale returned nil: %v", ErrOccurred())
	}
	size := PyBytes_Size(b)
	ptr := PyBytes_AsString(b)
	got := string(unsafe.Slice((*byte)(ptr), size))
	want := "hello café"
	_Py_DecRef(b)
	_Py_DecRef(u)
	if got != want {
		t.Fatalf("locale round-trip = %q, want %q", got, want)
	}
	foundationCheckCounts(t, arena, h0, c0, r0)
}
