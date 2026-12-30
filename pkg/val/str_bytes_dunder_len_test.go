package val

import "testing"

func TestStrAndBytesDunderLen(t *testing.T) {
	ctx := &ExecContext{}

	strLenFn, ok := StrType.Dict.Get(DunderLen)
	if !ok {
		t.Fatal("StrType.Dict missing __len__")
	}
	got := ctx.Call(strLenFn, []Value{NewStringVal("2026")}, nil)
	if !got.IsInt64() || got.AsInt64() != 4 {
		t.Fatalf("str.__len__('2026') = %v, want 4", got)
	}
	gotEmpty := ctx.Call(strLenFn, []Value{NewStringVal("")}, nil)
	if !gotEmpty.IsInt64() || gotEmpty.AsInt64() != 0 {
		t.Fatalf("str.__len__('') = %v, want 0", gotEmpty)
	}

	// Wrong type raises TypeError.
	_ = ctx.Call(strLenFn, []Value{Int64Val(1)}, nil)
	if !ctx.HasException() {
		t.Fatal("expected TypeError for str.__len__(1)")
	}
	ctx.ClearException()

	bytesLenFn, ok := BytesType.Dict.Get(DunderLen)
	if !ok {
		t.Fatal("BytesType.Dict missing __len__")
	}
	gotBytes := ctx.Call(bytesLenFn, []Value{NewBytesVal([]byte("abc"))}, nil)
	if !gotBytes.IsInt64() || gotBytes.AsInt64() != 3 {
		t.Fatalf("bytes.__len__(b'abc') = %v, want 3", gotBytes)
	}
	gotBytesEmpty := ctx.Call(bytesLenFn, []Value{NewBytesVal(nil)}, nil)
	if !gotBytesEmpty.IsInt64() || gotBytesEmpty.AsInt64() != 0 {
		t.Fatalf("bytes.__len__(b'') = %v, want 0", gotBytesEmpty)
	}

	// Wrong type raises TypeError.
	_ = ctx.Call(bytesLenFn, []Value{NewStringVal("abc")}, nil)
	if !ctx.HasException() {
		t.Fatal("expected TypeError for bytes.__len__('abc')")
	}
	ctx.ClearException()
}
