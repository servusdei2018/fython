package capi

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestTypeSpecSlotTpGetattroGenericAndReentryZeroLeak(t *testing.T) {
	shim := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// 1. Spec with Py_tp_getattro == PyObject_GenericGetAttr must not install
	// a recursive C TpGetAttr wrapper; attribute lookup works via ObjectType's slot.
	if genericGetAttrAddr != 0 {
		gtGeneric := val.MustNewType("SpecGenericGetAttr", []*val.PyType{val.ObjectType}, nil)
		applySlotsToType(gtGeneric, []typeSlotEntry{
			{id: slot_tp_getattro, pfunc: cAddrPtr(genericGetAttrAddr)},
		})
		inst := val.NewInstanceOfType(gtGeneric)
		inst.AsInstance().SetAttr(val.InternString("ping"), val.NewStringVal("pong"))
		ctx := &val.ExecContext{}
		got := val.GetAttrCtx(ctx, inst, val.InternString("ping"))
		if ctx.HasException() {
			t.Fatalf("unexpected exception on generic getattro: %v", ctx.ActiveException)
		}
		if !got.IsAnyString() || got.AsString() != "pong" {
			t.Fatalf("generic getattro got %v, want 'pong'", got)
		}
	}

	// 2. Spec with Py_tp_getattro == PyObject_GetAttr (re-entrant) must push
	// activeGetAttrStack and fall back to val.ObjectGetAttr instead of recursing.
	if symAddr, err := dynload.Sym(shim, "PyObject_GetAttr"); err == nil && symAddr != 0 {
		gt := val.MustNewType("SpecReentryGetAttr", []*val.PyType{val.ObjectType}, nil)
		applySlotsToType(gt, []typeSlotEntry{
			{id: slot_tp_getattro, pfunc: cAddrPtr(symAddr)},
		})
		if gt.Slots.TpGetAttr == nil {
			t.Fatalf("expected TpGetAttr != nil for non-generic slot_tp_getattro")
		}
		inst := val.NewInstanceOfType(gt)
		pi := inst.AsInstance()
		pi.SetAttr(val.InternString("ping"), val.NewStringVal("pong"))

		ctx := &val.ExecContext{}
		got := val.GetAttrCtx(ctx, inst, val.InternString("ping"))
		if ctx.HasException() {
			t.Fatalf("unexpected exception: %v", ctx.ActiveException)
		}
		if !got.IsAnyString() || got.AsString() != "pong" {
			t.Fatalf("got %v, want 'pong'", got)
		}
	}

	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
