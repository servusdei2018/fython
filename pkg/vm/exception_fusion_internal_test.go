package vm

import (
	"sync/atomic"
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestExceptionTableCodeObjectGetsTier1Fusion verifies that a code object with
// a non-empty ExceptionTable is handed to OptimizeCodeObject once it is hot.
// The former tier2.go gate (len(co.ExceptionTable) == 0) permanently locked
// every try/except function out of runtime Tier-1 fusion even though
// OptimizeCodeObject already marks every exception boundary as a jump target.
func TestExceptionTableCodeObjectGetsTier1Fusion(t *testing.T) {
	code := []uint32{
		/* 00 */ Encode(OP_LOAD_FAST, 0, 0),
		/* 01 */ Encode(OP_LOAD_FAST, 0, 1),
		/* 02 */ Encode(OP_BINARY_ADD, 0, 0),
		/* 03 */ Encode(OP_STORE_FAST, 0, 2),
		/* 04 */ Encode(OP_LOAD_FAST, 0, 2),
		/* 05 */ Encode(OP_RETURN, 0, 0),
		// Exception handler entry (unreachable on the happy path).
		/* 06 */ Encode(OP_POP_TOP, 0, 0),
		/* 07 */ Encode(OP_LOAD_CONST, 0, 0),
		/* 08 */ Encode(OP_RETURN, 0, 0),
	}
	co := &CodeObject{
		Name:      "exc_table_fusion",
		Code:      code,
		Consts:    []val.Value{val.NoneVal()},
		NumLocals: 3,
		ExceptionTable: []ExceptionEntry{
			{StartIP: 0, EndIP: 6, TargetIP: 6},
		},
	}
	co.Init()
	if len(co.ExceptionTable) == 0 {
		t.Fatal("expected a non-empty ExceptionTable for this test")
	}

	v := NewVM()
	for range tier2HotnessThreshold {
		maybeOptimizeCodeObject(v, co, nil)
	}

	if atomic.LoadInt32(&co.IsTier2Optimized) == 0 {
		t.Fatal("code object with a non-empty ExceptionTable was never handed to OptimizeCodeObject")
	}

	fused := co.Active()
	if DecodeOpcode(fused[0]) != OP_LOAD_FAST_2 {
		t.Fatalf("expected OP_LOAD_FAST_2 at 0, got %v", DecodeOpcode(fused[0]))
	}
	if DecodeOpcode(fused[3]) != OP_STORE_LOAD_FAST {
		t.Fatalf("expected OP_STORE_LOAD_FAST at 3, got %v", DecodeOpcode(fused[3]))
	}
	// Exception boundaries must remain untouched by fusion.
	if DecodeOpcode(fused[6]) != OP_POP_TOP {
		t.Fatalf("expected handler entry OP_POP_TOP at 6, got %v", DecodeOpcode(fused[6]))
	}
}

// TestExceptionTableBoundaryNotFused confirms that a pair straddling an
// exception boundary (the second half is a handler target / range edge) is not
// fused, so the handler always observes the original instruction.
func TestExceptionTableBoundaryNotFused(t *testing.T) {
	code := []uint32{
		/* 00 */ Encode(OP_LOAD_FAST, 0, 0),
		/* 01 */ Encode(OP_LOAD_FAST, 0, 1), // handler target: must not be fused into index 0
		/* 02 */ Encode(OP_BINARY_ADD, 0, 0),
		/* 03 */ Encode(OP_RETURN, 0, 0),
		/* 04 */ Encode(OP_POP_TOP, 0, 0),
		/* 05 */ Encode(OP_LOAD_CONST, 0, 0),
		/* 06 */ Encode(OP_RETURN, 0, 0),
	}
	co := &CodeObject{
		Name:      "exc_boundary",
		Code:      code,
		Consts:    []val.Value{val.NoneVal()},
		NumLocals: 2,
		ExceptionTable: []ExceptionEntry{
			{StartIP: 0, EndIP: 4, TargetIP: 1},
		},
	}
	co.Init()
	OptimizeCodeObject(co)

	fused := co.Active()
	if DecodeOpcode(fused[0]) != OP_LOAD_FAST {
		t.Fatalf("pairs across an exception handler target must not fuse: got %v at 0", DecodeOpcode(fused[0]))
	}
}
