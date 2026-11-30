package vm_test

import "testing"

// TestSREAlternationDispatchEndToEnd drives capture-bearing and otherwise
// DFA-ineligible multi-branch alternations through the Python-visible re
// surface, exercising the compile-time first-byte dispatch table in
// asciiMatcher.run: overlapping first bytes with exact leftmost-first
// precedence, backtracking from a failed earlier branch, nullable/anchored
// branches, backrefs/look-arounds, named groups, pos/endpos windows and
// shared-Regexp concurrency. Expected values are CPython 3.15 outputs.
func TestSREAlternationDispatchEndToEnd(t *testing.T) {
	runSnippet(t, `
import re
import threading

# 1. Overlapping first bytes: (foo)x fails, (fo)o wins with group 2 set.
m = re.match(r'(foo)x|(fo)o|bar', 'foo')
assert m.group(0) == 'foo'
assert m.group(1) is None
assert m.group(2) == 'fo'
assert m.lastindex == 2

# 2. Disjoint multi-branch search + dead byte.
p = re.compile(r'cat|dog|bird|fish|mouse')
assert p.search('xxbirdxx').group(0) == 'bird'
assert p.search('zzz') is None
assert p.search('xxcatdog').group(0) == 'cat'

# 3. Leftmost-first with a shared prefix: shorter alternative wins search,
#    longest wins fullmatch only when the shorter cannot reach endpos.
assert re.search(r'a|ab|abc', 'xabc').group(0) == 'a'
assert re.fullmatch(r'a|ab|abc', 'abc').group(0) == 'abc'
assert re.fullmatch(r'a|ab|abc', 'ab').group(0) == 'ab'
assert re.match(r'ab|a|b', 'ab').group(0) == 'ab'

# 4. IGNORECASE folding across branches.
assert re.search(r'(?i)Foo|Bar|Baz|Qux', 'xBARx').group(0) == 'BAR'
assert re.search(r'(?i)Foo|Bar|Baz|Qux', 'quux') is None

# 5. Character classes across branches (shared candidate lists).
assert re.findall(r'[0-9]+|[a-z]+|[A-Z]+|\s+', 'ab 12 CD') == ['ab', ' ', '12', ' ', 'CD']

# 6. Escaped metacharacters.
assert re.findall(r'\.|\*|\+|\?', 'a.b*c+d?e') == ['.', '*', '+', '?']

# 7. Nullable / empty-matching branches.
assert re.match(r'a||b|c', 'b').group(0) == ''
assert re.match(r'a||b|c', 'a').group(0) == 'a'
assert re.fullmatch(r'a||b|c', 'b').group(0) == 'b'
assert re.fullmatch(r'a|b*|c|d', 'bbb').group(0) == 'bbb'
assert re.match(r'a|b*|c|d', 'c').group(0) == ''
assert re.match(r'a|b*|c|d', 'bbb').group(0) == 'bbb'

# 8. Anchored branches.
assert re.search(r'^a|b|c$', 'zzbzz').group(0) == 'b'
assert re.search(r'^a|b|c$', 'a').group(0) == 'a'
assert re.search(r'^a|b|c$', 'xc').group(0) == 'c'
assert re.search(r'\ba|\bb|\bc', ' b').group(0) == 'b'

# 9. Backreferences and look-arounds across branches.
m = re.search(r'(a)\1|(b)\2|(c)(?=d)|e', 'xccd')
assert m.group(0) == 'c'
assert m.lastindex == 3
assert re.search(r'(a)\1|(b)\2|(c)\3|(d)', 'dd').group(0) == 'd'

# 10. Named groups / groupdict.
m = re.match(r'(?P<x>foo)|(?P<y>bar)|(?P<z>baz)', 'baz')
assert m.groupdict() == {'x': None, 'y': None, 'z': 'baz'}
assert m.lastindex == 3

# 11. finditer spans and findall.
assert [mm.span() for mm in re.finditer(r'foo|for|far|bar|baz', 'foo bar baz for')] == [
    (0, 3), (4, 7), (8, 11), (12, 15)]
assert re.findall(r'(foo)|(bar)|(baz)', 'foo bar baz') == [
    ('foo', '', ''), ('', 'bar', ''), ('', '', 'baz')]

# 12. sub and split.
assert re.sub(r'cat|dog|bird', 'pet', 'a cat and a dog and a bird') == 'a pet and a pet and a pet'
assert re.split(r'cat|dog|bird', 'catXdogYbird') == ['', 'X', 'Y', '']

# 13. Sliced pos/endpos windows, including pos == endpos.
q = re.compile(r'cat|dog|bird|fish|mouse')
assert q.search('xxcat', 2).group(0) == 'cat'
assert q.search('xxcat', 3) is None
assert q.search('xxcat', 3, 3) is None
assert q.search('xxcat', 0, 3) is None
assert q.match('cat', 0).group(0) == 'cat'
assert q.match('xcat', 0) is None

# 14. Nested alternation with a dead inner byte must backtrack into the outer
#     branch (restoring the outer choice frame) and still match.
m = re.match(r'((?:dog|cat|bird))X|((?:qux|quux|quuux))', 'qux')
assert m.group(0) == 'qux'
assert m.group(1) is None
assert m.group(2) == 'qux'
assert m.lastindex == 2

# 15. Concurrency: one compiled Regexp shared across Python threads.
shared = re.compile(r'foo|for|far|bar|baz')
results = [None] * 4
def worker(idx):
    acc = 0
    for _ in range(2000):
        mm = shared.search('xxfooxxbarxxfarxx')
        if mm.group(0) == 'foo':
            acc += 1
    results[idx] = acc
threads = [threading.Thread(target=worker, args=(i,)) for i in range(4)]
for th in threads:
    th.start()
for th in threads:
    th.join()
assert results == [2000, 2000, 2000, 2000]
`)
}
