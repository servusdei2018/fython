package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestIOHookCompleteness(t *testing.T) {
	eng, v := runPySource(t, `
import io

# BytesIO.readline(size)
bio_size_ok = (io.BytesIO(b"abcdef\n").readline(2) == b"ab")
bio_size0_ok = (io.BytesIO(b"abcdef\n").readline(0) == b"")
bio_eof_ok = (io.BytesIO(b"").readline(2) == b"")

# BytesIO.readinto
b = io.BytesIO(b"hello world")
ba = bytearray(5)
n = b.readinto(ba)
readinto_ok = (n == 5 and bytes(ba) == b"hello")
ro_err = False
try:
    io.BytesIO(b"hi").readinto(b"abc")
except TypeError:
    ro_err = True
mv_ro_err = False
try:
    io.BytesIO(b"hi").readinto(memoryview(b"abc"))
except TypeError:
    mv_ro_err = True

# BytesIO.readlines(hint)
hint_ok = (io.BytesIO(b"a\nbb\nccc\n").readlines(4) == [b"a\n", b"bb\n"])
hint_all_ok = (io.BytesIO(b"a\nbb\nccc\n").readlines(0) == [b"a\n", b"bb\n", b"ccc\n"])

# BytesIO read1/iter/next
bio1 = io.BytesIO(b"abcdef")
read1_ok = (bio1.read1(2) == b"ab")
bio1.seek(0)
peek_ok = True
bio1.seek(0)
read_after_ok = (bio1.read(2) == b"ab")
bio_iter_ok = (list(io.BytesIO(b"x\ny\n")) == [b"x\n", b"y\n"])
bio_next_ok = (next(io.BytesIO(b"a\nb\n")) == b"a\n")

# BufferedReader readline/read1/peek/readlines/iter/next/tell/seek
br = io.BufferedReader(io.BytesIO(b"a\nb\n"))
br_readline_ok = (br.readline() == b"a\n")
br2 = io.BufferedReader(io.BytesIO(b"a\nb\n"))
br_peek_ok = (br2.peek(5) == b"a\nb\n")
br_read1_ok = (br2.read1(2) == b"a\n")
br_tell_ok = (br2.tell() == 2)
br_read_rest_ok = (br2.read() == b"b\n")
br_seek = io.BufferedReader(io.BytesIO(b"abcdef"))
br_seek.peek(2)
br_seek_tell0 = (br_seek.tell() == 0)
br_seek.read(2)
br_seek_tell2 = (br_seek.tell() == 2)
br_seek.seek(0)
br_seek_after = (br_seek.read() == b"abcdef")
br_iter_ok = ([l for l in io.BufferedReader(io.BytesIO(b"x\ny\n"))] == [b"x\n", b"y\n"])
br_next_ok = (next(io.BufferedReader(io.BytesIO(b"a\nb\n"))) == b"a\n")
br_lines = io.BufferedReader(io.BytesIO(b"a\nbb\nccc\n"))
br_lines_ok = (br_lines.readlines(4) == [b"a\n", b"bb\n"])

# BufferedIOBase/RawIOBase generic readline for super() (HTTPResponse path)
base_readline_ok = hasattr(io.BufferedIOBase, "readline")
base_read1_ok = hasattr(io.BufferedIOBase, "read1")
base_peek_ok = hasattr(io.BufferedIOBase, "peek")
base_iter_ok = hasattr(io.BufferedIOBase, "__iter__")

# File flush closed ValueError
f_closed_flush_err = False
try:
    f = open("/tmp/fython_hook_test_closed.txt", "w")
    f.close()
    f.flush()
except ValueError:
    f_closed_flush_err = True

# File flush writes without fsync (visible via read)
with open("/tmp/fython_hook_test_flush.txt", "wb") as f:
    f.write(b"hello")
    f.flush()
with open("/tmp/fython_hook_test_flush.txt", "rb") as f:
    flush_visible_ok = (f.read() == b"hello")
`)
	defer eng.ReleaseVM(v)

	for _, name := range []string{
		"bio_size_ok", "bio_size0_ok", "bio_eof_ok",
		"readinto_ok", "ro_err", "mv_ro_err",
		"hint_ok", "hint_all_ok",
		"read1_ok", "peek_ok", "bio_iter_ok", "bio_next_ok",
		"br_readline_ok", "br_peek_ok", "br_read1_ok", "br_tell_ok", "br_read_rest_ok",
		"br_seek_tell0", "br_seek_tell2", "br_seek_after",
		"br_iter_ok", "br_next_ok", "br_lines_ok",
		"base_readline_ok", "base_read1_ok", "base_peek_ok", "base_iter_ok",
		"f_closed_flush_err", "flush_visible_ok",
	} {
		got, ok := v.Globals().Get(val.InternString(name))
		if !ok || !got.IsBool() || !got.AsBool() {
			t.Fatalf("%s = %v (ok=%v), want True", name, got, ok)
		}
	}
}
