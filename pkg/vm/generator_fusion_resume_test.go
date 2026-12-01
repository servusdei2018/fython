package vm_test

import (
	"sync/atomic"
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

// fusionResumeCoOf returns the CodeObject backing a top-level function defined
// by an executed source string.
func fusionResumeCoOf(t *testing.T, v *vm.VM, name string) *vm.CodeObject {
	t.Helper()
	fnVal, ok := v.Globals().Get(val.InternString(name))
	if !ok || !fnVal.IsFunction() {
		t.Fatalf("missing function %s", name)
	}
	return vm.AsCodeObject(fnVal.AsFunction().Code)
}

// assertFusedWithFastConst requires co to have been claimed by the Tier-1
// optimizer and to contain a fused OP_LOAD_FAST_CONST, proving the parity
// assertions under test actually ran over a rewritten instruction stream.
func assertFusedWithFastConst(t *testing.T, co *vm.CodeObject) {
	t.Helper()
	if atomic.LoadInt32(&co.IsTier2Optimized) == 0 {
		t.Fatalf("%s: code object was never fused", co.Name)
	}
	for _, inst := range co.Active() {
		if vm.DecodeOpcode(inst) == vm.OP_LOAD_FAST_CONST {
			return
		}
	}
	t.Fatalf("%s: expected a fused OP_LOAD_FAST_CONST in the published stream", co.Name)
}

// TestGeneratorFusionResumeParity proves that generator and delegating
// generator instances suspended before their code object is fused keep their
// saved resume IP across a hot OptimizeCodeObject republication: fusion is
// index-identity and the word after a yield suspension point stays native, so a
// suspended instance resumes and drains with exact parity, including a mid
// delegation and a gen.throw() across a fused resume point.
//
// Each generator body contains a local-plus-constant argument load
// (OP_LOAD_FAST_CONST), so the code objects demonstrably fuse rather than the
// parity check being vacuously true.
func TestGeneratorFusionResumeParity(t *testing.T) {
	eng, v := runPySource(t, `
def plain(base):
    yield base + 1
    yield base + 2
    yield base + 3
    yield base + 4

def inner(base):
    yield base + 10
    yield base + 20

def delegated(base):
    yield base + 0
    yield from inner(base)
    yield base + 30

# Suspend two instances before their code objects are fused.
a = plain(0)
assert next(a) == 1
d = delegated(100)
assert next(d) == 100

# Warm each code object across the Tier-1 fusion threshold while both instances
# stay suspended, republishing a fused instruction stream underneath them.
for _ in range(40):
    assert list(plain(0)) == [1, 2, 3, 4]
    assert list(delegated(100)) == [100, 110, 120, 130]

# Resume the parked instances across their (now fused) resume points.
a_rest = []
for x in a:
    a_rest.append(x)
assert a_rest == [2, 3, 4], a_rest

d_rest = []
for x in d:
    d_rest.append(x)
assert d_rest == [110, 120, 130], d_rest

# A throw must resume into the handler exactly as it would unfused.
def guarded(base):
    try:
        yield base + 1
        yield base + 2
    except ValueError:
        yield base + 99

c = guarded(0)
assert next(c) == 1
for _ in range(40):
    assert list(guarded(0)) == [1, 2]
assert c.throw(ValueError) == 99, "throw across a fused resume point"
`)
	defer eng.ReleaseVM(v)

	for _, name := range []string{"plain", "delegated", "guarded"} {
		assertFusedWithFastConst(t, fusionResumeCoOf(t, v, name))
	}
}

// TestAsyncGeneratorFusionResumeParity covers the two suspendable classes the
// Tier-1 gate used to exclude outright: an async generator parked at its first
// yield and a coroutine parked inside an event wait. Both are held across a hot
// warm loop that fuses their shared code objects, then resumed through even
// loop context and drain with exact parity.
func TestAsyncGeneratorFusionResumeParity(t *testing.T) {
	_, v := runAsyncPython(t, `
import asyncio

async def agen(base):
    yield base + 1
    yield base + 2
    yield base + 3

async def coro(base, ev):
    x = base + 1
    await ev.wait()
    return x + base

SET = asyncio.Event()

async def work():
    # Park an async generator at its first yield and a coroutine at an event.
    g = agen(0)
    assert await g.__anext__() == 1
    held = asyncio.ensure_future(coro(10, SET))
    await asyncio.sleep(0)

    # Warm both code objects across the fusion threshold.
    for _ in range(40):
        SET.set()
        assert await coro(10, SET) == 21
        SET.clear()
        acc = []
        async for x in agen(0):
            acc.append(x)
        assert acc == [1, 2, 3]

    # Release the parked coroutine across its await resume point.
    SET.set()
    assert await held == 21

    # Drain the parked async generator across its yield resume points.
    rest = []
    async for x in g:
        rest.append(x)
    assert rest == [2, 3], rest

asyncio.run(work())
`)

	// Both suspendable classes must now be claimed by Tier-1 fusion, otherwise
	// the resume-parity assertions above prove nothing about a fused stream.
	for _, name := range []string{"agen", "coro"} {
		assertFusedWithFastConst(t, fusionResumeCoOf(t, v, name))
	}
}
