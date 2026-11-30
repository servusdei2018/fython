package vm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestGeneratorStackPoolTierRoundTrip verifies that every tier in genStackSizes
// (64/256/512/1024/2048) is served as an exact len==cap slice, that releasing it
// zeroes every slot, and that the recycled slice is handed back for the same
// tier. It also checks that a request above the largest tier falls back to a
// plain allocation with the untiered class marker.
func TestGeneratorStackPoolTierRoundTrip(t *testing.T) {
	prev := val.MultiThreadedFlag.Load()
	val.MultiThreadedFlag.Store(false)
	defer val.MultiThreadedFlag.Store(prev)

	vm := NewVM()
	for cls, sz := range genStackSizes {
		s, gotCls := vm.acquireGeneratorStack(sz)
		if len(s) != sz || cap(s) != sz {
			t.Fatalf("tier %d: acquired len=%d cap=%d, want %d", sz, len(s), cap(s), sz)
		}
		if int(gotCls) != cls {
			t.Fatalf("tier %d: class %d, want %d", sz, gotCls, cls)
		}
		for i := range s {
			s[i] = val.NewStringVal("poison")
		}
		vm.releaseStackSlice(s)

		s2, gotCls2 := vm.acquireGeneratorStack(sz)
		if int(gotCls2) != cls || len(s2) != sz || cap(s2) != sz {
			t.Fatalf("tier %d: reacquire class=%d len=%d cap=%d", sz, gotCls2, len(s2), cap(s2))
		}
		if &s2[0] != &s[0] {
			t.Fatalf("tier %d: pooled slice was not reused", sz)
		}
		for i := range s2 {
			if s2[i] != (val.Value{}) {
				t.Fatalf("tier %d: slot %d not cleared on release: %v", sz, i, s2[i])
			}
		}
		vm.releaseStackSlice(s2)
	}

	largest := genStackSizes[len(genStackSizes)-1]
	s, cls := vm.acquireGeneratorStack(largest + 1)
	if cls != 255 || len(s) != largest+1 {
		t.Fatalf("oversized acquire: class=%d len=%d, want class=255 len=%d", cls, len(s), largest+1)
	}
}

func simpleHookCodeObject(numLocals int) *CodeObject {
	co := &CodeObject{
		NumLocals: numLocals,
		NumParams: 0,
		Consts:    []val.Value{val.Int64Val(7)},
		Code: []uint32{
			Encode(OP_LOAD_CONST, 0, 0),
			Encode(OP_RETURN, 0, 0),
		},
	}
	co.Init()
	return co
}

// TestCallSimpleFuncFromHookPooledGrowthTiers drives the non-VM stack growth in
// callSimpleFuncFromHook across the 512 and 1024 pooled tiers and confirms the
// overflow path above 1024 still falls back to ensureStack.
func TestCallSimpleFuncFromHookPooledGrowthTiers(t *testing.T) {
	prev := val.MultiThreadedFlag.Load()
	val.MultiThreadedFlag.Store(false)
	defer val.MultiThreadedFlag.Store(prev)

	cases := []struct {
		numLocals int
		wantTier  int // 0 means "not a pooled tier; must exceed 1024"
	}{
		{numLocals: 200, wantTier: 512},
		{numLocals: 800, wantTier: 1024},
		{numLocals: 1500, wantTier: 0},
	}
	for _, c := range cases {
		vm := NewVM()
		co := simpleHookCodeObject(c.numLocals)
		ctx := &vm.execCtx
		ctx.Stack = make([]val.Value, 64) // a non-VM stack
		vm.stack = make([]val.Value, 64)  // distinct backing array -> wasVMStack false

		res := vm.callSimpleFuncFromHook(ctx, co, nil, 0, 0)
		if !res.IsInt64() || res.AsInt64() != 7 {
			t.Fatalf("numLocals=%d: result=%v, want 7", c.numLocals, res)
		}
		got := len(ctx.Stack)
		if c.wantTier != 0 {
			if got != c.wantTier {
				t.Fatalf("numLocals=%d: stack len=%d, want pooled tier %d", c.numLocals, got, c.wantTier)
			}
		} else if got <= 1024 {
			t.Fatalf("numLocals=%d: stack len=%d, want >1024 fallback", c.numLocals, got)
		}
	}
}
