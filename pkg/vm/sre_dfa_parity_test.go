package vm_test

import "testing"

// TestSREASCIIDFAEndToEnd drives capture-free ASCII patterns through the
// Python-visible re surface (match/search/fullmatch/finditer/findall/sub/split)
// so the ASCII DFA dispatch wired into ExecASCIIIntoWithState is exercised end
// to end. Expected values are CPython 3.15 outputs.
func TestSREASCIIDFAEndToEnd(t *testing.T) {
	runSnippet(t, `
import re

# leftmost-first priority, greedy loops and alternation
assert re.match(r'(?:a|ab)+', 'ab').group(0) == 'a'
assert re.fullmatch(r'a|ab', 'ab').group(0) == 'ab'
assert re.match(r'a+b|a', 'aa').group(0) == 'a'
assert re.match(r'a+b|a', 'aab').group(0) == 'aab'
assert re.search(r'(?:a|b)*c', 'aaabc').group(0) == 'aaabc'
assert re.match(r'a*ab', 'aaab').group(0) == 'aaab'
assert re.match(r'(?:ab|a)*', 'abaab').group(0) == 'abaab'
assert re.fullmatch(r'a{2,5}', 'aaaa').group(0) == 'aaaa'
assert re.search(r'.*end', 'hello end').group(0) == 'hello end'
assert re.search(r'.*end', 'x\nend').group(0) == 'end'
assert re.fullmatch(r'\d{1,3}(?:\.\d{1,3})*', '1.2.3').group(0) == '1.2.3'

# iteration surfaces
assert re.findall(r'[a-z]+', 'ab cd ef') == ['ab', 'cd', 'ef']
assert [m.group(0) for m in re.finditer(r'(?:ab|a)', 'abaab')] == ['ab', 'a', 'ab']
assert re.findall(r'(?:a|b)*', 'abab') == ['abab', '']
assert re.sub(r'a+', 'X', 'aa b aaa c') == 'X b X c'
assert re.sub(r'x*', '-', 'abc') == '-a-b-c-'
assert re.split(r'\s+', 'a  b   c') == ['a', 'b', 'c']
assert re.split(r'(,)', 'a,b,c') == ['a', ',', 'b', ',', 'c']

# pos / endpos window bounded
assert re.compile(r'(?:ab|a)*').match('abaabxx', 0, 5).group(0) == 'abaab'
assert re.compile(r'a*ab').search('zzab', 2, 4).group(0) == 'ab'

# ineligible constructs still behave (backtracker fallback)
assert re.match(r'(a|ab)+', 'ab').group(0) == 'a'
assert re.search(r'.*?end', 'xendyend').group(0) == 'xend'

# anchors / boundary contexts through the DFA
assert re.match(r'\bfoo\b', 'foo bar').group(0) == 'foo'
assert re.search(r'\bfoo\b', 'a foo b').group(0) == 'foo'
assert re.search(r'\Bfoo\B', 'xfooy').group(0) == 'foo'
assert re.search(r'\w+\b', 'abc def').group(0) == 'abc'
assert re.match(r'^[a-z]+$', 'abc').group(0) == 'abc'
assert re.match(r'^[a-z]+$', 'abc\n').group(0) == 'abc'
assert re.search(r'a$', 'ba\n').group(0) == 'a'
assert re.match(r'a$', 'a\n').group(0) == 'a'
assert re.fullmatch(r'a$', 'a\n') is None
assert re.search(r'(?m)^b', 'a\nb').group(0) == 'b'
assert [m.group(0) for m in re.finditer(r'(?m)^\w+$', 'ab\ncd\nef')] == ['ab', 'cd', 'ef']
assert re.findall(r'\b\w+\b', 'one two three') == ['one', 'two', 'three']
assert re.search(r'\Aabc\Z', 'abc').group(0) == 'abc'
assert re.search(r'\Aabc\Z', 'xabc') is None
assert re.findall(r'\d+\b', '12 34x 5') == ['12', '5']
assert re.match(r'\b', 'a').group(0) == ''
assert re.compile(r'\b').match('a b', 1, 2).group(0) == ''
assert re.compile(r'a$').search('xa\nb', 0, 2).group(0) == 'a'
assert re.compile(r'(?m)^').search('a\nb', 2, 3).group(0) == ''
`)
}

// TestSREASCIIDFABytesFallback checks byte subjects containing >= 0x80 fall
// back (never the 7-bit DFA) and keep CPython behavior.
func TestSREASCIIDFABytesFallback(t *testing.T) {
	runSnippet(t, `
import re

assert re.match(rb'\w+', b'caf\xe9').group(0) == b'caf'
assert re.findall(rb'[\x80-\xff]+', b'a\xe9\xe8b') == [b'\xe9\xe8']
assert re.fullmatch(rb'[a-z]{2,}', b'ab') is not None
assert re.fullmatch(rb'[a-z]{2,}', b'a\xe9') is None
assert re.sub(rb'a+', b'X', b'aa\xe9aaa') == b'X\xe9X'
`)
}

// TestSREASCIIDFAConcurrentThreads stresses concurrent first-build plus
// lock-free reads of the same compiled pattern across Python threads.
func TestSREASCIIDFAConcurrentThreads(t *testing.T) {
	runSnippet(t, `
import re, threading

pat = re.compile(r'(?:ab|a)*c')
text = 'abaababababc' * 4
errors = []

def worker():
    for _ in range(2000):
        m = pat.search(text)
        if m is None or m.group(0) != 'abaababababc':
            errors.append(m)
            return

ts = [threading.Thread(target=worker) for _ in range(8)]
for th in ts:
    th.start()
for th in ts:
    th.join()

assert errors == [], errors
`)
}
