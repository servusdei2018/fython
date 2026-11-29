package vm_test

import (
	"testing"
)

// Commit 1: pkg/val text/bytes/ordering/in + timezone.__str__
// Verified against benchmarks/.venv/bin/python 3.15.2.
func TestTextCodecParity(t *testing.T) {
	runSnippet(t, `
from email.charset import Charset
from email.header import decode_header, make_header
from email.message import EmailMessage
from datetime import timezone, timedelta
import quopri

# E-06: never hash needle
assert Charset("utf-8") in [Charset("utf-8")]
assert (Charset("utf-8") in (None, 'us-ascii')) is False
assert ([] in [None]) is False
assert ({} in [None]) is False

# E-02: narrow bytes splitlines
assert b"a\nb\rc\r\nd".splitlines() == [b'a', b'b', b'c', b'd']
assert b"a\nb".splitlines(True) == [b'a\n', b'b']
assert b"a\x0bb" .splitlines() == [b'a\x0bb']
assert bytearray(b"a\nb").splitlines() == [bytearray(b'a'), bytearray(b'b')]

# E-03/E-04: codecs
assert "caf\u00e9".encode("utf-8") == b'caf\xc3\xa9'
assert "caf\u00e9".encode("ascii", "ignore") == b'caf'
assert "caf\u00e9".encode("ascii", "replace") == b'caf?'
try:
    "caf\u00e9".encode("ascii")
    assert False
except UnicodeEncodeError:
    pass
assert b"\xff".decode("utf-8", "replace") == "\ufffd"
assert b"\xff".decode("latin-1") == "\u00ff"
assert b"\xff\xfeA\x00".decode("utf-16") == "A"
assert "\u00e9".encode("utf-16-le") == b'\xe9\x00'
assert "\u00e9".encode("cp1252") == b'\xe9'
assert "\u20ac".encode("cp1252") == b'\x80'
try:
    b"\xff".decode("utf-8")
    assert False
except UnicodeDecodeError:
    pass
# raw-unicode-escape via bytes()
assert bytes('caf\u00c3\u00a9', 'raw-unicode-escape') == b'caf\xc3\xa9'
# email
assert decode_header('=?utf-8?q?caf=C3=A9?=') == [(b'caf\xc3\xa9', 'utf-8')]
assert str(make_header(decode_header('=?utf-8?q?caf=C3=A9?='))) == 'caf\u00e9'
m = EmailMessage(); m.set_content("hi\n"); assert m.get_content() == 'hi\n'
assert quopri.decodestring(b"=41") == b'A'

# E-05: ordering
assert (b"a" < b"b") is True
assert (b"a" <= b"a") is True
assert (b"b" > b"a") is True
assert (bytearray(b"a") < b"b") is True
assert (b"a" < bytearray(b"b")) is True

# E-07
assert str(timezone(timedelta(hours=2))) == 'UTC+02:00'
assert str(timezone.utc) == 'UTC'

# ord bytes
assert ord(b'A') == 65
assert ord(bytearray(b'A')) == 65
`)
}
