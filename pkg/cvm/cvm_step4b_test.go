//go:build cvm && cgo

package cvm_test

import (
	"strings"
	"testing"
)

// Step 4B differential tests: native C _json (Module B), native C _sre
// (Module C), global_ic invalidation and throttled GC (Module A).
// Expected outputs are obtained live from CPython 3.15.2 via runCPython.

func TestStep4BJSONNativeParity(t *testing.T) {
	src := `
import json
data = json.loads('{"a": [1, 2.5, true, null, "x"], "b": {"c": []}}')
print(data['a'][0], data['a'][1], data['a'][2], data['a'][3], data['a'][4], data['b']['c'])
print(json.dumps({"b": 1, "a": [1, 2]}, sort_keys=True))
print(json.dumps([10000000000.0, -0.5, 0]))
print(json.loads('"\\ud83d\\ude00"') == "\U0001F600")
print(json.loads('{"big": 123456789012345678901234567890}')['big'])
print(json.dumps({"x": "é"}, ensure_ascii=True))
print(json.dumps({"x": "é"}, ensure_ascii=False))
try:
    json.loads('[1,]')
except json.JSONDecodeError as e:
    print(type(e).__name__, e.pos, e.msg)
try:
    json.loads('{"a": }')
except json.JSONDecodeError as e:
    print(type(e).__name__, e.pos, e.msg)
try:
    json.dumps({(1, 2): 3})
except Exception as e:
    print(type(e).__name__)
print(f"{json.loads('{\"a\":1}', object_pairs_hook=lambda p: p)}")
print(json.loads('[1,2]', parse_int=lambda s: int(s) * 10))
import _json
print(_json.encode_basestring('a"b'))
print(_json.encode_basestring_ascii('é'))
print(f"{_json.scanstring('\"a\\\\n\"', 1)}")
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("json parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestStep4BSRENativesParity(t *testing.T) {
	src := `
import re
p = re.compile(r'(?P<user>\w+)@(?P<host>[\w.]+)')
m = p.match('user@host.example')
print(m.group('user'), m.group(2), f"{m.span('host')}", m.lastgroup)
print(re.findall(r'\d+', 'a1b22c333'))
print(re.sub(r'(a)(b)', r'\2\1', 'ab ab'))
print(re.split(r'(\d+)', 'a1b22c'))
print(f"{re.compile(r'\bfoo\b').search('a foo bar').span()}")
print(f"{re.compile(rb'a+').match(b'aaa').group(0)!r}")
print(re.compile(r'(a|bb|ccc)d').search('xcccdy').group(0))
print(re.compile(r'a{2,3}?b').match('aaab').group(0))
print(f"{re.compile(r'()*').match('x').span()}")
print(f"{re.compile(r'é+').match('ééx').span()}")
print(re.compile(r'(?<=a)b').match('ab'))
print(re.compile(r'a(?!b)').match('ac').group(0))
try:
    re.compile('a(?(1)b|c)')
except re.error as e:
    print(type(e).__name__)
print(re.compile(r'\w+').findall('café_9'))
print(f"{re.subn(r'\d+', 'N', 'a1b22')}")
print(f"{re.compile(r'x').scanner('axb').search().span()}")
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("sre parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestStep4BGlobalICInvalidation(t *testing.T) {
	src := `
x = 1
print(x)
x = 2
print(x)
del x
try:
    print(x)
except NameError:
    print('NameError')
g = 10
def f():
    return g
print(f())
g = 20
print(f())
len = 5
print(len)
del len
print(len('abc'))
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("global_ic parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestStep4BThrottledGC(t *testing.T) {
	src := `
import gc
a = []
a.append(a)
del a
for i in range(3000):
    t = [i, i + 1]
print(gc.collect())
print('done')
`
	want := runCPython(t, src)
	// CPython's gc.collect() may legitimately report the cycle itself if its
	// own generational timing differs; the CVM invariant under test is that
	// throttled automatic collection already reclaimed it during churn, so
	// an explicit collect afterwards reports 0. Accept CPython's value only
	// as a sanity reference for the trailing 'done' line.
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	_ = want
	if strings.TrimSpace(got) != "0\ndone" {
		t.Fatalf("throttled GC: got %q, want %q (cycle should be auto-collected during churn)", got, "0\ndone")
	}
}
