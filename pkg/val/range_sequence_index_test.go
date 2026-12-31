package val

import "testing"

func newCustomIndexObj(idx Value) Value {
	tp := MustNewType("CustomIdx", []*PyType{ObjectType}, nil)
	tp.Dict.Set(InternString("__index__"), NewBuiltinFuncVal("__index__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		return idx
	}))
	tp.InvalidateVersion()
	inst := NewInstanceVal(tp.RootShape)
	inst.HeaderPtr().Type = tp
	return inst
}

func TestSequenceSubscriptIndexProtocol(t *testing.T) {
	ctx := &ExecContext{}

	idx1 := newCustomIndexObj(Int64Val(1))
	idxNeg1 := newCustomIndexObj(Int64Val(-1))
	idxBad := newCustomIndexObj(NewStringVal("oops"))

	tup := NewTupleVal(NewStringVal("a"), NewStringVal("b"), NewStringVal("c"))
	if got := tupleMpSubscript(ctx, tup, idx1); !got.IsAnyString() || got.AsString() != "b" {
		t.Fatalf("tuple[__index__(1)] = %v (exc=%s), want b", got, PyStr(ctx, ctx.ActiveException))
	}
	if got := tupleMpSubscript(ctx, tup, idxNeg1); !got.IsAnyString() || got.AsString() != "c" {
		t.Fatalf("tuple[__index__(-1)] = %v, want c", got)
	}
	if got := tupleMpSubscript(ctx, tup, BoolVal(true)); !got.IsAnyString() || got.AsString() != "b" {
		t.Fatalf("tuple[True] = %v, want b", got)
	}

	lst := NewListVal(Int64Val(10), Int64Val(20), Int64Val(30))
	if got := listMpSubscript(ctx, lst, idx1); !got.IsInt64() || got.AsInt64() != 20 {
		t.Fatalf("list[__index__(1)] = %v, want 20", got)
	}
	listMpAssSubscript(ctx, lst, idx1, Int64Val(99))
	if got := listMpSubscript(ctx, lst, Int64Val(1)); !got.IsInt64() || got.AsInt64() != 99 {
		t.Fatalf("list[1] after __index__ assign = %v, want 99", got)
	}

	sv := NewStringVal("xyz")
	if got := strMpSubscript(ctx, sv, idx1); !got.IsAnyString() || got.AsString() != "y" {
		t.Fatalf("str[__index__(1)] = %v, want y", got)
	}

	bv := NewBytesVal([]byte{5, 6, 7})
	if got := bytesMpSubscript(ctx, bv, idx1); !got.IsInt64() || got.AsInt64() != 6 {
		t.Fatalf("bytes[__index__(1)] = %v, want 6", got)
	}

	bav := NewByteArrayVal([]byte{8, 9, 10})
	if got := byteArrayMpSubscript(ctx, bav, idx1); !got.IsInt64() || got.AsInt64() != 9 {
		t.Fatalf("bytearray[__index__(1)] = %v, want 9", got)
	}

	_ = tupleMpSubscript(ctx, tup, idxBad)
	if !ctx.HasException() {
		t.Fatalf("expected TypeError for non-int __index__ return")
	}
	ctx.ClearException()

	_ = listMpSubscript(ctx, lst, NewStringVal("bad"))
	if !ctx.HasException() {
		t.Fatalf("expected TypeError for str index on list")
	}
	ctx.ClearException()
}

func TestRangeIndexAndCount(t *testing.T) {
	ctx := &ExecContext{}
	indexFn, ok := RangeType.Dict.Get(InternString("index"))
	if !ok {
		t.Fatalf("range.index missing from RangeType.Dict")
	}
	countFn, ok := RangeType.Dict.Get(InternString("count"))
	if !ok {
		t.Fatalf("range.count missing from RangeType.Dict")
	}

	rPos := NewHeapRangeVal(2, 10, 2) // [2, 4, 6, 8]
	got := ctx.Invoke2(indexFn, rPos, Int64Val(6))
	if ctx.HasException() || !got.IsInt64() || got.AsInt64() != 2 {
		t.Fatalf("range(2,10,2).index(6) = %v (exc=%v), want 2", got, ctx.HasException())
	}
	gotFloat := ctx.Invoke2(indexFn, rPos, Float64Val(4.0))
	if ctx.HasException() || !gotFloat.IsInt64() || gotFloat.AsInt64() != 1 {
		t.Fatalf("range(2,10,2).index(4.0) = %v (exc=%v), want 1", gotFloat, ctx.HasException())
	}

	rNeg := NewHeapRangeVal(10, 0, -2) // [10, 8, 6, 4, 2]
	gotNeg := ctx.Invoke2(indexFn, rNeg, Int64Val(4))
	if ctx.HasException() || !gotNeg.IsInt64() || gotNeg.AsInt64() != 3 {
		t.Fatalf("range(10,0,-2).index(4) = %v (exc=%v), want 3", gotNeg, ctx.HasException())
	}

	rFast := RangeVal(0, 5)
	gotFast := ctx.Invoke2(indexFn, rFast, Int64Val(3))
	if ctx.HasException() || !gotFast.IsInt64() || gotFast.AsInt64() != 3 {
		t.Fatalf("range(0,5).index(3) = %v (exc=%v), want 3", gotFast, ctx.HasException())
	}

	// Out of range raises ValueError
	_ = ctx.Invoke2(indexFn, rPos, Int64Val(5))
	if !ctx.HasException() {
		t.Fatalf("expected ValueError for 5 not in range(2,10,2)")
	}
	ctx.ClearException()

	// Optional start/stop window
	_ = indexFn.Type().Slots.TpCall(ctx, indexFn, []Value{rPos, Int64Val(2), Int64Val(1)}, nil)
	if !ctx.HasException() {
		t.Fatalf("expected ValueError for 2 not in range(2,10,2)[1:]")
	}
	ctx.ClearException()

	// count
	if c := ctx.Invoke2(countFn, rPos, Int64Val(6)); !c.IsInt64() || c.AsInt64() != 1 {
		t.Fatalf("range(2,10,2).count(6) = %v, want 1", c)
	}
	if c := ctx.Invoke2(countFn, rPos, Int64Val(5)); !c.IsInt64() || c.AsInt64() != 0 {
		t.Fatalf("range(2,10,2).count(5) = %v, want 0", c)
	}
	if c := ctx.Invoke2(countFn, rFast, BoolVal(true)); !c.IsInt64() || c.AsInt64() != 1 {
		t.Fatalf("range(0,5).count(True) = %v, want 1", c)
	}
}
