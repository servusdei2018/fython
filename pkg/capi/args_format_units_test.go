package capi

import (
	"errors"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func newArgTuple(t *testing.T, items ...unsafe.Pointer) unsafe.Pointer {
	t.Helper()
	tup := PyTuple_New(int64(len(items)))
	if tup == nil {
		t.Fatalf("PyTuple_New(%d) returned nil: %v", len(items), ErrOccurred())
	}
	for i, it := range items {
		if rc := PyTuple_SetItem(tup, int64(i), it); rc != 0 {
			t.Fatalf("PyTuple_SetItem(%d) rc=%d: %v", i, rc, ErrOccurred())
		}
	}
	return tup
}

func TestArgParseNestedGroupsAndListZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	_ = val.ArenaShadowType(val.ListType)
	_ = val.ArenaShadowType(val.TypeErrorType)
	h0, c0, r0 := arena.LiveCounts()

	// Format "(ii)|i(ffff)" with nested tuple groups.
	inner1 := val.ArenaToStub(val.NewTupleVal(val.Int64Val(3), val.Int64Val(4)))
	inner2 := val.ArenaToStub(val.NewTupleVal(
		val.Float64Val(1.5), val.Float64Val(2.5), val.Float64Val(3.5), val.Float64Val(4.5),
	))
	args := newArgTuple(t, inner1, PyLong_FromLong(7), inner2)
	var a, b, opt int32
	var f [4]float32
	out := [maxVarArgs]unsafe.Pointer{
		unsafe.Pointer(&a), unsafe.Pointer(&b), unsafe.Pointer(&opt),
		unsafe.Pointer(&f[0]), unsafe.Pointer(&f[1]), unsafe.Pointer(&f[2]), unsafe.Pointer(&f[3]),
	}
	fmtNested := keepTestBytes([]byte("(ii)|i(ffff)\x00"))
	if rc := PyArg_ParseTuple(args, fmtNested, unsafe.Pointer(&out[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple((ii)|i(ffff)) rc=%d err=%v", rc, ErrOccurred())
	}
	if a != 3 || b != 4 || opt != 7 {
		t.Fatalf("nested group ints = (%d,%d,%d), want (3,4,7)", a, b, opt)
	}
	if f != [4]float32{1.5, 2.5, 3.5, 4.5} {
		t.Fatalf("nested group floats = %v", f)
	}
	_Py_DecRef(args)

	// A list is accepted where a nested tuple group is expected (JPEG dpi).
	grpList := val.ArenaToStub(val.NewListVal(val.Int64Val(5), val.Int64Val(6)))
	obj := val.ArenaToStub(val.NewStringVal("obj"))
	args2 := newArgTuple(t, grpList, PyFloat_FromDouble(0.5), PyFloat_FromDouble(0.25), obj)
	var x, y int32
	var f1, f2 float32
	var objOut unsafe.Pointer
	out2 := [maxVarArgs]unsafe.Pointer{
		unsafe.Pointer(&x), unsafe.Pointer(&y), unsafe.Pointer(&f1), unsafe.Pointer(&f2),
		unsafe.Pointer(&objOut),
	}
	fmtList := keepTestBytes([]byte("(ii)ffO\x00"))
	if rc := PyArg_ParseTuple(args2, fmtList, unsafe.Pointer(&out2[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple((ii)ffO list) rc=%d err=%v", rc, ErrOccurred())
	}
	if x != 5 || y != 6 || f1 != 0.5 || f2 != 0.25 {
		t.Fatalf("list group parse = (%d,%d,%v,%v)", x, y, f1, f2)
	}
	if objOut == nil || val.ArenaFromStub(objOut).AsString() != "obj" {
		t.Fatalf("list group trailing O = %p", objOut)
	}
	_Py_DecRef(args2)

	// Optional trailing group may be omitted.
	innerOpt := val.ArenaToStub(val.NewTupleVal(val.Int64Val(8), val.Int64Val(9)))
	args3 := newArgTuple(t, innerOpt)
	var o1, o2 int32
	out3 := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&o1), unsafe.Pointer(&o2)}
	fmtOpt := keepTestBytes([]byte("(ii)|i\x00"))
	if rc := PyArg_ParseTuple(args3, fmtOpt, unsafe.Pointer(&out3[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple((ii)|i) rc=%d err=%v", rc, ErrOccurred())
	}
	if o1 != 8 || o2 != 9 {
		t.Fatalf("optional group parse = (%d,%d)", o1, o2)
	}
	_Py_DecRef(args3)

	// Non-tuple/non-list group must fail with TypeError.
	bad := newArgTuple(t, PyLong_FromLong(1))
	var badA, badB int32
	badOut := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&badA), unsafe.Pointer(&badB)}
	fmtBad := keepTestBytes([]byte("(ii)\x00"))
	if rc := PyArg_ParseTuple(bad, fmtBad, unsafe.Pointer(&badOut[0])); rc != 0 || !HasError() {
		t.Fatalf("PyArg_ParseTuple((ii) int) rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()
	_Py_DecRef(bad)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestArgParseTwentyOutputPointersZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	_ = val.ArenaShadowType(val.TupleType)
	_ = val.ArenaShadowType(val.StrType)
	_ = val.ArenaShadowType(val.BytesType)
	h0, c0, r0 := arena.LiveCounts()

	// JPEG encoder format from Pillow: 20 output pointers (more than the old
	// fixed 16-slot vararg buffer).
	const jpegFmt = "ss|nnnnpn(nn)nnnOz#y#y#"
	if maxVarArgs != 32 {
		t.Fatalf("maxVarArgs = %d, want 32", maxVarArgs)
	}
	units, _, _ := parseFormatUnits(jpegFmt)
	if got := formatOutputCount(units); got != 20 {
		t.Fatalf("formatOutputCount(%q) = %d, want 20", jpegFmt, got)
	}

	icc := []byte("icc")
	exif := []byte("exif")
	args := newArgTuple(t,
		val.ArenaToStub(val.NewStringVal("RGB")),
		val.ArenaToStub(val.NewStringVal("JPEG")),
		PyLong_FromLong(64), PyLong_FromLong(64), PyLong_FromLong(0), PyLong_FromLong(0),
		PyLong_FromLong(1), PyLong_FromLong(85),
		val.ArenaToStub(val.NewTupleVal(val.Int64Val(0), val.Int64Val(0))),
		PyLong_FromLong(0), PyLong_FromLong(0), PyLong_FromLong(0),
		val.ArenaToStub(val.NewStringVal("extra")),
		val.ArenaToStub(val.NewBytesVal(icc)),
		val.ArenaToStub(val.NewBytesVal(exif)),
		val.ArenaToStub(val.NewBytesVal(nil)),
	)
	var s1, s2 unsafe.Pointer
	var p int32
	var n1, n2, n3, n4, q, dpi1, dpi2 int64
	var n5, n6, n7 int64
	var objOut unsafe.Pointer
	var zPtr unsafe.Pointer
	var zLen int64
	var y1Ptr, y2Ptr unsafe.Pointer
	var y1Len, y2Len int64
	out := [maxVarArgs]unsafe.Pointer{
		unsafe.Pointer(&s1), unsafe.Pointer(&s2),
		unsafe.Pointer(&n1), unsafe.Pointer(&n2), unsafe.Pointer(&n3), unsafe.Pointer(&n4),
		unsafe.Pointer(&p), unsafe.Pointer(&q),
		unsafe.Pointer(&dpi1), unsafe.Pointer(&dpi2),
		unsafe.Pointer(&n5), unsafe.Pointer(&n6), unsafe.Pointer(&n7),
		unsafe.Pointer(&objOut),
		unsafe.Pointer(&zPtr), unsafe.Pointer(&zLen),
		unsafe.Pointer(&y1Ptr), unsafe.Pointer(&y1Len),
		unsafe.Pointer(&y2Ptr), unsafe.Pointer(&y2Len),
	}
	fmtBytes := keepTestBytes([]byte(jpegFmt + "\x00"))
	if rc := PyArg_ParseTuple(args, fmtBytes, unsafe.Pointer(&out[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple(%q) rc=%d err=%v", jpegFmt, rc, ErrOccurred())
	}
	if s1 == nil || s2 == nil || GoString(s1) != "RGB" || GoString(s2) != "JPEG" {
		t.Fatalf("strings = (%q,%q)", GoString(s1), GoString(s2))
	}
	if n1 != 64 || n2 != 64 || n3 != 0 || n4 != 0 || p != 1 || q != 85 {
		t.Fatalf("scalars = (%d,%d,%d,%d,%d,%d)", n1, n2, n3, n4, p, q)
	}
	if dpi1 != 0 || dpi2 != 0 || n5 != 0 || n6 != 0 || n7 != 0 {
		t.Fatalf("dpi/tail scalars = (%d,%d,%d,%d,%d)", dpi1, dpi2, n5, n6, n7)
	}
	if objOut == nil || val.ArenaFromStub(objOut).AsString() != "extra" {
		t.Fatalf("trailing O = %p", objOut)
	}
	if zPtr == nil || zLen != 3 || string(GoBytes(zPtr, zLen)) != "icc" {
		t.Fatalf("z# = (%p,%d)", zPtr, zLen)
	}
	if y1Ptr == nil || y1Len != 4 || string(GoBytes(y1Ptr, y1Len)) != "exif" {
		t.Fatalf("first y# = (%p,%d)", y1Ptr, y1Len)
	}
	if y2Ptr == nil || y2Len != 0 {
		t.Fatalf("second y# = (%p,%d)", y2Ptr, y2Len)
	}
	_Py_DecRef(args)
	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestArgParseBytesBufferAndHashUnitsZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	_ = val.ArenaShadowType(val.BytesType)
	_ = val.ArenaShadowType(val.StrType)
	_ = val.ArenaShadowType(val.ByteArrayType)
	_ = val.ArenaShadowType(val.MemoryViewType)
	h0, c0, r0 := arena.LiveCounts()

	// y# preserves embedded NUL bytes and reports the exact length.
	raw := []byte("ab\x00cd")
	args := newArgTuple(t, val.ArenaToStub(val.NewBytesVal(raw)))
	var yPtr unsafe.Pointer
	var yLen int64
	outY := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&yPtr), unsafe.Pointer(&yLen)}
	fmtYHash := keepTestBytes([]byte("y#\x00"))
	if rc := PyArg_ParseTuple(args, fmtYHash, unsafe.Pointer(&outY[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple(y#) rc=%d err=%v", rc, ErrOccurred())
	}
	if yLen != int64(len(raw)) || string(GoBytes(yPtr, yLen)) != string(raw) {
		t.Fatalf("y# = (%p,%d), want %q", yPtr, yLen, raw)
	}
	_Py_DecRef(args)

	// z# accepts None (NULL/0) and str (UTF-8 bytes/length).
	noneArgs := newArgTuple(t, val.ArenaToStub(val.NoneVal()))
	var zPtr unsafe.Pointer
	var zLen int64 = -1
	outZ := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&zPtr), unsafe.Pointer(&zLen)}
	fmtZHash := keepTestBytes([]byte("z#\x00"))
	if rc := PyArg_ParseTuple(noneArgs, fmtZHash, unsafe.Pointer(&outZ[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple(z# None) rc=%d err=%v", rc, ErrOccurred())
	}
	if zPtr != nil || zLen != 0 {
		t.Fatalf("z# None = (%p,%d), want (nil,0)", zPtr, zLen)
	}
	_Py_DecRef(noneArgs)

	strArgs := newArgTuple(t, val.ArenaToStub(val.NewStringVal("hé")))
	zPtr = nil
	zLen = -1
	if rc := PyArg_ParseTuple(strArgs, fmtZHash, unsafe.Pointer(&outZ[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple(z# str) rc=%d err=%v", rc, ErrOccurred())
	}
	if zLen != 3 || string(GoBytes(zPtr, zLen)) != "hé" {
		t.Fatalf("z# str = (%p,%d)", zPtr, zLen)
	}
	_Py_DecRef(strArgs)

	// s# accepts str and bytes.
	sArgs := newArgTuple(t, val.ArenaToStub(val.NewStringVal("hé")))
	var sPtr unsafe.Pointer
	var sLen int64
	outS := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&sPtr), unsafe.Pointer(&sLen)}
	fmtSHash := keepTestBytes([]byte("s#\x00"))
	if rc := PyArg_ParseTuple(sArgs, fmtSHash, unsafe.Pointer(&outS[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple(s#) rc=%d err=%v", rc, ErrOccurred())
	}
	if sLen != 3 || string(GoBytes(sPtr, sLen)) != "hé" {
		t.Fatalf("s# = (%p,%d)", sPtr, sLen)
	}
	_Py_DecRef(sArgs)

	// y rejects str.
	badYArgs := newArgTuple(t, val.ArenaToStub(val.NewStringVal("nope")))
	var badYPtr unsafe.Pointer
	outBadY := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&badYPtr)}
	fmtY := keepTestBytes([]byte("y\x00"))
	if rc := PyArg_ParseTuple(badYArgs, fmtY, unsafe.Pointer(&outBadY[0])); rc != 0 || !HasError() {
		t.Fatalf("PyArg_ParseTuple(y str) rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()
	_Py_DecRef(badYArgs)

	// y* fills a Py_buffer; the view owns a reference until PyBuffer_Release.
	bufArgs := newArgTuple(t, val.ArenaToStub(val.NewBytesVal([]byte("hello"))))
	view := make([]byte, 80)
	outBuf := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&view[0])}
	fmtYStar := keepTestBytes([]byte("y*\x00"))
	if rc := PyArg_ParseTuple(bufArgs, fmtYStar, unsafe.Pointer(&outBuf[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple(y*) rc=%d err=%v", rc, ErrOccurred())
	}
	bufPtr := *(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&view[0]), 0))
	bufObj := *(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&view[0]), 8))
	bufLen := *(*int64)(unsafe.Add(unsafe.Pointer(&view[0]), 16))
	if bufObj == nil || bufLen != 5 || string(GoBytes(bufPtr, bufLen)) != "hello" {
		t.Fatalf("y* view obj=%p len=%d", bufObj, bufLen)
	}
	PyBuffer_Release(unsafe.Pointer(&view[0]))
	_Py_DecRef(bufArgs)

	// y* rejects str.
	badStarArgs := newArgTuple(t, val.ArenaToStub(val.NewStringVal("hello")))
	viewBad := make([]byte, 80)
	outBadStar := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&viewBad[0])}
	if rc := PyArg_ParseTuple(badStarArgs, fmtYStar, unsafe.Pointer(&outBadStar[0])); rc != 0 || !HasError() {
		t.Fatalf("PyArg_ParseTuple(y* str) rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()
	_Py_DecRef(badStarArgs)

	// z* None zeroes the Py_buffer without acquiring a buffer.
	noneStarArgs := newArgTuple(t, val.ArenaToStub(val.NoneVal()))
	viewNone := make([]byte, 80)
	for i := range viewNone {
		viewNone[i] = 0x5a
	}
	outNoneStar := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&viewNone[0])}
	fmtZStar := keepTestBytes([]byte("z*\x00"))
	if rc := PyArg_ParseTuple(noneStarArgs, fmtZStar, unsafe.Pointer(&outNoneStar[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple(z* None) rc=%d err=%v", rc, ErrOccurred())
	}
	for i, b := range viewNone {
		if b != 0 {
			t.Fatalf("z* None left nonzero byte %#x at %d", b, i)
		}
	}
	_Py_DecRef(noneStarArgs)

	// s* with str exposes UTF-8 bytes via a temporary buffer.
	strStarArgs := newArgTuple(t, val.ArenaToStub(val.NewStringVal("hé")))
	viewStr := make([]byte, 80)
	outStrStar := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&viewStr[0])}
	fmtSStar := keepTestBytes([]byte("s*\x00"))
	if rc := PyArg_ParseTuple(strStarArgs, fmtSStar, unsafe.Pointer(&outStrStar[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple(s* str) rc=%d err=%v", rc, ErrOccurred())
	}
	strBufPtr := *(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&viewStr[0]), 0))
	strBufObj := *(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&viewStr[0]), 8))
	strBufLen := *(*int64)(unsafe.Add(unsafe.Pointer(&viewStr[0]), 16))
	if strBufObj == nil || strBufLen != 3 || string(GoBytes(strBufPtr, strBufLen)) != "hé" {
		t.Fatalf("s* view obj=%p len=%d", strBufObj, strBufLen)
	}
	PyBuffer_Release(unsafe.Pointer(&viewStr[0]))
	_Py_DecRef(strStarArgs)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestArgParseIndexBoolAndObjectUnitsZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	_ = val.ArenaShadowType(val.IntType)
	_ = val.ArenaShadowType(val.ListType)
	_ = val.ArenaShadowType(val.BytesType)
	_ = val.ArenaShadowType(val.TypeErrorType)
	h0, c0, r0 := arena.LiveCounts()

	// Object implementing __index__ is accepted by integer conversions.
	idxType := val.MustNewType("ParseIndexObj", []*val.PyType{val.ObjectType}, nil)
	idxType.Dict.Set(val.InternString("__index__"), val.NewBuiltinFuncVal("__index__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.Int64Val(42)
	}))
	idxInst := val.NewInstanceOfType(idxType)
	idxArgs := newArgTuple(t, val.ArenaToStub(idxInst))
	var iOut int32
	outI := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&iOut)}
	fmtI := keepTestBytes([]byte("i\x00"))
	if rc := PyArg_ParseTuple(idxArgs, fmtI, unsafe.Pointer(&outI[0])); rc != 1 || iOut != 42 {
		t.Fatalf("PyArg_ParseTuple(i __index__) rc=%d val=%d err=%v", rc, iOut, ErrOccurred())
	}
	_Py_DecRef(idxArgs)

	// IntEnum-shaped int subclass carrying _value_.
	subType := val.MustNewType("ParseIntSubclass", []*val.PyType{val.IntType}, nil)
	subInst := val.NewInstanceOfType(subType)
	subInst.AsInstance().SetAttr(val.InternString("_value_"), val.Int64Val(17))
	subArgs := newArgTuple(t, val.ArenaToStub(subInst))
	var lOut int64
	outL := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&lOut)}
	fmtL := keepTestBytes([]byte("L\x00"))
	if rc := PyArg_ParseTuple(subArgs, fmtL, unsafe.Pointer(&outL[0])); rc != 1 || lOut != 17 {
		t.Fatalf("PyArg_ParseTuple(L int subclass) rc=%d val=%d err=%v", rc, lOut, ErrOccurred())
	}
	_Py_DecRef(subArgs)

	// Non-integer without __index__ fails and propagates TypeError.
	plainType := val.MustNewType("ParsePlainObj", []*val.PyType{val.ObjectType}, nil)
	plainInst := val.NewInstanceOfType(plainType)
	plainArgs := newArgTuple(t, val.ArenaToStub(plainInst))
	iOut = -1
	if rc := PyArg_ParseTuple(plainArgs, fmtI, unsafe.Pointer(&outI[0])); rc != 0 || !HasError() {
		t.Fatalf("PyArg_ParseTuple(i plain) rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()
	_Py_DecRef(plainArgs)

	// p uses truthiness, not int conversion.
	for _, tc := range []struct {
		name string
		val  val.Value
		want int32
	}{
		{"zero", val.Int64Val(0), 0},
		{"nonzero", val.Int64Val(7), 1},
		{"empty list", val.NewListVal(), 0},
		{"nonempty list", val.NewListVal(val.Int64Val(1)), 1},
		{"none", val.NoneVal(), 0},
	} {
		pArgs := newArgTuple(t, val.ArenaToStub(tc.val))
		var pOut int32 = -9
		outP := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&pOut)}
		fmtP := keepTestBytes([]byte("p\x00"))
		if rc := PyArg_ParseTuple(pArgs, fmtP, unsafe.Pointer(&outP[0])); rc != 1 || pOut != tc.want {
			t.Fatalf("PyArg_ParseTuple(p %s) rc=%d val=%d want=%d err=%v", tc.name, rc, pOut, tc.want, ErrOccurred())
		}
		_Py_DecRef(pArgs)
	}

	// S requires a bytes object and stores a borrowed pointer; U requires str.
	sArgs := newArgTuple(t, val.ArenaToStub(val.NewBytesVal([]byte("sbytes"))))
	var sObj unsafe.Pointer
	outS := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&sObj)}
	fmtS := keepTestBytes([]byte("S\x00"))
	if rc := PyArg_ParseTuple(sArgs, fmtS, unsafe.Pointer(&outS[0])); rc != 1 || sObj == nil {
		t.Fatalf("PyArg_ParseTuple(S bytes) rc=%d obj=%p err=%v", rc, sObj, ErrOccurred())
	}
	if got := val.ArenaFromStub(sObj); !got.IsBytes() || string(got.AsBytes().Data) != "sbytes" {
		t.Fatalf("S object = %v", got)
	}
	_Py_DecRef(sArgs)

	badSArgs := newArgTuple(t, val.ArenaToStub(val.NewStringVal("nope")))
	if rc := PyArg_ParseTuple(badSArgs, fmtS, unsafe.Pointer(&outS[0])); rc != 0 || !HasError() {
		t.Fatalf("PyArg_ParseTuple(S str) rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()
	_Py_DecRef(badSArgs)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestBuildValueIntegerAndBoolUnitsZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// The shim packs typed BuildArg records; check the Go builder handles
	// every integer width/class and boolean unit.
	u64 := func(v int64) uint64 { return uint64(v) }
	args := [11]testBuildArg{
		{Tag: testBAInt, Bits: u64(-2)},             // b
		{Tag: testBAInt, Bits: u64(201)},            // B
		{Tag: testBAInt, Bits: u64(-300)},           // h
		{Tag: testBAUint, Bits: 40000},              // H
		{Tag: testBAInt, Bits: u64(-500)},           // i
		{Tag: testBAUint, Bits: 4000000000},         // I
		{Tag: testBAInt, Bits: u64(1234567890123)},  // l
		{Tag: testBAUint, Bits: 1234567890124},      // k
		{Tag: testBAInt, Bits: u64(-1234567890125)}, // L
		{Tag: testBAUint, Bits: ^uint64(0)},         // K
		{Tag: testBAInt, Bits: u64(-42)},            // n
	}
	fmtInts := keepTestBytes([]byte("bBhHiIlkLKn\x00"))
	res := Py_BuildValue(fmtInts, unsafe.Pointer(&args[0]), int64(len(args)))
	if res == nil {
		t.Fatalf("Py_BuildValue(integer units) returned nil: %v", ErrOccurred())
	}
	tv := val.ArenaFromStub(res)
	if !tv.IsTuple() || len(tv.AsTuple().Items) != len(args) {
		_Py_DecRef(res)
		t.Fatalf("integer units result = %v", tv)
	}
	want := []int64{-2, 201, -300, 40000, -500, 4000000000, 1234567890123, 1234567890124, -1234567890125}
	items := tv.AsTuple().Items
	for i, w := range want {
		if !items[i].IsInt64() || items[i].AsInt64() != w {
			_Py_DecRef(res)
			t.Fatalf("integer unit %d = %v, want %d", i, items[i], w)
		}
	}
	if items[9].Kind() != val.KindBigInt || items[9].AsBigInt().Val.String() != "18446744073709551615" {
		_Py_DecRef(res)
		t.Fatalf("K unit = %v", items[9])
	}
	if !items[10].IsInt64() || items[10].AsInt64() != -42 {
		_Py_DecRef(res)
		t.Fatalf("n unit = %v", items[10])
	}
	_Py_DecRef(res)

	for _, tc := range []struct {
		bits uint64
		want bool
	}{{0, false}, {7, true}} {
		arg := testBuildArg{Tag: testBAInt, Bits: tc.bits}
		fmtP := keepTestBytes([]byte("p\x00"))
		pr := Py_BuildValue(fmtP, unsafe.Pointer(&arg), 1)
		if pr == nil {
			t.Fatalf("Py_BuildValue(p %d) returned nil: %v", tc.bits, ErrOccurred())
		}
		if got := val.ArenaFromStub(pr); !got.IsBool() || got.AsBool() != tc.want {
			_Py_DecRef(pr)
			t.Fatalf("Py_BuildValue(p %d) = %v, want %v", tc.bits, got, tc.want)
		}
		_Py_DecRef(pr)
	}

	// y#/s#/z# length-aware BuildValue units, including inside a nested tuple.
	raw := []byte("ab\x00cd")
	rawPtr := keepTestBytes(raw)
	hashArgs := [2]testBuildArg{
		{Tag: testBAStr, Ptr: rawPtr},
		{Tag: testBAInt, Bits: uint64(len(raw))},
	}
	fmtYHash := keepTestBytes([]byte("y#\x00"))
	yr := Py_BuildValue(fmtYHash, unsafe.Pointer(&hashArgs[0]), 2)
	if yr == nil {
		t.Fatalf("Py_BuildValue(y#) returned nil: %v", ErrOccurred())
	}
	if got := val.ArenaFromStub(yr); !got.IsBytes() || string(got.AsBytes().Data) != string(raw) {
		_Py_DecRef(yr)
		t.Fatalf("Py_BuildValue(y#) = %v", got)
	}
	_Py_DecRef(yr)

	utf8Ptr := keepTestBytes([]byte("hé"))
	sHashArgs := [2]testBuildArg{
		{Tag: testBAStr, Ptr: utf8Ptr},
		{Tag: testBAInt, Bits: 3},
	}
	fmtSHash := keepTestBytes([]byte("s#\x00"))
	sr := Py_BuildValue(fmtSHash, unsafe.Pointer(&sHashArgs[0]), 2)
	if sr == nil {
		t.Fatalf("Py_BuildValue(s#) returned nil: %v", ErrOccurred())
	}
	if got := val.ArenaFromStub(sr); !got.IsAnyString() || got.AsString() != "hé" {
		_Py_DecRef(sr)
		t.Fatalf("Py_BuildValue(s#) = %v", got)
	}
	_Py_DecRef(sr)

	zHashArgs := [2]testBuildArg{
		{Tag: testBAStr, Ptr: nil},
		{Tag: testBAInt, Bits: 0},
	}
	fmtZHash := keepTestBytes([]byte("z#\x00"))
	zr := Py_BuildValue(fmtZHash, unsafe.Pointer(&zHashArgs[0]), 2)
	if zr == nil {
		t.Fatalf("Py_BuildValue(z#) returned nil: %v", ErrOccurred())
	}
	if got := val.ArenaFromStub(zr); !got.IsNone() {
		_Py_DecRef(zr)
		t.Fatalf("Py_BuildValue(z#) = %v, want None", got)
	}
	_Py_DecRef(zr)

	nestedHashArgs := [3]testBuildArg{
		{Tag: testBAStr, Ptr: rawPtr},
		{Tag: testBAInt, Bits: uint64(len(raw))},
		{Tag: testBAInt, Bits: 7},
	}
	fmtNestedHash := keepTestBytes([]byte("(y#n)\x00"))
	nr := Py_BuildValue(fmtNestedHash, unsafe.Pointer(&nestedHashArgs[0]), 3)
	if nr == nil {
		t.Fatalf("Py_BuildValue((y#n)) returned nil: %v", ErrOccurred())
	}
	nv := val.ArenaFromStub(nr)
	if !nv.IsTuple() || len(nv.AsTuple().Items) != 2 ||
		!nv.AsTuple().Items[0].IsBytes() || string(nv.AsTuple().Items[0].AsBytes().Data) != string(raw) ||
		!nv.AsTuple().Items[1].IsInt64() || nv.AsTuple().Items[1].AsInt64() != 7 {
		_Py_DecRef(nr)
		t.Fatalf("Py_BuildValue((y#n)) = %v", nv)
	}
	_Py_DecRef(nr)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestUnicodeWideCharAndFSConverterZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	_ = val.ArenaShadowType(val.StrType)
	_ = val.ArenaShadowType(val.BytesType)
	_ = val.ArenaShadowType(val.TypeErrorType)
	_ = val.ArenaShadowType(val.ValueErrorType)
	h0, c0, r0 := arena.LiveCounts()

	var fromWide func(w unsafe.Pointer, size int64) unsafe.Pointer
	var fsConverter func(arg, addr unsafe.Pointer) int32
	foundationBind(t, handle, "PyUnicode_FromWideChar", &fromWide)
	foundationBind(t, handle, "PyUnicode_FSConverter", &fsConverter)

	wchars := []uint32{'A', 0x00E9, 0x1F600, 0}
	wPtr := unsafe.Pointer(&wchars[0])

	// size < 0 uses wcslen; size >= 0 copies exactly that many code points.
	u := fromWide(wPtr, -1)
	if u == nil {
		t.Fatalf("PyUnicode_FromWideChar(-1) returned nil: %v", ErrOccurred())
	}
	if got := val.ArenaFromStub(u).AsString(); got != "Aé😀" {
		_Py_DecRef(u)
		t.Fatalf("PyUnicode_FromWideChar(-1) = %q", got)
	}
	_Py_DecRef(u)

	u = fromWide(wPtr, 2)
	if u == nil || val.ArenaFromStub(u).AsString() != "Aé" {
		if u != nil {
			_Py_DecRef(u)
		}
		t.Fatalf("PyUnicode_FromWideChar(2) mismatch")
	}
	_Py_DecRef(u)

	u = fromWide(wPtr, 0)
	if u == nil || val.ArenaFromStub(u).AsString() != "" {
		if u != nil {
			_Py_DecRef(u)
		}
		t.Fatalf("PyUnicode_FromWideChar(0) mismatch")
	}
	_Py_DecRef(u)

	u = fromWide(nil, 0)
	if u == nil || val.ArenaFromStub(u).AsString() != "" {
		if u != nil {
			_Py_DecRef(u)
		}
		t.Fatalf("PyUnicode_FromWideChar(NULL,0) mismatch")
	}
	_Py_DecRef(u)

	if u = fromWide(nil, 1); u != nil || !HasError() {
		if u != nil {
			_Py_DecRef(u)
		}
		t.Fatalf("PyUnicode_FromWideChar(NULL,1) = %p hasErr=%v, want NULL + SystemError", u, HasError())
	}
	ClearError()

	// PyOS_FSPath resolves os.fspath through the import hook; install a
	// package-free stub matching CPython's path protocol.
	importFuncMu.RLock()
	oldImport := importFunc
	importFuncMu.RUnlock()
	defer func() {
		importFuncMu.Lock()
		importFunc = oldImport
		importFuncMu.Unlock()
	}()
	osMod := val.NewModuleVal("os", "")
	osMod.AsModule().Dict.Set(val.InternString("fspath"), val.NewBuiltinFuncVal("os.fspath", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "fspath expected 1 argument"))
			return val.NoneVal()
		}
		v := args[0]
		if v.IsAnyString() || v.IsBytes() {
			return v
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "expected str, bytes or os.PathLike object"))
		return val.NoneVal()
	}))
	SetImportFunc(func(_ *val.ExecContext, name string) (val.Value, error) {
		if name == "os" {
			return osMod, nil
		}
		return val.NoneVal(), errors.New("no module named " + name)
	})

	// FSConverter: bytes pass through with a new reference.
	slot := make([]byte, 8)
	slotPtr := unsafe.Pointer(&slot[0])
	*(*uintptr)(slotPtr) = 0
	bytesArg := val.ArenaToStub(val.NewBytesVal([]byte("path")))
	if rc := fsConverter(bytesArg, slotPtr); rc != 1 {
		_Py_DecRef(bytesArg)
		t.Fatalf("PyUnicode_FSConverter(bytes) rc=%d err=%v", rc, ErrOccurred())
	}
	out := *(*unsafe.Pointer)(slotPtr)
	if out != bytesArg {
		_Py_DecRef(out)
		_Py_DecRef(bytesArg)
		t.Fatalf("FSConverter(bytes) out=%p want %p", out, bytesArg)
	}
	if rc := *(*int64)(out); rc != 2 {
		_Py_DecRef(out)
		_Py_DecRef(bytesArg)
		t.Fatalf("FSConverter(bytes) refcount = %d, want 2", rc)
	}
	_Py_DecRef(out)
	_Py_DecRef(bytesArg)

	// str is encoded to filesystem bytes with an owned reference.
	*(*uintptr)(slotPtr) = 0
	strArg := val.ArenaToStub(val.NewStringVal("hé"))
	if rc := fsConverter(strArg, slotPtr); rc != 1 {
		_Py_DecRef(strArg)
		t.Fatalf("PyUnicode_FSConverter(str) rc=%d err=%v", rc, ErrOccurred())
	}
	out = *(*unsafe.Pointer)(slotPtr)
	if out == nil {
		_Py_DecRef(strArg)
		t.Fatalf("FSConverter(str) returned nil out")
	}
	if got := val.ArenaFromStub(out); !got.IsBytes() || string(got.AsBytes().Data) != "hé" {
		_Py_DecRef(out)
		_Py_DecRef(strArg)
		t.Fatalf("FSConverter(str) = %v", got)
	}
	_Py_DecRef(out)
	_Py_DecRef(strArg)

	// Embedded NUL is rejected with ValueError for bytes and str.
	for _, tc := range []struct {
		name string
		v    val.Value
	}{
		{"bytes", val.NewBytesVal([]byte("a\x00b"))},
		{"str", val.NewStringVal("a\x00b")},
	} {
		arg := val.ArenaToStub(tc.v)
		*(*uintptr)(slotPtr) = 0
		if rc := fsConverter(arg, slotPtr); rc != 0 || !HasError() {
			_Py_DecRef(arg)
			t.Fatalf("FSConverter(%s NUL) rc=%d hasErr=%v", tc.name, rc, HasError())
		}
		ClearError()
		_Py_DecRef(arg)
	}

	// Non-path object fails without leaking.
	intArg := PyLong_FromLong(5)
	*(*uintptr)(slotPtr) = 0
	if rc := fsConverter(intArg, slotPtr); rc != 0 || !HasError() {
		_Py_DecRef(intArg)
		t.Fatalf("FSConverter(int) rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()
	_Py_DecRef(intArg)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestBuildValueParenthesizedTupleZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// "()" -> ()
	r := Py_BuildValue(keepTestBytes([]byte("()\x00")), nil, 0)
	if r == nil {
		t.Fatalf("Py_BuildValue(\"()\") returned nil: %v", ErrOccurred())
	}
	if got := val.ArenaFromStub(r); !got.IsTuple() || len(got.AsTuple().Items) != 0 {
		_Py_DecRef(r)
		t.Fatalf("Py_BuildValue(\"()\") = %v, want ()", got)
	}
	_Py_DecRef(r)

	// "(i)" -> (42,)
	arg42 := testBuildArg{Tag: testBAInt, Bits: 42}
	r = Py_BuildValue(keepTestBytes([]byte("(i)\x00")), unsafe.Pointer(&arg42), 1)
	if r == nil {
		t.Fatalf("Py_BuildValue(\"(i)\") returned nil: %v", ErrOccurred())
	}
	if got := val.ArenaFromStub(r); !got.IsTuple() || len(got.AsTuple().Items) != 1 || got.AsTuple().Items[0].AsInt64() != 42 {
		_Py_DecRef(r)
		t.Fatalf("Py_BuildValue(\"(i)\") = %v, want (42,)", got)
	}
	_Py_DecRef(r)

	// "(ii)" -> (1, 2)
	args12 := [2]testBuildArg{
		{Tag: testBAInt, Bits: 1},
		{Tag: testBAInt, Bits: 2},
	}
	r = Py_BuildValue(keepTestBytes([]byte("(ii)\x00")), unsafe.Pointer(&args12[0]), 2)
	if r == nil {
		t.Fatalf("Py_BuildValue(\"(ii)\") returned nil: %v", ErrOccurred())
	}
	if got := val.ArenaFromStub(r); !got.IsTuple() || len(got.AsTuple().Items) != 2 ||
		got.AsTuple().Items[0].AsInt64() != 1 || got.AsTuple().Items[1].AsInt64() != 2 {
		_Py_DecRef(r)
		t.Fatalf("Py_BuildValue(\"(ii)\") = %v, want (1, 2)", got)
	}
	_Py_DecRef(r)

	// "((i))" -> ((42,),)
	r = Py_BuildValue(keepTestBytes([]byte("((i))\x00")), unsafe.Pointer(&arg42), 1)
	if r == nil {
		t.Fatalf("Py_BuildValue(\"((i))\") returned nil: %v", ErrOccurred())
	}
	gotNested := val.ArenaFromStub(r)
	if !gotNested.IsTuple() || len(gotNested.AsTuple().Items) != 1 ||
		!gotNested.AsTuple().Items[0].IsTuple() || len(gotNested.AsTuple().Items[0].AsTuple().Items) != 1 ||
		gotNested.AsTuple().Items[0].AsTuple().Items[0].AsInt64() != 42 {
		_Py_DecRef(r)
		t.Fatalf("Py_BuildValue(\"((i))\") = %v, want ((42,),)", gotNested)
	}
	_Py_DecRef(r)

	// Top-level "" -> None
	r = Py_BuildValue(keepTestBytes([]byte("\x00")), nil, 0)
	if r == nil {
		t.Fatalf("Py_BuildValue(\"\") returned nil: %v", ErrOccurred())
	}
	if got := val.ArenaFromStub(r); !got.IsNone() {
		_Py_DecRef(r)
		t.Fatalf("Py_BuildValue(\"\") = %v, want None", got)
	}
	_Py_DecRef(r)

	// Top-level "i" -> 42
	r = Py_BuildValue(keepTestBytes([]byte("i\x00")), unsafe.Pointer(&arg42), 1)
	if r == nil {
		t.Fatalf("Py_BuildValue(\"i\") returned nil: %v", ErrOccurred())
	}
	if got := val.ArenaFromStub(r); !got.IsInt64() || got.AsInt64() != 42 {
		_Py_DecRef(r)
		t.Fatalf("Py_BuildValue(\"i\") = %v, want 42", got)
	}
	_Py_DecRef(r)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestPyDictNextNullOutputsZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	_ = val.ArenaShadowType(val.DictType)
	_ = val.ArenaShadowType(val.StrType)
	_ = val.ArenaShadowType(val.IntType)
	_ = val.ArenaShadowType(val.TypeErrorType)
	h0, c0, r0 := arena.LiveCounts()

	dStub := PyDict_New()
	k1 := val.ArenaToStub(val.NewStringVal("a"))
	k2 := val.ArenaToStub(val.NewStringVal("b"))
	v1 := PyLong_FromInt32(1)
	v2 := PyLong_FromInt32(2)
	PyDict_SetItem(dStub, k1, v1)
	PyDict_SetItem(dStub, k2, v2)

	// Keys only (valPtr == nil)
	var pos int64
	var keyOut unsafe.Pointer
	var keys []string
	for PyDict_Next(dStub, unsafe.Pointer(&pos), unsafe.Pointer(&keyOut), nil) != 0 {
		keys = append(keys, val.ArenaFromStub(keyOut).AsString())
	}
	if HasError() || len(keys) != 2 || keys[0] != "a" || keys[1] != "b" {
		t.Fatalf("PyDict_Next(valPtr=nil) keys=%v hasErr=%v", keys, HasError())
	}

	// Values only (keyPtr == nil)
	pos = 0
	var valOut unsafe.Pointer
	var vals []int64
	for PyDict_Next(dStub, unsafe.Pointer(&pos), nil, unsafe.Pointer(&valOut)) != 0 {
		vals = append(vals, val.ArenaFromStub(valOut).AsInt64())
	}
	if HasError() || len(vals) != 2 || vals[0] != 1 || vals[1] != 2 {
		t.Fatalf("PyDict_Next(keyPtr=nil) vals=%v hasErr=%v", vals, HasError())
	}

	// NULL dict or pos still rejected with TypeError.
	if rc := PyDict_Next(nil, unsafe.Pointer(&pos), nil, nil); rc != 0 || !HasError() {
		t.Fatalf("PyDict_Next(nil, pos) rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()
	if rc := PyDict_Next(dStub, nil, nil, nil); rc != 0 || !HasError() {
		t.Fatalf("PyDict_Next(dict, nil) rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()

	_Py_DecRef(k1)
	_Py_DecRef(k2)
	_Py_DecRef(v1)
	_Py_DecRef(v2)
	_Py_DecRef(dStub)
	foundationCheckCounts(t, arena, h0, c0, r0)
}
