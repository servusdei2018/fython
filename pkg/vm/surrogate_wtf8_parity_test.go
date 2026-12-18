package vm_test

import (
	"bytes"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/vm"
)

func TestLoneSurrogateRuntimeParity(t *testing.T) {
	assertTier2Parity(t, `
s = "\ud800"
t = "a\udc80b"
u = "\udc80"
print(repr(s), len(s), ord(s), repr(chr(0xd800)), repr(chr(0xdfff)), len(chr(0xdfff)))
print(repr(t), len(t), repr(u), len(u), ord(u))
for errs in ("ignore", "replace", "backslashreplace", "surrogatepass", "surrogateescape", "xmlcharrefreplace"):
    try:
        print("enc-s", errs, s.encode("utf-8", errs))
    except Exception as e:
        print("enc-s", errs, type(e).__name__, getattr(e, "start", None), getattr(e, "end", None), getattr(e, "reason", None))
    try:
        print("enc-t", errs, t.encode("utf-8", errs))
    except Exception as e:
        print("enc-t", errs, type(e).__name__, getattr(e, "start", None), getattr(e, "end", None), getattr(e, "reason", None))
for data in (b"\xed\xa0\x80", b"a\xed\xa0\x80b", b"\xed\xa0", b"\xa0\x80"):
    for errs in ("strict", "ignore", "replace", "backslashreplace", "surrogatepass", "surrogateescape"):
        try:
            print("dec", data.hex(), errs, repr(data.decode("utf-8", errs)), len(data.decode("utf-8", errs)))
        except Exception as e:
            print("dec", data.hex(), errs, type(e).__name__, getattr(e, "start", None), getattr(e, "end", None), getattr(e, "reason", None))
`)
}

func TestLoneSurrogateFycV14RoundTrip(t *testing.T) {
	src := `
VALUE = "\ud800"
MIX = "x\udfffb"
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	raw, err := vm.SerializeCodeObject(co, uint64(len(src)), 12345, vm.ComputeSourceHash([]byte(src)))
	if err != nil {
		t.Fatalf("SerializeCodeObject failed: %v", err)
	}
	co2, hdr, err := vm.DeserializeCodeObject(raw)
	if err != nil {
		t.Fatalf("DeserializeCodeObject failed: %v", err)
	}
	if hdr.Version != 14 {
		t.Fatalf("fyc version = %d, want 14", hdr.Version)
	}
	v := vm.NewVM()
	v.RunCode(co2)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		t.Fatalf("unhandled exception: %v", exc)
	}
	for name, want := range map[string][]byte{
		"VALUE": {0xED, 0xA0, 0x80},
		"MIX":   {'x', 0xED, 0xBF, 0xBF, 'b'},
	} {
		got, ok := v.GetGlobal(name)
		if !ok {
			t.Fatalf("global %q missing after .fyc round-trip", name)
		}
		if b := []byte(got.AsString()); !bytes.Equal(b, want) {
			t.Fatalf("global %q bytes = % x, want % x", name, b, want)
		}
	}
}
