package val

import (
	"testing"
)

func TestBytesDecodeUnicodeAttrs(t *testing.T) {
	data := []byte{0xff}
	_, err := DecodeBytesToString(data, "ascii")
	if err == nil {
		t.Fatal("expected error")
	}
	detail, ok := err.(*UnicodeDecodeDetail)
	if !ok {
		t.Fatalf("expected UnicodeDecodeDetail, got %T", err)
	}
	if detail.Start != 0 || detail.End != 1 {
		t.Fatalf("bad offsets %d %d", detail.Start, detail.End)
	}
	if detail.Reason != "ordinal not in range(128)" {
		t.Fatalf("bad reason %q", detail.Reason)
	}
	mid := []byte{'a', 'b', 0xfe, 'c'}
	_, err = DecodeBytesToString(mid, "ascii")
	if err == nil {
		t.Fatal("expected error")
	}
	detail = err.(*UnicodeDecodeDetail)
	if detail.Start != 2 || detail.End != 3 {
		t.Fatalf("bad mid offsets %d %d", detail.Start, detail.End)
	}
}

func TestRaiseUnicodeDecodeCatchable(t *testing.T) {
	ctx := &ExecContext{}
	v := RaiseUnicodeDecodeError(ctx, "ascii", []byte{0xff}, 0, 1, "ordinal not in range(128)")
	_ = v
	if !ctx.HasException() {
		t.Fatal("expected exception")
	}
	exc := ctx.ActiveException
	if exc.Type() != UnicodeDecodeErrorType {
		t.Fatalf("wrong type %s", exc.Type().Name)
	}
	inst := exc.AsInstance()
	if e, ok := inst.GetAttr(InternString("encoding")); !ok || e.AsString() != "ascii" {
		t.Fatalf("bad encoding attr")
	}
	if s, ok := inst.GetAttr(InternString("start")); !ok || !s.IsInt64() || s.AsInt64() != 0 {
		t.Fatalf("bad start attr")
	}
}
