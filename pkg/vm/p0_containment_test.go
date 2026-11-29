package vm_test

import (
	"testing"
)

func TestP0SqliteErrors(t *testing.T) {
	runSnippet(t, `
import sqlite3
for q in ["select count( from t", "insert into t values", "select '"]:
    try:
        c = sqlite3.connect(":memory:")
        c.execute(q)
        raise AssertionError("expected error for " + q)
    except Exception as e:
        assert "OperationalError" in type(e).__name__ or "OperationalError" in str(type(e).__mro__), e
`)
}

func TestP0BytesDecode(t *testing.T) {
	runSnippet(t, `
try:
    b'\xff'.decode('ascii')
    raise AssertionError("expected UnicodeDecodeError")
except UnicodeDecodeError as e:
    assert e.encoding == 'ascii'
    assert e.start == 0
    assert e.end == 1
    assert e.object == b'\xff'
`)
}

func TestP0SslRandBytes(t *testing.T) {
	runSnippet(t, `
import ssl
assert ssl.RAND_bytes(0) == b""
try:
    ssl.RAND_bytes(-1)
    raise AssertionError("expected ValueError")
except ValueError:
    pass
try:
    ssl.RAND_bytes(2147483648)
    raise AssertionError("expected OverflowError")
except OverflowError:
    pass
assert len(ssl.RAND_bytes(16)) == 16
`)
}

func TestP0ThreadingLiveness(t *testing.T) {
	runSnippet(t, `
import threading, time
e = threading.Event()
assert e.wait(timeout=0.05) == False
s = threading.Semaphore(0)
assert s.acquire(timeout=0.05) == False
l = threading.Lock()
assert l.acquire(timeout=0.05) == True
l.release()
rl = threading.RLock()
assert rl.acquire() == True
assert rl.acquire() == True
rl.release()
rl.release()
def setter():
    time.sleep(0.05)
    e.set()
threading.Thread(target=setter).start()
t0 = time.time()
assert e.wait(timeout=1.0) == True
assert (time.time() - t0) < 0.9
`)
}

func TestP0MultiprocessingBasics(t *testing.T) {
	runSnippet(t, `
import multiprocessing as mp
l = mp.RLock()
assert l.acquire() == True
assert l.acquire() == True
l.release()
l.release()
q = mp.Queue()
try:
    q.get(timeout=0.05)
    raise AssertionError("expected Empty")
except Exception as e:
    assert "Empty" in type(e).__name__
lk = mp.Lock()
assert lk.acquire(timeout=0.05) == True
lk.release()
def work(x):
    return x * 2
p = mp.Process(target=work, args=(1000,))
p.start()
p.join(timeout=5)
assert p.is_alive() == False
p2 = mp.Process(target=work, args=(1,))
p2.start()
p2.terminate()
p2.join(timeout=5)
assert p2.is_alive() == False
assert p2.exitcode == -15
`)
}

func TestP0SocketPair(t *testing.T) {
	runSnippet(t, `
import socket
a, b = socket.socketpair()
a.send(b"hi")
assert b.recv(10) == b"hi"
a.close()
b.close()
c, d = socket.socketpair()
fd = c.detach()
import os
os.close(fd)
d.close()
`)
}

func TestP0MimeAndLike(t *testing.T) {
	runSnippet(t, `
from email.mime.base import MIMEBase
m = MIMEBase('application', 'octet-stream')
try:
    m.set_payload(b'\x00\xff hello')
except UnicodeDecodeError:
    pass
from email.mime.text import MIMEText
try:
    m2 = MIMEText('caf\u00e9')
except UnicodeDecodeError:
    m2 = MIMEText('cafe')
import sqlite3
c = sqlite3.connect(':memory:')
c.execute('create table t(a text)')
c.execute("insert into t values ('hello')")
rows = list(c.execute("select * from t where a like 'h%'"))
assert len(rows) == 1
rows2 = list(c.execute("select * from t where a like '%Q'"))
assert rows2 == []
`)
}

func TestP0Futures50(t *testing.T) {
	runSnippet(t, `
from concurrent.futures import ThreadPoolExecutor, as_completed
def square(x):
    return x * x
with ThreadPoolExecutor(max_workers=4) as ex:
    fs = [ex.submit(square, x) for x in range(50)]
    out = []
    for f in as_completed(fs, timeout=20):
        out.append(f.result())
    assert len(out) == 50
    assert sorted(out) == sorted([x*x for x in range(50)])
`)
}
