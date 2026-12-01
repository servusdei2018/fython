package vm_test

import (
	"sync/atomic"
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

// fnCodeOf returns the CodeObject backing a top-level function defined by an
// executed source string.
func fnCodeOf(t *testing.T, v *vm.VM, name string) *vm.CodeObject {
	t.Helper()
	fnVal, ok := v.Globals().Get(val.InternString(name))
	if !ok || !fnVal.IsFunction() {
		t.Fatalf("missing function %s", name)
	}
	return vm.AsCodeObject(fnVal.AsFunction().Code)
}

// membershipWindowConst returns the constant index of a
// LOAD_CONST(container) + COMPARE_OP(in/not in) window in the function's
// compiled (pristine) stream, or -1 when none exists.
func membershipWindowConst(co *vm.CodeObject) int {
	for i := 0; i+1 < len(co.Code); i++ {
		if vm.DecodeOpcode(co.Code[i]) != vm.OP_LOAD_CONST {
			continue
		}
		if vm.DecodeOpcode(co.Code[i+1]) != vm.OP_COMPARE_OP {
			continue
		}
		op := vm.DecodeArgA(co.Code[i+1])
		if op != vm.CMP_IN && op != vm.CMP_NOT_IN {
			continue
		}
		idx := int(vm.DecodeArgBx(co.Code[i]))
		if idx < len(co.Consts) {
			return idx
		}
	}
	return -1
}

func streamHasCmpConstJump(co *vm.CodeObject) bool {
	for _, inst := range co.Active() {
		switch vm.DecodeOpcode(inst) {
		case vm.OP_CMP_CONST_JUMP_IF_FALSE, vm.OP_CMP_CONST_JUMP_IF_TRUE:
			return true
		}
	}
	return false
}

// TestMembershipCompareConstFusesAndRuns warms functions whose hot traces test
// a local against a constant container -- a tuple literal, a set literal and a
// string literal. Pattern 25 declines the constant when it opens one of these
// windows, so pattern 17 folds LOAD_CONST + COMPARE_OP(in/not in) +
// JUMP_IF_* into OP_CMP_CONST_JUMP_* while returning exactly the values the
// native bytecode returns, on both taken and untaken branches.
func TestMembershipCompareConstFusesAndRuns(t *testing.T) {
	eng, v := runPySource(t, `
def in_tuple(x):
    if x in ('a', 'b', 'c'):
        return 1
    return 0

def not_in_set(x):
    if x not in {'p', 'q'}:
        return 2
    return 3

def in_str(ch):
    if ch in 'xyz':
        return 4
    return 5

def in_wrapped(x):
    if (x + '') in ('a', 'b'):
        return 6
    return 7

hits = 0
for _ in range(40):
    assert in_tuple('a') == 1 and in_tuple('b') == 1 and in_tuple('z') == 0
    assert not_in_set('p') == 3 and not_in_set('r') == 2
    assert in_str('y') == 4 and in_str('q') == 5
    assert in_wrapped('a') == 6 and in_wrapped('z') == 7
    hits += 1
`)
	defer eng.ReleaseVM(v)

	for _, name := range []string{"in_tuple", "not_in_set", "in_str", "in_wrapped"} {
		co := fnCodeOf(t, v, name)
		cIdx := membershipWindowConst(co)
		if cIdx < 0 {
			t.Fatalf("%s: no LOAD_CONST + COMPARE_OP(in/not in) window in compiled code", name)
		}
		c := co.Consts[cIdx]
		if !c.IsTuple() && !c.IsSet() && !c.IsFrozenSet() && !c.IsAnyString() {
			t.Fatalf("%s: window constant is %v, want a container", name, c)
		}
		if atomic.LoadInt32(&co.IsTier2Optimized) == 0 {
			t.Fatalf("%s: code object was never fused", name)
		}
		if !streamHasCmpConstJump(co) {
			t.Fatalf("%s: expected the membership window to fold into OP_CMP_CONST_JUMP_*", name)
		}
	}
}
