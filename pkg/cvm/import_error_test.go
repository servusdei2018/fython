//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
)

func TestImportErrorStructuredMetadataZeroLeak(t *testing.T) {
	v := NewVM()
	co, err := compiler.CompileString(`
try:
    import _fython_missing_unit_89
except ImportError as exc:
    top_type = type(exc).__name__
    top_msg = exc.msg
    top_name = exc.name
    top_path_is_none = exc.path is None

direct = ImportError('msg', name='n', path='p')
direct_type = type(direct).__name__
direct_msg = direct.msg
direct_name = direct.name
direct_path = direct.path
empty = ImportError('')
empty_args_len = len(empty.args)
empty_msg = empty.msg
nonstr = ImportError('m', name=42, path=['p'])
nonstr_name = nonstr.name
nonstr_path = nonstr.path
try:
    ImportError('m', unknown=1)
except TypeError as exc:
    unknown_keyword = str(exc)
`)
	if err != nil {
		v.Close()
		t.Fatalf("compile failed: %v", err)
	}
	h, err := v.Exec(co)
	if err != nil {
		v.Close()
		t.Fatalf("exec failed: %v", err)
	}
	if h != nil {
		h.Release()
	}

	stringGlobals := map[string]string{
		"top_type":        "ModuleNotFoundError",
		"top_msg":         "No module named '_fython_missing_unit_89'",
		"top_name":        "_fython_missing_unit_89",
		"direct_type":     "ImportError",
		"direct_msg":      "msg",
		"direct_name":     "n",
		"direct_path":     "p",
		"empty_msg":       "",
		"unknown_keyword": "ImportError() got an unexpected keyword argument 'unknown'",
	}
	for name, want := range stringGlobals {
		h, ok := v.GetGlobal(name)
		if !ok {
			v.Close()
			t.Fatalf("missing global %s", name)
		}
		got := h.ToGo()
		h.Release()
		if got != want {
			v.Close()
			t.Fatalf("%s = %#v, want %#v", name, got, want)
		}
	}
	if h, ok := v.GetGlobal("top_path_is_none"); !ok || h.ToGo() != true {
		if h != nil {
			h.Release()
		}
		v.Close()
		t.Fatal("top_path_is_none is not true")
	} else {
		h.Release()
	}
	if h, ok := v.GetGlobal("empty_args_len"); !ok || h.ToGo() != int64(1) {
		if h != nil {
			h.Release()
		}
		v.Close()
		t.Fatal("empty ImportError args length is not 1")
	} else {
		h.Release()
	}
	if h, ok := v.GetGlobal("nonstr_name"); !ok || h.ToGo() != int64(42) {
		if h != nil {
			h.Release()
		}
		v.Close()
		t.Fatal("non-string ImportError name was not preserved")
	} else {
		h.Release()
	}
	if h, ok := v.GetGlobal("nonstr_path"); !ok || h.ToGo() == nil {
		if h != nil {
			h.Release()
		}
		v.Close()
		t.Fatal("non-string ImportError path was not preserved")
	} else {
		h.Release()
	}

	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
