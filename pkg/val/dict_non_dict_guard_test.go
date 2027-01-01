package val

import "testing"

func TestDictUpdateFromDictAndSetIgnoreNonDictHeader(t *testing.T) {
	nativeType := MustNewType("_TestNativeDictSubclass", []*PyType{DictType}, nil)
	// Craft a KindNative object backed by a PyDict-sized struct so checkptr
	// sees a single allocation while its Header.Kind != KindDict.
	fake := &PyDict{
		Header: ObjectHeader{Kind: KindNative, Type: nativeType},
	}

	src := NewDictVal(2).AsDict()
	src.Set(InternString("a"), Int64Val(1))

	// Must return cleanly without mutating fake.
	fake.UpdateFromDict(src)
	fake.Set(InternString("b"), Int64Val(2))

	if fake.used != 0 || fake.filled != 0 || len(fake.Entries) != 0 || len(fake.indices) != 0 {
		t.Fatalf("non-dict object was mutated: used=%d filled=%d entries=%d indices=%d",
			fake.used, fake.filled, len(fake.Entries), len(fake.indices))
	}

	// Passing a non-dict source must also be a safe no-op.
	dst := NewDictVal(0).AsDict()
	dst.UpdateFromDict(fake)
	if dst.Len() != 0 {
		t.Fatalf("expected dst to remain empty when updating from non-dict, got len=%d", dst.Len())
	}
}
