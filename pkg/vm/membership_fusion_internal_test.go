package vm

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestMembershipCompareConstFuses proves the LOAD_CONST + COMPARE_OP(in/not in)
// + JUMP_IF_* window folds a container constant into OP_CMP_CONST_JUMP_*: the
// const load is elided and the fused word carries the compare op, the container
// index and the relative jump. The fused arm has no inline membership path, so
// it runs the same generic compare (opCmpConstJumpSlow -> opCompareSlow) the
// unfused sequence reaches, preserving semantics and fault attribution.
func TestMembershipCompareConstFuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cmpOp uint8
		jump  Opcode
		fused Opcode
	}{
		{"in_jump_if_false", CMP_IN, OP_JUMP_IF_FALSE, OP_CMP_CONST_JUMP_IF_FALSE},
		{"not_in_jump_if_true", CMP_NOT_IN, OP_JUMP_IF_TRUE, OP_CMP_CONST_JUMP_IF_TRUE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			consts := []val.Value{val.NewTupleFromSlice([]val.Value{val.Int64Val(1), val.Int64Val(2)})}
			code := []uint32{
				/* 00 */ Encode(OP_LOAD_CONST, 0, 0),
				/* 01 */ Encode(OP_COMPARE_OP, tc.cmpOp, 0),
				/* 02 */ Encode(tc.jump, 0, 4),
				/* 03 */ Encode(OP_RETURN, 0, 0),
				/* 04 */ Encode(OP_RETURN, 0, 0),
			}
			co, fused := fusePairWords(t, tc.name, code, consts)
			if got := DecodeOpcode(fused[0]); got != tc.fused {
				t.Fatalf("word 0 = %v, want %v", got, tc.fused)
			}
			if DecodeArgA(fused[0]) != tc.cmpOp {
				t.Fatalf("fused cmp op = %d, want %d", DecodeArgA(fused[0]), tc.cmpOp)
			}
			if DecodeArgB(fused[0]) != 0 || DecodeArgC(fused[0]) != 4 {
				t.Fatalf("fused (const, rel) = (%d,%d), want (0,4)", DecodeArgB(fused[0]), DecodeArgC(fused[0]))
			}
			if DecodeOpcode(fused[1]) != OP_NOP || DecodeOpcode(fused[2]) != OP_NOP {
				t.Fatalf("trailers = (%v,%v), want OP_NOP/OP_NOP", DecodeOpcode(fused[1]), DecodeOpcode(fused[2]))
			}

			st := &loopState{curCO: co, codePtr: unsafe.Pointer(unsafe.SliceData(fused)), codeLen: len(fused)}
			ptr := NewVM().deoptInst(st, 0, fused[0])
			cur := unsafe.Slice((*uint32)(ptr), len(code))
			if cur[0] != code[0] || cur[1] != code[1] || cur[2] != code[2] {
				t.Fatalf("deoptInst restored (%#x,%#x,%#x), want (%#x,%#x,%#x)",
					cur[0], cur[1], cur[2], code[0], code[1], code[2])
			}
		})
	}
}

// TestMembershipFusionStaysNativeWhenUnsafe proves the widened guard does not
// fold a non-container constant into a membership compare (which would change
// the raising site), nor fold a container constant into an arithmetic compare
// (which the inline fast arms assume primitive operands for).
func TestMembershipFusionStaysNativeWhenUnsafe(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cmpOp  uint8
		consts []val.Value
	}{
		{"in_with_primitive_const", CMP_IN, []val.Value{val.Int64Val(5)}},
		{"not_in_with_primitive_const", CMP_NOT_IN, []val.Value{val.Int64Val(5)}},
		{"eq_with_container_const", CMP_EQ, []val.Value{val.NewTupleFromSlice([]val.Value{val.Int64Val(1)})}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code := []uint32{
				/* 00 */ Encode(OP_LOAD_CONST, 0, 0),
				/* 01 */ Encode(OP_COMPARE_OP, tc.cmpOp, 0),
				/* 02 */ Encode(OP_JUMP_IF_FALSE, 0, 4),
				/* 03 */ Encode(OP_RETURN, 0, 0),
				/* 04 */ Encode(OP_RETURN, 0, 0),
			}
			_, fused := fusePairWords(t, tc.name, code, tc.consts)
			if got := DecodeOpcode(fused[0]); got != OP_LOAD_CONST {
				t.Fatalf("word 0 = %v, want native OP_LOAD_CONST (unsafe operand must not fold)", got)
			}
		})
	}
}
