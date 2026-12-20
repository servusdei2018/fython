package vm_test

import (
	"runtime"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/vm"
)

func TestPEP793ModExportABI3T(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux .abi3t.so test")
	}
	src := `
#include <stdint.h>
#include <stddef.h>

typedef struct _pyobj PyObject;
typedef intptr_t Py_ssize_t;
typedef void (*_funcptr_t)(void);

struct PySlot {
    uint16_t sl_id;
    uint16_t sl_flags;
    uint32_t sl_reserved;
    union {
        void *sl_ptr;
        _funcptr_t sl_func;
        Py_ssize_t sl_size;
        int64_t sl_int64;
        uint64_t sl_uint64;
    };
};

struct PyABIInfo {
    uint8_t major;
    uint8_t minor;
    uint16_t flags;
    uint32_t build_version;
    uint32_t abi_version;
};

struct PyMethodDef {
    const char *ml_name;
    void *ml_meth;
    int ml_flags;
    const char *ml_doc;
};

#define METH_NOARGS 0x0004
#define METH_O 0x0008

#define PY_MOD_EXEC 85
#define PY_MOD_NAME 100
#define PY_MOD_DOC 101
#define PY_MOD_STATE_SIZE 102
#define PY_MOD_METHODS 103
#define PY_MOD_ABI 109
#define PY_MOD_TOKEN 110

extern PyObject *PyLong_FromLong(long v);
extern PyObject *PyUnicode_FromStringAndSize(const char *s, Py_ssize_t n);
extern void *PyModule_GetState(PyObject *m);
extern int PyModule_AddObject(PyObject *m, const char *name, PyObject *val);
extern int PyModule_AddIntConstant(PyObject *m, const char *name, long v);
extern PyObject *PyModule_FromSlotsAndSpec(const struct PySlot *slots, PyObject *spec);
extern int PyModule_Exec(PyObject *mod);
extern PyObject *Py_GetConstantBorrowed(unsigned int constant_id);
extern void _Py_IncRef(PyObject *o);
extern void _Py_DecRef(PyObject *o);

static int token_sentinel = 42;

static struct PyABIInfo abi_info = {
    1, 0,
    0x0001 | 0x0002 | 0x0004,
    0x030f0000,
    0x030f0000,
};

struct mod_state {
    long counter;
};

static PyObject *bump(PyObject *self, PyObject *ignored) {
    (void)ignored;
    struct mod_state *st = (struct mod_state *)PyModule_GetState(self);
    if (!st) return PyLong_FromLong(-1);
    st->counter += 1;
    return PyLong_FromLong(st->counter);
}

static PyObject *get_const(PyObject *self, PyObject *arg) {
    (void)self;
    (void)arg;
    PyObject *none_obj = Py_GetConstantBorrowed(0);
    _Py_IncRef(none_obj);
    _Py_DecRef(none_obj);
    return none_obj;
}

static struct PyMethodDef methods[] = {
    {"bump", (void *)bump, METH_NOARGS, "increment module state"},
    {"get_const", (void *)get_const, METH_O, "borrowed constant check"},
    {NULL, NULL, 0, NULL}
};

static PyObject *sub_value(PyObject *self, PyObject *ignored) {
    (void)self;
    (void)ignored;
    return PyLong_FromLong(77);
}

static struct PyMethodDef sub_methods[] = {
    {"value", (void *)sub_value, METH_NOARGS, "submodule value"},
    {NULL, NULL, 0, NULL}
};

static int sub_exec(PyObject *m) {
    return PyModule_AddIntConstant(m, "READY", 1);
}

static struct PySlot sub_slots[] = {
    {PY_MOD_ABI, 0, 0, {.sl_ptr = &abi_info}},
    {PY_MOD_NAME, 0, 0, {.sl_ptr = (void *)"pep793mod.sub"}},
    {PY_MOD_DOC, 0, 0, {.sl_ptr = (void *)"nested submodule"}},
    {PY_MOD_METHODS, 0, 0, {.sl_ptr = sub_methods}},
    {PY_MOD_EXEC, 0, 0, {.sl_func = (_funcptr_t)sub_exec}},
    {0, 0, 0, {.sl_ptr = NULL}}
};

static int main_exec(PyObject *m) {
    struct mod_state *st = (struct mod_state *)PyModule_GetState(m);
    if (st) st->counter = 10;
    if (PyModule_AddIntConstant(m, "MAGIC", 123) != 0) return -1;
    PyObject *sub = PyModule_FromSlotsAndSpec(sub_slots, NULL);
    if (!sub) return -1;
    if (PyModule_Exec(sub) != 0) return -1;
    if (PyModule_AddObject(m, "sub", sub) != 0) return -1;
    return 0;
}

static struct PySlot main_slots[] = {
    {PY_MOD_ABI, 0, 0, {.sl_ptr = &abi_info}},
    {PY_MOD_NAME, 0, 0, {.sl_ptr = (void *)"pep793mod"}},
    {PY_MOD_DOC, 0, 0, {.sl_ptr = (void *)"synthetic slot-table extension"}},
    {PY_MOD_STATE_SIZE, 0, 0, {.sl_size = (Py_ssize_t)sizeof(struct mod_state)}},
    {PY_MOD_TOKEN, 0, 0, {.sl_ptr = &token_sentinel}},
    {PY_MOD_METHODS, 0, 0, {.sl_ptr = methods}},
    {PY_MOD_EXEC, 0, 0, {.sl_func = (_funcptr_t)main_exec}},
    {0, 0, 0, {.sl_ptr = NULL}}
};

__attribute__((visibility("default")))
struct PySlot *PyModExport_pep793mod(void) {
    return main_slots;
}
`
	dir, shimOut := buildExtension(t, "pep793mod", src, ".abi3t.so", false)
	t.Setenv("FYTHON_SHIM", shimOut)

	engine := vm.NewEngine()
	engine.SetCompileHook(compiler.CompileSource)
	engine.SetSearchPaths([]string{dir})
	v := engine.NewVM()

	code := `
import pep793mod
doc = pep793mod.__doc__
magic = pep793mod.MAGIC
c1 = pep793mod.bump()
c2 = pep793mod.bump()
sub_ready = pep793mod.sub.READY
sub_val = pep793mod.sub.value()
none_ok = pep793mod.get_const(1) is None
`
	co, err := compiler.CompileString(code)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	v.RunCode(co)
	if g, ok := v.GetGlobal("doc"); !ok || g.AsString() != "synthetic slot-table extension" {
		t.Fatalf("doc=%v ok=%v", g, ok)
	}
	if g, ok := v.GetGlobal("magic"); !ok || g.AsInt64() != 123 {
		t.Fatalf("magic=%v ok=%v", g, ok)
	}
	if g, ok := v.GetGlobal("c1"); !ok || g.AsInt64() != 11 {
		t.Fatalf("c1=%v ok=%v", g, ok)
	}
	if g, ok := v.GetGlobal("c2"); !ok || g.AsInt64() != 12 {
		t.Fatalf("c2=%v ok=%v", g, ok)
	}
	if g, ok := v.GetGlobal("sub_ready"); !ok || g.AsInt64() != 1 {
		t.Fatalf("sub_ready=%v ok=%v", g, ok)
	}
	if g, ok := v.GetGlobal("sub_val"); !ok || g.AsInt64() != 77 {
		t.Fatalf("sub_val=%v ok=%v", g, ok)
	}
	if g, ok := v.GetGlobal("none_ok"); !ok || !g.AsBool() {
		t.Fatalf("none_ok=%v ok=%v", g, ok)
	}
}
