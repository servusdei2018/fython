package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

// TestPairSuperinstructionsFuseAndRun warms functions whose hot traces end in
// each of the six runtime pair fusions past tier2HotnessThreshold, verifies
// that the published stream actually contains the fused word plus its OP_NOP
// trailer, and checks that execution and tracebacks still match the native
// semantics:
//
//   - OP_LOAD_CONST_2      two adjacent literal argument loads
//   - OP_LOAD_CONST_FAST   literal loaded before a local operand
//   - OP_LOAD_CONST_SUBSCR constant subscript key loaded directly before the
//     subscript (the fault path must keep the original subscript IP)
//   - OP_STORE_FAST_LOAD_GLOBAL statement store followed by a global load
//   - OP_LOAD_FAST_LOAD_GLOBAL   local operand loaded before a global operand
//   - OP_POP_JUMP          expression-statement pop at the tail of an if arm
//     (forward jump) and at the tail of a loop body (backward jump, where the
//     shared body runs its periodic-tick and safepoint checks)
func TestPairSuperinstructionsFuseAndRun(t *testing.T) {
	eng, v := runPySource(t, `
ARR = [10, 20, 30, 40, 50]
GLOB = 7

def sum2(a, b):
    return a * 100 + b

def literal_args(x):
    # LOAD_CONST 3; LOAD_CONST 5 -> OP_LOAD_CONST_2 before the call.
    return sum2(3, 5) + x

def literal_operand(x):
    # LOAD_CONST 6; LOAD_FAST x -> OP_LOAD_CONST_FAST.
    return 6 + x

def const_sub(x):
    # LOAD_CONST 1; BINARY_SUBSCR -> OP_LOAD_CONST_SUBSCR.
    return ARR[1] + x

def store_then_global(x):
    # STORE_FAST t; LOAD_GLOBAL ARR -> OP_STORE_FAST_LOAD_GLOBAL.
    t = x
    g = ARR
    return t + len(g)

def local_then_global(x):
    # LOAD_FAST x; LOAD_GLOBAL GLOB -> OP_LOAD_FAST_LOAD_GLOBAL.
    return x + GLOB

def forward_pop_jump(cond):
    if cond:
        sum2(1, 2)   # CALL; POP_TOP; jumps over the else arm
    else:
        sum2(3, 4)
    return cond

def backward_pop_jump(n):
    # Loop-back jump straight after an expression statement: the trailing bare
    # expression compiles to its value, POP_TOP and the backward JUMP.
    acc = 0
    i = 0
    while True:
        if i >= n:
            break
        i = i + 1
        acc = acc + i * acc + i
        acc + i
    return acc

# Warm every function past the Tier-1 fusion threshold.
for _ in range(40):
    assert literal_args(1) == 306
    assert literal_operand(2) == 8
    assert const_sub(5) == 25
    assert store_then_global(4) == 9
    assert local_then_global(5) == 12
    assert forward_pop_jump(True) is True
    assert forward_pop_jump(False) is False

# Independent recurrence for the loop above (acc = acc*(k+1) + k for k=1..n).
exp = 0
for k in range(1, 7):
    exp = exp * (k + 1) + k
assert backward_pop_jump(6) == exp, (backward_pop_jump(6), exp)

# A fault inside the shared subscript body must keep the original subscript
# line (the fused trailer occupies the subscript's former IP).
def sub_boom():
    return ARR[99]

warm = 0
for _ in range(40):
    try:
        sub_boom()
    except IndexError:
        warm += 1
    else:
        raise AssertionError("out-of-range subscript did not raise")
assert warm == 40, warm

try:
    sub_boom()
except IndexError as e:
    tb = e.__traceback__
    while tb.tb_next is not None:
        tb = tb.tb_next
    assert tb.tb_lineno == sub_boom.__code__.co_firstlineno + 1, tb.tb_lineno
    assert tb.tb_frame.f_lineno == tb.tb_lineno
    assert isinstance(tb.tb_lasti, int) and tb.tb_lasti >= 0
else:
    raise AssertionError("sub_boom did not raise")
`)
	defer eng.ReleaseVM(v)

	coOf := func(name string) *vm.CodeObject {
		t.Helper()
		fnVal, ok := v.Globals().Get(val.InternString(name))
		if !ok || !fnVal.IsFunction() {
			t.Fatalf("missing function %s", name)
		}
		return vm.AsCodeObject(fnVal.AsFunction().Code)
	}
	hasFused := func(name string, op vm.Opcode) {
		t.Helper()
		co := coOf(name)
		for _, inst := range co.Active() {
			if vm.DecodeOpcode(inst) == op {
				return
			}
		}
		t.Fatalf("%s: fused opcode %v not found in the published stream", name, op)
	}

	hasFused("literal_args", vm.OP_LOAD_CONST_2)
	hasFused("literal_operand", vm.OP_LOAD_CONST_FAST)
	hasFused("const_sub", vm.OP_LOAD_CONST_SUBSCR)
	hasFused("store_then_global", vm.OP_STORE_FAST_LOAD_GLOBAL)
	hasFused("local_then_global", vm.OP_LOAD_FAST_LOAD_GLOBAL)
	hasFused("forward_pop_jump", vm.OP_POP_JUMP)
	hasFused("backward_pop_jump", vm.OP_POP_JUMP)
	hasFused("sub_boom", vm.OP_LOAD_CONST_SUBSCR)
}
