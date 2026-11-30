package val

import (
	"sync"
	"testing"
)

// TestInstCtorMetaBuiltAndReused verifies that NewInstanceOfType resolves and
// caches a construction record on the first call and reuses the same record on
// subsequent calls while the type version is unchanged.
func TestInstCtorMetaBuiltAndReused(t *testing.T) {
	cls := MustNewType("CtorReuse", []*PyType{ObjectType}, nil)

	v := NewInstanceOfType(cls)
	if !v.IsInstance() {
		t.Fatalf("NewInstanceOfType returned kind %v, want KindInstance", v.Kind())
	}
	m := cls.ctor.Load()
	if m == nil {
		t.Fatal("expected construction record to be cached after NewInstanceOfType")
	}
	if m.version != cls.Version() {
		t.Fatalf("cached record version %d != cls.Version() %d", m.version, cls.Version())
	}
	if inst := v.AsInstance(); inst.Header.Type != cls {
		t.Fatalf("instance type = %v, want cls", inst.Header.Type)
	}

	// A second construction must reuse the identical cached record.
	_ = NewInstanceOfType(cls)
	if got := cls.ctor.Load(); got != m {
		t.Fatal("construction record was rebuilt despite an unchanged type version")
	}
}

// TestInstCtorMetaLikelyCapGrowthRebuild verifies that the cached record is
// rebuilt (without a version bump) once dynamic attribute growth raises
// likelySlotCap past the cached slotCap, preserving adaptive sizing.
func TestInstCtorMetaLikelyCapGrowthRebuild(t *testing.T) {
	cls := MustNewType("CtorGrowth", []*PyType{ObjectType}, nil)

	inst := NewInstanceOfType(cls).AsInstance()
	first := cls.ctor.Load()
	if first == nil {
		t.Fatal("expected cached record")
	}

	// Dynamic classes start with no RootShape slots; adding four attributes
	// must monotonically raise likelySlotCap to at least 4.
	inst.SetAttr(InternString("a"), Int64Val(1))
	inst.SetAttr(InternString("b"), Int64Val(2))
	inst.SetAttr(InternString("c"), Int64Val(3))
	inst.SetAttr(InternString("d"), Int64Val(4))
	if got := cls.likelySlotCap.Load(); got < 4 {
		t.Fatalf("likelySlotCap after 4 attrs = %d, want >= 4", got)
	}

	// Next construction must observe the grown cap and rebuild the record.
	growth := NewInstanceOfType(cls).AsInstance()
	if cls.ctor.Load() == first {
		t.Fatal("cached record not rebuilt after likelySlotCap growth")
	}
	if got := int(cls.ctor.Load().slotCap); got < 4 {
		t.Fatalf("rebuilt record slotCap = %d, want >= 4", got)
	}
	if cap(growth.Slots) < 4 {
		t.Fatalf("grown instance cap(Slots) = %d, want >= 4", cap(growth.Slots))
	}
}

// TestInstCtorMetaVersionInvalidation verifies that InvalidateVersion (class
// dict / MRO / __slots__ / __new__ mutation) forces a record rebuild, including
// transitively for subclasses.
func TestInstCtorMetaVersionInvalidation(t *testing.T) {
	base := MustNewType("CtorInvBase", []*PyType{ObjectType}, nil)
	sub := MustNewType("CtorInvSub", []*PyType{base}, nil)

	_ = NewInstanceOfType(base)
	_ = NewInstanceOfType(sub)
	baseFirst := base.ctor.Load()
	subFirst := sub.ctor.Load()

	base.InvalidateVersion()

	_ = NewInstanceOfType(base)
	_ = NewInstanceOfType(sub)
	baseSecond := base.ctor.Load()
	subSecond := sub.ctor.Load()

	if baseSecond.version == baseFirst.version {
		t.Fatal("base record not rebuilt after InvalidateVersion")
	}
	if baseSecond.version != base.Version() {
		t.Fatalf("base record version %d != %d", baseSecond.version, base.Version())
	}
	if subSecond.version == subFirst.version {
		t.Fatal("subclass record not invalidated transitively by base.InvalidateVersion")
	}
}

// TestInstCtorMetaShapeChangeReflected verifies that appending a RootShape
// slot and re-invalidating makes the next construction allocate the wider slot
// layout, and that the cached record tracks the new shape.
func TestInstCtorMetaShapeChangeReflected(t *testing.T) {
	cls := MustNewType("CtorShapeChange", []*PyType{ObjectType}, nil)

	inst := NewInstanceOfType(cls).AsInstance()
	if len(inst.Slots) != 0 {
		t.Fatalf("initial len(Slots) = %d, want 0", len(inst.Slots))
	}

	cls.RootShape = cls.RootShape.Transition(InternString("added"))
	cls.InvalidateVersion()

	wide := NewInstanceOfType(cls).AsInstance()
	if got, want := len(wide.Slots), len(cls.RootShape.Attrs); got != want {
		t.Fatalf("len(Slots) after shape change = %d, want %d", got, want)
	}
	if wide.Shape != cls.RootShape {
		t.Fatal("instance Shape does not match the updated RootShape")
	}
}

func primSubCases() []struct {
	name string
	base *PyType
	prim Value
	flag uint32
} {
	return []struct {
		name string
		base *PyType
		prim Value
		flag uint32
	}{
		{"Str", StrType, NewStringVal("s"), FlagIsStrSub},
		{"Int", IntType, Int64Val(7), FlagIsIntSub},
		{"Float", FloatType, Float64Val(2.5), 0},
		{"Tuple", TupleType, NewTupleVal(Int64Val(1)), FlagIsTupleSub},
		{"Bytes", BytesType, NewBytesVal([]byte("b")), FlagIsBytesSub},
	}
}

// TestInstCtorPrimSubclassOneslot exercises the n==1 primitive-subclass fill
// path for str/int/float/tuple/bytes subclasses and confirms the primitive is
// stored verbatim at slot 0 with no trailing Unbound fill.
func TestInstCtorPrimSubclassOneslot(t *testing.T) {
	for _, tc := range primSubCases() {
		t.Run(tc.name, func(t *testing.T) {
			cls := MustNewType(tc.name+"SubOne", []*PyType{tc.base}, nil)
			if tc.flag != 0 && cls.Flags&tc.flag == 0 {
				t.Fatalf("%s subclass missing flag %#x", tc.name, tc.flag)
			}
			v := newPrimSubInstance(cls, tc.prim)
			inst := v.AsInstance()
			if inst.Header.Type != cls {
				t.Fatalf("instance type = %v, want cls", inst.Header.Type)
			}
			if len(inst.Slots) != 1 || cap(inst.Slots) != 1 {
				t.Fatalf("len/cap(Slots) = %d/%d, want 1/1", len(inst.Slots), cap(inst.Slots))
			}
			if inst.Slots[0] != tc.prim {
				t.Fatalf("Slots[0] = %v, want the primitive verbatim", inst.Slots[0])
			}
			// A second construction must reuse the cached record.
			m := cls.ctor.Load()
			_ = newPrimSubInstance(cls, tc.prim)
			if cls.ctor.Load() != m {
				t.Fatalf("%s: construction record rebuilt with unchanged version", tc.name)
			}
		})
	}
}

// TestInstCtorPrimSubclassSlottedSlots verifies primitive subclasses carrying
// __slots__ initialize slot 0 with the primitive and slots 1..n-1 with
// UnboundVal, and that the cached record reports the exact root slot count.
func TestInstCtorPrimSubclassSlottedSlots(t *testing.T) {
	for _, tc := range primSubCases() {
		t.Run(tc.name, func(t *testing.T) {
			dict := NewDictVal(2).AsDict()
			dict.Set(DunderSlots, NewTupleVal(InternString("a"), InternString("b")))
			cls := MustNewType(tc.name+"SubSlots", []*PyType{tc.base}, dict)

			// Force resolution through the primitive-subclass path.
			_ = newPrimSubInstance(cls, tc.prim)
			m := cls.ctor.Load()
			if m == nil {
				t.Fatal("expected construction record to be cached")
			}
			n := max(int(m.rootN), 1)

			inst := newPrimSubInstance(cls, tc.prim).AsInstance()
			if len(inst.Slots) != n || cap(inst.Slots) != n {
				t.Fatalf("len/cap(Slots) = %d/%d, want %d/%d", len(inst.Slots), cap(inst.Slots), n, n)
			}
			if inst.Slots[0] != tc.prim {
				t.Fatalf("Slots[0] = %v, want the primitive", inst.Slots[0])
			}
			for i := 1; i < n; i++ {
				if !inst.Slots[i].IsUnbound() {
					t.Fatalf("Slots[%d] = %v, want UnboundVal", i, inst.Slots[i])
				}
			}
		})
	}
}

// TestInstCtorMetaConcurrentBuild stresses concurrent first-time resolution so
// the atomic record store stays race-free under -race.
func TestInstCtorMetaConcurrentBuild(t *testing.T) {
	cls := MustNewType("CtorConcurrent", []*PyType{ObjectType}, nil)
	SetMultiThreaded(true)
	defer SetMultiThreaded(false)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				inst := NewInstanceOfType(cls).AsInstance()
				inst.SetAttr(InternString("x"), Int64Val(1))
			}
		})
	}
	wg.Wait()

	m := cls.ctor.Load()
	if m == nil || m.version != cls.Version() {
		t.Fatalf("expected a valid cached record, got %+v", m)
	}
	if int(m.slotCap) < int(cls.likelySlotCap.Load()) && m.flags&FlagForbidDynamicAttrs == 0 {
		t.Fatalf("cached slotCap %d below likelySlotCap %d", m.slotCap, cls.likelySlotCap.Load())
	}
}
