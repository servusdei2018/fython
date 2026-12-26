//go:build cgo

package capi

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestPySequenceContainsAndCustomIterZeroLeak(t *testing.T) {
	ctx := &val.ExecContext{}
	oldCtx := activeCtx.Swap(ctx)
	defer activeCtx.Store(oldCtx)

	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	// A custom __contains__ handles case-insensitive matching and errors.
	ciType := val.MustNewType("CIMap", []*val.PyType{val.ObjectType}, nil)
	ciType.Dict.Set(val.DunderContains, val.NewBuiltinFuncVal("CIMap.__contains__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "expected 2 args"))
			return val.NoneVal()
		}
		if args[1].AsString() == "boom" {
			ctx.Raise(val.NewException(val.RuntimeErrorType, "contains boom"))
			return val.NoneVal()
		}
		return val.BoolVal(args[1].AsString() == "host" || args[1].AsString() == "Host")
	}))
	ciInst := val.NewInstanceOfType(ciType)

	seqStub := val.ArenaToStub(ciInst)
	hostStub := val.ArenaToStub(val.NewStringVal("Host"))
	otherStub := val.ArenaToStub(val.NewStringVal("Other"))
	boomStub := val.ArenaToStub(val.NewStringVal("boom"))

	if got := PySequence_Contains(seqStub, hostStub); got != 1 {
		t.Fatalf("PySequence_Contains(ciInst, 'Host') = %d, want 1", got)
	}
	if got := PySequence_Contains(seqStub, otherStub); got != 0 {
		t.Fatalf("PySequence_Contains(ciInst, 'Other') = %d, want 0", got)
	}
	if got := PySequence_Contains(seqStub, boomStub); got != -1 {
		t.Fatalf("PySequence_Contains(ciInst, 'boom') = %d, want -1", got)
	}
	if !HasError() {
		t.Fatal("expected RuntimeError to remain pending after __contains__ raised")
	}
	ClearError()

	_Py_DecRef(boomStub)
	_Py_DecRef(otherStub)
	_Py_DecRef(hostStub)
	_Py_DecRef(seqStub)

	// A custom iterator supplies __next__ instead of the native iterator kind.
	var idx int
	iterType := val.MustNewType("CustomIter", []*val.PyType{val.ObjectType}, nil)
	iterType.Dict.Set(val.DunderNext, val.NewBuiltinFuncVal("CustomIter.__next__", func(ctx *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		if idx >= 2 {
			ctx.Raise(val.NewException(val.StopIterationType, ""))
			return val.NoneVal()
		}
		i := idx
		idx++
		if i == 0 {
			return val.NewStringVal("alpha")
		}
		return val.NewStringVal("beta")
	}))
	seqType := val.MustNewType("CustomSeq", []*val.PyType{val.ObjectType}, nil)
	seqType.Dict.Set(val.DunderIter, val.NewBuiltinFuncVal("CustomSeq.__iter__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		idx = 0
		return val.NewInstanceOfType(iterType)
	}))
	customSeq := val.NewInstanceOfType(seqType)
	csStub := val.ArenaToStub(customSeq)
	betaStub := val.ArenaToStub(val.NewStringVal("beta"))
	gammaStub := val.ArenaToStub(val.NewStringVal("gamma"))

	if got := PySequence_Contains(csStub, betaStub); got != 1 {
		t.Fatalf("PySequence_Contains(customSeq, 'beta') = %d, want 1", got)
	}
	if got := PySequence_Contains(csStub, gammaStub); got != 0 {
		t.Fatalf("PySequence_Contains(customSeq, 'gamma') = %d, want 0", got)
	}

	_Py_DecRef(gammaStub)
	_Py_DecRef(betaStub)
	_Py_DecRef(csStub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("shadow arena leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
