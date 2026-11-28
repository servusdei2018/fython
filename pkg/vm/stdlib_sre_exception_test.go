package vm_test

import "testing"

func TestSreException(t *testing.T) {
	runSnippet(t, `
import re

def check_raises(exc_type, fn):
    try:
        fn()
    except exc_type:
        return
    raise AssertionError(f"expected {exc_type.__name__} to be raised")

# Module-level wrappers with invalid regex syntax must raise re.PatternError, never SIGSEGV
check_raises(re.PatternError, lambda: re.match("(", "a"))
check_raises(re.PatternError, lambda: re.search("(", "a"))
check_raises(re.PatternError, lambda: re.fullmatch("(", "a"))
check_raises(re.PatternError, lambda: re.findall("(", "a"))
check_raises(re.PatternError, lambda: re.finditer("(", "a"))
check_raises(re.PatternError, lambda: re.split("(", "a"))
check_raises(re.PatternError, lambda: re.sub("[", "x", "a"))
check_raises(re.PatternError, lambda: re.subn("[", "x", "a"))

# Non-string/bytes pattern arguments raise TypeError
check_raises(TypeError, lambda: re.search(1, "a"))
check_raises(TypeError, lambda: re.match(1, "a"))
check_raises(TypeError, lambda: re.fullmatch(1, "a"))
check_raises(TypeError, lambda: re.findall(1, "a"))
check_raises(TypeError, lambda: re.finditer(1, "a"))
check_raises(TypeError, lambda: re.split(1, "a"))
check_raises(TypeError, lambda: re.sub(1, "x", "a"))
check_raises(TypeError, lambda: re.subn(1, "x", "a"))
check_raises(TypeError, lambda: re.escape(1))

# bytes/str pattern-subject mismatches raise TypeError
check_raises(TypeError, lambda: re.match(b"a", "a"))
check_raises(TypeError, lambda: re.search("a", b"a"))
check_raises(TypeError, lambda: re.findall(b"a", "a"))
check_raises(TypeError, lambda: re.finditer("a", b"a"))
check_raises(TypeError, lambda: re.split(b"a", "a"))
check_raises(TypeError, lambda: re.sub("a", "b", b"a"))
check_raises(TypeError, lambda: re.sub(b"a", "b", b"a"))
check_raises(TypeError, lambda: re.sub("a", lambda m: 123, "a"))

# Pattern descriptor & argument binding errors raise TypeError
p = re.compile("a")
check_raises(TypeError, lambda: re.Pattern.match(123, "a"))
check_raises(TypeError, lambda: p.match())
check_raises(TypeError, lambda: p.match("a", bogus=1))
`)
}
