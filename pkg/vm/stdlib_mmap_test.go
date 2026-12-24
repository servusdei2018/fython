package vm_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestMmapAnonymousFileAndZeroCopyBuffer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mmap_fixture.bin")
	initData := []byte("0123456789abcdef")
	if err := os.WriteFile(path, initData, 0600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	src := fmt.Sprintf(`
import binascii, io, mmap, os, struct

# 1. Anonymous read/write mmap, slicing, seek/tell/find/readline, context manager
with mmap.mmap(-1, 64) as mm:
    assert len(mm) == 64
    assert mm.size() == 64
    assert not mm.closed
    mm[0:11] = b"hello\nworld"
    assert mm.tell() == 0
    assert mm.readline() == b"hello\n"
    assert mm.tell() == 6
    assert mm.read(5) == b"world"
    assert mm.find(b"world", 0) == 6
    mm.seek(0)
    assert mm.read_byte() == ord("h")
    mm.write_byte(ord("E"))
    assert mm[0:5] == b"hEllo"
    # Zero-copy memoryview write-through + BufferError while exported
    mv = memoryview(mm)
    mv[0:5] = b"HELLO"
    assert mm[0:5] == b"HELLO"
    close_err = False
    try:
        mm.close()
    except BufferError:
        close_err = True
    assert close_err
    mv.release()
assert mm.closed
anon_ok = True

# 2. File-backed mmap with length == 0 (fstat) + flush + write-through to disk
path = %q
with open(path, "r+b") as f:
    mm2 = mmap.mmap(f.fileno(), 0)
    assert len(mm2) == 16
    assert mm2[:] == b"0123456789abcdef"
    mm2[0:4] = b"ABCD"
    mm2.flush()
    mm2.close()
with open(path, "rb") as f:
    disk = f.read()
assert disk == b"ABCD456789abcdef"
file_ok = True

# 3. 4 GiB anonymous PROT_READ zero-copy buffer export (no physical RAM copy)
mm4g = mmap.mmap(-1, 1 << 32, prot=mmap.PROT_READ)
assert len(mm4g) == (1 << 32)
mv4g = memoryview(mm4g)
assert len(mv4g) == (1 << 32)
assert bytes(mv4g[0:16]) == b"\x00" * 16
assert bytes(mv4g[(1 << 32) - 16:]) == b"\x00" * 16
ro_close_err = False
try:
    mm4g.close()
except BufferError:
    ro_close_err = True
assert ro_close_err
mv4g.release()
mm4g.close()
assert mm4g.closed
fourgib_ok = True

# 4. BytesIO.getbuffer() live write-through + BufferError on write/truncate/close
bio = io.BytesIO(b"hello world")
bmv = bio.getbuffer()
assert bytes(bmv) == b"hello world"
bmv[0:5] = b"HELLO"
assert bio.getvalue() == b"HELLO world"
for fn in (lambda: bio.write(b"!"), lambda: bio.truncate(5), lambda: bio.close()):
    got_err = False
    try:
        fn()
    except BufferError:
        got_err = True
    assert got_err
bmv.release()
bio.seek(6)
bio.write(b"WORLD")
assert bio.getvalue() == b"HELLO WORLD"
bio.truncate(5)
assert bio.getvalue() == b"HELLO"
bio.close()
bytesio_ok = True

# 5. struct + binascii zero-copy over memoryview, BytesIO.getbuffer(), and mmap
ba = bytearray(16)
mv = memoryview(ba)
struct.pack_into("<II", mv, 4, 0x11223344, 0x55667788)
assert struct.unpack_from("<II", mv, 4) == (0x11223344, 0x55667788)
assert struct.unpack("<II", mv[4:12]) == (0x11223344, 0x55667788)
assert list(struct.iter_unpack("<I", mv[4:12])) == [(0x11223344,), (0x55667788,)]
assert binascii.hexlify(mv[4:12]) == b"4433221188776655"
assert binascii.crc32(mv[4:12]) == binascii.crc32(bytes(ba[4:12]))
assert binascii.a2b_base64(binascii.b2a_base64(mv[4:12])) == bytes(ba[4:12])

mm3 = mmap.mmap(-1, 16)
struct.pack_into("<4I", mm3, 0, 10, 20, 30, 40)
assert struct.unpack_from("<4I", mm3, 0) == (10, 20, 30, 40)
assert list(struct.iter_unpack("<I", mm3)) == [(10,), (20,), (30,), (40,)]
assert binascii.hexlify(mm3)[:8] == b"0a000000"
mm3.close()

mm_ro = mmap.mmap(-1, 16, prot=mmap.PROT_READ)
ro_pack_err = False
try:
    struct.pack_into("<I", mm_ro, 0, 1)
except TypeError:
    ro_pack_err = True
assert ro_pack_err
assert struct.unpack_from("<I", mm_ro, 0) == (0,)
mm_ro.close()
struct_binascii_ok = True
`, path)

	eng, v := runPySource(t, src)
	defer eng.ReleaseVM(v)

	for _, name := range []string{"anon_ok", "file_ok", "fourgib_ok", "bytesio_ok", "struct_binascii_ok"} {
		got, ok := v.Globals().Get(val.InternString(name))
		if !ok || !got.IsBool() || !got.AsBool() {
			t.Fatalf("%s = %v (ok=%v), want True", name, got, ok)
		}
	}
}
