package vm_test

import "testing"

// TestRegexFirstByteAccelerationEndToEnd exercises the compile-time first-byte /
// prefix acceleration from Python: anchored match() fail-fast, search() and
// finditer() skip with pos/endpos, bytes vs str, a non-ASCII required prefix,
// and named-group accessors on matches produced through those paths.
func TestRegexFirstByteAccelerationEndToEnd(t *testing.T) {
	script := `
import re

# 1. Anchored match(text, pos[, endpos]) fail-fast versus genuine match.
p = re.compile("abc")
s = "xxabcxx"
assert p.match(s, 2).group(0) == "abc"
assert p.match(s, 3) is None
assert p.match(s, 0) is None
assert p.match(s, 2, 5).group(0) == "abc"
assert p.match(s, 2, 4) is None
assert p.match(s) is None  # match() without pos anchors at 0

# 2. search()/finditer() skip with pos/endpos.
assert p.search(s, 1).span() == (2, 5)
assert p.search(s, 3) is None
assert [m.span() for m in p.finditer(s)] == [(2, 5)]
assert [m.span() for m in p.finditer(s, 2, 5)] == [(2, 5)]
assert [m.span() for m in p.finditer(s, 3)] == []

q = re.compile("[abc]x")
t = "zzbxqax"
assert q.search(t).span() == (2, 4)
assert q.search(t, 4).span() == (5, 7)
assert q.search(t, 4, 6) is None
assert [m.span() for m in q.finditer(t)] == [(2, 4), (5, 7)]

# 3. bytes versus str.
pb = re.compile(b"abc")
assert pb.match(b"xxabcxx", 2).group(0) == b"abc"
assert pb.match(b"xxabcxx", 3) is None
assert pb.search(b"xxabcxx").span() == (2, 5)
assert pb.search(b"xxabcxx", 3) is None

# 4. Non-ASCII required prefix.
pu = re.compile("éé")
assert pu.search("aééb").span() == (1, 3)
assert pu.match("éé", 0).group(0) == "éé"
assert pu.match("aéé", 0) is None

# 5. Named groups through the accelerated paths.
pn = re.compile(r"(?P<year>\d{4})-(?P<mon>\d{2})")
m = pn.search("on 2024-05-06")
assert m.groupdict() == {"year": "2024", "mon": "05"}
assert m.lastgroup == "mon"
assert m.span("year") == (3, 7)
assert m.span(2) == (8, 10)
assert m.group("mon") == "05"
assert pn.match("2024-05", 3) is None
`
	runSnippet(t, script)
}
