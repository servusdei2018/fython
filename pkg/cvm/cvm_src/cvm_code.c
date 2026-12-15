//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>

CvmCodeObject *cvm_code_new(CvmVM *vm, const void *code, uint32_t code_len,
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

CvmCodeObject *cvm_code_clone(CvmVM *vm, const CvmCodeObject *src) {
    uint8_t cls = 0;
    CvmCodeObject *co = (CvmCodeObject *)cvm_raw_alloc(&vm->alloc, sizeof(CvmCodeObject), &cls);
    memset(co, 0, sizeof(*co));
    *co = *src;
    cvm_hdr_init(&co->hdr, CVM_OBJ_CODE, 0, cls, 0);
    co->attr_pic = NULL;
    co->method_pic = NULL;
    co->global_ic = NULL;
    co->tier_a_attr = NULL;
    co->const_key_pic = NULL;
    cvm_incref(src->name);
    cvm_incref(src->qualname);
    cvm_incref(src->filename);
    if (src->code_len > 0) {
        co->code = (uint32_t *)malloc((size_t)src->code_len * sizeof(uint32_t));
        if (!co->code) abort();
        memcpy(co->code, src->code, (size_t)src->code_len * sizeof(uint32_t));
    } else {
        co->code = NULL;
    }
    co->consts = NULL;
    if (src->consts_len > 0) {
        co->consts = (CvmValue *)malloc((size_t)src->consts_len * sizeof(CvmValue));
        if (!co->consts) abort();
        for (uint32_t i = 0; i < src->consts_len; i++) {
            co->consts[i] = src->consts[i];
            cvm_incref(co->consts[i]);
        }
    }
    co->varnames = NULL;
    if (src->varnames_len > 0) {
        co->varnames = (CvmValue *)malloc((size_t)src->varnames_len * sizeof(CvmValue));
        if (!co->varnames) abort();
        for (uint32_t i = 0; i < src->varnames_len; i++) {
            co->varnames[i] = src->varnames[i];
            cvm_incref(co->varnames[i]);
        }
    }
    co->param_names = NULL;
    if (src->param_names_len > 0) {
        co->param_names = (CvmValue *)malloc((size_t)src->param_names_len * sizeof(CvmValue));
        if (!co->param_names) abort();
        for (uint32_t i = 0; i < src->param_names_len; i++) {
            co->param_names[i] = src->param_names[i];
            cvm_incref(co->param_names[i]);
        }
    }
    co->cellvars = NULL;
    if (src->cellvars_len > 0) {
        co->cellvars = (CvmValue *)malloc((size_t)src->cellvars_len * sizeof(CvmValue));
        if (!co->cellvars) abort();
        for (uint32_t i = 0; i < src->cellvars_len; i++) {
            co->cellvars[i] = src->cellvars[i];
            cvm_incref(co->cellvars[i]);
        }
    }
    co->freevars = NULL;
    if (src->freevars_len > 0) {
        co->freevars = (CvmValue *)malloc((size_t)src->freevars_len * sizeof(CvmValue));
        if (!co->freevars) abort();
        for (uint32_t i = 0; i < src->freevars_len; i++) {
            co->freevars[i] = src->freevars[i];
            cvm_incref(co->freevars[i]);
        }
    }
    co->cell_param_indices = NULL;
    if (src->cell_param_indices_len > 0 && src->cell_param_indices != NULL) {
        co->cell_param_indices = (int32_t *)malloc((size_t)src->cell_param_indices_len * sizeof(int32_t));
        if (!co->cell_param_indices) abort();
        memcpy(co->cell_param_indices, src->cell_param_indices,
               (size_t)src->cell_param_indices_len * sizeof(int32_t));
    }
    co->exc_table = NULL;
    if (src->exc_len > 0) {
        co->exc_table = (CvmExcEntry *)malloc((size_t)src->exc_len * sizeof(CvmExcEntry));
        if (!co->exc_table) abort();
        memcpy(co->exc_table, src->exc_table, (size_t)src->exc_len * sizeof(CvmExcEntry));
    }
    co->line_table = NULL;
    if (src->line_len > 0) {
        co->line_table = (CvmLineSpan *)malloc((size_t)src->line_len * sizeof(CvmLineSpan));
        if (!co->line_table) abort();
        memcpy(co->line_table, src->line_table, (size_t)src->line_len * sizeof(CvmLineSpan));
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

/* ---------------- Flat binary CodeObject tree deserializer ---------------- */

typedef struct FlatReader {
    const uint8_t *p;
    const uint8_t *end;
    bool           err;
} FlatReader;

static inline bool flat_read_bytes(FlatReader *r, void *dst, size_t n) {
    if ((size_t)(r->end - r->p) < n) { r->err = true; return false; }
    if (n > 0) memcpy(dst, r->p, n);
    r->p += n;
    return true;
}

static inline uint8_t flat_u8(FlatReader *r) {
    uint8_t v = 0; flat_read_bytes(r, &v, 1); return v;
}
static inline uint16_t flat_u16(FlatReader *r) {
    uint16_t v = 0; flat_read_bytes(r, &v, 2); return v;
}
static inline int16_t flat_i16(FlatReader *r) {
    int16_t v = 0; flat_read_bytes(r, &v, 2); return v;
}
static inline uint32_t flat_u32(FlatReader *r) {
    uint32_t v = 0; flat_read_bytes(r, &v, 4); return v;
}
static inline int32_t flat_i32(FlatReader *r) {
    int32_t v = 0; flat_read_bytes(r, &v, 4); return v;
}
static inline int64_t flat_i64(FlatReader *r) {
    int64_t v = 0; flat_read_bytes(r, &v, 8); return v;
}
static inline double flat_f64(FlatReader *r) {
    double v = 0.0; flat_read_bytes(r, &v, 8); return v;
}

static CvmValue flat_read_str(CvmVM *vm, FlatReader *r) {
    uint32_t n = flat_u32(r);
    if (r->err || (size_t)(r->end - r->p) < n) { r->err = true; return CVM_UNBOUND; }
    const char *s = (const char *)r->p;
    r->p += n;
    return cvm_string_new(vm, s, n);
}

static CvmCodeObject *flat_read_code(CvmVM *vm, FlatReader *r);

enum : uint8_t {
    FLAT_TAG_NONE      = 0,
    FLAT_TAG_FALSE     = 1,
    FLAT_TAG_TRUE      = 2,
    FLAT_TAG_NOT_IMPL  = 3,
    FLAT_TAG_ELLIPSIS  = 4,
    FLAT_TAG_INT64     = 5,
    FLAT_TAG_BIGINT    = 6,
    FLAT_TAG_FLOAT64   = 7,
    FLAT_TAG_STRING    = 8,
    FLAT_TAG_BYTES     = 9,
    FLAT_TAG_TUPLE     = 10,
    FLAT_TAG_SET       = 11,
    FLAT_TAG_FROZENSET = 12,
    FLAT_TAG_CODE      = 13,
    FLAT_TAG_COMPLEX   = 14,
};

static CvmValue flat_read_val(CvmVM *vm, FlatReader *r) {
    uint8_t tag = flat_u8(r);
    if (r->err) return CVM_UNBOUND;
    switch (tag) {
    case FLAT_TAG_NONE:     return CVM_NONE;
    case FLAT_TAG_FALSE:    return CVM_FALSE;
    case FLAT_TAG_TRUE:     return CVM_TRUE;
    case FLAT_TAG_NOT_IMPL: return CVM_NOT_IMPL;
    case FLAT_TAG_ELLIPSIS: return CVM_ELLIPSIS;
    case FLAT_TAG_INT64:    return cvm_int_from_i64(vm, flat_i64(r));
    case FLAT_TAG_BIGINT: {
        uint32_t n = flat_u32(r);
        if (r->err || (size_t)(r->end - r->p) < n) { r->err = true; return CVM_UNBOUND; }
        const char *s = (const char *)r->p;
        r->p += n;
        CvmValue v = cvm_bigint_from_str(vm, s, n, 10);
        if (v == CVM_UNBOUND) r->err = true;
        return v;
    }
    case FLAT_TAG_FLOAT64:  return cvm_float_new(vm, flat_f64(r));
    case FLAT_TAG_STRING:   return flat_read_str(vm, r);
    case FLAT_TAG_BYTES: {
        uint32_t n = flat_u32(r);
        if (r->err || (size_t)(r->end - r->p) < n) { r->err = true; return CVM_UNBOUND; }
        const uint8_t *bs = r->p;
        r->p += n;
        return cvm_from_obj(cvm_bytes_new(vm, bs, n));
    }
    case FLAT_TAG_TUPLE: {
        uint32_t n = flat_u32(r);
        if (r->err) return CVM_UNBOUND;
        CvmTuple *t = cvm_tuple_new(vm, n);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue elem = flat_read_val(vm, r);
            if (r->err) {
                cvm_decref(vm, cvm_from_obj(t));
                return CVM_UNBOUND;
            }
            t->items[i] = elem;
        }
        cvm_tuple_finalize_gc(vm, t);
        return cvm_from_obj(t);
    }
    case FLAT_TAG_SET:
    case FLAT_TAG_FROZENSET: {
        uint32_t n = flat_u32(r);
        if (r->err) return CVM_UNBOUND;
        CvmSet *s = cvm_set_new(vm, n + 4U, tag == FLAT_TAG_FROZENSET);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue elem = flat_read_val(vm, r);
            if (r->err) {
                cvm_decref(vm, cvm_from_obj(s));
                return CVM_UNBOUND;
            }
            cvm_set_add(vm, s, elem);
            cvm_decref(vm, elem);
        }
        return cvm_from_obj(s);
    }
    case FLAT_TAG_COMPLEX: {
        double re = flat_f64(r);
        double im = flat_f64(r);
        if (r->err) return CVM_UNBOUND;
        return cvm_complex_new(vm, re, im);
    }
    case FLAT_TAG_CODE: {
        CvmCodeObject *sub = flat_read_code(vm, r);
        if (sub == NULL) return CVM_UNBOUND;
        return cvm_from_obj(sub);
    }
    default:
        r->err = true;
        return CVM_UNBOUND;
    }
}

static CvmValue cvm_intern_const_str_take(CvmVM *vm, CvmValue v, uint32_t max_len) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_STRING) {
        const CvmString *ps = (const CvmString *)cvm_as_obj(v);
        if (ps->len <= max_len) {
            return cvm_string_intern_take(vm, v);
        }
    }
    return v;
}

static bool cvm_immortalize_const_leaf(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v)) {
        return true;
    }
    CvmObjHeader *h = cvm_as_obj(v);
    if ((h->refcnt & CVM_OBJ_IMMORTAL) != 0) {
        return true;
    }
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_STRING:
        cvm_immortalize(vm, h);
        return (h->refcnt & CVM_OBJ_IMMORTAL) != 0;
    case CVM_OBJ_INT64:
    case CVM_OBJ_FLOAT:
    case CVM_OBJ_BYTES:
        cvm_immortalize(vm, h);
        return (h->refcnt & CVM_OBJ_IMMORTAL) != 0;
    case CVM_OBJ_TUPLE: {
        CvmTuple *t = (CvmTuple *)h;
        uint32_t n = ((const CvmTuple *)h)->len;
        for (uint32_t i = 0; i < n; i++) {
            t->items[i] = cvm_intern_const_str_take(vm, t->items[i], 64U);
            if (!cvm_immortalize_const_leaf(vm, t->items[i])) {
                return false;
            }
        }
        cvm_immortalize(vm, h);
        return (h->refcnt & CVM_OBJ_IMMORTAL) != 0;
    }
    default:
        return false;
    }
}

static CvmCodeObject *flat_read_code(CvmVM *vm, FlatReader *r) {
    CvmValue name = flat_read_str(vm, r);
    CvmValue file = flat_read_str(vm, r);
    CvmValue qual = flat_read_str(vm, r);
    uint32_t code_len = flat_u32(r);
    uint32_t consts_len = flat_u32(r);
    uint32_t varnames_len = flat_u32(r);
    uint32_t exc_len = flat_u32(r);
    uint32_t line_len = flat_u32(r);
    uint32_t param_names_len = flat_u32(r);
    uint32_t cellvars_len = flat_u32(r);
    uint32_t freevars_len = flat_u32(r);
    uint32_t cell_param_len = flat_u32(r);
    uint16_t num_locals = flat_u16(r);
    uint16_t num_params = flat_u16(r);
    uint16_t max_stack = flat_u16(r);
    uint16_t first_lineno = flat_u16(r);
    uint32_t co_flags = flat_u32(r);
    uint16_t posonly = flat_u16(r);
    uint16_t kwonly = flat_u16(r);
    uint16_t pos_param_cnt = flat_u16(r);
    uint16_t dc_base = flat_u16(r);
    uint16_t dc_cnt = flat_u16(r);
    int16_t varargs_idx = flat_i16(r);
    int16_t varkw_idx = flat_i16(r);

    size_t code_bytes = (size_t)code_len * sizeof(uint32_t);
    if (r->err || (size_t)(r->end - r->p) < code_bytes) {
        r->err = true;
        if (name != CVM_UNBOUND) cvm_decref(vm, name);
        if (file != CVM_UNBOUND) cvm_decref(vm, file);
        if (qual != CVM_UNBOUND) cvm_decref(vm, qual);
        return NULL;
    }
    /* r->p is only byte-aligned here; keep it a void pointer so the copy in
     * cvm_code_new never forms a misaligned uint32_t pointer from the flat
     * buffer. */
    const void *code_ptr = (code_len > 0) ? (const void *)r->p : NULL;
    r->p += code_bytes;

    CvmCodeObject *co = cvm_code_new(vm, code_ptr, code_len, consts_len, varnames_len,
                                     exc_len, line_len, num_locals, num_params,
                                     max_stack, first_lineno, co_flags, name);
    cvm_code_set_metadata(vm, co, file, qual, posonly, kwonly, pos_param_cnt,
                          dc_base, dc_cnt, varargs_idx, varkw_idx,
                          param_names_len, cellvars_len, freevars_len, cell_param_len);
    cvm_decref(vm, name);
    cvm_decref(vm, file);
    cvm_decref(vm, qual);

    for (uint32_t i = 0; i < exc_len; i++) {
        int32_t sip = flat_i32(r);
        int32_t eip = flat_i32(r);
        int32_t tip = flat_i32(r);
        int32_t tsd = flat_i32(r);
        uint8_t pl = flat_u8(r);
        if (r->err) { cvm_decref(vm, cvm_from_obj(co)); return NULL; }
        co->exc_table[i].start_ip = sip;
        co->exc_table[i].end_ip = eip;
        co->exc_table[i].target_ip = tip;
        co->exc_table[i].target_stack_depth = tsd;
        co->exc_table[i].push_lasti = pl;
    }
    for (uint32_t i = 0; i < line_len; i++) {
        uint32_t sip = flat_u32(r);
        uint32_t eip = flat_u32(r);
        uint32_t ln = flat_u32(r);
        uint32_t col = flat_u32(r);
        if (r->err) { cvm_decref(vm, cvm_from_obj(co)); return NULL; }
        co->line_table[i].start_ip = sip;
        co->line_table[i].end_ip = eip;
        co->line_table[i].line = ln;
        co->line_table[i].col = col;
    }
    for (uint32_t i = 0; i < cell_param_len; i++) {
        int32_t idx = flat_i32(r);
        if (r->err) { cvm_decref(vm, cvm_from_obj(co)); return NULL; }
        co->cell_param_indices[i] = idx;
    }
    for (uint32_t i = 0; i < param_names_len; i++) {
        CvmValue v = flat_read_val(vm, r);
        if (r->err) { cvm_decref(vm, cvm_from_obj(co)); return NULL; }
        co->param_names[i] = cvm_intern_const_str_take(vm, v, 64U);
    }
    for (uint32_t i = 0; i < cellvars_len; i++) {
        CvmValue v = flat_read_val(vm, r);
        if (r->err) { cvm_decref(vm, cvm_from_obj(co)); return NULL; }
        co->cellvars[i] = cvm_intern_const_str_take(vm, v, 64U);
    }
    for (uint32_t i = 0; i < freevars_len; i++) {
        CvmValue v = flat_read_val(vm, r);
        if (r->err) { cvm_decref(vm, cvm_from_obj(co)); return NULL; }
        co->freevars[i] = cvm_intern_const_str_take(vm, v, 64U);
    }
    for (uint32_t i = 0; i < varnames_len; i++) {
        CvmValue v = flat_read_val(vm, r);
        if (r->err) { cvm_decref(vm, cvm_from_obj(co)); return NULL; }
        co->varnames[i] = cvm_intern_const_str_take(vm, v, 64U);
    }
    for (uint32_t i = 0; i < consts_len; i++) {
        CvmValue v = flat_read_val(vm, r);
        if (r->err) { cvm_decref(vm, cvm_from_obj(co)); return NULL; }
        v = cvm_intern_const_str_take(vm, v, 64U);
        co->consts[i] = v;
        cvm_immortalize_const_leaf(vm, v);
    }
    cvm_code_fuse_peephole(co);
    return co;
}

static inline uint32_t cvm_encode_abx(uint8_t op, uint8_t a, uint16_t bx) {
    return ((uint32_t)op << 24) | ((uint32_t)a << 16) | (uint32_t)bx;
}

static inline uint32_t cvm_encode_abc(uint8_t op, uint8_t a, uint8_t b, uint8_t c) {
    return ((uint32_t)op << 24) | ((uint32_t)a << 16) | ((uint32_t)b << 8) | (uint32_t)c;
}

void cvm_code_fuse_peephole(CvmCodeObject *co) {
    if (co == NULL || co->code == NULL || co->code_len < 2U) {
        return;
    }
    uint32_t len = co->code_len;
    uint32_t *code = co->code;

    uint8_t stack_buf[256];
    uint8_t *is_target = (len <= sizeof(stack_buf)) ? stack_buf : (uint8_t *)calloc(len, 1);
    if (is_target == NULL) {
        return;
    }
    if (is_target == stack_buf) {
        memset(is_target, 0, len);
    }

    /* Mark every jump target PC. */
    for (uint32_t pc = 0; pc < len; pc++) {
        uint32_t inst = code[pc];
        uint8_t op = cvm_decode_op(inst);
        switch (op) {
        case CVM_OP_JUMP:
        case CVM_OP_JUMP_IF_FALSE:
        case CVM_OP_JUMP_IF_TRUE:
        case CVM_OP_JUMP_IF_FALSE_OR_POP:
        case CVM_OP_JUMP_IF_TRUE_OR_POP:
        case CVM_OP_FOR_ITER:
        case CVM_OP_FOR_ITER_GEN:
        case CVM_OP_FOR_ITER_RANGE:
        case CVM_OP_FOR_ITER_UNPACK2:
        case CVM_OP_COMPARE_JUMP_IF_FALSE:
        case CVM_OP_COMPARE_JUMP_IF_TRUE: {
            uint32_t tgt = (uint32_t)cvm_decode_argBx(inst);
            if (tgt < len) {
                is_target[tgt] = 1U;
            }
            break;
        }
        case CVM_OP_CMP_CONST_JUMP_IF_FALSE:
        case CVM_OP_CMP_CONST_JUMP_IF_TRUE: {
            uint32_t tgt = pc + (uint32_t)cvm_decode_argC(inst);
            if (tgt < len) {
                is_target[tgt] = 1U;
            }
            break;
        }
        default:
            break;
        }
    }

    /* Mark every exception-table boundary (start, end, target). */
    for (uint32_t i = 0; i < co->exc_len; i++) {
        int32_t s = co->exc_table[i].start_ip;
        int32_t e = co->exc_table[i].end_ip;
        int32_t t = co->exc_table[i].target_ip;
        if (s >= 0 && (uint32_t)s < len) is_target[(uint32_t)s] = 1U;
        if (e >= 0 && (uint32_t)e < len) is_target[(uint32_t)e] = 1U;
        if (t >= 0 && (uint32_t)t < len) is_target[(uint32_t)t] = 1U;
    }

    /* Mark source line-number transitions so traceback lines stay exact. */
    uint32_t prev_line = 0U;
    for (uint32_t i = 0; i < co->line_len; i++) {
        uint32_t sip = co->line_table[i].start_ip;
        uint32_t ln = co->line_table[i].line;
        if (i > 0 && ln != prev_line && sip < len) {
            is_target[sip] = 1U;
        }
        prev_line = ln;
    }

    const uint32_t nop_inst = (uint32_t)CVM_OP_NOP << 24;

    /* Pass 1: 3-instruction fusions (in-place + 2 trailing OP_NOPs). */
    for (uint32_t pc = 0; pc + 2U < len; pc++) {
        if (is_target[pc + 1U] || is_target[pc + 2U]) {
            continue;
        }
        uint32_t i0 = code[pc];
        uint32_t i1 = code[pc + 1U];
        uint32_t i2 = code[pc + 2U];
        uint8_t op0 = cvm_decode_op(i0);
        uint8_t op1 = cvm_decode_op(i1);
        uint8_t op2 = cvm_decode_op(i2);

        /* LOAD_CONST + COMPARE_OP + JUMP_IF_FALSE/TRUE -> CMP_CONST_JUMP_IF_FALSE/TRUE */
        if (op0 == CVM_OP_LOAD_CONST && op1 == CVM_OP_COMPARE_OP &&
            (op2 == CVM_OP_JUMP_IF_FALSE || op2 == CVM_OP_JUMP_IF_TRUE)) {
            uint16_t cidx = cvm_decode_argBx(i0);
            uint8_t cmp_op = cvm_decode_argA(i1);
            uint32_t tgt = (uint32_t)cvm_decode_argBx(i2);
            if (cidx <= 255U && tgt > pc && (tgt - pc) <= 255U) {
                uint8_t fused_op = (op2 == CVM_OP_JUMP_IF_FALSE)
                                       ? CVM_OP_CMP_CONST_JUMP_IF_FALSE
                                       : CVM_OP_CMP_CONST_JUMP_IF_TRUE;
                code[pc] = cvm_encode_abc(fused_op, cmp_op, (uint8_t)cidx, (uint8_t)(tgt - pc));
                code[pc + 1U] = nop_inst;
                code[pc + 2U] = nop_inst;
                pc += 2U;
                continue;
            }
        }

        /* LOAD_FAST + LOAD_CONST + BINARY_SUBSCR -> SUBSCR_FAST_CONST */
        if (op0 == CVM_OP_LOAD_FAST && op1 == CVM_OP_LOAD_CONST && op2 == CVM_OP_BINARY_SUBSCR) {
            uint16_t r1 = cvm_decode_argBx(i0);
            uint16_t cidx = cvm_decode_argBx(i1);
            if (r1 <= 255U && cidx <= 255U) {
                code[pc] = cvm_encode_abc(CVM_OP_SUBSCR_FAST_CONST, 0U, (uint8_t)r1, (uint8_t)cidx);
                code[pc + 1U] = nop_inst;
                code[pc + 2U] = nop_inst;
                pc += 2U;
                continue;
            }
        }

        /* LOAD_FAST + LOAD_FAST + BINARY_SUBSCR -> SUBSCR_FAST_FAST */
        if (op0 == CVM_OP_LOAD_FAST && op1 == CVM_OP_LOAD_FAST && op2 == CVM_OP_BINARY_SUBSCR) {
            uint16_t r1 = cvm_decode_argBx(i0);
            uint16_t r2 = cvm_decode_argBx(i1);
            if (r1 <= 255U && r2 <= 255U) {
                code[pc] = cvm_encode_abc(CVM_OP_SUBSCR_FAST_FAST, 0U, (uint8_t)r1, (uint8_t)r2);
                code[pc + 1U] = nop_inst;
                code[pc + 2U] = nop_inst;
                pc += 2U;
                continue;
            }
        }

        /* LOAD_FAST + LOAD_FAST + COMPARE_OP -> COMPARE_FAST_FAST
         * (Only when COMPARE_OP is not followed by JUMP_IF_FALSE/TRUE that fuses better.) */
        if (op0 == CVM_OP_LOAD_FAST && op1 == CVM_OP_LOAD_FAST && op2 == CVM_OP_COMPARE_OP) {
            bool followed_by_jump = (pc + 3U < len && !is_target[pc + 3U] &&
                                     (cvm_decode_op(code[pc + 3U]) == CVM_OP_JUMP_IF_FALSE ||
                                      cvm_decode_op(code[pc + 3U]) == CVM_OP_JUMP_IF_TRUE));
            uint16_t r1 = cvm_decode_argBx(i0);
            uint16_t r2 = cvm_decode_argBx(i1);
            if (!followed_by_jump && r1 <= 255U && r2 <= 255U) {
                uint8_t cmp_op = cvm_decode_argA(i2);
                code[pc] = cvm_encode_abc(CVM_OP_COMPARE_FAST_FAST, cmp_op, (uint8_t)r1, (uint8_t)r2);
                code[pc + 1U] = nop_inst;
                code[pc + 2U] = nop_inst;
                pc += 2U;
                continue;
            }
        }

        /* UNPACK_SEQUENCE(2) + STORE_FAST + STORE_FAST -> UNPACK_2_FAST
         * (Skip when preceded by FOR_ITER so Pass 2 can form FOR_ITER_UNPACK2.) */
        if (op0 == CVM_OP_UNPACK_SEQUENCE && cvm_decode_argBx(i0) == 2U &&
            op1 == CVM_OP_STORE_FAST && op2 == CVM_OP_STORE_FAST) {
            bool preceded_by_for = (pc > 0 && !is_target[pc] &&
                                    cvm_decode_op(code[pc - 1U]) == CVM_OP_FOR_ITER);
            uint16_t r0 = cvm_decode_argBx(i1);
            uint16_t r1 = cvm_decode_argBx(i2);
            if (!preceded_by_for && r0 <= 255U && r1 <= 255U) {
                code[pc] = cvm_encode_abc(CVM_OP_UNPACK_2_FAST, (uint8_t)r0, (uint8_t)r1, 0U);
                code[pc + 1U] = nop_inst;
                code[pc + 2U] = nop_inst;
                pc += 2U;
                continue;
            }
        }
    }

    /* Pass 2: 2-instruction fusions (in-place + 1 trailing OP_NOP). */
    for (uint32_t pc = 0; pc + 1U < len; pc++) {
        if (is_target[pc + 1U]) {
            continue;
        }
        uint32_t i0 = code[pc];
        uint32_t i1 = code[pc + 1U];
        uint8_t op0 = cvm_decode_op(i0);
        uint8_t op1 = cvm_decode_op(i1);

        /* FOR_ITER + UNPACK_SEQUENCE(2) -> CVM_OP_FOR_ITER_UNPACK2 */
        if (op0 == CVM_OP_FOR_ITER && op1 == CVM_OP_UNPACK_SEQUENCE &&
            cvm_decode_argBx(i1) == 2U) {
            code[pc] = cvm_encode_abx(CVM_OP_FOR_ITER_UNPACK2, 0U, cvm_decode_argBx(i0));
            code[pc + 1U] = nop_inst;
            pc += 1U;
            continue;
        }

        /* COMPARE_OP + JUMP_IF_FALSE/TRUE -> COMPARE_JUMP_IF_FALSE/TRUE */
        if (op0 == CVM_OP_COMPARE_OP &&
            (op1 == CVM_OP_JUMP_IF_FALSE || op1 == CVM_OP_JUMP_IF_TRUE)) {
            uint8_t fused_op = (op1 == CVM_OP_JUMP_IF_FALSE)
                                   ? CVM_OP_COMPARE_JUMP_IF_FALSE
                                   : CVM_OP_COMPARE_JUMP_IF_TRUE;
            code[pc] = cvm_encode_abx(fused_op, cvm_decode_argA(i0), cvm_decode_argBx(i1));
            code[pc + 1U] = nop_inst;
            pc += 1U;
            continue;
        }

        /* LOAD_GLOBAL + LOAD_FAST -> LOAD_GLOBAL_FAST */
        if (op0 == CVM_OP_LOAD_GLOBAL && op1 == CVM_OP_LOAD_FAST) {
            uint16_t gidx = cvm_decode_argBx(i0);
            uint16_t reg = cvm_decode_argBx(i1);
            if (gidx <= 255U && reg <= 255U) {
                code[pc] = cvm_encode_abc(CVM_OP_LOAD_GLOBAL_FAST, 0U, (uint8_t)gidx, (uint8_t)reg);
                code[pc + 1U] = nop_inst;
                pc += 1U;
                continue;
            }
        }

        /* LOAD_FAST + LOAD_CONST -> LOAD_FAST_CONST */
        if (op0 == CVM_OP_LOAD_FAST && op1 == CVM_OP_LOAD_CONST) {
            uint16_t r1 = cvm_decode_argBx(i0);
            uint16_t cidx = cvm_decode_argBx(i1);
            if (r1 <= 255U && cidx <= 255U) {
                code[pc] = cvm_encode_abc(CVM_OP_LOAD_FAST_CONST, 0U, (uint8_t)r1, (uint8_t)cidx);
                code[pc + 1U] = nop_inst;
                pc += 1U;
                continue;
            }
        }

        /* LOAD_FAST + LOAD_FAST -> LOAD_FAST_2 */
        if (op0 == CVM_OP_LOAD_FAST && op1 == CVM_OP_LOAD_FAST) {
            uint16_t r1 = cvm_decode_argBx(i0);
            uint16_t r2 = cvm_decode_argBx(i1);
            if (r1 <= 255U && r2 <= 255U) {
                code[pc] = cvm_encode_abc(CVM_OP_LOAD_FAST_2, 0U, (uint8_t)r1, (uint8_t)r2);
                code[pc + 1U] = nop_inst;
                pc += 1U;
                continue;
            }
        }

        /* STORE_FAST + LOAD_FAST -> STORE_LOAD_FAST */
        if (op0 == CVM_OP_STORE_FAST && op1 == CVM_OP_LOAD_FAST) {
            uint16_t dst = cvm_decode_argBx(i0);
            uint16_t src = cvm_decode_argBx(i1);
            if (dst <= 255U && src <= 255U) {
                code[pc] = cvm_encode_abc(CVM_OP_STORE_LOAD_FAST, 0U, (uint8_t)dst, (uint8_t)src);
                code[pc + 1U] = nop_inst;
                pc += 1U;
                continue;
            }
        }

        /* POP_TOP + LOAD_FAST -> POP_LOAD_FAST */
        if (op0 == CVM_OP_POP_TOP && op1 == CVM_OP_LOAD_FAST) {
            code[pc] = cvm_encode_abx(CVM_OP_POP_LOAD_FAST, 0U, cvm_decode_argBx(i1));
            code[pc + 1U] = nop_inst;
            pc += 1U;
            continue;
        }

        /* LOAD_FAST + STORE_ATTR -> STORE_FAST_ATTR */
        if (op0 == CVM_OP_LOAD_FAST && op1 == CVM_OP_STORE_ATTR) {
            uint16_t reg = cvm_decode_argBx(i0);
            if (reg <= 255U) {
                code[pc] = cvm_encode_abx(CVM_OP_STORE_FAST_ATTR, (uint8_t)reg, cvm_decode_argBx(i1));
                code[pc + 1U] = nop_inst;
                pc += 1U;
                continue;
            }
        }

        /* LOAD_CONST + RETURN -> RETURN_CONST; LOAD_FAST + RETURN -> RETURN_FAST */
        if (op0 == CVM_OP_LOAD_CONST && op1 == CVM_OP_RETURN) {
            code[pc] = cvm_encode_abx(CVM_OP_RETURN_CONST, 0U, cvm_decode_argBx(i0));
            code[pc + 1U] = nop_inst;
            pc += 1U;
            continue;
        }
        if (op0 == CVM_OP_LOAD_FAST && op1 == CVM_OP_RETURN) {
            code[pc] = cvm_encode_abx(CVM_OP_RETURN_FAST, 0U, cvm_decode_argBx(i0));
            code[pc + 1U] = nop_inst;
            pc += 1U;
            continue;
        }
    }

    if (is_target != stack_buf) {
        free(is_target);
    }
}

CvmCodeObject *cvm_lower_code_flat(CvmVM *vm, const uint8_t *buf, size_t len) {
    FlatReader r = { .p = buf, .end = buf + len, .err = false };
    CvmCodeObject *co = flat_read_code(vm, &r);
    if (r.err && co != NULL) {
        cvm_decref(vm, cvm_from_obj(co));
        return NULL;
    }
    return co;
}
