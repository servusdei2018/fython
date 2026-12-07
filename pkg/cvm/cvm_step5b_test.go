//go:build cvm && cgo

package cvm_test

import "testing"

// Step 5B differential tests: GC long-lived growth gate & atomic-tuple
// untracking (Module A), native _thread.RLock and itertools.islice
// (Module C), and str/dict fast paths. Expected outputs are obtained live
// from CPython 3.15.2 via runCPython.

func TestStep5BNativeRLockParity(t *testing.T) {
	src := `
import _thread, threading
l = _thread.RLock()
print(l.acquire(), l.acquire(), l._recursion_count(), l.locked(), l._is_owned())
s = l._release_save()
print(l.locked(), l._recursion_count())
l._acquire_restore(s)
print(l._recursion_count(), l.release(), l.release(), l.locked())
try:
    l.release()
except RuntimeError as e:
    print(type(e).__name__, e.args[0])
with l:
    with l:
        print("nested", l._recursion_count())
print("after", l._recursion_count())
t = threading.RLock()
with t:
    print(type(t).__name__, t._is_owned(), t.locked())
print(type(_thread.RLock()).__name__)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("RLock parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestStep5BNativeISliceParity(t *testing.T) {
	src := `
import itertools
print(list(itertools.islice(range(10), 3)))
print(list(itertools.islice(range(10), 2, 8)))
print(list(itertools.islice(range(10), 2, 8, 3)))
print(list(itertools.islice([], 0)))
print(list(itertools.islice(range(5), 5, 2)))
print(list(itertools.islice("abcdef", None, 4)))
print(list(itertools.islice(range(10), 1, None, None)))
it = itertools.islice((x * x for x in range(20)), 2, 15, 4)
print(list(it))
print(list(itertools.islice(itertools.islice(range(100), 10, 50), 5, 8)))
print(list(itertools.islice(iter([1, 2, 3]), 0, 100)))
for args in [(range(5), 1.5), (range(5), -1, 2), (range(5), 1, "x"), (range(5), 1, 2, 0)]:
    try:
        list(itertools.islice(*args))
    except ValueError as e:
        print(type(e).__name__, e.args[0])
try:
    itertools.islice(range(5), 1, 2, 3, 4)
except TypeError as e:
    print(type(e).__name__, e.args[0])
try:
    itertools.islice(range(5), stop=2)
except TypeError as e:
    print(type(e).__name__, e.args[0])
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("islice parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestStep5BStrDictFastPathsParity(t *testing.T) {
	src := `
s = "abcdefghij"
print(s[0], s[2:5], s[::-1], s[1:9:2], s[-1])
print("  hi \n".strip(), "AbC".lower(), "AbC".upper())
print("-".join(["a", "bb", "ccc"]), "x".join([]))
d = {}
d["a"] = 1
d["abcdefgh"] = 2
d["abcdefgh"] += 1
print(d["a"], d["abcdefgh"], len(d))
del d["abcdefgh"]
print(d.get("abcdefgh", "missing"), list(d), "abcdefgh" in d)
long_key = "a" * 40
d[long_key] = "v"
print(d[long_key], d.get(long_key), long_key in d)
print("x".startswith("x"), "xyz".endswith(("y", "z")), "abcabc".find("ca"))
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("str/dict parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestStep5BGCTupleParity(t *testing.T) {
	// The C ASan suite (cvm_c_test.c) asserts that finalized atomic tuples are
	// untracked and that tuple/list cycles still collect to live_objects == 0.
	// This differential test covers the observable Python-level behaviour.
	src := `
import gc
t = (1, "abc", 2.5, b"xy", 10 ** 30, "long string here")
print(t[0], t[1], t[2], t[3].decode(), len(t))
gc.collect()
t = ([],)
t[0].append(t)
print(len(t), t[0][0] is t)
del t
gc.collect()
class N: pass
a = N(); b = N(); a.x = b; b.x = a
print(a.x.x is a)
del a, b
gc.collect()
keep = [(i, "s%d" % i) for i in range(500)]
print(len(keep), str(keep[-1]))
del keep
gc.collect()
acc = []
for i in range(300):
    t = (i, "string-%04d" % i)
    acc.append(t[1])
print(len(acc), acc[0], acc[-1])
del acc
gc.collect()
print("done")
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("GC tuple parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}
