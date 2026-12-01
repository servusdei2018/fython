package vm

import (
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// fusePairWords hands a synthetic code object to OptimizeCodeObject and
// returns the code object together with its published stream.
func fusePairWords(t *testing.T, name string, code []uint32, consts []val.Value) (*CodeObject, []uint32) {
	t.Helper()
	co := &CodeObject{Name: name, Code: code, Consts: consts, NumLocals: 4}
	co.Init()
	OptimizeCodeObject(co)
	if atomic.LoadInt32(&co.IsTier2Optimized) == 0 {
		t.Fatalf("%s: OptimizeCodeObject did not run", name)
	}
	return co, co.Active()
}

// TestPairSuperinstructionEncodingAndTrailer proves that each of the six
// runtime pair fusions publishes one fused word plus an OP_NOP trailer at the
// original second-word IP (so jump targets, IC slots, fault IP and tb_lineno
// all keep their pre-fusion positions), and that deoptInst restores both
// original words byte-for-byte.
func TestPairSuperinstructionEncodingAndTrailer(t *testing.T) {
	consts := []val.Value{val.Int64Val(1), val.Int64Val(2), val.NoneVal()}
	for _, tc := range []struct {
		name   string
		code   []uint32
		slot   int
		fused  Opcode
		verify func(t *testing.T, w uint32)
	}{
		{
			name:  "load_const_load_const",
			code:  []uint32{Encode(OP_LOAD_CONST, 0, 0), Encode(OP_LOAD_CONST, 0, 1), Encode(OP_RETURN, 0, 0), Encode(OP_RETURN, 0, 0)},
			slot:  0,
			fused: OP_LOAD_CONST_2,
			verify: func(t *testing.T, w uint32) {
				if DecodeArgB(w) != 0 || DecodeArgC(w) != 1 {
					t.Fatalf("OP_LOAD_CONST_2 operands = (%d,%d), want (0,1)", DecodeArgB(w), DecodeArgC(w))
				}
			},
		},
		{
			name:  "load_const_load_fast",
			code:  []uint32{Encode(OP_LOAD_CONST, 0, 1), Encode(OP_LOAD_FAST, 0, 2), Encode(OP_RETURN, 0, 0), Encode(OP_RETURN, 0, 0)},
			slot:  0,
			fused: OP_LOAD_CONST_FAST,
			verify: func(t *testing.T, w uint32) {
				if DecodeArgA(w) != 2 || DecodeArgBx(w) != 1 {
					t.Fatalf("OP_LOAD_CONST_FAST operands = (reg %d, const %d), want (2,1)", DecodeArgA(w), DecodeArgBx(w))
				}
			},
		},
		{
			name:  "load_const_binary_subscr",
			code:  []uint32{Encode(OP_LOAD_CONST, 0, 0), Encode(OP_BINARY_SUBSCR, 0, 0), Encode(OP_RETURN, 0, 0), Encode(OP_RETURN, 0, 0)},
			slot:  0,
			fused: OP_LOAD_CONST_SUBSCR,
			verify: func(t *testing.T, w uint32) {
				if DecodeArgBx(w) != 0 {
					t.Fatalf("OP_LOAD_CONST_SUBSCR const = %d, want 0", DecodeArgBx(w))
				}
			},
		},
		{
			name:  "store_fast_load_global",
			code:  []uint32{Encode(OP_STORE_FAST, 0, 2), Encode(OP_LOAD_GLOBAL, 0, 1), Encode(OP_RETURN, 0, 0), Encode(OP_RETURN, 0, 0)},
			slot:  0,
			fused: OP_STORE_FAST_LOAD_GLOBAL,
			verify: func(t *testing.T, w uint32) {
				if DecodeArgB(w) != 1 || DecodeArgC(w) != 2 {
					t.Fatalf("OP_STORE_FAST_LOAD_GLOBAL operands = (name %d, reg %d), want (1,2)", DecodeArgB(w), DecodeArgC(w))
				}
			},
		},
		{
			name:  "load_fast_load_global",
			code:  []uint32{Encode(OP_LOAD_FAST, 0, 3), Encode(OP_LOAD_GLOBAL, 0, 0), Encode(OP_RETURN, 0, 0), Encode(OP_RETURN, 0, 0)},
			slot:  0,
			fused: OP_LOAD_FAST_LOAD_GLOBAL,
			verify: func(t *testing.T, w uint32) {
				if DecodeArgB(w) != 0 || DecodeArgC(w) != 3 {
					t.Fatalf("OP_LOAD_FAST_LOAD_GLOBAL operands = (name %d, reg %d), want (0,3)", DecodeArgB(w), DecodeArgC(w))
				}
			},
		},
		{
			name:  "pop_top_jump",
			code:  []uint32{Encode(OP_POP_TOP, 0, 0), Encode(OP_JUMP, 0, 4), Encode(OP_LOAD_CONST, 0, 0), Encode(OP_LOAD_CONST, 0, 1), Encode(OP_RETURN, 0, 0)},
			slot:  0,
			fused: OP_POP_JUMP,
			verify: func(t *testing.T, w uint32) {
				if DecodeArgBx(w) != 4 {
					t.Fatalf("OP_POP_JUMP target = %d, want 4", DecodeArgBx(w))
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			co, fused := fusePairWords(t, tc.name, tc.code, consts)
			if got := DecodeOpcode(fused[tc.slot]); got != tc.fused {
				t.Fatalf("word %d = %v, want %v", tc.slot, got, tc.fused)
			}
			if got := DecodeOpcode(fused[tc.slot+1]); got != OP_NOP {
				t.Fatalf("trailer word %d = %v, want OP_NOP (keeps the second word's IP)", tc.slot+1, got)
			}
			tc.verify(t, fused[tc.slot])

			// deoptInst must restore the exact original pair.
			st := &loopState{curCO: co, codePtr: unsafe.Pointer(unsafe.SliceData(fused)), codeLen: len(fused)}
			ptr := NewVM().deoptInst(st, tc.slot, fused[tc.slot])
			cur := unsafe.Slice((*uint32)(ptr), len(tc.code))
			if cur[tc.slot] != tc.code[tc.slot] || cur[tc.slot+1] != tc.code[tc.slot+1] {
				t.Fatalf("deoptInst restored (%#x,%#x), want (%#x,%#x)",
					cur[tc.slot], cur[tc.slot+1], tc.code[tc.slot], tc.code[tc.slot+1])
			}
		})
	}
}

// TestPairSuperinstructionJumpTargetNotFused proves a pair is left native
// when its second word is a jump target: a landing there would execute the
// OP_NOP trailer and drop the first half of the pair.
func TestPairSuperinstructionJumpTargetNotFused(t *testing.T) {
	code := []uint32{
		/* 00 */ Encode(OP_JUMP, 0, 3), // marks position 3 as a jump target
		/* 01 */ Encode(OP_BINARY_ADD, 0, 0), // no fusion pattern starts here, so it cannot steal 02/03
		/* 02 */ Encode(OP_LOAD_FAST, 0, 0), // opA of the pair under test...
		/* 03 */ Encode(OP_LOAD_CONST, 0, 0), // ...opB at the jump target: must stay native
		/* 04 */ Encode(OP_STORE_FAST, 0, 1),
		/* 05 */ Encode(OP_RETURN, 0, 0),
	}
	_, fused := fusePairWords(t, "jump_target_pairs", code, []val.Value{val.Int64Val(7)})
	if got := DecodeOpcode(fused[0]); got != OP_JUMP {
		t.Fatalf("word 0 = %v, want native OP_JUMP", got)
	}
	if got := DecodeOpcode(fused[2]); got != OP_LOAD_FAST {
		t.Fatalf("word 2 = %v, want native OP_LOAD_FAST (second word is a jump target)", got)
	}
	if got := DecodeOpcode(fused[3]); got != OP_LOAD_CONST {
		t.Fatalf("word 3 = %v, want native OP_LOAD_CONST", got)
	}
}

// TestPairSuperinstructionExceptionEntryNotFused proves a pair whose first
// word sits immediately before a handler entry stays native, keeping the
// exception table's original instructions at their recorded IPs.
func TestPairSuperinstructionExceptionEntryNotFused(t *testing.T) {
	code := []uint32{
		/* 00 */ Encode(OP_LOAD_CONST, 0, 0), // opA...
		/* 01 */ Encode(OP_LOAD_CONST, 0, 1), // ...opB: handler entry, must stay native
		/* 02 */ Encode(OP_STORE_FAST, 0, 1),
		/* 03 */ Encode(OP_LOAD_CONST, 0, 1),
		/* 04 */ Encode(OP_STORE_FAST, 0, 2),
		/* 05 */ Encode(OP_RETURN, 0, 0),
	}
	co := &CodeObject{
		Name:      "handler_entry_pairs",
		Code:      code,
		Consts:    []val.Value{val.Int64Val(1), val.NoneVal()},
		NumLocals: 4,
		ExceptionTable: []ExceptionEntry{
			{StartIP: 1, EndIP: 6, TargetIP: 1},
		},
	}
	co.Init()
	OptimizeCodeObject(co)
	fused := co.Active()
	if got := DecodeOpcode(fused[0]); got != OP_LOAD_CONST {
		t.Fatalf("word 0 = %v, want native OP_LOAD_CONST (word 1 is a handler entry)", got)
	}
	if got := DecodeOpcode(fused[1]); got != OP_LOAD_CONST {
		t.Fatalf("word 1 = %v, want native OP_LOAD_CONST", got)
	}
}
