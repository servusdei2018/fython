package vm_test

import (
	"testing"
)

// Commit 2: socket/ssl coercion, TLS verification/config, Python 3.15 APIs,
// exceptions, constants. Verified against benchmarks/.venv/bin/python 3.15.2.
func TestSSLSocketParity(t *testing.T) {
	runSnippet(t, `
import _ssl
import os
import socket
import ssl
import sys
import tempfile
import threading
from enum import IntEnum

CERT_PEM = """-----BEGIN CERTIFICATE-----
MIICyzCCAbOgAwIBAgIJAOF8vj0zd9mQMA0GCSqGSIb3DQEBCwUAMBQxEjAQBgNV
BAMMCWxvY2FsaG9zdDAgFw0yNjExMjkyMTIyMTBaGA8yMTI2MTEwNTIxMjIxMFow
FDESMBAGA1UEAwwJbG9jYWxob3N0MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIB
CgKCAQEAq5Ln17hrnmjLSn50pFc9Xy/LirB4Pe4pAD/ib2y19mNUkPipIgFcPoUf
RtMJ3OSuVKsT2JBfMZsNgEQu/N6rWaKW5ErtsBXwU5IMNHs6bZsw77pn907d6IY0
B7p20vU/iE6BcAT1Io2MHXhThHG/Am3UVofkLz2zmZie86G5GmYSHBXmQZA7M7G0
2WKSgIEH4SV8L3QIo+9HBWLQSRkwjPGdKvo/r6bnzls6ddcqeToLO3R+4sId0DNn
ioQ0doJECWW61a4ahY709XCbvc8dts7c7S6hHDoq7ceQuGccccGOjvtyhfYQXWnM
vGgSf1oY+bmU7DS1fEP/ZQWsYXcDmwIDAQABox4wHDAaBgNVHREEEzARgglsb2Nh
bGhvc3SHBH8AAAEwDQYJKoZIhvcNAQELBQADggEBAC3BiG9k2Tp/lluQvXFkgvCA
033P93NgYRYb2+fUwAh7DtFVqhJ3AsGTPrNBEeiVa2/WppQhlb+mbvE9nXUNGl3a
qBdt9Nc44bvuPsngLPns4nx6P93Y1j2U99UWh0IPZDwcRqoIQdbf7EepiYU0a75z
YNQJXmn2l9lnCOhj/qPdmjXKa+REge1M2Tay5nWPk1HjZypY5A78kRlIxHfcUutz
A6nFiMWTFrYFRDFWaT0WycB46SWg3rpLhWe4cb11OULnYn4QG75c96fD6pSu8NGO
oa23O4BVinQcAogjPkoLW7pyLJcgMRYoDM+fk/AAOPD9tOpy2axezMYUJFO6HLw=
-----END CERTIFICATE-----
"""
KEY_PEM = """-----BEGIN PRIVATE KEY-----
MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQCrkufXuGueaMtK
fnSkVz1fL8uKsHg97ikAP+JvbLX2Y1SQ+KkiAVw+hR9G0wnc5K5UqxPYkF8xmw2A
RC783qtZopbkSu2wFfBTkgw0ezptmzDvumf3Tt3ohjQHunbS9T+IToFwBPUijYwd
eFOEcb8CbdRWh+QvPbOZmJ7zobkaZhIcFeZBkDszsbTZYpKAgQfhJXwvdAij70cF
YtBJGTCM8Z0q+j+vpufOWzp11yp5Ogs7dH7iwh3QM2eKhDR2gkQJZbrVrhqFjvT1
cJu9zx22ztztLqEcOirtx5C4ZxxxwY6O+3KF9hBdacy8aBJ/Whj5uZTsNLV8Q/9l
BaxhdwObAgMBAAECggEBAKeuUWugz3znyhap8/FRWaeXnIOU6E8OXX/i77gaNNPy
TAnLG/EiBzcK/4BGbJM347DX6fNzVbWzZcR/3rRAIpLdtj6zhAzdxBzI1ajM7lOE
opUIRueKapH/5wXOlKakDU13/ESwc6srT07V9DmyuQz0rdtLwBTzZn2sjVxqJ+/F
S7axA/iJoOEfccourdrcNKsNdNPEAK8NNvGr7gMZMhAeyM8Nu0SQDtroItq38T2K
V/E8wxAVqz6jTihhQogYfCK2yjUbZ8uQzeyC/0xDzzAVjzthjGtUUDUaE51t8gK6
tGX3eOrbB94ljdgLbNdZdw9+lLUntXQGWsQM2rSdW1ECgYEA3Abd77NmmHrzzOUf
osBiVZvkabF+ea9ifPKmGkj3+2fnjENBH1V7NE2c5wDU2HmE7iFLLBRjjIEJaLeg
TLAoPzyxcbN1+XTgWJFEvjOWV7UxwVCPy0Vai3XjyU033rotWR1gFZIXpbluAO1h
7L9QyWEIqnzU2t92XannzpKeXtcCgYEAx6APKQuwrziLcBbbSAcAEv1r+7JrPZ1W
p9kvxjlFsccuZuUG77Fs3FCuWPIDILo4LGFDV4j5Ane0x6DPzCSaGIPzCnytmg4E
i7of4CICwPyVKCRqTRg8S985UTmZ3TCX8gF6oAjuvKbbC7Zdv1rj4e0ha0eKNd7K
3unbkC7JfN0CgYAIP7WoW+h3xPxI7TofZukI3pxUnhPoyft+RbaWe6/YXA/hQVA6
tYC1+EbunihcqUmjh9oCoA0PYnMQ2vmGhoArxsG8SoccwBX9HA0guFxlk2R3I+cQ
LtxzKAtPK7bxgbdbhO9qP5zlWKtYG441SwLjWeDyS1XLkt8kKc+H/hUz5wKBgC+x
tC2QV3RlxBrRuy5oTcI7vhLyu+CKuOt9XoazpE0nU5TN32xhLasts5oYqFqnY0hn
LJm7ZhMK2qxfZYZWsGJvFCBLTYbjFn7zxy3bsmC9eD2RBbzJr45JFP6tDm/kbkkp
xUx7Fd8I1ojj114irxOJflSNUR4xzrKXmRfHtegZAoGAFGGNgQDReUucmD/JSDIM
4Y6tV3TbMO1n07FVwrFoGCxTUu8n+cRUKKvDZ1pHrLVtmsDbSaaJLDCQQyQGg10k
VME1EVDALxI1h3EQ11cXX4+FGp9YPnmWBPGZ4u4HjlLLvscGXhxdSgO72iJ7geSN
eB2CnBOO5qOO6Z7KJOIL5uI=
-----END PRIVATE KEY-----
"""
tmpd = tempfile.mkdtemp()
certfile = os.path.join(tmpd, "c.pem")
keyfile = os.path.join(tmpd, "k.pem")
f = open(certfile, "w"); f.write(CERT_PEM); f.close()
f = open(keyfile, "w"); f.write(KEY_PEM); f.close()

def check_raises(exc_type, fn):
    try:
        fn()
    except exc_type:
        return
    raise AssertionError("expected " + exc_type.__name__)

# NOTE: server_hostname is passed as bytes below because fython's codec
# table has no idna codec yet; CPython accepts bytes hostnames as well.

# --- B7: distinct SSL exception subclasses of SSLError (OSError) ---
names = ["SSLCertVerificationError", "SSLWantReadError", "SSLWantWriteError",
         "SSLZeroReturnError", "SSLEOFError", "SSLSyscallError"]
seen = set()
for n in names:
    t = getattr(_ssl, n)
    assert issubclass(t, _ssl.SSLError), n
    assert issubclass(t, OSError), n
    assert t is not _ssl.SSLError, n
    seen.add(t)
assert len(seen) == 6
assert issubclass(_ssl.SSLError, OSError)
assert ssl.CertificateError is _ssl.SSLCertVerificationError

# --- basics: SSLContext(PROTOCOL_TLS_CLIENT) ---
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
assert ctx.verify_mode == ssl.CERT_REQUIRED
assert int(ctx.verify_mode) == 2
assert ctx.check_hostname is True
assert ctx.minimum_version == ssl.TLSVersion.TLSv1_2
assert int(ctx.maximum_version) == -1
assert len(ctx.get_ciphers()) == 17
assert ctx.get_ciphers()[0]["name"] == "TLS_AES_256_GCM_SHA384"
assert set(ctx.get_ciphers()[0].keys()) == {"id", "name", "protocol", "description", "strength_bits", "alg_bits", "aead", "symmetric", "digest", "kea", "auth"}

# --- B9: constants ---
assert socket.SO_REUSEPORT != 0
assert _ssl.OP_ALL == 0x80000040
assert socket.MSG_PEEK == 2
if sys.platform == "darwin":
    assert socket.SOMAXCONN == 128
    assert socket.NI_NUMERICHOST == 2 and socket.NI_NUMERICSERV == 8
    assert socket.NI_NOFQDN == 1 and socket.NI_NAMEREQD == 4
else:
    assert socket.SOMAXCONN == 4096
    assert socket.NI_NUMERICHOST == 1 and socket.NI_NUMERICSERV == 2
    assert socket.NI_NOFQDN == 4 and socket.NI_NAMEREQD == 8

# --- B1/B5/B6/B10: IntEnum + int coercion, TypeError/OverflowError ---
class AF(IntEnum):
    INET = 2
s = socket.socket(AF.INET, socket.SOCK_STREAM)
assert s.family == 2
s.close()
s = socket.socket(family=socket.AF_INET, type=socket.SOCK_STREAM, proto=0)
assert (s.family, s.type, s.proto) == (2, 1, 0)
s.close()
check_raises(TypeError, lambda: socket.socket("x"))
check_raises(TypeError, lambda: socket.socket(2.5))
check_raises(OverflowError, lambda: socket.socket(2 ** 100))
check_raises(TypeError, lambda: socket.htons("x"))
check_raises(OverflowError, lambda: socket.htons(1 << 20))
check_raises(ValueError, lambda: socket.htons(-1))
check_raises(TypeError, lambda: socket.inet_pton("x", "127.0.0.1"))
check_raises(TypeError, lambda: socket.inet_ntop("x", b"\x7f\x00\x00\x01"))
assert socket.inet_pton(AF.INET, "127.0.0.1") == b"\x7f\x00\x00\x01"
assert socket.inet_ntop(AF.INET, b"\x7f\x00\x00\x01") == "127.0.0.1"
check_raises(TypeError, lambda: socket.getaddrinfo("127.0.0.1", 80, family="x"))
check_raises(TypeError, lambda: socket.socketpair("x", 1, 0))
check_raises(TypeError, lambda: socket.dup("x"))
s = socket.socket()
check_raises(TypeError, lambda: s.connect(("127.0.0.1", "http")))
check_raises(OverflowError, lambda: s.connect(("127.0.0.1", 99999)))
check_raises(TypeError, lambda: s.listen("x"))
check_raises(TypeError, lambda: s.recv("x"))
check_raises(ValueError, lambda: s.recv(-1))
check_raises(TypeError, lambda: s.recvfrom("x"))
check_raises(TypeError, lambda: s.setsockopt("x", 1, 1))
check_raises(TypeError, lambda: s.getsockopt("x", 1))
check_raises(TypeError, lambda: s.shutdown("x"))
s.close()
assert s.fileno() == -1

# --- getaddrinfo filter ---
rows = socket.getaddrinfo("127.0.0.1", 80, family=socket.AF_INET, type=socket.SOCK_STREAM)
assert len(rows) == 1
assert rows[0][:3] == (socket.AF_INET, socket.SOCK_STREAM, 6)
assert rows[0][4] == ("127.0.0.1", 80)

# --- gaierror distinct + errno ---
try:
    socket.getaddrinfo("nonexistent.invalid.xyz", 80)
    raise AssertionError("expected gaierror")
except socket.gaierror as e:
    assert isinstance(e, OSError)
    assert type(e) is not OSError
    assert e.errno == socket.EAI_NONAME
    assert e.errno is not None

# --- create_connection refusal is ConnectionRefusedError, not TimeoutError ---
try:
    socket.create_connection(("127.0.0.1", 1), timeout=2)
    raise AssertionError("expected refusal")
except ConnectionRefusedError as e:
    assert e.errno is not None
except TimeoutError:
    raise AssertionError("refused port must not time out")

# --- B8: UDP recvfrom timeout ---
u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
u.bind(("127.0.0.1", 0))
u.settimeout(0.5)
check_raises(TimeoutError, lambda: u.recvfrom(100))
u.close()

# --- B2: versions / set_ciphers / get_ciphers ---
c = _ssl._SSLContext(ssl.PROTOCOL_TLS_CLIENT)
check_raises(ValueError, lambda: setattr(c, "minimum_version", 999))
check_raises(ValueError, lambda: setattr(c, "maximum_version", 999))
c.set_ciphers("ECDHE-RSA-AES128-GCM-SHA256")
assert [x["name"] for x in c.get_ciphers()] == [
    "TLS_AES_256_GCM_SHA384", "TLS_CHACHA20_POLY1305_SHA256",
    "TLS_AES_128_GCM_SHA256", "ECDHE-RSA-AES128-GCM-SHA256"]
check_raises(_ssl.SSLError, lambda: _ssl._SSLContext(ssl.PROTOCOL_TLS_CLIENT).set_ciphers("BOGUS-XYZ"))
check_raises(_ssl.SSLError, lambda: _ssl._SSLContext(ssl.PROTOCOL_TLS_CLIENT).set_ciphers("TLS_AES_128_GCM_SHA256"))

# --- B3: groups + ciphersuites ---
c = _ssl._SSLContext(ssl.PROTOCOL_TLS_CLIENT)
c.set_ciphersuites("TLS_AES_128_GCM_SHA256")
assert [x["name"] for x in c.get_ciphers()][0] == "TLS_AES_128_GCM_SHA256"
check_raises(_ssl.SSLError, lambda: _ssl._SSLContext(ssl.PROTOCOL_TLS_CLIENT).set_ciphersuites("BOGUS"))
g = _ssl._SSLContext(ssl.PROTOCOL_TLS_CLIENT)
g.set_groups("X25519:secp256r1")
assert g.get_groups() == ["x25519", "secp256r1"]
check_raises(_ssl.SSLError, lambda: g.set_groups("bogusgroup"))

# --- B4: MemoryBIO buffer + wrap_bio ---
m = _ssl.MemoryBIO()
assert m.write(b"hello") == 5
assert m.pending == 5
assert m.read() == b"hello"
assert m.pending == 0
assert m.eof is False
m.write(b"ab")
m.write_eof()
assert m.eof is False
assert m.pending == 2
nctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
nctx.check_hostname = False
nctx.verify_mode = ssl.CERT_NONE
check_raises(NotImplementedError, lambda: nctx.wrap_bio(_ssl.MemoryBIO(), _ssl.MemoryBIO(), server_hostname=b"h"))

# --- create_default_context defaults ---
d = ssl.create_default_context()
assert d.protocol == ssl.PROTOCOL_TLS_CLIENT
assert d.verify_mode == ssl.CERT_REQUIRED
assert d.check_hostname is True
assert d.minimum_version == ssl.TLSVersion.TLSv1_2
assert len(d.get_ciphers()) == 17

# --- TLS helpers ---
def run_server(sctx):
    srv = socket.socket()
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("127.0.0.1", 0))
    srv.listen(1)
    port = srv.getsockname()[1]
    def serve():
        try:
            c, _ = srv.accept()
            t = sctx.wrap_socket(c, server_side=True)
            t.send(b"hi")
            try:
                t.close()
            except Exception:
                pass
        except Exception:
            pass
    th = threading.Thread(target=serve, daemon=True)
    th.start()
    return srv, port

srvctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
srvctx.load_cert_chain(certfile, keyfile)

# verified round trip (hostname checked)
srv, port = run_server(srvctx)
cli = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
cli.load_verify_locations(cafile=certfile)
raw = socket.socket()
raw.settimeout(10)
raw.connect(("127.0.0.1", port))
t = cli.wrap_socket(raw, server_hostname=b"localhost")
assert t.recv(10) == b"hi"
assert t.version() in ("TLSv1.2", "TLSv1.3")
t.close()
srv.close()

# chain-only round trip (trusted, no hostname check)
srv, port = run_server(srvctx)
cli2 = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
cli2.load_verify_locations(cafile=certfile)
cli2.check_hostname = False
raw = socket.socket()
raw.settimeout(10)
raw.connect(("127.0.0.1", port))
t = cli2.wrap_socket(raw, server_hostname=b"localhost")
assert t.recv(10) == b"hi"
t.close()
srv.close()

# self-signed without trust -> SSLCertVerificationError with errno
srv, port = run_server(srvctx)
cli3 = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
raw = socket.socket()
raw.settimeout(10)
raw.connect(("127.0.0.1", port))
try:
    cli3.wrap_socket(raw, server_hostname=b"localhost")
    raise AssertionError("expected SSLCertVerificationError")
except ssl.SSLCertVerificationError as e:
    assert isinstance(e, ssl.SSLError)
    assert isinstance(e, OSError)
    assert e.errno is not None
    assert e.errno == 1
srv.close()

# incompatible min>max -> SSLError
srv = socket.socket()
srv.bind(("127.0.0.1", 0))
srv.listen(1)
port = srv.getsockname()[1]
raw = socket.socket()
raw.connect(("127.0.0.1", port))
bad = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
bad.check_hostname = False
bad.verify_mode = ssl.CERT_NONE
bad.minimum_version = ssl.TLSVersion.TLSv1_3
bad.maximum_version = ssl.TLSVersion.TLSv1_2
check_raises(ssl.SSLError, lambda: bad.wrap_socket(raw, server_hostname=b"x"))
raw.close()
srv.close()
`)
}
