package vm

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestDateTimeBaseBasicsizeLayout locks the CPython 3.15.3 base tp_basicsize
// values exposed to C extensions (e.g. Cython's datetime type import check)
// while ensuring Go payload types stay shape-backed rather than C-extension
// instances.
func TestDateTimeBaseBasicsizeLayout(t *testing.T) {
	initDatetimeTypes()

	cases := []struct {
		name string
		tp   *val.PyType
		size int
	}{
		{"tzinfo", tzinfoType, 16},
		{"timezone", timezoneType, 32},
		{"date", dateType, 32},
		{"time", timeType, 40},
		{"timedelta", timedeltaType, 40},
		{"datetime", datetimeType, 48},
	}
	arena := val.NewShadowArena()
	if h, c, r := arena.LiveCounts(); h != 0 || c != 0 || r != 0 {
		t.Fatalf("new arena LiveCounts = (%d, %d, %d), want zero", h, c, r)
	}
	for _, tc := range cases {
		if tc.tp.Basicsize != tc.size {
			t.Fatalf("%s Basicsize = %d, want %d", tc.name, tc.tp.Basicsize, tc.size)
		}
		if tc.tp.Flags&val.FlagHasCExtBase != 0 {
			t.Fatalf("%s payload type wrongly marked FlagHasCExtBase", tc.name)
		}
		if got, ok := val.ExplicitTypeBasicsize(tc.tp); !ok || got != tc.size {
			t.Fatalf("%s ExplicitTypeBasicsize = (%d, %v), want (%d, true)", tc.name, got, ok, tc.size)
		}
		blk := arena.ShadowType(tc.tp)
		if blk == nil {
			t.Fatalf("%s ShadowType returned nil", tc.name)
		}
		if got := *(*int64)(unsafe.Add(blk, 32)); got != int64(tc.size) {
			t.Fatalf("%s shadow tp_basicsize = %d, want %d", tc.name, got, tc.size)
		}
	}

	// Plain Python subclasses inherit the payload allocator and keep resolving
	// through the shadow layout, but must not become C-extension bases.
	for _, tc := range cases {
		sub := val.MustNewType(tc.name+"Sub", []*val.PyType{tc.tp}, nil)
		if tc.tp.InstanceAlloc != nil && sub.InstanceAlloc == nil {
			t.Fatalf("%s subclass did not inherit InstanceAlloc", tc.name)
		}
		if sub.Flags&val.FlagHasCExtBase != 0 {
			t.Fatalf("%s subclass wrongly marked FlagHasCExtBase", tc.name)
		}
		if got, ok := val.ExplicitTypeBasicsize(sub); !ok || got != tc.size {
			t.Fatalf("%s subclass ExplicitTypeBasicsize = (%d, %v), want (%d, true)", tc.name, got, ok, tc.size)
		}
	}

	if h, c, r := arena.LiveCounts(); h != 0 || c != 0 || r != 0 {
		t.Fatalf("arena LiveCounts after layout checks = (%d, %d, %d), want zero", h, c, r)
	}
}
