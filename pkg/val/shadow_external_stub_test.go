package val

import (
	"testing"
	"unsafe"
)

func TestFromStubExternalDoesNotAliasHandleZero(t *testing.T) {
	a := NewShadowArena()
	// Seed handleTable[0] with NoneVal so any external pointer whose offset-16
	// payload happens to be 0 would falsely alias None without the arena check.
	noneStub := a.ToStub(NoneVal())
	if got := a.FromStub(noneStub); !got.IsNone() {
		t.Fatalf("FromStub(None) = %v, want None", got)
	}

	// Register a synthetic type whose shadow block lives in a.typeReverse.
	extType, err := NewType("ExternalBoolLike", []*PyType{ObjectType}, NewDictVal(0).AsDict())
	if err != nil {
		t.Fatalf("NewType: %v", err)
	}
	extTypeBlk := a.shadowTypeLocked(extType)

	// External (non-arena) PyObject* with ob_type = extTypeBlk and offset 16 = 0.
	var extObj [4]uintptr
	extObj[0] = uintptr(ImmortalRefcnt)
	extObj[1] = uintptr(extTypeBlk)
	extObj[2] = 0 // would collide with handleTable[0] before the fix

	got := a.FromStub(unsafe.Pointer(&extObj[0]))
	if got.IsNone() {
		t.Fatalf("FromStub(external obj with offset16=0) aliased NoneVal")
	}
	if got.Type() != extType {
		t.Fatalf("FromStub(external obj) type = %v, want %s", got.Type(), extType.Name)
	}
}

func TestAliasShadowStubResolvesAfterArenaCheck(t *testing.T) {
	a := NewShadowArena()
	var aliased [4]uintptr
	AliasShadowStub(a, BoolVal(false), unsafe.Pointer(&aliased[0]))
	got := a.FromStub(unsafe.Pointer(&aliased[0]))
	if !got.IsBool() || got.AsBool() {
		t.Fatalf("FromStub(aliased False) = %v, want False", got)
	}
}

func TestInstanceFirstStubInvokesShadowTypeSlotsHook(t *testing.T) {
	origHook := ShadowTypeSlotsHook
	defer func() { ShadowTypeSlotsHook = origHook }()

	var hooked []*PyType
	ShadowTypeSlotsHook = func(tp *PyType) {
		hooked = append(hooked, tp)
	}

	a := NewShadowArena()

	// ToStub path
	t1, err := NewType("InstanceFirstToStub", []*PyType{ObjectType}, NewDictVal(0).AsDict())
	if err != nil {
		t.Fatalf("NewType: %v", err)
	}
	inst1 := NewInstanceOfType(t1)
	_ = a.ToStub(inst1)
	if len(hooked) != 1 || hooked[0] != t1 {
		t.Fatalf("ToStub did not invoke ShadowTypeSlotsHook for %s: got %v", t1.Name, hooked)
	}

	// BorrowStub path
	hooked = nil
	t2, err := NewType("InstanceFirstBorrowStub", []*PyType{ObjectType}, NewDictVal(0).AsDict())
	if err != nil {
		t.Fatalf("NewType: %v", err)
	}
	inst2 := NewInstanceOfType(t2)
	_ = a.BorrowStub(inst2)
	if len(hooked) != 1 || hooked[0] != t2 {
		t.Fatalf("BorrowStub did not invoke ShadowTypeSlotsHook for %s: got %v", t2.Name, hooked)
	}
}

func TestGetItemCtxDunderFallback(t *testing.T) {
	tp, err := NewType("DunderGetItemFallback", []*PyType{ObjectType}, NewDictVal(0).AsDict())
	if err != nil {
		t.Fatalf("NewType: %v", err)
	}
	tp.Dict.Set(DunderGetItem, NewBuiltinFuncVal("__getitem__", func(ctx *ExecContext, _ Value, args []Value, _ []Value) Value {
		if len(args) >= 2 && args[1].IsInt64() {
			return Int64Val(args[1].AsInt64() * 10)
		}
		return NoneVal()
	}))
	// Explicitly clear slots to verify GetItemCtx falls back to LookupMRO(DunderGetItem).
	tp.Slots.MpSubscript = nil
	tp.Slots.SqItem = nil

	inst := NewInstanceOfType(tp)
	ctx := &ExecContext{}
	got := GetItemCtx(ctx, inst, Int64Val(7))
	if !got.IsInt64() || got.AsInt64() != 70 {
		t.Fatalf("GetItemCtx fallback = %v, want 70", got)
	}
}
