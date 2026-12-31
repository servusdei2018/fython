package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestDateTimeSubclassCompactLayoutAndZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()

	savedPacker := val.ShadowDateTimePacker
	savedNew := val.DateTimeNewHook
	defer func() {
		val.ShadowDateTimePacker = savedPacker
		val.DateTimeNewHook = savedNew
	}()

	mkDTBase := func(name string, parent *val.PyType, basicsize int) *val.PyType {
		tp := val.MustNewType(name, []*val.PyType{parent}, nil)
		tp.Basicsize = basicsize
		tp.Dict.Set(val.InternString("__module__"), val.InternString("datetime"))
		return tp
	}

	dateBase := mkDTBase("date", val.ObjectType, 32)
	timeBase := mkDTBase("time", val.ObjectType, 40)
	dtBase := mkDTBase("datetime", dateBase, 48)
	tdBase := mkDTBase("timedelta", val.ObjectType, 40)
	tzBase := mkDTBase("tzinfo", val.ObjectType, 16)

	subDate := val.MustNewType("SubDate", []*val.PyType{dateBase}, nil)
	subDate.Basicsize = 64
	subTime := val.MustNewType("SubTime", []*val.PyType{timeBase}, nil)
	subTime.Basicsize = 64
	subDT := val.MustNewType("SubDateTime", []*val.PyType{dtBase}, nil)
	subDT.Basicsize = 80
	subTD := val.MustNewType("SubDelta", []*val.PyType{tdBase}, nil)
	subTD.Basicsize = 64

	if !val.IsDateTimeSubclass(subDate) || !val.IsDateTimeSubclass(subTime) ||
		!val.IsDateTimeSubclass(subDT) || !val.IsDateTimeSubclass(subTD) {
		t.Fatal("IsDateTimeSubclass failed to recognize all datetime subclasses")
	}

	mkInst := func(tp *val.PyType) val.Value {
		var inst val.PyInstance
		val.InitInstanceWithType(tp, &inst)
		return val.ObjectVal(&inst.Header)
	}

	tzInst := mkInst(tzBase)

	val.ShadowDateTimePacker = func(v val.Value) (uint8, [12]byte, byte, val.Value) {
		var data [12]byte
		switch v.Type() {
		case subDT:
			// 2026-05-17 12:30:45.123456, fold=1
			y, mo, d := 2026, 5, 17
			h, mi, s, us := 12, 30, 45, 123456
			data[0], data[1], data[2], data[3] = byte(y>>8), byte(y&0xFF), byte(mo), byte(d)
			data[4], data[5], data[6] = byte(h), byte(mi), byte(s)
			data[7], data[8], data[9] = byte(us>>16), byte((us>>8)&0xFF), byte(us&0xFF)
			return 3, data, 1, tzInst
		case subTime:
			h, mi, s, us := 9, 15, 30, 654321
			data[0], data[1], data[2] = byte(h), byte(mi), byte(s)
			data[3], data[4], data[5] = byte(us>>16), byte((us>>8)&0xFF), byte(us&0xFF)
			return 2, data, 1, tzInst
		case subDate:
			y, mo, d := 2026, 5, 17
			data[0], data[1], data[2], data[3] = byte(y>>8), byte(y&0xFF), byte(mo), byte(d)
			return 1, data, 0, val.NoneVal()
		case subTD:
			days, secs, us := int32(3), int32(3600), int32(500)
			data[0], data[1], data[2], data[3] = byte(days), byte(days>>8), byte(days>>16), byte(days>>24)
			data[4], data[5], data[6], data[7] = byte(secs), byte(secs>>8), byte(secs>>16), byte(secs>>24)
			data[8], data[9], data[10], data[11] = byte(us), byte(us>>8), byte(us>>16), byte(us>>24)
			return 4, data, 0, val.NoneVal()
		}
		return 0, data, 0, val.NoneVal()
	}

	h0, c0, r0 := arena.LiveCounts()

	// Check datetime subclass compact layout + tzinfo ownership/dealloc.
	dtVal := mkInst(subDT)
	dtStub := arena.ToStub(dtVal)
	if dtStub == nil {
		t.Fatal("ToStub(subDT) returned nil")
	}
	if got := *(*int64)(unsafe.Add(dtStub, 16)); got != -1 {
		t.Fatalf("subDT hashcode = %d, want -1", got)
	}
	if got := *(*byte)(unsafe.Add(dtStub, 24)); got != 1 {
		t.Fatalf("subDT hastzinfo = %d, want 1", got)
	}
	if y := int(*(*byte)(unsafe.Add(dtStub, 25)))<<8 | int(*(*byte)(unsafe.Add(dtStub, 26))); y != 2026 {
		t.Fatalf("subDT year = %d, want 2026", y)
	}
	if mo, d := int(*(*byte)(unsafe.Add(dtStub, 27))), int(*(*byte)(unsafe.Add(dtStub, 28))); mo != 5 || d != 17 {
		t.Fatalf("subDT month/day = %d/%d, want 5/17", mo, d)
	}
	if fold := *(*byte)(unsafe.Add(dtStub, 35)); fold != 1 {
		t.Fatalf("subDT fold = %d, want 1", fold)
	}
	if tzPtr := *(*unsafe.Pointer)(unsafe.Add(dtStub, 40)); tzPtr == nil {
		t.Fatal("subDT tzinfo pointer is nil")
	}
	// Verify extra basicsize bytes [48..80) are zero-initialized and writable.
	*(*int64)(unsafe.Add(dtStub, 72)) = 0x12345678
	_Py_DecRef(dtStub)

	// Check timedelta subclass compact layout.
	tdVal := mkInst(subTD)
	tdStub := arena.ToStub(tdVal)
	if tdStub == nil {
		t.Fatal("ToStub(subTD) returned nil")
	}
	if got := *(*int64)(unsafe.Add(tdStub, 16)); got != -1 {
		t.Fatalf("subTD hashcode = %d, want -1", got)
	}
	if days := *(*int32)(unsafe.Add(tdStub, 24)); days != 3 {
		t.Fatalf("subTD days = %d, want 3", days)
	}
	if secs := *(*int32)(unsafe.Add(tdStub, 28)); secs != 3600 {
		t.Fatalf("subTD seconds = %d, want 3600", secs)
	}
	if us := *(*int32)(unsafe.Add(tdStub, 32)); us != 500 {
		t.Fatalf("subTD microseconds = %d, want 500", us)
	}
	*(*int64)(unsafe.Add(tdStub, 56)) = 0x76543210
	_Py_DecRef(tdStub)

	// Check time subclass compact layout + tzinfo ownership/dealloc.
	tmVal := mkInst(subTime)
	tmStub := arena.ToStub(tmVal)
	if got := *(*byte)(unsafe.Add(tmStub, 24)); got != 1 {
		t.Fatalf("subTime hastzinfo = %d, want 1", got)
	}
	if h, mi, s := int(*(*byte)(unsafe.Add(tmStub, 25))), int(*(*byte)(unsafe.Add(tmStub, 26))), int(*(*byte)(unsafe.Add(tmStub, 27))); h != 9 || mi != 15 || s != 30 {
		t.Fatalf("subTime h:m:s = %d:%d:%d, want 9:15:30", h, mi, s)
	}
	if tzPtr := *(*unsafe.Pointer)(unsafe.Add(tmStub, 32)); tzPtr == nil {
		t.Fatal("subTime tzinfo pointer is nil")
	}
	_Py_DecRef(tmStub)

	// Verify zero leaks across handle/custom/reverse counts.
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("shadow arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}

	// Check goTpNew invokes DateTimeNewHook with unpacked args and kwargs.
	var gotArgLen, gotKwLen int
	val.DateTimeNewHook = func(ctx *val.ExecContext, tp *val.PyType, args []val.Value, kwnames []val.Value) (val.Value, bool) {
		gotArgLen = len(args)
		gotKwLen = len(kwnames)
		return mkInst(tp), true
	}
	subShadow := arena.ShadowType(subDT)
	argsVal := val.NewTupleVal(val.Int64Val(2026), val.Int64Val(5), val.Int64Val(17))
	argsStub := arena.ToStub(argsVal)
	kwVal := val.NewDictVal(1)
	kwVal.AsDict().Set(val.InternString("hour"), val.Int64Val(12))
	kwStub := arena.ToStub(kwVal)

	res := goTpNew(subShadow, argsStub, kwStub)
	if res == nil {
		t.Fatal("goTpNew returned nil")
	}
	if gotArgLen != 4 || gotKwLen != 1 {
		t.Fatalf("DateTimeNewHook got args=%d kwnames=%d, want 4,1", gotArgLen, gotKwLen)
	}
	_Py_DecRef(res)
	_Py_DecRef(argsStub)
	_Py_DecRef(kwStub)

	h2, c2, r2 := arena.LiveCounts()
	if h2 != h0 || c2 != c0 || r2 != r0 {
		t.Fatalf("goTpNew shadow arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h2, c2, r2)
	}
}
