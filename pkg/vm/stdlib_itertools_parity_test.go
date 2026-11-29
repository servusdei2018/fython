package vm_test

import "testing"

func TestItertoolsParity(t *testing.T) {
	runSnippet(t, `
import itertools
import sys
import threading

def check_raises(exc_type, fn):
    try:
        fn()
    except exc_type:
        return
    raise AssertionError(f"expected {exc_type.__name__} to be raised")

class Idx:
    def __init__(self, n):
        self.n = n
    def __index__(self):
        return self.n

# 1. Nil-iterator SIGSEGV guards
check_raises(TypeError, lambda: itertools.product([1, 2], 2))
check_raises(TypeError, lambda: list(itertools.starmap(int, [12])))
check_raises(TypeError, lambda: itertools.starmap(int, 12))
check_raises(TypeError, lambda: itertools.cycle(123))
check_raises(TypeError, lambda: itertools.chain.from_iterable(123))
check_raises(TypeError, lambda: itertools.islice(123, 2))
check_raises(TypeError, lambda: itertools.permutations(123))
check_raises(TypeError, lambda: itertools.combinations(123, 2))
check_raises(TypeError, lambda: itertools.combinations_with_replacement(123, 2))
check_raises(TypeError, lambda: itertools.groupby(123))
check_raises(TypeError, lambda: itertools.accumulate(123))
check_raises(TypeError, lambda: itertools.compress(123, [1]))
check_raises(TypeError, lambda: itertools.compress([1], 123))
check_raises(TypeError, lambda: itertools.dropwhile(bool, 123))
check_raises(TypeError, lambda: itertools.takewhile(bool, 123))
check_raises(TypeError, lambda: itertools.filterfalse(bool, 123))
check_raises(TypeError, lambda: itertools.pairwise(123))
check_raises(TypeError, lambda: itertools.batched(123, 2))
check_raises(TypeError, lambda: itertools.zip_longest([1], 123))
check_raises(TypeError, lambda: itertools.tee(123))

# 2. Strict integer & bounds validation
# batched
check_raises(TypeError, lambda: itertools.batched([1, 2], 1.5))
check_raises(ValueError, lambda: itertools.batched([1, 2], 0))
check_raises(ValueError, lambda: itertools.batched([1, 2], -1))
check_raises(ValueError, lambda: itertools.batched([1, 2], False))
assert list(itertools.batched([1, 2, 3], Idx(2))) == [(1, 2), (3,)]
assert list(itertools.batched([1, 2], True)) == [(1,), (2,)]

# product
check_raises(TypeError, lambda: itertools.product([1], repeat=1.5))
check_raises(ValueError, lambda: itertools.product([1], repeat=-1))
assert list(itertools.product([1, 2], repeat=Idx(2))) == [(1, 1), (1, 2), (2, 1), (2, 2)]
assert list(itertools.product([1, 2], repeat=0)) == [()]

# islice
check_raises(ValueError, lambda: itertools.islice([1, 2, 3], 1.5))
check_raises(ValueError, lambda: itertools.islice([1, 2, 3], -1))
check_raises(ValueError, lambda: itertools.islice([1, 2, 3], -1, 2))
check_raises(ValueError, lambda: itertools.islice([1, 2, 3], 0, 2, 0))
check_raises(ValueError, lambda: itertools.islice([1, 2, 3], 0, 2, -1))
check_raises(ValueError, lambda: itertools.islice([1, 2, 3], 0, 2, False))
check_raises(ValueError, lambda: itertools.islice([1, 2, 3], sys.maxsize + 1))
check_raises(ValueError, lambda: itertools.islice([1, 2, 3], "a"))
assert list(itertools.islice([1, 2, 3], True)) == [1]
assert list(itertools.islice([1, 2, 3], False, True, True)) == [1]
assert list(itertools.islice([1, 2, 3], Idx(1), Idx(3), Idx(1))) == [2, 3]

# permutations & combinations
check_raises(TypeError, lambda: itertools.permutations([1, 2], 1.5))
check_raises(ValueError, lambda: itertools.permutations([1, 2], -1))
assert list(itertools.permutations([1, 2], Idx(2))) == [(1, 2), (2, 1)]
check_raises(TypeError, lambda: itertools.combinations([1, 2], 1.5))
check_raises(ValueError, lambda: itertools.combinations([1, 2], -1))
assert list(itertools.combinations([1, 2, 3], Idx(2))) == [(1, 2), (1, 3), (2, 3)]

# tee
check_raises(TypeError, lambda: itertools.tee([1, 2], 1.5))
check_raises(ValueError, lambda: itertools.tee([1, 2], -1))
a, b = itertools.tee([1, 2, 3], Idx(2))
assert list(a) == [1, 2, 3]
assert list(b) == [1, 2, 3]

# tee iter identity stays checkptr-safe under -race
t0, t1 = itertools.tee([1, 2, 3])
assert iter(t0) is t0
assert iter(t1) is t1
assert list(t0) == [1, 2, 3]
assert list(t1) == [1, 2, 3]
t0, t1 = itertools.tee([1, 2, 3])
seen_a = []
seen_b = []
for x in t0:
    seen_a.append(x)
for x in t1:
    seen_b.append(x)
assert seen_a == [1, 2, 3]
assert seen_b == [1, 2, 3]
t0, t1 = itertools.tee([10, 20, 30])
assert next(t0) == 10
assert next(t1) == 10
assert next(t0) == 20
assert list(t0) == [30]
assert list(t1) == [20, 30]

# tee reentrancy raises RuntimeError instead of deadlocking
holder = []
def reentrant_gen():
    yield 1
    next(holder[0])
    yield 2

t1, t2 = itertools.tee(reentrant_gen(), 2)
holder.append(t1)
assert next(t1) == 1
check_raises(RuntimeError, lambda: next(t1))

# tee 2-thread concurrency
t_a, t_b = itertools.tee(range(200), 2)
res_a = []
res_b = []
def worker(it, out):
    for x in it:
        out.append(x)
th1 = threading.Thread(target=worker, args=(t_a, res_a))
th2 = threading.Thread(target=worker, args=(t_b, res_b))
th1.start()
th2.start()
th1.join()
th2.join()
assert res_a == list(range(200))
assert res_b == list(range(200))

# 3. count(start=0, step=1)
assert list(itertools.islice(itertools.count(1.5, 0.5), 3)) == [1.5, 2.0, 2.5]
c_bool = list(itertools.islice(itertools.count(True, True), 3))
assert c_bool == [1, 2, 3]
assert [type(x) for x in c_bool] == [int, int, int]
big = 1 << 80
assert list(itertools.islice(itertools.count(big, 2), 3)) == [big, big + 2, big + 4]
near_max = (1 << 63) - 2
assert list(itertools.islice(itertools.count(near_max, 1), 4)) == [
    near_max, near_max + 1, near_max + 2, near_max + 3
]
check_raises(TypeError, lambda: itertools.count("a"))
check_raises(TypeError, lambda: itertools.count(None))
check_raises(TypeError, lambda: itertools.count(0, "a"))
check_raises(TypeError, lambda: itertools.count([]))

# 4. accumulate(iterable, func=None, *, initial=None)
assert list(itertools.accumulate([1, 2, 3], initial=10)) == [10, 11, 13, 16]
assert list(itertools.accumulate([], initial=10)) == [10]
assert list(itertools.accumulate([1, 2, 3], initial=None)) == [1, 3, 6]
assert list(itertools.accumulate([], initial=None)) == []
assert list(itertools.accumulate([2, 3, 4], lambda a, b: a * b, initial=10)) == [10, 20, 60, 240]

# 5. combinations_with_replacement(iterable, r)
assert list(itertools.combinations_with_replacement("ABC", 2)) == [
    ("A", "A"), ("A", "B"), ("A", "C"), ("B", "B"), ("B", "C"), ("C", "C")
]
assert list(itertools.combinations_with_replacement([], 0)) == [()]
assert list(itertools.combinations_with_replacement("ABC", 0)) == [()]
assert list(itertools.combinations_with_replacement([], 1)) == []
assert list(itertools.combinations_with_replacement("AB", Idx(2))) == [
    ("A", "A"), ("A", "B"), ("B", "B")
]
check_raises(ValueError, lambda: itertools.combinations_with_replacement("AB", -1))
check_raises(TypeError, lambda: itertools.combinations_with_replacement("AB", 1.5))
`)
}
