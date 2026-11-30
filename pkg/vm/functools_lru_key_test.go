package vm_test

import "testing"

// TestLRUCacheKeyParity pins the native lru_cache key builder to CPython 3.15's
// functools._make_key semantics: fixed small-arity positional keys, insertion
// ordered keyword keys, and the exact int/str single-argument unwrap rule.
func TestLRUCacheKeyParity(t *testing.T) {
	script := `
import functools

def make(typed=False):
    calls = []
    @functools.lru_cache(maxsize=1024, typed=typed)
    def f(*a, **k):
        calls.append((a, tuple(k.items())))
        return len(calls)
    return f, calls

# 1. Positional arity 0..5: identical calls share one cache entry.
for nargs in range(6):
    f, calls = make()
    args = tuple(range(nargs))
    r1 = f(*args)
    r2 = f(*args)
    assert r1 == r2, ("arity", nargs, r1, r2)
    assert len(calls) == 1, ("arity", nargs, calls)
    info = f.cache_info()
    assert info.hits == 1 and info.misses == 1, ("arity", nargs, info)

# 2. Keyword arguments 1..6: same order shares; reversed order is a distinct key.
for nkw in range(1, 7):
    f, calls = make()
    names = [chr(ord("a") + i) for i in range(nkw)]
    kw = {names[i]: i for i in range(nkw)}
    r1 = f(**kw)
    r2 = f(**kw)
    assert r1 == r2, ("kw", nkw, r1, r2)
    assert len(calls) == 1, ("kw-same-order", nkw, calls)
    if nkw >= 2:
        rev = {names[i]: i for i in range(nkw - 1, -1, -1)}
        f(**rev)
        assert len(calls) == 2, ("kw-order-sensitive", nkw, calls)

# 3. typed=False: f(1) and f(1.0) are distinct; f(True) and f(1) are distinct;
#    f(True) and f(1.0) share a key because both are wrapped in tuples that
#    compare equal.
f, calls = make()
f(1); f(1.0)
assert len(calls) == 2, ("int-vs-float", calls)

f, calls = make()
f(True); f(1)
assert len(calls) == 2, ("bool-vs-int", calls)

f, calls = make()
f(True); f(1.0)
assert len(calls) == 1, ("bool-vs-float shares", calls)

# 4. typed=True: exact types always separate 1, 1.0 and True.
f, calls = make(typed=True)
f(1); f(1.0); f(True)
assert len(calls) == 3, ("typed separations", calls)
f(1); f(1.0); f(True)
assert len(calls) == 3, ("typed repeats", calls)

# 5. Tuple collisions: f(()) must not collide with f(), and f((1, 2)) must not
#    collide with f(1, 2).
f, calls = make()
f(())
assert len(calls) == 1
f()
assert len(calls) == 2, ("empty-tuple-vs-no-arg", calls)

f, calls = make()
f((1, 2))
f(1, 2)
assert len(calls) == 2, ("tuple-vs-two-args", calls)

# 6. A single big int unwraps like a single int, but is not the same key as a
#    1-tuple that wraps it.
f, calls = make()
big = 10 ** 30
f(big); f(big)
assert len(calls) == 1, ("bigint unwrap", calls)

f, calls = make()
f(big); f((big,))
assert len(calls) == 2, ("bigint-vs-tuple", calls)

# 7. A single long (heap) str and a single short (inline) str both unwrap.
f, calls = make()
f("abcdefghij"); f("abcdefghij")
assert len(calls) == 1, ("long str", calls)
f, calls = make()
f("ab"); f("ab")
assert len(calls) == 1, ("short str", calls)

# 8. Unhashable positional and keyword arguments raise TypeError and do not
#    populate the cache.
f, calls = make()
raised = False
try:
    f([1, 2])
except TypeError:
    raised = True
assert raised, "unhashable positional arg must raise TypeError"

raised = False
try:
    f(x=[1, 2])
except TypeError:
    raised = True
assert raised, "unhashable keyword arg must raise TypeError"

# 9. cache_info() accounting and cache_clear() reset.
f, calls = make()
f(10); f(10); f(20)
info = f.cache_info()
assert info.hits == 1 and info.misses == 2 and info.currsize == 2, info
f.cache_clear()
info = f.cache_info()
assert info.hits == 0 and info.misses == 0 and info.currsize == 0, info
`
	runSnippet(t, script)
}
