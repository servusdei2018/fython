package vm_test

import "testing"

func TestTextIOWrapperKwargsAndIteration(t *testing.T) {
	runSnippet(t, `
import io

buf = io.BytesIO(b"first\nsecond\n")
tw = io.TextIOWrapper(buf, write_through=True, line_buffering=False, encoding="utf-8", errors="strict")
assert tw.encoding == "utf-8"
assert tw.errors == "strict"
assert iter(tw) is tw
assert next(tw) == "first\n"
assert list(tw) == ["second\n"]

class NamedWrapper(io.TextIOWrapper):
    def __init__(self, buffer, name, **kwargs):
        super().__init__(buffer, **kwargs)
        self._name = name

nw = NamedWrapper(io.BytesIO(b"alpha\nbeta\n"), name="<stdin>", encoding="utf-8")
assert next(nw) == "alpha\n"
assert list(nw) == ["beta\n"]
`)
}

func TestOpenIntegerFD(t *testing.T) {
	runSnippet(t, `
import os, tempfile

fd, path = tempfile.mkstemp()
try:
    with open(fd, "w", encoding="utf-8", errors="strict") as f:
        f.write("fd-payload")
    with open(path, "r", encoding="utf-8") as f:
        assert f.read() == "fd-payload"
finally:
    if os.path.exists(path):
        os.remove(path)
`)
}

func TestCodecsStreamWriterAndReader(t *testing.T) {
	runSnippet(t, `
import codecs, io

info = codecs.lookup("utf-8")
writer_cls = info[3]
reader_cls = info[2]
assert callable(writer_cls)
assert callable(reader_cls)

buf = io.BytesIO()
w = writer_cls(buf)
w.write("caf\u00e9")
w.writelines([" ", "ok"])
assert buf.getvalue() == "caf\u00e9 ok".encode("utf-8")

buf.seek(0)
r = reader_cls(buf)
assert r.read() == "caf\u00e9 ok"
`)
}

func TestMathLdexpBigIntOverflow(t *testing.T) {
	runSnippet(t, `
import math

big = 10 ** 400
try:
    math.ldexp(big, 1)
    assert False, "expected OverflowError"
except OverflowError:
    pass

try:
    math.ldexp(1.0, 2000)
    assert False, "expected OverflowError"
except OverflowError:
    pass
`)
}

func TestSSLContextHostFlagsAndMinimumVersion(t *testing.T) {
	runSnippet(t, `
import _ssl, ssl

assert _ssl.HOSTFLAG_NEVER_CHECK_SUBJECT == 0x20
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
assert ctx.hostname_checks_common_name is True
ctx.hostname_checks_common_name = False
assert ctx.hostname_checks_common_name is False
ctx.hostname_checks_common_name = True
assert ctx.hostname_checks_common_name is True
ctx.minimum_version = ssl.TLSVersion.TLSv1_2
assert ctx.minimum_version == ssl.TLSVersion.TLSv1_2
`)
}
