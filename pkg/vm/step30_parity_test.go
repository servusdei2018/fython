package vm_test

import "testing"

// TestStep30ZipImporterFiles covers zipimporter._get_files (the CPython
// 3.13+ TOC accessor jinja2 PackageLoader.list_templates relies on) and
// find_spec loader identity for zip-origin packages.
func TestStep30ZipImporterFiles(t *testing.T) {
	runSnippet(t, `
import os, sys, tempfile, zipfile, zipimport, importlib.util, importlib.resources
d = tempfile.mkdtemp()
zp = os.path.join(d, "pkg.zip")
with zipfile.ZipFile(zp, "w") as z:
    z.writestr("t_pack/__init__.py", "")
    z.writestr("t_pack/templates/test.html", "BAR\n")
    z.writestr("t_pack/templates/foo/test.html", "FOO\n")
sys.path.insert(0, zp)
spec = importlib.util.find_spec("t_pack")
assert isinstance(spec.loader, zipimport.zipimporter), spec.loader
assert spec.loader.archive == zp, spec.loader.archive
files = spec.loader._get_files()
assert "t_pack/templates/test.html" in files, sorted(files)
assert "t_pack/templates/" in files or "t_pack/templates" in files, sorted(files)
root = importlib.resources.files("t_pack")
assert root.joinpath("templates/test.html").read_text(encoding="utf-8").strip() == "BAR"
data = spec.loader.get_data(spec.origin.replace("__init__.py", "templates/foo/test.html"))
assert data == b"FOO\n", data
zi = zipimport.zipimporter(zp)
assert isinstance(zi.find_spec("t_pack").loader, zipimport.zipimporter)
`)
}

// TestStep30TextIOWrapperNameMode covers name/mode forwarding to the
// underlying buffer and the best-effort setter tokenize.open relies on.
func TestStep30TextIOWrapperNameMode(t *testing.T) {
	runSnippet(t, `
import io, os, tempfile
fd, path = tempfile.mkstemp()
try:
    with os.fdopen(fd, "wb") as f:
        f.write(b"data")
    with io.open(path, "r", encoding="utf-8") as f:
        assert f.name == path, f.name
    raw = io.open(path, "rb")
    tw = io.TextIOWrapper(raw, encoding="utf-8")
    assert tw.name == path, tw.name
    tw.mode = "r"
    assert tw.read() == "data"
    tw.close()
finally:
    os.remove(path)
`)
}
