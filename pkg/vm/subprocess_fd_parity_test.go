package vm_test

import (
	"testing"
)

// Commit 3: subprocess FD handling, errno, strict text encoding.
func TestSubprocessFDParity(t *testing.T) {
	runSnippet(t, `
import os
import subprocess

# run(..., stdout=DEVNULL)
res = subprocess.run(["/bin/echo", "hi"], stdout=subprocess.DEVNULL)
assert res.returncode == 0
assert res.stdout is None

# pass_fds exact-number (fd>=5) reading fdDATA
r, w = os.pipe()
assert r >= 5, r
assert w >= 5, w
os.write(w, b"fdDATA")
os.close(w)
res = subprocess.run(["sh", "-c", "cat /dev/fd/%d" % r], pass_fds=(r,), stdout=subprocess.PIPE)
assert res.stdout == b"fdDATA", res.stdout
os.close(r)

# close_fds no leak (/dev/fd flat x50)
def count_fds():
    return len(os.listdir("/dev/fd"))
before = count_fds()
for _ in range(50):
    rr = subprocess.run(["sh", "-c", "true"], close_fds=True)
    assert rr.returncode == 0
after = count_fds()
assert after == before, (before, after)

# missing exe errno==2 + strerror/filename
try:
    subprocess.run(["/nonexistent_xyz_12345_nope"])
    assert False, "expected FileNotFoundError"
except FileNotFoundError as e:
    assert e.errno == 2, e.errno
    assert e.filename is not None and "nonexistent_xyz_12345_nope" in e.filename, e.filename
    assert "No such file" in e.strerror, e.strerror
    assert "[Errno 2]" in str(e), str(e)

# text+encoding=latin-1 -> 'é\\n'
res = subprocess.run(["sh", "-c", "printf '\\351\\n'"], stdout=subprocess.PIPE, text=True, encoding="latin-1")
assert res.stdout == "\u00e9\n", repr(res.stdout)

# invalid UTF-8 strict -> UnicodeDecodeError via TextIOWrapper.read
proc = subprocess.Popen(["sh", "-c", "printf '\\377\\n'"], stdout=subprocess.PIPE, text=True, encoding="utf-8", errors="strict")
try:
    out = proc.stdout.read()
    proc.wait()
    assert False, "expected UnicodeDecodeError, got %r" % (out,)
except UnicodeDecodeError:
    proc.wait()
`)
}
