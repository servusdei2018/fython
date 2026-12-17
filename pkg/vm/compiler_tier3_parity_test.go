package vm_test

import "testing"

func TestCompilerTier3IOStreamParity(t *testing.T) {
	runSnippet(t, `
import io, os, tempfile

s = io.StringIO("x")
assert s.encoding is None and s.errors is None
b = io.BytesIO(b"x")
assert not hasattr(b, "encoding") and not hasattr(b, "errors")

fd, path = tempfile.mkstemp()
os.close(fd)
try:
    for mode in ["r", "w", "a", "r+"]:
        f = open(path, mode)
        assert f.encoding == "utf-8", (mode, f.encoding)
        assert f.errors == "strict", (mode, f.errors)
        f.close()
    for mode in ["rb", "wb", "ab", "r+b"]:
        f = open(path, mode)
        assert not hasattr(f, "encoding"), mode
        assert not hasattr(f, "errors"), mode
        f.close()
    f = open(path, "r", encoding="latin-1", errors="replace")
    assert f.encoding == "latin-1" and f.errors == "replace"
    f.reconfigure(encoding="utf-8", errors="ignore")
    assert f.encoding == "utf-8" and f.errors == "ignore"
    f.close()
    raw = io.BytesIO(b"xy")
    tw = io.TextIOWrapper(raw, encoding="latin-1", errors="ignore")
    assert tw.encoding == "latin-1" and tw.errors == "ignore"
    assert tw.seekable()
    tw.close()
finally:
    os.unlink(path)

for mode, expected in [("r", "underlying stream is not seekable"), ("rb", "File or stream is not seekable.")]:
    r, w = os.pipe()
    os.write(w, b"abc")
    os.close(w)
    f = os.fdopen(r, mode)
    try:
        assert not f.seekable(), mode
        try:
            f.seek(0)
        except io.UnsupportedOperation as e:
            assert str(e) == expected, (mode, str(e))
        else:
            raise AssertionError("seek(0) succeeded on pipe")
    finally:
        f.close()
`)
}

func TestCompilerTier3SourceCompileParity(t *testing.T) {
	runSnippet(t, `
import ast

d = {}
assert eval(b"1+2") == 3
assert eval(bytearray(b"1+2")) == 3
assert eval(memoryview(b"1+2")) == 3
assert compile(b"1+2", "<s>", "eval") is not None
assert compile(bytearray(b"1+2"), "<s>", "eval") is not None

exec(b"\xef\xbb\xbfx=7", d)
assert d["x"] == 7
exec(b"# coding: latin-1\nx=\"caf\xe9\"", d)
assert d["x"] == "café"
exec(b"# comment\n# coding: latin-1\nx=\"caf\xe9\"", d)
assert d["x"] == "café"
exec(b"# coding: cp1252\nx=\"\x80\"", d)
assert d["x"] == "€"

try:
    eval("\ufeff1+2")
except SyntaxError as e:
    assert "non-printable" in str(e), str(e)
else:
    raise AssertionError("str BOM accepted")

try:
    compile(b"\xef\xbb\xbf# coding: latin-1\nx=1", "<s>", "exec")
except SyntaxError as e:
    assert "encoding problem: iso-8859-1 with BOM" in str(e), str(e)
else:
    raise AssertionError("BOM with incompatible cookie accepted")

try:
    compile(b"# coding: bogus-xyz\nx=1", "<s>", "exec")
except SyntaxError as e:
    assert "unknown encoding: bogus-xyz" in str(e), str(e)
else:
    raise AssertionError("unknown cookie accepted")

for src in [b"x=1\x00", "x=1\x00"]:
    try:
        compile(src, "<s>", "exec")
    except SyntaxError as e:
        assert "null bytes" in str(e), str(e)
    else:
        raise AssertionError("null byte source accepted")

try:
    compile(b"x=\"caf\xe9\"", "<s>", "exec")
except SyntaxError as e:
    assert "Non-UTF-8 code" in str(e), str(e)
else:
    raise AssertionError("invalid UTF-8 source accepted")

try:
    compile(b"x=1\n\xef\xbb\xbfy=2", "<s>", "exec")
except SyntaxError as e:
    assert "non-printable" in str(e), str(e)
else:
    raise AssertionError("mid-source BOM accepted")

compile('x=1\ny="\ufeff"', "<s>", "exec")
assert compile(ast.parse("1+2", mode="eval"), "<s>", "eval") is not None
assert compile(ast.parse("1+2", mode="eval"), filename="<s>", mode="eval") is not None
`)
}

func TestCompilerTier3ImportNoneAndWalkParity(t *testing.T) {
	runSnippet(t, `
import os, sys, tempfile, shutil, importlib, importlib.resources

saved = sys.modules.get("json", "MISSING")
sys.modules["json"] = None
try:
    try:
        importlib.import_module("json")
    except ModuleNotFoundError as e:
        assert str(e) == "import of json halted; None in sys.modules", str(e)
    else:
        raise AssertionError("import_module accepted None sentinel")
    try:
        importlib.resources.files("json")
    except ModuleNotFoundError as e:
        assert str(e) == "import of json halted; None in sys.modules", str(e)
    else:
        raise AssertionError("resources accepted None sentinel")
    try:
        importlib.import_module("json.decoder")
    except ModuleNotFoundError as e:
        assert str(e) == "No module named 'json.decoder'; 'json' is not a package", str(e)
    else:
        raise AssertionError("child import accepted None package")
finally:
    if saved == "MISSING":
        sys.modules.pop("json", None)
    else:
        sys.modules["json"] = saved

base = tempfile.mkdtemp()
try:
    for rel in ["Fictional/Liliput", "right/Fictional/Liliput",
                "posix/Fictional/Liliput", "Fictional/right/NotExcluded", "UTC"]:
        p = os.path.join(base, *rel.split("/"))
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "wb") as f:
            f.write(b"x")
    out = set()
    it = os.walk(base)
    assert iter(it) is it
    for root, dirs, files in it:
        if root == base:
            if "right" in dirs:
                dirs.remove("right")
            if "posix" in dirs:
                dirs.remove("posix")
        for name in files:
            out.add(os.path.relpath(os.path.join(root, name), base))
    assert sorted(out) == ["Fictional/Liliput", "Fictional/right/NotExcluded", "UTC"], sorted(out)
finally:
    shutil.rmtree(base)
`)
}

func TestCompilerTier3CodecsUTF16Parity(t *testing.T) {
	runSnippet(t, `
import codecs

assert codecs.utf_16_le_decode(b"\xff\xfeA\x00", "strict", False) == ("\ufeffA", 4)
assert codecs.utf_16_le_decode(b"\xff\xfeA\x00", "strict", True) == ("\ufeffA", 4)
assert codecs.utf_16_le_decode(b"A\x00", "strict", False) == ("A", 2)
assert codecs.utf_16_le_decode(b"\x00\xd8\x00\xdc", "strict", True) == ("\U00010000", 4)
assert codecs.utf_16_le_decode(b"\x00\xd8A\x00", "replace", True) == ("\ufffdA", 4)
assert codecs.utf_16_be_decode(b"\x00A", "strict", False) == ("A", 2)
assert codecs.utf_16_be_decode(b"\xd8\x00\xdc\x00", "strict", True) == ("\U00010000", 4)
assert codecs.utf_16_decode(b"\xff\xfeA\x00", "strict", False) == ("A", 4)
assert codecs.utf_16_decode(b"\xfe\xff\x00A", "strict", True) == ("A", 4)

for name, data, final, start, end, reason in [
    ("utf_16_le_decode", b"A", True, 0, 1, "truncated data"),
    ("utf_16_le_decode", b"\x00\xd8", True, 0, 2, "unexpected end of data"),
    ("utf_16_le_decode", b"\x00\xdc", True, 0, 2, "illegal encoding"),
    ("utf_16_be_decode", b"\xd8\x00", True, 0, 2, "unexpected end of data"),
    ("utf_16_be_decode", b"\xd8\x00A\x00", True, 0, 2, "illegal UTF-16 surrogate"),
]:
    try:
        getattr(codecs, name)(data, "strict", final)
    except UnicodeDecodeError as e:
        assert (e.encoding, e.start, e.end, e.reason) == (
            name.replace("_decode", "").replace("_", "-"), start, end, reason), (
            e.encoding, e.start, e.end, e.reason)
    else:
        raise AssertionError("expected UnicodeDecodeError for " + name)
`)
}

func TestCompilerTier3CodecsUTF8Parity(t *testing.T) {
	runSnippet(t, `
import codecs

assert codecs.utf_8_decode(b"abc", "strict", False) == ("abc", 3)
assert codecs.utf_8_decode(b"\x80", "replace", True) == ("\ufffd", 1)
assert codecs.utf_8_decode(b"\xc3", "strict", False) == ("", 0)
assert codecs.utf_8_decode(b"\xc3", "replace", True) == ("\ufffd", 1)
assert codecs.utf_8_decode(b"\xe2\x82", "strict", False) == ("", 0)
assert codecs.utf_8_decode(b"\xe2\x82", "replace", True) == ("\ufffd", 2)
assert codecs.utf_8_decode(b"\xe2\x82A", "replace", False) == ("\ufffdA", 3)
assert codecs.utf_8_decode(b"\xed\xa0\x80", "replace", False) == ("\ufffd\ufffd\ufffd", 3)

cases = [
    (b"\x80", True, 0, 1, "invalid start byte",
     "'utf-8' codec can't decode byte 0x80 in position 0: invalid start byte"),
    (b"\xc3", True, 0, 1, "unexpected end of data",
     "'utf-8' codec can't decode byte 0xc3 in position 0: unexpected end of data"),
    (b"\xe2\x82", True, 0, 2, "unexpected end of data",
     "'utf-8' codec can't decode bytes in position 0-1: unexpected end of data"),
    (b"\xe2\x82A", False, 0, 2, "invalid continuation byte",
     "'utf-8' codec can't decode bytes in position 0-1: invalid continuation byte"),
    (b"\xed\xa0\x80", False, 0, 1, "invalid continuation byte",
     "'utf-8' codec can't decode byte 0xed in position 0: invalid continuation byte"),
]
for data, final, start, end, reason, msg in cases:
    try:
        codecs.utf_8_decode(data, "strict", final)
    except UnicodeDecodeError as e:
        assert (e.encoding, e.start, e.end, e.reason) == ("utf-8", start, end, reason)
        assert e.object == data
        assert str(e) == msg, str(e)
    else:
        raise AssertionError("expected UnicodeDecodeError")
`)
}

func TestCompilerTier3HashableAndReduceParity(t *testing.T) {
	runSnippet(t, `
from collections.abc import Hashable

unhashable = [[], {}, set(), bytearray(), {}.keys(), {}.items()]
for v in unhashable:
    assert not isinstance(v, Hashable), type(v)
    try:
        hash(v)
    except TypeError:
        pass
    else:
        raise AssertionError("hash succeeded for " + type(v).__name__)
for v in [(), frozenset(), "s", b"b", 1]:
    assert isinstance(v, Hashable), type(v)

class MyInt(int):
    pass
class MyList(list):
    pass
class MyDict(dict):
    pass
for x in [MyInt(3), MyList([1, 2]), MyDict({1: 2})]:
    r = x.__reduce_ex__(2)
    assert r[1][0].__name__ == type(x).__name__
    assert r[2] is None
assert MyList([1, 2]).__reduce_ex__(2)[3] is not None
assert MyDict({1: 2}).__reduce_ex__(2)[4] is not None
`)
}

func TestCompilerTier3RecursiveReprParity(t *testing.T) {
	runSnippet(t, `
class A:
    def __init__(self, x):
        self.x = x
    def __repr__(self):
        try:
            return "A(foo=%r, bar=%r)" % (self.x, self.x)
        except RuntimeError:
            return "A(...)"

v = {}
a = A(v)
v[a] = a
assert repr(v) == "{A(foo={...}, bar={...}): A(foo={...}, bar={...})}", repr(v)
assert str(v) == repr(v)

v = []
a = A(v)
v.append(a)
assert repr(v) == "[A(foo=[...], bar=[...])]", repr(v)

v = set()
a = A(v)
v.add(a)
assert repr(v) == "{A(foo=set(...), bar=set(...))}", repr(v)

v = {}
a = A(v)
v["k"] = v
assert repr(v) == "{'k': {...}}", repr(v)
`)
}
