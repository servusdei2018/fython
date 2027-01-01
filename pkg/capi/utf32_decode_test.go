package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestUTF32DecodeShim(t *testing.T) {
	handle := foundationOpenShim(t)
	var decodeUTF32 func(s *byte, size int64, errors *byte, byteorder *int32) unsafe.Pointer
	foundationBind(t, handle, "PyUnicode_DecodeUTF32", &decodeUTF32)

	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()
	ClearError()
	foundationWarmup()

	arena := val.GetDefaultArena()
	// Warm up exception types so error checks do not skew live counts.
	_ = val.ArenaShadowType(val.UnicodeDecodeErrorType)
	_ = val.ArenaShadowType(val.ValueErrorType)
	_ = val.ArenaShadowType(val.SystemErrorType)
	_ = val.ArenaShadowType(val.LookupErrorType)

	h0, c0, r0 := arena.LiveCounts()
	defer foundationCheckCounts(t, arena, h0, c0, r0)

	cstr := func(s string) *byte {
		b := append([]byte(s), 0)
		return &b[0]
	}
	call := func(data []byte, errors string, bo *int32) (string, string, bool) {
		var sp *byte
		if data != nil {
			if len(data) == 0 {
				var z byte
				sp = &z
			} else {
				sp = &data[0]
			}
		}
		var ep *byte
		if errors != "" {
			ep = cstr(errors)
		}
		p := decodeUTF32(sp, int64(len(data)), ep, bo)
		if p == nil {
			if !ctx.HasException() {
				return "", "", false
			}
			excType := ctx.ActiveException.Type().Name
			ctx.ClearException()
			return "", excType, false
		}
		v := val.ArenaFromStub(p)
		s := v.AsString()
		_Py_DecRef(p)
		return s, "", true
	}

	// LE BOM + "Aé\U0001F600"
	leBOM := []byte{
		0xFF, 0xFE, 0x00, 0x00,
		0x41, 0x00, 0x00, 0x00,
		0xE9, 0x00, 0x00, 0x00,
		0x00, 0xF6, 0x01, 0x00,
	}
	bo := int32(0)
	got, exc, ok := call(leBOM, "strict", &bo)
	if !ok || exc != "" || got != "Aé\U0001F600" || bo != -1 {
		t.Fatalf("LE BOM: got=(%q,%q,%v,bo=%d), want=(\"Aé😀\",\"\",true,-1)", got, exc, ok, bo)
	}

	// BE BOM + "Aé\U0001F600"
	beBOM := []byte{
		0x00, 0x00, 0xFE, 0xFF,
		0x00, 0x00, 0x00, 0x41,
		0x00, 0x00, 0x00, 0xE9,
		0x00, 0x01, 0xF6, 0x00,
	}
	bo = 0
	got, exc, ok = call(beBOM, "strict", &bo)
	if !ok || exc != "" || got != "Aé\U0001F600" || bo != 1 {
		t.Fatalf("BE BOM: got=(%q,%q,%v,bo=%d), want=(\"Aé😀\",\"\",true,1)", got, exc, ok, bo)
	}

	// NULL byteorder uses BOM detection.
	got, exc, ok = call(beBOM, "strict", nil)
	if !ok || exc != "" || got != "Aé\U0001F600" {
		t.Fatalf("NULL bo BE BOM: got=(%q,%q,%v)", got, exc, ok)
	}

	// Explicit LE and BE without BOM.
	leNoBOM := []byte{0x48, 0x00, 0x00, 0x00, 0x69, 0x00, 0x00, 0x00}
	bo = -1
	if got, exc, ok = call(leNoBOM, "strict", &bo); !ok || got != "Hi" || bo != -1 {
		t.Fatalf("explicit LE: got=(%q,%q,%v,bo=%d)", got, exc, ok, bo)
	}
	beNoBOM := []byte{0x00, 0x00, 0x00, 0x48, 0x00, 0x00, 0x00, 0x69}
	bo = 1
	if got, exc, ok = call(beNoBOM, "strict", &bo); !ok || got != "Hi" || bo != 1 {
		t.Fatalf("explicit BE: got=(%q,%q,%v,bo=%d)", got, exc, ok, bo)
	}

	// Empty input.
	bo = 0
	if got, exc, ok = call([]byte{}, "strict", &bo); !ok || got != "" {
		t.Fatalf("empty input: got=(%q,%q,%v)", got, exc, ok)
	}

	// Negative size -> ValueError.
	var dummy byte
	if p := decodeUTF32(&dummy, -1, nil, nil); p != nil || !ctx.HasException() || ctx.ActiveException.Type().Name != "ValueError" {
		if ctx.HasException() {
			t.Fatalf("negative size: got exc=%s, want ValueError", ctx.ActiveException.Type().Name)
		}
		t.Fatalf("negative size: expected ValueError, got p=%v", p)
	}
	ctx.ClearException()

	// NULL buffer -> SystemError.
	if p := decodeUTF32(nil, 4, nil, nil); p != nil || !ctx.HasException() || ctx.ActiveException.Type().Name != "SystemError" {
		if ctx.HasException() {
			t.Fatalf("NULL buf: got exc=%s, want SystemError", ctx.ActiveException.Type().Name)
		}
		t.Fatalf("NULL buf: expected SystemError, got p=%v", p)
	}
	ctx.ClearException()

	// Unknown error handler -> LookupError.
	if got, exc, ok = call(leNoBOM, "bogus", nil); ok || exc != "LookupError" {
		t.Fatalf("unknown errors: got=(%q,%q,%v), want LookupError", got, exc, ok)
	}

	// Truncated trailing bytes: strict / replace / ignore.
	trunc := []byte{0x41, 0x00, 0x00, 0x00, 0x42, 0x00}
	bo = -1
	if got, exc, ok = call(trunc, "strict", &bo); ok || exc != "UnicodeDecodeError" {
		t.Fatalf("trunc strict: got=(%q,%q,%v), want UnicodeDecodeError", got, exc, ok)
	}
	if got, exc, ok = call(trunc, "replace", &bo); !ok || got != "A\uFFFD" {
		t.Fatalf("trunc replace: got=(%q,%q,%v), want \"A\\uFFFD\"", got, exc, ok)
	}
	if got, exc, ok = call(trunc, "ignore", &bo); !ok || got != "A" {
		t.Fatalf("trunc ignore: got=(%q,%q,%v), want \"A\"", got, exc, ok)
	}

	// Surrogate code point (0xD800) and out-of-range (0x110000): strict / replace / ignore.
	surrogate := []byte{0x41, 0x00, 0x00, 0x00, 0x00, 0xD8, 0x00, 0x00, 0x42, 0x00, 0x00, 0x00}
	if got, exc, ok = call(surrogate, "strict", &bo); ok || exc != "UnicodeDecodeError" {
		t.Fatalf("surrogate strict: got=(%q,%q,%v), want UnicodeDecodeError", got, exc, ok)
	}
	if got, exc, ok = call(surrogate, "replace", &bo); !ok || got != "A\uFFFDB" {
		t.Fatalf("surrogate replace: got=(%q,%q,%v), want \"A\\uFFFDB\"", got, exc, ok)
	}
	if got, exc, ok = call(surrogate, "ignore", &bo); !ok || got != "AB" {
		t.Fatalf("surrogate ignore: got=(%q,%q,%v), want \"AB\"", got, exc, ok)
	}

	oor := []byte{0x41, 0x00, 0x00, 0x00, 0x00, 0x00, 0x11, 0x00, 0x42, 0x00, 0x00, 0x00}
	if got, exc, ok = call(oor, "strict", &bo); ok || exc != "UnicodeDecodeError" {
		t.Fatalf("oor strict: got=(%q,%q,%v), want UnicodeDecodeError", got, exc, ok)
	}
	if got, exc, ok = call(oor, "replace", &bo); !ok || got != "A\uFFFDB" {
		t.Fatalf("oor replace: got=(%q,%q,%v), want \"A\\uFFFDB\"", got, exc, ok)
	}
	if got, exc, ok = call(oor, "ignore", &bo); !ok || got != "AB" {
		t.Fatalf("oor ignore: got=(%q,%q,%v), want \"AB\"", got, exc, ok)
	}
}
