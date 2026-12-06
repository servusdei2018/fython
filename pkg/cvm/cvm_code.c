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
    co->qualname = CVM_NONE;
    co->filename = CVM_NONE;
    co->varargs_idx = -1;
    co->varkw_idx = -1;
    co->pos_param_count = num_params;
    co->fast_call_ok = ((co_flags & (CVM_CO_VARARGS | CVM_CO_VARKEYWORDS | CVM_CO_GENERATOR |
                                     CVM_CO_COROUTINE | CVM_CO_ASYNC_GENERATOR)) == 0) ? 1U : 0U;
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

void cvm_code_set_metadata(CvmVM *vm, CvmCodeObject *co,
                           CvmValue filename, CvmValue qualname,
                           uint16_t posonly_argcount, uint16_t kwonly_argcount,
                           uint16_t pos_param_count,
                           uint16_t direct_capture_base, uint16_t direct_capture_count,
                           int16_t varargs_idx, int16_t varkw_idx,
                           uint32_t param_names_len, uint32_t cellvars_len,
                           uint32_t freevars_len, uint32_t cell_param_indices_len) {
    cvm_incref(filename);
    cvm_decref(vm, co->filename);
    co->filename = filename;

    cvm_incref(qualname);
    cvm_decref(vm, co->qualname);
    co->qualname = qualname;

    co->posonly_argcount = posonly_argcount;
    co->kwonly_argcount = kwonly_argcount;
    co->pos_param_count = pos_param_count;
    co->direct_capture_base = direct_capture_base;
    co->direct_capture_count = direct_capture_count;
    co->varargs_idx = varargs_idx;
    co->varkw_idx = varkw_idx;

    if (param_names_len > 0) {
        co->param_names = (CvmValue *)malloc((size_t)param_names_len * sizeof(CvmValue));
        if (!co->param_names) abort();
        for (uint32_t i = 0; i < param_names_len; i++) co->param_names[i] = CVM_NONE;
        co->param_names_len = param_names_len;
    }
    if (cellvars_len > 0) {
        co->cellvars = (CvmValue *)malloc((size_t)cellvars_len * sizeof(CvmValue));
        if (!co->cellvars) abort();
        for (uint32_t i = 0; i < cellvars_len; i++) co->cellvars[i] = CVM_NONE;
        co->cellvars_len = cellvars_len;
    }
    if (freevars_len > 0) {
        co->freevars = (CvmValue *)malloc((size_t)freevars_len * sizeof(CvmValue));
        if (!co->freevars) abort();
        for (uint32_t i = 0; i < freevars_len; i++) co->freevars[i] = CVM_NONE;
        co->freevars_len = freevars_len;
    }
    if (cell_param_indices_len > 0) {
        co->cell_param_indices = (int32_t *)malloc((size_t)cell_param_indices_len * sizeof(int32_t));
        if (!co->cell_param_indices) abort();
        for (uint32_t i = 0; i < cell_param_indices_len; i++) co->cell_param_indices[i] = -1;
        co->cell_param_indices_len = cell_param_indices_len;
    }
    cvm_code_finalize_flags(co);
}

void cvm_code_set_param_name(CvmVM *vm, CvmCodeObject *co, uint32_t idx, CvmValue v) {
    if (idx >= co->param_names_len) return;
    CvmValue old = co->param_names[idx];
    cvm_incref(v);
    co->param_names[idx] = v;
    cvm_decref(vm, old);
}

void cvm_code_set_cellvar(CvmVM *vm, CvmCodeObject *co, uint32_t idx, CvmValue v) {
    if (idx >= co->cellvars_len) return;
    CvmValue old = co->cellvars[idx];
    cvm_incref(v);
    co->cellvars[idx] = v;
    cvm_decref(vm, old);
}

void cvm_code_set_freevar(CvmVM *vm, CvmCodeObject *co, uint32_t idx, CvmValue v) {
    if (idx >= co->freevars_len) return;
    CvmValue old = co->freevars[idx];
    cvm_incref(v);
    co->freevars[idx] = v;
    cvm_decref(vm, old);
}

void cvm_code_set_cell_param_index(CvmCodeObject *co, uint32_t idx, int32_t param_idx) {
    if (idx >= co->cell_param_indices_len) return;
    co->cell_param_indices[idx] = param_idx;
}

void cvm_code_finalize_flags(CvmCodeObject *co) {
    bool simple = (co->kwonly_argcount == 0) &&
                  (co->varargs_idx < 0) &&
                  (co->varkw_idx < 0) &&
                  ((co->co_flags & (CVM_CO_VARARGS | CVM_CO_VARKEYWORDS | CVM_CO_GENERATOR |
                                    CVM_CO_COROUTINE | CVM_CO_ASYNC_GENERATOR)) == 0) &&
                  (co->cellvars_len == 0) &&
                  (co->freevars_len == 0) &&
                  (co->direct_capture_count == 0);
    co->fast_call_ok = simple ? 1U : 0U;
}

void cvm_code_dealloc(CvmVM *vm, CvmCodeObject *co) {
    for (uint32_t i = 0; i < co->consts_len; i++) {
        cvm_decref(vm, co->consts[i]);
    }
    for (uint32_t i = 0; i < co->varnames_len; i++) {
        cvm_decref(vm, co->varnames[i]);
    }
    for (uint32_t i = 0; i < co->param_names_len; i++) {
        cvm_decref(vm, co->param_names[i]);
    }
    for (uint32_t i = 0; i < co->cellvars_len; i++) {
        cvm_decref(vm, co->cellvars[i]);
    }
    for (uint32_t i = 0; i < co->freevars_len; i++) {
        cvm_decref(vm, co->freevars[i]);
    }
    cvm_decref(vm, co->name);
    cvm_decref(vm, co->qualname);
    cvm_decref(vm, co->filename);
    free(co->code);
    free(co->consts);
    free(co->varnames);
    free(co->param_names);
    free(co->cellvars);
    free(co->freevars);
    free(co->cell_param_indices);
    free(co->exc_table);
    free(co->line_table);
    /* GUARDRAIL 3: PIC entries hold borrowed pointers; free arrays without decrefing. */
    free(co->attr_pic);
    free(co->method_pic);
    free(co->global_ic);
    free(co->tier_a_attr);
    if (co->const_key_pic != NULL) {
        for (uint32_t i = 0; i < co->code_len; i++) {
            if (co->const_key_pic[i] != NULL) {
                cvm_dict_keys_decref(vm, co->const_key_pic[i]);
            }
        }
        free(co->const_key_pic);
    }
    co->code = NULL;
    co->consts = NULL;
    co->varnames = NULL;
    co->param_names = NULL;
    co->cellvars = NULL;
    co->freevars = NULL;
    co->cell_param_indices = NULL;
    co->exc_table = NULL;
    co->line_table = NULL;
    co->attr_pic = NULL;
    co->method_pic = NULL;
    co->global_ic = NULL;
    co->tier_a_attr = NULL;
    co->const_key_pic = NULL;
}
