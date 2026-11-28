package vm_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoUncatchableStdlibPanics(t *testing.T) {
	type allowKey struct {
		file string
		fn   string
	}
	// Exact allowlist of verified intentional/safe panic sites:
	// - R (re-panic at recovery boundary): stdlib_importlib.go (5), stdlib_zipimport.go (2), stdlib_tokenize.go (1)
	// - N (ctx == nil fallback): stdlib_collections.go (2), stdlib_json.go (1)
	// - I (impossible init-time NewType error): stdlib_socket.go (1), stdlib_ctypes_ctor.go (1)
	// - S (catchable string panics): stdlib_typing.go (1), stdlib_zoneinfo.go (2)
	allowlist := map[allowKey]int{
		{"stdlib_importlib.go", "initImportlibTypes"}:          3,
		{"stdlib_importlib.go", "createFrozenImportlibModule"}: 2,
		{"stdlib_zipimport.go", "initZipImportTypes"}:          2,
		{"stdlib_tokenize.go", "safeCallReadline"}:             1,
		{"stdlib_collections.go", "initCollectionsTypes"}:      2,
		{"stdlib_json.go", "decodeJSONBytes"}:                  1,
		{"stdlib_socket.go", "createSocketModule"}:             1,
		{"stdlib_ctypes_ctor.go", "makeArrayType"}:             1,
		{"stdlib_typing.go", "makeUnion"}:                      1,
		{"stdlib_zoneinfo.go", "initZoneInfoType"}:             2,
	}

	matches, err := filepath.Glob("stdlib_*.go")
	if err != nil {
		t.Fatalf("glob stdlib_*.go: %v", err)
	}
	if len(matches) == 0 {
		t.Fatal("expected stdlib_*.go files in pkg/vm")
	}

	observed := make(map[allowKey]int)
	fset := token.NewFileSet()

	for _, path := range matches {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		base := filepath.Base(path)

		for _, decl := range file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			fnName := fd.Name.Name
			// ast.Inspect walks all nested nodes including *ast.FuncLit closures.
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				ident, ok := call.Fun.(*ast.Ident)
				if !ok || ident.Name != "panic" {
					return true
				}
				key := allowKey{file: base, fn: fnName}
				observed[key]++
				if _, allowed := allowlist[key]; !allowed {
					pos := fset.Position(call.Pos())
					t.Errorf("uncatchable stdlib panic at %s:%d in %s", base, pos.Line, fnName)
				}
				return true
			})
		}
	}

	for key, want := range allowlist {
		got := observed[key]
		if got != want {
			t.Errorf("stale or mismatched allowlist entry (%s, %s): want %d panic(s), found %d",
				key.file, key.fn, want, got)
		}
	}
	for key, got := range observed {
		if want, ok := allowlist[key]; ok && got > want {
			t.Errorf("allowlist overflow for (%s, %s): allowed %d, found %d",
				key.file, key.fn, want, got)
		}
	}
}

func TestStdlibExceptionHygiene(t *testing.T) {
	runSnippet(t, `
import contextvars
import heapq
import csv
import zlib
import re
import marshal
import unicodedata
import socket
import sqlite3
import hashlib
import hmac
import io
import math
import signal
import asyncio
import ctypes
import fcntl
import gettext
import _thread
import threading
import codecs

def check_raises(exc_type, fn):
    try:
        fn()
    except exc_type:
        return
    raise AssertionError(f"expected {exc_type.__name__} to be raised")

def run_all():
    # contextvars
    ctx = contextvars.copy_context()
    check_raises(TypeError, lambda: ctx.get(123))
    check_raises(TypeError, lambda: contextvars.Context.copy(123))

    # heapq
    check_raises(TypeError, lambda: heapq.heappop(123))
    check_raises(TypeError, lambda: heapq.heapify("not a list"))

    # csv
    check_raises(csv.Error, lambda: csv.get_dialect("__no_such_dialect__"))
    check_raises(TypeError, lambda: csv.reader())
    check_raises(TypeError, lambda: csv.writer())

    # zlib
    check_raises(TypeError, lambda: zlib.compress(123))
    check_raises(TypeError, lambda: zlib.crc32(123))
    d = zlib.decompressobj()
    check_raises(zlib.error, lambda: d.decompress(b"\x78\x9c\xff\xff\xff\xff"))

    # re
    check_raises(re.PatternError, lambda: re.match("(", "a"))
    check_raises(TypeError, lambda: re.escape(123))

    # marshal
    check_raises(ValueError, lambda: marshal.dumps(object()))
    check_raises(EOFError, lambda: marshal.loads(b""))
    check_raises(ValueError, lambda: marshal.loads(b"\xff"))

    # unicodedata
    check_raises(TypeError, lambda: unicodedata.name(123))
    check_raises(TypeError, lambda: unicodedata.category("ab"))

    # socket
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    try:
        check_raises(TypeError, lambda: s.bind(123))
        s.close()
        check_raises(OSError, lambda: s.fileno())
    finally:
        s.close()

    # sqlite3
    conn = sqlite3.connect(":memory:")
    cur = conn.cursor()
    cur.close()
    check_raises(sqlite3.ProgrammingError, lambda: cur.fetchone())
    check_raises(sqlite3.ProgrammingError, lambda: cur.fetchall())
    conn.close()
    check_raises(sqlite3.ProgrammingError, lambda: conn.cursor())
    check_raises(sqlite3.ProgrammingError, lambda: conn.commit())

    # hashlib / hmac
    check_raises(ValueError, lambda: hmac.new(b"k", b"m", "__no_such_digest__"))

    # io
    class DummyIO(io.IOBase):
        pass
    dio = DummyIO()
    check_raises(io.UnsupportedOperation, lambda: dio.seek(0))
    check_raises(OSError, lambda: dio.seek(0))
    check_raises(ValueError, lambda: dio.seek(0))

    # math
    check_raises(TypeError, lambda: math.sqrt("x"))
    check_raises(TypeError, lambda: math.gcd(1.5, 2))
    check_raises(ValueError, lambda: math.sumprod([1, 2], [1]))

    # signal
    check_raises(OSError, lambda: signal.signal(signal.SIGKILL, signal.SIG_IGN))

    # asyncio
    async def boom():
        raise ValueError("boom")
    check_raises(ValueError, lambda: asyncio.run(boom()))

    # ctypes
    check_raises(OSError, lambda: ctypes.CDLL("/nonexistent/path/libdoesnotexist_xyz.so"))

    # fcntl / gettext
    check_raises(TypeError, lambda: fcntl.fcntl(0, "not_an_int"))
    check_raises(TypeError, lambda: gettext.gettext())

    # _thread / threading
    check_raises(TypeError, lambda: _thread.LockType.acquire(123))
    check_raises(TypeError, lambda: threading.Event.set(123))

    # codecs
    check_raises(UnicodeEncodeError, lambda: codecs.ascii_encode("\u0100"))
    check_raises(UnicodeEncodeError, lambda: codecs.latin_1_encode("\u0100"))
    strict_handler = codecs.lookup_error("strict")
    check_raises(ValueError, lambda: strict_handler(ValueError("bad")))
    check_raises(TypeError, lambda: strict_handler("not an exception"))

# Run inside nested function
def outer():
    def inner():
        run_all()
    inner()

# Run at top-level and inside nested function
run_all()
outer()
`)
}
