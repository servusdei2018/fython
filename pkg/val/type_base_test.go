package val

import "testing"

func TestTypeBaseReflectionZeroLeak(t *testing.T) {
	arena := NewShadowArena()
	if h, c, r := arena.LiveCounts(); h != 0 || c != 0 || r != 0 {
		t.Fatalf("new arena counts = (%d,%d,%d), want zero", h, c, r)
	}

	base := MustNewType("TypeBaseBase", []*PyType{ObjectType}, nil)
	child := MustNewType("TypeBaseChild", []*PyType{base}, nil)
	left := MustNewType("TypeBaseLeft", []*PyType{ObjectType}, nil)
	right := MustNewType("TypeBaseRight", []*PyType{ObjectType}, nil)
	both := MustNewType("TypeBaseBoth", []*PyType{left, right}, nil)
	shadowDict := NewDictVal(4).AsDict()
	shadowDict.Set(strBase, InternString("class-plain"))
	shadow := MustNewType("TypeBaseShadow", []*PyType{base}, shadowDict)

	plainMeta := MustNewType("TypeBasePlainMeta", []*PyType{TypeType}, nil)
	plainMeta.Dict.Set(strBase, InternString("meta-plain"))
	withMeta, err := NewTypeWithMeta("TypeBaseWithMeta", nil, nil, plainMeta)
	if err != nil {
		t.Fatal(err)
	}
	withMetaShadowDict := NewDictVal(4).AsDict()
	withMetaShadowDict.Set(strBase, InternString("class-plain"))
	withMetaShadow, err := NewTypeWithMeta("TypeBaseWithMetaShadow", nil, withMetaShadowDict, plainMeta)
	if err != nil {
		t.Fatal(err)
	}

	dataMeta := MustNewType("TypeBaseDataMeta", []*PyType{TypeType}, nil)
	dataMeta.Dict.Set(strBase, NewPropertyVal(
		NewBuiltinFuncVal("type_base_test_meta", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			return InternString("meta-data")
		}), NoneVal(), NoneVal()))
	withDataMetaDict := NewDictVal(4).AsDict()
	withDataMetaDict.Set(strBase, InternString("class-plain"))
	withDataMeta, err := NewTypeWithMeta("TypeBaseWithDataMeta", nil, withDataMetaDict, dataMeta)
	if err != nil {
		t.Fatal(err)
	}

	ctx := &ExecContext{}
	assertBase := func(label string, cls *PyType, want *PyType) {
		t.Helper()
		got, ok := LookupAttrOptional(ctx, TypeVal(cls), strBase)
		if !ok || !got.IsType() || got.AsType() != want {
			t.Fatalf("%s.__base__ = %v, %v; want %s", label, got, ok, want.Name)
		}
	}
	assertString := func(label string, obj Value, want string) {
		t.Helper()
		got, ok := LookupAttrOptional(ctx, obj, strBase)
		if !ok || !got.StringEquals(want) {
			t.Fatalf("%s.__base__ = %v, %v; want %q", label, got, ok, want)
		}
	}

	assertBase("child", child, base)
	assertBase("multiple inheritance", both, left)
	assertBase("class-dict shadow", shadow, base)
	assertBase("type", TypeType, ObjectType)
	assertString("plain metaclass", TypeVal(withMeta), "meta-plain")
	assertString("plain metaclass with class-dict shadow", TypeVal(withMetaShadow), "class-plain")
	assertString("data metaclass", TypeVal(withDataMeta), "meta-data")
	assertString("instance class attribute", NewInstanceOfType(shadow), "class-plain")

	got, ok := LookupAttrOptional(ctx, TypeVal(ObjectType), strBase)
	if !ok || !got.IsNone() {
		t.Fatalf("object.__base__ = %v, %v; want None", got, ok)
	}
	if descr, found := TypeType.Dict.Get(strBase); !found || !descr.IsDataDescriptor() {
		t.Fatalf("type.__dict__['__base__'] is not a data descriptor: %v, %v", descr, found)
	}

	// Exercise shadow-type ownership as well as reflection. Type blocks are
	// immortal arena metadata and must not create handle/reverse-count leaks.
	shadowBlock := arena.ShadowType(child)
	if shadowBlock == nil || arena.TypeFromShadow(shadowBlock) != child {
		t.Fatal("shadow type round-trip failed")
	}
	if h, c, r := arena.LiveCounts(); h != 0 || c != 0 || r != 0 {
		t.Fatalf("arena counts after reflection and stub release = (%d,%d,%d), want zero", h, c, r)
	}
}
