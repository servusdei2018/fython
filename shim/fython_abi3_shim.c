/*
 * Fython abi3 shim — pure C, no dependency on Python.h for its own build
 * (uses stdlib only). Exported symbols provide the Py_* entry points that
 * extensions expect from libpython/the host executable. Each forwards to a
 * Go handler installed via fython_abi3_bind().
 *
 * Build:
 *   gcc -fPIC -shared -o libfython_abi3.so shim/fython_abi3_shim.c
 *   clang -fPIC -shared -o libfython_abi3.dylib shim/fython_abi3_shim.c (darwin, no Python.h needed)
 *   gcc -shared -o python315.dll shim/fython_abi3_shim.c (windows via mingw)
 *
 * The shim deliberately does NOT include <Python.h> so it builds with zero
 * python3-devel installed. Type declarations below are minimal opaque
 * equivalents; actual C ABI (pointer width, int64 for Py_ssize_t) matches
 * CPython stable ABI on 64-bit.
 */
#include <stdarg.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <pthread.h>
#include "fython_abi3_shim.h"

// Opaque stubs for PyObject / PyTypeObject (stable layout: refcnt+type).
struct _fython_object { void *a, *b; };
struct _fython_typeobject { char dummy[512]; };

// Dispatch table
static void *dispatch[FYTHON_SLOT_COUNT] = {0};

Py_ssize_t PyDict_Size(PyObject *o);
Py_ssize_t PyObject_Size(PyObject *o);
PyObject *PyObject_GetItem(PyObject *o, PyObject *k);
int PyObject_SetItem(PyObject *o, PyObject *k, PyObject *v);
int PyObject_DelItem(PyObject *o, PyObject *k);
// CPython's mp_ass_subscript convention: a NULL value deletes the item.
// Cython 3.x calls tp_as_mapping->mp_ass_subscript directly (CYTHON_USE_TYPE_SLOTS)
// for `del obj[k]` and `del obj[:]`, so NULL must route to deletion instead of
// raising the PyObject_SetItem NULL-argument error.
static int _fython_ass_subscript(PyObject *o, PyObject *k, PyObject *v) {
    if (v == NULL) return PyObject_DelItem(o, k);
    return PyObject_SetItem(o, k, v);
}
static struct {
    Py_ssize_t (*mp_length)(PyObject *);
    PyObject *(*mp_subscript)(PyObject *, PyObject *);
    int (*mp_ass_subscript)(PyObject *, PyObject *, PyObject *);
} _fython_dict_as_mapping = { PyDict_Size, PyObject_GetItem, _fython_ass_subscript };
static struct {
    Py_ssize_t (*mp_length)(PyObject *);
    PyObject *(*mp_subscript)(PyObject *, PyObject *);
    int (*mp_ass_subscript)(PyObject *, PyObject *, PyObject *);
} _fython_seq_as_mapping = { PyObject_Size, PyObject_GetItem, _fython_ass_subscript };
struct _fython_typeobject PyDict_Type;
struct _fython_typeobject PyList_Type;
struct _fython_typeobject PyTuple_Type;
struct _fython_typeobject PyUnicode_Type;
struct _fython_typeobject PyBytes_Type;
struct _fython_typeobject PyByteArray_Type;

PyObject *PyObject_Call(PyObject *c, PyObject *a, PyObject *k);
int PySet_Contains(PyObject *anyset, PyObject *key);
extern struct _fython_typeobject PyType_Type;
extern struct _fython_typeobject PyCFunction_Type;
extern struct _fython_typeobject PyFunction_Type;
extern struct _fython_typeobject PyMethod_Type;

int fython_abi3_bind(void **table, int n) {
    if (!table || n <= 0) return -1;
    if (n > FYTHON_SLOT_COUNT) n = FYTHON_SLOT_COUNT;
    for (int i = 0; i < n; i++) dispatch[i] = table[i];
    // Cython 3.x checks tp_as_mapping->mp_subscript directly on dicts and sequences.
    *(void **)(PyDict_Type.dummy + 112) = &_fython_dict_as_mapping;
    *(void **)(PyList_Type.dummy + 112) = &_fython_seq_as_mapping;
    *(void **)(PyTuple_Type.dummy + 112) = &_fython_seq_as_mapping;
    *(void **)(PyUnicode_Type.dummy + 112) = &_fython_seq_as_mapping;
    *(void **)(PyBytes_Type.dummy + 112) = &_fython_seq_as_mapping;
    *(void **)(PyByteArray_Type.dummy + 112) = &_fython_seq_as_mapping;
    // Cython 3.x checks Py_TYPE(obj)->tp_call (offset 128 on 64-bit) for callability.
    *(void **)(PyFunction_Type.dummy + 128) = (void *)PyObject_Call;
    *(void **)(PyCFunction_Type.dummy + 128) = (void *)PyObject_Call;
    *(void **)(PyMethod_Type.dummy + 128) = (void *)PyObject_Call;
    *(void **)(PyType_Type.dummy + 128) = (void *)PyObject_Call;
    return 0;
}

// Data symbols (zero-initialized type objects) for extensions that reference
// &PyModule_Type etc. Go's PyType_IsSubtype handler translates these to Go types
// via arena shadow map; direct pointer equality via Py_IS_TYPE will compare against
// these static addresses, but TypeCheck goes through IsSubtype so it works.
// Provide several commonly referenced ones; add more as needed.
struct { char dummy[512]; } PyModule_Type;
struct _fython_typeobject PyType_Type;
struct { char dummy[512]; } PyLong_Type;
struct { char dummy[512]; } PyFloat_Type;
struct _fython_typeobject PyCFunction_Type;
struct { char dummy[512]; } PyComplex_Type;
struct { char dummy[512]; } PyBool_Type;
struct { char dummy[512]; } PyBaseObject_Type;
struct { char dummy[512]; } PyMemoryView_Type;
struct { char dummy[512]; } PySlice_Type;
struct { char dummy[512]; } PySet_Type;
struct { char dummy[512]; } PyFrozenSet_Type;
struct { char dummy[512]; } PyDictItems_Type;
struct { char dummy[512]; } PyDictKeys_Type;

const unsigned char _Py_ctype_tolower[256] = {
    0x00,0x01,0x02,0x03,0x04,0x05,0x06,0x07,0x08,0x09,0x0a,0x0b,0x0c,0x0d,0x0e,0x0f,
    0x10,0x11,0x12,0x13,0x14,0x15,0x16,0x17,0x18,0x19,0x1a,0x1b,0x1c,0x1d,0x1e,0x1f,
    0x20,0x21,0x22,0x23,0x24,0x25,0x26,0x27,0x28,0x29,0x2a,0x2b,0x2c,0x2d,0x2e,0x2f,
    0x30,0x31,0x32,0x33,0x34,0x35,0x36,0x37,0x38,0x39,0x3a,0x3b,0x3c,0x3d,0x3e,0x3f,
    0x40,0x61,0x62,0x63,0x64,0x65,0x66,0x67,0x68,0x69,0x6a,0x6b,0x6c,0x6d,0x6e,0x6f,
    0x70,0x71,0x72,0x73,0x74,0x75,0x76,0x77,0x78,0x79,0x7a,0x5b,0x5c,0x5d,0x5e,0x5f,
    0x60,0x61,0x62,0x63,0x64,0x65,0x66,0x67,0x68,0x69,0x6a,0x6b,0x6c,0x6d,0x6e,0x6f,
    0x70,0x71,0x72,0x73,0x74,0x75,0x76,0x77,0x78,0x79,0x7a,0x7b,0x7c,0x7d,0x7e,0x7f,
    0x80,0x81,0x82,0x83,0x84,0x85,0x86,0x87,0x88,0x89,0x8a,0x8b,0x8c,0x8d,0x8e,0x8f,
    0x90,0x91,0x92,0x93,0x94,0x95,0x96,0x97,0x98,0x99,0x9a,0x9b,0x9c,0x9d,0x9e,0x9f,
    0xa0,0xa1,0xa2,0xa3,0xa4,0xa5,0xa6,0xa7,0xa8,0xa9,0xaa,0xab,0xac,0xad,0xae,0xaf,
    0xb0,0xb1,0xb2,0xb3,0xb4,0xb5,0xb6,0xb7,0xb8,0xb9,0xba,0xbb,0xbc,0xbd,0xbe,0xbf,
    0xc0,0xc1,0xc2,0xc3,0xc4,0xc5,0xc6,0xc7,0xc8,0xc9,0xca,0xcb,0xcc,0xcd,0xce,0xcf,
    0xd0,0xd1,0xd2,0xd3,0xd4,0xd5,0xd6,0xd7,0xd8,0xd9,0xda,0xdb,0xdc,0xdd,0xde,0xdf,
    0xe0,0xe1,0xe2,0xe3,0xe4,0xe5,0xe6,0xe7,0xe8,0xe9,0xea,0xeb,0xec,0xed,0xee,0xef,
    0xf0,0xf1,0xf2,0xf3,0xf4,0xf5,0xf6,0xf7,0xf8,0xf9,0xfa,0xfb,0xfc,0xfd,0xfe,0xff,
};
struct _fython_typeobject PyFunction_Type;
struct _fython_typeobject PyMethod_Type;
struct { char dummy[512]; } PyFrozenDict_Type;
struct { char dummy[512]; } _Py_NoneStruct;
struct { char dummy[512]; } _Py_TrueStruct;
struct { char dummy[512]; } _Py_FalseStruct;
struct { char dummy[512]; } _Py_NotImplementedStruct;
struct { char dummy[512]; } _Py_EllipsisStruct;
struct { char dummy[512]; } _Py_EllipsisObject;
// Exception type variables (PyObject* variables holding exception type objects).
// Go initializes these on BindToShim to point at shadow type objects.
void *PyExc_BaseException;
void *PyExc_Exception;
void *PyExc_ArithmeticError;
void *PyExc_AssertionError;
void *PyExc_AttributeError;
void *PyExc_BufferError;
void *PyExc_ImportError;
void *PyExc_IndexError;
void *PyExc_KeyError;
void *PyExc_LookupError;
void *PyExc_MemoryError;
void *PyExc_NameError;
void *PyExc_OverflowError;
void *PyExc_RuntimeError;
void *PyExc_SyntaxError;
void *PyExc_SystemError;
void *PyExc_TypeError;
void *PyExc_ValueError;
void *PyExc_ZeroDivisionError;
void *PyExc_OSError;
void *PyExc_StopIteration;
void *PyExc_KeyboardInterrupt;
void *PyExc_SystemExit;
void *PyExc_NotImplementedError;
void *PyExc_RecursionError;
void *PyExc_ReferenceError;
void *PyExc_FloatingPointError;
void *PyExc_UnboundLocalError;
void *PyExc_ModuleNotFoundError;
void *PyExc_UnicodeDecodeError;
void *PyExc_Warning;
void *PyExc_UserWarning;
void *PyExc_DeprecationWarning;
void *PyExc_BaseExceptionGroup;
void *PyExc_TimeoutError;
void *PyExc_RuntimeWarning;
void *PyExc_BlockingIOError;
void *PyExc_BrokenPipeError;
void *PyExc_ConnectionAbortedError;
void *PyExc_ConnectionRefusedError;
void *PyExc_ConnectionResetError;
void *PyExc_FileExistsError;
void *PyExc_FileNotFoundError;
void *PyExc_InterruptedError;
void *PyExc_IsADirectoryError;
void *PyExc_PermissionError;
void *PyExc_ProcessLookupError;
void *PyExc_ResourceWarning;

// Helper cast macros for handler types.
#define CALL0(ret_ft, idx) (((ret_ft)dispatch[idx]))
#define CHECK(idx) do { if (!dispatch[idx]) return (void)0; } while(0)

// --- PyLong ---
// Note: C long is 64-bit on linux/darwin, 32-bit on windows x64. Use intptr_t.
PyObject *PyLong_FromLong(long v) {
    if (!dispatch[0]) return NULL;
    return ((PyObject *(*)(long))dispatch[0])(v);
}
PyObject *PyLong_FromLongLong(long long v) {
    if (!dispatch[1]) return NULL;
    return ((PyObject *(*)(long long))dispatch[1])(v);
}
PyObject *PyLong_FromUnsignedLongLong(unsigned long long v) {
    if (!dispatch[2]) return NULL;
    return ((PyObject *(*)(unsigned long long))dispatch[2])(v);
}
PyObject *PyLong_FromSsize_t(Py_ssize_t v) {
    if (!dispatch[3]) return NULL;
    return ((PyObject *(*)(Py_ssize_t))dispatch[3])(v);
}
long PyLong_AsLong(PyObject *o) {
    if (!dispatch[4]) return -1;
    return ((long (*)(PyObject *))dispatch[4])(o);
}
long long PyLong_AsLongLong(PyObject *o) {
    if (!dispatch[5]) return -1;
    return ((long long (*)(PyObject *))dispatch[5])(o);
}
Py_ssize_t PyLong_AsSsize_t(PyObject *o) {
    if (!dispatch[6]) return -1;
    return ((Py_ssize_t (*)(PyObject *))dispatch[6])(o);
}
PyObject *PyBool_FromLong(long v) {
    if (!dispatch[7]) return NULL;
    return ((PyObject *(*)(long))dispatch[7])(v);
}

// --- Float / Complex ---
PyObject *PyFloat_FromDouble(double v) {
    if (!dispatch[8]) return NULL;
    return ((PyObject *(*)(double))dispatch[8])(v);
}
double PyFloat_AsDouble(PyObject *o) {
    if (!dispatch[9]) return -1.0;
    double out = -1.0;
    ((void (*)(PyObject *, double *))dispatch[9])(o, &out);
    return out;
}
PyObject *PyComplex_FromDoubles(double re, double im) {
    if (!dispatch[10]) return NULL;
    return ((PyObject *(*)(double,double))dispatch[10])(re, im);
}

// --- Strings / Bytes ---
PyObject *PyUnicode_FromString(const char *v) {
    if (!dispatch[11]) return NULL;
    return ((PyObject *(*)(const char *))dispatch[11])(v);
}
PyObject *PyUnicode_FromStringAndSize(const char *v, Py_ssize_t size) {
    if (!dispatch[12]) return NULL;
    return ((PyObject *(*)(const char *, Py_ssize_t))dispatch[12])(v, size);
}
const char *PyUnicode_AsUTF8(PyObject *o) {
    if (!dispatch[13]) return NULL;
    return ((const char *(*)(PyObject *))dispatch[13])(o);
}
const char *PyUnicode_AsUTF8AndSize(PyObject *o, Py_ssize_t *size) {
    if (!dispatch[14]) return NULL;
    return ((const char *(*)(PyObject *, Py_ssize_t *))dispatch[14])(o, size);
}
PyObject *PyBytes_FromStringAndSize(const char *v, Py_ssize_t size) {
    if (!dispatch[15]) return NULL;
    return ((PyObject *(*)(const char *, Py_ssize_t))dispatch[15])(v, size);
}
char *PyBytes_AsString(PyObject *o) {
    if (!dispatch[16]) return NULL;
    return ((char *(*)(PyObject *))dispatch[16])(o);
}
Py_ssize_t PyBytes_Size(PyObject *o) {
    if (!dispatch[17]) return -1;
    return ((Py_ssize_t (*)(PyObject *))dispatch[17])(o);
}

// --- Tuples ---
PyObject *PyTuple_New(Py_ssize_t size) {
    if (!dispatch[18]) return NULL;
    return ((PyObject *(*)(Py_ssize_t))dispatch[18])(size);
}
// Variadic Pack: collect varargs into array and forward to Go handler (n, arr).
PyObject *PyTuple_Pack(Py_ssize_t n, ...) {
    if (!dispatch[19]) return NULL;
    PyObject **arr = (PyObject **)malloc((size_t)n * sizeof(PyObject *));
    if (!arr && n > 0) return NULL;
    va_list ap; va_start(ap, n);
    for (Py_ssize_t i = 0; i < n; i++) arr[i] = va_arg(ap, PyObject *);
    va_end(ap);
    PyObject *res = ((PyObject *(*)(Py_ssize_t, PyObject **))dispatch[19])(n, arr);
    free(arr);
    return res;
}
PyObject *PyTuple_GetItem(PyObject *o, Py_ssize_t idx) {
    if (!dispatch[20]) return NULL;
    return ((PyObject *(*)(PyObject *, Py_ssize_t))dispatch[20])(o, idx);
}
int PyTuple_SetItem(PyObject *o, Py_ssize_t idx, PyObject *v) {
    if (!dispatch[21]) return -1;
    return ((int (*)(PyObject *, Py_ssize_t, PyObject *))dispatch[21])(o, idx, v);
}
Py_ssize_t PyTuple_Size(PyObject *o) {
    if (!dispatch[22]) return -1;
    return ((Py_ssize_t (*)(PyObject *))dispatch[22])(o);
}

// --- Lists ---
PyObject *PyList_New(Py_ssize_t size) {
    if (!dispatch[23]) return NULL;
    return ((PyObject *(*)(Py_ssize_t))dispatch[23])(size);
}
int PyList_Append(PyObject *o, PyObject *v) {
    if (!dispatch[24]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[24])(o, v);
}
PyObject *PyList_GetItem(PyObject *o, Py_ssize_t idx) {
    if (!dispatch[25]) return NULL;
    return ((PyObject *(*)(PyObject *, Py_ssize_t))dispatch[25])(o, idx);
}
int PyList_SetItem(PyObject *o, Py_ssize_t idx, PyObject *v) {
    if (!dispatch[26]) return -1;
    return ((int (*)(PyObject *, Py_ssize_t, PyObject *))dispatch[26])(o, idx, v);
}
Py_ssize_t PyList_Size(PyObject *o) {
    if (!dispatch[27]) return -1;
    return ((Py_ssize_t (*)(PyObject *))dispatch[27])(o);
}

// --- Dicts ---
PyObject *PyDict_New(void) {
    if (!dispatch[28]) return NULL;
    return ((PyObject *(*)(void))dispatch[28])();
}
int PyDict_SetItemString(PyObject *o, const char *k, PyObject *v) {
    if (!dispatch[29]) return -1;
    return ((int (*)(PyObject *, const char *, PyObject *))dispatch[29])(o, k, v);
}
PyObject *PyDict_GetItemString(PyObject *o, const char *k) {
    if (!dispatch[30]) return NULL;
    return ((PyObject *(*)(PyObject *, const char *))dispatch[30])(o, k);
}
int PyDict_SetItem(PyObject *o, PyObject *k, PyObject *v) {
    if (!dispatch[31]) return -1;
    return ((int (*)(PyObject *, PyObject *, PyObject *))dispatch[31])(o, k, v);
}
PyObject *PyDict_GetItemWithError(PyObject *o, PyObject *k) {
    if (!dispatch[32]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[32])(o, k);
}
int PyDict_Next(PyObject *o, Py_ssize_t *pos, PyObject **k, PyObject **v) {
    if (!dispatch[33]) return 0;
    return ((int (*)(PyObject *, Py_ssize_t *, PyObject **, PyObject **))dispatch[33])(o, pos, k, v);
}

// --- Callables ---
PyObject *PyObject_Call(PyObject *c, PyObject *a, PyObject *k) {
    if (!dispatch[34]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *, PyObject *))dispatch[34])(c, a, k);
}
static PyObject *_fython_builtin_trampoline(PyObject *self, PyObject *args, PyObject *kwargs) {
    return PyObject_Call(self, args, kwargs);
}
struct {
    const char *ml_name;
    void *ml_meth;
    int ml_flags;
    const char *ml_doc;
} _fython_builtin_ml = { "builtin", (void *)_fython_builtin_trampoline, 0x0001 | 0x0002, NULL };
PyObject *PyObject_CallNoArgs(PyObject *c) {
    if (!dispatch[35]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[35])(c);
}
PyObject *PyObject_Vectorcall(PyObject *c, PyObject *const *args, size_t nargsf, PyObject *kwnames) {
    if (!dispatch[36]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *const *, Py_ssize_t, PyObject *))dispatch[36])(c, args, (Py_ssize_t)nargsf, kwnames);
}
PyObject *PyObject_GetAttrString(PyObject *o, const char *name) {
    if (!dispatch[37]) return NULL;
    return ((PyObject *(*)(PyObject *, const char *))dispatch[37])(o, name);
}
int PyObject_SetAttrString(PyObject *o, const char *name, PyObject *v) {
    if (!dispatch[38]) return -1;
    return ((int (*)(PyObject *, const char *, PyObject *))dispatch[38])(o, name, v);
}

// --- Arg parsing (variadic: shim collects varargs into array of MAX=16 void*) ---
// Forward to Go handlers with same signature as registry (args, fmt, outArr).
int PyArg_ParseTuple(PyObject *args, const char *fmt, ...) {
    if (!dispatch[39]) return 0;
    void *outArr[16] = {0};
    va_list ap; va_start(ap, fmt);
    for (int i = 0; i < 16; i++) outArr[i] = va_arg(ap, void *);
    va_end(ap);
    return ((int (*)(PyObject *, const char *, void *))dispatch[39])(args, fmt, outArr);
}
int PyArg_ParseTupleAndKeywords(PyObject *args, PyObject *kwargs, const char *fmt, const char *const *kwlist, ...) {
    if (!dispatch[40]) return 0;
    void *outArr[16] = {0};
    va_list ap; va_start(ap, kwlist);
    for (int i = 0; i < 16; i++) outArr[i] = va_arg(ap, void *);
    va_end(ap);
    return ((int (*)(PyObject *, PyObject *, const char *, const char *const *, void *))dispatch[40])(args, kwargs, fmt, kwlist, outArr);
}
// CPython signature: int PyArg_UnpackTuple(PyObject *args, const char *name,
//                                          Py_ssize_t min, Py_ssize_t max, ...)
// The trailing varargs are PyObject** out-parameters (one per tuple item); the
// tuple length must lie in [min, max]. The previous shim omitted min/max, so on
// AArch64 va_start landed on `min` (an int) and the handler wrote through a
// bogus out-pointer.
int PyArg_UnpackTuple(PyObject *args, const char *name, Py_ssize_t min, Py_ssize_t max, ...) {
    if (!dispatch[41]) return 0;
    void *outArr[16] = {0};
    Py_ssize_t n = max;
    if (n < 0) n = 0;
    if (n > 16) n = 16;
    va_list ap; va_start(ap, max);
    for (Py_ssize_t i = 0; i < n; i++) outArr[i] = va_arg(ap, void *);
    va_end(ap);
    return ((int (*)(PyObject *, const char *, Py_ssize_t, Py_ssize_t, void *))dispatch[41])(args, name, min, max, outArr);
}

// --- Py_BuildValue (variadic typed args) ---
// Format units and va types (CPython):
//  i,l,k,n,N -> long/int (promoted to int/long long?), PyLong,
//  O,N,S,T -> PyObject*, f,d -> double, s,z,y,Y -> char*, u -> PyObject*?
// Shim parses format and extracts each arg with the correct va type, storing into BuildArg array.
struct BuildArg { int tag; int _pad; uint64_t bits; void *ptr; double d; }; // 32 bytes
enum { BA_INT, BA_UINT, BA_DOUBLE, BA_OBJ, BA_STR, BA_PTR };

// Pack the arguments of a CPython printf-style format string (as used by
// PyErr_Format) into a typed array so the Go side can format them without
// relying on libc's vsnprintf, which has no notion of the CPython object
// units (%S/%R/%A/%U/%V). Each conversion consumes the vararg with the width
// that its length modifier and conversion require; the Go formatter re-walks
// the same format and consumes the entries in the same order (including the
// int consumed by a '*' width/precision).
static uint64_t fython_count_format_args(const char *fmt) {
    uint64_t count = 0;
    if (!fmt) return 0;
    const char *p = fmt;
    while (*p) {
        if (*p != '%') { p++; continue; }
        p++;
        if (*p == '%') { p++; continue; }
        while (*p == '-' || *p == '+' || *p == ' ' || *p == '#' || *p == '0' || *p == '\'') p++;
        if (*p == '*') { count++; p++; }
        else { while (*p >= '0' && *p <= '9') p++; }
        if (*p == '.') {
            p++;
            if (*p == '*') { count++; p++; }
            else { while (*p >= '0' && *p <= '9') p++; }
        }
        while (*p == 'l' || *p == 'h' || *p == 'z' || *p == 'j' || *p == 't' || *p == 'L') p++;
        char c = *p;
        if (!c) break;
        p++;
        switch (c) {
            case 'd': case 'i': case 'u': case 'o': case 'x': case 'X':
            case 'c': case 'f': case 'F': case 'e': case 'E': case 'g':
            case 'G': case 'a': case 's': case 'p': case 'n':
            case 'S': case 'R': case 'A': case 'U':
                count++;
                break;
            case 'V':
                count += 2;
                break;
            default:
                break;
        }
    }
    return count;
}

static uint64_t fython_pack_format_args(const char *fmt, va_list ap, struct BuildArg *args, uint64_t max_args) {
    uint64_t count = 0;
    if (!fmt) return 0;
    const char *p = fmt;
    while (*p && count < max_args) {
        if (*p != '%') { p++; continue; }
        p++;
        if (*p == '%') { p++; continue; }
        // flags
        while (*p == '-' || *p == '+' || *p == ' ' || *p == '#' || *p == '0' || *p == '\'') p++;
        // width
        if (*p == '*') {
            int w = va_arg(ap, int);
            args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)w; args[count].ptr = NULL; args[count].d = 0; count++;
            p++;
        } else {
            while (*p >= '0' && *p <= '9') p++;
        }
        // precision
        if (*p == '.') {
            p++;
            if (*p == '*') {
                int pr = va_arg(ap, int);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)pr; args[count].ptr = NULL; args[count].d = 0; count++;
                p++;
            } else {
                while (*p >= '0' && *p <= '9') p++;
            }
        }
        // length modifiers
        int lcount = 0, wide = 0;
        for (;;) {
            if (*p == 'l') { lcount++; p++; continue; }
            if (*p == 'h') { p++; continue; } // h/hh promote to int
            if (*p == 'z' || *p == 'j' || *p == 't' || *p == 'L') { wide = 1; p++; continue; }
            break;
        }
        char c = *p;
        if (!c) break;
        p++;
        switch (c) {
            case 'd': case 'i': {
                uint64_t bits;
                if (lcount >= 2) bits = (uint64_t)va_arg(ap, long long);
                else if (lcount == 1 || wide) bits = (uint64_t)va_arg(ap, long);
                else bits = (uint64_t)(int64_t)va_arg(ap, int);
                args[count].tag = BA_INT; args[count].bits = bits; args[count].ptr = NULL; args[count].d = 0; count++;
                break;
            }
            case 'u': case 'o': case 'x': case 'X': {
                uint64_t bits;
                if (lcount >= 2) bits = (uint64_t)va_arg(ap, unsigned long long);
                else if (lcount == 1 || wide) bits = (uint64_t)va_arg(ap, unsigned long);
                else bits = (uint64_t)va_arg(ap, unsigned int);
                args[count].tag = BA_UINT; args[count].bits = bits; args[count].ptr = NULL; args[count].d = 0; count++;
                break;
            }
            case 'c': {
                int v = va_arg(ap, int);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++;
                break;
            }
            case 'f': case 'F': case 'e': case 'E': case 'g': case 'G': case 'a': {
                double v = va_arg(ap, double);
                args[count].tag = BA_DOUBLE; args[count].bits = 0; args[count].ptr = NULL; args[count].d = v; count++;
                break;
            }
            case 's': {
                char *v = va_arg(ap, char *);
                args[count].tag = BA_STR; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++;
                break;
            }
            case 'p': case 'n': {
                void *v = va_arg(ap, void *);
                args[count].tag = BA_PTR; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++;
                break;
            }
            case 'S': case 'R': case 'A': case 'U': {
                void *v = va_arg(ap, void *);
                args[count].tag = BA_OBJ; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++;
                break;
            }
            case 'V': {
                void *v = va_arg(ap, void *);
                args[count].tag = BA_OBJ; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++;
                if (count < max_args) {
                    char *fb = va_arg(ap, char *);
                    args[count].tag = BA_STR; args[count].bits = 0; args[count].ptr = fb; args[count].d = 0; count++;
                }
                break;
            }
            default:
                break;
        }
    }
    return count;
}

static struct BuildArg *fython_pack_format_args_dyn(const char *fmt, va_list ap, struct BuildArg stack_args[32], uint64_t *out_count) {
    uint64_t needed = fython_count_format_args(fmt);
    struct BuildArg *args = stack_args;
    uint64_t cap = 32;
    if (needed > 32) {
        args = (struct BuildArg *)malloc((size_t)needed * sizeof(struct BuildArg));
        if (!args) {
            *out_count = 0;
            return NULL;
        }
        cap = needed;
    }
    *out_count = fython_pack_format_args(fmt, ap, args, cap);
    return args;
}

PyObject *Py_BuildValue(const char *fmt, ...)
{
    if (!dispatch[42] || !fmt) return NULL;
    struct BuildArg args[32];
    uint64_t count = 0;
    va_list ap; va_start(ap, fmt);
    for (const char *p = fmt; *p && count < 32; p++) {
        switch (*p) {
            case 'i': case 'l': {
                long v = va_arg(ap, long);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'I': case 'L': case 'k': case 'n': case 'N': {
                // N steals, treat as OBJ; but for int units k/L/I/n/N: distinguished by Go format parsing, shim just stores bits
                // 'N' overlaps: in BuildValue, 'N' means PyObject* stolen. Go dispatch distinguishes by format, not tag for N vs O? To keep simple, treat all as bits/ptr based on format char in Go.
                // For 'N' as object, it's pointer:
                // Disambiguate: 'N' could be Py_ssize_t int or stolen object. CPython docs: 'N' = steal PyObject*. So pointer.
                // Similarly 'n' is Py_ssize_t int, 'k' unsigned long long.
                if (*p == 'N') { // stolen object
                    void *v = va_arg(ap, void*);
                    args[count].tag = BA_OBJ; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++;
                    break;
                }
                // For unsigned, read as unsigned long long
                unsigned long long v = va_arg(ap, unsigned long long);
                args[count].tag = BA_UINT; args[count].bits = (uint64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'f': case 'd': {
                double v = va_arg(ap, double);
                args[count].tag = BA_DOUBLE; args[count].bits = 0; args[count].ptr = NULL; args[count].d = v; count++; break;
            }
            case 'O': case 'S': case 'T': {
                void *v = va_arg(ap, void*);
                args[count].tag = BA_OBJ; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++; break;
            }
            case 's': case 'z': case 'y': case 'Y': {
                char *v = va_arg(ap, char*);
                args[count].tag = BA_STR; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++; break;
            }
            case 'u': {
                void *v = va_arg(ap, void*);
                args[count].tag = BA_OBJ; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++; break;
            }
            default: break; // '(' ')' '[' ']' '{' '}' ';' ':' ',' ' ' '%' are structural
        }
    }
    va_end(ap);
    return ((PyObject *(*)(const char *, struct BuildArg *, uint64_t))dispatch[42])(fmt, args, count);
}

// --- Module / Capsule ---
PyObject *PyModule_Create2(PyModuleDef *def, int state) {
    if (!dispatch[43]) return NULL;
    // dispatch handler signature: func(def unsafe.Pointer, _ int32) unsafe.Pointer ; state is int.
    return ((PyObject *(*)(PyModuleDef *, int))dispatch[43])(def, state);
}
PyModuleDef *PyModuleDef_Init(PyModuleDef *def) {
    if (!dispatch[44]) return NULL;
    return ((PyModuleDef *(*)(PyModuleDef *))dispatch[44])(def);
}
int PyModule_AddObject(PyObject *m, const char *name, PyObject *v) {
    if (!dispatch[45]) return -1;
    return ((int (*)(PyObject *, const char *, PyObject *))dispatch[45])(m, name, v);
}
int PyModule_AddObjectRef(PyObject *m, const char *name, PyObject *v) {
    if (!dispatch[46]) return -1;
    return ((int (*)(PyObject *, const char *, PyObject *))dispatch[46])(m, name, v);
}
int PyModule_AddIntConstant(PyObject *m, const char *name, long v) {
    if (!dispatch[47]) return -1;
    return ((int (*)(PyObject *, const char *, long))dispatch[47])(m, name, v);
}
int PyModule_AddStringConstant(PyObject *m, const char *name, const char *v) {
    if (!dispatch[48]) return -1;
    return ((int (*)(PyObject *, const char *, const char *))dispatch[48])(m, name, v);
}
void *PyModule_GetState(PyObject *m) {
    if (!dispatch[49]) return NULL;
    return ((void *(*)(PyObject *))dispatch[49])(m);
}
static void fython_capsule_record(PyObject *cap, const char *name, void (*dtor)(PyObject *));
PyObject *PyCapsule_New(void *ptr, const char *name, void (*dtor)(PyObject *)) {
    if (!dispatch[50]) return NULL;
    PyObject *cap = ((PyObject *(*)(void *, const char *, void *))dispatch[50])(ptr, name, (void *)dtor);
    if (cap) fython_capsule_record(cap, name, dtor);
    return cap;
}
void *PyCapsule_GetPointer(PyObject *caps, const char *name) {
    if (!dispatch[51]) return NULL;
    return ((void *(*)(PyObject *, const char *))dispatch[51])(caps, name);
}
// CPython signature: void *PyCapsule_Import(const char *name, int no_inherit)
// Returns the capsule's inner pointer (not a PyObject*), matching CPython.
void *PyCapsule_Import(const char *name, int no_inherit) {
    if (!dispatch[52]) return NULL;
    return ((void *(*)(const char *, int))dispatch[52])(name, no_inherit);
}

// --- Errors / GIL ---
void PyErr_SetString(PyObject *exctype, const char *msg) {
    if (!dispatch[53]) return;
    ((void (*)(PyObject *, const char *))dispatch[53])(exctype, msg);
}
void PyErr_SetObject(PyObject *exctype, PyObject *value) {
    if (!dispatch[54]) return;
    ((void (*)(PyObject *, PyObject *))dispatch[54])(exctype, value);
}
PyObject *PyErr_Occurred(void) {
    if (!dispatch[55]) return NULL;
    return ((PyObject *(*)(void))dispatch[55])();
}
static struct { char dummy[1024]; } _fython_dummy_tstate;
extern void _Py_DecRef(PyObject *o);
// fython_abi3_sync_exc stores exc (a real exception object stub, reference
// stolen) in the dummy thread state's current_exception slot (offset 0x88 on
// CPython 3.15 darwin/arm64), or clears it when exc is NULL. Cython 3.x reads
// that slot directly (__Pyx_PyErr_Occurred / __Pyx_ErrFetchInState) instead of
// calling the error C-API, so the Go runtime mirrors every error set/clear
// here; otherwise an `except ImportError` clause never matches.
void fython_abi3_sync_exc(PyObject *exc) {
    void **slot = (void **)(_fython_dummy_tstate.dummy + 0x88);
    PyObject *prev = (PyObject *)*slot;
    *slot = exc;
    if (prev) _Py_DecRef(prev);
}
PyObject *fython_abi3_get_tstate_exc(void) {
    return *(PyObject **)(_fython_dummy_tstate.dummy + 0x88);
}
void PyErr_Clear(void) {
    if (!dispatch[56]) {
        *(void **)(_fython_dummy_tstate.dummy + 0x88) = NULL;
        return;
    }
    ((void (*)(void))dispatch[56])();
}
// CPython signature: PyObject *PyErr_Format(PyObject *exception,
//                                           const char *format, ...)
// The formatter runs on the Go side so CPython object units (%S/%R/%A/%U/%V)
// are honoured and no fixed-size buffer truncates the message. Returns NULL.
PyObject *PyErr_Format(PyObject *exctype, const char *format, ...) {
    if (!dispatch[57]) return NULL;
    struct BuildArg stack_args[32];
    struct BuildArg *args = stack_args;
    uint64_t count = 0;
    if (format) {
        va_list ap; va_start(ap, format);
        args = fython_pack_format_args_dyn(format, ap, stack_args, &count);
        va_end(ap);
        if (!args) return NULL;
    }
    PyObject *res = ((PyObject *(*)(PyObject *, const char *, struct BuildArg *, uint64_t))dispatch[57])(exctype, format, args, count);
    if (args != stack_args) free(args);
    return res;
}
int PyGILState_Ensure(void) {
    if (!dispatch[58]) return 0;
    return ((int (*)(void))dispatch[58])();
}
void PyGILState_Release(int state) {
    if (!dispatch[59]) return;
    ((void (*)(int))dispatch[59])(state);
}
void *PyEval_SaveThread(void) {
    if (!dispatch[60]) return NULL;
    return ((void *(*)(void))dispatch[60])();
}
void PyEval_RestoreThread(void *state) {
    if (!dispatch[61]) return;
    ((void (*)(void *))dispatch[61])(state);
}
void _Py_Dealloc(PyObject *o) {
    if (!dispatch[62]) return;
    ((void (*)(PyObject *))dispatch[62])(o);
}
int PyType_IsSubtype(PyTypeObject *a, PyTypeObject *b) {
    if (!dispatch[63]) return 0;
    return ((int (*)(PyTypeObject *, PyTypeObject *))dispatch[63])(a, b);
}
int PyType_Ready(PyTypeObject *t) {
    if (!dispatch[64]) return 0;
    return ((int (*)(PyTypeObject *))dispatch[64])(t);
}
PyTypeObject *PyObject_Type(PyObject *o) {
    if (!dispatch[65]) return NULL;
    return ((PyTypeObject *(*)(PyObject *))dispatch[65])(o);
}
PyObject *PyCFunction_NewEx(void *ml, PyObject *self, PyObject *module) {
    if (!dispatch[66]) return NULL;
    return ((PyObject *(*)(void *, PyObject *, PyObject *))dispatch[66])(ml, self, module);
}
void PyErr_NormalizeException(PyObject **e, PyObject **v, PyObject **t) {
    if (!dispatch[67]) return;
    ((void (*)(PyObject **, PyObject **, PyObject **))dispatch[67])(e, v, t);
}
PyObject *PyErr_GetCause(void) {
    if (!dispatch[68]) return NULL;
    return ((PyObject *(*)(void))dispatch[68])();
}
PyObject *PyErr_GetContext(void) {
    if (!dispatch[69]) return NULL;
    return ((PyObject *(*)(void))dispatch[69])();
}

// --- Custom types + buffer protocol ---
typedef struct {
    const char *name;
    int basicsize;
    int itemsize;
    unsigned int flags;
    void *slots;
} FythonPyTypeSpec;
PyObject *PyType_FromSpec(FythonPyTypeSpec *spec) {
    if (!dispatch[70]) return NULL;
    return ((PyObject *(*)(void *))dispatch[70])(spec);
}
PyObject *PyType_FromSpecWithBases(FythonPyTypeSpec *spec, PyObject *bases) {
    if (!dispatch[71]) return NULL;
    return ((PyObject *(*)(void *, PyObject *))dispatch[71])(spec, bases);
}
PyObject *PyType_FromModuleAndSpec(PyObject *module, FythonPyTypeSpec *spec, PyObject *dict) {
    if (!dispatch[72]) return NULL;
    return ((PyObject *(*)(PyObject *, void *, PyObject *))dispatch[72])(module, spec, dict);
}
int PyObject_GetBuffer(PyObject *obj, void *view, int flags) {
    if (!dispatch[73]) return -1;
    return ((int (*)(PyObject *, void *, int))dispatch[73])(obj, view, flags);
}
void PyBuffer_Release(void *view) {
    if (!dispatch[74]) return;
    ((void (*)(void *))dispatch[74])(view);
}
int PyObject_CheckBuffer(PyObject *obj) {
    if (!dispatch[75]) return 0;
    return ((int (*)(PyObject *))dispatch[75])(obj);
}
Py_ssize_t PyBuffer_SizeFromFormat(const char *format) {
    if (!dispatch[76]) return -1;
    return ((Py_ssize_t (*)(const char *))dispatch[76])(format);
}
void PyBuffer_FillContiguousStrides(int ndims, Py_ssize_t *shape, Py_ssize_t *strides, int itemsize, char order) {
    if (!dispatch[77]) return;
    ((void (*)(int, Py_ssize_t *, Py_ssize_t *, int, char))dispatch[77])(ndims, shape, strides, itemsize, order);
}
int PyBuffer_FillInfo(void *view, PyObject *o, void *buf, Py_ssize_t len, int readonly, int flags) {
    if (!dispatch[78]) return -1;
    return ((int (*)(void *, PyObject *, void *, Py_ssize_t, int, int))dispatch[78])(view, o, buf, len, readonly, flags);
}
int PyBuffer_IsContiguous(const void *view, char order) {
    if (!dispatch[79]) return 0;
    return ((int (*)(const void *, char))dispatch[79])(view, order);
}

// --- PEP 793 / PEP 803 / abi3t additions ---
PyObject *PyCMethod_New(void *ml, PyObject *self, PyObject *module, PyTypeObject *cls) {
    if (!dispatch[80]) return NULL;
    return ((PyObject *(*)(void *, PyObject *, PyObject *, PyTypeObject *))dispatch[80])(ml, self, module, cls);
}
Py_ssize_t PyDict_Size(PyObject *p) {
    if (!dispatch[81]) return -1;
    return ((Py_ssize_t (*)(PyObject *))dispatch[81])(p);
}
PyObject *PyErr_GetRaisedException(void) {
    if (!dispatch[82]) return NULL;
    return ((PyObject *(*)(void))dispatch[82])();
}
int PyErr_GivenExceptionMatches(PyObject *err, PyObject *exc) {
    if (!dispatch[83]) return 0;
    return ((int (*)(PyObject *, PyObject *))dispatch[83])(err, exc);
}
PyObject *PyErr_NewExceptionWithDoc(const char *name, const char *doc, PyObject *base, PyObject *dict) {
    if (!dispatch[84]) return NULL;
    return ((PyObject *(*)(const char *, const char *, PyObject *, PyObject *))dispatch[84])(name, doc, base, dict);
}
void PyErr_PrintEx(int set_sys_last_vars) {
    if (!dispatch[85]) return;
    ((void (*)(int))dispatch[85])(set_sys_last_vars);
}
void PyErr_SetRaisedException(PyObject *exc) {
    if (!dispatch[86]) return;
    ((void (*)(PyObject *))dispatch[86])(exc);
}
void PyErr_WriteUnraisable(PyObject *obj) {
    if (!dispatch[87]) return;
    ((void (*)(PyObject *))dispatch[87])(obj);
}
PyObject *PyException_GetTraceback(PyObject *ex) {
    if (!dispatch[88]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[88])(ex);
}
PyObject *Py_GetConstantBorrowed(unsigned int constant_id) {
    if (!dispatch[89]) return NULL;
    return ((PyObject *(*)(unsigned int))dispatch[89])(constant_id);
}
PyObject *PyImport_Import(PyObject *name) {
    if (!dispatch[90]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[90])(name);
}
void _Py_IncRef(PyObject *o) {
    if (!o) return;
    int64_t rc = *(int64_t *)o;
    if (rc < (1LL << 30)) {
        *(int64_t *)o = rc + 1;
    }
}
void _Py_DecRef(PyObject *o) {
    if (!o) return;
    int64_t rc = *(int64_t *)o;
    if (rc >= (1LL << 30)) return;
    rc--;
    *(int64_t *)o = rc;
    if (rc <= 0 && dispatch[62]) {
        ((void (*)(PyObject *))dispatch[62])(o);
    }
}
void *PyInterpreterState_Get(void) {
    if (!dispatch[93]) return NULL;
    return ((void *(*)(void))dispatch[93])();
}
int64_t PyInterpreterState_GetID(void *interp) {
    if (!dispatch[94]) return -1;
    return ((int64_t (*)(void *))dispatch[94])(interp);
}
int Py_IsFinalizing(void) {
    if (!dispatch[95]) return 0;
    return ((int (*)(void))dispatch[95])();
}
int Py_IsInitialized(void) {
    if (!dispatch[96]) return 1;
    return ((int (*)(void))dispatch[96])();
}
int Py_IS_TYPE(PyObject *o, PyTypeObject *type) {
    if (!dispatch[97]) return 0;
    return ((int (*)(PyObject *, PyTypeObject *))dispatch[97])(o, type);
}
PyTypeObject *Py_TYPE(PyObject *o) {
    if (!o) return NULL;
    PyTypeObject *t = *(PyTypeObject *const *)((const char *)o + 8);
    if (t) return t;
    if (!dispatch[98]) return NULL;
    return ((PyTypeObject *(*)(PyObject *))dispatch[98])(o);
}
unsigned long long PyLong_AsUnsignedLongLong(PyObject *o) {
    if (!dispatch[99]) return (unsigned long long)-1;
    return ((unsigned long long (*)(PyObject *))dispatch[99])(o);
}
int PyModule_Exec(PyObject *module) {
    if (!dispatch[100]) return -1;
    return ((int (*)(PyObject *))dispatch[100])(module);
}
PyObject *PyModule_FromSlotsAndSpec(const void *slots, PyObject *spec) {
    if (!dispatch[101]) return NULL;
    return ((PyObject *(*)(const void *, PyObject *))dispatch[101])(slots, spec);
}
PyObject *PyModule_GetDict(PyObject *module) {
    if (!dispatch[102]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[102])(module);
}
PyObject *PyModule_GetNameObject(PyObject *module) {
    if (!dispatch[103]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[103])(module);
}
PyObject *PyNumber_Index(PyObject *o) {
    if (!dispatch[104]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[104])(o);
}
PyObject *PyObject_GetAttr(PyObject *o, PyObject *attr_name) {
    if (!dispatch[105]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[105])(o, attr_name);
}
int PyObject_SetAttr(PyObject *o, PyObject *attr_name, PyObject *v) {
    if (!dispatch[106]) return -1;
    return ((int (*)(PyObject *, PyObject *, PyObject *))dispatch[106])(o, attr_name, v);
}
int PyObject_SetItem(PyObject *o, PyObject *key, PyObject *v) {
    if (!dispatch[107]) return -1;
    return ((int (*)(PyObject *, PyObject *, PyObject *))dispatch[107])(o, key, v);
}
PyObject *PyObject_VectorcallMethod(PyObject *name, PyObject *const *args, size_t nargsf, PyObject *kwnames) {
    if (!dispatch[108]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *const *, size_t, PyObject *))dispatch[108])(name, args, nargsf, kwnames);
}
int PyTraceBack_Print(PyObject *v, PyObject *f) {
    if (!dispatch[109]) return 0;
    return ((int (*)(PyObject *, PyObject *))dispatch[109])(v, f);
}
unsigned long PyType_GetFlags(PyTypeObject *type) {
    if (!type) return 0;
    return *(const unsigned long *)((const char *)type + 168);
}
PyObject *PyType_GetModuleName(PyTypeObject *type) {
    if (!dispatch[111]) return NULL;
    return ((PyObject *(*)(PyTypeObject *))dispatch[111])(type);
}
PyObject *PyType_GetName(PyTypeObject *type) {
    if (!dispatch[112]) return NULL;
    return ((PyObject *(*)(PyTypeObject *))dispatch[112])(type);
}
PyObject *PyType_GetQualName(PyTypeObject *type) {
    if (!dispatch[113]) return NULL;
    return ((PyObject *(*)(PyTypeObject *))dispatch[113])(type);
}
void *PyType_GetSlot(PyTypeObject *type, int slot) {
    if (!dispatch[114]) return NULL;
    return ((void *(*)(PyTypeObject *, int))dispatch[114])(type, slot);
}
PyObject *PyUnicode_AsEncodedString(PyObject *unicode, const char *encoding, const char *errors) {
    if (!dispatch[115]) return NULL;
    return ((PyObject *(*)(PyObject *, const char *, const char *))dispatch[115])(unicode, encoding, errors);
}
PyObject *PyUnicodeDecodeError_Create(const char *encoding, const char *object, Py_ssize_t length, Py_ssize_t start, Py_ssize_t end, const char *reason) {
    if (!dispatch[116]) return NULL;
    return ((PyObject *(*)(const char *, const char *, Py_ssize_t, Py_ssize_t, Py_ssize_t, const char *))dispatch[116])(encoding, object, length, start, end, reason);
}
int PyUnicode_EqualToUTF8AndSize(PyObject *unicode, const char *str, Py_ssize_t size) {
    if (!dispatch[117]) return 0;
    return ((int (*)(PyObject *, const char *, Py_ssize_t))dispatch[117])(unicode, str, size);
}
void PyUnicode_InternInPlace(PyObject **string) {
    if (!dispatch[118]) return;
    ((void (*)(PyObject **))dispatch[118])(string);
}
void PyCriticalSection_Begin(void *c, PyObject *op) {
    (void)c;
    (void)op;
}
void PyCriticalSection_End(void *c) {
    (void)c;
}

// Additional stubs for robustness (not in dispatch table): return NULL with no crash.
PyObject *PyUnicode_FromFormatV(const char *format, va_list vargs) {
    if (!dispatch[214] || !format) return NULL;
    struct BuildArg stack_args[32];
    uint64_t count = 0;
    struct BuildArg *args = fython_pack_format_args_dyn(format, vargs, stack_args, &count);
    if (!args) return NULL;
    PyObject *res = ((PyObject *(*)(const char *, struct BuildArg *, uint64_t))dispatch[214])(format, args, count);
    if (args != stack_args) free(args);
    return res;
}

PyObject *PyUnicode_FromFormat(const char *format, ...) {
    if (!dispatch[214] || !format) return NULL;
    va_list ap;
    va_start(ap, format);
    PyObject *res = PyUnicode_FromFormatV(format, ap);
    va_end(ap);
    return res;
}
PyObject *PyObject_Repr(PyObject *o) {
    if (!dispatch[119]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[119])(o);
}
PyObject *PyObject_Str(PyObject *o) {
    if (!dispatch[120]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[120])(o);
}
// CPython signature: int PyErr_WarnEx(PyObject *category, const char *message,
//                                      Py_ssize_t stacklevel)
int PyErr_WarnEx(PyObject *c, const char *m, Py_ssize_t s) { (void)c; (void)m; (void)s; return 0; }
void *PyMem_Malloc(size_t n) { return malloc(n); }
void *PyMem_Realloc(void *p, size_t n) { return realloc(p, n); }
void PyMem_Free(void *p) { free(p); }
void *PyObject_Malloc(size_t n) { return malloc(n); }
void PyObject_Free(void *p) { free(p); }
void PyObject_GC_UnTrack(void *op) { (void)op; }
void PyMutex_Lock(uint8_t *m) {
    if (!m) return;
    while (__atomic_test_and_set(m, __ATOMIC_ACQUIRE)) {
        /* single-interpreter cooperative lock spin */
    }
}
void PyMutex_Unlock(uint8_t *m) {
    if (!m) return;
    __atomic_clear(m, __ATOMIC_RELEASE);
}
// CPython 3.15 signature (11 params). The shim keeps a NULL-returning stub; the
// declared arity/width now match CPython so a caller that passes all eleven
// arguments is ABI-clean.
PyObject *PyEval_EvalCodeEx(PyObject *co, PyObject *globals, PyObject *locals,
                            PyObject *const *args, int argc,
                            PyObject *const *kwds, int kwdc,
                            PyObject *const *defs, int defc,
                            PyObject *kwdefs, PyObject *closure) {
    (void)co; (void)globals; (void)locals; (void)args; (void)argc;
    (void)kwds; (void)kwdc; (void)defs; (void)defc; (void)kwdefs; (void)closure;
    return NULL;
}

static uint64_t fython_pack_build_args(const char *fmt, va_list ap, struct BuildArg *args, uint64_t max_args) {
    uint64_t count = 0;
    if (!fmt) return 0;
    for (const char *p = fmt; *p && count < max_args; p++) {
        switch (*p) {
            case 'i': case 'l': {
                long v = va_arg(ap, long);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'I': case 'L': case 'k': case 'n': case 'N': {
                if (*p == 'N') {
                    void *v = va_arg(ap, void *);
                    args[count].tag = BA_OBJ; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++;
                    break;
                }
                unsigned long long v = va_arg(ap, unsigned long long);
                args[count].tag = BA_UINT; args[count].bits = (uint64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'f': case 'd': {
                double v = va_arg(ap, double);
                args[count].tag = BA_DOUBLE; args[count].bits = 0; args[count].ptr = NULL; args[count].d = v; count++; break;
            }
            case 'O': case 'S': case 'T': {
                void *v = va_arg(ap, void *);
                args[count].tag = BA_OBJ; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++; break;
            }
            case 's': case 'z': case 'y': case 'Y': {
                char *v = va_arg(ap, char *);
                args[count].tag = BA_STR; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++; break;
            }
            case 'u': {
                void *v = va_arg(ap, void *);
                args[count].tag = BA_OBJ; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++; break;
            }
            default: break;
        }
    }
    return count;
}

// --- Group 1: core C-API helpers (slots 121..153) ---
PyObject *PyException_GetCause(PyObject *ex) {
    if (!dispatch[121]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[121])(ex);
}
void PyException_SetCause(PyObject *ex, PyObject *cause) {
    if (!dispatch[122]) return;
    ((void (*)(PyObject *, PyObject *))dispatch[122])(ex, cause);
}
int PyException_SetTraceback(PyObject *ex, PyObject *tb) {
    if (!dispatch[123]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[123])(ex, tb);
}
PyObject *PyFrozenSet_New(PyObject *iterable) {
    if (!dispatch[124]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[124])(iterable);
}
PyObject *PyImport_ImportModule(const char *name) {
    if (!dispatch[125]) return NULL;
    return ((PyObject *(*)(const char *))dispatch[125])(name);
}
PyObject *PyLong_FromUnsignedLong(unsigned long v) {
    if (!dispatch[126]) return NULL;
    return ((PyObject *(*)(unsigned long))dispatch[126])(v);
}
PyObject *PyLong_FromVoidPtr(void *p) {
    if (!dispatch[127]) return NULL;
    return ((PyObject *(*)(void *))dispatch[127])(p);
}
PyObject *PyNumber_And(PyObject *a, PyObject *b) {
    if (!dispatch[128]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[128])(a, b);
}
PyObject *PyNumber_FloorDivide(PyObject *a, PyObject *b) {
    if (!dispatch[129]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[129])(a, b);
}
PyObject *PyNumber_Multiply(PyObject *a, PyObject *b) {
    if (!dispatch[130]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[130])(a, b);
}
PyObject *PyNumber_Power(PyObject *a, PyObject *b, PyObject *c) {
    if (!dispatch[131]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *, PyObject *))dispatch[131])(a, b, c);
}
int PyObject_DelItem(PyObject *o, PyObject *k) {
    if (!dispatch[132]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[132])(o, k);
}
PyObject *PyObject_GetItem(PyObject *o, PyObject *k) {
    if (!dispatch[133]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[133])(o, k);
}
PyObject *PyObject_GetIter(PyObject *o) {
    if (!dispatch[134]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[134])(o);
}
Py_ssize_t PyObject_Hash(PyObject *o) {
    if (!dispatch[135]) return -1;
    return ((Py_ssize_t (*)(PyObject *))dispatch[135])(o);
}
int PyObject_IsInstance(PyObject *inst, PyObject *cls) {
    if (!dispatch[136]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[136])(inst, cls);
}
int PyObject_IsSubclass(PyObject *derived, PyObject *cls) {
    if (!dispatch[137]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[137])(derived, cls);
}
int PyObject_IsTrue(PyObject *o) {
    if (!dispatch[138]) return -1;
    return ((int (*)(PyObject *))dispatch[138])(o);
}
PyObject *PyObject_RichCompare(PyObject *a, PyObject *b, int op) {
    if (!dispatch[139]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *, int))dispatch[139])(a, b, op);
}
Py_ssize_t PyObject_Size(PyObject *o) {
    if (!dispatch[140]) return -1;
    return ((Py_ssize_t (*)(PyObject *))dispatch[140])(o);
}
int PySequence_Check(PyObject *o) {
    if (!dispatch[141]) return 0;
    return ((int (*)(PyObject *))dispatch[141])(o);
}
int PySequence_Contains(PyObject *seq, PyObject *ob) {
    if (!dispatch[142]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[142])(seq, ob);
}
PyObject *PySequence_GetSlice(PyObject *o, Py_ssize_t i1, Py_ssize_t i2) {
    if (!dispatch[143]) return NULL;
    return ((PyObject *(*)(PyObject *, Py_ssize_t, Py_ssize_t))dispatch[143])(o, i1, i2);
}
Py_ssize_t PySequence_Size(PyObject *o) {
    if (!dispatch[144]) return -1;
    return ((Py_ssize_t (*)(PyObject *))dispatch[144])(o);
}
int PySet_Add(PyObject *set, PyObject *key) {
    if (!dispatch[145]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[145])(set, key);
}
Py_ssize_t PySlice_AdjustIndices(Py_ssize_t length, Py_ssize_t *start, Py_ssize_t *stop, Py_ssize_t step) {
    if (!dispatch[146]) return 0;
    return ((Py_ssize_t (*)(Py_ssize_t, Py_ssize_t *, Py_ssize_t *, Py_ssize_t))dispatch[146])(length, start, stop, step);
}
int PySlice_Unpack(PyObject *slice, Py_ssize_t *start, Py_ssize_t *stop, Py_ssize_t *step) {
    if (!dispatch[147]) return -1;
    return ((int (*)(PyObject *, Py_ssize_t *, Py_ssize_t *, Py_ssize_t *))dispatch[147])(slice, start, stop, step);
}
int PyCallable_Check(PyObject *o) {
    if (!dispatch[148]) return 0;
    return ((int (*)(PyObject *))dispatch[148])(o);
}
PyObject *PyErr_NoMemory(void) {
    if (!dispatch[149]) return NULL;
    return ((PyObject *(*)(void))dispatch[149])();
}
PyObject *PyList_AsTuple(PyObject *v) {
    if (!dispatch[150]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[150])(v);
}
int PyModule_Add(PyObject *mod, const char *name, PyObject *value) {
    if (!dispatch[151]) return -1;
    return ((int (*)(PyObject *, const char *, PyObject *))dispatch[151])(mod, name, value);
}
PyObject *PyUnicode_AsUTF8String(PyObject *unicode) {
    if (!dispatch[152]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[152])(unicode);
}
PyObject *PyUnicode_FromEncodedObject(PyObject *obj, const char *encoding, const char *errors) {
    if (!dispatch[153]) return NULL;
    return ((PyObject *(*)(PyObject *, const char *, const char *))dispatch[153])(obj, encoding, errors);
}

// --- Group 2: strong-ref, buffer/view, compact unicode, AArch64 variadic (slots 154..163) ---
char *PyByteArray_AsString(PyObject *o) {
    if (!dispatch[154]) return NULL;
    return ((char *(*)(PyObject *))dispatch[154])(o);
}
Py_ssize_t PyByteArray_Size(PyObject *o) {
    if (!dispatch[155]) return -1;
    return ((Py_ssize_t (*)(PyObject *))dispatch[155])(o);
}
int PyDict_GetItemRef(PyObject *d, PyObject *k, PyObject **result) {
    if (!dispatch[156]) return -1;
    return ((int (*)(PyObject *, PyObject *, PyObject **))dispatch[156])(d, k, result);
}
int PyIter_NextItem(PyObject *iter, PyObject **item) {
    if (!dispatch[157]) return -1;
    return ((int (*)(PyObject *, PyObject **))dispatch[157])(iter, item);
}
/* CPython 3.14+ returns the item directly and hands back a strong reference.
   The pre-3.14 out-parameter form truncated the returned pointer to 32 bits
   when an extension called it through this shim. */
PyObject *PyList_GetItemRef(PyObject *list, Py_ssize_t idx) {
    if (!dispatch[158]) return NULL;
    return ((PyObject *(*)(PyObject *, Py_ssize_t))dispatch[158])(list, idx);
}
PyObject *PyMemoryView_FromObject(PyObject *base) {
    if (!dispatch[159]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[159])(base);
}
PyObject *PyUnicode_New(Py_ssize_t size, uint32_t maxchar) {
    if (!dispatch[160]) return NULL;
    return ((PyObject *(*)(Py_ssize_t, uint32_t))dispatch[160])(size, maxchar);
}
PyObject *PyObject_CallMethod(PyObject *obj, const char *name, const char *format, ...) {
    if (!dispatch[161]) return NULL;
    struct BuildArg args[32];
    va_list ap;
    va_start(ap, format);
    uint64_t count = fython_pack_build_args(format, ap, args, 32);
    va_end(ap);
    return ((PyObject *(*)(PyObject *, const char *, const char *, struct BuildArg *, uint64_t))dispatch[161])(obj, name, format, args, count);
}
PyObject *PyObject_CallMethodObjArgs(PyObject *obj, PyObject *name, ...) {
    if (!dispatch[162]) return NULL;
    PyObject *stack[32];
    PyObject **arr = stack;
    size_t cap = 32, n = 0;
    va_list ap;
    va_start(ap, name);
    for (;;) {
        PyObject *arg = va_arg(ap, PyObject *);
        if (!arg) break;
        if (n == cap) {
            size_t ncap = cap * 2;
            PyObject **tmp = (PyObject **)(arr == stack ? malloc(ncap * sizeof(PyObject *)) : realloc(arr, ncap * sizeof(PyObject *)));
            if (!tmp) {
                va_end(ap);
                if (arr != stack) free(arr);
                return NULL;
            }
            if (arr == stack) memcpy(tmp, stack, n * sizeof(PyObject *));
            arr = tmp;
            cap = ncap;
        }
        arr[n++] = arg;
    }
    va_end(ap);
    PyObject *res = ((PyObject *(*)(PyObject *, PyObject *, Py_ssize_t, PyObject **))dispatch[162])(obj, name, (Py_ssize_t)n, arr);
    if (arr != stack) free(arr);
    return res;
}
PyObject *PyObject_CallFunction(PyObject *callable, const char *format, ...) {
    if (!dispatch[163]) return NULL;
    struct BuildArg args[32];
    va_list ap;
    va_start(ap, format);
    uint64_t count = fython_pack_build_args(format, ap, args, 32);
    va_end(ap);
    return ((PyObject *(*)(PyObject *, const char *, struct BuildArg *, uint64_t))dispatch[163])(callable, format, args, count);
}

// --- Group 3: heap types, inline type data, generic alias (slots 164..170) ---
PyObject *PyObject_GenericGetDict(PyObject *obj, void *context) {
    if (!dispatch[164]) return NULL;
    return ((PyObject *(*)(PyObject *, void *))dispatch[164])(obj, context);
}
int PyObject_GenericSetDict(PyObject *obj, PyObject *value, void *context) {
    if (!dispatch[165]) return -1;
    return ((int (*)(PyObject *, PyObject *, void *))dispatch[165])(obj, value, context);
}
void *PyObject_GetTypeData(PyObject *obj, PyTypeObject *cls) {
    if (!dispatch[166]) return NULL;
    return ((void *(*)(PyObject *, PyTypeObject *))dispatch[166])(obj, cls);
}
void *PyObject_GetTypeData_DuringGC(PyObject *obj, PyTypeObject *cls) {
    if (!dispatch[167]) return NULL;
    return ((void *(*)(PyObject *, PyTypeObject *))dispatch[167])(obj, cls);
}
int PyType_Freeze(PyTypeObject *type) {
    if (!dispatch[168]) return -1;
    return ((int (*)(PyTypeObject *))dispatch[168])(type);
}
PyObject *PyType_FromSlots(const void *slots) {
    if (!dispatch[169]) return NULL;
    return ((PyObject *(*)(const void *))dispatch[169])(slots);
}
PyObject *Py_GenericAlias(PyObject *origin, PyObject *args) {
    if (!dispatch[170]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[170])(origin, args);
}

// --- CPython 3.15 extended C-API (slots 171..203) ---
double PyComplex_RealAsDouble(PyObject *op) {
    if (!dispatch[171]) return -1.0;
    double out = -1.0;
    ((void (*)(PyObject *, double *))dispatch[171])(op, &out);
    return out;
}
double PyComplex_ImagAsDouble(PyObject *op) {
    if (!dispatch[172]) return -1.0;
    double out = -1.0;
    ((void (*)(PyObject *, double *))dispatch[172])(op, &out);
    return out;
}
void PyDict_Clear(PyObject *mp) {
    if (!dispatch[173]) return;
    ((void (*)(PyObject *))dispatch[173])(mp);
}
int PyDict_Contains(PyObject *mp, PyObject *key) {
    if (!dispatch[174]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[174])(mp, key);
}
PyObject *PyDict_Copy(PyObject *mp) {
    if (!dispatch[175]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[175])(mp);
}
int PyDict_DelItem(PyObject *mp, PyObject *key) {
    if (!dispatch[176]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[176])(mp, key);
}
PyObject *PyDict_Keys(PyObject *mp) {
    if (!dispatch[177]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[177])(mp);
}
int PyDict_Update(PyObject *mp, PyObject *other) {
    if (!dispatch[178]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[178])(mp, other);
}
PyObject *PyFrozenDict_New(PyObject *iterable) {
    if (!dispatch[179]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[179])(iterable);
}
PyObject *PyMapping_Items(PyObject *o) {
    if (!dispatch[180]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[180])(o);
}
PyObject *PySet_New(PyObject *iterable) {
    if (!dispatch[181]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[181])(iterable);
}
int PySet_Contains(PyObject *anyset, PyObject *key) {
    if (!dispatch[182]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[182])(anyset, key);
}
PyObject *PyList_GetSlice(PyObject *list, Py_ssize_t low, Py_ssize_t high) {
    if (!dispatch[183]) return NULL;
    return ((PyObject *(*)(PyObject *, Py_ssize_t, Py_ssize_t))dispatch[183])(list, low, high);
}
int PyIter_Check(PyObject *o) {
    if (!dispatch[184]) return 0;
    return ((int (*)(PyObject *))dispatch[184])(o);
}
PyObject *PyNumber_Remainder(PyObject *o1, PyObject *o2) {
    if (!dispatch[185]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[185])(o1, o2);
}
PyObject *PyNumber_TrueDivide(PyObject *o1, PyObject *o2) {
    if (!dispatch[186]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[186])(o1, o2);
}
PyObject *PyLong_FromInt32(int32_t value) {
    if (!dispatch[187]) return NULL;
    return ((PyObject *(*)(int32_t))dispatch[187])(value);
}
PyObject *PyLong_FromUInt32(uint32_t value) {
    if (!dispatch[188]) return NULL;
    return ((PyObject *(*)(uint32_t))dispatch[188])(value);
}
Py_ssize_t PyLong_AsNativeBytes(PyObject *v, void *buffer, Py_ssize_t n_bytes, int flags) {
    if (!dispatch[189]) return -1;
    return ((Py_ssize_t (*)(PyObject *, void *, Py_ssize_t, int))dispatch[189])(v, buffer, n_bytes, flags);
}
PyObject *PyLong_FromNativeBytes(const void *buffer, size_t n_bytes, int flags) {
    if (!dispatch[190]) return NULL;
    return ((PyObject *(*)(const void *, size_t, int))dispatch[190])(buffer, n_bytes, flags);
}

// --- PEP 757 PyLongLayout / PyLongExport / PyLongWriter ---
typedef struct PyLongLayout {
    uint8_t bits_per_digit;
    uint8_t digit_size;
    int8_t digits_order;
    int8_t digit_endianness;
} PyLongLayout;

typedef struct PyLongExport {
    int64_t value;
    uint8_t negative;
    Py_ssize_t ndigits;
    const void *digits;
    uintptr_t _reserved;
} PyLongExport;

typedef struct PyLongWriter {
    int negative;
    Py_ssize_t ndigits;
    uint32_t *digits;
} PyLongWriter;

static const PyLongLayout fython_long_layout = {
    .bits_per_digit = 30,
    .digit_size = 4,
    .digits_order = -1,
    .digit_endianness = -1,
};

const PyLongLayout *PyLong_GetNativeLayout(void) {
    return &fython_long_layout;
}

int PyLong_Export(PyObject *obj, PyLongExport *export_long) {
    if (!export_long) return -1;
    memset(export_long, 0, sizeof(*export_long));
    if (!dispatch[191]) return -1;
    int64_t i64 = 0;
    int32_t neg = 0;
    int64_t ndigits = 0;
    int rc = ((int (*)(PyObject *, int64_t *, int32_t *, int64_t *))dispatch[191])(obj, &i64, &neg, &ndigits);
    if (rc < 0) return -1;
    if (rc == 0) {
        export_long->value = i64;
        export_long->digits = NULL;
        return 0;
    }
    if (!dispatch[192] || ndigits <= 0) return -1;
    uint32_t *buf = (uint32_t *)calloc((size_t)ndigits, sizeof(uint32_t));
    if (!buf) return -1;
    if (((int (*)(PyObject *, void *, int64_t))dispatch[192])(obj, buf, ndigits) != 0) {
        free(buf);
        return -1;
    }
    export_long->value = 0;
    export_long->negative = (uint8_t)(neg != 0 ? 1 : 0);
    export_long->ndigits = (Py_ssize_t)ndigits;
    export_long->digits = buf;
    export_long->_reserved = (uintptr_t)buf;
    return 0;
}

void PyLong_FreeExport(PyLongExport *export_long) {
    if (!export_long) return;
    if (export_long->_reserved) {
        free((void *)export_long->_reserved);
        export_long->_reserved = 0;
    }
    export_long->digits = NULL;
    export_long->ndigits = 0;
}

PyLongWriter *PyLongWriter_Create(int negative, Py_ssize_t ndigits, void **digits) {
    if (ndigits < 0 || !digits) return NULL;
    PyLongWriter *w = (PyLongWriter *)malloc(sizeof(PyLongWriter));
    if (!w) return NULL;
    size_t alloc_n = ndigits > 0 ? (size_t)ndigits : 1;
    uint32_t *buf = (uint32_t *)calloc(alloc_n, sizeof(uint32_t));
    if (!buf) {
        free(w);
        return NULL;
    }
    w->negative = negative != 0 ? 1 : 0;
    w->ndigits = ndigits;
    w->digits = buf;
    *digits = buf;
    return w;
}

PyObject *PyLongWriter_Finish(PyLongWriter *writer) {
    if (!writer) return NULL;
    PyObject *res = NULL;
    if (dispatch[193]) {
        res = ((PyObject *(*)(int32_t, const void *, int64_t))dispatch[193])(
            (int32_t)writer->negative, writer->digits, (int64_t)writer->ndigits);
    }
    free(writer->digits);
    free(writer);
    return res;
}

void PyLongWriter_Discard(PyLongWriter *writer) {
    if (!writer) return;
    free(writer->digits);
    free(writer);
}

// --- PyUnicodeWriter & PyUnicode_DATA ---
typedef struct PyUnicodeWriter {
    char *buf;
    size_t len;
    size_t cap;
} PyUnicodeWriter;

static int fython_uw_reserve(PyUnicodeWriter *w, size_t extra) {
    if (w->len + extra <= w->cap) return 0;
    size_t ncap = w->cap ? w->cap * 2 : 32;
    while (ncap < w->len + extra) ncap *= 2;
    char *nb = (char *)realloc(w->buf, ncap);
    if (!nb) return -1;
    w->buf = nb;
    w->cap = ncap;
    return 0;
}

PyUnicodeWriter *PyUnicodeWriter_Create(Py_ssize_t length) {
    PyUnicodeWriter *w = (PyUnicodeWriter *)malloc(sizeof(PyUnicodeWriter));
    if (!w) return NULL;
    size_t cap = length > 16 ? (size_t)length : 16;
    w->buf = (char *)malloc(cap);
    if (!w->buf) {
        free(w);
        return NULL;
    }
    w->len = 0;
    w->cap = cap;
    return w;
}

void PyUnicodeWriter_Discard(PyUnicodeWriter *writer) {
    if (!writer) return;
    free(writer->buf);
    free(writer);
}

int PyUnicodeWriter_WriteUTF8(PyUnicodeWriter *writer, const char *str, Py_ssize_t size) {
    if (!writer || !str) return -1;
    size_t n = size < 0 ? strlen(str) : (size_t)size;
    if (n == 0) return 0;
    if (fython_uw_reserve(writer, n) != 0) return -1;
    memcpy(writer->buf + writer->len, str, n);
    writer->len += n;
    return 0;
}

int PyUnicodeWriter_WriteChar(PyUnicodeWriter *writer, uint32_t ch) {
    if (!writer || ch > 0x10FFFFu) return -1;
    char tmp[4];
    size_t n = 0;
    if (ch <= 0x7Fu) {
        tmp[0] = (char)ch;
        n = 1;
    } else if (ch <= 0x7FFu) {
        tmp[0] = (char)(0xC0u | (ch >> 6));
        tmp[1] = (char)(0x80u | (ch & 0x3Fu));
        n = 2;
    } else if (ch <= 0xFFFFu) {
        tmp[0] = (char)(0xE0u | (ch >> 12));
        tmp[1] = (char)(0x80u | ((ch >> 6) & 0x3Fu));
        tmp[2] = (char)(0x80u | (ch & 0x3Fu));
        n = 3;
    } else {
        tmp[0] = (char)(0xF0u | (ch >> 18));
        tmp[1] = (char)(0x80u | ((ch >> 12) & 0x3Fu));
        tmp[2] = (char)(0x80u | ((ch >> 6) & 0x3Fu));
        tmp[3] = (char)(0x80u | (ch & 0x3Fu));
        n = 4;
    }
    if (fython_uw_reserve(writer, n) != 0) return -1;
    memcpy(writer->buf + writer->len, tmp, n);
    writer->len += n;
    return 0;
}

PyObject *PyUnicodeWriter_Finish(PyUnicodeWriter *writer) {
    if (!writer) return NULL;
    PyObject *res = PyUnicode_FromStringAndSize(writer->buf, (Py_ssize_t)writer->len);
    free(writer->buf);
    free(writer);
    return res;
}

void *PyUnicode_DATA(PyObject *op) {
    if (!op) return NULL;
    uint32_t state = 0;
    memcpy(&state, (const char *)op + 0x20, sizeof(state));
    if (!(state & (1u << 5))) {
        void *data = NULL;
        memcpy(&data, (const char *)op + 0x38, sizeof(data));
        return data;
    }
    if (state & (1u << 6)) {
        return (char *)op + 0x28;
    }
    return (char *)op + 0x38;
}

// --- Object / Call / Alloc / Constant (slots 194..203) ---
PyObject *PyObject_CallOneArg(PyObject *func, PyObject *arg) {
    if (!dispatch[194]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[194])(func, arg);
}
PyObject *PyObject_VectorcallDict(PyObject *callable, PyObject *const *args, size_t nargsf, PyObject *kwargs) {
    if (!dispatch[195]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *const *, size_t, PyObject *))dispatch[195])(callable, args, nargsf, kwargs);
}
PyObject *PyObject_Dir(PyObject *o) {
    if (!dispatch[196]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[196])(o);
}
int PyObject_GenericSetAttr(PyObject *o, PyObject *name, PyObject *value) {
    if (!dispatch[197]) return -1;
    return ((int (*)(PyObject *, PyObject *, PyObject *))dispatch[197])(o, name, value);
}
int PyObject_GetOptionalAttr(PyObject *o, PyObject *name, PyObject **result) {
    if (!dispatch[198]) return -1;
    return ((int (*)(PyObject *, PyObject *, PyObject **))dispatch[198])(o, name, result);
}
int PyObject_HasAttrWithError(PyObject *o, PyObject *name) {
    if (!dispatch[199]) return -1;
    return ((int (*)(PyObject *, PyObject *))dispatch[199])(o, name);
}
Py_ssize_t PyObject_LengthHint(PyObject *o, Py_ssize_t defaultvalue) {
    if (!dispatch[200]) return defaultvalue;
    return ((Py_ssize_t (*)(PyObject *, Py_ssize_t))dispatch[200])(o, defaultvalue);
}
PyObject *PyObject_Init(PyObject *op, PyTypeObject *tp) {
    if (!dispatch[201]) return op;
    return ((PyObject *(*)(PyObject *, PyTypeObject *))dispatch[201])(op, tp);
}
void PyObject_GC_Del(void *op) {
    if (!op) return;
    if (dispatch[62]) {
        ((void (*)(PyObject *))dispatch[62])((PyObject *)op);
    }
}
PyObject *PyType_GenericAlloc(PyTypeObject *type, Py_ssize_t nitems) {
    if (!dispatch[202]) return NULL;
    return ((PyObject *(*)(PyTypeObject *, Py_ssize_t))dispatch[202])(type, nitems);
}
PyObject *Py_GetConstant(unsigned int constant_id) {
    if (!dispatch[203]) return NULL;
    return ((PyObject *(*)(unsigned int))dispatch[203])(constant_id);
}

// --- orjson / CPython 3.15 ABI helpers (slots 204..213) ---
PyObject *PyErr_NewException(const char *name, PyObject *base, PyObject *dict) {
    if (!dispatch[204]) return NULL;
    return ((PyObject *(*)(const char *, PyObject *, PyObject *))dispatch[204])(name, base, dict);
}
PyObject *PyMapping_GetItemString(PyObject *o, const char *key) {
    if (!dispatch[205]) return NULL;
    return ((PyObject *(*)(PyObject *, const char *))dispatch[205])(o, key);
}
int PyObject_HasAttr(PyObject *o, PyObject *attr_name) {
    if (!dispatch[206]) return 0;
    return ((int (*)(PyObject *, PyObject *))dispatch[206])(o, attr_name);
}
PyObject *PyType_GetDict(PyTypeObject *tp) {
    if (!dispatch[207]) return NULL;
    return ((PyObject *(*)(PyTypeObject *))dispatch[207])(tp);
}
PyObject *PyUnicode_InternFromString(const char *u) {
    if (!dispatch[208]) return NULL;
    return ((PyObject *(*)(const char *))dispatch[208])(u);
}
Py_ssize_t Py_HashBuffer(const void *ptr, Py_ssize_t len) {
    if (!dispatch[209]) return 0;
    return ((Py_ssize_t (*)(const void *, Py_ssize_t))dispatch[209])(ptr, len);
}
int _PyBytes_Resize(PyObject **pv, Py_ssize_t newsize) {
    if (!dispatch[210]) return -1;
    return ((int (*)(PyObject **, Py_ssize_t))dispatch[210])(pv, newsize);
}
PyObject *_PyDict_NewPresized(Py_ssize_t minused) {
    if (!dispatch[211]) return NULL;
    return ((PyObject *(*)(Py_ssize_t))dispatch[211])(minused);
}
int _PyDict_SetItem_KnownHash_LockHeld(PyObject *mp, PyObject *key, PyObject *value, Py_ssize_t hash) {
    if (!dispatch[212]) return -1;
    return ((int (*)(PyObject *, PyObject *, PyObject *, Py_ssize_t))dispatch[212])(mp, key, value, hash);
}
int _PyLong_AsByteArray(PyObject *v, unsigned char *bytes, size_t n, int little_endian, int is_signed, int with_exceptions) {
    if (!dispatch[213]) return -1;
    return ((int (*)(PyObject *, unsigned char *, size_t, int, int, int))dispatch[213])(v, bytes, n, little_endian, is_signed, with_exceptions);
}
int PyObject_RichCompareBool(PyObject *v, PyObject *w, int op) {
    if (!dispatch[215]) return -1;
    return ((int (*)(PyObject *, PyObject *, int))dispatch[215])(v, w, op);
}
PyObject *PyTuple_GetSlice(PyObject *p, Py_ssize_t low, Py_ssize_t high) {
    if (!dispatch[216]) return NULL;
    return ((PyObject *(*)(PyObject *, Py_ssize_t, Py_ssize_t))dispatch[216])(p, low, high);
}

// --- regex / pure-C helpers ---
void *PyThread_allocate_lock(void) {
    pthread_mutex_t *m = (pthread_mutex_t *)malloc(sizeof(pthread_mutex_t));
    if (!m) return NULL;
    if (pthread_mutex_init(m, NULL) != 0) {
        free(m);
        return NULL;
    }
    return (void *)m;
}
void PyThread_free_lock(void *lock) {
    if (!lock) return;
    pthread_mutex_t *m = (pthread_mutex_t *)lock;
    pthread_mutex_destroy(m);
    free(m);
}
int PyThread_acquire_lock(void *lock, int waitflag) {
    if (!lock) return 0;
    pthread_mutex_t *m = (pthread_mutex_t *)lock;
    int rc = waitflag ? pthread_mutex_lock(m) : pthread_mutex_trylock(m);
    return rc == 0 ? 1 : 0;
}
void PyThread_release_lock(void *lock) {
    if (!lock) return;
    pthread_mutex_unlock((pthread_mutex_t *)lock);
}
PyObject *PyBytes_FromString(const char *v) {
    return PyBytes_FromStringAndSize(v, v ? (Py_ssize_t)strlen(v) : 0);
}
PyObject *PyLong_FromSize_t(size_t v) {
    return PyLong_FromUnsignedLongLong((unsigned long long)v);
}
int PyErr_CheckSignals(void) {
    return 0;
}
void PyObject_ClearWeakRefs(PyObject *op) {
    (void)op;
}
PyObject *_PyObject_New(PyTypeObject *tp) {
    return PyType_GenericAlloc(tp, 0);
}

// --- slots 217..231 ---
PyObject *PyBytes_FromObject(PyObject *o) {
    if (!dispatch[217]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[217])(o);
}
PyObject *PyDict_GetItem(PyObject *mp, PyObject *key) {
    if (!dispatch[218]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[218])(mp, key);
}
int PyList_Reverse(PyObject *list) {
    if (!dispatch[219]) return -1;
    return ((int (*)(PyObject *))dispatch[219])(list);
}
size_t PyLong_AsSize_t(PyObject *pylong) {
    if (!dispatch[220]) return (size_t)-1;
    return ((size_t (*)(PyObject *))dispatch[220])(pylong);
}
unsigned long PyLong_AsUnsignedLong(PyObject *pylong) {
    if (!dispatch[221]) return (unsigned long)-1;
    return ((unsigned long (*)(PyObject *))dispatch[221])(pylong);
}
PyObject *PyLong_FromString(const char *str, char **pend, int base) {
    if (!dispatch[222]) return NULL;
    return ((PyObject *(*)(const char *, char **, int))dispatch[222])(str, pend, base);
}
PyObject *PyLong_FromUnicodeObject(PyObject *u, int base) {
    if (!dispatch[223]) return NULL;
    return ((PyObject *(*)(PyObject *, int))dispatch[223])(u, base);
}
PyObject *PyMapping_Keys(PyObject *o) {
    if (!dispatch[224]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[224])(o);
}
PyObject *PyMapping_Values(PyObject *o) {
    if (!dispatch[225]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[225])(o);
}
PyObject *PyObject_CallObject(PyObject *callable, PyObject *args) {
    if (!dispatch[226]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[226])(callable, args);
}
PyObject *PyUnicode_FromKindAndData(int kind, const void *buffer, Py_ssize_t size) {
    if (!dispatch[227]) return NULL;
    return ((PyObject *(*)(int, const void *, Py_ssize_t))dispatch[227])(kind, buffer, size);
}
PyObject *PyUnicode_FromObject(PyObject *obj) {
    if (!dispatch[228]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[228])(obj);
}
Py_ssize_t PyUnicode_GetLength(PyObject *unicode) {
    if (!dispatch[229]) return -1;
    return ((Py_ssize_t (*)(PyObject *))dispatch[229])(unicode);
}
PyObject *PyUnicode_Join(PyObject *separator, PyObject *seq) {
    if (!dispatch[230]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[230])(separator, seq);
}
PyObject *PyUnicode_Substring(PyObject *str, Py_ssize_t start, Py_ssize_t end) {
    if (!dispatch[231]) return NULL;
    return ((PyObject *(*)(PyObject *, Py_ssize_t, Py_ssize_t))dispatch[231])(str, start, end);
}

// --- Cython 3.x pure-C helpers ---
const unsigned long Py_Version = 0x030F03F0UL;

int PyOS_snprintf(char *str, size_t size, const char *format, ...) {
    va_list ap;
    va_start(ap, format);
    int n = vsnprintf(str, size, format, ap);
    va_end(ap);
    return n;
}
int PyUnstable_Object_EnableDeferredRefcount(PyObject *op) {
    (void)op;
    return 0;
}
int PyGC_Disable(void) { return 1; }
int PyGC_Enable(void) { return 1; }
void PyObject_GC_Track(void *op) { (void)op; }
void PyType_Modified(PyTypeObject *t) { (void)t; }
int PyObject_GC_IsFinalized(PyObject *op) { (void)op; return 0; }
int PyObject_CallFinalizerFromDealloc(PyObject *op) { (void)op; return 0; }
int Py_EnterRecursiveCall(const char *where) { (void)where; return 0; }
void Py_LeaveRecursiveCall(void) {}
PyObject *_PyObject_GC_New(PyTypeObject *tp) {
    return PyType_GenericAlloc(tp, 0);
}
PyObject *PyTuple_FromArray(PyObject *const *arr, Py_ssize_t n) {
    if (n < 0) return NULL;
    PyObject *t = PyTuple_New(n);
    if (!t) return NULL;
    for (Py_ssize_t i = 0; i < n; i++) {
        _Py_IncRef(arr[i]);
        PyTuple_SetItem(t, i, arr[i]);
    }
    return t;
}
int PyObject_Not(PyObject *o) {
    if (!dispatch[138]) return -1;
    int r = ((int (*)(PyObject *))dispatch[138])(o);
    if (r < 0) return -1;
    return r ? 0 : 1;
}
int PyUnicode_Equal(PyObject *s1, PyObject *s2) {
    return PyObject_RichCompareBool(s1, s2, 2);
}
int PyErr_ExceptionMatches(PyObject *exc) {
    PyObject *cur = PyErr_Occurred();
    if (!cur) return 0;
    if (!dispatch[83]) return 0;
    return ((int (*)(PyObject *, PyObject *))dispatch[83])(cur, exc);
}
int PyErr_WarnFormat(PyObject *cat, Py_ssize_t stacklevel, const char *fmt, ...) {
    (void)cat; (void)stacklevel; (void)fmt;
    return 0;
}

// Inert Cython __Pyx_AddTraceback / __Pyx_CreateCodeObjects / exc_info stubs.
// Immortal refcnt (0xFFFFFFFF) prevents CPython 3.15 inline Py_DECREF from calling _Py_Dealloc.
typedef struct _fython_err_stackitem {
    PyObject *exc_value;
    struct _fython_err_stackitem *previous_item;
} _fython_err_stackitem;
static _fython_err_stackitem _fython_dummy_exc_state = { NULL, NULL };
static struct { uint64_t refcnt; void *ob_type; char pad[496]; } _fython_dummy_code = { 0xFFFFFFFFULL, &PyBaseObject_Type, {0} };
static struct { uint64_t refcnt; void *ob_type; char pad[496]; } _fython_dummy_frame = { 0xFFFFFFFFULL, &PyBaseObject_Type, {0} };
static void *_fython_ensure_tstate(void) {
    // offsetof(PyThreadState, current_exception) == 0x88, exc_info == 0x90 on CPython 3.15 (darwin/arm64).
    if (*(void **)(_fython_dummy_tstate.dummy + 0x90) == NULL) {
        *(void **)(_fython_dummy_tstate.dummy + 0x90) = &_fython_dummy_exc_state;
    }
    return &_fython_dummy_tstate;
}
void *PyThreadState_Get(void) { return _fython_ensure_tstate(); }
void *PyThreadState_GetUnchecked(void) { return _fython_ensure_tstate(); }
PyObject *PyCode_NewEmpty(const char *filename, const char *funcname, int firstlineno) {
    (void)filename; (void)funcname; (void)firstlineno;
    return (PyObject *)&_fython_dummy_code;
}
PyObject *PyUnstable_Code_NewWithPosOnlyArgs(
    int a1, int a2, int a3, int a4, int a5, int a6,
    PyObject *p1, PyObject *p2, PyObject *p3, PyObject *p4,
    PyObject *p5, PyObject *p6, PyObject *p7, PyObject *p8,
    PyObject *p9, int a7, PyObject *p10, PyObject *p11) {
    (void)a1; (void)a2; (void)a3; (void)a4; (void)a5; (void)a6;
    (void)p1; (void)p2; (void)p3; (void)p4; (void)p5; (void)p6;
    (void)p7; (void)p8; (void)p9; (void)a7; (void)p10; (void)p11;
    return (PyObject *)&_fython_dummy_code;
}
PyObject *PyFrame_New(void *tstate, PyObject *code, PyObject *globals, PyObject *locals) {
    (void)tstate; (void)code; (void)globals; (void)locals;
    return (PyObject *)&_fython_dummy_frame;
}
int PyTraceBack_Here(PyObject *frame) {
    (void)frame;
    return 0;
}

// --- slots 232..252 ---
int PyArg_ValidateKeywordArguments(PyObject *kw) {
    if (!dispatch[232]) return 0;
    return ((int (*)(PyObject *))dispatch[232])(kw);
}
int PyDict_Pop(PyObject *dict, PyObject *key, PyObject **result) {
    if (!dispatch[233]) return -1;
    return ((int (*)(PyObject *, PyObject *, PyObject **))dispatch[233])(dict, key, result);
}
PyObject *PyDict_SetDefault(PyObject *mp, PyObject *key, PyObject *defaultobj) {
    if (!dispatch[234]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *, PyObject *))dispatch[234])(mp, key, defaultobj);
}
int PyDict_SetDefaultRef(PyObject *mp, PyObject *key, PyObject *default_value, PyObject **result) {
    if (!dispatch[235]) return -1;
    return ((int (*)(PyObject *, PyObject *, PyObject *, PyObject **))dispatch[235])(mp, key, default_value, result);
}
PyObject *_PyDict_GetItem_KnownHash(PyObject *mp, PyObject *key, Py_ssize_t hash) {
    if (!dispatch[236]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *, Py_ssize_t))dispatch[236])(mp, key, hash);
}
PyObject *PyImport_AddModuleRef(const char *name) {
    if (!dispatch[237]) return NULL;
    return ((PyObject *(*)(const char *))dispatch[237])(name);
}
PyObject *PyImport_GetModule(PyObject *name) {
    if (!dispatch[238]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[238])(name);
}
PyObject *PyImport_GetModuleDict(void) {
    if (!dispatch[239]) return NULL;
    return ((PyObject *(*)(void))dispatch[239])();
}
PyObject *PyImport_ImportModuleLevelObject(PyObject *name, PyObject *globals, PyObject *locals, PyObject *fromlist, int level) {
    if (!dispatch[240]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *, PyObject *, PyObject *, int))dispatch[240])(name, globals, locals, fromlist, level);
}
PyObject *PyMethod_New(PyObject *func, PyObject *self) {
    if (!dispatch[241]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[241])(func, self);
}
const char *PyModule_GetName(PyObject *m) {
    if (!dispatch[242]) return NULL;
    return ((const char *(*)(PyObject *))dispatch[242])(m);
}
PyObject *PyModule_NewObject(PyObject *name) {
    if (!dispatch[243]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[243])(name);
}
PyObject *PyNumber_InPlaceAdd(PyObject *o1, PyObject *o2) {
    if (!dispatch[244]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[244])(o1, o2);
}
void PyObject_ClearManagedDict(PyObject *obj) {
    if (dispatch[245]) ((void (*)(PyObject *))dispatch[245])(obj);
}
int PyObject_VisitManagedDict(PyObject *obj, void *visit, void *arg) {
    if (!dispatch[246]) return 0;
    return ((int (*)(PyObject *, void *, void *))dispatch[246])(obj, visit, arg);
}
PyObject **_PyObject_GetDictPtr(PyObject *obj) {
    if (!dispatch[247]) return NULL;
    return ((PyObject **(*)(PyObject *))dispatch[247])(obj);
}
PyObject *PyType_FromMetaclass(PyTypeObject *metaclass, PyObject *module, void *spec, PyObject *bases) {
    if (!dispatch[248]) return NULL;
    return ((PyObject *(*)(PyTypeObject *, PyObject *, void *, PyObject *))dispatch[248])(metaclass, module, spec, bases);
}
PyObject *_PyType_Lookup(PyTypeObject *tp, PyObject *name) {
    if (!dispatch[249]) return NULL;
    return ((PyObject *(*)(PyTypeObject *, PyObject *))dispatch[249])(tp, name);
}
PyObject *PyUnicode_Concat(PyObject *left, PyObject *right) {
    if (!dispatch[250]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[250])(left, right);
}
PyObject *PyUnicode_DecodeLatin1(const char *s, Py_ssize_t length, const char *errors) {
    if (!dispatch[251]) return NULL;
    return ((PyObject *(*)(const char *, Py_ssize_t, const char *))dispatch[251])(s, length, errors);
}
PyObject *PyUnicode_DecodeUTF8(const char *s, Py_ssize_t length, const char *errors) {
    if (!dispatch[252]) return NULL;
    return ((PyObject *(*)(const char *, Py_ssize_t, const char *))dispatch[252])(s, length, errors);
}

// --- PyYAML incremental slots 253..258 ---
int PyLong_AsInt(PyObject *o) {
    if (!dispatch[253]) return -1;
    return ((int (*)(PyObject *))dispatch[253])(o);
}
PyObject *PyObject_Format(PyObject *obj, PyObject *format_spec) {
    if (!dispatch[254]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[254])(obj, format_spec);
}
Py_ssize_t PyUnicode_CopyCharacters(PyObject *to, Py_ssize_t to_start, PyObject *from, Py_ssize_t from_start, Py_ssize_t how_many) {
    if (!dispatch[255]) return -1;
    return ((Py_ssize_t (*)(PyObject *, Py_ssize_t, PyObject *, Py_ssize_t, Py_ssize_t))dispatch[255])(to, to_start, from, from_start, how_many);
}
Py_ssize_t PyUnicode_FindChar(PyObject *str, uint32_t ch, Py_ssize_t start, Py_ssize_t end, int direction) {
    if (!dispatch[256]) return -1;
    return ((Py_ssize_t (*)(PyObject *, uint32_t, Py_ssize_t, Py_ssize_t, int))dispatch[256])(str, ch, start, end, direction);
}
PyObject *PyUnicode_Format(PyObject *format, PyObject *args) {
    if (!dispatch[257]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[257])(format, args);
}
PyObject *PyUnicode_FromOrdinal(int ordinal) {
    if (!dispatch[258]) return NULL;
    return ((PyObject *(*)(int))dispatch[258])(ordinal);
}

// --- Async web C-extension slots 259..261 ---
PyObject *PyMemoryView_FromMemory(char *mem, Py_ssize_t size, int flags) {
    if (!dispatch[259]) return NULL;
    return ((PyObject *(*)(char *, Py_ssize_t, int))dispatch[259])(mem, size, flags);
}
int PyByteArray_Resize(PyObject *ba, Py_ssize_t len) {
    if (!dispatch[260]) return -1;
    return ((int (*)(PyObject *, Py_ssize_t))dispatch[260])(ba, len);
}
PyObject *PyType_GetModuleByDef(PyTypeObject *tp, void *def) {
    if (!dispatch[261]) return NULL;
    return ((PyObject *(*)(PyTypeObject *, void *))dispatch[261])(tp, def);
}

// --- Context dispatch slots 262..264 ---
PyObject *PyContext_CopyCurrent(void) {
    if (!dispatch[262]) return NULL;
    return ((PyObject *(*)(void))dispatch[262])();
}
int PyContext_Enter(PyObject *ctx) {
    if (!dispatch[263]) return -1;
    return ((int (*)(PyObject *))dispatch[263])(ctx);
}
int PyContext_Exit(PyObject *ctx) {
    if (!dispatch[264]) return -1;
    return ((int (*)(PyObject *))dispatch[264])(ctx);
}

// --- Raw memory, fork, signal, thread ident, and FS-default unicode helpers ---
#include <pthread.h>
#include <signal.h>

void *PyMem_RawMalloc(size_t n) { return malloc(n ? n : 1); }
void *PyMem_RawCalloc(size_t nelem, size_t elsize) { return calloc(nelem ? nelem : 1, elsize ? elsize : 1); }
void *PyMem_RawRealloc(void *p, size_t n) { return realloc(p, n ? n : 1); }
void PyMem_RawFree(void *p) { free(p); }

void PyOS_BeforeFork(void) {}
void PyOS_AfterFork_Parent(void) {}
void PyOS_AfterFork_Child(void) {}

typedef void (*fython_sighandler_t)(int);
fython_sighandler_t PyOS_setsig(int sig, fython_sighandler_t handler) {
    struct sigaction sa, old;
    memset(&sa, 0, sizeof(sa));
    sa.sa_handler = handler;
    sigemptyset(&sa.sa_mask);
    sa.sa_flags = 0;
    if (sigaction(sig, &sa, &old) == -1) {
        return SIG_ERR;
    }
    return old.sa_handler;
}

unsigned long PyThread_get_thread_ident(void) {
    return (unsigned long)(uintptr_t)pthread_self();
}

PyObject *PyUnicode_DecodeFSDefault(const char *s) {
    if (!s) return NULL;
    return PyUnicode_FromStringAndSize(s, (Py_ssize_t)strlen(s));
}
PyObject *PyUnicode_EncodeFSDefault(PyObject *unicode) {
    if (!unicode) return NULL;
    return PyUnicode_AsUTF8String(unicode);
}

// --- Slot 265: _PyMemoryView_GetContiguous ---
PyObject *PyMemoryView_GetContiguous(PyObject *obj, int buffertype, char order) {
    if (!dispatch[265]) return NULL;
    return ((PyObject *(*)(PyObject *, int, char))dispatch[265])(obj, buffertype, order);
}

// --- IEEE-754 float/double endian packing helpers (shim-only) ---
#include <math.h>

int PyFloat_Pack4(double x, char *p, int le) {
    float y = (float)x;
    if (isinf(y) && !isinf(x)) {
        PyErr_SetString(PyExc_OverflowError, "float too large to pack with f format");
        return -1;
    }
    uint32_t u = 0;
    memcpy(&u, &y, sizeof(u));
    unsigned char *s = (unsigned char *)p;
    if (le) {
        s[0] = (unsigned char)(u & 0xffu);
        s[1] = (unsigned char)((u >> 8) & 0xffu);
        s[2] = (unsigned char)((u >> 16) & 0xffu);
        s[3] = (unsigned char)((u >> 24) & 0xffu);
    } else {
        s[0] = (unsigned char)((u >> 24) & 0xffu);
        s[1] = (unsigned char)((u >> 16) & 0xffu);
        s[2] = (unsigned char)((u >> 8) & 0xffu);
        s[3] = (unsigned char)(u & 0xffu);
    }
    return 0;
}

int PyFloat_Pack8(double x, char *p, int le) {
    uint64_t u = 0;
    memcpy(&u, &x, sizeof(u));
    unsigned char *s = (unsigned char *)p;
    if (le) {
        for (int i = 0; i < 8; i++) s[i] = (unsigned char)((u >> (8 * i)) & 0xffu);
    } else {
        for (int i = 0; i < 8; i++) s[7 - i] = (unsigned char)((u >> (8 * i)) & 0xffu);
    }
    return 0;
}

double PyFloat_Unpack4(const char *p, int le) {
    const unsigned char *s = (const unsigned char *)p;
    uint32_t u = 0;
    if (le) {
        u = ((uint32_t)s[0]) | ((uint32_t)s[1] << 8) | ((uint32_t)s[2] << 16) | ((uint32_t)s[3] << 24);
    } else {
        u = ((uint32_t)s[0] << 24) | ((uint32_t)s[1] << 16) | ((uint32_t)s[2] << 8) | ((uint32_t)s[3]);
    }
    float y = 0.0f;
    memcpy(&y, &u, sizeof(y));
    return (double)y;
}

double PyFloat_Unpack8(const char *p, int le) {
    const unsigned char *s = (const unsigned char *)p;
    uint64_t u = 0;
    if (le) {
        for (int i = 0; i < 8; i++) u |= ((uint64_t)s[i] << (8 * i));
    } else {
        for (int i = 0; i < 8; i++) u |= ((uint64_t)s[7 - i] << (8 * i));
    }
    double y = 0.0;
    memcpy(&y, &u, sizeof(y));
    return y;
}

// --- Pure-C C-API helpers forwarding to existing dispatch slots (no new slots) ---
#include <errno.h>

extern void _Py_IncRef(PyObject *o);
extern void _Py_DecRef(PyObject *o);
#define Py_IncRef _Py_IncRef
#define Py_DecRef _Py_DecRef
extern PyObject *PyObject_GetAttr(PyObject *o, PyObject *name);
extern PyObject *PyObject_GetAttrString(PyObject *o, const char *name);
extern PyObject *PyObject_CallObject(PyObject *callable, PyObject *args);
extern PyObject *PyObject_CallOneArg(PyObject *callable, PyObject *arg);
extern PyObject *PyObject_CallNoArgs(PyObject *callable);
extern PyObject *PyObject_CallMethod(PyObject *o, const char *name, const char *fmt, ...);
extern PyObject *PyTuple_New(Py_ssize_t len);
extern int PyTuple_SetItem(PyObject *t, Py_ssize_t pos, PyObject *v);
extern Py_ssize_t PyList_Size(PyObject *o);
extern PyObject *PyList_GetSlice(PyObject *o, Py_ssize_t lo, Py_ssize_t hi);
extern int PyList_SetItem(PyObject *o, Py_ssize_t i, PyObject *v);
extern int PyList_Append(PyObject *o, PyObject *v);
extern PyObject *PyDict_New(void);
extern int PyDict_SetItem(PyObject *d, PyObject *k, PyObject *v);
extern PyObject *PyImport_GetModule(PyObject *name);
extern PyObject *PyImport_ImportModule(const char *name);
extern PyObject *PyUnicode_FromString(const char *u);
extern const char *PyUnicode_AsUTF8AndSize(PyObject *o, Py_ssize_t *size);
extern PyObject *PyLong_FromLong(long v);
extern unsigned long long PyLong_AsUnsignedLongLong(PyObject *o);
extern Py_ssize_t PyLong_AsSsize_t(PyObject *o);
extern int PyLong_AsInt(PyObject *o);
extern PyObject *PyNumber_Index(PyObject *o);
extern PyObject *PyComplex_FromDoubles(double r, double i);
extern double PyComplex_RealAsDouble(PyObject *o);
extern double PyComplex_ImagAsDouble(PyObject *o);
extern int PyObject_RichCompareBool(PyObject *a, PyObject *b, int op);
extern int PyObject_IsInstance(PyObject *inst, PyObject *cls);
extern int PyObject_HasAttr(PyObject *o, PyObject *attr_name);
extern PyObject *PyErr_Occurred(void);
extern PyObject *PyErr_GetRaisedException(void);
extern void PyErr_SetRaisedException(PyObject *exc);
extern void PyErr_Clear(void);
extern void PyErr_SetObject(PyObject *exc, PyObject *value);
extern void PyErr_SetString(PyObject *exc, const char *msg);
extern void PyErr_WriteUnraisable(PyObject *obj);
extern void *PyObject_Malloc(size_t n);

const char *Py_FileSystemDefaultEncoding = "utf-8";

Py_ssize_t Py_HashPointer(const void *ptr) {
    uintptr_t u = (uintptr_t)ptr;
    Py_ssize_t h = (Py_ssize_t)(u ^ (u >> 4));
    return h == -1 ? -2 : h;
}

void _Py_FatalErrorFunc(const char *func, const char *message) {
    fprintf(stderr, "Fatal Python error: %s: %s\n", func ? func : "<unknown>", message ? message : "");
    fflush(stderr);
    abort();
}

PyObject *PyObject_SelfIter(PyObject *obj) {
    if (obj) Py_IncRef(obj);
    return obj;
}

void PyErr_SetNone(PyObject *exception) {
    PyErr_SetObject(exception, (PyObject *)&_Py_NoneStruct);
}

PyObject *PyErr_SetFromErrno(PyObject *exc) {
    int err = errno;
    PyErr_SetString(exc ? exc : PyExc_OSError, strerror(err));
    return NULL;
}

void PyErr_FormatUnraisable(const char *format, ...) {
    char buf[512];
    if (format) {
        va_list ap;
        va_start(ap, format);
        vsnprintf(buf, sizeof(buf), format, ap);
        va_end(ap);
        fprintf(stderr, "Exception ignored in: %s\n", buf);
    }
    PyObject *exc = PyErr_GetRaisedException();
    if (exc) {
        PyErr_SetRaisedException(exc);
        PyErr_WriteUnraisable(NULL);
    }
}

void PyErr_Fetch(PyObject **ptype, PyObject **pvalue, PyObject **ptraceback) {
    PyObject *exc = PyErr_GetRaisedException();
    if (!exc) {
        if (ptype) *ptype = NULL;
        if (pvalue) *pvalue = NULL;
        if (ptraceback) *ptraceback = NULL;
        return;
    }
    PyObject *tp = *(PyObject **)((char *)exc + 8);
    if (tp) Py_IncRef(tp);
    if (ptype) *ptype = tp;
    if (pvalue) *pvalue = exc;
    else Py_DecRef(exc);
    if (ptraceback) *ptraceback = NULL;
}

void PyErr_Restore(PyObject *type, PyObject *value, PyObject *traceback) {
    Py_DecRef(traceback);
    if (value) {
        PyErr_SetRaisedException(value);
        Py_DecRef(type);
    } else if (type) {
        PyErr_SetObject(type, (PyObject *)&_Py_NoneStruct);
        Py_DecRef(type);
    } else {
        PyErr_Clear();
    }
}

typedef struct { double real; double imag; } fython_Py_complex;

PyObject *PyComplex_FromCComplex(fython_Py_complex cval) {
    return PyComplex_FromDoubles(cval.real, cval.imag);
}

fython_Py_complex PyComplex_AsCComplex(PyObject *op) {
    fython_Py_complex out = {0.0, 0.0};
    out.real = PyComplex_RealAsDouble(op);
    if (out.real == -1.0 && PyErr_Occurred()) {
        out.imag = 0.0;
        return out;
    }
    out.imag = PyComplex_ImagAsDouble(op);
    return out;
}

int PyIndex_Check(PyObject *obj) {
    if (!obj) return 0;
    if (PyObject_IsInstance(obj, (PyObject *)&PyLong_Type) == 1) return 1;
    PyObject *nm = PyUnicode_FromString("__index__");
    if (!nm) return 0;
    int has = PyObject_HasAttr(obj, nm);
    _Py_DecRef(nm);
    return has;
}

PyObject *PyNumber_Long(PyObject *o) {
    if (!o) return NULL;
    return PyObject_CallOneArg((PyObject *)&PyLong_Type, o);
}

Py_ssize_t PyNumber_AsSsize_t(PyObject *item, PyObject *err) {
    if (!item) return -1;
    PyObject *idx = PyNumber_Index(item);
    if (!idx) return -1;
    Py_ssize_t val = PyLong_AsSsize_t(idx);
    Py_DecRef(idx);
    if (val == -1 && PyErr_Occurred() && !err) {
        PyErr_Clear();
        return -1;
    }
    return val;
}

void *PyLong_AsVoidPtr(PyObject *vv) {
    return (void *)(uintptr_t)PyLong_AsUnsignedLongLong(vv);
}

unsigned long long PyLong_AsUnsignedLongLongMask(PyObject *vv) {
    unsigned long long r = PyLong_AsUnsignedLongLong(vv);
    if (r == (unsigned long long)-1 && PyErr_Occurred()) {
        PyErr_Clear();
        return 0;
    }
    return r;
}

int _PyLong_Sign(PyObject *v) {
    PyObject *zero = PyLong_FromLong(0);
    if (!zero) return 0;
    int gt = PyObject_RichCompareBool(v, zero, 4 /* Py_GT */);
    int lt = PyObject_RichCompareBool(v, zero, 0 /* Py_LT */);
    Py_DecRef(zero);
    if (gt == 1) return 1;
    if (lt == 1) return -1;
    return 0;
}

PyObject *PyObject_CallFunctionObjArgs(PyObject *callable, ...) {
    if (!callable) {
        PyErr_SetString(PyExc_SystemError, "NULL callable in PyObject_CallFunctionObjArgs");
        return NULL;
    }
    PyObject *stack[16];
    Py_ssize_t n = 0;
    va_list ap;
    va_start(ap, callable);
    PyObject *arg;
    while ((arg = va_arg(ap, PyObject *)) != NULL) {
        if (n < 16) stack[n] = arg;
        n++;
    }
    va_end(ap);
    PyObject *tup = PyTuple_New(n);
    if (!tup) return NULL;
    if (n <= 16) {
        for (Py_ssize_t i = 0; i < n; i++) {
            Py_IncRef(stack[i]);
            PyTuple_SetItem(tup, i, stack[i]);
        }
    } else {
        va_start(ap, callable);
        for (Py_ssize_t i = 0; i < n; i++) {
            PyObject *a = va_arg(ap, PyObject *);
            Py_IncRef(a);
            PyTuple_SetItem(tup, i, a);
        }
        va_end(ap);
    }
    PyObject *res = PyObject_CallObject(callable, tup);
    Py_DecRef(tup);
    return res;
}

PyObject *PyObject_GenericGetAttr(PyObject *obj, PyObject *name) {
    return PyObject_GetAttr(obj, name);
}

PyObject *PySys_GetObject(const char *name) {
    PyObject *key = PyUnicode_FromString("sys");
    if (!key) return NULL;
    PyObject *sys_mod = PyImport_GetModule(key);
    Py_DecRef(key);
    if (!sys_mod) {
        PyErr_Clear();
        return NULL;
    }
    PyObject *val = PyObject_GetAttrString(sys_mod, name);
    Py_DecRef(sys_mod);
    if (!val) PyErr_Clear();
    return val;
}

extern PyObject *PyIter_Next(PyObject *iter);

int PyList_SetSlice(PyObject *list, Py_ssize_t ilow, Py_ssize_t ihigh, PyObject *itemlist) {
    if (!list) return -1;
    Py_ssize_t n = PyList_Size(list);
    if (n < 0) return -1;
    if (ilow < 0) ilow = 0;
    if (ilow > n) ilow = n;
    if (ihigh < ilow) ihigh = ilow;
    if (ihigh > n) ihigh = n;
    PyObject *head = PyList_GetSlice(list, 0, ilow);
    if (!head) return -1;
    PyObject *tail = PyList_GetSlice(list, ihigh, n);
    if (!tail) { Py_DecRef(head); return -1; }
    PyObject *clr = PyObject_CallMethod(list, "clear", NULL);
    Py_DecRef(clr);
    if (PyErr_Occurred()) { Py_DecRef(head); Py_DecRef(tail); return -1; }
    *(Py_ssize_t *)((char *)list + 16) = 0;
    Py_ssize_t hn = PyList_Size(head);
    for (Py_ssize_t i = 0; i < hn; i++) {
        PyObject *it = PyList_GetItem(head, i);
        if (it && PyList_Append(list, it) < 0) { Py_DecRef(head); Py_DecRef(tail); return -1; }
    }
    if (itemlist) {
        PyObject *iter = PyObject_GetIter(itemlist);
        if (!iter) { Py_DecRef(head); Py_DecRef(tail); return -1; }
        PyObject *it;
        while ((it = PyIter_Next(iter)) != NULL) {
            int rc = PyList_Append(list, it);
            Py_DecRef(it);
            if (rc < 0) { Py_DecRef(iter); Py_DecRef(head); Py_DecRef(tail); return -1; }
        }
        Py_DecRef(iter);
        if (PyErr_Occurred()) { Py_DecRef(head); Py_DecRef(tail); return -1; }
    }
    Py_ssize_t tn = PyList_Size(tail);
    for (Py_ssize_t i = 0; i < tn; i++) {
        PyObject *it = PyList_GetItem(tail, i);
        if (it && PyList_Append(list, it) < 0) { Py_DecRef(head); Py_DecRef(tail); return -1; }
    }
    Py_DecRef(head);
    Py_DecRef(tail);
    return PyErr_Occurred() ? -1 : 0;
}

int PyObject_AsFileDescriptor(PyObject *o) {
    if (!o) return -1;
    if (PyObject_IsInstance(o, (PyObject *)&PyLong_Type) == 1) {
        int fd = PyLong_AsInt(o);
        return fd;
    }
    PyObject *meth = PyObject_CallMethod(o, "fileno", NULL);
    if (!meth) return -1;
    int fd = PyLong_AsInt(meth);
    Py_DecRef(meth);
    return fd;
}

uint32_t *PyUnicode_AsUCS4(PyObject *u, uint32_t *buffer, Py_ssize_t buflen, int copy_null) {
    if (!u || !buffer) return NULL;
    Py_ssize_t nbytes = 0;
    const char *s = PyUnicode_AsUTF8AndSize(u, &nbytes);
    if (!s) return NULL;
    Py_ssize_t out = 0;
    Py_ssize_t i = 0;
    while (i < nbytes) {
        unsigned char c = (unsigned char)s[i];
        uint32_t cp = 0;
        if (c < 0x80) { cp = c; i += 1; }
        else if ((c & 0xE0) == 0xC0 && i + 1 < nbytes) { cp = ((c & 0x1F) << 6) | (s[i+1] & 0x3F); i += 2; }
        else if ((c & 0xF0) == 0xE0 && i + 2 < nbytes) { cp = ((c & 0x0F) << 12) | ((s[i+1] & 0x3F) << 6) | (s[i+2] & 0x3F); i += 3; }
        else if ((c & 0xF8) == 0xF0 && i + 3 < nbytes) { cp = ((c & 0x07) << 18) | ((s[i+1] & 0x3F) << 12) | ((s[i+2] & 0x3F) << 6) | (s[i+3] & 0x3F); i += 4; }
        else { cp = 0xFFFD; i += 1; }
        if (out >= buflen - (copy_null ? 1 : 0)) {
            PyErr_SetString(PyExc_SystemError, "string too long for buffer");
            return NULL;
        }
        buffer[out++] = cp;
    }
    if (copy_null && out < buflen) buffer[out] = 0;
    return buffer;
}

PyObject *PyWeakref_NewRef(PyObject *ob, PyObject *callback) {
    if (!ob) return NULL;
    PyObject *wr_mod = PyImport_ImportModule("weakref");
    if (wr_mod) {
        PyObject *ref_cls = PyObject_GetAttrString(wr_mod, "ref");
        Py_DecRef(wr_mod);
        if (ref_cls) {
            PyObject *res = callback ? PyObject_CallFunctionObjArgs(ref_cls, ob, callback, NULL)
                                     : PyObject_CallOneArg(ref_cls, ob);
            Py_DecRef(ref_cls);
            if (res) return res;
            PyErr_Clear();
        } else {
            PyErr_Clear();
        }
    } else {
        PyErr_Clear();
    }
    if (!callback) {
        return PyCapsule_New((void *)ob, "fython.cweakref", NULL);
    }
    return NULL;
}

int PyWeakref_GetRef(PyObject *ref, PyObject **pobj) {
    if (!ref || !pobj) return -1;
    void *cptr = PyCapsule_GetPointer(ref, "fython.cweakref");
    if (cptr) {
        Py_IncRef((PyObject *)cptr);
        *pobj = (PyObject *)cptr;
        return 1;
    }
    PyErr_Clear();
    PyObject *val = PyObject_CallNoArgs(ref);
    if (!val) {
        *pobj = NULL;
        return -1;
    }
    if (val == (PyObject *)&_Py_NoneStruct) {
        Py_DecRef(val);
        *pobj = NULL;
        return 0;
    }
    *pobj = val;
    return 1;
}

/* Minimal interpreter/thread-state stubs for cffi callback bookkeeping */
static int _fython_interp_stub = 1;
static pthread_mutex_t _fython_tstate_mu = PTHREAD_MUTEX_INITIALIZER;
static PyObject *_fython_tstate_dict = NULL;
static PyObject *_fython_interp_dict = NULL;

void *PyGILState_GetThisThreadState(void) {
    return &_fython_interp_stub;
}
void *PyThreadState_GetInterpreter(void *tstate) {
    (void)tstate;
    return &_fython_interp_stub;
}
void PyThreadState_Clear(void *tstate) { (void)tstate; }
void PyThreadState_Delete(void *tstate) { (void)tstate; }
PyObject *PyThreadState_GetDict(void) {
    pthread_mutex_lock(&_fython_tstate_mu);
    if (!_fython_tstate_dict) _fython_tstate_dict = PyDict_New();
    PyObject *d = _fython_tstate_dict;
    pthread_mutex_unlock(&_fython_tstate_mu);
    return d;
}
PyObject *PyInterpreterState_GetDict(void *interp) {
    (void)interp;
    pthread_mutex_lock(&_fython_tstate_mu);
    if (!_fython_interp_dict) _fython_interp_dict = PyDict_New();
    PyObject *d = _fython_interp_dict;
    pthread_mutex_unlock(&_fython_tstate_mu);
    return d;
}

PyObject *_PyObject_GC_NewVar(PyTypeObject *tp, Py_ssize_t nitems) {
    return PyType_GenericAlloc(tp, nitems);
}

// --- Pure-C helpers for Cython 3.x / SQLAlchemy / lxml (zero new dispatch slots) ---
struct { char dummy[512]; } PyMethodDescr_Type;
struct { char dummy[512]; } PyWrapperDescr_Type;
struct { char dummy[512]; } PyRange_Type;
struct { char dummy[512]; } PyTraceBack_Type;
struct { char dummy[512]; } PyGen_Type;
struct { char dummy[512]; } PyCoro_Type;
void *PyExc_GeneratorExit;
void *PyExc_FutureWarning;
void *PyExc_IOError;
void *PyExc_UnicodeEncodeError;

const unsigned char _Py_ascii_whitespace[128] = {
    0,0,0,0,0,0,0,0, 0,1,1,1,1,1,0,0,
    0,0,0,0,0,0,0,0, 0,0,0,0,1,1,1,1,
    1,0,0,0,0,0,0,0, 0,0,0,0,0,0,0,0,
    0,0,0,0,0,0,0,0, 0,0,0,0,0,0,0,0,
    0,0,0,0,0,0,0,0, 0,0,0,0,0,0,0,0,
    0,0,0,0,0,0,0,0, 0,0,0,0,0,0,0,0,
    0,0,0,0,0,0,0,0, 0,0,0,0,0,0,0,0,
    0,0,0,0,0,0,0,0, 0,0,0,0,0,0,0,0
};

int _PyUnicode_IsWhitespace(uint32_t ch) {
    if (ch < 128) return _Py_ascii_whitespace[ch];
    return (ch == 0x0085 || ch == 0x00A0 || ch == 0x1680 ||
            (ch >= 0x2000 && ch <= 0x200A) ||
            ch == 0x2028 || ch == 0x2029 || ch == 0x202F ||
            ch == 0x205F || ch == 0x3000) ? 1 : 0;
}

extern PyObject *PyBytes_FromStringAndSize(const char *s, Py_ssize_t len);
extern char *PyBytes_AsString(PyObject *o);
extern Py_ssize_t PyBytes_Size(PyObject *o);
extern PyObject *PyFloat_FromDouble(double v);
extern double PyFloat_AsDouble(PyObject *o);
extern int PyIter_NextItem(PyObject *iter, PyObject **item);
extern PyObject *PyList_New(Py_ssize_t size);
extern PyObject *PyList_AsTuple(PyObject *list);
extern PyObject *PyObject_CallOneArg(PyObject *fn, PyObject *arg);
extern PyObject *PyUnicode_FromStringAndSize(const char *s, Py_ssize_t len);
extern PyObject *PyUnicode_AsEncodedString(PyObject *u, const char *enc, const char *errors);
extern PyObject *PyUnicode_DecodeUTF8(const char *s, Py_ssize_t len, const char *errors);
extern PyObject *PyUnicode_DecodeLatin1(const char *s, Py_ssize_t len, const char *errors);
extern int PyUnicode_Equal(PyObject *a, PyObject *b);
extern Py_ssize_t PyUnicode_GetLength(PyObject *o);
extern PyObject *PyUnicode_Substring(PyObject *o, Py_ssize_t start, Py_ssize_t end);
extern PyObject *PyLong_FromLongLong(long long v);

static PyObject *fython_call_builtin(const char *name, PyObject *arg) {
    PyObject *b = PyImport_ImportModule("builtins");
    if (!b) return NULL;
    PyObject *fn = PyObject_GetAttrString(b, name);
    Py_DecRef(b);
    if (!fn) return NULL;
    PyObject *res = PyObject_CallOneArg(fn, arg);
    Py_DecRef(fn);
    return res;
}

static PyObject *fython_call_op(const char *opname, PyObject *a, PyObject *b) {
    PyObject *m = PyImport_ImportModule("operator");
    if (!m) return NULL;
    PyObject *fn = PyObject_GetAttrString(m, opname);
    Py_DecRef(m);
    if (!fn) return NULL;
    PyObject *res = b ? PyObject_CallFunctionObjArgs(fn, a, b, NULL) : PyObject_CallOneArg(fn, a);
    Py_DecRef(fn);
    return res;
}

int PyBytes_AsStringAndSize(PyObject *obj, char **s, Py_ssize_t *len) {
    if (!obj || !s) return -1;
    char *p = PyBytes_AsString(obj);
    if (!p && PyErr_Occurred()) return -1;
    *s = p;
    if (len) *len = PyBytes_Size(obj);
    return 0;
}

PyObject *PyBytes_FromFormat(const char *fmt, ...) {
    char buf[1024];
    va_list ap;
    va_start(ap, fmt);
    int n = vsnprintf(buf, sizeof(buf), fmt ? fmt : "", ap);
    va_end(ap);
    if (n < 0) n = 0;
    if ((size_t)n >= sizeof(buf)) n = (int)(sizeof(buf) - 1);
    return PyBytes_FromStringAndSize(buf, (Py_ssize_t)n);
}

PyObject *PyBytes_Join(PyObject *sep, PyObject *iterable) {
    if (!sep) return NULL;
    return PyObject_CallMethod(sep, "join", "O", iterable);
}

typedef struct {
    PyObject *cap;
    const char *name;
    void *ctx;
    void (*dtor)(PyObject *);
} FythonCapsuleMeta;

static FythonCapsuleMeta *g_capsule_meta = NULL;
static size_t g_capsule_meta_len = 0;
static size_t g_capsule_meta_cap = 0;

static FythonCapsuleMeta *fython_capsule_find(PyObject *cap) {
    if (!cap) return NULL;
    for (size_t i = g_capsule_meta_len; i > 0; i--) {
        if (g_capsule_meta[i - 1].cap == cap) return &g_capsule_meta[i - 1];
    }
    return NULL;
}

static void fython_capsule_record(PyObject *cap, const char *name, void (*dtor)(PyObject *)) {
    FythonCapsuleMeta *m = fython_capsule_find(cap);
    if (m) {
        m->name = name;
        m->dtor = dtor;
        m->ctx = NULL;
        return;
    }
    if (g_capsule_meta_len == g_capsule_meta_cap) {
        size_t ncap = g_capsule_meta_cap ? g_capsule_meta_cap * 2 : 64;
        FythonCapsuleMeta *nb = (FythonCapsuleMeta *)realloc(g_capsule_meta, ncap * sizeof(*nb));
        if (!nb) return;
        g_capsule_meta = nb;
        g_capsule_meta_cap = ncap;
    }
    g_capsule_meta[g_capsule_meta_len].cap = cap;
    g_capsule_meta[g_capsule_meta_len].name = name;
    g_capsule_meta[g_capsule_meta_len].ctx = NULL;
    g_capsule_meta[g_capsule_meta_len].dtor = dtor;
    g_capsule_meta_len++;
}

const char *PyCapsule_GetName(PyObject *capsule) {
    if (!capsule) return NULL;
    FythonCapsuleMeta *m = fython_capsule_find(capsule);
    if (m && m->name) return m->name;
    PyObject *t = NULL, *v = NULL, *tb = NULL;
    PyErr_Fetch(&t, &v, &tb);
    PyObject *name_obj = PyObject_GetAttrString(capsule, "__capsule_name__");
    if (!name_obj) {
        PyErr_Clear();
        PyErr_Restore(t, v, tb);
        return NULL;
    }
    const char *s = PyUnicode_AsUTF8(name_obj);
    char *copy = s ? strdup(s) : NULL;
    if (copy) fython_capsule_record(capsule, copy, m ? m->dtor : NULL);
    Py_DecRef(name_obj);
    PyErr_Restore(t, v, tb);
    return copy;
}
void *PyCapsule_GetContext(PyObject *capsule) {
    FythonCapsuleMeta *m = fython_capsule_find(capsule);
    return m ? m->ctx : NULL;
}
int PyCapsule_IsValid(PyObject *capsule, const char *name) {
    return PyCapsule_GetPointer(capsule, name) != NULL;
}
int PyCapsule_SetDestructor(PyObject *capsule, void (*dtor)(PyObject *)) {
    FythonCapsuleMeta *m = fython_capsule_find(capsule);
    if (m) {
        m->dtor = dtor;
        return 0;
    }
    return -1;
}
int PyCapsule_SetName(PyObject *capsule, const char *name) {
    FythonCapsuleMeta *m = fython_capsule_find(capsule);
    if (m) {
        m->name = name;
        return 0;
    }
    return -1;
}

PyObject *PyClassMethod_New(PyObject *callable) {
    return fython_call_builtin("classmethod", callable);
}
PyObject *PyStaticMethod_New(PyObject *callable) {
    return fython_call_builtin("staticmethod", callable);
}
PyObject *PyDescr_NewClassMethod(PyTypeObject *type, void *method) {
    (void)type; (void)method;
    Py_IncRef((PyObject *)&_Py_NoneStruct);
    return (PyObject *)&_Py_NoneStruct;
}

int PyDict_GetItemStringRef(PyObject *mp, const char *key, PyObject **result) {
    PyObject *k = PyUnicode_FromString(key ? key : "");
    if (!k) { if (result) *result = NULL; return -1; }
    PyObject *r = NULL;
    int rc = PyDict_GetItemRef(mp, k, &r) ? 1 : 0;
    Py_DecRef(k);
    if (result) *result = r;
    else Py_DecRef(r);
    return rc;
}

PyObject *PyEval_GetBuiltins(void) {
    PyObject *b = PyImport_ImportModule("builtins");
    if (!b) return NULL;
    PyObject *d = PyObject_GetAttrString(b, "__dict__");
    Py_DecRef(b);
    return d;
}

double PyOS_string_to_double(const char *s, char **endptr, PyObject *overflow_exception) {
    (void)overflow_exception;
    if (!s) return -1.0;
    char *ep = NULL;
    errno = 0;
    double v = strtod(s, &ep);
    if (endptr) *endptr = ep;
    return v;
}

PyObject *PyFloat_FromString(PyObject *str) {
    return fython_call_builtin("float", str);
}

double PyLong_AsDouble(PyObject *obj) {
    return PyFloat_AsDouble(obj);
}

PyObject *PyIter_Next(PyObject *iter) {
    PyObject *item = NULL;
    int rc = PyIter_NextItem(iter, &item);
    if (rc <= 0) return NULL;
    return item;
}

int PyList_Extend(PyObject *list, PyObject *iterable) {
    PyObject *r = PyObject_CallMethod(list, "extend", "O", iterable);
    if (!r) return -1;
    Py_DecRef(r);
    return 0;
}

int PyList_Insert(PyObject *list, Py_ssize_t index, PyObject *item) {
    PyObject *idx = PyLong_FromLongLong((long long)index);
    if (!idx) return -1;
    PyObject *ins = PyObject_GetAttrString(list, "insert");
    if (!ins) { Py_DecRef(idx); return -1; }
    PyObject *r = PyObject_CallFunctionObjArgs(ins, idx, item, NULL);
    Py_DecRef(ins);
    Py_DecRef(idx);
    if (!r) return -1;
    Py_DecRef(r);
    return 0;
}

int PyList_Sort(PyObject *list) {
    PyObject *r = PyObject_CallMethod(list, "sort", NULL);
    if (!r) return -1;
    Py_DecRef(r);
    return 0;
}

PyObject *PyNumber_Add(PyObject *o1, PyObject *o2) { return fython_call_op("add", o1, o2); }
PyObject *PyNumber_Subtract(PyObject *o1, PyObject *o2) { return fython_call_op("sub", o1, o2); }
PyObject *PyNumber_Or(PyObject *o1, PyObject *o2) { return fython_call_op("or_", o1, o2); }
PyObject *PyNumber_Xor(PyObject *o1, PyObject *o2) { return fython_call_op("xor", o1, o2); }
PyObject *PyNumber_Lshift(PyObject *o1, PyObject *o2) { return fython_call_op("lshift", o1, o2); }
PyObject *PyNumber_Rshift(PyObject *o1, PyObject *o2) { return fython_call_op("rshift", o1, o2); }
PyObject *PyNumber_InPlaceMultiply(PyObject *o1, PyObject *o2) { return fython_call_op("imul", o1, o2); }
PyObject *PyNumber_InPlaceSubtract(PyObject *o1, PyObject *o2) { return fython_call_op("isub", o1, o2); }
PyObject *PyNumber_Absolute(PyObject *o) { return fython_call_op("abs", o, NULL); }
PyObject *PyNumber_Negative(PyObject *o) { return fython_call_op("neg", o, NULL); }
PyObject *PyNumber_Positive(PyObject *o) { return fython_call_op("pos", o, NULL); }
PyObject *PyNumber_Invert(PyObject *o) { return fython_call_op("invert", o, NULL); }
PyObject *PyNumber_Float(PyObject *o) { return fython_call_builtin("float", o); }
PyObject *PyNumber_Divmod(PyObject *o1, PyObject *o2) {
    PyObject *b = PyImport_ImportModule("builtins");
    if (!b) return NULL;
    PyObject *fn = PyObject_GetAttrString(b, "divmod");
    Py_DecRef(b);
    if (!fn) return NULL;
    PyObject *res = PyObject_CallFunctionObjArgs(fn, o1, o2, NULL);
    Py_DecRef(fn);
    return res;
}
PyObject *PyNumber_ToBase(PyObject *n, int base) {
    const char *fn = base == 2 ? "bin" : base == 8 ? "oct" : base == 16 ? "hex" : NULL;
    if (!fn) { PyErr_SetString(PyExc_SystemError, "PyNumber_ToBase: base must be 2, 8, 10, or 16"); return NULL; }
    return fython_call_builtin(fn, n);
}
int PyNumber_Check(PyObject *o) {
    if (!o) return 0;
    return PyObject_IsInstance(o, (PyObject *)&PyLong_Type) == 1 ||
           PyObject_IsInstance(o, (PyObject *)&PyFloat_Type) == 1 ||
           PyObject_IsInstance(o, (PyObject *)&PyComplex_Type) == 1;
}

PyObject *PySequence_List(PyObject *o) { return fython_call_builtin("list", o); }
PyObject *PySequence_Tuple(PyObject *o) { return fython_call_builtin("tuple", o); }

int PySet_Clear(PyObject *set) {
    PyObject *r = PyObject_CallMethod(set, "clear", NULL);
    if (!r) return -1;
    Py_DecRef(r);
    return 0;
}
int PySet_Discard(PyObject *set, PyObject *key) {
    int found = PySet_Contains(set, key);
    if (found < 0) return -1;
    if (found == 0) return 0;
    PyObject *r = PyObject_CallMethod(set, "discard", "O", key);
    if (!r) return -1;
    Py_DecRef(r);
    return 1;
}
PyObject *PySet_Pop(PyObject *set) {
    return PyObject_CallMethod(set, "pop", NULL);
}

PyObject *PySlice_New(PyObject *start, PyObject *stop, PyObject *step) {
    PyObject *saved = PyErr_GetRaisedException();
    PyObject *b = PyImport_ImportModule("builtins");
    PyObject *res = NULL;
    if (b) {
        PyObject *fn = PyObject_GetAttrString(b, "slice");
        Py_DecRef(b);
        if (fn) {
            PyObject *s1 = start ? start : (PyObject *)&_Py_NoneStruct;
            PyObject *s2 = stop ? stop : (PyObject *)&_Py_NoneStruct;
            PyObject *s3 = step ? step : (PyObject *)&_Py_NoneStruct;
            res = PyObject_CallFunctionObjArgs(fn, s1, s2, s3, NULL);
            Py_DecRef(fn);
        }
    }
    if (saved) {
        if (res) {
            PyErr_SetRaisedException(saved);
        } else {
            Py_DecRef(saved);
        }
    }
    return res;
}

PyObject *PyOS_FSPath(PyObject *path) {
    PyObject *os_mod = PyImport_ImportModule("os");
    if (!os_mod) return NULL;
    PyObject *fn = PyObject_GetAttrString(os_mod, "fspath");
    Py_DecRef(os_mod);
    if (!fn) return NULL;
    PyObject *res = PyObject_CallOneArg(fn, path);
    Py_DecRef(fn);
    return res;
}

void PyException_SetContext(PyObject *exc, PyObject *ctx) {
    (void)exc;
    Py_DecRef(ctx);
}

PyObject *PyGen_GetCode(PyObject *gen) {
    if (!gen) return NULL;
    return PyObject_GetAttrString(gen, "gi_code");
}

PyObject *PyThreadState_GetFrame(void *tstate) {
    (void)tstate;
    return NULL;
}

int PyUnstable_Object_IsUniquelyReferenced(PyObject *op) {
    return op && *(Py_ssize_t *)op == 1;
}

int _PyEval_SliceIndex(PyObject *v, Py_ssize_t *pi) {
    if (!v || !pi) return 0;
    if (v == (PyObject *)&_Py_NoneStruct) return 1;
    PyObject *idx = PyNumber_Index(v);
    if (!idx) return 0;
    *pi = PyLong_AsSsize_t(idx);
    Py_DecRef(idx);
    return !PyErr_Occurred();
}

PyObject *_PyLong_Copy(PyObject *src) {
    if (!src) return NULL;
    Py_IncRef(src);
    return src;
}

int PyUnicode_Compare(PyObject *left, PyObject *right) {
    if (PyObject_RichCompareBool(left, right, 2 /* Py_EQ */) == 1) return 0;
    if (PyObject_RichCompareBool(left, right, 0 /* Py_LT */) == 1) return -1;
    return 1;
}

int PyUnicode_Contains(PyObject *container, PyObject *element) {
    return PySequence_Contains(container, element);
}

PyObject *PyUnicode_Decode(const char *s, Py_ssize_t size, const char *encoding, const char *errors) {
    if (!encoding || strcmp(encoding, "utf-8") == 0 || strcmp(encoding, "utf8") == 0) {
        return PyUnicode_DecodeUTF8(s, size, errors);
    }
    if (strcmp(encoding, "latin-1") == 0 || strcmp(encoding, "latin1") == 0 || strcmp(encoding, "iso-8859-1") == 0) {
        return PyUnicode_DecodeLatin1(s, size, errors);
    }
    PyObject *b = PyBytes_FromStringAndSize(s, size);
    if (!b) return NULL;
    PyObject *res = PyObject_CallMethod(b, "decode", "ss", encoding, errors ? errors : "strict");
    Py_DecRef(b);
    return res;
}

PyObject *PyUnicode_DecodeASCII(const char *s, Py_ssize_t size, const char *errors) {
    return PyUnicode_Decode(s, size, "ascii", errors);
}

PyObject *PyUnicode_AsASCIIString(PyObject *unicode) {
    return PyUnicode_AsEncodedString(unicode, "ascii", "strict");
}

PyObject *PyUnicode_Replace(PyObject *str, PyObject *substr, PyObject *replstr, Py_ssize_t maxcount) {
    PyObject *m = PyObject_GetAttrString(str, "replace");
    if (!m) return NULL;
    PyObject *res;
    if (maxcount < 0) {
        res = PyObject_CallFunctionObjArgs(m, substr, replstr, NULL);
    } else {
        PyObject *mc = PyLong_FromLongLong((long long)maxcount);
        res = PyObject_CallFunctionObjArgs(m, substr, replstr, mc, NULL);
        Py_DecRef(mc);
    }
    Py_DecRef(m);
    return res;
}

int PyUnicode_Resize(PyObject **p, Py_ssize_t newsize) {
    if (!p || !*p || newsize < 0) return -1;
    Py_ssize_t cur = PyUnicode_GetLength(*p);
    if (cur == newsize) return 0;
    PyObject *sub = PyUnicode_Substring(*p, 0, newsize < cur ? newsize : cur);
    if (!sub) return -1;
    Py_DecRef(*p);
    *p = sub;
    return 0;
}

PyObject *PyUnicode_Split(PyObject *s, PyObject *sep, Py_ssize_t maxsplit) {
    PyObject *m = PyObject_GetAttrString(s, "split");
    if (!m) return NULL;
    PyObject *sp = sep ? sep : (PyObject *)&_Py_NoneStruct;
    PyObject *ms = PyLong_FromLongLong((long long)maxsplit);
    PyObject *res = PyObject_CallFunctionObjArgs(m, sp, ms, NULL);
    Py_DecRef(ms);
    Py_DecRef(m);
    return res;
}

Py_ssize_t PyUnicode_Tailmatch(PyObject *str, PyObject *substr, Py_ssize_t start, Py_ssize_t end, int direction) {
    PyObject *sub = PyUnicode_Substring(str, start, end);
    if (!sub) return -1;
    PyObject *r = PyObject_CallMethod(sub, direction > 0 ? "endswith" : "startswith", "O", substr);
    Py_DecRef(sub);
    if (!r) return -1;
    Py_ssize_t res = (r == (PyObject *)&_Py_TrueStruct) ? 1 : 0;
    Py_DecRef(r);
    return res;
}

// --- Pure-C async C-extension helpers (zero new dispatch slots) ---

void *PyMem_Calloc(size_t nelem, size_t elsize) {
    if (nelem == 0 || elsize == 0) {
        return calloc(1, 1);
    }
    return calloc(nelem, elsize);
}

int PyObject_GC_IsTracked(PyObject *op) {
    (void)op;
    return 0;
}

int PyModule_AddType(PyObject *mod, PyTypeObject *type) {
    if (!mod || !type) return -1;
    PyObject *name_obj = PyObject_GetAttrString((PyObject *)type, "__name__");
    if (!name_obj) return -1;
    const char *name = PyUnicode_AsUTF8(name_obj);
    if (!name) {
        Py_DecRef(name_obj);
        return -1;
    }
    int rc = PyModule_AddObjectRef(mod, name, (PyObject *)type);
    Py_DecRef(name_obj);
    return rc;
}

// Thread-local repr recursion guard stack for Py_ReprEnter / Py_ReprLeave.
typedef struct _fython_repr_stack {
    PyObject **items;
    size_t len;
    size_t cap;
} _fython_repr_stack;

static pthread_key_t _fython_repr_key;
static pthread_once_t _fython_repr_once = PTHREAD_ONCE_INIT;

static void _fython_repr_destructor(void *ptr) {
    _fython_repr_stack *st = (_fython_repr_stack *)ptr;
    if (st) {
        free(st->items);
        free(st);
    }
}

static void _fython_repr_init_key(void) {
    (void)pthread_key_create(&_fython_repr_key, _fython_repr_destructor);
}

static _fython_repr_stack *_fython_repr_get_stack(void) {
    (void)pthread_once(&_fython_repr_once, _fython_repr_init_key);
    _fython_repr_stack *st = (_fython_repr_stack *)pthread_getspecific(_fython_repr_key);
    if (!st) {
        st = (_fython_repr_stack *)calloc(1, sizeof(_fython_repr_stack));
        if (!st) return NULL;
        (void)pthread_setspecific(_fython_repr_key, st);
    }
    return st;
}

int Py_ReprEnter(PyObject *obj) {
    if (!obj) return 0;
    _fython_repr_stack *st = _fython_repr_get_stack();
    if (!st) return -1;
    for (size_t i = 0; i < st->len; i++) {
        if (st->items[i] == obj) return 1;
    }
    if (st->len == st->cap) {
        size_t ncap = st->cap ? st->cap * 2 : 16;
        PyObject **nitems = (PyObject **)realloc(st->items, ncap * sizeof(PyObject *));
        if (!nitems) return -1;
        st->items = nitems;
        st->cap = ncap;
    }
    st->items[st->len++] = obj;
    return 0;
}

void Py_ReprLeave(PyObject *obj) {
    if (!obj) return;
    _fython_repr_stack *st = _fython_repr_get_stack();
    if (!st) return;
    for (size_t i = st->len; i > 0; i--) {
        if (st->items[i - 1] == obj) {
            st->items[i - 1] = st->items[st->len - 1];
            st->len--;
            return;
        }
    }
}

int PyUnicodeWriter_WriteStr(PyUnicodeWriter *writer, PyObject *obj) {
    if (!writer || !obj) return -1;
    PyObject *s = PyObject_Str(obj);
    if (!s) return -1;
    Py_ssize_t n = 0;
    const char *p = PyUnicode_AsUTF8AndSize(s, &n);
    int rc = p ? PyUnicodeWriter_WriteUTF8(writer, p, n) : -1;
    Py_DecRef(s);
    return rc;
}

int PyUnicodeWriter_WriteRepr(PyUnicodeWriter *writer, PyObject *obj) {
    if (!writer || !obj) return -1;
    PyObject *s = PyObject_Repr(obj);
    if (!s) return -1;
    Py_ssize_t n = 0;
    const char *p = PyUnicode_AsUTF8AndSize(s, &n);
    int rc = p ? PyUnicodeWriter_WriteUTF8(writer, p, n) : -1;
    Py_DecRef(s);
    return rc;
}

int PyUnicodeWriter_WriteSubstring(PyUnicodeWriter *writer, PyObject *str, Py_ssize_t start, Py_ssize_t end) {
    if (!writer || !str) return -1;
    PyObject *sub = PyUnicode_Substring(str, start, end);
    if (!sub) return -1;
    Py_ssize_t n = 0;
    const char *p = PyUnicode_AsUTF8AndSize(sub, &n);
    int rc = p ? PyUnicodeWriter_WriteUTF8(writer, p, n) : -1;
    Py_DecRef(sub);
    return rc;
}

extern int PyObject_HasAttr(PyObject *o, PyObject *attr_name);
extern PyObject *PyUnicode_FromString(const char *u);
extern PyObject *PyObject_Repr(PyObject *o);
extern PyObject *PyObject_Str(PyObject *o);
extern PyObject *PyNumber_Or(PyObject *o1, PyObject *o2);
extern PyObject *PyUnicode_Substring(PyObject *str, Py_ssize_t start, Py_ssize_t end);
extern const char *PyUnicode_AsUTF8(PyObject *unicode);
extern const char *PyUnicode_AsUTF8AndSize(PyObject *unicode, Py_ssize_t *size);
extern Py_ssize_t PyUnicode_GetLength(PyObject *unicode);
extern PyObject *PyBytes_FromStringAndSize(const char *v, Py_ssize_t len);
extern Py_ssize_t PyLong_AsSsize_t(PyObject *o);
extern PyObject *PyErr_Occurred(void);

PyObject *PyNumber_InPlaceOr(PyObject *o1, PyObject *o2) {
    if (!o1 || !o2) return NULL;
    PyObject *ior_name = PyUnicode_FromString("__ior__");
    if (!ior_name) return NULL;
    int has_ior = PyObject_HasAttr(o1, ior_name);
    Py_DecRef(ior_name);
    if (has_ior) {
        PyObject *r = PyObject_CallMethod(o1, "__ior__", "O", o2);
        if (r && r != (PyObject *)&_Py_NotImplementedStruct) {
            return r;
        }
        if (r) Py_DecRef(r);
        if (PyErr_Occurred()) return NULL;
    }
    return PyNumber_Or(o1, o2);
}

PyObject *PyByteArray_FromStringAndSize(const char *s, Py_ssize_t len) {
    if (len < 0) return NULL;
    PyObject *b = PyBytes_FromStringAndSize(s ? s : "", s ? len : 0);
    if (!b) return NULL;
    PyObject *ba = PyObject_CallFunctionObjArgs((PyObject *)&PyByteArray_Type, b, NULL);
    Py_DecRef(b);
    if (!ba) return NULL;
    if (!s && len > 0) {
        if (PyByteArray_Resize(ba, len) < 0) {
            Py_DecRef(ba);
            return NULL;
        }
        char *dst = PyByteArray_AsString(ba);
        if (dst) memset(dst, 0, (size_t)len);
    }
    return ba;
}

Py_ssize_t PyUnicode_Find(PyObject *str, PyObject *substr, Py_ssize_t start, Py_ssize_t end, int direction) {
    if (!str || !substr) return -2;
    PyObject *sub = PyUnicode_Substring(str, start, end);
    if (!sub) return -2;
    PyObject *m = PyObject_CallMethod(sub, direction >= 0 ? "find" : "rfind", "O", substr);
    Py_DecRef(sub);
    if (!m) return -2;
    Py_ssize_t idx = PyLong_AsSsize_t(m);
    Py_DecRef(m);
    if (PyErr_Occurred()) return -2;
    if (idx < 0) return -1;
    Py_ssize_t slen = PyUnicode_GetLength(str);
    if (start < 0) start += slen;
    if (start < 0) start = 0;
    if (start > slen) start = slen;
    return start + idx;
}
