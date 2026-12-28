package val

import "testing"

func TestImportErrorStructuredMetadataZeroLeak(t *testing.T) {
	arena := NewShadowArena()
	if h, c, r := arena.LiveCounts(); h != 0 || c != 0 || r != 0 {
		t.Fatalf("new arena counts = (%d,%d,%d), want zero", h, c, r)
	}
	_ = arena.ShadowType(ImportErrorType)
	_ = arena.ShadowType(ModuleNotFoundErrorType)

	ctx := &ExecContext{}
	info := &ImportErrorInfo{
		Msg:            "No module named 'structured_missing'",
		Name:           InternString("structured_missing"),
		HasMsg:         true,
		HasName:        true,
		ModuleNotFound: true,
	}
	exc := NewImportErrorWithInfo(info)
	if exc.Type() != ModuleNotFoundErrorType {
		t.Fatalf("structured error type = %v, want ModuleNotFoundError", exc.Type())
	}
	if got, ok := exc.AsInstance().GetAttr(strMsg); !ok || !got.StringEquals(info.Msg) {
		t.Fatalf("structured msg = %v, %v", got, ok)
	}
	if got, ok := exc.AsInstance().GetAttr(strAttrName); !ok || !got.StringEquals("structured_missing") {
		t.Fatalf("structured name = %v, %v", got, ok)
	}
	if got, ok := exc.AsInstance().GetAttr(strPath); !ok || !got.IsNone() {
		t.Fatalf("structured path = %v, %v, want None", got, ok)
	}

	args := []Value{InternString("msg"), Int64Val(42), NewListVal(InternString("p"))}
	kwnames := []Value{InternString("name"), InternString("path")}
	direct := typeTpCall(ctx, TypeVal(ImportErrorType), args, kwnames)
	if ctx.HasException() {
		t.Fatalf("direct ImportError raised %v", ctx.ActiveException)
	}
	if got, ok := direct.AsInstance().GetAttr(strMsg); !ok || !got.StringEquals("msg") {
		t.Fatalf("direct msg = %v, %v", got, ok)
	}
	if got, ok := direct.AsInstance().GetAttr(strAttrName); !ok || !got.IsInt64() || got.AsInt64() != 42 {
		t.Fatalf("direct name = %v, %v, want 42", got, ok)
	}
	if got, ok := direct.AsInstance().GetAttr(strPath); !ok || !got.IsList() {
		t.Fatalf("direct path = %v, %v, want list", got, ok)
	}

	empty := NewImportErrorWithInfo(&ImportErrorInfo{Msg: "", HasMsg: true})
	if got, ok := empty.AsInstance().GetAttr(strArgs); !ok || !got.IsTuple() || len(got.AsTuple().Items) != 1 || !got.AsTuple().Items[0].StringEquals("") {
		t.Fatalf("empty-message args = %v, %v", got, ok)
	}
	if got, ok := empty.AsInstance().GetAttr(strMsg); !ok || !got.StringEquals("") {
		t.Fatalf("empty-message msg = %v, %v", got, ok)
	}

	badCtx := &ExecContext{}
	_ = typeTpCall(badCtx, TypeVal(ImportErrorType), []Value{InternString("m"), Int64Val(1)}, []Value{InternString("unknown")})
	if !badCtx.HasException() || !IsInstance(badCtx.ActiveException, TypeErrorType) {
		badCtx.ClearException()
		t.Fatal("unknown ImportError keyword did not raise TypeError")
	}
	badCtx.ClearException()

	if h, c, r := arena.LiveCounts(); h != 0 || c != 0 || r != 0 {
		t.Fatalf("arena counts after ImportError tests = (%d,%d,%d), want zero", h, c, r)
	}
}
