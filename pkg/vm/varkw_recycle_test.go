package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

// varkwRecycleSrc exercises both the safe (frame-pooled) and escaping **kwargs
// paths. The widened non-escaping analysis may recycle a frame-owned **kwargs
// dict, so every value that could outlive the frame must be proven never to
// alias a recycled dict, across many consecutive calls with differing keys.
const varkwRecycleSrc = `
# --- escaping forms: must never be recycled/aliased ---

def leak(**kw):
    return kw

a = leak(p=1)
b = leak(q=2)
assert a == {'p': 1} and b == {'q': 2}, (a, b)

def store_self(self, **kw):
    self.kw = kw
    return self

class Box:
    pass

boxes = []
for i in range(120):
    bx = Box()
    boxes.append(store_self(bx, v=i))
for i, bx in enumerate(boxes):
    assert bx.kw == {'v': i}, (i, bx.kw)

def capture(**kw):
    def g():
        return kw
    return g

gs = [capture(m=i) for i in range(120)]
for i, g in enumerate(gs):
    assert g() == {'m': i}, (i, g())

def mutate(**kw):
    kw['new'] = 1
    return kw

r = mutate(a=0)
assert r == {'a': 0, 'new': 1}, r

def yielded(**kw):
    yield kw.get('a', 0)
    yield dict(**kw)

def gen_holder(**kw):
    return list(yielded(**kw))

assert gen_holder(a=7) == [7, {'a': 7}], gen_holder(a=7)

# retained value from an earlier call must survive later calls with other keys
first = leak(stable=123)
for i in range(300):
    _ = leak(v=i)
assert first == {'stable': 123}, first

def passthrough(**kw):
    return dict(**kw)

p1 = passthrough(x=1, y=2)
for i in range(300):
    _ = passthrough(z=i)
assert p1 == {'x': 1, 'y': 2}, p1

# --- non-escaping forms (frame-owned pooled dict) ---

def use_get(**kw):
    return kw.get('x', -1) + kw.get('y', -1)

def use_pop(**kw):
    return kw.pop('x', 0)

def use_in(**kw):
    return ('k' in kw) and len(kw)

def use_sub(**kw):
    return kw['x'] if 'x' in kw else -1

def use_add(base, **kw):
    return base + kw.get('x', 0)

acc = 0
for i in range(400):
    acc += use_get(x=i, y=1)
assert acc == sum(i + 1 for i in range(400)), acc

acc = 0
for i in range(400):
    acc += use_pop(x=i)
assert acc == sum(range(400)), acc

assert use_in(k=1, j=2) == 2
assert use_sub(x=5) == 5
assert use_add(10, x=3) == 13

# --- forwarding wrappers (decorators, *args/**kwargs) ---

def deco(fn):
    def wrapper(*args, **kw):
        return fn(*args, **kw)
    return wrapper

@deco
def add(x, y=0):
    return x + y

assert add(1, y=2) == 3
for i in range(200):
    assert add(i, y=1) == i + 1

# --- duplicate keyword TypeError parity ---

def dup_target(a, **kw):
    return (a, kw)

dup = False
try:
    dup_target(1, a=2)
except TypeError:
    dup = True
assert dup, "duplicate keyword did not raise TypeError"

def dup_no_varkw(a, b):
    return a + b

dup2 = False
try:
    dup_no_varkw(1, 2, b=3)
except TypeError:
    dup2 = True
assert dup2, "positional+keyword collision did not raise TypeError"

# functions without **kwargs still bind keywords dict-free
def plain(a, b=5, *, c, d=7):
    return a + b + c + d

assert plain(1, c=2) == 15
assert plain(1, 2, c=3, d=4) == 10
`

func TestVarKWRecyclingSingleThreaded(t *testing.T) {
	runPySource(t, varkwRecycleSrc)
}

func TestVarKWRecyclingMultiThreaded(t *testing.T) {
	prev := val.MultiThreadedFlag.Load()
	val.MultiThreadedFlag.Store(true)
	defer val.MultiThreadedFlag.Store(prev)
	runPySource(t, varkwRecycleSrc)
}
