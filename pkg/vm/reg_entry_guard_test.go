package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

func workCodeObject(t *testing.T, v *vm.VM) *vm.CodeObject {
	t.Helper()
	fnVal, ok := v.Globals().Get(val.InternString("work"))
	if !ok || !fnVal.IsFunction() {
		t.Fatalf("expected global function work, got ok=%v val=%v", ok, fnVal)
	}
	return vm.AsCodeObject(fnVal.AsFunction().Code)
}

// TestRegEntryGuardRetiresEntryOnce promotes a loop-bearing function normally,
// then calls it from inside an active generator so its Tier-2 entry guard
// rejects the entry. The guard must retire OP_ENTER_REG for that cache exactly
// once and never reinstall it, while still returning exact results.
func TestRegEntryGuardRetiresEntryOnce(t *testing.T) {
	eng, v := runPySource(t, `
def work(n):
    total = 0
    for i in range(n):
        total += i
    return total

fns = [work]
for _ in range(40):
    assert fns[0](10) == 45, "tier promotion warmup failed"

def gen_call():
    yield fns[0](10)

assert list(gen_call()) == [45], "generator call result mismatch"
assert fns[0](10) == 45, "post-guard call result mismatch"
`)
	defer eng.ReleaseVM(v)

	co := workCodeObject(t, v)
	if !co.HasRegCode() {
		t.Fatalf("work was not promoted to RegCode")
	}
	installed, blocked := v.RegEntryState(co)
	if !blocked {
		t.Fatalf("expected entry guard to retire OP_ENTER_REG, got installed=%v blocked=%v", installed, blocked)
	}
	if installed {
		t.Fatalf("OP_ENTER_REG still installed after failed entry guard")
	}
}

// TestRegEntryGuardEligibleFunctionKeepsEntry is the control: an equivalent
// function called only in an eligible context still promotes and keeps its
// OP_ENTER_REG entry patch installed.
func TestRegEntryGuardEligibleFunctionKeepsEntry(t *testing.T) {
	eng, v := runPySource(t, `
def work(n):
    total = 0
    for i in range(n):
        total += i
    return total

fns = [work]
for _ in range(40):
    assert fns[0](10) == 45, "tier promotion warmup failed"
`)
	defer eng.ReleaseVM(v)

	co := workCodeObject(t, v)
	if !co.HasRegCode() {
		t.Fatalf("work was not promoted to RegCode")
	}
	installed, blocked := v.RegEntryState(co)
	if blocked || !installed {
		t.Fatalf("eligible function should keep OP_ENTER_REG installed: installed=%v blocked=%v", installed, blocked)
	}
}
