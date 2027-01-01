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
#include <math.h>
#include <pthread.h>
#include <wchar.h>
#include "fython_abi3_shim.h"

// Opaque stubs for PyObject / PyTypeObject (stable layout: refcnt+type).
struct _fython_object { void *a, *b; };
struct _fython_typeobject { char dummy[512]; };
typedef struct _fython_varobject {
    PyObject ob_base;
    Py_ssize_t ob_size;
} PyVarObject;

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
struct _fython_typeobject PyCapsule_Type;
struct _fython_typeobject PyDictProxy_Type;

PyObject *PyObject_Call(PyObject *c, PyObject *a, PyObject *k);
int PySet_Contains(PyObject *anyset, PyObject *key);
extern struct _fython_typeobject PyType_Type;
extern struct _fython_typeobject PyCFunction_Type;
extern struct _fython_typeobject PyFunction_Type;
extern struct _fython_typeobject PyMethod_Type;

// Numeric type blocks are referenced by fython_abi3_bind below.
struct { char dummy[512]; } PyLong_Type;
struct { char dummy[512]; } PyFloat_Type;
struct { char dummy[512]; } PyComplex_Type;
struct { char dummy[512]; } PyBool_Type;

// CPython 3.15 PyNumberMethods layout (64-bit). Cython 3.x reads
// Py_TYPE(obj)->tp_as_number->nb_* directly for optimized numeric ops.
typedef PyObject *(*fython_binaryfunc)(PyObject *, PyObject *);
typedef PyObject *(*fython_ternaryfunc)(PyObject *, PyObject *, PyObject *);
typedef PyObject *(*fython_unaryfunc)(PyObject *);
typedef int (*fython_inquiry)(PyObject *);
typedef struct {
    fython_binaryfunc nb_add;
    fython_binaryfunc nb_subtract;
    fython_binaryfunc nb_multiply;
    fython_binaryfunc nb_remainder;
    fython_binaryfunc nb_divmod;
    fython_ternaryfunc nb_power;
    fython_unaryfunc nb_negative;
    fython_unaryfunc nb_positive;
    fython_unaryfunc nb_absolute;
    fython_inquiry nb_bool;
    fython_unaryfunc nb_invert;
    fython_binaryfunc nb_lshift;
    fython_binaryfunc nb_rshift;
    fython_binaryfunc nb_and;
    fython_binaryfunc nb_xor;
    fython_binaryfunc nb_or;
    fython_unaryfunc nb_int;
    void *nb_reserved;
    fython_unaryfunc nb_float;
    fython_binaryfunc nb_inplace_add;
    fython_binaryfunc nb_inplace_subtract;
    fython_binaryfunc nb_inplace_multiply;
    fython_binaryfunc nb_inplace_remainder;
    fython_ternaryfunc nb_inplace_power;
    fython_binaryfunc nb_inplace_lshift;
    fython_binaryfunc nb_inplace_rshift;
    fython_binaryfunc nb_inplace_and;
    fython_binaryfunc nb_inplace_xor;
    fython_binaryfunc nb_inplace_or;
    fython_binaryfunc nb_floor_divide;
    fython_binaryfunc nb_true_divide;
    fython_binaryfunc nb_inplace_floor_divide;
    fython_binaryfunc nb_inplace_true_divide;
    fython_unaryfunc nb_index;
    fython_binaryfunc nb_matrix_multiply;
    fython_binaryfunc nb_inplace_matrix_multiply;
} FythonNumberMethods;

PyObject *PyNumber_Add(PyObject *, PyObject *);
PyObject *PyNumber_Subtract(PyObject *, PyObject *);
PyObject *PyNumber_Multiply(PyObject *, PyObject *);
PyObject *PyNumber_Remainder(PyObject *, PyObject *);
PyObject *PyNumber_Divmod(PyObject *, PyObject *);
PyObject *PyNumber_Power(PyObject *, PyObject *, PyObject *);
PyObject *PyNumber_Negative(PyObject *);
PyObject *PyNumber_Positive(PyObject *);
PyObject *PyNumber_Absolute(PyObject *);
int PyObject_IsTrue(PyObject *);
PyObject *PyNumber_Invert(PyObject *);
PyObject *PyNumber_Lshift(PyObject *, PyObject *);
PyObject *PyNumber_Rshift(PyObject *, PyObject *);
PyObject *PyNumber_And(PyObject *, PyObject *);
PyObject *PyNumber_Xor(PyObject *, PyObject *);
PyObject *PyNumber_Or(PyObject *, PyObject *);
PyObject *PyNumber_Long(PyObject *);
PyObject *PyNumber_Float(PyObject *);
PyObject *PyNumber_InPlaceAdd(PyObject *, PyObject *);
PyObject *PyNumber_InPlaceSubtract(PyObject *, PyObject *);
PyObject *PyNumber_InPlaceMultiply(PyObject *, PyObject *);
PyObject *PyNumber_InPlaceLshift(PyObject *, PyObject *);
PyObject *PyNumber_InPlaceRshift(PyObject *, PyObject *);
PyObject *PyNumber_InPlaceOr(PyObject *, PyObject *);
PyObject *PyNumber_FloorDivide(PyObject *, PyObject *);
PyObject *PyNumber_TrueDivide(PyObject *, PyObject *);
PyObject *PyNumber_InPlaceFloorDivide(PyObject *, PyObject *);
PyObject *PyNumber_InPlaceTrueDivide(PyObject *, PyObject *);
PyObject *PyNumber_Index(PyObject *);
PyObject *PyNumber_MatrixMultiply(PyObject *, PyObject *);

static FythonNumberMethods _fython_number_methods = {
    PyNumber_Add,
    PyNumber_Subtract,
    PyNumber_Multiply,
    PyNumber_Remainder,
    PyNumber_Divmod,
    PyNumber_Power,
    PyNumber_Negative,
    PyNumber_Positive,
    PyNumber_Absolute,
    PyObject_IsTrue,
    PyNumber_Invert,
    PyNumber_Lshift,
    PyNumber_Rshift,
    PyNumber_And,
    PyNumber_Xor,
    PyNumber_Or,
    PyNumber_Long,
    NULL,
    PyNumber_Float,
    PyNumber_InPlaceAdd,
    PyNumber_InPlaceSubtract,
    PyNumber_InPlaceMultiply,
    NULL,
    NULL,
    PyNumber_InPlaceLshift,
    PyNumber_InPlaceRshift,
    NULL,
    NULL,
    PyNumber_InPlaceOr,
    PyNumber_FloorDivide,
    PyNumber_TrueDivide,
    PyNumber_InPlaceFloorDivide,
    PyNumber_InPlaceTrueDivide,
    PyNumber_Index,
    PyNumber_MatrixMultiply,
    NULL,
};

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
    // Cython 3.x checks tp_as_number->nb_* directly for optimized numeric ops.
    *(void **)(PyLong_Type.dummy + 96) = &_fython_number_methods;
    *(void **)(PyFloat_Type.dummy + 96) = &_fython_number_methods;
    *(void **)(PyComplex_Type.dummy + 96) = &_fython_number_methods;
    *(void **)(PyBool_Type.dummy + 96) = &_fython_number_methods;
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
struct _fython_typeobject PyCFunction_Type;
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
void *PyExc_UnicodeError;
void *PyExc_UnicodeDecodeError;
void *PyExc_Warning;
void *PyExc_UserWarning;
void *PyExc_DeprecationWarning;
void *PyExc_ImportWarning;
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

// --- Arg parsing (variadic: shim collects varargs into array of MAX=32 void*) ---
// Forward to Go handlers with same signature as registry (args, fmt, outArr).
void PyErr_SetString(PyObject *exctype, const char *msg);
static int fython_arg_output_count(const char *fmt);
int PyArg_ParseTuple(PyObject *args, const char *fmt, ...) {
    if (!dispatch[39]) return 0;
    int count = fython_arg_output_count(fmt);
    if (count < 0) {
        PyErr_SetString(PyExc_SystemError, "unsupported or excessive argument format");
        return 0;
    }
    void *outArr[32] = {0};
    va_list ap; va_start(ap, fmt);
    for (int i = 0; i < count; i++) outArr[i] = va_arg(ap, void *);
    va_end(ap);
    return ((int (*)(PyObject *, const char *, void *))dispatch[39])(args, fmt, outArr);
}
int PyArg_ParseTupleAndKeywords(PyObject *args, PyObject *kwargs, const char *fmt, const char *const *kwlist, ...) {
    if (!dispatch[40]) return 0;
    int count = fython_arg_output_count(fmt);
    if (count < 0) {
        PyErr_SetString(PyExc_SystemError, "unsupported or excessive argument format");
        return 0;
    }
    void *outArr[32] = {0};
    va_list ap; va_start(ap, kwlist);
    for (int i = 0; i < count; i++) outArr[i] = va_arg(ap, void *);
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
    void *outArr[32] = {0};
    Py_ssize_t n = max;
    if (n < 0) n = 0;
    if (n > 32) n = 32;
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
            // CPython's variadic argument classes: int/unsigned int are 4 bytes
            // on LP64 (and on arm64, where consuming 8 bytes desynchronizes all
            // following variadic slots); long/unsigned long/ssize_t/long long/
            // unsigned long long are 8 bytes.
            case 'b': case 'B': case 'h': case 'i': case 'c': {
                int v = va_arg(ap, int);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'H': case 'I': {
                unsigned int v = va_arg(ap, unsigned int);
                args[count].tag = BA_UINT; args[count].bits = (uint64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'l': {
                long v = va_arg(ap, long);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'k': {
                unsigned long v = va_arg(ap, unsigned long);
                args[count].tag = BA_UINT; args[count].bits = (uint64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'L': {
                long long v = va_arg(ap, long long);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'K': {
                unsigned long long v = va_arg(ap, unsigned long long);
                args[count].tag = BA_UINT; args[count].bits = (uint64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'n': {
                Py_ssize_t v = va_arg(ap, Py_ssize_t);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'N': {
                void *v = va_arg(ap, void *);
                args[count].tag = BA_OBJ; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++; break;
            }
            case 'p': {
                int v = va_arg(ap, int);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(v != 0); args[count].ptr = NULL; args[count].d = 0; count++; break;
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
                args[count].tag = BA_STR; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++;
                if (p[1] == '#' && count < 32) {
                    Py_ssize_t len = va_arg(ap, Py_ssize_t);
                    args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)len; args[count].ptr = NULL; args[count].d = 0; count++;
                    p++;
                }
                break;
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
typedef struct {
    PyModuleDef *def;
    PyObject *module;
} FythonStateModuleEntry;

static pthread_mutex_t _fython_state_modules_mu = PTHREAD_MUTEX_INITIALIZER;
static FythonStateModuleEntry *_fython_state_modules = NULL;
static size_t _fython_state_modules_len = 0;
static size_t _fython_state_modules_cap = 0;

static void _fython_state_record_module(PyModuleDef *def, PyObject *mod) {
    if (!def || !mod) return;
    pthread_mutex_lock(&_fython_state_modules_mu);
    for (size_t i = 0; i < _fython_state_modules_len; i++) {
        if (_fython_state_modules[i].def == def) {
            _fython_state_modules[i].module = mod;
            pthread_mutex_unlock(&_fython_state_modules_mu);
            return;
        }
    }
    if (_fython_state_modules_len == _fython_state_modules_cap) {
        size_t new_cap = _fython_state_modules_cap ? _fython_state_modules_cap * 2 : 16;
        FythonStateModuleEntry *grown = (FythonStateModuleEntry *)realloc(
            _fython_state_modules, new_cap * sizeof(*grown));
        if (!grown) {
            pthread_mutex_unlock(&_fython_state_modules_mu);
            return;
        }
        _fython_state_modules = grown;
        _fython_state_modules_cap = new_cap;
    }
    _fython_state_modules[_fython_state_modules_len].def = def;
    _fython_state_modules[_fython_state_modules_len].module = mod;
    _fython_state_modules_len++;
    pthread_mutex_unlock(&_fython_state_modules_mu);
}

int PyState_AddModule(PyObject *module, PyModuleDef *def) {
    if (!module || !def) {
        PyErr_SetString(PyExc_SystemError, "PyState_AddModule: NULL argument");
        return -1;
    }
    _fython_state_record_module(def, module);
    return 0;
}

PyObject *PyState_FindModule(PyModuleDef *def) {
    if (!def) return NULL;
    PyObject *found = NULL;
    pthread_mutex_lock(&_fython_state_modules_mu);
    for (size_t i = 0; i < _fython_state_modules_len; i++) {
        if (_fython_state_modules[i].def == def) {
            found = _fython_state_modules[i].module;
            break;
        }
    }
    pthread_mutex_unlock(&_fython_state_modules_mu);
    return found;
}

int PyState_RemoveModule(PyModuleDef *def) {
    if (!def) {
        PyErr_SetString(PyExc_SystemError, "PyState_RemoveModule: NULL argument");
        return -1;
    }
    pthread_mutex_lock(&_fython_state_modules_mu);
    for (size_t i = 0; i < _fython_state_modules_len; i++) {
        if (_fython_state_modules[i].def == def) {
            _fython_state_modules[i] = _fython_state_modules[_fython_state_modules_len - 1];
            _fython_state_modules_len--;
            pthread_mutex_unlock(&_fython_state_modules_mu);
            return 0;
        }
    }
    pthread_mutex_unlock(&_fython_state_modules_mu);
    return 0;
}

PyObject *PyModule_Create2(PyModuleDef *def, int state) {
    if (!dispatch[43]) return NULL;
    // dispatch handler signature: func(def unsafe.Pointer, _ int32) unsafe.Pointer ; state is int.
    PyObject *mod = ((PyObject *(*)(PyModuleDef *, int))dispatch[43])(def, state);
    if (mod && def) {
        _fython_state_record_module(def, mod);
    }
    return mod;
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
// Count output pointers for the formats the argument parser understands.
// Mirrors the Go-side format scanner: unknown characters are ignored, and '#'
// consumes the extra length-pointer slot supplied by CPython callers.
static int fython_arg_output_count(const char *fmt) {
    if (!fmt) return -1;
    int count = 0;
    for (const char *p = fmt; *p; p++) {
        char c = *p;
        if (c == ':' || c == ';') break;
        if (c == '|' || c == '$' || c == ' ' || c == '\t' || c == '\n' ||
            c == '(' || c == ')' || c == '[' || c == ']' ||
            c == '{' || c == '}' || c == ',') continue;
        if (c == 'O' && p[1] == '!') {
            count += 2;
            p++;
            continue;
        }
        if (c == 'O' && p[1] == '&') {
            count += 2;
            p++;
            continue;
        }
        if (c == '#') {
            count++;
            if (count > 32) return -1;
            continue;
        }
        if (!strchr("bBhHiIlLkKqQnNfdpOsYyzUtESc", c)) continue;
        count++;
        if (count > 32) return -1;
    }
    return count;
}

int PyArg_VaParseTupleAndKeywords(PyObject *args, PyObject *kwargs,
                                  const char *fmt, const char *const *kwlist,
                                  va_list ap) {
    if (!dispatch[40]) return 0;
    int count = fython_arg_output_count(fmt);
    if (count < 0) {
        PyErr_SetString(PyExc_SystemError, "unsupported or excessive argument format");
        return 0;
    }
    void *outArr[32] = {0};
    va_list copy;
    va_copy(copy, ap);
    for (int i = 0; i < count; i++) outArr[i] = va_arg(copy, void *);
    va_end(copy);
    return ((int (*)(PyObject *, PyObject *, const char *, const char *const *, void *))dispatch[40])(args, kwargs, fmt, kwlist, outArr);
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
PyObject *PyErr_FormatV(PyObject *exctype, const char *format, va_list vargs) {
    if (!dispatch[57]) return NULL;
    struct BuildArg stack_args[32];
    struct BuildArg *args = stack_args;
    uint64_t count = 0;
    if (format) {
        args = fython_pack_format_args_dyn(format, vargs, stack_args, &count);
        if (!args) return NULL;
    }
    PyObject *res = ((PyObject *(*)(PyObject *, const char *, struct BuildArg *, uint64_t))dispatch[57])(exctype, format, args, count);
    if (args != stack_args) free(args);
    return res;
}

PyObject *PyErr_Format(PyObject *exctype, const char *format, ...) {
    if (!dispatch[57]) return NULL;
    va_list ap;
    va_start(ap, format);
    PyObject *res = PyErr_FormatV(exctype, format, ap);
    va_end(ap);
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
void *PyObject_Realloc(void *ptr, size_t new_size) {
    if (new_size == 0) new_size = 1;
    return realloc(ptr, new_size);
}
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
            case 'b': case 'B': case 'h': case 'i': case 'c': {
                int v = va_arg(ap, int);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'H': case 'I': {
                unsigned int v = va_arg(ap, unsigned int);
                args[count].tag = BA_UINT; args[count].bits = (uint64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'l': {
                long v = va_arg(ap, long);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'k': {
                unsigned long v = va_arg(ap, unsigned long);
                args[count].tag = BA_UINT; args[count].bits = (uint64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'L': {
                long long v = va_arg(ap, long long);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'K': {
                unsigned long long v = va_arg(ap, unsigned long long);
                args[count].tag = BA_UINT; args[count].bits = (uint64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'n': {
                Py_ssize_t v = va_arg(ap, Py_ssize_t);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)v; args[count].ptr = NULL; args[count].d = 0; count++; break;
            }
            case 'N': {
                void *v = va_arg(ap, void *);
                args[count].tag = BA_OBJ; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++; break;
            }
            case 'p': {
                int v = va_arg(ap, int);
                args[count].tag = BA_INT; args[count].bits = (uint64_t)(v != 0); args[count].ptr = NULL; args[count].d = 0; count++; break;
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
                args[count].tag = BA_STR; args[count].bits = 0; args[count].ptr = v; args[count].d = 0; count++;
                if (p[1] == '#' && count < max_args) {
                    Py_ssize_t len = va_arg(ap, Py_ssize_t);
                    args[count].tag = BA_INT; args[count].bits = (uint64_t)(int64_t)len; args[count].ptr = NULL; args[count].d = 0; count++;
                    p++;
                }
                break;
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
    if (!o) return 0;
    PyTypeObject *tp = Py_TYPE(o);
    if (tp) {
        void *seq = *(void **)((char *)tp + 104);
        if (seq) {
            void *sq_item = *(void **)((char *)seq + 24);
            return sq_item != NULL;
        }
        void *map = *(void **)((char *)tp + 112);
        if (map == &_fython_seq_as_mapping) return 1;
        if (map != NULL) return 0;
        if (*(void **)((char *)tp + 96) != NULL) return 0;
    }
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
static int _fython_slice_index(PyObject *v, Py_ssize_t *out) {
    PyObject *idx = PyNumber_Index(v);
    if (!idx) return -1;
    Py_ssize_t val = PyLong_AsSsize_t(idx);
    _Py_DecRef(idx);
    if (val == -1 && PyErr_Occurred()) return -1;
    *out = val;
    return 0;
}
int PySlice_Unpack(PyObject *slice, Py_ssize_t *start, Py_ssize_t *stop, Py_ssize_t *step) {
    if (!slice || !start || !stop || !step) {
        PyErr_SetString(PyExc_TypeError, "PySlice_Unpack called with NULL");
        return -1;
    }
    const Py_ssize_t ssize_max = (Py_ssize_t)(((size_t)-1) >> 1);
    const Py_ssize_t ssize_min = -ssize_max - 1;
    PyObject *step_obj = PyObject_GetAttrString(slice, "step");
    if (!step_obj) return -1;
    Py_ssize_t step_val = 1;
    if (step_obj != (PyObject *)&_Py_NoneStruct) {
        if (_fython_slice_index(step_obj, &step_val) < 0) {
            _Py_DecRef(step_obj);
            return -1;
        }
        if (step_val == 0) {
            _Py_DecRef(step_obj);
            PyErr_SetString(PyExc_ValueError, "slice step cannot be zero");
            return -1;
        }
    }
    _Py_DecRef(step_obj);
    PyObject *start_obj = PyObject_GetAttrString(slice, "start");
    if (!start_obj) return -1;
    Py_ssize_t start_val;
    if (start_obj == (PyObject *)&_Py_NoneStruct) {
        start_val = step_val < 0 ? ssize_max : 0;
    } else if (_fython_slice_index(start_obj, &start_val) < 0) {
        _Py_DecRef(start_obj);
        return -1;
    }
    _Py_DecRef(start_obj);
    PyObject *stop_obj = PyObject_GetAttrString(slice, "stop");
    if (!stop_obj) return -1;
    Py_ssize_t stop_val;
    if (stop_obj == (PyObject *)&_Py_NoneStruct) {
        stop_val = step_val < 0 ? ssize_min : ssize_max;
    } else if (_fython_slice_index(stop_obj, &stop_val) < 0) {
        _Py_DecRef(stop_obj);
        return -1;
    }
    _Py_DecRef(stop_obj);
    *start = start_val;
    *stop = stop_val;
    *step = step_val;
    return 0;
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

static int fython_var_layout(PyTypeObject *tp, Py_ssize_t *base, Py_ssize_t *itemsize) {
    if (!tp) {
        PyErr_SetString(PyExc_SystemError, "variable object requires a type");
        return -1;
    }
    *base = *(Py_ssize_t *)((char *)tp + 32);
    *itemsize = *(Py_ssize_t *)((char *)tp + 40);
    if (*base < 24) {
        PyErr_SetString(PyExc_SystemError, "variable object type is smaller than PyVarObject");
        return -1;
    }
    return 0;
}

PyVarObject *PyObject_InitVar(PyVarObject *op, PyTypeObject *tp, Py_ssize_t nitems) {
    if (!op) {
        PyErr_SetString(PyExc_SystemError, "PyObject_InitVar called with NULL object");
        return NULL;
    }
    if (nitems < 0) {
        PyErr_SetString(PyExc_ValueError, "negative variable object size");
        return NULL;
    }
    Py_ssize_t base, itemsize;
    if (fython_var_layout(tp, &base, &itemsize) < 0) return NULL;
    (void)base;
    (void)itemsize;
    if (!PyObject_Init((PyObject *)op, tp)) return NULL;
    op->ob_size = nitems;
    return op;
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

PyVarObject *_PyObject_NewVar(PyTypeObject *tp, Py_ssize_t nitems) {
    if (nitems < 0) {
        PyErr_SetString(PyExc_ValueError, "negative variable object size");
        return NULL;
    }
    Py_ssize_t base, itemsize;
    if (fython_var_layout(tp, &base, &itemsize) < 0) return NULL;
    if (itemsize <= 0) itemsize = 8;
    if (nitems > (INTPTR_MAX - base) / itemsize) {
        PyErr_SetString(PyExc_OverflowError, "variable object size overflow");
        return NULL;
    }
    PyObject *obj = PyType_GenericAlloc(tp, nitems);
    if (!obj) return NULL;
    PyVarObject *var = (PyVarObject *)obj;
    var->ob_size = nitems;
    return var;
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
static struct { char dummy[1024]; } _fython_interp_stub;

static void *fython_main_interpreter(void) {
    return &_fython_interp_stub;
}

// Return the shared interpreter sentinel without re-entering dispatch[93].
void *fython_abi3_main_interpreter(void) {
    return fython_main_interpreter();
}

static void *_fython_ensure_tstate(void) {
    // offsetof(PyThreadState, current_exception) == 0x88, exc_info == 0x90 on CPython 3.15 (darwin/arm64).
    // PyThreadState.interp is at offset 16 on CPython 3.15 (darwin/arm64).
    if (*(void **)(_fython_dummy_tstate.dummy + 0x90) == NULL) {
        *(void **)(_fython_dummy_tstate.dummy + 0x90) = &_fython_dummy_exc_state;
    }
    *(void **)(_fython_dummy_tstate.dummy + 16) = fython_main_interpreter();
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
PyObject *PyUnicode_DecodeLocale(const char *str, const char *errors) {
    if (!str) return NULL;
    return PyUnicode_DecodeUTF8(str, (Py_ssize_t)strlen(str), errors ? errors : "strict");
}
PyObject *PyUnicode_EncodeLocale(PyObject *unicode, const char *errors) {
    if (!unicode) return NULL;
    return PyUnicode_AsEncodedString(unicode, "utf-8", errors ? errors : "strict");
}

#ifndef Py_DTSF_SIGN
#define Py_DTSF_SIGN      0x01
#define Py_DTSF_ADD_DOT_0 0x02
#define Py_DTSF_ALT       0x04
#define Py_DTSF_NO_NEG_0  0x08
#endif
#ifndef Py_DTST_FINITE
#define Py_DTST_FINITE    0
#define Py_DTST_INFINITE  1
#define Py_DTST_NAN       2
#endif

static int _fython_is_zero_digits(const char *s) {
    if (*s == '+' || *s == '-') s++;
    int saw_digit = 0;
    while (*s) {
        if (*s == 'e' || *s == 'E') break;
        if (*s >= '1' && *s <= '9') return 0;
        if (*s == '0') saw_digit = 1;
        s++;
    }
    return saw_digit;
}

char *PyOS_double_to_string(double val, char format_code, int precision, int flags, int *type) {
    int upper = (format_code == 'E' || format_code == 'F' || format_code == 'G');
    if (isnan(val)) {
        if (type) *type = Py_DTST_NAN;
        const char *lit = upper ? "NAN" : "nan";
        size_t n = strlen(lit) + 1;
        char *buf = (char *)PyMem_Malloc(n);
        if (!buf) return NULL;
        memcpy(buf, lit, n);
        return buf;
    }
    if (isinf(val)) {
        if (type) *type = Py_DTST_INFINITE;
        const char *sign = signbit(val) ? "-" : ((flags & Py_DTSF_SIGN) ? "+" : "");
        const char *lit = upper ? "INF" : "inf";
        size_t slen = strlen(sign);
        size_t llen = strlen(lit);
        char *buf = (char *)PyMem_Malloc(slen + llen + 1);
        if (!buf) return NULL;
        memcpy(buf, sign, slen);
        memcpy(buf + slen, lit, llen + 1);
        return buf;
    }
    if (type) *type = Py_DTST_FINITE;

    if ((flags & Py_DTSF_NO_NEG_0) && val == 0.0 && signbit(val)) {
        val = 0.0;
    }

    char spec = format_code;
    char fmt[32];
    size_t pos = 0;
    fmt[pos++] = '%';
    if (flags & Py_DTSF_SIGN) fmt[pos++] = '+';
    if (flags & Py_DTSF_ALT) fmt[pos++] = '#';
    if (spec == 'r') {
        spec = 'g';
        int prec = (precision >= 0) ? precision : 17;
        int w = snprintf(fmt + pos, sizeof(fmt) - pos, ".%d%c", prec, spec);
        if (w < 0) return NULL;
        pos += (size_t)w;
    } else if (spec == 'e' || spec == 'E' || spec == 'f' || spec == 'F' || spec == 'g' || spec == 'G') {
        if (precision >= 0) {
            int w = snprintf(fmt + pos, sizeof(fmt) - pos, ".%d%c", precision, spec);
            if (w < 0) return NULL;
            pos += (size_t)w;
        } else {
            fmt[pos++] = spec;
            fmt[pos] = '\0';
        }
    } else {
        PyErr_SetString(PyExc_ValueError, "invalid format code");
        return NULL;
    }

    int needed = snprintf(NULL, 0, fmt, val);
    if (needed < 0) return NULL;
    char *buf = (char *)PyMem_Malloc((size_t)needed + 3);
    if (!buf) return NULL;
    int written = snprintf(buf, (size_t)needed + 1, fmt, val);
    if (written < 0) {
        PyMem_Free(buf);
        return NULL;
    }

    if ((flags & Py_DTSF_NO_NEG_0) && buf[0] == '-' && _fython_is_zero_digits(buf)) {
        if (flags & Py_DTSF_SIGN) {
            buf[0] = '+';
        } else {
            memmove(buf, buf + 1, (size_t)written);
            written--;
        }
    }

    if ((flags & Py_DTSF_ADD_DOT_0) &&
        strchr(buf, '.') == NULL &&
        strchr(buf, 'e') == NULL &&
        strchr(buf, 'E') == NULL) {
        buf[written++] = '.';
        buf[written++] = '0';
        buf[written] = '\0';
    }
    return buf;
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

PyObject *PyErr_SetFromErrnoWithFilename(PyObject *exc, const char *filename) {
    int err = errno;
    PyObject *target = exc ? exc : PyExc_OSError;
    const char *msg = strerror(err);
    if (!filename) {
        PyErr_SetString(target, msg ? msg : "error");
        return NULL;
    }
    return PyErr_Format(target, "[Errno %d] %s: '%s'", err, msg ? msg : "error", filename);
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
static pthread_mutex_t _fython_tstate_mu = PTHREAD_MUTEX_INITIALIZER;
static PyObject *_fython_tstate_dict = NULL;
static PyObject *_fython_interp_dict = NULL;

void *PyGILState_GetThisThreadState(void) {
    return _fython_ensure_tstate();
}
void *PyThreadState_GetInterpreter(void *tstate) {
    (void)tstate;
    return fython_main_interpreter();
}
void *PyInterpreterState_Main(void) {
    return fython_main_interpreter();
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
struct { char dummy[512]; } PyGetSetDescr_Type;
struct { char dummy[512]; } PyMemberDescr_Type;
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
    int has_name;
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
    char *copy = name ? strdup(name) : NULL;
    int has_name = (name != NULL && copy != NULL);
    if (m) {
        if (m->name) free((void *)m->name);
        m->name = copy;
        m->has_name = has_name;
        m->dtor = dtor;
        m->ctx = NULL;
        return;
    }
    if (g_capsule_meta_len == g_capsule_meta_cap) {
        size_t ncap = g_capsule_meta_cap ? g_capsule_meta_cap * 2 : 64;
        FythonCapsuleMeta *nb = (FythonCapsuleMeta *)realloc(g_capsule_meta, ncap * sizeof(*nb));
        if (!nb) { free(copy); return; }
        g_capsule_meta = nb;
        g_capsule_meta_cap = ncap;
    }
    g_capsule_meta[g_capsule_meta_len].cap = cap;
    g_capsule_meta[g_capsule_meta_len].name = copy;
    g_capsule_meta[g_capsule_meta_len].has_name = has_name;
    g_capsule_meta[g_capsule_meta_len].ctx = NULL;
    g_capsule_meta[g_capsule_meta_len].dtor = dtor;
    g_capsule_meta_len++;
}

static int fython_capsule_is_capsule(PyObject *capsule) {
    if (!capsule) return 0;
    PyObject *p = PyObject_GetAttrString(capsule, "__capsule_ptr__");
    if (!p) { PyErr_Clear(); return 0; }
    Py_DecRef(p);
    return 1;
}

static int fython_capsule_attr_has_name(PyObject *capsule) {
    PyObject *has_obj = PyObject_GetAttrString(capsule, "__capsule_has_name__");
    if (!has_obj) { PyErr_Clear(); return -1; }
    int has = PyObject_IsTrue(has_obj);
    Py_DecRef(has_obj);
    if (has < 0) { PyErr_Clear(); return -1; }
    return has;
}

const char *PyCapsule_GetName(PyObject *capsule) {
    if (!capsule) return NULL;
    FythonCapsuleMeta *m = fython_capsule_find(capsule);
    if (m) return m->has_name ? m->name : NULL;
    PyObject *t = NULL, *v = NULL, *tb = NULL;
    PyErr_Fetch(&t, &v, &tb);
    int has = fython_capsule_attr_has_name(capsule);
    if (has <= 0) {
        PyErr_Clear();
        PyErr_Restore(t, v, tb);
        return NULL;
    }
    PyObject *name_obj = PyObject_GetAttrString(capsule, "__capsule_name__");
    if (!name_obj) {
        PyErr_Clear();
        PyErr_Restore(t, v, tb);
        return NULL;
    }
    const char *s = PyUnicode_AsUTF8(name_obj);
    if (s) fython_capsule_record(capsule, s, NULL);
    Py_DecRef(name_obj);
    PyErr_Clear();
    PyErr_Restore(t, v, tb);
    FythonCapsuleMeta *m2 = fython_capsule_find(capsule);
    return (m2 && m2->has_name) ? m2->name : NULL;
}
void *PyCapsule_GetContext(PyObject *capsule) {
    FythonCapsuleMeta *m = fython_capsule_find(capsule);
    if (m) return m->ctx;
    if (!capsule) return NULL;
    PyObject *t = NULL, *v = NULL, *tb = NULL;
    PyErr_Fetch(&t, &v, &tb);
    PyObject *ctx_obj = PyObject_GetAttrString(capsule, "__capsule_ctx__");
    void *ctx = NULL;
    if (ctx_obj) {
        ctx = PyLong_AsVoidPtr(ctx_obj);
        Py_DecRef(ctx_obj);
    }
    PyErr_Clear();
    PyErr_Restore(t, v, tb);
    return ctx;
}
int PyCapsule_IsValid(PyObject *capsule, const char *name) {
    if (!capsule || !dispatch[51]) return 0;
    PyObject *t = NULL, *v = NULL, *tb = NULL;
    PyErr_Fetch(&t, &v, &tb);
    void *ptr = PyCapsule_GetPointer(capsule, name);
    int ok = (ptr != NULL) || !PyErr_Occurred();
    PyErr_Clear();
    PyErr_Restore(t, v, tb);
    return ok;
}
int PyCapsule_SetDestructor(PyObject *capsule, void (*dtor)(PyObject *)) {
    FythonCapsuleMeta *m = fython_capsule_find(capsule);
    if (!m && !fython_capsule_is_capsule(capsule)) return -1;
    if (m) m->dtor = dtor;
    PyObject *d = PyLong_FromVoidPtr((void *)dtor);
    if (d) {
        PyObject_SetAttrString(capsule, "__capsule_dtor__", d);
        Py_DecRef(d);
    }
    return 0;
}
int PyCapsule_SetName(PyObject *capsule, const char *name) {
    FythonCapsuleMeta *m = fython_capsule_find(capsule);
    if (!m && !fython_capsule_is_capsule(capsule)) return -1;
    if (m) {
        if (m->name) free((void *)m->name);
        m->name = name ? strdup(name) : NULL;
        m->has_name = (name != NULL && m->name != NULL);
    }
    PyObject *name_obj = PyUnicode_FromString(name ? name : "");
    if (name_obj) {
        PyObject_SetAttrString(capsule, "__capsule_name__", name_obj);
        Py_DecRef(name_obj);
    }
    PyObject *has_obj = PyBool_FromLong(name != NULL ? 1 : 0);
    if (has_obj) {
        PyObject_SetAttrString(capsule, "__capsule_has_name__", has_obj);
        Py_DecRef(has_obj);
    }
    return 0;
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

PyObject *PyNumber_Add(PyObject *o1, PyObject *o2) {
    if (!dispatch[270]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[270])(o1, o2);
}
PyObject *PyNumber_Subtract(PyObject *o1, PyObject *o2) { return fython_call_op("sub", o1, o2); }
PyObject *PyNumber_Or(PyObject *o1, PyObject *o2) { return fython_call_op("or_", o1, o2); }
PyObject *PyNumber_Xor(PyObject *o1, PyObject *o2) { return fython_call_op("xor", o1, o2); }
PyObject *PyNumber_Lshift(PyObject *o1, PyObject *o2) { return fython_call_op("lshift", o1, o2); }
PyObject *PyNumber_Rshift(PyObject *o1, PyObject *o2) { return fython_call_op("rshift", o1, o2); }
PyObject *PyNumber_InPlaceMultiply(PyObject *o1, PyObject *o2) {
    if (!dispatch[271]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[271])(o1, o2);
}
PyObject *PyNumber_InPlaceSubtract(PyObject *o1, PyObject *o2) { return fython_call_op("isub", o1, o2); }
PyObject *PyNumber_InPlaceLshift(PyObject *o1, PyObject *o2) { return fython_call_op("ilshift", o1, o2); }
PyObject *PyNumber_InPlaceRshift(PyObject *o1, PyObject *o2) { return fython_call_op("irshift", o1, o2); }
PyObject *PyNumber_InPlaceTrueDivide(PyObject *o1, PyObject *o2) { return fython_call_op("itruediv", o1, o2); }
PyObject *PyNumber_MatrixMultiply(PyObject *o1, PyObject *o2) { return fython_call_op("matmul", o1, o2); }
PyObject *PyNumber_InPlaceFloorDivide(PyObject *o1, PyObject *o2) { return fython_call_op("ifloordiv", o1, o2); }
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

static void fython_utf8_encode(uint32_t cp, char *dst, size_t *pos) {
    size_t p = *pos;
    if (cp <= 0x7Fu) {
        dst[p++] = (char)cp;
    } else if (cp <= 0x7FFu) {
        dst[p++] = (char)(0xC0u | (cp >> 6));
        dst[p++] = (char)(0x80u | (cp & 0x3Fu));
    } else if (cp <= 0xFFFFu) {
        dst[p++] = (char)(0xE0u | (cp >> 12));
        dst[p++] = (char)(0x80u | ((cp >> 6) & 0x3Fu));
        dst[p++] = (char)(0x80u | (cp & 0x3Fu));
    } else {
        dst[p++] = (char)(0xF0u | (cp >> 18));
        dst[p++] = (char)(0x80u | ((cp >> 12) & 0x3Fu));
        dst[p++] = (char)(0x80u | ((cp >> 6) & 0x3Fu));
        dst[p++] = (char)(0x80u | (cp & 0x3Fu));
    }
    *pos = p;
}

static void fython_set_utf32_decode_error(const char *encoding, const char *s, Py_ssize_t size,
                                          Py_ssize_t start, Py_ssize_t end, const char *reason) {
    PyObject *err = PyUnicodeDecodeError_Create(encoding, s, size, start, end, reason);
    if (err) {
        PyErr_SetObject(PyExc_UnicodeDecodeError, err);
        Py_DecRef(err);
    } else {
        PyErr_SetString(PyExc_UnicodeDecodeError, reason);
    }
}

PyObject *PyUnicode_DecodeUTF32Stateful(const char *s, Py_ssize_t size, const char *errors,
                                        int *byteorder, Py_ssize_t *consumed) {
    if (size < 0) {
        PyErr_SetString(PyExc_ValueError, "negative size passed to PyUnicode_DecodeUTF32");
        return NULL;
    }
    if (!s) {
        PyErr_SetString(PyExc_SystemError, "NULL buffer passed to PyUnicode_DecodeUTF32");
        return NULL;
    }
    int mode = 0; /* 0 = strict, 1 = ignore, 2 = replace */
    if (errors && strcmp(errors, "strict") != 0) {
        if (strcmp(errors, "ignore") == 0) {
            mode = 1;
        } else if (strcmp(errors, "replace") == 0) {
            mode = 2;
        } else {
            PyErr_SetString(PyExc_LookupError, "unknown error handler name");
            return NULL;
        }
    }
    int bo = byteorder ? *byteorder : 0;
    const char *enc = "utf-32";
    Py_ssize_t start_off = 0;
    if (bo == 0) {
        if (size >= 4) {
            const unsigned char *u = (const unsigned char *)s;
            if (u[0] == 0xFF && u[1] == 0xFE && u[2] == 0x00 && u[3] == 0x00) {
                bo = -1;
                start_off = 4;
                if (byteorder) *byteorder = -1;
            } else if (u[0] == 0x00 && u[1] == 0x00 && u[2] == 0xFE && u[3] == 0xFF) {
                bo = 1;
                start_off = 4;
                if (byteorder) *byteorder = 1;
            }
        }
        if (bo == 0) {
#if defined(__BYTE_ORDER__) && (__BYTE_ORDER__ == __ORDER_BIG_ENDIAN__)
            bo = 1;
#else
            bo = -1;
#endif
        }
    } else if (bo < 0) {
        enc = "utf-32-le";
    } else {
        enc = "utf-32-be";
    }
    if (size == 0 || start_off == size) {
        if (consumed) *consumed = size;
        return PyUnicode_FromStringAndSize("", 0);
    }
    Py_ssize_t nbytes = size - start_off;
    Py_ssize_t nunits = nbytes / 4;
    Py_ssize_t rem = nbytes % 4;
    if (consumed) {
        *consumed = start_off + nunits * 4;
    }
    size_t un = (size_t)nunits;
    if (un > (SIZE_MAX - 4) / 4) {
        PyErr_SetString(PyExc_MemoryError, "UTF-32 buffer too large");
        return NULL;
    }
    size_t cap = un * 4 + 3;
    if (cap == 0) cap = 1;
    char *out = (char *)malloc(cap);
    if (!out) {
        PyErr_SetString(PyExc_MemoryError, "out of memory decoding UTF-32");
        return NULL;
    }
    size_t pos = 0;
    const unsigned char *u = (const unsigned char *)s;
    for (Py_ssize_t i = 0; i < nunits; i++) {
        Py_ssize_t off = start_off + i * 4;
        uint32_t cp;
        if (bo < 0) {
            cp = ((uint32_t)u[off]) |
                 ((uint32_t)u[off + 1] << 8) |
                 ((uint32_t)u[off + 2] << 16) |
                 ((uint32_t)u[off + 3] << 24);
        } else {
            cp = ((uint32_t)u[off] << 24) |
                 ((uint32_t)u[off + 1] << 16) |
                 ((uint32_t)u[off + 2] << 8) |
                 ((uint32_t)u[off + 3]);
        }
        if (cp > 0x10FFFFu) {
            if (mode == 0) {
                free(out);
                fython_set_utf32_decode_error(enc, s, size, off, off + 4, "code point not in range(0x110000)");
                return NULL;
            }
            if (mode == 2) fython_utf8_encode(0xFFFDu, out, &pos);
            continue;
        }
        if (cp >= 0xD800u && cp <= 0xDFFFu) {
            if (mode == 0) {
                free(out);
                fython_set_utf32_decode_error(enc, s, size, off, off + 4, "code point in surrogate code point range(0xd800, 0xe000)");
                return NULL;
            }
            if (mode == 2) fython_utf8_encode(0xFFFDu, out, &pos);
            continue;
        }
        fython_utf8_encode(cp, out, &pos);
    }
    if (!consumed && rem != 0) {
        Py_ssize_t off = start_off + nunits * 4;
        if (mode == 0) {
            free(out);
            fython_set_utf32_decode_error(enc, s, size, off, size, "truncated data");
            return NULL;
        }
        if (mode == 2) fython_utf8_encode(0xFFFDu, out, &pos);
    }
    PyObject *res = PyUnicode_FromStringAndSize(out, (Py_ssize_t)pos);
    free(out);
    return res;
}

PyObject *PyUnicode_DecodeUTF32(const char *s, Py_ssize_t size, const char *errors, int *byteorder) {
    return PyUnicode_DecodeUTF32Stateful(s, size, errors, byteorder, NULL);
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


/* CPython 3.15 C-API entry points. */
PyObject *PyDictProxy_New(PyObject *dict) {
    if (!dispatch[266]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[266])(dict);
}

int PyDict_Merge(PyObject *dict, PyObject *other, int override) {
    if (!dispatch[267]) return -1;
    return ((int (*)(PyObject *, PyObject *, int))dispatch[267])(dict, other, override);
}

long PyLong_AsLongAndOverflow(PyObject *obj, int *overflow) {
    if (!dispatch[268]) {
        PyErr_SetString(PyExc_SystemError, "PyLong_AsLongAndOverflow is not bound");
        return -1;
    }
    return ((long (*)(PyObject *, int *))dispatch[268])(obj, overflow);
}

long long PyLong_AsLongLongAndOverflow(PyObject *obj, int *overflow) {
    if (!dispatch[269]) {
        PyErr_SetString(PyExc_SystemError, "PyLong_AsLongLongAndOverflow is not bound");
        return -1;
    }
    return ((long long (*)(PyObject *, int *))dispatch[269])(obj, overflow);
}

int PyDict_ContainsString(PyObject *dict, const char *key) {
    if (!key) {
        PyErr_SetString(PyExc_TypeError, "key must not be NULL");
        return -1;
    }
    PyObject *k = PyUnicode_FromString(key);
    if (!k) return -1;
    int result = PyDict_Contains(dict, k);
    Py_DecRef(k);
    return result;
}

int PyDict_DelItemString(PyObject *dict, const char *key) {
    if (!key) {
        PyErr_SetString(PyExc_TypeError, "key must not be NULL");
        return -1;
    }
    PyObject *k = PyUnicode_FromString(key);
    if (!k) return -1;
    int result = PyDict_DelItem(dict, k);
    Py_DecRef(k);
    return result;
}

PyObject *PyDict_Values(PyObject *dict) {
    if (!dict) {
        PyErr_SetString(PyExc_TypeError, "expected dict");
        return NULL;
    }
    int is_dict = PyObject_IsInstance(dict, (PyObject *)&PyDict_Type);
    if (is_dict != 1) {
        if (!PyErr_Occurred()) PyErr_SetString(PyExc_TypeError, "expected dict");
        return NULL;
    }
    return PyMapping_Values(dict);
}

void PyErr_Print(void) {
    PyErr_PrintEx(1);
}

PyObject *PyLong_FromDouble(double value) {
    if (isnan(value)) {
        PyErr_SetString(PyExc_ValueError, "cannot convert float NaN to integer");
        return NULL;
    }
    if (isinf(value)) {
        PyErr_SetString(PyExc_OverflowError, "cannot convert float infinity to integer");
        return NULL;
    }
    PyObject *floating = PyFloat_FromDouble(value);
    if (!floating) return NULL;
    PyObject *result = PyNumber_Long(floating);
    Py_DecRef(floating);
    return result;
}

int PyLong_IsZero(PyObject *obj) {
    int overflow = 0;
    long long value = PyLong_AsLongLongAndOverflow(obj, &overflow);
    if (PyErr_Occurred()) return -1;
    if (overflow) return 0;
    return value == 0;
}

long PyOS_strtol(const char *text, char **end, int base) {
    return strtol(text, end, base);
}

unsigned long PyOS_strtoul(const char *text, char **end, int base) {
    return strtoul(text, end, base);
}

PyObject *PyObject_Bytes(PyObject *obj) {
    return PyBytes_FromObject(obj);
}

int PyObject_HasAttrString(PyObject *obj, const char *name) {
    if (!name) {
        PyErr_SetString(PyExc_TypeError, "attribute name must not be NULL");
        return -1;
    }
    PyObject *attribute = PyUnicode_FromString(name);
    if (!attribute) return -1;
    int result = PyObject_HasAttr(obj, attribute);
    Py_DecRef(attribute);
    return result;
}

int PyObject_Print(PyObject *obj, FILE *fp, int flags) {
    if (!fp) {
        PyErr_SetString(PyExc_SystemError, "output file must not be NULL");
        return -1;
    }
    PyObject *text = flags == 1 ? PyObject_Str(obj) : PyObject_Repr(obj);
    if (!text) return -1;
    Py_ssize_t size = 0;
    const char *data = PyUnicode_AsUTF8AndSize(text, &size);
    if (!data) {
        Py_DecRef(text);
        return -1;
    }
    size_t written = fwrite(data, 1, (size_t)size, fp);
    Py_DecRef(text);
    if (written != (size_t)size || ferror(fp)) return -1;
    return 0;
}

int PyTraceMalloc_Track(unsigned int domain, uintptr_t ptr, size_t size) {
    (void)domain;
    (void)ptr;
    (void)size;
    return -2;
}

int PyTraceMalloc_Untrack(unsigned int domain, uintptr_t ptr) {
    (void)domain;
    (void)ptr;
    return -2;
}

int PyUnicode_CompareWithASCIIString(PyObject *left, const char *ascii) {
    if (!ascii) {
        PyErr_SetString(PyExc_TypeError, "ASCII string must not be NULL");
        return -1;
    }
    PyObject *right = PyUnicode_FromString(ascii);
    if (!right) return -1;
    int result = PyUnicode_Compare(left, right);
    Py_DecRef(right);
    if (PyErr_Occurred()) return -1;
    return result;
}

void _PyErr_BadInternalCall(const char *filename, int lineno) {
    PyErr_Format(PyExc_SystemError, "%s:%d: bad argument to internal function",
                 filename ? filename : "(unknown)", lineno);
}

int PyCapsule_SetContext(PyObject *capsule, void *context) {
    if (!capsule) {
        PyErr_SetString(PyExc_TypeError, "capsule must not be NULL");
        return -1;
    }
    FythonCapsuleMeta *meta = fython_capsule_find(capsule);
    if (!meta && !fython_capsule_is_capsule(capsule)) {
        PyErr_SetString(PyExc_TypeError, "invalid capsule");
        return -1;
    }
    if (meta) meta->ctx = context;
    PyObject *ctx_obj = PyLong_FromVoidPtr(context);
    if (ctx_obj) {
        PyObject_SetAttrString(capsule, "__capsule_ctx__", ctx_obj);
        Py_DecRef(ctx_obj);
    }
    return 0;
}

PyObject *PySeqIter_New(PyObject *sequence) {
    if (!dispatch[110]) return NULL;
    return ((PyObject *(*)(PyObject *))dispatch[110])(sequence);
}

PyObject *PySequence_Concat(PyObject *left, PyObject *right) {
    return PyNumber_Add(left, right);
}

PyObject *PySequence_Fast(PyObject *obj, const char *message) {
    if (!obj) {
        PyErr_SetString(PyExc_TypeError, message ? message : "expected sequence");
        return NULL;
    }
    int is_list = PyObject_IsInstance(obj, (PyObject *)&PyList_Type);
    if (is_list < 0) return NULL;
    int is_tuple = 0;
    if (!is_list) {
        is_tuple = PyObject_IsInstance(obj, (PyObject *)&PyTuple_Type);
        if (is_tuple < 0) return NULL;
    }
    if (is_list || is_tuple) {
        Py_IncRef(obj);
        return obj;
    }
    PyObject *iterator = PyObject_GetIter(obj);
    if (!iterator) {
        if (message && PyErr_ExceptionMatches(PyExc_TypeError)) {
            PyErr_Clear();
            PyErr_SetString(PyExc_TypeError, message);
        }
        return NULL;
    }
    PyObject **items = NULL;
    size_t count = 0;
    size_t capacity = 0;
    for (;;) {
        PyObject *item = NULL;
        int next = PyIter_NextItem(iterator, &item);
        if (next < 0) {
            for (size_t i = 0; i < count; i++) Py_DecRef(items[i]);
            PyMem_Free(items);
            Py_DecRef(iterator);
            return NULL;
        }
        if (next == 0) break;
        if (count == capacity) {
            size_t newCapacity = capacity ? capacity * 2 : 8;
            if (newCapacity < capacity || newCapacity > SIZE_MAX / sizeof(*items)) {
                Py_DecRef(item);
                for (size_t i = 0; i < count; i++) Py_DecRef(items[i]);
                PyMem_Free(items);
                Py_DecRef(iterator);
                PyErr_SetString(PyExc_MemoryError, "out of memory");
                return NULL;
            }
            PyObject **newItems = (PyObject **)PyMem_Realloc(items, newCapacity * sizeof(*items));
            if (!newItems) {
                Py_DecRef(item);
                for (size_t i = 0; i < count; i++) Py_DecRef(items[i]);
                PyMem_Free(items);
                Py_DecRef(iterator);
                PyErr_SetString(PyExc_MemoryError, "out of memory");
                return NULL;
            }
            items = newItems;
            capacity = newCapacity;
        }
        items[count++] = item;
    }
    Py_DecRef(iterator);
    if (count > (SIZE_MAX >> 1)) {
        for (size_t i = 0; i < count; i++) Py_DecRef(items[i]);
        PyMem_Free(items);
        PyErr_SetString(PyExc_OverflowError, "sequence is too large");
        return NULL;
    }
    PyObject *result = PyList_New((Py_ssize_t)count);
    if (!result) {
        for (size_t i = 0; i < count; i++) Py_DecRef(items[i]);
        PyMem_Free(items);
        return NULL;
    }
    for (size_t i = 0; i < count; i++) {
        if (PyList_SetItem(result, (Py_ssize_t)i, items[i]) != 0) {
            for (size_t j = i; j < count; j++) Py_DecRef(items[j]);
            PyMem_Free(items);
            Py_DecRef(result);
            return NULL;
        }
    }
    PyMem_Free(items);
    return result;
}

PyObject *PySequence_GetItem(PyObject *sequence, Py_ssize_t index) {
    PyObject *key = PyLong_FromSsize_t(index);
    if (!key) return NULL;
    PyObject *result = PyObject_GetItem(sequence, key);
    Py_DecRef(key);
    return result;
}

int PySequence_SetItem(PyObject *sequence, Py_ssize_t index, PyObject *value) {
    if (!sequence) {
        PyErr_SetString(PyExc_SystemError, "PySequence_SetItem called with NULL sequence");
        return -1;
    }
    PyObject *key = PyLong_FromSsize_t(index);
    if (!key) return -1;
    int result = (value == NULL) ? PyObject_DelItem(sequence, key) : PyObject_SetItem(sequence, key, value);
    _Py_DecRef(key);
    return result;
}

PyObject *PySequence_InPlaceConcat(PyObject *left, PyObject *right) {
    return PyNumber_InPlaceAdd(left, right);
}

PyObject *PySequence_InPlaceRepeat(PyObject *sequence, Py_ssize_t count) {
    PyObject *n = PyLong_FromSsize_t(count);
    if (!n) return NULL;
    PyObject *result = PyNumber_InPlaceMultiply(sequence, n);
    Py_DecRef(n);
    return result;
}

PyObject *PySequence_Repeat(PyObject *sequence, Py_ssize_t count) {
    PyObject *n = PyLong_FromSsize_t(count);
    if (!n) return NULL;
    PyObject *result = PyNumber_Multiply(sequence, n);
    Py_DecRef(n);
    return result;
}

PyObject *PyType_GenericNew(PyTypeObject *type, PyObject *args, PyObject *kwds) {
    (void)args;
    (void)kwds;
    return PyType_GenericAlloc(type, 0);
}

PyObject *PyUnicode_AsLatin1String(PyObject *unicode) {
    Py_ssize_t length = PyUnicode_GetLength(unicode);
    if (length < 0) return NULL;
    if ((uint64_t)length > (uint64_t)(SIZE_MAX / sizeof(uint32_t)) - 1) {
        PyErr_SetString(PyExc_OverflowError, "string is too large");
        return NULL;
    }
    uint32_t *wide = (uint32_t *)PyMem_Malloc((size_t)(length + 1) * sizeof(*wide));
    if (!wide) {
        PyErr_SetString(PyExc_MemoryError, "out of memory");
        return NULL;
    }
    if (!PyUnicode_AsUCS4(unicode, wide, length + 1, 1)) {
        PyMem_Free(wide);
        return NULL;
    }
    char *bytes = (char *)PyMem_Malloc(length ? (size_t)length : 1);
    if (!bytes) {
        PyMem_Free(wide);
        PyErr_SetString(PyExc_MemoryError, "out of memory");
        return NULL;
    }
    for (Py_ssize_t i = 0; i < length; i++) {
        if (wide[i] > 0xff) {
            PyMem_Free(bytes);
            PyMem_Free(wide);
            PyErr_SetString(PyExc_UnicodeEncodeError, "latin-1 codec can't encode character");
            return NULL;
        }
        bytes[i] = (char)(unsigned char)wide[i];
    }
    PyObject *result = PyBytes_FromStringAndSize(bytes, length);
    PyMem_Free(bytes);
    PyMem_Free(wide);
    return result;
}

uint32_t *PyUnicode_AsUCS4Copy(PyObject *unicode) {
    Py_ssize_t length = PyUnicode_GetLength(unicode);
    if (length < 0) return NULL;
    if ((uint64_t)length > (uint64_t)(SIZE_MAX / sizeof(uint32_t)) - 1) {
        PyErr_SetString(PyExc_OverflowError, "string is too large");
        return NULL;
    }
    uint32_t *result = (uint32_t *)PyMem_Malloc((size_t)(length + 1) * sizeof(*result));
    if (!result) {
        PyErr_SetString(PyExc_MemoryError, "out of memory");
        return NULL;
    }
    if (!PyUnicode_AsUCS4(unicode, result, length + 1, 1)) {
        PyMem_Free(result);
        return NULL;
    }
    return result;
}

typedef struct {
    uint32_t first;
    uint32_t last;
    uint8_t mask;
} FythonUnicodeRange;

static const FythonUnicodeRange fython_unicode_ranges[] = {
    {0x30,0x39,112},
    {0x41,0x5A,5},
    {0x61,0x7A,3},
    {0xAA,0xAA,3},
    {0xB2,0xB3,96},
    {0xB5,0xB5,3},
    {0xB9,0xB9,96},
    {0xBA,0xBA,3},
    {0xBC,0xBE,64},
    {0xC0,0xD6,5},
    {0xD8,0xDE,5},
    {0xDF,0xF6,3},
    {0xF8,0xFF,3},
    {0x100,0x100,5},
    {0x101,0x101,3},
    {0x102,0x102,5},
    {0x103,0x103,3},
    {0x104,0x104,5},
    {0x105,0x105,3},
    {0x106,0x106,5},
    {0x107,0x107,3},
    {0x108,0x108,5},
    {0x109,0x109,3},
    {0x10A,0x10A,5},
    {0x10B,0x10B,3},
    {0x10C,0x10C,5},
    {0x10D,0x10D,3},
    {0x10E,0x10E,5},
    {0x10F,0x10F,3},
    {0x110,0x110,5},
    {0x111,0x111,3},
    {0x112,0x112,5},
    {0x113,0x113,3},
    {0x114,0x114,5},
    {0x115,0x115,3},
    {0x116,0x116,5},
    {0x117,0x117,3},
    {0x118,0x118,5},
    {0x119,0x119,3},
    {0x11A,0x11A,5},
    {0x11B,0x11B,3},
    {0x11C,0x11C,5},
    {0x11D,0x11D,3},
    {0x11E,0x11E,5},
    {0x11F,0x11F,3},
    {0x120,0x120,5},
    {0x121,0x121,3},
    {0x122,0x122,5},
    {0x123,0x123,3},
    {0x124,0x124,5},
    {0x125,0x125,3},
    {0x126,0x126,5},
    {0x127,0x127,3},
    {0x128,0x128,5},
    {0x129,0x129,3},
    {0x12A,0x12A,5},
    {0x12B,0x12B,3},
    {0x12C,0x12C,5},
    {0x12D,0x12D,3},
    {0x12E,0x12E,5},
    {0x12F,0x12F,3},
    {0x130,0x130,5},
    {0x131,0x131,3},
    {0x132,0x132,5},
    {0x133,0x133,3},
    {0x134,0x134,5},
    {0x135,0x135,3},
    {0x136,0x136,5},
    {0x137,0x138,3},
    {0x139,0x139,5},
    {0x13A,0x13A,3},
    {0x13B,0x13B,5},
    {0x13C,0x13C,3},
    {0x13D,0x13D,5},
    {0x13E,0x13E,3},
    {0x13F,0x13F,5},
    {0x140,0x140,3},
    {0x141,0x141,5},
    {0x142,0x142,3},
    {0x143,0x143,5},
    {0x144,0x144,3},
    {0x145,0x145,5},
    {0x146,0x146,3},
    {0x147,0x147,5},
    {0x148,0x149,3},
    {0x14A,0x14A,5},
    {0x14B,0x14B,3},
    {0x14C,0x14C,5},
    {0x14D,0x14D,3},
    {0x14E,0x14E,5},
    {0x14F,0x14F,3},
    {0x150,0x150,5},
    {0x151,0x151,3},
    {0x152,0x152,5},
    {0x153,0x153,3},
    {0x154,0x154,5},
    {0x155,0x155,3},
    {0x156,0x156,5},
    {0x157,0x157,3},
    {0x158,0x158,5},
    {0x159,0x159,3},
    {0x15A,0x15A,5},
    {0x15B,0x15B,3},
    {0x15C,0x15C,5},
    {0x15D,0x15D,3},
    {0x15E,0x15E,5},
    {0x15F,0x15F,3},
    {0x160,0x160,5},
    {0x161,0x161,3},
    {0x162,0x162,5},
    {0x163,0x163,3},
    {0x164,0x164,5},
    {0x165,0x165,3},
    {0x166,0x166,5},
    {0x167,0x167,3},
    {0x168,0x168,5},
    {0x169,0x169,3},
    {0x16A,0x16A,5},
    {0x16B,0x16B,3},
    {0x16C,0x16C,5},
    {0x16D,0x16D,3},
    {0x16E,0x16E,5},
    {0x16F,0x16F,3},
    {0x170,0x170,5},
    {0x171,0x171,3},
    {0x172,0x172,5},
    {0x173,0x173,3},
    {0x174,0x174,5},
    {0x175,0x175,3},
    {0x176,0x176,5},
    {0x177,0x177,3},
    {0x178,0x179,5},
    {0x17A,0x17A,3},
    {0x17B,0x17B,5},
    {0x17C,0x17C,3},
    {0x17D,0x17D,5},
    {0x17E,0x180,3},
    {0x181,0x182,5},
    {0x183,0x183,3},
    {0x184,0x184,5},
    {0x185,0x185,3},
    {0x186,0x187,5},
    {0x188,0x188,3},
    {0x189,0x18B,5},
    {0x18C,0x18D,3},
    {0x18E,0x191,5},
    {0x192,0x192,3},
    {0x193,0x194,5},
    {0x195,0x195,3},
    {0x196,0x198,5},
    {0x199,0x19B,3},
    {0x19C,0x19D,5},
    {0x19E,0x19E,3},
    {0x19F,0x1A0,5},
    {0x1A1,0x1A1,3},
    {0x1A2,0x1A2,5},
    {0x1A3,0x1A3,3},
    {0x1A4,0x1A4,5},
    {0x1A5,0x1A5,3},
    {0x1A6,0x1A7,5},
    {0x1A8,0x1A8,3},
    {0x1A9,0x1A9,5},
    {0x1AA,0x1AB,3},
    {0x1AC,0x1AC,5},
    {0x1AD,0x1AD,3},
    {0x1AE,0x1AF,5},
    {0x1B0,0x1B0,3},
    {0x1B1,0x1B3,5},
    {0x1B4,0x1B4,3},
    {0x1B5,0x1B5,5},
    {0x1B6,0x1B6,3},
    {0x1B7,0x1B8,5},
    {0x1B9,0x1BA,3},
    {0x1BB,0x1BB,1},
    {0x1BC,0x1BC,5},
    {0x1BD,0x1BF,3},
    {0x1C0,0x1C3,1},
    {0x1C4,0x1C4,5},
    {0x1C5,0x1C5,9},
    {0x1C6,0x1C6,3},
    {0x1C7,0x1C7,5},
    {0x1C8,0x1C8,9},
    {0x1C9,0x1C9,3},
    {0x1CA,0x1CA,5},
    {0x1CB,0x1CB,9},
    {0x1CC,0x1CC,3},
    {0x1CD,0x1CD,5},
    {0x1CE,0x1CE,3},
    {0x1CF,0x1CF,5},
    {0x1D0,0x1D0,3},
    {0x1D1,0x1D1,5},
    {0x1D2,0x1D2,3},
    {0x1D3,0x1D3,5},
    {0x1D4,0x1D4,3},
    {0x1D5,0x1D5,5},
    {0x1D6,0x1D6,3},
    {0x1D7,0x1D7,5},
    {0x1D8,0x1D8,3},
    {0x1D9,0x1D9,5},
    {0x1DA,0x1DA,3},
    {0x1DB,0x1DB,5},
    {0x1DC,0x1DD,3},
    {0x1DE,0x1DE,5},
    {0x1DF,0x1DF,3},
    {0x1E0,0x1E0,5},
    {0x1E1,0x1E1,3},
    {0x1E2,0x1E2,5},
    {0x1E3,0x1E3,3},
    {0x1E4,0x1E4,5},
    {0x1E5,0x1E5,3},
    {0x1E6,0x1E6,5},
    {0x1E7,0x1E7,3},
    {0x1E8,0x1E8,5},
    {0x1E9,0x1E9,3},
    {0x1EA,0x1EA,5},
    {0x1EB,0x1EB,3},
    {0x1EC,0x1EC,5},
    {0x1ED,0x1ED,3},
    {0x1EE,0x1EE,5},
    {0x1EF,0x1F0,3},
    {0x1F1,0x1F1,5},
    {0x1F2,0x1F2,9},
    {0x1F3,0x1F3,3},
    {0x1F4,0x1F4,5},
    {0x1F5,0x1F5,3},
    {0x1F6,0x1F8,5},
    {0x1F9,0x1F9,3},
    {0x1FA,0x1FA,5},
    {0x1FB,0x1FB,3},
    {0x1FC,0x1FC,5},
    {0x1FD,0x1FD,3},
    {0x1FE,0x1FE,5},
    {0x1FF,0x1FF,3},
    {0x200,0x200,5},
    {0x201,0x201,3},
    {0x202,0x202,5},
    {0x203,0x203,3},
    {0x204,0x204,5},
    {0x205,0x205,3},
    {0x206,0x206,5},
    {0x207,0x207,3},
    {0x208,0x208,5},
    {0x209,0x209,3},
    {0x20A,0x20A,5},
    {0x20B,0x20B,3},
    {0x20C,0x20C,5},
    {0x20D,0x20D,3},
    {0x20E,0x20E,5},
    {0x20F,0x20F,3},
    {0x210,0x210,5},
    {0x211,0x211,3},
    {0x212,0x212,5},
    {0x213,0x213,3},
    {0x214,0x214,5},
    {0x215,0x215,3},
    {0x216,0x216,5},
    {0x217,0x217,3},
    {0x218,0x218,5},
    {0x219,0x219,3},
    {0x21A,0x21A,5},
    {0x21B,0x21B,3},
    {0x21C,0x21C,5},
    {0x21D,0x21D,3},
    {0x21E,0x21E,5},
    {0x21F,0x21F,3},
    {0x220,0x220,5},
    {0x221,0x221,3},
    {0x222,0x222,5},
    {0x223,0x223,3},
    {0x224,0x224,5},
    {0x225,0x225,3},
    {0x226,0x226,5},
    {0x227,0x227,3},
    {0x228,0x228,5},
    {0x229,0x229,3},
    {0x22A,0x22A,5},
    {0x22B,0x22B,3},
    {0x22C,0x22C,5},
    {0x22D,0x22D,3},
    {0x22E,0x22E,5},
    {0x22F,0x22F,3},
    {0x230,0x230,5},
    {0x231,0x231,3},
    {0x232,0x232,5},
    {0x233,0x239,3},
    {0x23A,0x23B,5},
    {0x23C,0x23C,3},
    {0x23D,0x23E,5},
    {0x23F,0x240,3},
    {0x241,0x241,5},
    {0x242,0x242,3},
    {0x243,0x246,5},
    {0x247,0x247,3},
    {0x248,0x248,5},
    {0x249,0x249,3},
    {0x24A,0x24A,5},
    {0x24B,0x24B,3},
    {0x24C,0x24C,5},
    {0x24D,0x24D,3},
    {0x24E,0x24E,5},
    {0x24F,0x293,3},
    {0x294,0x295,1},
    {0x296,0x2B8,3},
    {0x2B9,0x2BF,1},
    {0x2C0,0x2C1,3},
    {0x2C6,0x2D1,1},
    {0x2E0,0x2E4,3},
    {0x2EC,0x2EC,1},
    {0x2EE,0x2EE,1},
    {0x345,0x345,2},
    {0x370,0x370,5},
    {0x371,0x371,3},
    {0x372,0x372,5},
    {0x373,0x373,3},
    {0x374,0x374,1},
    {0x376,0x376,5},
    {0x377,0x377,3},
    {0x37A,0x37D,3},
    {0x37F,0x37F,5},
    {0x386,0x386,5},
    {0x388,0x38A,5},
    {0x38C,0x38C,5},
    {0x38E,0x38F,5},
    {0x390,0x390,3},
    {0x391,0x3A1,5},
    {0x3A3,0x3AB,5},
    {0x3AC,0x3CE,3},
    {0x3CF,0x3CF,5},
    {0x3D0,0x3D1,3},
    {0x3D2,0x3D4,5},
    {0x3D5,0x3D7,3},
    {0x3D8,0x3D8,5},
    {0x3D9,0x3D9,3},
    {0x3DA,0x3DA,5},
    {0x3DB,0x3DB,3},
    {0x3DC,0x3DC,5},
    {0x3DD,0x3DD,3},
    {0x3DE,0x3DE,5},
    {0x3DF,0x3DF,3},
    {0x3E0,0x3E0,5},
    {0x3E1,0x3E1,3},
    {0x3E2,0x3E2,5},
    {0x3E3,0x3E3,3},
    {0x3E4,0x3E4,5},
    {0x3E5,0x3E5,3},
    {0x3E6,0x3E6,5},
    {0x3E7,0x3E7,3},
    {0x3E8,0x3E8,5},
    {0x3E9,0x3E9,3},
    {0x3EA,0x3EA,5},
    {0x3EB,0x3EB,3},
    {0x3EC,0x3EC,5},
    {0x3ED,0x3ED,3},
    {0x3EE,0x3EE,5},
    {0x3EF,0x3F3,3},
    {0x3F4,0x3F4,5},
    {0x3F5,0x3F5,3},
    {0x3F7,0x3F7,5},
    {0x3F8,0x3F8,3},
    {0x3F9,0x3FA,5},
    {0x3FB,0x3FC,3},
    {0x3FD,0x42F,5},
    {0x430,0x45F,3},
    {0x460,0x460,5},
    {0x461,0x461,3},
    {0x462,0x462,5},
    {0x463,0x463,3},
    {0x464,0x464,5},
    {0x465,0x465,3},
    {0x466,0x466,5},
    {0x467,0x467,3},
    {0x468,0x468,5},
    {0x469,0x469,3},
    {0x46A,0x46A,5},
    {0x46B,0x46B,3},
    {0x46C,0x46C,5},
    {0x46D,0x46D,3},
    {0x46E,0x46E,5},
    {0x46F,0x46F,3},
    {0x470,0x470,5},
    {0x471,0x471,3},
    {0x472,0x472,5},
    {0x473,0x473,3},
    {0x474,0x474,5},
    {0x475,0x475,3},
    {0x476,0x476,5},
    {0x477,0x477,3},
    {0x478,0x478,5},
    {0x479,0x479,3},
    {0x47A,0x47A,5},
    {0x47B,0x47B,3},
    {0x47C,0x47C,5},
    {0x47D,0x47D,3},
    {0x47E,0x47E,5},
    {0x47F,0x47F,3},
    {0x480,0x480,5},
    {0x481,0x481,3},
    {0x48A,0x48A,5},
    {0x48B,0x48B,3},
    {0x48C,0x48C,5},
    {0x48D,0x48D,3},
    {0x48E,0x48E,5},
    {0x48F,0x48F,3},
    {0x490,0x490,5},
    {0x491,0x491,3},
    {0x492,0x492,5},
    {0x493,0x493,3},
    {0x494,0x494,5},
    {0x495,0x495,3},
    {0x496,0x496,5},
    {0x497,0x497,3},
    {0x498,0x498,5},
    {0x499,0x499,3},
    {0x49A,0x49A,5},
    {0x49B,0x49B,3},
    {0x49C,0x49C,5},
    {0x49D,0x49D,3},
    {0x49E,0x49E,5},
    {0x49F,0x49F,3},
    {0x4A0,0x4A0,5},
    {0x4A1,0x4A1,3},
    {0x4A2,0x4A2,5},
    {0x4A3,0x4A3,3},
    {0x4A4,0x4A4,5},
    {0x4A5,0x4A5,3},
    {0x4A6,0x4A6,5},
    {0x4A7,0x4A7,3},
    {0x4A8,0x4A8,5},
    {0x4A9,0x4A9,3},
    {0x4AA,0x4AA,5},
    {0x4AB,0x4AB,3},
    {0x4AC,0x4AC,5},
    {0x4AD,0x4AD,3},
    {0x4AE,0x4AE,5},
    {0x4AF,0x4AF,3},
    {0x4B0,0x4B0,5},
    {0x4B1,0x4B1,3},
    {0x4B2,0x4B2,5},
    {0x4B3,0x4B3,3},
    {0x4B4,0x4B4,5},
    {0x4B5,0x4B5,3},
    {0x4B6,0x4B6,5},
    {0x4B7,0x4B7,3},
    {0x4B8,0x4B8,5},
    {0x4B9,0x4B9,3},
    {0x4BA,0x4BA,5},
    {0x4BB,0x4BB,3},
    {0x4BC,0x4BC,5},
    {0x4BD,0x4BD,3},
    {0x4BE,0x4BE,5},
    {0x4BF,0x4BF,3},
    {0x4C0,0x4C1,5},
    {0x4C2,0x4C2,3},
    {0x4C3,0x4C3,5},
    {0x4C4,0x4C4,3},
    {0x4C5,0x4C5,5},
    {0x4C6,0x4C6,3},
    {0x4C7,0x4C7,5},
    {0x4C8,0x4C8,3},
    {0x4C9,0x4C9,5},
    {0x4CA,0x4CA,3},
    {0x4CB,0x4CB,5},
    {0x4CC,0x4CC,3},
    {0x4CD,0x4CD,5},
    {0x4CE,0x4CF,3},
    {0x4D0,0x4D0,5},
    {0x4D1,0x4D1,3},
    {0x4D2,0x4D2,5},
    {0x4D3,0x4D3,3},
    {0x4D4,0x4D4,5},
    {0x4D5,0x4D5,3},
    {0x4D6,0x4D6,5},
    {0x4D7,0x4D7,3},
    {0x4D8,0x4D8,5},
    {0x4D9,0x4D9,3},
    {0x4DA,0x4DA,5},
    {0x4DB,0x4DB,3},
    {0x4DC,0x4DC,5},
    {0x4DD,0x4DD,3},
    {0x4DE,0x4DE,5},
    {0x4DF,0x4DF,3},
    {0x4E0,0x4E0,5},
    {0x4E1,0x4E1,3},
    {0x4E2,0x4E2,5},
    {0x4E3,0x4E3,3},
    {0x4E4,0x4E4,5},
    {0x4E5,0x4E5,3},
    {0x4E6,0x4E6,5},
    {0x4E7,0x4E7,3},
    {0x4E8,0x4E8,5},
    {0x4E9,0x4E9,3},
    {0x4EA,0x4EA,5},
    {0x4EB,0x4EB,3},
    {0x4EC,0x4EC,5},
    {0x4ED,0x4ED,3},
    {0x4EE,0x4EE,5},
    {0x4EF,0x4EF,3},
    {0x4F0,0x4F0,5},
    {0x4F1,0x4F1,3},
    {0x4F2,0x4F2,5},
    {0x4F3,0x4F3,3},
    {0x4F4,0x4F4,5},
    {0x4F5,0x4F5,3},
    {0x4F6,0x4F6,5},
    {0x4F7,0x4F7,3},
    {0x4F8,0x4F8,5},
    {0x4F9,0x4F9,3},
    {0x4FA,0x4FA,5},
    {0x4FB,0x4FB,3},
    {0x4FC,0x4FC,5},
    {0x4FD,0x4FD,3},
    {0x4FE,0x4FE,5},
    {0x4FF,0x4FF,3},
    {0x500,0x500,5},
    {0x501,0x501,3},
    {0x502,0x502,5},
    {0x503,0x503,3},
    {0x504,0x504,5},
    {0x505,0x505,3},
    {0x506,0x506,5},
    {0x507,0x507,3},
    {0x508,0x508,5},
    {0x509,0x509,3},
    {0x50A,0x50A,5},
    {0x50B,0x50B,3},
    {0x50C,0x50C,5},
    {0x50D,0x50D,3},
    {0x50E,0x50E,5},
    {0x50F,0x50F,3},
    {0x510,0x510,5},
    {0x511,0x511,3},
    {0x512,0x512,5},
    {0x513,0x513,3},
    {0x514,0x514,5},
    {0x515,0x515,3},
    {0x516,0x516,5},
    {0x517,0x517,3},
    {0x518,0x518,5},
    {0x519,0x519,3},
    {0x51A,0x51A,5},
    {0x51B,0x51B,3},
    {0x51C,0x51C,5},
    {0x51D,0x51D,3},
    {0x51E,0x51E,5},
    {0x51F,0x51F,3},
    {0x520,0x520,5},
    {0x521,0x521,3},
    {0x522,0x522,5},
    {0x523,0x523,3},
    {0x524,0x524,5},
    {0x525,0x525,3},
    {0x526,0x526,5},
    {0x527,0x527,3},
    {0x528,0x528,5},
    {0x529,0x529,3},
    {0x52A,0x52A,5},
    {0x52B,0x52B,3},
    {0x52C,0x52C,5},
    {0x52D,0x52D,3},
    {0x52E,0x52E,5},
    {0x52F,0x52F,3},
    {0x531,0x556,5},
    {0x559,0x559,1},
    {0x560,0x588,3},
    {0x5D0,0x5EA,1},
    {0x5EF,0x5F2,1},
    {0x620,0x64A,1},
    {0x660,0x669,112},
    {0x66E,0x66F,1},
    {0x671,0x6D3,1},
    {0x6D5,0x6D5,1},
    {0x6E5,0x6E6,1},
    {0x6EE,0x6EF,1},
    {0x6F0,0x6F9,112},
    {0x6FA,0x6FC,1},
    {0x6FF,0x6FF,1},
    {0x710,0x710,1},
    {0x712,0x72F,1},
    {0x74D,0x7A5,1},
    {0x7B1,0x7B1,1},
    {0x7C0,0x7C9,112},
    {0x7CA,0x7EA,1},
    {0x7F4,0x7F5,1},
    {0x7FA,0x7FA,1},
    {0x800,0x815,1},
    {0x81A,0x81A,1},
    {0x824,0x824,1},
    {0x828,0x828,1},
    {0x840,0x858,1},
    {0x860,0x86A,1},
    {0x870,0x887,1},
    {0x889,0x88F,1},
    {0x8A0,0x8C9,1},
    {0x904,0x939,1},
    {0x93D,0x93D,1},
    {0x950,0x950,1},
    {0x958,0x961,1},
    {0x966,0x96F,112},
    {0x971,0x980,1},
    {0x985,0x98C,1},
    {0x98F,0x990,1},
    {0x993,0x9A8,1},
    {0x9AA,0x9B0,1},
    {0x9B2,0x9B2,1},
    {0x9B6,0x9B9,1},
    {0x9BD,0x9BD,1},
    {0x9CE,0x9CE,1},
    {0x9DC,0x9DD,1},
    {0x9DF,0x9E1,1},
    {0x9E6,0x9EF,112},
    {0x9F0,0x9F1,1},
    {0x9F4,0x9F9,64},
    {0x9FC,0x9FC,1},
    {0xA05,0xA0A,1},
    {0xA0F,0xA10,1},
    {0xA13,0xA28,1},
    {0xA2A,0xA30,1},
    {0xA32,0xA33,1},
    {0xA35,0xA36,1},
    {0xA38,0xA39,1},
    {0xA59,0xA5C,1},
    {0xA5E,0xA5E,1},
    {0xA66,0xA6F,112},
    {0xA72,0xA74,1},
    {0xA85,0xA8D,1},
    {0xA8F,0xA91,1},
    {0xA93,0xAA8,1},
    {0xAAA,0xAB0,1},
    {0xAB2,0xAB3,1},
    {0xAB5,0xAB9,1},
    {0xABD,0xABD,1},
    {0xAD0,0xAD0,1},
    {0xAE0,0xAE1,1},
    {0xAE6,0xAEF,112},
    {0xAF9,0xAF9,1},
    {0xB05,0xB0C,1},
    {0xB0F,0xB10,1},
    {0xB13,0xB28,1},
    {0xB2A,0xB30,1},
    {0xB32,0xB33,1},
    {0xB35,0xB39,1},
    {0xB3D,0xB3D,1},
    {0xB5C,0xB5D,1},
    {0xB5F,0xB61,1},
    {0xB66,0xB6F,112},
    {0xB71,0xB71,1},
    {0xB72,0xB77,64},
    {0xB83,0xB83,1},
    {0xB85,0xB8A,1},
    {0xB8E,0xB90,1},
    {0xB92,0xB95,1},
    {0xB99,0xB9A,1},
    {0xB9C,0xB9C,1},
    {0xB9E,0xB9F,1},
    {0xBA3,0xBA4,1},
    {0xBA8,0xBAA,1},
    {0xBAE,0xBB9,1},
    {0xBD0,0xBD0,1},
    {0xBE6,0xBEF,112},
    {0xBF0,0xBF2,64},
    {0xC05,0xC0C,1},
    {0xC0E,0xC10,1},
    {0xC12,0xC28,1},
    {0xC2A,0xC39,1},
    {0xC3D,0xC3D,1},
    {0xC58,0xC5A,1},
    {0xC5C,0xC5D,1},
    {0xC60,0xC61,1},
    {0xC66,0xC6F,112},
    {0xC78,0xC7E,64},
    {0xC80,0xC80,1},
    {0xC85,0xC8C,1},
    {0xC8E,0xC90,1},
    {0xC92,0xCA8,1},
    {0xCAA,0xCB3,1},
    {0xCB5,0xCB9,1},
    {0xCBD,0xCBD,1},
    {0xCDC,0xCDE,1},
    {0xCE0,0xCE1,1},
    {0xCE6,0xCEF,112},
    {0xCF1,0xCF2,1},
    {0xD04,0xD0C,1},
    {0xD0E,0xD10,1},
    {0xD12,0xD3A,1},
    {0xD3D,0xD3D,1},
    {0xD4E,0xD4E,1},
    {0xD54,0xD56,1},
    {0xD58,0xD5E,64},
    {0xD5F,0xD61,1},
    {0xD66,0xD6F,112},
    {0xD70,0xD78,64},
    {0xD7A,0xD7F,1},
    {0xD85,0xD96,1},
    {0xD9A,0xDB1,1},
    {0xDB3,0xDBB,1},
    {0xDBD,0xDBD,1},
    {0xDC0,0xDC6,1},
    {0xDE6,0xDEF,112},
    {0xE01,0xE30,1},
    {0xE32,0xE33,1},
    {0xE40,0xE46,1},
    {0xE50,0xE59,112},
    {0xE81,0xE82,1},
    {0xE84,0xE84,1},
    {0xE86,0xE8A,1},
    {0xE8C,0xEA3,1},
    {0xEA5,0xEA5,1},
    {0xEA7,0xEB0,1},
    {0xEB2,0xEB3,1},
    {0xEBD,0xEBD,1},
    {0xEC0,0xEC4,1},
    {0xEC6,0xEC6,1},
    {0xED0,0xED9,112},
    {0xEDC,0xEDF,1},
    {0xF00,0xF00,1},
    {0xF20,0xF29,112},
    {0xF2A,0xF33,64},
    {0xF40,0xF47,1},
    {0xF49,0xF6C,1},
    {0xF88,0xF8C,1},
    {0x1000,0x102A,1},
    {0x103F,0x103F,1},
    {0x1040,0x1049,112},
    {0x1050,0x1055,1},
    {0x105A,0x105D,1},
    {0x1061,0x1061,1},
    {0x1065,0x1066,1},
    {0x106E,0x1070,1},
    {0x1075,0x1081,1},
    {0x108E,0x108E,1},
    {0x1090,0x1099,112},
    {0x10A0,0x10C5,5},
    {0x10C7,0x10C7,5},
    {0x10CD,0x10CD,5},
    {0x10D0,0x10FA,3},
    {0x10FC,0x10FF,3},
    {0x1100,0x1248,1},
    {0x124A,0x124D,1},
    {0x1250,0x1256,1},
    {0x1258,0x1258,1},
    {0x125A,0x125D,1},
    {0x1260,0x1288,1},
    {0x128A,0x128D,1},
    {0x1290,0x12B0,1},
    {0x12B2,0x12B5,1},
    {0x12B8,0x12BE,1},
    {0x12C0,0x12C0,1},
    {0x12C2,0x12C5,1},
    {0x12C8,0x12D6,1},
    {0x12D8,0x1310,1},
    {0x1312,0x1315,1},
    {0x1318,0x135A,1},
    {0x1369,0x1371,96},
    {0x1372,0x137C,64},
    {0x1380,0x138F,1},
    {0x13A0,0x13F5,5},
    {0x13F8,0x13FD,3},
    {0x1401,0x166C,1},
    {0x166F,0x167F,1},
    {0x1681,0x169A,1},
    {0x16A0,0x16EA,1},
    {0x16EE,0x16F0,64},
    {0x16F1,0x16F8,1},
    {0x1700,0x1711,1},
    {0x171F,0x1731,1},
    {0x1740,0x1751,1},
    {0x1760,0x176C,1},
    {0x176E,0x1770,1},
    {0x1780,0x17B3,1},
    {0x17D7,0x17D7,1},
    {0x17DC,0x17DC,1},
    {0x17E0,0x17E9,112},
    {0x17F0,0x17F9,64},
    {0x1810,0x1819,112},
    {0x1820,0x1878,1},
    {0x1880,0x1884,1},
    {0x1887,0x18A8,1},
    {0x18AA,0x18AA,1},
    {0x18B0,0x18F5,1},
    {0x1900,0x191E,1},
    {0x1946,0x194F,112},
    {0x1950,0x196D,1},
    {0x1970,0x1974,1},
    {0x1980,0x19AB,1},
    {0x19B0,0x19C9,1},
    {0x19D0,0x19D9,112},
    {0x19DA,0x19DA,96},
    {0x1A00,0x1A16,1},
    {0x1A20,0x1A54,1},
    {0x1A80,0x1A89,112},
    {0x1A90,0x1A99,112},
    {0x1AA7,0x1AA7,1},
    {0x1B05,0x1B33,1},
    {0x1B45,0x1B4C,1},
    {0x1B50,0x1B59,112},
    {0x1B83,0x1BA0,1},
    {0x1BAE,0x1BAF,1},
    {0x1BB0,0x1BB9,112},
    {0x1BBA,0x1BE5,1},
    {0x1C00,0x1C23,1},
    {0x1C40,0x1C49,112},
    {0x1C4D,0x1C4F,1},
    {0x1C50,0x1C59,112},
    {0x1C5A,0x1C7D,1},
    {0x1C80,0x1C88,3},
    {0x1C89,0x1C89,5},
    {0x1C8A,0x1C8A,3},
    {0x1C90,0x1CBA,5},
    {0x1CBD,0x1CBF,5},
    {0x1CE9,0x1CEC,1},
    {0x1CEE,0x1CF3,1},
    {0x1CF5,0x1CF6,1},
    {0x1CFA,0x1CFA,1},
    {0x1D00,0x1DBF,3},
    {0x1E00,0x1E00,5},
    {0x1E01,0x1E01,3},
    {0x1E02,0x1E02,5},
    {0x1E03,0x1E03,3},
    {0x1E04,0x1E04,5},
    {0x1E05,0x1E05,3},
    {0x1E06,0x1E06,5},
    {0x1E07,0x1E07,3},
    {0x1E08,0x1E08,5},
    {0x1E09,0x1E09,3},
    {0x1E0A,0x1E0A,5},
    {0x1E0B,0x1E0B,3},
    {0x1E0C,0x1E0C,5},
    {0x1E0D,0x1E0D,3},
    {0x1E0E,0x1E0E,5},
    {0x1E0F,0x1E0F,3},
    {0x1E10,0x1E10,5},
    {0x1E11,0x1E11,3},
    {0x1E12,0x1E12,5},
    {0x1E13,0x1E13,3},
    {0x1E14,0x1E14,5},
    {0x1E15,0x1E15,3},
    {0x1E16,0x1E16,5},
    {0x1E17,0x1E17,3},
    {0x1E18,0x1E18,5},
    {0x1E19,0x1E19,3},
    {0x1E1A,0x1E1A,5},
    {0x1E1B,0x1E1B,3},
    {0x1E1C,0x1E1C,5},
    {0x1E1D,0x1E1D,3},
    {0x1E1E,0x1E1E,5},
    {0x1E1F,0x1E1F,3},
    {0x1E20,0x1E20,5},
    {0x1E21,0x1E21,3},
    {0x1E22,0x1E22,5},
    {0x1E23,0x1E23,3},
    {0x1E24,0x1E24,5},
    {0x1E25,0x1E25,3},
    {0x1E26,0x1E26,5},
    {0x1E27,0x1E27,3},
    {0x1E28,0x1E28,5},
    {0x1E29,0x1E29,3},
    {0x1E2A,0x1E2A,5},
    {0x1E2B,0x1E2B,3},
    {0x1E2C,0x1E2C,5},
    {0x1E2D,0x1E2D,3},
    {0x1E2E,0x1E2E,5},
    {0x1E2F,0x1E2F,3},
    {0x1E30,0x1E30,5},
    {0x1E31,0x1E31,3},
    {0x1E32,0x1E32,5},
    {0x1E33,0x1E33,3},
    {0x1E34,0x1E34,5},
    {0x1E35,0x1E35,3},
    {0x1E36,0x1E36,5},
    {0x1E37,0x1E37,3},
    {0x1E38,0x1E38,5},
    {0x1E39,0x1E39,3},
    {0x1E3A,0x1E3A,5},
    {0x1E3B,0x1E3B,3},
    {0x1E3C,0x1E3C,5},
    {0x1E3D,0x1E3D,3},
    {0x1E3E,0x1E3E,5},
    {0x1E3F,0x1E3F,3},
    {0x1E40,0x1E40,5},
    {0x1E41,0x1E41,3},
    {0x1E42,0x1E42,5},
    {0x1E43,0x1E43,3},
    {0x1E44,0x1E44,5},
    {0x1E45,0x1E45,3},
    {0x1E46,0x1E46,5},
    {0x1E47,0x1E47,3},
    {0x1E48,0x1E48,5},
    {0x1E49,0x1E49,3},
    {0x1E4A,0x1E4A,5},
    {0x1E4B,0x1E4B,3},
    {0x1E4C,0x1E4C,5},
    {0x1E4D,0x1E4D,3},
    {0x1E4E,0x1E4E,5},
    {0x1E4F,0x1E4F,3},
    {0x1E50,0x1E50,5},
    {0x1E51,0x1E51,3},
    {0x1E52,0x1E52,5},
    {0x1E53,0x1E53,3},
    {0x1E54,0x1E54,5},
    {0x1E55,0x1E55,3},
    {0x1E56,0x1E56,5},
    {0x1E57,0x1E57,3},
    {0x1E58,0x1E58,5},
    {0x1E59,0x1E59,3},
    {0x1E5A,0x1E5A,5},
    {0x1E5B,0x1E5B,3},
    {0x1E5C,0x1E5C,5},
    {0x1E5D,0x1E5D,3},
    {0x1E5E,0x1E5E,5},
    {0x1E5F,0x1E5F,3},
    {0x1E60,0x1E60,5},
    {0x1E61,0x1E61,3},
    {0x1E62,0x1E62,5},
    {0x1E63,0x1E63,3},
    {0x1E64,0x1E64,5},
    {0x1E65,0x1E65,3},
    {0x1E66,0x1E66,5},
    {0x1E67,0x1E67,3},
    {0x1E68,0x1E68,5},
    {0x1E69,0x1E69,3},
    {0x1E6A,0x1E6A,5},
    {0x1E6B,0x1E6B,3},
    {0x1E6C,0x1E6C,5},
    {0x1E6D,0x1E6D,3},
    {0x1E6E,0x1E6E,5},
    {0x1E6F,0x1E6F,3},
    {0x1E70,0x1E70,5},
    {0x1E71,0x1E71,3},
    {0x1E72,0x1E72,5},
    {0x1E73,0x1E73,3},
    {0x1E74,0x1E74,5},
    {0x1E75,0x1E75,3},
    {0x1E76,0x1E76,5},
    {0x1E77,0x1E77,3},
    {0x1E78,0x1E78,5},
    {0x1E79,0x1E79,3},
    {0x1E7A,0x1E7A,5},
    {0x1E7B,0x1E7B,3},
    {0x1E7C,0x1E7C,5},
    {0x1E7D,0x1E7D,3},
    {0x1E7E,0x1E7E,5},
    {0x1E7F,0x1E7F,3},
    {0x1E80,0x1E80,5},
    {0x1E81,0x1E81,3},
    {0x1E82,0x1E82,5},
    {0x1E83,0x1E83,3},
    {0x1E84,0x1E84,5},
    {0x1E85,0x1E85,3},
    {0x1E86,0x1E86,5},
    {0x1E87,0x1E87,3},
    {0x1E88,0x1E88,5},
    {0x1E89,0x1E89,3},
    {0x1E8A,0x1E8A,5},
    {0x1E8B,0x1E8B,3},
    {0x1E8C,0x1E8C,5},
    {0x1E8D,0x1E8D,3},
    {0x1E8E,0x1E8E,5},
    {0x1E8F,0x1E8F,3},
    {0x1E90,0x1E90,5},
    {0x1E91,0x1E91,3},
    {0x1E92,0x1E92,5},
    {0x1E93,0x1E93,3},
    {0x1E94,0x1E94,5},
    {0x1E95,0x1E9D,3},
    {0x1E9E,0x1E9E,5},
    {0x1E9F,0x1E9F,3},
    {0x1EA0,0x1EA0,5},
    {0x1EA1,0x1EA1,3},
    {0x1EA2,0x1EA2,5},
    {0x1EA3,0x1EA3,3},
    {0x1EA4,0x1EA4,5},
    {0x1EA5,0x1EA5,3},
    {0x1EA6,0x1EA6,5},
    {0x1EA7,0x1EA7,3},
    {0x1EA8,0x1EA8,5},
    {0x1EA9,0x1EA9,3},
    {0x1EAA,0x1EAA,5},
    {0x1EAB,0x1EAB,3},
    {0x1EAC,0x1EAC,5},
    {0x1EAD,0x1EAD,3},
    {0x1EAE,0x1EAE,5},
    {0x1EAF,0x1EAF,3},
    {0x1EB0,0x1EB0,5},
    {0x1EB1,0x1EB1,3},
    {0x1EB2,0x1EB2,5},
    {0x1EB3,0x1EB3,3},
    {0x1EB4,0x1EB4,5},
    {0x1EB5,0x1EB5,3},
    {0x1EB6,0x1EB6,5},
    {0x1EB7,0x1EB7,3},
    {0x1EB8,0x1EB8,5},
    {0x1EB9,0x1EB9,3},
    {0x1EBA,0x1EBA,5},
    {0x1EBB,0x1EBB,3},
    {0x1EBC,0x1EBC,5},
    {0x1EBD,0x1EBD,3},
    {0x1EBE,0x1EBE,5},
    {0x1EBF,0x1EBF,3},
    {0x1EC0,0x1EC0,5},
    {0x1EC1,0x1EC1,3},
    {0x1EC2,0x1EC2,5},
    {0x1EC3,0x1EC3,3},
    {0x1EC4,0x1EC4,5},
    {0x1EC5,0x1EC5,3},
    {0x1EC6,0x1EC6,5},
    {0x1EC7,0x1EC7,3},
    {0x1EC8,0x1EC8,5},
    {0x1EC9,0x1EC9,3},
    {0x1ECA,0x1ECA,5},
    {0x1ECB,0x1ECB,3},
    {0x1ECC,0x1ECC,5},
    {0x1ECD,0x1ECD,3},
    {0x1ECE,0x1ECE,5},
    {0x1ECF,0x1ECF,3},
    {0x1ED0,0x1ED0,5},
    {0x1ED1,0x1ED1,3},
    {0x1ED2,0x1ED2,5},
    {0x1ED3,0x1ED3,3},
    {0x1ED4,0x1ED4,5},
    {0x1ED5,0x1ED5,3},
    {0x1ED6,0x1ED6,5},
    {0x1ED7,0x1ED7,3},
    {0x1ED8,0x1ED8,5},
    {0x1ED9,0x1ED9,3},
    {0x1EDA,0x1EDA,5},
    {0x1EDB,0x1EDB,3},
    {0x1EDC,0x1EDC,5},
    {0x1EDD,0x1EDD,3},
    {0x1EDE,0x1EDE,5},
    {0x1EDF,0x1EDF,3},
    {0x1EE0,0x1EE0,5},
    {0x1EE1,0x1EE1,3},
    {0x1EE2,0x1EE2,5},
    {0x1EE3,0x1EE3,3},
    {0x1EE4,0x1EE4,5},
    {0x1EE5,0x1EE5,3},
    {0x1EE6,0x1EE6,5},
    {0x1EE7,0x1EE7,3},
    {0x1EE8,0x1EE8,5},
    {0x1EE9,0x1EE9,3},
    {0x1EEA,0x1EEA,5},
    {0x1EEB,0x1EEB,3},
    {0x1EEC,0x1EEC,5},
    {0x1EED,0x1EED,3},
    {0x1EEE,0x1EEE,5},
    {0x1EEF,0x1EEF,3},
    {0x1EF0,0x1EF0,5},
    {0x1EF1,0x1EF1,3},
    {0x1EF2,0x1EF2,5},
    {0x1EF3,0x1EF3,3},
    {0x1EF4,0x1EF4,5},
    {0x1EF5,0x1EF5,3},
    {0x1EF6,0x1EF6,5},
    {0x1EF7,0x1EF7,3},
    {0x1EF8,0x1EF8,5},
    {0x1EF9,0x1EF9,3},
    {0x1EFA,0x1EFA,5},
    {0x1EFB,0x1EFB,3},
    {0x1EFC,0x1EFC,5},
    {0x1EFD,0x1EFD,3},
    {0x1EFE,0x1EFE,5},
    {0x1EFF,0x1F07,3},
    {0x1F08,0x1F0F,5},
    {0x1F10,0x1F15,3},
    {0x1F18,0x1F1D,5},
    {0x1F20,0x1F27,3},
    {0x1F28,0x1F2F,5},
    {0x1F30,0x1F37,3},
    {0x1F38,0x1F3F,5},
    {0x1F40,0x1F45,3},
    {0x1F48,0x1F4D,5},
    {0x1F50,0x1F57,3},
    {0x1F59,0x1F59,5},
    {0x1F5B,0x1F5B,5},
    {0x1F5D,0x1F5D,5},
    {0x1F5F,0x1F5F,5},
    {0x1F60,0x1F67,3},
    {0x1F68,0x1F6F,5},
    {0x1F70,0x1F7D,3},
    {0x1F80,0x1F87,3},
    {0x1F88,0x1F8F,9},
    {0x1F90,0x1F97,3},
    {0x1F98,0x1F9F,9},
    {0x1FA0,0x1FA7,3},
    {0x1FA8,0x1FAF,9},
    {0x1FB0,0x1FB4,3},
    {0x1FB6,0x1FB7,3},
    {0x1FB8,0x1FBB,5},
    {0x1FBC,0x1FBC,9},
    {0x1FBE,0x1FBE,3},
    {0x1FC2,0x1FC4,3},
    {0x1FC6,0x1FC7,3},
    {0x1FC8,0x1FCB,5},
    {0x1FCC,0x1FCC,9},
    {0x1FD0,0x1FD3,3},
    {0x1FD6,0x1FD7,3},
    {0x1FD8,0x1FDB,5},
    {0x1FE0,0x1FE7,3},
    {0x1FE8,0x1FEC,5},
    {0x1FF2,0x1FF4,3},
    {0x1FF6,0x1FF7,3},
    {0x1FF8,0x1FFB,5},
    {0x1FFC,0x1FFC,9},
    {0x2070,0x2070,96},
    {0x2071,0x2071,3},
    {0x2074,0x2079,96},
    {0x207F,0x207F,3},
    {0x2080,0x2089,96},
    {0x2090,0x209C,3},
    {0x2102,0x2102,5},
    {0x2107,0x2107,5},
    {0x210A,0x210A,3},
    {0x210B,0x210D,5},
    {0x210E,0x210F,3},
    {0x2110,0x2112,5},
    {0x2113,0x2113,3},
    {0x2115,0x2115,5},
    {0x2119,0x211D,5},
    {0x2124,0x2124,5},
    {0x2126,0x2126,5},
    {0x2128,0x2128,5},
    {0x212A,0x212D,5},
    {0x212F,0x212F,3},
    {0x2130,0x2133,5},
    {0x2134,0x2134,3},
    {0x2135,0x2138,1},
    {0x2139,0x2139,3},
    {0x213C,0x213D,3},
    {0x213E,0x213F,5},
    {0x2145,0x2145,5},
    {0x2146,0x2149,3},
    {0x214E,0x214E,3},
    {0x2150,0x215F,64},
    {0x2160,0x216F,68},
    {0x2170,0x217F,66},
    {0x2180,0x2182,64},
    {0x2183,0x2183,5},
    {0x2184,0x2184,3},
    {0x2185,0x2189,64},
    {0x2460,0x2468,96},
    {0x2469,0x2473,64},
    {0x2474,0x247C,96},
    {0x247D,0x2487,64},
    {0x2488,0x2490,96},
    {0x2491,0x249B,64},
    {0x24B6,0x24CF,4},
    {0x24D0,0x24E9,2},
    {0x24EA,0x24EA,96},
    {0x24EB,0x24F4,64},
    {0x24F5,0x24FD,96},
    {0x24FE,0x24FE,64},
    {0x24FF,0x24FF,96},
    {0x2776,0x277E,96},
    {0x277F,0x277F,64},
    {0x2780,0x2788,96},
    {0x2789,0x2789,64},
    {0x278A,0x2792,96},
    {0x2793,0x2793,64},
    {0x2C00,0x2C2F,5},
    {0x2C30,0x2C5F,3},
    {0x2C60,0x2C60,5},
    {0x2C61,0x2C61,3},
    {0x2C62,0x2C64,5},
    {0x2C65,0x2C66,3},
    {0x2C67,0x2C67,5},
    {0x2C68,0x2C68,3},
    {0x2C69,0x2C69,5},
    {0x2C6A,0x2C6A,3},
    {0x2C6B,0x2C6B,5},
    {0x2C6C,0x2C6C,3},
    {0x2C6D,0x2C70,5},
    {0x2C71,0x2C71,3},
    {0x2C72,0x2C72,5},
    {0x2C73,0x2C74,3},
    {0x2C75,0x2C75,5},
    {0x2C76,0x2C7D,3},
    {0x2C7E,0x2C80,5},
    {0x2C81,0x2C81,3},
    {0x2C82,0x2C82,5},
    {0x2C83,0x2C83,3},
    {0x2C84,0x2C84,5},
    {0x2C85,0x2C85,3},
    {0x2C86,0x2C86,5},
    {0x2C87,0x2C87,3},
    {0x2C88,0x2C88,5},
    {0x2C89,0x2C89,3},
    {0x2C8A,0x2C8A,5},
    {0x2C8B,0x2C8B,3},
    {0x2C8C,0x2C8C,5},
    {0x2C8D,0x2C8D,3},
    {0x2C8E,0x2C8E,5},
    {0x2C8F,0x2C8F,3},
    {0x2C90,0x2C90,5},
    {0x2C91,0x2C91,3},
    {0x2C92,0x2C92,5},
    {0x2C93,0x2C93,3},
    {0x2C94,0x2C94,5},
    {0x2C95,0x2C95,3},
    {0x2C96,0x2C96,5},
    {0x2C97,0x2C97,3},
    {0x2C98,0x2C98,5},
    {0x2C99,0x2C99,3},
    {0x2C9A,0x2C9A,5},
    {0x2C9B,0x2C9B,3},
    {0x2C9C,0x2C9C,5},
    {0x2C9D,0x2C9D,3},
    {0x2C9E,0x2C9E,5},
    {0x2C9F,0x2C9F,3},
    {0x2CA0,0x2CA0,5},
    {0x2CA1,0x2CA1,3},
    {0x2CA2,0x2CA2,5},
    {0x2CA3,0x2CA3,3},
    {0x2CA4,0x2CA4,5},
    {0x2CA5,0x2CA5,3},
    {0x2CA6,0x2CA6,5},
    {0x2CA7,0x2CA7,3},
    {0x2CA8,0x2CA8,5},
    {0x2CA9,0x2CA9,3},
    {0x2CAA,0x2CAA,5},
    {0x2CAB,0x2CAB,3},
    {0x2CAC,0x2CAC,5},
    {0x2CAD,0x2CAD,3},
    {0x2CAE,0x2CAE,5},
    {0x2CAF,0x2CAF,3},
    {0x2CB0,0x2CB0,5},
    {0x2CB1,0x2CB1,3},
    {0x2CB2,0x2CB2,5},
    {0x2CB3,0x2CB3,3},
    {0x2CB4,0x2CB4,5},
    {0x2CB5,0x2CB5,3},
    {0x2CB6,0x2CB6,5},
    {0x2CB7,0x2CB7,3},
    {0x2CB8,0x2CB8,5},
    {0x2CB9,0x2CB9,3},
    {0x2CBA,0x2CBA,5},
    {0x2CBB,0x2CBB,3},
    {0x2CBC,0x2CBC,5},
    {0x2CBD,0x2CBD,3},
    {0x2CBE,0x2CBE,5},
    {0x2CBF,0x2CBF,3},
    {0x2CC0,0x2CC0,5},
    {0x2CC1,0x2CC1,3},
    {0x2CC2,0x2CC2,5},
    {0x2CC3,0x2CC3,3},
    {0x2CC4,0x2CC4,5},
    {0x2CC5,0x2CC5,3},
    {0x2CC6,0x2CC6,5},
    {0x2CC7,0x2CC7,3},
    {0x2CC8,0x2CC8,5},
    {0x2CC9,0x2CC9,3},
    {0x2CCA,0x2CCA,5},
    {0x2CCB,0x2CCB,3},
    {0x2CCC,0x2CCC,5},
    {0x2CCD,0x2CCD,3},
    {0x2CCE,0x2CCE,5},
    {0x2CCF,0x2CCF,3},
    {0x2CD0,0x2CD0,5},
    {0x2CD1,0x2CD1,3},
    {0x2CD2,0x2CD2,5},
    {0x2CD3,0x2CD3,3},
    {0x2CD4,0x2CD4,5},
    {0x2CD5,0x2CD5,3},
    {0x2CD6,0x2CD6,5},
    {0x2CD7,0x2CD7,3},
    {0x2CD8,0x2CD8,5},
    {0x2CD9,0x2CD9,3},
    {0x2CDA,0x2CDA,5},
    {0x2CDB,0x2CDB,3},
    {0x2CDC,0x2CDC,5},
    {0x2CDD,0x2CDD,3},
    {0x2CDE,0x2CDE,5},
    {0x2CDF,0x2CDF,3},
    {0x2CE0,0x2CE0,5},
    {0x2CE1,0x2CE1,3},
    {0x2CE2,0x2CE2,5},
    {0x2CE3,0x2CE4,3},
    {0x2CEB,0x2CEB,5},
    {0x2CEC,0x2CEC,3},
    {0x2CED,0x2CED,5},
    {0x2CEE,0x2CEE,3},
    {0x2CF2,0x2CF2,5},
    {0x2CF3,0x2CF3,3},
    {0x2CFD,0x2CFD,64},
    {0x2D00,0x2D25,3},
    {0x2D27,0x2D27,3},
    {0x2D2D,0x2D2D,3},
    {0x2D30,0x2D67,1},
    {0x2D6F,0x2D6F,1},
    {0x2D80,0x2D96,1},
    {0x2DA0,0x2DA6,1},
    {0x2DA8,0x2DAE,1},
    {0x2DB0,0x2DB6,1},
    {0x2DB8,0x2DBE,1},
    {0x2DC0,0x2DC6,1},
    {0x2DC8,0x2DCE,1},
    {0x2DD0,0x2DD6,1},
    {0x2DD8,0x2DDE,1},
    {0x2E2F,0x2E2F,1},
    {0x3005,0x3006,1},
    {0x3007,0x3007,64},
    {0x3021,0x3029,64},
    {0x3031,0x3035,1},
    {0x3038,0x303A,64},
    {0x303B,0x303C,1},
    {0x3041,0x3096,1},
    {0x309D,0x309F,1},
    {0x30A1,0x30FA,1},
    {0x30FC,0x30FF,1},
    {0x3105,0x312F,1},
    {0x3131,0x318E,1},
    {0x3192,0x3195,64},
    {0x31A0,0x31BF,1},
    {0x31F0,0x31FF,1},
    {0x3220,0x3229,64},
    {0x3248,0x324F,64},
    {0x3251,0x325F,64},
    {0x3280,0x3289,64},
    {0x32B1,0x32BF,64},
    {0x3400,0x3404,1},
    {0x3405,0x3405,65},
    {0x3406,0x3482,1},
    {0x3483,0x3483,65},
    {0x3484,0x3829,1},
    {0x382A,0x382A,65},
    {0x382B,0x3B4C,1},
    {0x3B4D,0x3B4D,65},
    {0x3B4E,0x4DBF,1},
    {0x4E00,0x4E00,65},
    {0x4E01,0x4E02,1},
    {0x4E03,0x4E03,65},
    {0x4E04,0x4E06,1},
    {0x4E07,0x4E07,65},
    {0x4E08,0x4E08,1},
    {0x4E09,0x4E09,65},
    {0x4E0A,0x4E23,1},
    {0x4E24,0x4E24,65},
    {0x4E25,0x4E5C,1},
    {0x4E5D,0x4E5D,65},
    {0x4E5E,0x4E8B,1},
    {0x4E8C,0x4E8C,65},
    {0x4E8D,0x4E93,1},
    {0x4E94,0x4E94,65},
    {0x4E95,0x4E95,1},
    {0x4E96,0x4E96,65},
    {0x4E97,0x4EAB,1},
    {0x4EAC,0x4EAC,65},
    {0x4EAD,0x4EBE,1},
    {0x4EBF,0x4EC0,65},
    {0x4EC1,0x4EDE,1},
    {0x4EDF,0x4EDF,65},
    {0x4EE0,0x4EE7,1},
    {0x4EE8,0x4EE8,65},
    {0x4EE9,0x4F0C,1},
    {0x4F0D,0x4F0D,65},
    {0x4F0E,0x4F6F,1},
    {0x4F70,0x4F70,65},
    {0x4F71,0x4FE8,1},
    {0x4FE9,0x4FE9,65},
    {0x4FEA,0x5005,1},
    {0x5006,0x5006,65},
    {0x5007,0x5103,1},
    {0x5104,0x5104,65},
    {0x5105,0x5145,1},
    {0x5146,0x5146,65},
    {0x5147,0x5168,1},
    {0x5169,0x5169,65},
    {0x516A,0x516A,1},
    {0x516B,0x516B,65},
    {0x516C,0x516C,1},
    {0x516D,0x516D,65},
    {0x516E,0x5340,1},
    {0x5341,0x5341,65},
    {0x5342,0x5342,1},
    {0x5343,0x5345,65},
    {0x5346,0x534B,1},
    {0x534C,0x534C,65},
    {0x534D,0x53C0,1},
    {0x53C1,0x53C4,65},
    {0x53C5,0x56DA,1},
    {0x56DB,0x56DB,65},
    {0x56DC,0x58F0,1},
    {0x58F1,0x58F1,65},
    {0x58F2,0x58F8,1},
    {0x58F9,0x58F9,65},
    {0x58FA,0x5E79,1},
    {0x5E7A,0x5E7A,65},
    {0x5E7B,0x5EFD,1},
    {0x5EFE,0x5EFF,65},
    {0x5F00,0x5F0B,1},
    {0x5F0C,0x5F0E,65},
    {0x5F0F,0x5F0F,1},
    {0x5F10,0x5F10,65},
    {0x5F11,0x62CF,1},
    {0x62D0,0x62D0,65},
    {0x62D1,0x62FD,1},
    {0x62FE,0x62FE,65},
    {0x62FF,0x634B,1},
    {0x634C,0x634C,65},
    {0x634D,0x67D1,1},
    {0x67D2,0x67D2,65},
    {0x67D3,0x6D1D,1},
    {0x6D1E,0x6D1E,65},
    {0x6D1F,0x6F05,1},
    {0x6F06,0x6F06,65},
    {0x6F07,0x7395,1},
    {0x7396,0x7396,65},
    {0x7397,0x767D,1},
    {0x767E,0x767E,65},
    {0x767F,0x7694,1},
    {0x7695,0x7695,65},
    {0x7696,0x79EC,1},
    {0x79ED,0x79ED,65},
    {0x79EE,0x8085,1},
    {0x8086,0x8086,65},
    {0x8087,0x842B,1},
    {0x842C,0x842C,65},
    {0x842D,0x8CAD,1},
    {0x8CAE,0x8CAE,65},
    {0x8CAF,0x8CB2,1},
    {0x8CB3,0x8CB3,65},
    {0x8CB4,0x8D2F,1},
    {0x8D30,0x8D30,65},
    {0x8D31,0x920D,1},
    {0x920E,0x920E,65},
    {0x920F,0x94A8,1},
    {0x94A9,0x94A9,65},
    {0x94AA,0x9620,1},
    {0x9621,0x9621,65},
    {0x9622,0x9645,1},
    {0x9646,0x9646,65},
    {0x9647,0x964B,1},
    {0x964C,0x964C,65},
    {0x964D,0x9677,1},
    {0x9678,0x9678,65},
    {0x9679,0x96F5,1},
    {0x96F6,0x96F6,65},
    {0x96F7,0xA48C,1},
    {0xA4D0,0xA4FD,1},
    {0xA500,0xA60C,1},
    {0xA610,0xA61F,1},
    {0xA620,0xA629,112},
    {0xA62A,0xA62B,1},
    {0xA640,0xA640,5},
    {0xA641,0xA641,3},
    {0xA642,0xA642,5},
    {0xA643,0xA643,3},
    {0xA644,0xA644,5},
    {0xA645,0xA645,3},
    {0xA646,0xA646,5},
    {0xA647,0xA647,3},
    {0xA648,0xA648,5},
    {0xA649,0xA649,3},
    {0xA64A,0xA64A,5},
    {0xA64B,0xA64B,3},
    {0xA64C,0xA64C,5},
    {0xA64D,0xA64D,3},
    {0xA64E,0xA64E,5},
    {0xA64F,0xA64F,3},
    {0xA650,0xA650,5},
    {0xA651,0xA651,3},
    {0xA652,0xA652,5},
    {0xA653,0xA653,3},
    {0xA654,0xA654,5},
    {0xA655,0xA655,3},
    {0xA656,0xA656,5},
    {0xA657,0xA657,3},
    {0xA658,0xA658,5},
    {0xA659,0xA659,3},
    {0xA65A,0xA65A,5},
    {0xA65B,0xA65B,3},
    {0xA65C,0xA65C,5},
    {0xA65D,0xA65D,3},
    {0xA65E,0xA65E,5},
    {0xA65F,0xA65F,3},
    {0xA660,0xA660,5},
    {0xA661,0xA661,3},
    {0xA662,0xA662,5},
    {0xA663,0xA663,3},
    {0xA664,0xA664,5},
    {0xA665,0xA665,3},
    {0xA666,0xA666,5},
    {0xA667,0xA667,3},
    {0xA668,0xA668,5},
    {0xA669,0xA669,3},
    {0xA66A,0xA66A,5},
    {0xA66B,0xA66B,3},
    {0xA66C,0xA66C,5},
    {0xA66D,0xA66D,3},
    {0xA66E,0xA66E,1},
    {0xA67F,0xA67F,1},
    {0xA680,0xA680,5},
    {0xA681,0xA681,3},
    {0xA682,0xA682,5},
    {0xA683,0xA683,3},
    {0xA684,0xA684,5},
    {0xA685,0xA685,3},
    {0xA686,0xA686,5},
    {0xA687,0xA687,3},
    {0xA688,0xA688,5},
    {0xA689,0xA689,3},
    {0xA68A,0xA68A,5},
    {0xA68B,0xA68B,3},
    {0xA68C,0xA68C,5},
    {0xA68D,0xA68D,3},
    {0xA68E,0xA68E,5},
    {0xA68F,0xA68F,3},
    {0xA690,0xA690,5},
    {0xA691,0xA691,3},
    {0xA692,0xA692,5},
    {0xA693,0xA693,3},
    {0xA694,0xA694,5},
    {0xA695,0xA695,3},
    {0xA696,0xA696,5},
    {0xA697,0xA697,3},
    {0xA698,0xA698,5},
    {0xA699,0xA699,3},
    {0xA69A,0xA69A,5},
    {0xA69B,0xA69D,3},
    {0xA6A0,0xA6E5,1},
    {0xA6E6,0xA6EF,64},
    {0xA717,0xA71F,1},
    {0xA722,0xA722,5},
    {0xA723,0xA723,3},
    {0xA724,0xA724,5},
    {0xA725,0xA725,3},
    {0xA726,0xA726,5},
    {0xA727,0xA727,3},
    {0xA728,0xA728,5},
    {0xA729,0xA729,3},
    {0xA72A,0xA72A,5},
    {0xA72B,0xA72B,3},
    {0xA72C,0xA72C,5},
    {0xA72D,0xA72D,3},
    {0xA72E,0xA72E,5},
    {0xA72F,0xA731,3},
    {0xA732,0xA732,5},
    {0xA733,0xA733,3},
    {0xA734,0xA734,5},
    {0xA735,0xA735,3},
    {0xA736,0xA736,5},
    {0xA737,0xA737,3},
    {0xA738,0xA738,5},
    {0xA739,0xA739,3},
    {0xA73A,0xA73A,5},
    {0xA73B,0xA73B,3},
    {0xA73C,0xA73C,5},
    {0xA73D,0xA73D,3},
    {0xA73E,0xA73E,5},
    {0xA73F,0xA73F,3},
    {0xA740,0xA740,5},
    {0xA741,0xA741,3},
    {0xA742,0xA742,5},
    {0xA743,0xA743,3},
    {0xA744,0xA744,5},
    {0xA745,0xA745,3},
    {0xA746,0xA746,5},
    {0xA747,0xA747,3},
    {0xA748,0xA748,5},
    {0xA749,0xA749,3},
    {0xA74A,0xA74A,5},
    {0xA74B,0xA74B,3},
    {0xA74C,0xA74C,5},
    {0xA74D,0xA74D,3},
    {0xA74E,0xA74E,5},
    {0xA74F,0xA74F,3},
    {0xA750,0xA750,5},
    {0xA751,0xA751,3},
    {0xA752,0xA752,5},
    {0xA753,0xA753,3},
    {0xA754,0xA754,5},
    {0xA755,0xA755,3},
    {0xA756,0xA756,5},
    {0xA757,0xA757,3},
    {0xA758,0xA758,5},
    {0xA759,0xA759,3},
    {0xA75A,0xA75A,5},
    {0xA75B,0xA75B,3},
    {0xA75C,0xA75C,5},
    {0xA75D,0xA75D,3},
    {0xA75E,0xA75E,5},
    {0xA75F,0xA75F,3},
    {0xA760,0xA760,5},
    {0xA761,0xA761,3},
    {0xA762,0xA762,5},
    {0xA763,0xA763,3},
    {0xA764,0xA764,5},
    {0xA765,0xA765,3},
    {0xA766,0xA766,5},
    {0xA767,0xA767,3},
    {0xA768,0xA768,5},
    {0xA769,0xA769,3},
    {0xA76A,0xA76A,5},
    {0xA76B,0xA76B,3},
    {0xA76C,0xA76C,5},
    {0xA76D,0xA76D,3},
    {0xA76E,0xA76E,5},
    {0xA76F,0xA778,3},
    {0xA779,0xA779,5},
    {0xA77A,0xA77A,3},
    {0xA77B,0xA77B,5},
    {0xA77C,0xA77C,3},
    {0xA77D,0xA77E,5},
    {0xA77F,0xA77F,3},
    {0xA780,0xA780,5},
    {0xA781,0xA781,3},
    {0xA782,0xA782,5},
    {0xA783,0xA783,3},
    {0xA784,0xA784,5},
    {0xA785,0xA785,3},
    {0xA786,0xA786,5},
    {0xA787,0xA787,3},
    {0xA788,0xA788,1},
    {0xA78B,0xA78B,5},
    {0xA78C,0xA78C,3},
    {0xA78D,0xA78D,5},
    {0xA78E,0xA78E,3},
    {0xA78F,0xA78F,1},
    {0xA790,0xA790,5},
    {0xA791,0xA791,3},
    {0xA792,0xA792,5},
    {0xA793,0xA795,3},
    {0xA796,0xA796,5},
    {0xA797,0xA797,3},
    {0xA798,0xA798,5},
    {0xA799,0xA799,3},
    {0xA79A,0xA79A,5},
    {0xA79B,0xA79B,3},
    {0xA79C,0xA79C,5},
    {0xA79D,0xA79D,3},
    {0xA79E,0xA79E,5},
    {0xA79F,0xA79F,3},
    {0xA7A0,0xA7A0,5},
    {0xA7A1,0xA7A1,3},
    {0xA7A2,0xA7A2,5},
    {0xA7A3,0xA7A3,3},
    {0xA7A4,0xA7A4,5},
    {0xA7A5,0xA7A5,3},
    {0xA7A6,0xA7A6,5},
    {0xA7A7,0xA7A7,3},
    {0xA7A8,0xA7A8,5},
    {0xA7A9,0xA7A9,3},
    {0xA7AA,0xA7AE,5},
    {0xA7AF,0xA7AF,3},
    {0xA7B0,0xA7B4,5},
    {0xA7B5,0xA7B5,3},
    {0xA7B6,0xA7B6,5},
    {0xA7B7,0xA7B7,3},
    {0xA7B8,0xA7B8,5},
    {0xA7B9,0xA7B9,3},
    {0xA7BA,0xA7BA,5},
    {0xA7BB,0xA7BB,3},
    {0xA7BC,0xA7BC,5},
    {0xA7BD,0xA7BD,3},
    {0xA7BE,0xA7BE,5},
    {0xA7BF,0xA7BF,3},
    {0xA7C0,0xA7C0,5},
    {0xA7C1,0xA7C1,3},
    {0xA7C2,0xA7C2,5},
    {0xA7C3,0xA7C3,3},
    {0xA7C4,0xA7C7,5},
    {0xA7C8,0xA7C8,3},
    {0xA7C9,0xA7C9,5},
    {0xA7CA,0xA7CA,3},
    {0xA7CB,0xA7CC,5},
    {0xA7CD,0xA7CD,3},
    {0xA7CE,0xA7CE,5},
    {0xA7CF,0xA7CF,3},
    {0xA7D0,0xA7D0,5},
    {0xA7D1,0xA7D1,3},
    {0xA7D2,0xA7D2,5},
    {0xA7D3,0xA7D3,3},
    {0xA7D4,0xA7D4,5},
    {0xA7D5,0xA7D5,3},
    {0xA7D6,0xA7D6,5},
    {0xA7D7,0xA7D7,3},
    {0xA7D8,0xA7D8,5},
    {0xA7D9,0xA7D9,3},
    {0xA7DA,0xA7DA,5},
    {0xA7DB,0xA7DB,3},
    {0xA7DC,0xA7DC,5},
    {0xA7F1,0xA7F4,3},
    {0xA7F5,0xA7F5,5},
    {0xA7F6,0xA7F6,3},
    {0xA7F7,0xA7F7,1},
    {0xA7F8,0xA7FA,3},
    {0xA7FB,0xA801,1},
    {0xA803,0xA805,1},
    {0xA807,0xA80A,1},
    {0xA80C,0xA822,1},
    {0xA830,0xA835,64},
    {0xA840,0xA873,1},
    {0xA882,0xA8B3,1},
    {0xA8D0,0xA8D9,112},
    {0xA8F2,0xA8F7,1},
    {0xA8FB,0xA8FB,1},
    {0xA8FD,0xA8FE,1},
    {0xA900,0xA909,112},
    {0xA90A,0xA925,1},
    {0xA930,0xA946,1},
    {0xA960,0xA97C,1},
    {0xA984,0xA9B2,1},
    {0xA9CF,0xA9CF,1},
    {0xA9D0,0xA9D9,112},
    {0xA9E0,0xA9E4,1},
    {0xA9E6,0xA9EF,1},
    {0xA9F0,0xA9F9,112},
    {0xA9FA,0xA9FE,1},
    {0xAA00,0xAA28,1},
    {0xAA40,0xAA42,1},
    {0xAA44,0xAA4B,1},
    {0xAA50,0xAA59,112},
    {0xAA60,0xAA76,1},
    {0xAA7A,0xAA7A,1},
    {0xAA7E,0xAAAF,1},
    {0xAAB1,0xAAB1,1},
    {0xAAB5,0xAAB6,1},
    {0xAAB9,0xAABD,1},
    {0xAAC0,0xAAC0,1},
    {0xAAC2,0xAAC2,1},
    {0xAADB,0xAADD,1},
    {0xAAE0,0xAAEA,1},
    {0xAAF2,0xAAF4,1},
    {0xAB01,0xAB06,1},
    {0xAB09,0xAB0E,1},
    {0xAB11,0xAB16,1},
    {0xAB20,0xAB26,1},
    {0xAB28,0xAB2E,1},
    {0xAB30,0xAB5A,3},
    {0xAB5C,0xAB69,3},
    {0xAB70,0xABBF,3},
    {0xABC0,0xABE2,1},
    {0xABF0,0xABF9,112},
    {0xAC00,0xD7A3,1},
    {0xD7B0,0xD7C6,1},
    {0xD7CB,0xD7FB,1},
    {0xF900,0xF96A,1},
    {0xF96B,0xF96B,65},
    {0xF96C,0xF972,1},
    {0xF973,0xF973,65},
    {0xF974,0xF977,1},
    {0xF978,0xF978,65},
    {0xF979,0xF9B1,1},
    {0xF9B2,0xF9B2,65},
    {0xF9B3,0xF9D0,1},
    {0xF9D1,0xF9D1,65},
    {0xF9D2,0xF9D2,1},
    {0xF9D3,0xF9D3,65},
    {0xF9D4,0xF9FC,1},
    {0xF9FD,0xF9FD,65},
    {0xF9FE,0xFA6D,1},
    {0xFA70,0xFAD9,1},
    {0xFB00,0xFB06,3},
    {0xFB13,0xFB17,3},
    {0xFB1D,0xFB1D,1},
    {0xFB1F,0xFB28,1},
    {0xFB2A,0xFB36,1},
    {0xFB38,0xFB3C,1},
    {0xFB3E,0xFB3E,1},
    {0xFB40,0xFB41,1},
    {0xFB43,0xFB44,1},
    {0xFB46,0xFBB1,1},
    {0xFBD3,0xFD3D,1},
    {0xFD50,0xFD8F,1},
    {0xFD92,0xFDC7,1},
    {0xFDF0,0xFDFB,1},
    {0xFE70,0xFE74,1},
    {0xFE76,0xFEFC,1},
    {0xFF10,0xFF19,112},
    {0xFF21,0xFF3A,5},
    {0xFF41,0xFF5A,3},
    {0xFF66,0xFFBE,1},
    {0xFFC2,0xFFC7,1},
    {0xFFCA,0xFFCF,1},
    {0xFFD2,0xFFD7,1},
    {0xFFDA,0xFFDC,1},
    {0x10000,0x1000B,1},
    {0x1000D,0x10026,1},
    {0x10028,0x1003A,1},
    {0x1003C,0x1003D,1},
    {0x1003F,0x1004D,1},
    {0x10050,0x1005D,1},
    {0x10080,0x100FA,1},
    {0x10107,0x10133,64},
    {0x10140,0x10178,64},
    {0x1018A,0x1018B,64},
    {0x10280,0x1029C,1},
    {0x102A0,0x102D0,1},
    {0x102E1,0x102FB,64},
    {0x10300,0x1031F,1},
    {0x10320,0x10323,64},
    {0x1032D,0x10340,1},
    {0x10341,0x10341,64},
    {0x10342,0x10349,1},
    {0x1034A,0x1034A,64},
    {0x10350,0x10375,1},
    {0x10380,0x1039D,1},
    {0x103A0,0x103C3,1},
    {0x103C8,0x103CF,1},
    {0x103D1,0x103D5,64},
    {0x10400,0x10427,5},
    {0x10428,0x1044F,3},
    {0x10450,0x1049D,1},
    {0x104A0,0x104A9,112},
    {0x104B0,0x104D3,5},
    {0x104D8,0x104FB,3},
    {0x10500,0x10527,1},
    {0x10530,0x10563,1},
    {0x10570,0x1057A,5},
    {0x1057C,0x1058A,5},
    {0x1058C,0x10592,5},
    {0x10594,0x10595,5},
    {0x10597,0x105A1,3},
    {0x105A3,0x105B1,3},
    {0x105B3,0x105B9,3},
    {0x105BB,0x105BC,3},
    {0x105C0,0x105F3,1},
    {0x10600,0x10736,1},
    {0x10740,0x10755,1},
    {0x10760,0x10767,1},
    {0x10780,0x10780,3},
    {0x10781,0x10782,1},
    {0x10783,0x10785,3},
    {0x10787,0x107B0,3},
    {0x107B2,0x107BA,3},
    {0x10800,0x10805,1},
    {0x10808,0x10808,1},
    {0x1080A,0x10835,1},
    {0x10837,0x10838,1},
    {0x1083C,0x1083C,1},
    {0x1083F,0x10855,1},
    {0x10858,0x1085F,64},
    {0x10860,0x10876,1},
    {0x10879,0x1087F,64},
    {0x10880,0x1089E,1},
    {0x108A7,0x108AF,64},
    {0x108E0,0x108F2,1},
    {0x108F4,0x108F5,1},
    {0x108FB,0x108FF,64},
    {0x10900,0x10915,1},
    {0x10916,0x1091B,64},
    {0x10920,0x10939,1},
    {0x10940,0x10959,1},
    {0x10980,0x109B7,1},
    {0x109BC,0x109BD,64},
    {0x109BE,0x109BF,1},
    {0x109C0,0x109CF,64},
    {0x109D2,0x109FF,64},
    {0x10A00,0x10A00,1},
    {0x10A10,0x10A13,1},
    {0x10A15,0x10A17,1},
    {0x10A19,0x10A35,1},
    {0x10A40,0x10A43,96},
    {0x10A44,0x10A48,64},
    {0x10A60,0x10A7C,1},
    {0x10A7D,0x10A7E,64},
    {0x10A80,0x10A9C,1},
    {0x10A9D,0x10A9F,64},
    {0x10AC0,0x10AC7,1},
    {0x10AC9,0x10AE4,1},
    {0x10AEB,0x10AEF,64},
    {0x10B00,0x10B35,1},
    {0x10B40,0x10B55,1},
    {0x10B58,0x10B5F,64},
    {0x10B60,0x10B72,1},
    {0x10B78,0x10B7F,64},
    {0x10B80,0x10B91,1},
    {0x10BA9,0x10BAF,64},
    {0x10C00,0x10C48,1},
    {0x10C80,0x10CB2,5},
    {0x10CC0,0x10CF2,3},
    {0x10CFA,0x10CFF,64},
    {0x10D00,0x10D23,1},
    {0x10D30,0x10D39,112},
    {0x10D40,0x10D49,112},
    {0x10D4A,0x10D4F,1},
    {0x10D50,0x10D65,5},
    {0x10D6F,0x10D6F,1},
    {0x10D70,0x10D85,3},
    {0x10E60,0x10E68,96},
    {0x10E69,0x10E7E,64},
    {0x10E80,0x10EA9,1},
    {0x10EB0,0x10EB1,1},
    {0x10EC2,0x10EC7,1},
    {0x10F00,0x10F1C,1},
    {0x10F1D,0x10F26,64},
    {0x10F27,0x10F27,1},
    {0x10F30,0x10F45,1},
    {0x10F51,0x10F54,64},
    {0x10F70,0x10F81,1},
    {0x10FB0,0x10FC4,1},
    {0x10FC5,0x10FCB,64},
    {0x10FE0,0x10FF6,1},
    {0x11003,0x11037,1},
    {0x11052,0x1105A,96},
    {0x1105B,0x11065,64},
    {0x11066,0x1106F,112},
    {0x11071,0x11072,1},
    {0x11075,0x11075,1},
    {0x11083,0x110AF,1},
    {0x110D0,0x110E8,1},
    {0x110F0,0x110F9,112},
    {0x11103,0x11126,1},
    {0x11136,0x1113F,112},
    {0x11144,0x11144,1},
    {0x11147,0x11147,1},
    {0x11150,0x11172,1},
    {0x11176,0x11176,1},
    {0x11183,0x111B2,1},
    {0x111C1,0x111C4,1},
    {0x111D0,0x111D9,112},
    {0x111DA,0x111DA,1},
    {0x111DC,0x111DC,1},
    {0x111E1,0x111F4,64},
    {0x11200,0x11211,1},
    {0x11213,0x1122B,1},
    {0x1123F,0x11240,1},
    {0x11280,0x11286,1},
    {0x11288,0x11288,1},
    {0x1128A,0x1128D,1},
    {0x1128F,0x1129D,1},
    {0x1129F,0x112A8,1},
    {0x112B0,0x112DE,1},
    {0x112F0,0x112F9,112},
    {0x11305,0x1130C,1},
    {0x1130F,0x11310,1},
    {0x11313,0x11328,1},
    {0x1132A,0x11330,1},
    {0x11332,0x11333,1},
    {0x11335,0x11339,1},
    {0x1133D,0x1133D,1},
    {0x11350,0x11350,1},
    {0x1135D,0x11361,1},
    {0x11380,0x11389,1},
    {0x1138B,0x1138B,1},
    {0x1138E,0x1138E,1},
    {0x11390,0x113B5,1},
    {0x113B7,0x113B7,1},
    {0x113D1,0x113D1,1},
    {0x113D3,0x113D3,1},
    {0x11400,0x11434,1},
    {0x11447,0x1144A,1},
    {0x11450,0x11459,112},
    {0x1145F,0x11461,1},
    {0x11480,0x114AF,1},
    {0x114C4,0x114C5,1},
    {0x114C7,0x114C7,1},
    {0x114D0,0x114D9,112},
    {0x11580,0x115AE,1},
    {0x115D8,0x115DB,1},
    {0x11600,0x1162F,1},
    {0x11644,0x11644,1},
    {0x11650,0x11659,112},
    {0x11680,0x116AA,1},
    {0x116B8,0x116B8,1},
    {0x116C0,0x116C9,112},
    {0x116D0,0x116E3,112},
    {0x11700,0x1171A,1},
    {0x11730,0x11739,112},
    {0x1173A,0x1173B,64},
    {0x11740,0x11746,1},
    {0x11800,0x1182B,1},
    {0x118A0,0x118BF,5},
    {0x118C0,0x118DF,3},
    {0x118E0,0x118E9,112},
    {0x118EA,0x118F2,64},
    {0x118FF,0x11906,1},
    {0x11909,0x11909,1},
    {0x1190C,0x11913,1},
    {0x11915,0x11916,1},
    {0x11918,0x1192F,1},
    {0x1193F,0x1193F,1},
    {0x11941,0x11941,1},
    {0x11950,0x11959,112},
    {0x119A0,0x119A7,1},
    {0x119AA,0x119D0,1},
    {0x119E1,0x119E1,1},
    {0x119E3,0x119E3,1},
    {0x11A00,0x11A00,1},
    {0x11A0B,0x11A32,1},
    {0x11A3A,0x11A3A,1},
    {0x11A50,0x11A50,1},
    {0x11A5C,0x11A89,1},
    {0x11A9D,0x11A9D,1},
    {0x11AB0,0x11AF8,1},
    {0x11BC0,0x11BE0,1},
    {0x11BF0,0x11BF9,112},
    {0x11C00,0x11C08,1},
    {0x11C0A,0x11C2E,1},
    {0x11C40,0x11C40,1},
    {0x11C50,0x11C59,112},
    {0x11C5A,0x11C6C,64},
    {0x11C72,0x11C8F,1},
    {0x11D00,0x11D06,1},
    {0x11D08,0x11D09,1},
    {0x11D0B,0x11D30,1},
    {0x11D46,0x11D46,1},
    {0x11D50,0x11D59,112},
    {0x11D60,0x11D65,1},
    {0x11D67,0x11D68,1},
    {0x11D6A,0x11D89,1},
    {0x11D98,0x11D98,1},
    {0x11DA0,0x11DA9,112},
    {0x11DB0,0x11DDB,1},
    {0x11DE0,0x11DE9,112},
    {0x11EE0,0x11EF2,1},
    {0x11F02,0x11F02,1},
    {0x11F04,0x11F10,1},
    {0x11F12,0x11F33,1},
    {0x11F50,0x11F59,112},
    {0x11FB0,0x11FB0,1},
    {0x11FC0,0x11FD4,64},
    {0x12000,0x12037,1},
    {0x12038,0x12039,65},
    {0x1203A,0x12078,1},
    {0x12079,0x12079,65},
    {0x1207A,0x12225,1},
    {0x12226,0x12226,65},
    {0x12227,0x1222A,1},
    {0x1222B,0x1222B,65},
    {0x1222C,0x1230A,1},
    {0x1230B,0x1230B,65},
    {0x1230C,0x1230C,1},
    {0x1230D,0x1230D,65},
    {0x1230E,0x12398,1},
    {0x12399,0x12399,65},
    {0x12400,0x1246E,64},
    {0x12480,0x12543,1},
    {0x12F90,0x12FF0,1},
    {0x13000,0x1342F,1},
    {0x13441,0x13446,1},
    {0x13460,0x143FA,1},
    {0x14400,0x14646,1},
    {0x16100,0x1611D,1},
    {0x16130,0x16139,112},
    {0x16800,0x16A38,1},
    {0x16A40,0x16A5E,1},
    {0x16A60,0x16A69,112},
    {0x16A70,0x16ABE,1},
    {0x16AC0,0x16AC9,112},
    {0x16AD0,0x16AED,1},
    {0x16B00,0x16B2F,1},
    {0x16B40,0x16B43,1},
    {0x16B50,0x16B59,112},
    {0x16B5B,0x16B61,64},
    {0x16B63,0x16B77,1},
    {0x16B7D,0x16B8F,1},
    {0x16D40,0x16D6C,1},
    {0x16D70,0x16D79,112},
    {0x16E40,0x16E5F,5},
    {0x16E60,0x16E7F,3},
    {0x16E80,0x16E96,64},
    {0x16EA0,0x16EB8,5},
    {0x16EBB,0x16ED3,3},
    {0x16F00,0x16F4A,1},
    {0x16F50,0x16F50,1},
    {0x16F93,0x16F9F,1},
    {0x16FE0,0x16FE1,1},
    {0x16FE3,0x16FE3,1},
    {0x16FF2,0x16FF3,1},
    {0x16FF4,0x16FF6,64},
    {0x17000,0x18CD5,1},
    {0x18CFF,0x18D1E,1},
    {0x18D80,0x18DF2,1},
    {0x1AFF0,0x1AFF3,1},
    {0x1AFF5,0x1AFFB,1},
    {0x1AFFD,0x1AFFE,1},
    {0x1B000,0x1B122,1},
    {0x1B132,0x1B132,1},
    {0x1B150,0x1B152,1},
    {0x1B155,0x1B155,1},
    {0x1B164,0x1B167,1},
    {0x1B170,0x1B2FB,1},
    {0x1BC00,0x1BC6A,1},
    {0x1BC70,0x1BC7C,1},
    {0x1BC80,0x1BC88,1},
    {0x1BC90,0x1BC99,1},
    {0x1CCF0,0x1CCF9,112},
    {0x1D2C0,0x1D2D3,64},
    {0x1D2E0,0x1D2F3,64},
    {0x1D360,0x1D378,64},
    {0x1D400,0x1D419,5},
    {0x1D41A,0x1D433,3},
    {0x1D434,0x1D44D,5},
    {0x1D44E,0x1D454,3},
    {0x1D456,0x1D467,3},
    {0x1D468,0x1D481,5},
    {0x1D482,0x1D49B,3},
    {0x1D49C,0x1D49C,5},
    {0x1D49E,0x1D49F,5},
    {0x1D4A2,0x1D4A2,5},
    {0x1D4A5,0x1D4A6,5},
    {0x1D4A9,0x1D4AC,5},
    {0x1D4AE,0x1D4B5,5},
    {0x1D4B6,0x1D4B9,3},
    {0x1D4BB,0x1D4BB,3},
    {0x1D4BD,0x1D4C3,3},
    {0x1D4C5,0x1D4CF,3},
    {0x1D4D0,0x1D4E9,5},
    {0x1D4EA,0x1D503,3},
    {0x1D504,0x1D505,5},
    {0x1D507,0x1D50A,5},
    {0x1D50D,0x1D514,5},
    {0x1D516,0x1D51C,5},
    {0x1D51E,0x1D537,3},
    {0x1D538,0x1D539,5},
    {0x1D53B,0x1D53E,5},
    {0x1D540,0x1D544,5},
    {0x1D546,0x1D546,5},
    {0x1D54A,0x1D550,5},
    {0x1D552,0x1D56B,3},
    {0x1D56C,0x1D585,5},
    {0x1D586,0x1D59F,3},
    {0x1D5A0,0x1D5B9,5},
    {0x1D5BA,0x1D5D3,3},
    {0x1D5D4,0x1D5ED,5},
    {0x1D5EE,0x1D607,3},
    {0x1D608,0x1D621,5},
    {0x1D622,0x1D63B,3},
    {0x1D63C,0x1D655,5},
    {0x1D656,0x1D66F,3},
    {0x1D670,0x1D689,5},
    {0x1D68A,0x1D6A5,3},
    {0x1D6A8,0x1D6C0,5},
    {0x1D6C2,0x1D6DA,3},
    {0x1D6DC,0x1D6E1,3},
    {0x1D6E2,0x1D6FA,5},
    {0x1D6FC,0x1D714,3},
    {0x1D716,0x1D71B,3},
    {0x1D71C,0x1D734,5},
    {0x1D736,0x1D74E,3},
    {0x1D750,0x1D755,3},
    {0x1D756,0x1D76E,5},
    {0x1D770,0x1D788,3},
    {0x1D78A,0x1D78F,3},
    {0x1D790,0x1D7A8,5},
    {0x1D7AA,0x1D7C2,3},
    {0x1D7C4,0x1D7C9,3},
    {0x1D7CA,0x1D7CA,5},
    {0x1D7CB,0x1D7CB,3},
    {0x1D7CE,0x1D7FF,112},
    {0x1DF00,0x1DF09,3},
    {0x1DF0A,0x1DF0A,1},
    {0x1DF0B,0x1DF1E,3},
    {0x1DF25,0x1DF2A,3},
    {0x1E030,0x1E06D,3},
    {0x1E100,0x1E12C,1},
    {0x1E137,0x1E13D,1},
    {0x1E140,0x1E149,112},
    {0x1E14E,0x1E14E,1},
    {0x1E290,0x1E2AD,1},
    {0x1E2C0,0x1E2EB,1},
    {0x1E2F0,0x1E2F9,112},
    {0x1E4D0,0x1E4EB,1},
    {0x1E4F0,0x1E4F9,112},
    {0x1E5D0,0x1E5ED,1},
    {0x1E5F0,0x1E5F0,1},
    {0x1E5F1,0x1E5FA,112},
    {0x1E6C0,0x1E6DE,1},
    {0x1E6E0,0x1E6E2,1},
    {0x1E6E4,0x1E6E5,1},
    {0x1E6E7,0x1E6ED,1},
    {0x1E6F0,0x1E6F4,1},
    {0x1E6FE,0x1E6FF,1},
    {0x1E7E0,0x1E7E6,1},
    {0x1E7E8,0x1E7EB,1},
    {0x1E7ED,0x1E7EE,1},
    {0x1E7F0,0x1E7FE,1},
    {0x1E800,0x1E8C4,1},
    {0x1E8C7,0x1E8CF,64},
    {0x1E900,0x1E921,5},
    {0x1E922,0x1E943,3},
    {0x1E94B,0x1E94B,1},
    {0x1E950,0x1E959,112},
    {0x1EC71,0x1ECAB,64},
    {0x1ECAD,0x1ECAF,64},
    {0x1ECB1,0x1ECB4,64},
    {0x1ED01,0x1ED2D,64},
    {0x1ED2F,0x1ED3D,64},
    {0x1EE00,0x1EE03,1},
    {0x1EE05,0x1EE1F,1},
    {0x1EE21,0x1EE22,1},
    {0x1EE24,0x1EE24,1},
    {0x1EE27,0x1EE27,1},
    {0x1EE29,0x1EE32,1},
    {0x1EE34,0x1EE37,1},
    {0x1EE39,0x1EE39,1},
    {0x1EE3B,0x1EE3B,1},
    {0x1EE42,0x1EE42,1},
    {0x1EE47,0x1EE47,1},
    {0x1EE49,0x1EE49,1},
    {0x1EE4B,0x1EE4B,1},
    {0x1EE4D,0x1EE4F,1},
    {0x1EE51,0x1EE52,1},
    {0x1EE54,0x1EE54,1},
    {0x1EE57,0x1EE57,1},
    {0x1EE59,0x1EE59,1},
    {0x1EE5B,0x1EE5B,1},
    {0x1EE5D,0x1EE5D,1},
    {0x1EE5F,0x1EE5F,1},
    {0x1EE61,0x1EE62,1},
    {0x1EE64,0x1EE64,1},
    {0x1EE67,0x1EE6A,1},
    {0x1EE6C,0x1EE72,1},
    {0x1EE74,0x1EE77,1},
    {0x1EE79,0x1EE7C,1},
    {0x1EE7E,0x1EE7E,1},
    {0x1EE80,0x1EE89,1},
    {0x1EE8B,0x1EE9B,1},
    {0x1EEA1,0x1EEA3,1},
    {0x1EEA5,0x1EEA9,1},
    {0x1EEAB,0x1EEBB,1},
    {0x1F100,0x1F10A,96},
    {0x1F10B,0x1F10C,64},
    {0x1F130,0x1F149,4},
    {0x1F150,0x1F169,4},
    {0x1F170,0x1F189,4},
    {0x1FBF0,0x1FBF9,112},
    {0x20000,0x20000,1},
    {0x20001,0x20001,65},
    {0x20002,0x20063,1},
    {0x20064,0x20064,65},
    {0x20065,0x200E1,1},
    {0x200E2,0x200E2,65},
    {0x200E3,0x20120,1},
    {0x20121,0x20121,65},
    {0x20122,0x20929,1},
    {0x2092A,0x2092A,65},
    {0x2092B,0x20982,1},
    {0x20983,0x20983,65},
    {0x20984,0x2098B,1},
    {0x2098C,0x2098C,65},
    {0x2098D,0x2099B,1},
    {0x2099C,0x2099C,65},
    {0x2099D,0x20AE9,1},
    {0x20AEA,0x20AEA,65},
    {0x20AEB,0x20AFC,1},
    {0x20AFD,0x20AFD,65},
    {0x20AFE,0x20B18,1},
    {0x20B19,0x20B19,65},
    {0x20B1A,0x2238F,1},
    {0x22390,0x22390,65},
    {0x22391,0x22997,1},
    {0x22998,0x22998,65},
    {0x22999,0x23B1A,1},
    {0x23B1B,0x23B1B,65},
    {0x23B1C,0x2626C,1},
    {0x2626D,0x2626D,65},
    {0x2626E,0x2A6DF,1},
    {0x2A700,0x2B81D,1},
    {0x2B820,0x2CEAD,1},
    {0x2CEB0,0x2EBE0,1},
    {0x2EBF0,0x2EE5D,1},
    {0x2F800,0x2F88F,1},
    {0x2F890,0x2F890,65},
    {0x2F891,0x2FA1D,1},
    {0x30000,0x3134A,1},
    {0x31350,0x33479,1},
};

static unsigned int fython_unicode_mask(uint32_t ch) {
    size_t low = 0;
    size_t high = sizeof(fython_unicode_ranges) / sizeof(fython_unicode_ranges[0]);
    while (low < high) {
        size_t middle = low + (high - low) / 2;
        const FythonUnicodeRange *range = &fython_unicode_ranges[middle];
        if (ch < range->first) {
            high = middle;
        } else if (ch > range->last) {
            low = middle + 1;
        } else {
            return range->mask;
        }
    }
    return 0;
}

int _PyUnicode_IsAlpha(uint32_t ch) {
    return (fython_unicode_mask(ch) & 1u) != 0;
}
int _PyUnicode_IsLowercase(uint32_t ch) {
    return (fython_unicode_mask(ch) & 2u) != 0;
}
int _PyUnicode_IsUppercase(uint32_t ch) {
    return (fython_unicode_mask(ch) & 4u) != 0;
}
int _PyUnicode_IsTitlecase(uint32_t ch) {
    return (fython_unicode_mask(ch) & 8u) != 0;
}
int _PyUnicode_IsDecimalDigit(uint32_t ch) {
    return (fython_unicode_mask(ch) & 16u) != 0;
}
int _PyUnicode_IsDigit(uint32_t ch) {
    return (fython_unicode_mask(ch) & 32u) != 0;
}
int _PyUnicode_IsNumeric(uint32_t ch) {
    return (fython_unicode_mask(ch) & 64u) != 0;
}

static intptr_t fython_hash_pointer(const void *ptr) {
    uintptr_t value = (uintptr_t)ptr;
    value = (value >> 4) | (value << (8 * sizeof(uintptr_t) - 4));
    intptr_t result = (intptr_t)value;
    return result == -1 ? -2 : result;
}

intptr_t _Py_HashDouble(PyObject *instance, double value) {
    const uint64_t modulus = ((uint64_t)1 << 61) - 1;
    if (isnan(value)) return fython_hash_pointer(instance);
    if (isinf(value)) return signbit(value) ? -314159 : 314159;
    int sign = 1;
    if (value < 0) {
        sign = -1;
        value = -value;
    }
    if (value == 0) return 0;
    int exponent = 0;
    double fraction = frexp(value, &exponent);
    uint64_t hash = 0;
    while (fraction != 0) {
        hash = ((hash << 28) & modulus) | (hash >> (61 - 28));
        fraction *= 268435456.0;
        exponent -= 28;
        uint64_t digit = (uint64_t)fraction;
        fraction -= (double)digit;
        hash += digit;
        if (hash >= modulus) hash -= modulus;
    }
    if (exponent >= 0) {
        exponent %= 61;
    } else {
        exponent = 60 - ((-1 - exponent) % 61);
    }
    hash = ((hash << exponent) & modulus) | (hash >> (61 - exponent));
    intptr_t result = (intptr_t)hash * sign;
    return result == -1 ? -2 : result;
}

PyObject *PyContextVar_New(const char *name, PyObject *default_value) {
    if (!dispatch[272]) return NULL;
    return ((PyObject *(*)(const char *, PyObject *))dispatch[272])(name, default_value);
}

int PyContextVar_Get(PyObject *var, PyObject *default_value, PyObject **value) {
    if (!dispatch[273]) return -1;
    return ((int (*)(PyObject *, PyObject *, PyObject **))dispatch[273])(var, default_value, value);
}

PyObject *PyContextVar_Set(PyObject *var, PyObject *value) {
    if (!dispatch[274]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *))dispatch[274])(var, value);
}

PyObject *PyVectorcall_Call(PyObject *callable, PyObject *tuple, PyObject *dict) {
    if (!dispatch[275]) return NULL;
    return ((PyObject *(*)(PyObject *, PyObject *, PyObject *))dispatch[275])(callable, tuple, dict);
}

int PyUnstable_Object_IsUniqueReferencedTemporary(PyObject *op) {
    if (!dispatch[276]) return 0;
    return ((int (*)(PyObject *))dispatch[276])(op);
}

// --- Zero-slot Unicode helpers (CPython 3.15.3 semantics) ---
// PyUnicode_FromWideChar: macOS wchar_t is 4-byte UTF-32, matching
// PyUnicode_FromKindAndData's 4-byte kind. A NULL buffer with size 0 yields the
// empty string; a NULL buffer with nonzero size is a SystemError.
PyObject *PyUnicode_FromWideChar(const wchar_t *w, Py_ssize_t size) {
    if (w == NULL) {
        if (size == 0) return PyUnicode_FromStringAndSize("", 0);
        PyErr_SetString(PyExc_SystemError,
                        "PyUnicode_FromWideChar() called with NULL pointer");
        return NULL;
    }
    if (size == 0) return PyUnicode_FromStringAndSize("", 0);
    if (size < 0) size = (Py_ssize_t)wcslen(w);
    if (size == 0) return PyUnicode_FromStringAndSize("", 0);
    return PyUnicode_FromKindAndData(4, (const void *)w, size);
}

// PyUnicode_FSConverter: ParseTuple O& converter. Bytes are returned as-is
// with a new reference; other objects go through os.fspath and are encoded to
// the filesystem encoding (bytes). Embedded NUL bytes are rejected. On success
// an owned PyObject* is stored in *(PyObject **)addr.
int PyUnicode_FSConverter(PyObject *arg, void *addr) {
    if (arg == NULL) {
        PyErr_SetString(PyExc_TypeError, "FSConverter: cannot be converted");
        return 0;
    }
    PyObject *output = NULL;
    int is_bytes = PyObject_IsInstance(arg, (PyObject *)&PyBytes_Type);
    if (is_bytes < 0) return 0;
    if (is_bytes) {
        Py_IncRef(arg);
        output = arg;
    } else {
        PyObject *path = PyOS_FSPath(arg);
        if (path == NULL) return 0;
        int path_is_bytes = PyObject_IsInstance(path, (PyObject *)&PyBytes_Type);
        if (path_is_bytes < 0) {
            Py_DecRef(path);
            return 0;
        }
        if (path_is_bytes) {
            output = path;
        } else {
            output = PyUnicode_EncodeFSDefault(path);
            Py_DecRef(path);
            if (output == NULL) return 0;
        }
    }
    int out_is_bytes = PyObject_IsInstance(output, (PyObject *)&PyBytes_Type);
    if (out_is_bytes < 0) {
        Py_DecRef(output);
        return 0;
    }
    if (!out_is_bytes) {
        PyErr_SetString(PyExc_TypeError, "FSConverter: cannot be converted");
        Py_DecRef(output);
        return 0;
    }
    char *data = NULL;
    Py_ssize_t len = 0;
    if (PyBytes_AsStringAndSize(output, &data, &len) < 0) {
        Py_DecRef(output);
        return 0;
    }
    if (len > 0 && memchr(data, '\0', (size_t)len) != NULL) {
        PyErr_SetString(PyExc_ValueError, "embedded null byte");
        Py_DecRef(output);
        return 0;
    }
    *(PyObject **)addr = output;
    return 1;
}

// --- Zero-slot C-API helpers (no dispatch table slots added) ---

int PyContextVar_Reset(PyObject *var, PyObject *token) {
    if (!var || !token) {
        PyErr_SetString(PyExc_TypeError, "PyContextVar_Reset called with NULL argument");
        return -1;
    }
    PyObject *res = PyObject_CallMethod(var, "reset", "O", token);
    if (!res) {
        return -1;
    }
    _Py_DecRef(res);
    return 0;
}

PyObject *PyErr_GetHandledException(void) {
    PyObject *exc = _fython_dummy_exc_state.exc_value;
    if (!exc) return NULL;
    _Py_IncRef(exc);
    return exc;
}

void PyErr_SetHandledException(PyObject *exc) {
    PyObject *old = _fython_dummy_exc_state.exc_value;
    if (exc == (PyObject *)&_Py_NoneStruct) exc = NULL;
    if (exc) _Py_IncRef(exc);
    _fython_dummy_exc_state.exc_value = exc;
    if (old) _Py_DecRef(old);
}

typedef struct {
    int slot;
    void *value;
} _fython_mod_def_slot;

static _fython_mod_def_slot *_fython_moduledef_slots(PyModuleDef *def) {
    // Matches pyModDefSlotsOff = 72 in pkg/capi/helpers.go.
    return *(_fython_mod_def_slot **)((char *)def + 72);
}

int PyModule_ExecDef(PyObject *module, PyModuleDef *def) {
    if (!module || !def) {
        PyErr_SetString(PyExc_SystemError, "PyModule_ExecDef called with NULL argument");
        return -1;
    }
    _fython_mod_def_slot *slots = _fython_moduledef_slots(def);
    if (!slots) return 0;
    for (_fython_mod_def_slot *s = slots; s->slot != 0; s++) {
        if (s->slot == 2 || s->slot == 85) {
            int (*exec_fn)(PyObject *) = (int (*)(PyObject *))s->value;
            if (!exec_fn) continue;
            if (exec_fn(module) != 0 || PyErr_Occurred()) {
                return -1;
            }
        }
    }
    return 0;
}

PyObject *PyModule_FromDefAndSpec2(PyModuleDef *def, PyObject *spec, int module_api_version) {
    if (!def) {
        PyErr_SetString(PyExc_SystemError, "PyModule_FromDefAndSpec2 called with NULL def");
        return NULL;
    }
    _fython_mod_def_slot *slots = _fython_moduledef_slots(def);
    PyObject *(*create_fn)(PyObject *, PyModuleDef *) = NULL;
    if (slots) {
        for (_fython_mod_def_slot *s = slots; s->slot != 0; s++) {
            if (s->slot == 1 || s->slot == 84) {
                create_fn = (PyObject *(*)(PyObject *, PyModuleDef *))s->value;
                break;
            }
        }
    }
    PyObject *mod = NULL;
    if (create_fn) {
        mod = create_fn(spec, def);
        if (!mod) {
            if (!PyErr_Occurred()) {
                PyErr_SetString(PyExc_SystemError,
                    "Py_mod_create returned NULL without setting an exception");
            }
            return NULL;
        }
    } else {
        mod = PyModule_Create2(def, module_api_version);
        if (!mod) return NULL;
    }
    if (spec && spec != (PyObject *)&_Py_NoneStruct) {
        if (PyObject_SetAttrString(mod, "__spec__", spec) < 0) {
            _Py_DecRef(mod);
            return NULL;
        }
    }
    return mod;
}
