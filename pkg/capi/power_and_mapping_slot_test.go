package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestShadowTypeMappingSlotPopulation(t *testing.T) {
	// A Go class with __getitem__ gets tp_as_mapping->mp_subscript populated on its shadow type.
	cls, err := val.NewType("ShadowSubscriptTarget", []*val.PyType{val.ObjectType}, val.NewDictVal(0).AsDict())
	if err != nil {
		t.Fatalf("NewType: %v", err)
	}
	cls.Dict.Set(val.DunderGetItem, val.NewBuiltinFuncVal("__getitem__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) >= 2 {
			return args[1]
		}
		return val.NoneVal()
	}))
	populateShadowTypeCallbacks(cls)
	blk := val.ArenaShadowType(cls)
	if blk == nil {
		t.Fatal("ArenaShadowType returned nil")
	}
	mp := *(*unsafe.Pointer)(unsafe.Add(blk, 112))
	if mp == nil {
		t.Fatal("expected tp_as_mapping (offset 112) to be populated for type with __getitem__")
	}
	mpSub := *(*uintptr)(unsafe.Add(mp, 8))
	if mpSub == 0 {
		t.Fatal("expected mp_subscript (offset 8) to be non-zero")
	}

	// A Go class without __getitem__ keeps tp_as_mapping nil.
	plain, err := val.NewType("ShadowPlainTarget", []*val.PyType{val.ObjectType}, val.NewDictVal(0).AsDict())
	if err != nil {
		t.Fatalf("NewType: %v", err)
	}
	populateShadowTypeCallbacks(plain)
	plainBlk := val.ArenaShadowType(plain)
	if got := *(*unsafe.Pointer)(unsafe.Add(plainBlk, 112)); got != nil {
		t.Fatalf("expected tp_as_mapping nil for plain type, got %p", got)
	}

	// An existing C-provided tp_as_mapping must not be overwritten.
	custom, err := val.NewType("ShadowCustomMapTarget", []*val.PyType{val.ObjectType}, val.NewDictVal(0).AsDict())
	if err != nil {
		t.Fatalf("NewType: %v", err)
	}
	custom.Dict.Set(val.DunderGetItem, val.NewBuiltinFuncVal("__getitem__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		return val.NoneVal()
	}))
	customBlk := val.ArenaShadowType(custom)
	sentinel := val.ArenaAllocBytes(24)
	*(*unsafe.Pointer)(unsafe.Add(customBlk, 112)) = sentinel
	populateShadowTypeCallbacks(custom)
	if got := *(*unsafe.Pointer)(unsafe.Add(customBlk, 112)); got != sentinel {
		t.Fatalf("expected existing tp_as_mapping %p to be preserved, got %p", sentinel, got)
	}
}
