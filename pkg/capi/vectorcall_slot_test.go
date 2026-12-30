//go:build cgo

package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

type testVecMemberDef struct {
	name   unsafe.Pointer
	typ    int32
	pad    int32
	offset int64
	flags  int32
	pad2   int32
	doc    unsafe.Pointer
}

type testVecTypeSlot struct {
	slot  int32
	pad   int32
	pfunc unsafe.Pointer
}

type testVecTypeSpec struct {
	name      unsafe.Pointer
	basicsize int32
	itemsize  int32
	flags     uint32
	pad       uint32
	slots     unsafe.Pointer
}

func TestHeapTypeVectorcallSlotOrderAndDirectCall(t *testing.T) {
	EnableGIL()
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()
	PyErr_Clear()

	const (
		vecObjOffset = int64(16)
		vecBaseOff   = int64(24)
		vecObjSize   = int32(32)
		pyTPySSizeT  = int32(19)
		pyReadOnly   = int32(1)
	)

	vcCB := dynload.NewCallback(func(self unsafe.Pointer, args unsafe.Pointer, nargsf uintptr, kwnames unsafe.Pointer) unsafe.Pointer {
		base := *(*int64)(unsafe.Add(self, int(vecBaseOff)))
		const vectorcallFlag = uintptr(1) << (unsafe.Sizeof(uintptr(0))*8 - 1)
		nargs := int64(nargsf &^ vectorcallFlag)
		total := base
		for i := range nargs {
			arg := *(*unsafe.Pointer)(unsafe.Add(args, int(i)*int(unsafe.Sizeof(uintptr(0)))))
			x := PyLong_AsLong(arg)
			if x == -1 && PyErr_Occurred() != nil {
				return nil
			}
			total += x
		}
		if kwnames != nil {
			nkw := PyTuple_Size(kwnames)
			for i := range nkw {
				nameObj := PyTuple_GetItem(kwnames, i)
				nv := val.ArenaFromStub(nameObj)
				if nv.Type() != val.StrType || nv.AsString() != "offset" {
					pyErrSetTypeError("unexpected keyword argument")
					return nil
				}
				kwArg := *(*unsafe.Pointer)(unsafe.Add(args, int(nargs+i)*int(unsafe.Sizeof(uintptr(0)))))
				x := PyLong_AsLong(kwArg)
				if x == -1 && PyErr_Occurred() != nil {
					return nil
				}
				total += x
			}
		}
		return PyLong_FromLong(total)
	})

	prevVCAddr := vectorcallCallAddr
	// Use a deterministic non-zero address sentinel representing PyVectorcall_Call.
	sentinel := vcCB + 0x1000
	vectorcallCallAddr = sentinel
	defer func() { vectorcallCallAddr = prevVCAddr }()

	typeErrShadow := val.ArenaShadowType(val.TypeErrorType)
	memberName := []byte("__vectorcalloffset__\x00")
	members := [2]testVecMemberDef{
		{
			name:   unsafe.Pointer(&memberName[0]),
			typ:    pyTPySSizeT,
			offset: vecObjOffset,
			flags:  pyReadOnly,
		},
	}

	cases := []struct {
		name      string
		typeName  string
		callFirst bool
	}{
		{name: "tp_call_before_tp_members", typeName: "test_vec.CallFirst\x00", callFirst: true},
		{name: "tp_members_before_tp_call", typeName: "test_vec.MembersFirst\x00", callFirst: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			PyErr_Clear()
			ctx.ClearException()
			nameBytes := []byte(tc.typeName)
			var slots [3]testVecTypeSlot
			if tc.callFirst {
				slots[0] = testVecTypeSlot{slot: slot_tp_call, pfunc: cAddrPtr(sentinel)}
				slots[1] = testVecTypeSlot{slot: slot_tp_members, pfunc: unsafe.Pointer(&members[0])}
			} else {
				slots[0] = testVecTypeSlot{slot: slot_tp_members, pfunc: unsafe.Pointer(&members[0])}
				slots[1] = testVecTypeSlot{slot: slot_tp_call, pfunc: cAddrPtr(sentinel)}
			}
			spec := testVecTypeSpec{
				name:      unsafe.Pointer(&nameBytes[0]),
				basicsize: vecObjSize,
				flags:     (1 << 10) | (1 << 11),
				slots:     unsafe.Pointer(&slots[0]),
			}

			typeStub := PyType_FromSpec(unsafe.Pointer(&spec))
			if typeStub == nil {
				t.Fatalf("PyType_FromSpec failed")
			}
			if gotOff := *(*int64)(unsafe.Add(typeStub, 56)); gotOff != vecObjOffset {
				t.Fatalf("shadow tp_vectorcall_offset = %d, want %d", gotOff, vecObjOffset)
			}
			// Mirror sentinel into shadow tp_call (@128) to exercise the direct
			// PyVectorcall_Call NULL-pointer recursion guard.
			*(*uintptr)(unsafe.Add(typeStub, 128)) = sentinel

			gt := val.ArenaTypeFromShadow(typeStub)
			if gt == nil {
				t.Fatalf("ArenaTypeFromShadow returned nil")
			}
			if gt.Slots.TpCall == nil {
				t.Fatalf("expected TpCall slot on %s", gt.Name)
			}

			// Pre-intern keyword string and warm up permanent immortal/small-int stubs before snapshotting arena counts.
			offsetKey := val.InternString("offset")
			if warm := PyLong_FromLong(0); warm != nil {
				_Py_DecRef(warm)
			}
			for i := int64(1); i <= 6; i++ {
				_ = val.ArenaBorrowStub(val.Int64Val(i))
			}
			arena := val.GetDefaultArena()
			h0, c0, r0 := arena.LiveCounts()

			inst := val.NewCInstanceVal(gt)
			instStub := val.ArenaToStub(inst)
			*(*uintptr)(unsafe.Add(instStub, int(vecObjOffset))) = vcCB
			*(*int64)(unsafe.Add(instStub, int(vecBaseOff))) = 10

			// 1) TpCall with positional + keyword args: 10 + 1 + 2 + 3 = 16.
			got := gt.Slots.TpCall(
				ctx,
				inst,
				[]val.Value{val.Int64Val(1), val.Int64Val(2), val.Int64Val(3)},
				[]val.Value{offsetKey},
			)
			if ctx.HasException() {
				excArgs, _ := ctx.ActiveException.AsInstance().GetAttr(val.InternString("args"))
				t.Fatalf("TpCall raised unexpected exception: %v args=%v instStub=%p borrow=%p vcPtr=%p", ctx.ActiveException, excArgs, instStub, val.ArenaBorrowStub(inst), *(*unsafe.Pointer)(unsafe.Add(val.ArenaBorrowStub(inst), int(vecObjOffset))))
			}
			if !got.IsInt64() || got.AsInt64() != 16 {
				t.Fatalf("TpCall result = %v, want 16", got)
			}

			// 2) Direct PyVectorcall_Call with positional + keyword args: 10 + 4 + 5 + 6 = 25.
			tupStub := val.ArenaToStub(val.NewTupleVal(val.Int64Val(4), val.Int64Val(5)))
			kwDict := val.NewDictVal(1).AsDict()
			kwDict.Set(offsetKey, val.Int64Val(6))
			kwStub := val.ArenaToStub(val.DictVal(kwDict))
			res := PyVectorcall_Call(instStub, tupStub, kwStub)
			_Py_DecRef(tupStub)
			_Py_DecRef(kwStub)
			if res == nil {
				t.Fatalf("PyVectorcall_Call returned NULL")
			}
			if gotLong := PyLong_AsLong(res); gotLong != 25 {
				_Py_DecRef(res)
				t.Fatalf("PyVectorcall_Call result = %d, want 25", gotLong)
			}
			_Py_DecRef(res)

			// 3) NULL instance vectorcall pointer raises TypeError instead of recursing.
			*(*uintptr)(unsafe.Add(instStub, int(vecObjOffset))) = 0
			ctx.ClearException()
			PyErr_Clear()
			_ = gt.Slots.TpCall(ctx, inst, []val.Value{val.Int64Val(1)}, nil)
			if !ctx.HasException() {
				t.Fatalf("expected TypeError from TpCall with NULL vectorcall pointer")
			}
			if ctx.ActiveException.Type() != val.TypeErrorType {
				t.Fatalf("TpCall exception type = %s, want TypeError", ctx.ActiveException.Type().Name)
			}
			ctx.ClearException()
			PyErr_Clear()

			if nullRes := PyVectorcall_Call(instStub, nil, nil); nullRes != nil {
				_Py_DecRef(nullRes)
				t.Fatalf("expected NULL from PyVectorcall_Call with NULL vectorcall pointer")
			}
			if PyErr_Occurred() != typeErrShadow {
				t.Fatalf("PyVectorcall_Call exception = %p, want TypeError shadow %p", PyErr_Occurred(), typeErrShadow)
			}
			PyErr_Clear()
			ctx.ClearException()

			_Py_DecRef(instStub)
			h1, c1, r1 := arena.LiveCounts()
			if h1 != h0 || c1 != c0 || r1 != r0 {
				t.Fatalf("arena counts changed: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
			}
		})
	}
}
