package vm_test

import "testing"

// TestTier3BytesPredicatesCodecsAndSetReduce verifies bytes predicates,
// str % width/precision, _codecs.encode callable metadata/pickling, raw
// unicode escape encoding and set deepcopy support.
func TestTier3BytesPredicatesCodecsAndSetReduce(t *testing.T) {
	runSnippet(t, `
import copy, pickle

assert b"123".isdigit() and not b"12a".isdigit()
assert b"abc".isalpha() and not b"ab1".isalpha()
assert b"a1".isalnum() and not b"a!".isalnum()
assert b" \t\n".isspace() and not b" x".isspace()
assert bytearray(b"42").isdigit()
assert not b"".isdigit() and not b"".isalpha()

assert "%*.*f" % (8, 2, 3.14159) == "    3.14"
assert "%.*s" % (3, "abcdef") == "abc"
assert "%*d" % (5, 42) == "   42"

import _codecs
assert _codecs.encode.__module__ == "_codecs"
assert _codecs.encode.__name__ == "encode"
assert _codecs.encode.__qualname__ == "encode"
assert _codecs.encode("abc") == b"abc"
assert "中é".encode("raw_unicode_escape") == b"\\u4e2d\xe9"
for proto in (0, 1, 2, 3, 4, 5):
    assert pickle.loads(pickle.dumps(b"hello\x00world", protocol=proto)) == b"hello\x00world"

s = {1, 2, 3}
c = copy.deepcopy(s)
assert c == s and type(c) is set
`)
}

// TestTier3DatetimeCtimeReduceAndOSEnviron verifies date/datetime ctime,
// time pickle reduce, the write-through _Environ mapping, and TZ handling.
func TestTier3DatetimeCtimeReduceAndOSEnviron(t *testing.T) {
	runSnippet(t, `
import copy, datetime, os, pickle, time

assert datetime.date(2024, 6, 15).ctime() == "Sat Jun 15 00:00:00 2024"
assert datetime.datetime(2024, 6, 15, 12, 30, 45).ctime() == "Sat Jun 15 12:30:45 2024"
tm = datetime.time(12, 30, 45, 123456)
assert pickle.loads(pickle.dumps(tm)) == tm

key = "FYTHON_TIER3_ENV_TEST"
old = os.environ.get(key)
try:
    os.environ[key] = "abc"
    assert os.getenv(key) == "abc"
    assert key in os.environ and os.environ[key] == "abc"
    assert len(os.environ) > 0
    assert os.environ == dict(os.environ)
    assert os.environ.copy()[key] == "abc"
    assert copy.copy(os.environ)[key] == "abc"
    assert copy.deepcopy(os.environ)[key] == "abc"
    assert os.environ.setdefault(key, "zzz") == "abc"
    assert os.environ.pop(key) == "abc"
    assert os.getenv(key) is None
    os.environ.update({key: "u"})
    assert os.getenv(key) == "u"
finally:
    if old is None:
        os.environ.pop(key, None)
    else:
        os.environ[key] = old

old_tz = os.environ.get("TZ")
try:
    os.environ["TZ"] = "GMT"
    time.tzset()
    assert time.tzname == ("GMT", "GMT")
    assert time.timezone == 0 and time.altzone == 0
    os.environ["TZ"] = "EST5EDT,M3.2.0,M11.1.0"
    time.tzset()
    assert time.tzname == ("EST", "EDT")
    assert time.localtime(1710054000).tm_isdst == 1
finally:
    if old_tz is None:
        os.environ.pop("TZ", None)
    else:
        os.environ["TZ"] = old_tz
    time.tzset()
`)
}

// TestTier3FilecmpNetrcFDAndIO covers filecmp, netrc, real-fd registration
// after many pipe allocations, raw fd stat, and buffered raw dispatch.
func TestTier3FilecmpNetrcFDAndIO(t *testing.T) {
	runSnippet(t, `
import filecmp, io, netrc, os, shutil, tempfile

class R(io.RawIOBase):
    def __init__(self):
        self.data = b"hello"
    def readable(self):
        return True
    def readinto(self, b):
        n = min(len(b), len(self.data))
        b[:n] = self.data[:n]
        self.data = self.data[n:]
        return n

r = R()
br = io.BufferedReader(r)
assert br.read(3) == b"hel"
assert br.read() == b"lo"
assert isinstance(r, io.RawIOBase)
assert isinstance(r, io.IOBase)
assert not isinstance(r, io.BufferedIOBase)

d = tempfile.mkdtemp()
pipes = []
try:
    f1 = os.path.join(d, "a")
    f2 = os.path.join(d, "b")
    f3 = os.path.join(d, "c")
    for p, data in ((f1, b"hello"), (f2, b"hello"), (f3, b"other")):
        with open(p, "wb") as f:
            f.write(data)
    assert filecmp.cmp(f1, f2, shallow=False)
    assert not filecmp.cmp(f1, f3, shallow=False)
    match, mismatch, errors = filecmp.cmpfiles(d, d, ["a"], shallow=True)
    assert match == ["a"] and mismatch == [] and errors == []

    np = os.path.join(d, "netrc")
    with open(np, "w") as f:
        f.write("machine example.com login aaaa password bbbb\ndefault login d password p\n")
    n = netrc.netrc(np)
    assert n.authenticators("example.com") == ("aaaa", "", "bbbb")
    assert n.authenticators("other.com") == ("d", "", "p")

    for _ in range(40):
        pipes.append(os.pipe())
    fd, path = tempfile.mkstemp()
    os.write(fd, b"12345")
    assert os.fstat(fd).st_size == 5
    os.close(fd)
    with open(path, "rb") as f:
        assert os.fstat(f.fileno()).st_size == 5
        assert f.read() == b"12345"
    os.remove(path)
finally:
    for rfd, wfd in pipes:
        try:
            os.close(rfd)
        except OSError:
            pass
        try:
            os.close(wfd)
        except OSError:
            pass
    shutil.rmtree(d)
`)
}

// TestTier3ExtensionSuffixDiscovery verifies the PEP 754 .abi3t suffix is
// exposed through importlib.machinery/sysconfig on POSIX hosts.
func TestTier3ExtensionSuffixDiscovery(t *testing.T) {
	runSnippet(t, `
import importlib.machinery, os, sysconfig

if os.name == "posix":
    assert any(".abi3t" in s for s in importlib.machinery.EXTENSION_SUFFIXES)
    assert any(".abi3t" in s for s in sysconfig.get_config_var("EXTENSION_SUFFIXES"))
`)
}
