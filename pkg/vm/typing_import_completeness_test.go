package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestTypingImportCompleteness(t *testing.T) {
	eng, v := runPySource(t, `
from typing import NewType, Union
import dataclasses
import builtins

# NewType (no self binding)
U = NewType("U", int)
newtype_ok = (U(5) == 5 and isinstance(U(5), int) and U(5) + 1 == 6)

# Union normalize + identity + hash
u1 = int | None
u2 = None | int
union_eq_ok = (u1 == u2)
union_hash_ok = (hash(u1) == hash(u2))
union_dedup_ok = ((int | int) is int)
union_flat_ok = (repr(Union[int, Union[str, float]]) == "int | str | float")
union_repr_ok = (repr(list[int]) == "list[int]" and repr(tuple[int, ...]) == "tuple[int, ...]")

# Sentinel repr
sentinel_ok = (repr(builtins.sentinel("X")) == "X")
missing_ok = (repr(dataclasses.MISSING) == "MISSING")
kwonly_ok = (repr(dataclasses.KW_ONLY) == "KW_ONLY")

# ftplib + urllib ftp path
import ftplib
ftplib_ok = hasattr(ftplib, "FTP")
import urllib.request
import socket
old_timeout = socket.getdefaulttimeout()
socket.setdefaulttimeout(2)
ftp_err_ok = False
try:
    urllib.request.urlopen("ftp://127.0.0.1:1/x")
except Exception as e:
    ftp_err_ok = (type(e).__name__ == "URLError")
socket.setdefaulttimeout(old_timeout)

# __import__ submodule return
m1 = __import__("urllib.parse", fromlist=["urlparse"])
import_sub_ok = (m1.__name__ == "urllib.parse")
m2 = __import__("urllib.parse")
top_ok = (m2.__name__ == "urllib")
m3 = __import__("urllib", fromlist=["parse"])
sub_attr_ok = hasattr(m3, "parse")
m4 = __import__("os.path", fromlist=["*"])
star_ok = (m4 is not None)
`)
	defer eng.ReleaseVM(v)

	for _, name := range []string{
		"newtype_ok",
		"union_eq_ok", "union_hash_ok", "union_dedup_ok", "union_flat_ok", "union_repr_ok",
		"sentinel_ok", "missing_ok", "kwonly_ok",
		"ftplib_ok", "ftp_err_ok",
		"import_sub_ok", "top_ok", "sub_attr_ok", "star_ok",
	} {
		got, ok := v.Globals().Get(val.InternString(name))
		if !ok || !got.IsBool() || !got.AsBool() {
			t.Fatalf("%s = %v (ok=%v), want True", name, got, ok)
		}
	}
}
