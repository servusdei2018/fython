//go:build cvm && cgo

#include "cvm_val.h"

#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static uint32_t fnv1a_bytes(const uint8_t *data, uint32_t len) {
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
        b->hash = fnv1a_bytes(b->data, b->len);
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
    if (mv->stride == 1) {
        return cvm_from_obj(cvm_bytes_new(vm, mv->ptr, (uint32_t)mv->len));
    }
    CvmBytes *res = cvm_bytes_new(vm, NULL, (uint32_t)mv->len);
    for (int64_t i = 0; i < mv->len; i++) {
        res->data[i] = mv->ptr[i * mv->stride];
    }
    return cvm_from_obj(res);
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
    for (int64_t i = 0; i < mv->len; i++) {
        cvm_list_append(vm, lst, cvm_from_smi((int64_t)mv->ptr[i * mv->stride]));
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
        reg_bytes_meth(vm, btypes[i], "lower", bytes_m_lower);
        reg_bytes_meth(vm, btypes[i], "upper", bytes_m_upper);
    }

    reg_bytes_meth(vm, vm->type_memoryview, "tobytes", mv_m_tobytes);
    reg_bytes_meth(vm, vm->type_memoryview, "tolist", mv_m_tolist);
    reg_bytes_meth(vm, vm->type_memoryview, "release", mv_m_release);
}
