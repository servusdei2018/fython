package val

import (
	"fmt"
	"testing"
	"unsafe"
)

// TestNewDictValExactTableLayout verifies that NewDictValExact selects the
// fused bundle layout matching the requested entry count, so no intermediate
// table growth is required.
func TestNewDictValExactTableLayout(t *testing.T) {
	cases := []struct {
		n        int
		wantMask uint32
		wantIdx  int
	}{
		{0, 0, 0},
		{1, 7, 8},
		{5, 7, 8},
		{6, 15, 16},
		{10, 15, 16},
		{11, 31, 32},
		{20, 31, 32},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("n=%d", tc.n), func(t *testing.T) {
			d := NewDictValExact(tc.n).AsDict()
			if d.mask != tc.wantMask {
				t.Fatalf("mask = %d, want %d", d.mask, tc.wantMask)
			}
			if len(d.indices) != tc.wantIdx {
				t.Fatalf("len(indices) = %d, want %d", len(d.indices), tc.wantIdx)
			}
			if d.Header.Kind != KindDict || d.Header.Type != DictType {
				t.Fatalf("header = %+v, want KindDict/DictType", d.Header)
			}
		})
	}
}

// TestNewDictValExactNoGrowth inserts exactly n entries into a dict pre-sized
// by NewDictValExact and verifies the index/dense tables never reallocate.
func TestNewDictValExactNoGrowth(t *testing.T) {
	for n := 1; n <= 32; n++ {
		d := NewDictValExact(n).AsDict()
		mask0, idxLen0, idxPtr0 := d.mask, len(d.indices), unsafe.Pointer(unsafe.SliceData(d.indices))
		cap0 := cap(d.Entries)
		var entPtr0 unsafe.Pointer
		if cap0 > 0 {
			entPtr0 = unsafe.Pointer(&d.Entries[:1][0])
		}

		for i := range n {
			d.Set(Int64Val(int64(i)), Int64Val(int64(i*10)))
		}
		if got := d.Len(); got != n {
			t.Fatalf("n=%d: Len = %d, want %d", n, got, n)
		}
		if int(d.used) != n || int(d.filled) != n {
			t.Fatalf("n=%d: used/filled = %d/%d, want %d/%d", n, d.used, d.filled, n, n)
		}
		if d.mask != mask0 || len(d.indices) != idxLen0 {
			t.Fatalf("n=%d: index table grew: mask %d->%d len %d->%d", n, mask0, d.mask, idxLen0, len(d.indices))
		}
		if unsafe.Pointer(unsafe.SliceData(d.indices)) != idxPtr0 {
			t.Fatalf("n=%d: index table reallocated", n)
		}
		if cap(d.Entries) != cap0 {
			t.Fatalf("n=%d: entries cap grew %d->%d", n, cap0, cap(d.Entries))
		}
		if cap0 > 0 && unsafe.Pointer(&d.Entries[:1][0]) != entPtr0 {
			t.Fatalf("n=%d: entries backing reallocated", n)
		}

		// Insertion order (PEP 468) preserved, values correct.
		keys := d.Keys()
		if len(keys) != n {
			t.Fatalf("n=%d: len(Keys) = %d", n, len(keys))
		}
		for i, k := range keys {
			if k.AsInt64() != int64(i) {
				t.Fatalf("n=%d: key[%d] = %d, want %d", n, i, k.AsInt64(), i)
			}
			if v, ok := d.Get(Int64Val(int64(i))); !ok || v.AsInt64() != int64(i*10) {
				t.Fatalf("n=%d: Get(%d) = (%v, %v)", n, i, v, ok)
			}
		}
	}
}

// TestNewDictValSmallMatchesExact verifies NewDictVal routes 6..20 through the
// same fused layout as NewDictValExact.
func TestNewDictValSmallMatchesExact(t *testing.T) {
	for n := 6; n <= 20; n++ {
		a := NewDictVal(n).AsDict()
		b := NewDictValExact(n).AsDict()
		if a.mask != b.mask || len(a.indices) != len(b.indices) || cap(a.Entries) != cap(b.Entries) {
			t.Fatalf("n=%d: NewDictVal layout (%d/%d/%d) != NewDictValExact (%d/%d/%d)",
				n, a.mask, len(a.indices), cap(a.Entries), b.mask, len(b.indices), cap(b.Entries))
		}
	}
}

// TestNewDictValExactDeleteReinsertOrder verifies insertion order survives a
// deletion tombstone and a re-insertion (the key moves to the end).
func TestNewDictValExactDeleteReinsertOrder(t *testing.T) {
	d := NewDictValExact(8).AsDict()
	for i := range 8 {
		d.Set(Int64Val(int64(i)), Int64Val(int64(i)))
	}
	if !d.Delete(Int64Val(3)) {
		t.Fatal("Delete(3) reported missing")
	}
	d.Set(Int64Val(3), Int64Val(99))

	want := []int64{0, 1, 2, 4, 5, 6, 7, 3}
	keys := d.Keys()
	if len(keys) != len(want) {
		t.Fatalf("len(Keys) = %d, want %d", len(keys), len(want))
	}
	for i, k := range keys {
		if k.AsInt64() != want[i] {
			t.Fatalf("key[%d] = %d, want %d (order %v)", i, k.AsInt64(), want[i], keys)
		}
	}
}

// TestNewDictValExactSplitToCombined verifies a split dict pre-sized through the
// combined path promotes to a combined table on a non-shared key insert while
// keeping existing entries and their order.
func TestNewDictValExactSplitToCombined(t *testing.T) {
	sk := &SplitDictKeys{Count: 2, Mask: 7}
	k0, k1 := InternString("x"), InternString("y")
	sk.Keys[0], sk.Keys[1] = k0, k1
	sk.Hashes[0], sk.Hashes[1] = HashValue(k0), HashValue(k1)
	for i := range 2 {
		slot := sk.Hashes[i] & sk.Mask
		for sk.Indices[slot] != 0 {
			slot = (slot + 1) & sk.Mask
		}
		sk.Indices[slot] = byte(i + dictIndexOffset)
	}
	sd := NewSplitDict(sk, []Value{Int64Val(10), Int64Val(20)}, 0)
	if !sd.IsSplit() {
		t.Fatal("expected a split dict")
	}
	// Inserting an unrelated key promotes split -> combined.
	sd.Set(InternString("z"), Int64Val(30))
	if sd.IsSplit() {
		t.Fatal("expected promotion to combined table")
	}
	if v, ok := sd.Get(k0); !ok || v.AsInt64() != 10 {
		t.Fatalf("Get(x) = (%v, %v), want (10, true)", v, ok)
	}
	if v, ok := sd.Get(k1); !ok || v.AsInt64() != 20 {
		t.Fatalf("Get(y) = (%v, %v), want (20, true)", v, ok)
	}
	if v, ok := sd.Get(InternString("z")); !ok || v.AsInt64() != 30 {
		t.Fatalf("Get(z) = (%v, %v), want (30, true)", v, ok)
	}
	if sd.Len() != 3 {
		t.Fatalf("Len = %d, want 3", sd.Len())
	}
}
