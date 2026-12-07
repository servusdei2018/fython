//go:build cvm && cgo

#include "../cvm_val.h"

#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static uint32_t fnv1a_raw_bytes(const uint8_t *data, uint32_t len) {
    uint32_t h = 2166136261U;
    for (uint32_t i = 0; i < len; i++) {
        h ^= (uint32_t)data[i];
        h *= 16777619U;
    }
    return (h == 0U) ? 1U : h;
}

CvmBytes *cvm_bytes_new(CvmVM *vm, const uint8_t *data, uint32_t len) {
    uint8_t cls = 0;
    size_t total = sizeof(CvmBytes) + (size_t)len + 1U;
    CvmBytes *b = (CvmBytes *)cvm_raw_alloc(&vm->alloc, total, &cls);
    cvm_hdr_init(&b->hdr, CVM_OBJ_BYTES, 0, cls, 0);
    b->hash = 0;
    b->len = len;
    if (len > 0 && data != NULL) {
        memcpy(b->data, data, len);
    }
    b->data[len] = 0;
    return b;
}

CvmByteArray *cvm_bytearray_new(CvmVM *vm, const uint8_t *data, uint32_t len) {
    uint8_t cls = 0;
    CvmByteArray *ba = (CvmByteArray *)cvm_raw_alloc(&vm->alloc, sizeof(CvmByteArray), &cls);
    cvm_hdr_init(&ba->hdr, CVM_OBJ_BYTEARRAY, 0, cls, 0);
    ba->len = len;
    ba->cap = (len > 0) ? len : 0U;
    if (len > 0) {
        ba->data = (uint8_t *)malloc((size_t)len + 1U);
        if (!ba->data) abort();
        if (data != NULL) {
            memcpy(ba->data, data, len);
        } else {
            memset(ba->data, 0, len);
        }
        ba->data[len] = 0;
    } else {
        ba->data = NULL;
    }
    return ba;
}

CvmMemoryView *cvm_memoryview_new(CvmVM *vm, CvmValue owner) {
    if (!cvm_is_obj(owner)) {
        cvm_set_exception(vm, "TypeError", "memoryview: a bytes-like object is required");
        return NULL;
    }
    CvmObjHeader *h = cvm_as_obj(owner);
    uint8_t *ptr = NULL;
    int64_t len = 0;
    int64_t stride = 1;
    uint8_t ro = 1;
    CvmValue keep = owner;

    if (h->kind == CVM_OBJ_BYTES) {
        CvmBytes *b = (CvmBytes *)h;
        ptr = b->data;
        len = (int64_t)b->len;
        ro = 1;
    } else if (h->kind == CVM_OBJ_BYTEARRAY) {
        CvmByteArray *ba = (CvmByteArray *)h;
        ptr = ba->data;
        len = (int64_t)ba->len;
        ro = 0;
    } else if (h->kind == CVM_OBJ_MEMORYVIEW) {
        CvmMemoryView *src = (CvmMemoryView *)h;
        if (src->released) {
            cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
            return NULL;
        }
        ptr = src->ptr;
        len = src->len;
        stride = src->stride;
        ro = src->readonly;
        keep = src->owner;
    } else {
        cvm_set_exception(vm, "TypeError", "memoryview: a bytes-like object is required");
        return NULL;
    }

    uint8_t cls = 0;
    CvmMemoryView *mv = (CvmMemoryView *)cvm_raw_alloc(&vm->alloc, sizeof(CvmMemoryView), &cls);
    cvm_hdr_init(&mv->hdr, CVM_OBJ_MEMORYVIEW, 0, cls, 0);
    cvm_incref(keep);
    mv->owner = keep;
    mv->ptr = ptr;
    mv->len = len;
    mv->stride = stride;
    mv->readonly = ro;
    mv->released = 0;
    return mv;
}

/* Zero-copy O(1) memoryview slicing (hot path for 10 MB Binary MemoryView benchmark). */
CvmMemoryView *cvm_memoryview_slice(CvmVM *vm, CvmMemoryView *mv,
                                    CvmValue start_v, CvmValue stop_v, CvmValue step_v) {
    if (mv->released) {
        cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
        return NULL;
    }
    int64_t start = 0, stop = 0, step = 1, slicelen = 0;
    if (!cvm_normalize_slice(vm, start_v, stop_v, step_v, mv->len, &start, &stop, &step, &slicelen)) {
        return NULL;
    }
    uint8_t cls = 0;
    CvmMemoryView *sub = (CvmMemoryView *)cvm_raw_alloc(&vm->alloc, sizeof(CvmMemoryView), &cls);
    cvm_hdr_init(&sub->hdr, CVM_OBJ_MEMORYVIEW, 0, cls, 0);
    cvm_incref(mv->owner);
    sub->owner = mv->owner;
    sub->ptr = (mv->ptr != NULL && slicelen > 0) ? (mv->ptr + start * mv->stride) : mv->ptr;
    sub->len = slicelen;
    sub->stride = mv->stride * step;
    sub->readonly = mv->readonly;
    sub->released = 0;
    return sub;
}

bool cvm_bytes_view(CvmValue v, const uint8_t **out_ptr, uint32_t *out_len) {
    if (!cvm_is_obj(v)) return false;
    const CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_BYTES) {
        const CvmBytes *b = (const CvmBytes *)h;
        *out_ptr = b->data;
        *out_len = b->len;
        return true;
    }
    if (h->kind == CVM_OBJ_BYTEARRAY) {
        const CvmByteArray *ba = (const CvmByteArray *)h;
        *out_ptr = ba->data;
        *out_len = ba->len;
        return true;
    }
    if (h->kind == CVM_OBJ_MEMORYVIEW) {
        const CvmMemoryView *mv = (const CvmMemoryView *)h;
        if (mv->released || mv->stride != 1) return false;
        *out_ptr = mv->ptr;
        *out_len = (uint32_t)mv->len;
        return true;
    }
    if (h->kind == CVM_OBJ_INSTANCE) {
        const CvmInstance *inst = (const CvmInstance *)h;
        if (inst->base_val != CVM_UNBOUND) {
            return cvm_bytes_view(inst->base_val, out_ptr, out_len);
        }
    }
    return false;
}

uint32_t cvm_bytes_hash(CvmBytes *b) {
    if (b->hash == 0U) {
        b->hash = fnv1a_raw_bytes(b->data, b->len);
    }
    return b->hash;
}

int cvm_bytes_cmp(const uint8_t *a, uint32_t alen, const uint8_t *b, uint32_t blen) {
    uint32_t n = (alen < blen) ? alen : blen;
    if (n > 0) {
        int c = memcmp(a, b, n);
        if (c != 0) return (c < 0) ? -1 : 1;
    }
    if (alen < blen) return -1;
    if (alen > blen) return 1;
    return 0;
}

CvmValue cvm_bytes_concat(CvmVM *vm, const uint8_t *a, uint32_t alen,
                          const uint8_t *b, uint32_t blen, bool as_ba) {
    uint32_t total = alen + blen;
    if (as_ba) {
        CvmByteArray *ba = cvm_bytearray_new(vm, NULL, total);
        if (alen > 0) memcpy(ba->data, a, alen);
        if (blen > 0) memcpy(ba->data + alen, b, blen);
        return cvm_from_obj(ba);
    }
    CvmBytes *res = cvm_bytes_new(vm, NULL, total);
    if (alen > 0) memcpy(res->data, a, alen);
    if (blen > 0) memcpy(res->data + alen, b, blen);
    res->data[total] = 0;
    return cvm_from_obj(res);
}

CvmValue cvm_bytes_repeat(CvmVM *vm, const uint8_t *a, uint32_t alen, int64_t n, bool as_ba) {
    if (n <= 0 || alen == 0) {
        return as_ba ? cvm_from_obj(cvm_bytearray_new(vm, NULL, 0))
                     : cvm_from_obj(cvm_bytes_new(vm, NULL, 0));
    }
    uint64_t total64 = (uint64_t)alen * (uint64_t)n;
    if (total64 > 0x7FFFFFFFU) {
        cvm_set_exception(vm, "OverflowError", "repeated bytes are too long");
        return CVM_UNBOUND;
    }
    uint32_t total = (uint32_t)total64;
    if (as_ba) {
        CvmByteArray *ba = cvm_bytearray_new(vm, NULL, total);
        if (alen == 1) {
            memset(ba->data, a[0], total);
        } else {
            for (int64_t i = 0; i < n; i++) {
                memcpy(ba->data + (size_t)i * alen, a, alen);
            }
        }
        return cvm_from_obj(ba);
    }
    CvmBytes *res = cvm_bytes_new(vm, NULL, total);
    if (alen == 1) {
        memset(res->data, a[0], total);
    } else {
        for (int64_t i = 0; i < n; i++) {
            memcpy(res->data + (size_t)i * alen, a, alen);
        }
    }
    res->data[total] = 0;
    return cvm_from_obj(res);
}

CvmValue cvm_bytes_slice(CvmVM *vm, const uint8_t *a, uint32_t alen,
                         CvmValue start_v, CvmValue stop_v, CvmValue step_v, bool as_ba) {
    int64_t start = 0, stop = 0, step = 1, slicelen = 0;
    if (!cvm_normalize_slice(vm, start_v, stop_v, step_v, (int64_t)alen, &start, &stop, &step, &slicelen)) {
        return CVM_UNBOUND;
    }
    if (step == 1) {
        const uint8_t *src = (slicelen > 0) ? (a + start) : NULL;
        return as_ba ? cvm_from_obj(cvm_bytearray_new(vm, src, (uint32_t)slicelen))
                     : cvm_from_obj(cvm_bytes_new(vm, src, (uint32_t)slicelen));
    }
    if (as_ba) {
        CvmByteArray *ba = cvm_bytearray_new(vm, NULL, (uint32_t)slicelen);
        for (int64_t i = 0; i < slicelen; i++) {
            ba->data[i] = a[start + i * step];
        }
        return cvm_from_obj(ba);
    }
    CvmBytes *res = cvm_bytes_new(vm, NULL, (uint32_t)slicelen);
    for (int64_t i = 0; i < slicelen; i++) {
        res->data[i] = a[start + i * step];
    }
    return cvm_from_obj(res);
}

static bool cvm_ascii_caseeq(const char *a, const char *b) {
    while (*a && *b) {
        int ca = (*a >= 'A' && *a <= 'Z') ? (*a + 32) : *a;
        int cb = (*b >= 'A' && *b <= 'Z') ? (*b + 32) : *b;
        if (ca != cb) return false;
        a++; b++;
    }
    return *a == *b;
}

CvmValue cvm_bytes_decode_val(CvmVM *vm, const uint8_t *data, uint32_t len, const char *enc) {
    if (enc == NULL || enc[0] == '\0' ||
        cvm_ascii_caseeq(enc, "utf-8") || cvm_ascii_caseeq(enc, "utf8") ||
        cvm_ascii_caseeq(enc, "utf_8")) {
        return cvm_string_new(vm, (const char *)data, len);
    }
    if (cvm_ascii_caseeq(enc, "ascii")) {
        for (uint32_t i = 0; i < len; i++) {
            if (data[i] >= 0x80U) {
                cvm_set_exception(vm, "UnicodeDecodeError", "'ascii' codec can't decode byte");
                return CVM_UNBOUND;
            }
        }
        return cvm_string_new(vm, (const char *)data, len);
    }
    if (cvm_ascii_caseeq(enc, "latin-1") || cvm_ascii_caseeq(enc, "latin1") ||
        cvm_ascii_caseeq(enc, "iso-8859-1") || cvm_ascii_caseeq(enc, "iso8859-1")) {
        /* Fast path: check if pure ASCII */
        bool ascii = true;
        for (uint32_t i = 0; i < len; i++) {
            if (data[i] >= 0x80U) { ascii = false; break; }
        }
        if (ascii) {
            return cvm_string_new(vm, (const char *)data, len);
        }
        /* Convert ISO-8859-1 bytes to UTF-8. */
        char *buf = (char *)malloc((size_t)len * 2U + 1U);
        if (!buf) abort();
        uint32_t out_len = 0;
        for (uint32_t i = 0; i < len; i++) {
            uint8_t c = data[i];
            if (c < 0x80U) {
                buf[out_len++] = (char)c;
            } else {
                buf[out_len++] = (char)(0xC0U | (c >> 6));
                buf[out_len++] = (char)(0x80U | (c & 0x3FU));
            }
        }
        CvmValue s = cvm_string_new(vm, buf, out_len);
        free(buf);
        return s;
    }
    /* Fallback: UTF-8 copy */
    return cvm_string_new(vm, (const char *)data, len);
}

void cvm_bytes_dealloc(CvmVM *vm, CvmObjHeader *h) {
    if (h->kind == CVM_OBJ_BYTEARRAY) {
        CvmByteArray *ba = (CvmByteArray *)h;
        free(ba->data);
        ba->data = NULL;
        ba->len = 0;
        ba->cap = 0;
    } else if (h->kind == CVM_OBJ_MEMORYVIEW) {
        CvmMemoryView *mv = (CvmMemoryView *)h;
        if (mv->owner != CVM_UNBOUND && mv->owner != CVM_NONE) {
            cvm_decref(vm, mv->owner);
            mv->owner = CVM_NONE;
        }
    }
}

/* --- Methods --- */

static CvmValue bytes_m_decode(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "decode() requires a bytes-like object");
        return CVM_UNBOUND;
    }
    const char *enc = "utf-8";
    char tmp[7];
    const char *ep = NULL;
    uint32_t el = 0;
    char enc_buf[64];
    if (argc >= 2 && cvm_str_view(args[1], tmp, &ep, &el)) {
        if (el >= sizeof(enc_buf)) el = sizeof(enc_buf) - 1;
        memcpy(enc_buf, ep, el);
        enc_buf[el] = '\0';
        enc = enc_buf;
    } else if (kw != NULL) {
        CvmValue k = cvm_string_new(vm, "encoding", 8);
        CvmValue ev = CVM_UNBOUND;
        if (cvm_dict_get(kw, k, &ev) && cvm_str_view(ev, tmp, &ep, &el)) {
            if (el >= sizeof(enc_buf)) el = sizeof(enc_buf) - 1;
            memcpy(enc_buf, ep, el);
            enc_buf[el] = '\0';
            enc = enc_buf;
        }
        cvm_decref(vm, k);
    }
    return cvm_bytes_decode_val(vm, p, len, enc);
}

static CvmValue str_m_encode(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    char tmp[7];
    const char *sp = NULL;
    uint32_t sl = 0;
    if (argc < 1 || !cvm_str_view(args[0], tmp, &sp, &sl)) {
        cvm_set_exception(vm, "TypeError", "encode() requires a str object");
        return CVM_UNBOUND;
    }
    return cvm_from_obj(cvm_bytes_new(vm, (const uint8_t *)sp, sl));
}

static CvmValue bytes_m_startswith(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 2 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "startswith requires bytes");
        return CVM_UNBOUND;
    }
    int64_t start = 0, end = (int64_t)len;
    if (argc >= 3 && args[2] != CVM_NONE && cvm_val_as_i64(args[2], &start)) {
        if (start < 0) start += (int64_t)len;
        if (start < 0) start = 0;
        if (start > (int64_t)len) start = (int64_t)len;
    }
    if (argc >= 4 && args[3] != CVM_NONE && cvm_val_as_i64(args[3], &end)) {
        if (end < 0) end += (int64_t)len;
        if (end < 0) end = 0;
        if (end > (int64_t)len) end = (int64_t)len;
    }
    const uint8_t *sp = p + start;
    uint32_t sl = (end > start) ? (uint32_t)(end - start) : 0U;
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(args[1]);
        for (uint32_t i = 0; i < t->hdr.aux; i++) {
            const uint8_t *sub = NULL; uint32_t slen = 0;
            if (!cvm_bytes_view(t->items[i], &sub, &slen)) {
                cvm_set_exception(vm, "TypeError", "startswith tuple elements must be bytes");
                return CVM_UNBOUND;
            }
            if (slen <= sl && (slen == 0 || memcmp(sp, sub, slen) == 0)) return CVM_TRUE;
        }
        return CVM_FALSE;
    }
    const uint8_t *sub = NULL; uint32_t slen = 0;
    if (!cvm_bytes_view(args[1], &sub, &slen)) {
        cvm_set_exception(vm, "TypeError", "startswith requires bytes or tuple of bytes");
        return CVM_UNBOUND;
    }
    if (slen > sl) return CVM_FALSE;
    return cvm_from_bool(slen == 0 || memcmp(sp, sub, slen) == 0);
}

static CvmValue bytes_m_endswith(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 2 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "endswith requires bytes");
        return CVM_UNBOUND;
    }
    int64_t start = 0, end = (int64_t)len;
    if (argc >= 3 && args[2] != CVM_NONE && cvm_val_as_i64(args[2], &start)) {
        if (start < 0) start += (int64_t)len;
        if (start < 0) start = 0;
        if (start > (int64_t)len) start = (int64_t)len;
    }
    if (argc >= 4 && args[3] != CVM_NONE && cvm_val_as_i64(args[3], &end)) {
        if (end < 0) end += (int64_t)len;
        if (end < 0) end = 0;
        if (end > (int64_t)len) end = (int64_t)len;
    }
    const uint8_t *sp = p + start;
    uint32_t sl = (end > start) ? (uint32_t)(end - start) : 0U;
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(args[1]);
        for (uint32_t i = 0; i < t->hdr.aux; i++) {
            const uint8_t *sub = NULL; uint32_t slen = 0;
            if (!cvm_bytes_view(t->items[i], &sub, &slen)) {
                cvm_set_exception(vm, "TypeError", "endswith tuple elements must be bytes");
                return CVM_UNBOUND;
            }
            if (slen <= sl && (slen == 0 || memcmp(sp + (sl - slen), sub, slen) == 0)) return CVM_TRUE;
        }
        return CVM_FALSE;
    }
    const uint8_t *sub = NULL; uint32_t slen = 0;
    if (!cvm_bytes_view(args[1], &sub, &slen)) {
        cvm_set_exception(vm, "TypeError", "endswith requires bytes or tuple of bytes");
        return CVM_UNBOUND;
    }
    if (slen > sl) return CVM_FALSE;
    return cvm_from_bool(slen == 0 || memcmp(sp + (sl - slen), sub, slen) == 0);
}

/* Shared find/rfind/index/rindex/count core. sub must be bytes-like or int. */
static bool bytes_find_setup(CvmVM *vm, const CvmValue *args, uint32_t argc, const char *fname,
                             const uint8_t **p_out, uint32_t *len_out, const uint8_t **sub_out,
                             uint32_t *slen_out, uint8_t single_buf[1], int64_t *start_out,
                             int64_t *end_out) {
    (void)vm;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 2 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "find requires bytes");
        return false;
    }
    int64_t start = 0, end = (int64_t)len;
    if (argc >= 3 && args[2] != CVM_NONE) {
        if (!cvm_val_as_i64(args[2], &start)) {
            cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
            return false;
        }
        if (start < 0) start += (int64_t)len;
        if (start < 0) start = 0;
        if (start > (int64_t)len) start = (int64_t)len;
    }
    if (argc >= 4 && args[3] != CVM_NONE) {
        if (!cvm_val_as_i64(args[3], &end)) {
            cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
            return false;
        }
        if (end < 0) end += (int64_t)len;
        if (end < 0) end = 0;
        if (end > (int64_t)len) end = (int64_t)len;
    }
    const uint8_t *sub = NULL;
    uint32_t slen = 0;
    int64_t sub_int = 0;
    if (cvm_val_as_i64(args[1], &sub_int)) {
        if (sub_int < 0 || sub_int > 255) {
            char buf[128];
            snprintf(buf, sizeof(buf), "%s() argument must be an integer in the range 0-255", fname);
            cvm_set_exception(vm, "ValueError", buf);
            return false;
        }
        single_buf[0] = (uint8_t)sub_int;
        sub = single_buf;
        slen = 1;
    } else if (!cvm_bytes_view(args[1], &sub, &slen)) {
        cvm_set_exception(vm, "TypeError", "a bytes-like object is required");
        return false;
    }
    *p_out = p;
    *len_out = len;
    *sub_out = sub;
    *slen_out = slen;
    *start_out = start;
    *end_out = end;
    return true;
}

static int64_t bytes_memfind(const uint8_t *p, int64_t start, int64_t end, const uint8_t *sub, uint32_t slen) {
    if (slen == 0) return (start <= end) ? start : -1;
    if (end - start < (int64_t)slen) return -1;
    for (int64_t i = start; i + (int64_t)slen <= end; i++) {
        if (memcmp(p + i, sub, slen) == 0) return i;
    }
    return -1;
}

static int64_t bytes_memrfind(const uint8_t *p, int64_t start, int64_t end, const uint8_t *sub, uint32_t slen) {
    if (slen == 0) return (start <= end) ? end : -1;
    if (end - start < (int64_t)slen) return -1;
    for (int64_t i = end - (int64_t)slen; i >= start; i--) {
        if (memcmp(p + i, sub, slen) == 0) return i;
    }
    return -1;
}

static CvmValue bytes_m_find_impl(CvmVM *vm, const CvmValue *args, uint32_t argc, int reverse, bool is_index) {
    const uint8_t *p = NULL, *sub = NULL;
    uint32_t len = 0, slen = 0;
    uint8_t single[1];
    int64_t start = 0, end = 0;
    const char *fname = is_index ? (reverse ? "rindex" : "index") : (reverse ? "rfind" : "find");
    if (!bytes_find_setup(vm, args, argc, fname, &p, &len, &sub, &slen, single, &start, &end)) {
        return CVM_UNBOUND;
    }
    int64_t r = reverse ? bytes_memrfind(p, start, end, sub, slen) : bytes_memfind(p, start, end, sub, slen);
    if (r < 0 && is_index) {
        cvm_set_exception(vm, "ValueError", "subsection not found");
        return CVM_UNBOUND;
    }
    return cvm_from_smi(r);
}

static CvmValue bytes_m_find(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return bytes_m_find_impl(vm, args, argc, 0, false);
}

static CvmValue bytes_m_rfind(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return bytes_m_find_impl(vm, args, argc, 1, false);
}

static CvmValue bytes_m_index(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return bytes_m_find_impl(vm, args, argc, 0, true);
}

static CvmValue bytes_m_rindex(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return bytes_m_find_impl(vm, args, argc, 1, true);
}

static CvmValue bytes_m_count(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL, *sub = NULL;
    uint32_t len = 0, slen = 0;
    uint8_t single[1];
    int64_t start = 0, end = 0;
    if (!bytes_find_setup(vm, args, argc, "count", &p, &len, &sub, &slen, single, &start, &end)) {
        return CVM_UNBOUND;
    }
    if (end < start) return cvm_from_smi(0);
    if (slen == 0) return cvm_from_smi(end - start + 1);
    int64_t count = 0;
    int64_t i = start;
    while (i + (int64_t)slen <= end) {
        if (memcmp(p + i, sub, slen) == 0) {
            count++;
            i += (int64_t)slen;
        } else {
            i++;
        }
    }
    return cvm_from_smi(count);
}

static bool ba_reserve(CvmByteArray *ba, uint32_t need) {
    if (need <= ba->cap) return true;
    uint32_t ncap = ba->cap ? ba->cap : 16;
    while (ncap < need) ncap *= 2;
    uint8_t *nd = (uint8_t *)realloc(ba->data, (size_t)ncap + 1U);
    if (!nd) return false;
    ba->data = nd;
    ba->cap = ncap;
    return true;
}

static CvmValue bytearray_m_setitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 3 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_BYTEARRAY) {
        cvm_set_exception(vm, "TypeError", "bytearray assignment requires a bytearray");
        return CVM_UNBOUND;
    }
    CvmByteArray *ba = (CvmByteArray *)cvm_as_obj(args[0]);
    CvmValue key = args[1];
    CvmValue val = args[2];
    int64_t idx = 0;
    if (cvm_val_as_i64(key, &idx)) {
        int64_t n = (int64_t)ba->len;
        int64_t i = idx;
        if (i < 0) i += n;
        if (i < 0 || i >= n) {
            cvm_set_exception(vm, "IndexError", "bytearray assignment index out of range");
            return CVM_UNBOUND;
        }
        int64_t bv = 0;
        if (cvm_val_as_i64(val, &bv)) {
            if (bv < 0 || bv > 255) {
                cvm_set_exception(vm, "ValueError", "bytearray assignment requires an integer in range(256)");
                return CVM_UNBOUND;
            }
            ba->data[i] = (uint8_t)bv;
            return CVM_NONE;
        }
        const uint8_t *vp = NULL;
        uint32_t vl = 0;
        if (cvm_bytes_view(val, &vp, &vl) && vl == 1) {
            ba->data[i] = vp[0];
            return CVM_NONE;
        }
        cvm_set_exception(vm, "TypeError", "'bytes' object cannot be interpreted as an integer");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
        CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
        const uint8_t *vp = NULL;
        uint32_t vl = 0;
        if (!cvm_bytes_view(val, &vp, &vl)) {
            /* iterable of ints fallback: materialize via get_iter */
            CvmValue it = cvm_get_iter(vm, val);
            if (it == CVM_UNBOUND) return CVM_UNBOUND;
            uint8_t *tmp = NULL;
            uint32_t tlen = 0, tcap = 0;
            for (;;) {
                bool ex = false;
                CvmValue item = cvm_iter_next(vm, it, &ex);
                if (ex) break;
                if (item == CVM_UNBOUND) {
                    free(tmp);
                    cvm_decref(vm, it);
                    return CVM_UNBOUND;
                }
                int64_t bv = 0;
                bool okv = cvm_val_as_i64(item, &bv);
                cvm_decref(vm, item);
                if (!okv || bv < 0 || bv > 255) {
                    free(tmp);
                    cvm_decref(vm, it);
                    cvm_set_exception(vm, "ValueError", "bytearray assignment requires an integer in range(256)");
                    return CVM_UNBOUND;
                }
                if (tlen == tcap) {
                    tcap = tcap ? tcap * 2 : 16;
                    tmp = (uint8_t *)realloc(tmp, tcap);
                    if (!tmp) abort();
                }
                tmp[tlen++] = (uint8_t)bv;
            }
            cvm_decref(vm, it);
            vp = tmp;
            vl = tlen;
            /* fall through to splice using tmp (freed after) */
            int64_t sstep = 1;
            if (sl->step != CVM_NONE && !cvm_val_as_i64(sl->step, &sstep)) {
                free(tmp);
                cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
                return CVM_UNBOUND;
            }
            if (sstep == 0) {
                free(tmp);
                cvm_set_exception(vm, "ValueError", "slice step cannot be zero");
                return CVM_UNBOUND;
            }
            int64_t n = (int64_t)ba->len;
            int64_t start = (sstep > 0) ? 0 : n - 1;
            int64_t stop = (sstep > 0) ? n : -1;
            int64_t lower = (sstep > 0) ? 0 : -1;
            int64_t upper = (sstep > 0) ? n : n - 1;
            if (sl->start != CVM_NONE) {
                if (!cvm_val_as_i64(sl->start, &start)) { free(tmp); cvm_set_exception(vm, "TypeError", "slice indices must be integers or None"); return CVM_UNBOUND; }
                if (start < 0) start += n;
                if (start < lower) start = lower;
                if (start > upper) start = upper;
            }
            if (sl->stop != CVM_NONE) {
                if (!cvm_val_as_i64(sl->stop, &stop)) { free(tmp); cvm_set_exception(vm, "TypeError", "slice indices must be integers or None"); return CVM_UNBOUND; }
                if (stop < 0) stop += n;
                if (stop < lower) stop = lower;
                if (stop > upper) stop = upper;
            }
            if (sstep == 1) {
                uint32_t seg = (stop > start) ? (uint32_t)(stop - start) : 0;
                uint32_t newlen = ba->len - seg + vl;
                if (!ba_reserve(ba, newlen)) { free(tmp); abort(); }
                memmove(ba->data + start + vl, ba->data + stop, ba->len - (uint32_t)stop);
                if (vl) memcpy(ba->data + start, vp, vl);
                ba->len = newlen;
                if (ba->data) ba->data[ba->len] = 0;
                free(tmp);
                return CVM_NONE;
            }
            /* extended slice: counts must match */
            int64_t cnt = 0;
            if (sstep > 0) cnt = (stop > start) ? (stop - start + sstep - 1) / sstep : 0;
            else cnt = (start > stop) ? (start - stop - sstep - 1) / (-sstep) : 0;
            if (cnt != (int64_t)vl) {
                free(tmp);
                cvm_set_exception(vm, "ValueError", "attempt to assign sequence of size to extended slice");
                return CVM_UNBOUND;
            }
            int64_t pos = start;
            for (uint32_t i = 0; i < vl; i++) {
                ba->data[pos] = vp[i];
                pos += sstep;
            }
            free(tmp);
            return CVM_NONE;
        }
        /* bytes-like val: same splice logic without tmp copy */
        {
            int64_t sstep = 1;
            if (sl->step != CVM_NONE && !cvm_val_as_i64(sl->step, &sstep)) {
                cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
                return CVM_UNBOUND;
            }
            if (sstep == 0) {
                cvm_set_exception(vm, "ValueError", "slice step cannot be zero");
                return CVM_UNBOUND;
            }
            int64_t n = (int64_t)ba->len;
            int64_t start = (sstep > 0) ? 0 : n - 1;
            int64_t stop = (sstep > 0) ? n : -1;
            int64_t lower = (sstep > 0) ? 0 : -1;
            int64_t upper = (sstep > 0) ? n : n - 1;
            if (sl->start != CVM_NONE) {
                if (!cvm_val_as_i64(sl->start, &start)) { cvm_set_exception(vm, "TypeError", "slice indices must be integers or None"); return CVM_UNBOUND; }
                if (start < 0) start += n;
                if (start < lower) start = lower;
                if (start > upper) start = upper;
            }
            if (sl->stop != CVM_NONE) {
                if (!cvm_val_as_i64(sl->stop, &stop)) { cvm_set_exception(vm, "TypeError", "slice indices must be integers or None"); return CVM_UNBOUND; }
                if (stop < 0) stop += n;
                if (stop < lower) stop = lower;
                if (stop > upper) stop = upper;
            }
            if (sstep == 1) {
                /* copy val first: it may alias ba's own buffer */
                uint8_t *tmp = NULL;
                if (vl) {
                    tmp = (uint8_t *)malloc(vl);
                    if (!tmp) abort();
                    memcpy(tmp, vp, vl);
                }
                uint32_t seg = (stop > start) ? (uint32_t)(stop - start) : 0;
                uint32_t newlen = ba->len - seg + vl;
                if (!ba_reserve(ba, newlen)) abort();
                memmove(ba->data + start + vl, ba->data + stop, ba->len - (uint32_t)stop);
                if (vl) memcpy(ba->data + start, tmp, vl);
                free(tmp);
                ba->len = newlen;
                if (ba->data) ba->data[ba->len] = 0;
                return CVM_NONE;
            }
            int64_t cnt = 0;
            if (sstep > 0) cnt = (stop > start) ? (stop - start + sstep - 1) / sstep : 0;
            else cnt = (start > stop) ? (start - stop - sstep - 1) / (-sstep) : 0;
            if (cnt != (int64_t)vl) {
                cvm_set_exception(vm, "ValueError", "attempt to assign sequence of size to extended slice");
                return CVM_UNBOUND;
            }
            int64_t pos = start;
            for (uint32_t i = 0; i < vl; i++) {
                ba->data[pos] = vp[i];
                pos += sstep;
            }
            return CVM_NONE;
        }
    }
    cvm_set_exception(vm, "TypeError", "bytearray indices must be integers or slices");
    return CVM_UNBOUND;
}

static CvmValue bytes_m_translate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 2 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "translate requires a bytes-like object");
        return CVM_UNBOUND;
    }
    bool is_ba = cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_BYTEARRAY;
    int16_t table[256];
    for (int i = 0; i < 256; i++) table[i] = (int16_t)i;
    CvmValue dict_vals[256];
    bool use_dict = false;
    for (int i = 0; i < 256; i++) dict_vals[i] = CVM_UNBOUND;
    const uint8_t *tp = NULL;
    uint32_t tl = 0;
    CvmValue tbl = args[1];
    if (tbl == CVM_NONE) {
        /* identity */
    } else if (cvm_bytes_view(tbl, &tp, &tl)) {
        if (tl != 256) {
            cvm_set_exception(vm, "ValueError", "translation table must be of length 256");
            return CVM_UNBOUND;
        }
        for (int i = 0; i < 256; i++) table[i] = (int16_t)tp[i];
    } else if (cvm_is_obj(tbl) && cvm_as_obj(tbl)->kind == CVM_OBJ_DICT) {
        use_dict = true;
        CvmDict *d = (CvmDict *)cvm_as_obj(tbl);
        uint32_t n = cvm_dict_nentries(d);
        for (uint32_t idx = 0; idx < n; idx++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(d, idx, &k, &v)) continue;
            int64_t ki = 0;
            if (!cvm_val_as_i64(k, &ki) || ki < 0 || ki > 255) continue;
            if (v == CVM_NONE) {
                table[ki] = -1;
            } else {
                int64_t vi = 0;
                if (cvm_val_as_i64(v, &vi)) {
                    if (vi < 0 || vi > 255) {
                        cvm_set_exception(vm, "ValueError", "bytearray mapping must be in range(256)");
                        return CVM_UNBOUND;
                    }
                    table[ki] = (int16_t)vi;
                } else {
                    dict_vals[ki] = v;
                }
            }
        }
    } else {
        cvm_set_exception(vm, "TypeError", "translate() argument must be a bytes-like object or dict");
        return CVM_UNBOUND;
    }
    bool delset[256];
    memset(delset, 0, sizeof(delset));
    if (argc >= 3 && args[2] != CVM_NONE && args[2] != CVM_UNBOUND) {
        const uint8_t *dp = NULL;
        uint32_t dl = 0;
        if (cvm_bytes_view(args[2], &dp, &dl)) {
            for (uint32_t i = 0; i < dl; i++) delset[dp[i]] = true;
        }
    }
    uint8_t *out = NULL;
    size_t olen = 0, ocap = 0;
    for (uint32_t i = 0; i < len; i++) {
        uint8_t c = p[i];
        if (delset[c]) continue;
        const uint8_t *src = NULL;
        uint32_t slen = 0;
        uint8_t single = 0;
        if (use_dict && dict_vals[c] != CVM_UNBOUND) {
            if (!cvm_bytes_view(dict_vals[c], &src, &slen)) continue;
        } else {
            if (table[c] < 0) continue;
            single = (uint8_t)table[c];
            src = &single;
            slen = 1;
        }
        if (olen + slen > ocap) {
            ocap = (olen + slen) * 2 + 16;
            out = (uint8_t *)realloc(out, ocap);
            if (!out) abort();
        }
        if (slen) memcpy(out + olen, src, slen);
        olen += slen;
    }
    CvmValue res;
    if (is_ba) {
        res = cvm_from_obj((void *)cvm_bytearray_new(vm, out, (uint32_t)olen));
    } else {
        res = cvm_from_obj((void *)cvm_bytes_new(vm, out, (uint32_t)olen));
    }
    free(out);
    return res;
}

static CvmValue bytes_m_take_bytes(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "take_bytes requires a bytes-like object");
        return CVM_UNBOUND;
    }
    return cvm_from_obj((void *)cvm_bytes_new(vm, p, len));
}

static CvmValue bytes_m_join(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *sep = NULL;
    uint32_t sep_len = 0;
    if (argc != 2 || !cvm_bytes_view(args[0], &sep, &sep_len)) {
        cvm_set_exception(vm, "TypeError", "join() requires bytes and iterable");
        return CVM_UNBOUND;
    }
    CvmValue it = cvm_get_iter(vm, args[1]);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    uint8_t *buf = NULL;
    size_t len = 0, cap = 0;
    uint32_t count = 0;
    for (;;) {
        bool ex = false;
        CvmValue item = cvm_iter_next(vm, it, &ex);
        if (ex) break;
        if (item == CVM_UNBOUND && vm->exc_pending) {
            free(buf);
            cvm_decref(vm, it);
            return CVM_UNBOUND;
        }
        const uint8_t *ip = NULL;
        uint32_t ilen = 0;
        if (!cvm_bytes_view(item, &ip, &ilen)) {
            free(buf);
            cvm_decref(vm, item);
            cvm_decref(vm, it);
            cvm_set_exception(vm, "TypeError", "sequence item: expected a bytes-like object");
            return CVM_UNBOUND;
        }
        size_t need = len + ilen + (count > 0 ? sep_len : 0);
        if (need > cap) {
            size_t nc = cap ? cap * 2U : 64U;
            while (nc < need) nc *= 2U;
            buf = (uint8_t *)realloc(buf, nc);
            if (!buf) abort();
            cap = nc;
        }
        if (count > 0 && sep_len > 0) {
            memcpy(buf + len, sep, sep_len);
            len += sep_len;
        }
        if (ilen > 0) {
            memcpy(buf + len, ip, ilen);
            len += ilen;
        }
        count++;
        cvm_decref(vm, item);
    }
    cvm_decref(vm, it);
    CvmBytes *res = cvm_bytes_new(vm, buf, (uint32_t)len);
    free(buf);
    return cvm_from_obj(res);
}

static CvmValue bytes_m_lower(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "lower() requires bytes");
        return CVM_UNBOUND;
    }
    CvmBytes *res = cvm_bytes_new(vm, p, len);
    for (uint32_t i = 0; i < len; i++) {
        if (res->data[i] >= 'A' && res->data[i] <= 'Z') res->data[i] += 32;
    }
    return cvm_from_obj(res);
}

static CvmValue bytes_m_upper(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "upper() requires bytes");
        return CVM_UNBOUND;
    }
    CvmBytes *res = cvm_bytes_new(vm, p, len);
    for (uint32_t i = 0; i < len; i++) {
        if (res->data[i] >= 'a' && res->data[i] <= 'z') res->data[i] -= 32;
    }
    return cvm_from_obj(res);
}

static CvmValue mv_m_tobytes(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_MEMORYVIEW) {
        cvm_set_exception(vm, "TypeError", "tobytes() requires a memoryview");
        return CVM_UNBOUND;
    }
    const CvmMemoryView *mv = (const CvmMemoryView *)cvm_as_obj(args[0]);
    if (mv->released) {
        cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
        return CVM_UNBOUND;
    }
    if ((mv->hdr.aux & 0xFFU) != 0) {
        return cvm_from_obj(cvm_bytes_new(vm, mv->ptr, (uint32_t)(mv->len * (int64_t)(mv->hdr.aux & 0xFFU))));
    }
    if (mv->stride == 1) {
        return cvm_from_obj(cvm_bytes_new(vm, mv->ptr, (uint32_t)mv->len));
    }
    CvmBytes *res = cvm_bytes_new(vm, NULL, (uint32_t)mv->len);
    for (int64_t i = 0; i < mv->len; i++) {
        res->data[i] = mv->ptr[i * mv->stride];
    }
    return cvm_from_obj(res);
}

static CvmValue mv_m_cast(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_MEMORYVIEW) {
        cvm_set_exception(vm, "TypeError", "cast() requires a memoryview");
        return CVM_UNBOUND;
    }
    CvmMemoryView *mv = (CvmMemoryView *)cvm_as_obj(args[0]);
    if (mv->released) {
        cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
        return CVM_UNBOUND;
    }
    char ftmp[7];
    const char *fp = NULL;
    uint32_t fl = 0;
    if (!cvm_str_view(args[1], ftmp, &fp, &fl) || fl == 0) {
        cvm_set_exception(vm, "TypeError", "cast() argument must be a string format");
        return CVM_UNBOUND;
    }
    /* trim optional struct prefix */
    uint32_t off = 0;
    if (fl > 1 && (fp[0] == '@' || fp[0] == '=' || fp[0] == '<' || fp[0] == '>' || fp[0] == '!')) {
        off = 1;
    }
    if (fl - off != 1) {
        cvm_set_exception(vm, "TypeError", "memoryview: destination format must be a single format character");
        return CVM_UNBOUND;
    }
    char code = fp[off];
    int itemsize = 0;
    switch (code) {
    case 'B': case 'b': case 'c': itemsize = 1; break;
    case 'H': case 'h': itemsize = 2; break;
    case 'I': case 'i': case 'L': case 'l': case 'f': itemsize = 4; break;
    case 'Q': case 'q': case 'd': itemsize = 8; break;
    default:
        cvm_set_exception(vm, "TypeError", "memoryview: unsupported format character");
        return CVM_UNBOUND;
    }
    int64_t total = mv->len * mv->stride;
    if (mv->stride != 1 && (mv->hdr.aux & 0xFFU) == 0 && mv->len > 0) {
        /* strided non-contiguous view cannot be cast */
        cvm_set_exception(vm, "TypeError", "memoryview: destination format requires a contiguous memoryview");
        return CVM_UNBOUND;
    }
    if ((mv->hdr.aux & 0xFFU) != 0) {
        total = mv->len * (int64_t)(mv->hdr.aux & 0xFFU);
    }
    if (total % itemsize != 0) {
        cvm_set_exception(vm, "ValueError", "memoryview: length is not a multiple of element size");
        return CVM_UNBOUND;
    }
    uint8_t cls = 0;
    CvmMemoryView *nmv = (CvmMemoryView *)cvm_raw_alloc(&vm->alloc, sizeof(CvmMemoryView), &cls);
    cvm_hdr_init(&nmv->hdr, CVM_OBJ_MEMORYVIEW, 0, cls, 0);
    nmv->hdr.aux = (uint16_t)(itemsize | ((uint16_t)(uint8_t)code << 8));
    nmv->ptr = mv->ptr;
    nmv->len = total / itemsize;
    nmv->stride = itemsize;
    nmv->readonly = mv->readonly;
    nmv->released = 0;
    nmv->owner = mv->owner;
    if (nmv->owner != CVM_UNBOUND && nmv->owner != CVM_NONE) cvm_incref(nmv->owner);
    return cvm_from_obj((void *)nmv);
}

static CvmValue mv_m_tolist(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_MEMORYVIEW) {
        cvm_set_exception(vm, "TypeError", "tolist() requires a memoryview");
        return CVM_UNBOUND;
    }
    const CvmMemoryView *mv = (const CvmMemoryView *)cvm_as_obj(args[0]);
    if (mv->released) {
        cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
        return CVM_UNBOUND;
    }
    CvmList *lst = cvm_list_new(vm, (uint32_t)mv->len);
    uint32_t itemsize = mv->hdr.aux & 0xFFU;
    char fmtcode = (char)((mv->hdr.aux >> 8) & 0xFFU);
    if (itemsize == 0) {
        for (int64_t i = 0; i < mv->len; i++) {
            cvm_list_append(vm, lst, cvm_from_smi((int64_t)mv->ptr[i * mv->stride]));
        }
        return cvm_from_obj(lst);
    }
    for (int64_t i = 0; i < mv->len; i++) {
        const uint8_t *ep = mv->ptr + i * itemsize;
        CvmValue v;
        switch (fmtcode) {
        case 'f': {
            float f;
            memcpy(&f, ep, 4);
            v = cvm_float_new(vm, (double)f);
            break;
        }
        case 'd': {
            double d;
            memcpy(&d, ep, 8);
            v = cvm_float_new(vm, d);
            break;
        }
        case 'b': case 'h': case 'i': case 'l': case 'q': {
            int64_t sv = 0;
            if (itemsize == 1) sv = (int8_t)ep[0];
            else if (itemsize == 2) { int16_t x; memcpy(&x, ep, 2); sv = x; }
            else if (itemsize == 4) { int32_t x; memcpy(&x, ep, 4); sv = x; }
            else { int64_t x; memcpy(&x, ep, 8); sv = x; }
            v = cvm_bigint_from_i64(vm, sv);
            break;
        }
        case 'c': {
            v = cvm_from_obj((void *)cvm_bytes_new(vm, ep, 1));
            break;
        }
        default: {
            uint64_t uv = 0;
            if (itemsize == 1) uv = ep[0];
            else if (itemsize == 2) { uint16_t x; memcpy(&x, ep, 2); uv = x; }
            else if (itemsize == 4) { uint32_t x; memcpy(&x, ep, 4); uv = x; }
            else { memcpy(&uv, ep, 8); }
            v = (uv <= (uint64_t)INT64_MAX) ? cvm_from_smi((int64_t)uv) : cvm_bigint_from_i64(vm, (int64_t)uv);
            break;
        }
        }
        cvm_list_append(vm, lst, v);
        cvm_decref(vm, v);
    }
    return cvm_from_obj(lst);
}

static CvmValue mv_m_release(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_MEMORYVIEW) {
        cvm_set_exception(vm, "TypeError", "release() requires a memoryview");
        return CVM_UNBOUND;
    }
    CvmMemoryView *mv = (CvmMemoryView *)cvm_as_obj(args[0]);
    if (!mv->released) {
        mv->released = 1;
        mv->ptr = NULL;
        mv->len = 0;
        if (mv->owner != CVM_UNBOUND && mv->owner != CVM_NONE) {
            cvm_decref(vm, mv->owner);
            mv->owner = CVM_NONE;
        }
    }
    return CVM_NONE;
}

/* --- Constructors --- */

static CvmValue construct_bytes_like(CvmVM *vm, const CvmValue *args, uint32_t argc, bool as_ba) {
    if (argc == 0) {
        return as_ba ? cvm_from_obj(cvm_bytearray_new(vm, NULL, 0))
                     : cvm_from_obj(cvm_bytes_new(vm, NULL, 0));
    }
    CvmValue arg = args[0];
    int64_t n = 0;
    if (cvm_val_as_i64(arg, &n)) {
        if (n < 0) {
            cvm_set_exception(vm, "ValueError", "negative count");
            return CVM_UNBOUND;
        }
        if (as_ba) {
            return cvm_from_obj(cvm_bytearray_new(vm, NULL, (uint32_t)n));
        }
        CvmBytes *b = cvm_bytes_new(vm, NULL, (uint32_t)n);
        if (n > 0) memset(b->data, 0, (size_t)n);
        return cvm_from_obj(b);
    }
    const uint8_t *bp = NULL;
    uint32_t blen = 0;
    if (cvm_bytes_view(arg, &bp, &blen)) {
        return as_ba ? cvm_from_obj(cvm_bytearray_new(vm, bp, blen))
                     : cvm_from_obj(cvm_bytes_new(vm, bp, blen));
    }
    char tmp[7];
    const char *sp = NULL;
    uint32_t slen = 0;
    if (cvm_str_view(arg, tmp, &sp, &slen)) {
        return as_ba ? cvm_from_obj(cvm_bytearray_new(vm, (const uint8_t *)sp, slen))
                     : cvm_from_obj(cvm_bytes_new(vm, (const uint8_t *)sp, slen));
    }
    /* Iterable of ints 0..255 */
    CvmValue it = cvm_get_iter(vm, arg);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    uint8_t *buf = NULL;
    uint32_t len = 0, cap = 0;
    for (;;) {
        bool ex = false;
        CvmValue item = cvm_iter_next(vm, it, &ex);
        if (ex) break;
        if (item == CVM_UNBOUND && vm->exc_pending) {
            free(buf);
            cvm_decref(vm, it);
            return CVM_UNBOUND;
        }
        int64_t iv = 0;
        bool ok = cvm_val_as_i64(item, &iv);
        cvm_decref(vm, item);
        if (!ok || iv < 0 || iv > 255) {
            free(buf);
            cvm_decref(vm, it);
            cvm_set_exception(vm, "ValueError", "bytes must be in range(0, 256)");
            return CVM_UNBOUND;
        }
        if (len == cap) {
            cap = cap ? cap * 2U : 32U;
            buf = (uint8_t *)realloc(buf, cap);
            if (!buf) abort();
        }
        buf[len++] = (uint8_t)iv;
    }
    cvm_decref(vm, it);
    CvmValue res = as_ba ? cvm_from_obj(cvm_bytearray_new(vm, buf, len))
                         : cvm_from_obj(cvm_bytes_new(vm, buf, len));
    free(buf);
    return res;
}

static CvmValue ctor_bytes(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    return construct_bytes_like(vm, args, argc, false);
}

static CvmValue ctor_bytearray(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    return construct_bytes_like(vm, args, argc, true);
}

static CvmValue ctor_memoryview(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "memoryview() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmMemoryView *mv = cvm_memoryview_new(vm, args[0]);
    if (mv == NULL) return CVM_UNBOUND;
    return cvm_from_obj(mv);
}

static void reg_bytes_meth(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, tp);
    cvm_dict_set(vm, tp->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

void cvm_bytes_register_methods(CvmVM *vm) {
    vm->type_bytes->tp_call = ctor_bytes;
    vm->type_bytearray->tp_call = ctor_bytearray;
    vm->type_memoryview->tp_call = ctor_memoryview;

    reg_bytes_meth(vm, vm->type_str, "encode", str_m_encode);

    CvmType *btypes[2] = { vm->type_bytes, vm->type_bytearray };
    for (int i = 0; i < 2; i++) {
        reg_bytes_meth(vm, btypes[i], "decode", bytes_m_decode);
        reg_bytes_meth(vm, btypes[i], "startswith", bytes_m_startswith);
        reg_bytes_meth(vm, btypes[i], "endswith", bytes_m_endswith);
        reg_bytes_meth(vm, btypes[i], "join", bytes_m_join);
        reg_bytes_meth(vm, btypes[i], "find", bytes_m_find);
        reg_bytes_meth(vm, btypes[i], "rfind", bytes_m_rfind);
        reg_bytes_meth(vm, btypes[i], "index", bytes_m_index);
        reg_bytes_meth(vm, btypes[i], "rindex", bytes_m_rindex);
        reg_bytes_meth(vm, btypes[i], "count", bytes_m_count);
        reg_bytes_meth(vm, btypes[i], "translate", bytes_m_translate);
        reg_bytes_meth(vm, btypes[i], "take_bytes", bytes_m_take_bytes);
        reg_bytes_meth(vm, btypes[i], "lower", bytes_m_lower);
        reg_bytes_meth(vm, btypes[i], "upper", bytes_m_upper);
    }
    reg_bytes_meth(vm, vm->type_bytearray, "__setitem__", bytearray_m_setitem);

    reg_bytes_meth(vm, vm->type_memoryview, "cast", mv_m_cast);
    reg_bytes_meth(vm, vm->type_memoryview, "tobytes", mv_m_tobytes);
    reg_bytes_meth(vm, vm->type_memoryview, "tolist", mv_m_tolist);
    reg_bytes_meth(vm, vm->type_memoryview, "release", mv_m_release);
}
