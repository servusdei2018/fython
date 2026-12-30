//go:build cgo

package capi

/*
#cgo linux LDFLAGS: -lm
#include <stdint.h>

typedef void *(*fython_fn_ptr0)(void);
typedef void *(*fython_fn_ptr1)(void *);
typedef void (*fython_fn_ptr1_void)(void *);
typedef int64_t (*fython_fn_ptr1_i64)(void *);
typedef int32_t (*fython_fn_ptr1_i32)(void *);
typedef void *(*fython_fn_ptr2)(void *, void *);
typedef int32_t (*fython_fn_ptr2_i32)(void *, void *);
typedef void *(*fython_fn_ptr2_i32_ptr)(void *, void *, int32_t);
typedef int32_t (*fython_fn_ptr2_i32_i32)(void *, void *, int32_t);
typedef void *(*fython_fn_ptr3)(void *, void *, void *);
typedef int32_t (*fython_fn_ptr3_i32)(void *, void *, void *);
typedef void *(*fython_fn_ptr_i64_ptr)(void *, int64_t);
typedef int32_t (*fython_fn_ptr_i64_ptr_i32)(void *, int64_t, void *);
typedef void *(*fython_fn_fastcall)(void *, void *, int64_t);
typedef void *(*fython_fn_fastcall_kw)(void *, void *, int64_t, void *);
typedef void *(*fython_fn_pep793_meth)(void *, void *, void *, int64_t, void *);

static inline void *fython_ccall_ptr0(uintptr_t fn) {
    return ((fython_fn_ptr0)fn)();
}
static inline void *fython_ccall_ptr1(uintptr_t fn, uintptr_t a) {
    return ((fython_fn_ptr1)fn)((void *)a);
}
static inline void fython_ccall_ptr1_void(uintptr_t fn, uintptr_t a) {
    ((fython_fn_ptr1_void)fn)((void *)a);
}
static inline int64_t fython_ccall_ptr1_i64(uintptr_t fn, uintptr_t a) {
    return ((fython_fn_ptr1_i64)fn)((void *)a);
}
static inline int32_t fython_ccall_ptr1_i32(uintptr_t fn, uintptr_t a) {
    return ((fython_fn_ptr1_i32)fn)((void *)a);
}
static inline void *fython_ccall_ptr2(uintptr_t fn, uintptr_t a, uintptr_t b) {
    return ((fython_fn_ptr2)fn)((void *)a, (void *)b);
}
static inline int32_t fython_ccall_ptr2_i32(uintptr_t fn, uintptr_t a, uintptr_t b) {
    return ((fython_fn_ptr2_i32)fn)((void *)a, (void *)b);
}
static inline void *fython_ccall_ptr2_i32_ptr(uintptr_t fn, uintptr_t a, uintptr_t b, int32_t op) {
    return ((fython_fn_ptr2_i32_ptr)fn)((void *)a, (void *)b, op);
}
static inline int32_t fython_ccall_ptr2_i32_i32(uintptr_t fn, uintptr_t a, uintptr_t b, int32_t f) {
    return ((fython_fn_ptr2_i32_i32)fn)((void *)a, (void *)b, f);
}
static inline void *fython_ccall_ptr3(uintptr_t fn, uintptr_t a, uintptr_t b, uintptr_t c) {
    return ((fython_fn_ptr3)fn)((void *)a, (void *)b, (void *)c);
}
static inline int32_t fython_ccall_ptr3_i32(uintptr_t fn, uintptr_t a, uintptr_t b, uintptr_t c) {
    return ((fython_fn_ptr3_i32)fn)((void *)a, (void *)b, (void *)c);
}
static inline void *fython_ccall_ptr_i64_ptr(uintptr_t fn, uintptr_t a, int64_t idx) {
    return ((fython_fn_ptr_i64_ptr)fn)((void *)a, idx);
}
static inline int32_t fython_ccall_ptr_i64_ptr_i32(uintptr_t fn, uintptr_t a, int64_t idx, uintptr_t v) {
    return ((fython_fn_ptr_i64_ptr_i32)fn)((void *)a, idx, (void *)v);
}
static inline void *fython_ccall_fastcall(uintptr_t fn, uintptr_t self, uintptr_t args, int64_t nargs) {
    return ((fython_fn_fastcall)fn)((void *)self, (void *)args, nargs);
}
static inline void *fython_ccall_fastcall_kw(uintptr_t fn, uintptr_t self, uintptr_t args, int64_t nargs, uintptr_t kwnames) {
    return ((fython_fn_fastcall_kw)fn)((void *)self, (void *)args, nargs, (void *)kwnames);
}
static inline void *fython_ccall_pep793_meth(uintptr_t fn, uintptr_t self, uintptr_t cls, uintptr_t args, int64_t nargs, uintptr_t kwnames) {
    return ((fython_fn_pep793_meth)fn)((void *)self, (void *)cls, (void *)args, nargs, (void *)kwnames);
}
*/
import "C"

import "unsafe"

const cgoCallbacksSupported = true

const hasDirectCgoCalls = true

func cCallUintptrPtr0(fn uintptr) unsafe.Pointer {
	return C.fython_ccall_ptr0(C.uintptr_t(fn))
}

func cCallUintptrPtr1Void(fn uintptr, a unsafe.Pointer) {
	C.fython_ccall_ptr1_void(C.uintptr_t(fn), C.uintptr_t(uintptr(a)))
}

func cCallPtr1(fn, a unsafe.Pointer) unsafe.Pointer {
	return C.fython_ccall_ptr1(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a)))
}

func cCallPtr1Void(fn, a unsafe.Pointer) {
	C.fython_ccall_ptr1_void(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a)))
}

func cCallPtr1I64(fn, a unsafe.Pointer) int64 {
	return int64(C.fython_ccall_ptr1_i64(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a))))
}

func cCallPtr1I32(fn, a unsafe.Pointer) int32 {
	return int32(C.fython_ccall_ptr1_i32(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a))))
}

func cCallPtr2(fn, a, b unsafe.Pointer) unsafe.Pointer {
	return C.fython_ccall_ptr2(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a)), C.uintptr_t(uintptr(b)))
}

func cCallPtr2I32(fn, a, b unsafe.Pointer) int32 {
	return int32(C.fython_ccall_ptr2_i32(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a)), C.uintptr_t(uintptr(b))))
}

func cCallPtr2I32RetPtr(fn, a, b unsafe.Pointer, op int32) unsafe.Pointer {
	return C.fython_ccall_ptr2_i32_ptr(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a)), C.uintptr_t(uintptr(b)), C.int32_t(op))
}

func cCallPtr2I32RetI32(fn, a, b unsafe.Pointer, f int32) int32 {
	return int32(C.fython_ccall_ptr2_i32_i32(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a)), C.uintptr_t(uintptr(b)), C.int32_t(f)))
}

func cCallPtr3(fn, a, b, c unsafe.Pointer) unsafe.Pointer {
	return C.fython_ccall_ptr3(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a)), C.uintptr_t(uintptr(b)), C.uintptr_t(uintptr(c)))
}

func cCallPtr3I32(fn, a, b, c unsafe.Pointer) int32 {
	return int32(C.fython_ccall_ptr3_i32(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a)), C.uintptr_t(uintptr(b)), C.uintptr_t(uintptr(c))))
}

func cCallPtrI64Ptr(fn, a unsafe.Pointer, idx int64) unsafe.Pointer {
	return C.fython_ccall_ptr_i64_ptr(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a)), C.int64_t(idx))
}

func cCallPtrI64PtrI32(fn, a unsafe.Pointer, idx int64, v unsafe.Pointer) int32 {
	return int32(C.fython_ccall_ptr_i64_ptr_i32(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(a)), C.int64_t(idx), C.uintptr_t(uintptr(v))))
}

func cCallFastCall(fn, self, args unsafe.Pointer, nargs int64) unsafe.Pointer {
	return C.fython_ccall_fastcall(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(self)), C.uintptr_t(uintptr(args)), C.int64_t(nargs))
}

func cCallFastCallKw(fn, self, args unsafe.Pointer, nargs int64, kwnames unsafe.Pointer) unsafe.Pointer {
	return C.fython_ccall_fastcall_kw(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(self)), C.uintptr_t(uintptr(args)), C.int64_t(nargs), C.uintptr_t(uintptr(kwnames)))
}

func cCallPEP793Meth(fn, self, cls, args unsafe.Pointer, nargs int64, kwnames unsafe.Pointer) unsafe.Pointer {
	return C.fython_ccall_pep793_meth(C.uintptr_t(uintptr(fn)), C.uintptr_t(uintptr(self)), C.uintptr_t(uintptr(cls)), C.uintptr_t(uintptr(args)), C.int64_t(nargs), C.uintptr_t(uintptr(kwnames)))
}
