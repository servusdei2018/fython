package compiler

import (
	"bytes"
	"testing"
)

func TestLoneSurrogateLiteralWTF8(t *testing.T) {
	src := `
hi = "\ud800"
lo = "\udfff"
mix = "a\ud800b"
fstr = f"\udc80-{1 + 1}"
`
	_, v := runPython(t, src)
	check := func(name string, want []byte) {
		t.Helper()
		got, ok := v.GetGlobal(name)
		if !ok {
			t.Fatalf("global %q missing", name)
		}
		if b := []byte(got.AsString()); !bytes.Equal(b, want) {
			t.Fatalf("global %q bytes = % x, want % x", name, b, want)
		}
	}
	check("hi", []byte{0xED, 0xA0, 0x80})
	check("lo", []byte{0xED, 0xBF, 0xBF})
	check("mix", []byte{'a', 0xED, 0xA0, 0x80, 'b'})
	check("fstr", []byte{0xED, 0xB2, 0x80, '-', '2'})
}
