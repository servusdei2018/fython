package vm_test

import "testing"

// TestFrameStackTierHookReentry exercises the extended generator-stack pooling
// tiers from Python: hook callbacks (min/max key) with large local frames are
// re-entered from generators and async generators, pushing the non-VM stack
// through the 64/256/512/1024 growth tiers without corrupting the suspended
// frame's locals. It also covers generator/asyncgen exhaustion and close().
func TestFrameStackTierHookReentry(t *testing.T) {
	script := `
import asyncio

def build_key(nlocals):
    src = "def key(x):\n"
    for i in range(nlocals):
        src += "    v%d = x + %d\n" % (i, i)
    src += "    return " + " + ".join("v%d" % i for i in range(nlocals)) + "\n"
    ns = {}
    exec(src, ns)
    return ns["key"]

small_key = build_key(40)
mid_key = build_key(120)   # growth beyond the 64/256 tiers
big_key = build_key(240)   # growth into the 512/1024 tiers

def key_sum(nlocals, x):
    return x * nlocals + (nlocals * (nlocals - 1)) // 2

def gen_min(key, nlocals):
    base = 100 + nlocals
    ys = list(range(30))
    r = min(ys, key=key)
    yield (base, r, key(0) == key_sum(nlocals, 0))

assert list(gen_min(small_key, 40))[0] == (140, 0, True)
assert list(gen_min(mid_key, 120))[0] == (220, 0, True)
assert list(gen_min(big_key, 240))[0] == (340, 0, True)

def gen_max(key, nlocals):
    base = 7
    ys = list(range(30))
    r = max(ys, key=key)
    yield (base, r)

assert list(gen_max(mid_key, 120))[0] == (7, 29)
assert list(gen_max(big_key, 240))[0] == (7, 29)

# Nested hook callback: the outer key re-enters with another key.
inner_key = build_key(180)
def outer_key(x):
    return min([x, x + 1, x + 2], key=inner_key)

def gen_nested():
    base = 55
    ys = list(range(10))
    r = min(ys, key=outer_key)
    yield (base, r)

assert list(gen_nested())[0] == (55, 0)

# Generator exhaustion and close with a large local frame.
def gen_large_frame(key, nlocals):
    a0 = 1; a1 = 2; a2 = 3
    ys = list(range(10))
    r = min(ys, key=key)
    yield (a0 + a1 + a2, r)
    yield nlocals

g = gen_large_frame(big_key, 240)
assert next(g) == (6, 0)
g.close()
try:
    next(g)
    raise AssertionError("closed generator should be exhausted")
except StopIteration:
    pass

# Async generator exhaustion + aclose with a large frame.
async def agen_large(key, nlocals):
    a0 = 4; a1 = 5
    ys = list(range(10))
    r = max(ys, key=key)
    yield (a0 + a1, r)
    yield nlocals

async def main():
    out = []
    async for value in agen_large(big_key, 240):
        out.append(value)
    assert out == [(9, 9), 240], out
    ag = agen_large(mid_key, 120)
    first = await ag.asend(None)
    assert first == (9, 9), first
    await ag.aclose()
    return True

assert asyncio.run(main()) is True

# Stress: repeated re-entry across tiers must not corrupt generator frames.
for i in range(150):
    if i % 3 == 0:
        assert list(gen_min(small_key, 40))[0] == (140, 0, True)
    elif i % 3 == 1:
        assert list(gen_min(mid_key, 120))[0] == (220, 0, True)
    else:
        assert list(gen_min(big_key, 240))[0] == (340, 0, True)
`
	runSnippet(t, script)
}
