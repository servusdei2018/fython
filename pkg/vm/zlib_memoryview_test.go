package vm_test

import "testing"

func TestZlibMemoryViewInput(t *testing.T) {
	runSnippet(t, `
import zlib

payload = b"hello contiguous memoryview payload"
comp = zlib.compress(payload)
assert zlib.decompress(memoryview(comp)) == payload
assert zlib.decompress(memoryview(bytearray(comp))) == payload
assert zlib.decompress(memoryview(b"xx" + comp + b"yy")[2:-2]) == payload
assert zlib.crc32(memoryview(payload)) == zlib.crc32(payload)
assert zlib.adler32(memoryview(payload)) == zlib.adler32(payload)
assert zlib.compress(memoryview(payload)) == comp

mv = memoryview(bytearray(comp))
mv.release()
try:
    zlib.decompress(mv)
    assert False, "expected error on released memoryview"
except Exception:
    pass
`)
}
