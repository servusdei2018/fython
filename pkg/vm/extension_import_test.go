package vm_test

import (
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

const extensionCheckModuleC = `
static int extension_check_module(PyObject *m, const char *name) {
    if (PyModule_AddIntConstant(m, "MARKER", 123) != 0) return -1;
    PyObject *m2 = PyImport_ImportModule(name);
    if (!m2) return -1;
    if (m2 != m) {
        _Py_DecRef(m2);
        PyErr_SetString(PyExc_RuntimeError, "reentrant import returned a different module");
        return -1;
    }
    PyObject *marker = PyObject_GetAttrString(m2, "MARKER");
    _Py_DecRef(m2);
    if (!marker) return -1;
    long mv = PyLong_AsLong(marker);
    _Py_DecRef(marker);
    if (mv != 123) {
        PyErr_SetString(PyExc_RuntimeError, "reentrant marker mismatch");
        return -1;
    }
    PyObject *name_obj = PyObject_GetAttrString(m, "__name__");
    if (!name_obj) return -1;
    const char *name_str = PyUnicode_AsUTF8(name_obj);
    int ok = name_str && strcmp(name_str, name) == 0;
    _Py_DecRef(name_obj);
    if (!ok) { PyErr_SetString(PyExc_RuntimeError, "bad __name__"); return -1; }
    PyObject *pkg_obj = PyObject_GetAttrString(m, "__package__");
    if (!pkg_obj) return -1;
    const char *pkg_str = PyUnicode_AsUTF8(pkg_obj);
    ok = pkg_str && pkg_str[0] == '\0';
    _Py_DecRef(pkg_obj);
    if (!ok) { PyErr_SetString(PyExc_RuntimeError, "bad __package__"); return -1; }
    PyObject *file_obj = PyObject_GetAttrString(m, "__file__");
    if (!file_obj) return -1;
    const char *file_str = PyUnicode_AsUTF8(file_obj);
    ok = file_str && file_str[0] != '\0';
    _Py_DecRef(file_obj);
    if (!ok) { PyErr_SetString(PyExc_RuntimeError, "bad __file__"); return -1; }
    PyObject *spec_obj = PyObject_GetAttrString(m, "__spec__");
    if (!spec_obj) return -1;
    int spec_ok = PyObject_IsTrue(spec_obj);
    _Py_DecRef(spec_obj);
    if (spec_ok != 1) { PyErr_SetString(PyExc_RuntimeError, "bad __spec__"); return -1; }
    PyObject *loader_obj = PyObject_GetAttrString(m, "__loader__");
    if (!loader_obj) return -1;
    int loader_ok = PyObject_IsTrue(loader_obj);
    _Py_DecRef(loader_obj);
    if (loader_ok != 1) { PyErr_SetString(PyExc_RuntimeError, "bad __loader__"); return -1; }
    return 0;
}

static int extension_exec(PyObject *m) {
    const char *fail = getenv("EXTENSION_INIT_FAIL");
    if (fail && fail[0]) {
        if (PyModule_AddIntConstant(m, "MARKER", 456) != 0) return -1;
        PyErr_SetString(PyExc_RuntimeError, "extension init boom");
        return -1;
    }
    return extension_check_module(m, "MODNAME");
}
`

func pep793ExtensionSource(name string) string {
	src := `#define PY_SSIZE_T_CLEAN
#include <Python.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

struct ExtensionSlot {
    uint16_t sl_id;
    uint16_t sl_flags;
    uint32_t sl_reserved;
    union {
        void *sl_ptr;
        void (*sl_func)(void);
        Py_ssize_t sl_size;
        int64_t sl_int64;
        uint64_t sl_uint64;
    };
};
` + extensionCheckModuleC + `
static struct ExtensionSlot extension_slots[] = {
    {85, 0, 0, {.sl_func = (void (*)(void))extension_exec}},
    {0, 0, 0, {.sl_ptr = NULL}}
};

__attribute__((visibility("default")))
struct ExtensionSlot *PyModExport_MODNAME(void) {
    return extension_slots;
}
`
	return strings.ReplaceAll(src, "MODNAME", name)
}

func legacyExtensionSource(name string) string {
	src := `#define PY_SSIZE_T_CLEAN
#include <Python.h>
#include <stdlib.h>
#include <string.h>
` + extensionCheckModuleC + `
static PyModuleDef_Slot extension_slots[] = {
    {Py_mod_exec, (void *)extension_exec},
    {0, NULL}
};

static struct PyModuleDef extension_def = {
    PyModuleDef_HEAD_INIT,
    "MODNAME",
    "legacy multi-phase extension",
    0,
    NULL,
    extension_slots,
    NULL,
    NULL,
    NULL
};

PyMODINIT_FUNC PyInit_MODNAME(void) {
    return (PyObject *)PyModuleDef_Init(&extension_def);
}
`
	return strings.ReplaceAll(src, "MODNAME", name)
}

func runExtensionLifecycle(t *testing.T, name, src string) {
	t.Helper()
	dir, shimOut := buildExtension(t, name, src, ".so", false)
	t.Setenv("FYTHON_SHIM", shimOut)
	t.Setenv("EXTENSION_INIT_FAIL", "")

	engine := vm.NewEngine()
	engine.SetCompileHook(compiler.CompileSource)
	engine.SetSearchPaths([]string{dir})
	v := engine.NewVM()

	successCode := `
import sys
import ` + name + `
ok_marker = ` + name + `.MARKER
del sys.modules["` + name + `"]
`
	co, err := compiler.CompileString(successCode)
	if err != nil {
		t.Fatalf("compile success: %v", err)
	}
	v.RunCode(co)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		msg := exc.String()
		if exc.IsInstance() {
			if args, ok := val.ExceptionArgs(exc.AsInstance()); ok {
				msg = args.String()
			}
		}
		t.Fatalf("success import raised: %v %s", exc.Type().Name, msg)
	}
	if got, ok := v.GetGlobal("ok_marker"); !ok || !got.IsInt64() || got.AsInt64() != 123 {
		t.Fatalf("success marker = %v ok=%v", got, ok)
	}

	t.Setenv("EXTENSION_INIT_FAIL", "1")
	failCode := `
import sys
try:
    import ` + name + `
    fail_imported = True
except BaseException as e:
    fail_imported = False
    fail_msg = str(e)
fail_in_modules = "` + name + `" in sys.modules
try:
    import ` + name + `
    fail2_imported = True
except BaseException as e:
    fail2_imported = False
    fail2_msg = str(e)
`
	co2, err := compiler.CompileString(failCode)
	if err != nil {
		t.Fatalf("compile failure: %v", err)
	}
	v.RunCode(co2)
	if got, ok := v.GetGlobal("fail_imported"); !ok || !got.IsBool() || got.AsBool() {
		t.Fatalf("failed import unexpectedly succeeded: %v ok=%v", got, ok)
	}
	if got, ok := v.GetGlobal("fail_in_modules"); !ok || !got.IsBool() || got.AsBool() {
		t.Fatalf("failed module remained in sys.modules: %v ok=%v", got, ok)
	}
	if got, ok := v.GetGlobal("fail2_imported"); !ok || !got.IsBool() || got.AsBool() {
		t.Fatalf("second failed import unexpectedly succeeded: %v ok=%v", got, ok)
	}
	if got, ok := v.GetGlobal("fail2_msg"); !ok || !got.IsAnyString() || strings.Contains(got.AsString(), "already been imported") {
		t.Fatalf("second failure message = %v ok=%v", got, ok)
	}
}

func TestPEP793ReentrantImportAndFailureCleanup(t *testing.T) {
	runExtensionLifecycle(t, "pep793ext", pep793ExtensionSource("pep793ext"))
}

func TestLegacyMultiPhaseReentrantImportAndFailureCleanup(t *testing.T) {
	runExtensionLifecycle(t, "legacyext", legacyExtensionSource("legacyext"))
}
