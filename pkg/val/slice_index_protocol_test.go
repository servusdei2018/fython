package val

import (
	"testing"
)

func TestSliceIndicesIndexProtocolZeroLeak(t *testing.T) {
	arena := GetDefaultArena()
	_ = ArenaBorrowStub(NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	ctx := &ExecContext{}
	idx0 := newCustomIndexObj(Int64Val(0))
	idx2 := newCustomIndexObj(Int64Val(2))
	idxNeg1 := newCustomIndexObj(Int64Val(-1))
	idxBad := newCustomIndexObj(NewStringVal("bad"))

	start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, idx0, idx2, NoneVal(), 5)
	if err != nil || start != 0 || stop != 2 || step != 1 || sliceLen != 2 {
		t.Fatalf("NormalizeSliceIndicesCtx(0, 2, None, 5) = (%d,%d,%d,%d,%v)", start, stop, step, sliceLen, err)
	}

	start, stop, step, sliceLen, err = NormalizeSliceIndicesCtx(ctx, idxNeg1, NoneVal(), NoneVal(), 5)
	if err != nil || start != 4 || stop != 5 || step != 1 || sliceLen != 1 {
		t.Fatalf("NormalizeSliceIndicesCtx(-1, None, None, 5) = (%d,%d,%d,%d,%v)", start, stop, step, sliceLen, err)
	}

	lst := NewListVal(Int64Val(10), Int64Val(20), Int64Val(30))
	sl := NewSliceVal(idx0, idx2, NoneVal())
	sub := listMpSubscript(ctx, lst, sl)
	if ctx.HasException() || !sub.IsList() || len(sub.AsList().Items) != 2 ||
		sub.AsList().Items[0].AsInt64() != 10 || sub.AsList().Items[1].AsInt64() != 20 {
		t.Fatalf("list[slice(IntLike(0), IntLike(2))] failed: sub=%v exc=%v", sub, ctx.HasException())
	}

	if _, _, _, _, err := NormalizeSliceIndicesCtx(ctx, idxBad, idx2, NoneVal(), 5); err == nil {
		t.Fatalf("expected error for non-int __index__ return")
	}

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
