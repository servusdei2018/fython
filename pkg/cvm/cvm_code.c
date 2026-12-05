//go:build cvm && cgo

#include "cvm_val.h"

#include <stdlib.h>

CvmCodeObject *cvm_code_new(CvmVM *vm, const uint32_t *code, uint32_t code_len,
                            uint32_t consts_len, uint32_t varnames_len,
                            uint32_t exc_len, uint32_t line_len,
                            uint16_t num_locals, uint16_t num_params,
                            uint16_t max_stack, uint16_t first_lineno,
                            uint32_t co_flags, CvmValue name) {
    uint8_t cls = 0;
    CvmCodeObject *co = (CvmCodeObject *)cvm_raw_alloc(&vm->alloc, sizeof(CvmCodeObject), &cls);
    memset(co, 0, sizeof(*co));
    cvm_hdr_init(&co->hdr, CVM_OBJ_CODE, 0, cls, 0);

    co->code_len = code_len;
    co->consts_len = consts_len;
    co->varnames_len = varnames_len;
    co->exc_len = exc_len;
    co->line_len = line_len;
    co->num_locals = num_locals;
    co->num_params = num_params;
    co->max_stack = max_stack;
    co->first_lineno = first_lineno;
    co->co_flags = co_flags;
    co->name = name;
    cvm_incref(name);

    if (code_len > 0) {
        co->code = (uint32_t *)malloc((size_t)code_len * sizeof(uint32_t));
        if (!co->code) abort();
        memcpy(co->code, code, (size_t)code_len * sizeof(uint32_t));
    }
    if (consts_len > 0) {
        co->consts = (CvmValue *)malloc((size_t)consts_len * sizeof(CvmValue));
        if (!co->consts) abort();
        for (uint32_t i = 0; i < consts_len; i++) {
            co->consts[i] = CVM_NONE;
        }
    }
    if (varnames_len > 0) {
        co->varnames = (CvmValue *)malloc((size_t)varnames_len * sizeof(CvmValue));
        if (!co->varnames) abort();
        for (uint32_t i = 0; i < varnames_len; i++) {
            co->varnames[i] = CVM_NONE;
        }
    }
    if (exc_len > 0) {
        co->exc_table = (CvmExcEntry *)calloc(exc_len, sizeof(CvmExcEntry));
        if (!co->exc_table) abort();
    }
    if (line_len > 0) {
        co->line_table = (CvmLineSpan *)calloc(line_len, sizeof(CvmLineSpan));
        if (!co->line_table) abort();
    }
    return co;
}

void cvm_code_set_const(CvmVM *vm, CvmCodeObject *co, uint32_t idx, CvmValue v) {
    if (idx >= co->consts_len) return;
    CvmValue old = co->consts[idx];
    cvm_incref(v);
    co->consts[idx] = v;
    cvm_decref(vm, old);
}

void cvm_code_set_varname(CvmVM *vm, CvmCodeObject *co, uint32_t idx, CvmValue v) {
    if (idx >= co->varnames_len) return;
    CvmValue old = co->varnames[idx];
    cvm_incref(v);
    co->varnames[idx] = v;
    cvm_decref(vm, old);
}

void cvm_code_set_exc(CvmCodeObject *co, uint32_t idx, int32_t start_ip, int32_t end_ip,
                      int32_t target_ip, int32_t target_stack_depth, uint8_t push_lasti) {
    if (idx >= co->exc_len) return;
    co->exc_table[idx].start_ip = start_ip;
    co->exc_table[idx].end_ip = end_ip;
    co->exc_table[idx].target_ip = target_ip;
    co->exc_table[idx].target_stack_depth = target_stack_depth;
    co->exc_table[idx].push_lasti = push_lasti;
}

void cvm_code_set_line(CvmCodeObject *co, uint32_t idx, uint32_t start_ip, uint32_t end_ip,
                       uint32_t line, uint32_t col) {
    if (idx >= co->line_len) return;
    co->line_table[idx].start_ip = start_ip;
    co->line_table[idx].end_ip = end_ip;
    co->line_table[idx].line = line;
    co->line_table[idx].col = col;
}

void cvm_code_dealloc(CvmVM *vm, CvmCodeObject *co) {
    for (uint32_t i = 0; i < co->consts_len; i++) {
        cvm_decref(vm, co->consts[i]);
    }
    for (uint32_t i = 0; i < co->varnames_len; i++) {
        cvm_decref(vm, co->varnames[i]);
    }
    cvm_decref(vm, co->name);
    free(co->code);
    free(co->consts);
    free(co->varnames);
    free(co->exc_table);
    free(co->line_table);
    co->code = NULL;
    co->consts = NULL;
    co->varnames = NULL;
    co->exc_table = NULL;
    co->line_table = NULL;
}
