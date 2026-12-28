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

/* Shared-buffer accessor (cold path).
 *
 * Reports the backing storage of a bytearray or a memoryview so that a native
 * extension can borrow it without copying. The stride is reported verbatim,
 * so a strided view stays strided and the buffer protocol can reject it.
 *
 * out_avail reports how many bytes are safely addressable starting at the
 * reported pointer, measured against the root owner of the storage. A caller
 * must never read past that bound.
 *
 * The owner reference is returned in out_owner with one extra reference held;
 * it must be handed back to cvm_shared_buffer_release once the borrowed view
 * is done. This keeps the backing storage alive for as long as the borrow
 * lasts. */
static inline __attribute__((always_inline)) bool cvm_shared_root_owner(
    const CvmObjHeader *h, const uint8_t **root_data, int64_t *root_len) {
    for (int depth = 0; depth < 8 && h != NULL; depth++) {
        if (h->kind == CVM_OBJ_BYTES) {
            const CvmBytes *b = (const CvmBytes *)h;
            *root_data = b->data;
            *root_len = (int64_t)b->len;
            return true;
        }
        if (h->kind == CVM_OBJ_BYTEARRAY) {
            const CvmByteArray *ba = (const CvmByteArray *)h;
            *root_data = ba->data;
            *root_len = (int64_t)ba->len;
            return true;
        }
        if (h->kind == CVM_OBJ_BYTESIO) {
            const CvmBytesIO *bio = (const CvmBytesIO *)h;
            if (bio->closed) return false;
            *root_data = bio->buf;
            *root_len = (int64_t)bio->len;
            return true;
        }
        if (h->kind == CVM_OBJ_MEMORYVIEW) {
            const CvmMemoryView *mv = (const CvmMemoryView *)h;
            if (mv->released || !cvm_is_obj(mv->owner)) return false;
            h = cvm_as_obj(mv->owner);
            continue;
        }
        if (h->kind == CVM_OBJ_INSTANCE) {
            const CvmInstance *inst = (const CvmInstance *)h;
            if (!cvm_is_obj(inst->base_val)) return false;
            h = cvm_as_obj(inst->base_val);
            continue;
        }
        return false;
    }
    return false;
}

bool cvm_shared_buffer_info(CvmValue v, const uint8_t **out_ptr, int64_t *out_len,
                             int64_t *out_stride, int *out_readonly,
                             int64_t *out_avail, CvmValue *out_owner) {
    if (!cvm_is_obj(v)) return false;
    const CvmObjHeader *h = cvm_as_obj(v);
    const uint8_t *ptr = NULL;
    int64_t len = 0;
    int64_t stride = 1;
    int readonly = 0;
    CvmValue owner = v;

    if (h->kind == CVM_OBJ_BYTEARRAY) {
        const CvmByteArray *ba = (const CvmByteArray *)h;
        ptr = ba->data;
        len = (int64_t)ba->len;
    } else if (h->kind == CVM_OBJ_MEMORYVIEW) {
        const CvmMemoryView *mv = (const CvmMemoryView *)h;
        if (mv->released) return false;
        ptr = mv->ptr;
        len = mv->len;
        stride = mv->stride;
        readonly = mv->readonly ? 1 : 0;
        if (!cvm_is_obj(mv->owner)) return false;
        owner = mv->owner;
    } else {
        return false;
    }

    /* Measure the addressable range against the root owner so that a caller
     * never reads past the storage. */
    const uint8_t *root_data = NULL;
    int64_t root_len = 0;
    int64_t avail = 0;
    if (cvm_shared_root_owner(cvm_as_obj(owner), &root_data, &root_len) &&
        root_data != NULL && ptr >= root_data) {
        avail = root_len - (int64_t)(ptr - root_data);
        if (avail < 0) avail = 0;
    }

    *out_ptr = ptr;
    *out_len = len;
    *out_stride = stride;
    *out_readonly = readonly;
    *out_avail = avail;
    cvm_incref(owner);
    *out_owner = owner;
    return true;
}

/* Releases a reference taken by cvm_shared_buffer_info. */
void cvm_shared_buffer_release(CvmVM *vm, CvmValue owner) {
    if (vm == NULL) return;
    cvm_decref(vm, owner);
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

typedef enum {
    CVM_ENC_UNKNOWN = 0,
    CVM_ENC_UTF8,
    CVM_ENC_ASCII,
    CVM_ENC_LATIN1,
    CVM_ENC_UTF8_SIG,
    CVM_ENC_UTF16,
    CVM_ENC_UTF16_LE,
    CVM_ENC_UTF16_BE,
    CVM_ENC_UTF32,
    CVM_ENC_UTF32_LE,
    CVM_ENC_UTF32_BE,
    CVM_ENC_RAW_UESC,
    CVM_ENC_UESC,
    CVM_ENC_PUNYCODE,
    CVM_ENC_IDNA,
    CVM_ENC_CP1252,
} CvmCodecEncoding;

static inline size_t cvm_ascii_lower_copy(const char *s, char *out, size_t cap) {
    if (s == NULL) return (size_t)-1;
    size_t n = 0;
    while (s[n] != '\0') {
        if (n + 1U >= cap) return (size_t)-1;
        unsigned char c = (unsigned char)s[n];
        out[n] = (char)((c >= 'A' && c <= 'Z') ? (c + 32U) : c);
        n++;
    }
    out[n] = '\0';
    return n;
}

static CvmCodecEncoding cvm_codec_encoding_kind(const char *enc) {
    if (enc == NULL || enc[0] == '\0') return CVM_ENC_UNKNOWN;
    char lc[20];
    size_t n = cvm_ascii_lower_copy(enc, lc, sizeof(lc));
    if (n == (size_t)-1) return CVM_ENC_UNKNOWN;
    switch (n) {
    case 4:
        if (memcmp(lc, "idna", 4) == 0) return CVM_ENC_IDNA;
        if (memcmp(lc, "utf8", 4) == 0) return CVM_ENC_UTF8;
        break;
    case 5:
        if (memcmp(lc, "utf-8", 5) == 0 || memcmp(lc, "utf_8", 5) == 0) return CVM_ENC_UTF8;
        if (memcmp(lc, "ascii", 5) == 0) return CVM_ENC_ASCII;
        if (memcmp(lc, "utf16", 5) == 0) return CVM_ENC_UTF16;
        if (memcmp(lc, "utf32", 5) == 0) return CVM_ENC_UTF32;
        break;
    case 6:
        if (memcmp(lc, "latin1", 6) == 0) return CVM_ENC_LATIN1;
        if (memcmp(lc, "utf-16", 6) == 0 || memcmp(lc, "utf_16", 6) == 0) return CVM_ENC_UTF16;
        if (memcmp(lc, "utf-32", 6) == 0 || memcmp(lc, "utf_32", 6) == 0) return CVM_ENC_UTF32;
        if (memcmp(lc, "cp1252", 6) == 0) return CVM_ENC_CP1252;
        break;
    case 7:
        if (memcmp(lc, "latin-1", 7) == 0) return CVM_ENC_LATIN1;
        if (memcmp(lc, "utf16le", 7) == 0) return CVM_ENC_UTF16_LE;
        if (memcmp(lc, "utf16be", 7) == 0) return CVM_ENC_UTF16_BE;
        if (memcmp(lc, "utf32le", 7) == 0) return CVM_ENC_UTF32_LE;
        if (memcmp(lc, "utf32be", 7) == 0) return CVM_ENC_UTF32_BE;
        break;
    case 11:
        if (memcmp(lc, "windows1252", 11) == 0) return CVM_ENC_CP1252;
        break;
    case 12:
        if (memcmp(lc, "windows-1252", 12) == 0 || memcmp(lc, "windows_1252", 12) == 0) return CVM_ENC_CP1252;
        break;
    case 8:
        if (memcmp(lc, "us-ascii", 8) == 0) return CVM_ENC_ASCII;
        if (memcmp(lc, "punycode", 8) == 0) return CVM_ENC_PUNYCODE;
        break;
    case 9:
        if (memcmp(lc, "utf-8-sig", 9) == 0 || memcmp(lc, "utf_8_sig", 9) == 0) return CVM_ENC_UTF8_SIG;
        if (memcmp(lc, "utf-16-le", 9) == 0 || memcmp(lc, "utf_16_le", 9) == 0) return CVM_ENC_UTF16_LE;
        if (memcmp(lc, "utf-16-be", 9) == 0 || memcmp(lc, "utf_16_be", 9) == 0) return CVM_ENC_UTF16_BE;
        if (memcmp(lc, "utf-32-le", 9) == 0 || memcmp(lc, "utf_32_le", 9) == 0) return CVM_ENC_UTF32_LE;
        if (memcmp(lc, "utf-32-be", 9) == 0 || memcmp(lc, "utf_32_be", 9) == 0) return CVM_ENC_UTF32_BE;
        if (memcmp(lc, "iso8859-1", 9) == 0) return CVM_ENC_LATIN1;
        break;
    case 10:
        if (memcmp(lc, "iso-8859-1", 10) == 0) return CVM_ENC_LATIN1;
        break;
    case 14:
        if (memcmp(lc, "unicode_escape", 14) == 0 || memcmp(lc, "unicode-escape", 14) == 0) return CVM_ENC_UESC;
        break;
    case 18:
        if (memcmp(lc, "raw_unicode_escape", 18) == 0 || memcmp(lc, "raw-unicode-escape", 18) == 0) return CVM_ENC_RAW_UESC;
        break;
    default:
        break;
    }
    return CVM_ENC_UNKNOWN;
}

enum CvmCodecErr { CVM_CODEC_STRICT = 0, CVM_CODEC_IGNORE, CVM_CODEC_REPLACE, CVM_CODEC_SURROGATEESCAPE, CVM_CODEC_SURROGATEPASS, CVM_CODEC_BACKSLASHREPLACE, CVM_CODEC_XMLCHARREFREPLACE, CVM_CODEC_UNKNOWN = -1 };

static int cvm_codec_err_kind(const char *errs) {
    if (errs == NULL || errs[0] == '\0') return CVM_CODEC_STRICT;
    char lc[18];
    size_t n = cvm_ascii_lower_copy(errs, lc, sizeof(lc));
    if (n == (size_t)-1) return CVM_CODEC_UNKNOWN;
    switch (n) {
    case 6:
        if (memcmp(lc, "strict", 6) == 0) return CVM_CODEC_STRICT;
        if (memcmp(lc, "ignore", 6) == 0) return CVM_CODEC_IGNORE;
        break;
    case 7:
        if (memcmp(lc, "replace", 7) == 0) return CVM_CODEC_REPLACE;
        break;
    case 13:
        if (memcmp(lc, "surrogatepass", 13) == 0) return CVM_CODEC_SURROGATEPASS;
        break;
    case 15:
        if (memcmp(lc, "surrogateescape", 15) == 0) return CVM_CODEC_SURROGATEESCAPE;
        break;
    case 16:
        if (memcmp(lc, "backslashreplace", 16) == 0) return CVM_CODEC_BACKSLASHREPLACE;
        break;
    case 17:
        if (memcmp(lc, "xmlcharrefreplace", 17) == 0) return CVM_CODEC_XMLCHARREFREPLACE;
        break;
    default:
        break;
    }
    return CVM_CODEC_UNKNOWN;
}

/* --- Custom codec error handlers (cold) --- */

static uint32_t cvm_utf8_decode_unit(const uint8_t *data, uint32_t len, uint32_t i,
                                     uint32_t *cp, bool *valid, bool allow_surr);

typedef struct CvmCodecBuf {
    uint8_t *data;
    uint32_t len;
    uint32_t cap;
} CvmCodecBuf;

CVM_COLD_HELPER static void cvm_codec_buf_reserve(CvmCodecBuf *b, uint32_t extra) {
    uint64_t need = (uint64_t)b->len + (uint64_t)extra + 1U;
    if (need <= (uint64_t)b->cap) return;
    uint32_t cap = (b->cap != 0U) ? b->cap : 64U;
    while ((uint64_t)cap < need) {
        if (cap > 0x40000000U) { cap = (uint32_t)need; break; }
        cap *= 2U;
    }
    uint8_t *p = (uint8_t *)realloc(b->data, cap);
    if (p == NULL) abort();
    b->data = p;
    b->cap = cap;
}

CVM_COLD_HELPER static void cvm_codec_buf_append(CvmCodecBuf *b, const uint8_t *data, uint32_t len) {
    if (len == 0U) return;
    cvm_codec_buf_reserve(b, len);
    memcpy(b->data + b->len, data, len);
    b->len += len;
}

CVM_COLD_HELPER static bool cvm_codec_lookup_custom(CvmVM *vm, const char *errs, CvmValue *out_owned) {
    if (vm->codec_error_handlers == NULL || errs == NULL || errs[0] == '\0') return false;
    CvmValue k = cvm_string_new(vm, errs, (uint32_t)strlen(errs));
    CvmValue hv = CVM_UNBOUND;
    bool found = cvm_dict_get(vm->codec_error_handlers, k, &hv);
    cvm_decref(vm, k);
    if (!found || hv == CVM_UNBOUND) return false;
    cvm_incref(hv);
    *out_owned = hv;
    return true;
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_register_error(CvmVM *vm, const CvmValue *args,
                                                         uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "register_error() takes exactly 2 arguments");
        return CVM_UNBOUND;
    }
    char tmp[8];
    const char *np;
    uint32_t nl;
    if (!cvm_str_view(args[0], tmp, &np, &nl)) {
        cvm_set_exception(vm, "TypeError", "error handler name must be str");
        return CVM_UNBOUND;
    }
    if (vm->codec_error_handlers == NULL) {
        vm->codec_error_handlers = cvm_dict_new(vm, 8);
    }
    CvmValue k = cvm_string_new(vm, np, nl);
    cvm_dict_set(vm, vm->codec_error_handlers, k, args[1]);
    cvm_decref(vm, k);
    return CVM_NONE;
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_lookup_error(CvmVM *vm, const CvmValue *args,
                                                       uint32_t argc, CvmDict *kw) {
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "lookup_error() takes exactly 1 argument");
        return CVM_UNBOUND;
    }
    char tmp[8];
    const char *np = NULL;
    uint32_t nl = 0;
    if (!cvm_str_view(args[0], tmp, &np, &nl)) {
        cvm_set_exception(vm, "TypeError", "error handler name must be str");
        return CVM_UNBOUND;
    }
    if (vm->codec_error_handlers != NULL) {
        CvmValue hv = CVM_UNBOUND;
        if (cvm_dict_get(vm->codec_error_handlers, args[0], &hv) && hv != CVM_UNBOUND) {
            cvm_incref(hv);
            return hv;
        }
    }
    if (vm->codec_lookup_fallback != CVM_UNBOUND) {
        return cvm_call_value(vm, vm->codec_lookup_fallback, args, argc, kw);
    }
    {
        char msg[128];
        snprintf(msg, sizeof(msg), "unknown error handler name '%.*s'",
                 (int)(nl < 80U ? nl : 80U), np != NULL ? np : "");
        cvm_set_exception(vm, "LookupError", msg);
    }
    return CVM_UNBOUND;
}

/* --- Built-in _codecs error handlers --- */

__attribute__((noinline, cold))
static CvmValue cvm_codec_reraise(CvmVM *vm, CvmValue exc) {
    if (cvm_is_obj(exc) && cvm_as_obj(exc)->kind == CVM_OBJ_EXC) {
        const CvmException *e = (const CvmException *)cvm_as_obj(exc);
        const char *tn = "Exception";
        char tbuf[8];
        if (e->exc_type != NULL) {
            const char *tp = NULL; uint32_t tl = 0;
            if (cvm_str_view(e->exc_type->name, tbuf, &tp, &tl) && tp != NULL) tn = tp;
        }
        cvm_set_exception_val(vm, exc, tn, "");
        return CVM_UNBOUND;
    }
    cvm_set_exception(vm, "TypeError", "exception must be a UnicodeError instance");
    return CVM_UNBOUND;
}

__attribute__((noinline, cold))
static bool cvm_codec_exc_bounds(CvmVM *vm, CvmValue exc, CvmValue *out_obj,
                                 int64_t *out_start, int64_t *out_end, bool *is_decode) {
    if (!cvm_is_obj(exc) || cvm_as_obj(exc)->kind != CVM_OBJ_EXC) {
        cvm_set_exception(vm, "TypeError", "don't know how to handle non-exception in error callback");
        return false;
    }
    const CvmException *e = (const CvmException *)cvm_as_obj(exc);
    *is_decode = (e->exc_type != NULL && vm->type_unicode_decode_error != NULL &&
                  cvm_type_is_subclass(e->exc_type, vm->type_unicode_decode_error));
    CvmValue k_obj = cvm_string_new(vm, "object", 6);
    CvmValue k_start = cvm_string_new(vm, "start", 5);
    CvmValue k_end = cvm_string_new(vm, "end", 3);
    CvmValue vo = cvm_getattr(vm, exc, k_obj);
    CvmValue vs = (vo != CVM_UNBOUND) ? cvm_getattr(vm, exc, k_start) : CVM_UNBOUND;
    CvmValue ve = (vs != CVM_UNBOUND) ? cvm_getattr(vm, exc, k_end) : CVM_UNBOUND;
    cvm_decref(vm, k_obj);
    cvm_decref(vm, k_start);
    cvm_decref(vm, k_end);
    if (vo == CVM_UNBOUND || vs == CVM_UNBOUND || ve == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        if (vo != CVM_UNBOUND) { cvm_decref(vm, vo); vo = CVM_UNBOUND; }
        if (vs != CVM_UNBOUND) { cvm_decref(vm, vs); vs = CVM_UNBOUND; }
        if (ve != CVM_UNBOUND) { cvm_decref(vm, ve); ve = CVM_UNBOUND; }
        if (e->args != NULL && e->args->len == 5) {
            vo = e->args->items[1]; cvm_incref(vo);
            vs = e->args->items[2]; cvm_incref(vs);
            ve = e->args->items[3]; cvm_incref(ve);
        } else {
            cvm_set_exception(vm, "AttributeError", "UnicodeError missing object/start/end");
            return false;
        }
    }
    int64_t s = 0, en = 0;
    bool ok = cvm_val_as_i64(vs, &s) && cvm_val_as_i64(ve, &en);
    cvm_decref(vm, vs);
    cvm_decref(vm, ve);
    if (!ok) {
        cvm_decref(vm, vo);
        cvm_set_exception(vm, "TypeError", "start/end must be integers");
        return false;
    }
    *out_obj = vo;
    *out_start = s;
    *out_end = en;
    return true;
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_pair(CvmVM *vm, CvmValue repl, int64_t end) {
    CvmTuple *t = cvm_tuple_new(vm, 2);
    t->items[0] = repl; /* steals ref */
    t->items[1] = cvm_from_smi(end);
    cvm_tuple_finalize_gc(vm, t);
    return cvm_from_obj(t);
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_err_strict(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "strict_errors() takes exactly 1 argument");
        return CVM_UNBOUND;
    }
    return cvm_codec_reraise(vm, args[0]);
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_err_ignore(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "ignore_errors() takes exactly 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue obj = CVM_UNBOUND;
    int64_t start = 0, end = 0;
    bool is_dec = false;
    if (!cvm_codec_exc_bounds(vm, args[0], &obj, &start, &end, &is_dec)) return CVM_UNBOUND;
    cvm_decref(vm, obj);
    return cvm_codec_pair(vm, cvm_string_new(vm, "", 0), end);
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_err_replace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "replace_errors() takes exactly 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue obj = CVM_UNBOUND;
    int64_t start = 0, end = 0;
    bool is_dec = false;
    if (!cvm_codec_exc_bounds(vm, args[0], &obj, &start, &end, &is_dec)) return CVM_UNBOUND;
    cvm_decref(vm, obj);
    if (is_dec) {
        static const char fffd[3] = { (char)0xEF, (char)0xBF, (char)0xBD };
        return cvm_codec_pair(vm, cvm_string_new(vm, fffd, 3), end);
    }
    int64_t n = (end > start) ? (end - start) : 0;
    if (n <= 0) return cvm_codec_pair(vm, cvm_string_new(vm, "", 0), end);
    char *buf = (char *)malloc((size_t)n);
    if (!buf) abort();
    memset(buf, '?', (size_t)n);
    CvmValue s = cvm_string_new(vm, buf, (uint32_t)n);
    free(buf);
    return cvm_codec_pair(vm, s, end);
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_err_xmlcharrefreplace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "xmlcharrefreplace_errors() takes exactly 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue obj = CVM_UNBOUND;
    int64_t start = 0, end = 0;
    bool is_dec = false;
    if (!cvm_codec_exc_bounds(vm, args[0], &obj, &start, &end, &is_dec)) return CVM_UNBOUND;
    if (is_dec) {
        cvm_decref(vm, obj);
        cvm_set_exception(vm, "TypeError", "don't know how to handle UnicodeDecodeError in error callback");
        return CVM_UNBOUND;
    }
    char tmp[8]; const char *sp = NULL; uint32_t sl = 0;
    if (!cvm_str_view(obj, tmp, &sp, &sl)) {
        cvm_decref(vm, obj);
        cvm_set_exception(vm, "TypeError", "object must be str");
        return CVM_UNBOUND;
    }
    size_t cap = 64, len = 0;
    char *out = (char *)malloc(cap);
    if (!out) abort();
    uint32_t pos = 0;
    int64_t cp_idx = 0;
    while (pos < sl && cp_idx < end) {
        uint32_t cp = 0;
        bool valid = false;
        uint32_t adv = cvm_utf8_decode_unit((const uint8_t *)sp, sl, pos, &cp, &valid, true);
        if (adv == 0) { cp = (uint8_t)sp[pos]; adv = 1; }
        if (cp_idx >= start) {
            char ent[24];
            int el = snprintf(ent, sizeof(ent), "&#%u;", cp);
            if (len + (size_t)el + 1 > cap) {
                cap = (len + (size_t)el + 1) * 2;
                out = (char *)realloc(out, cap);
                if (!out) abort();
            }
            memcpy(out + len, ent, (size_t)el);
            len += (size_t)el;
        }
        pos += adv;
        cp_idx++;
    }
    cvm_decref(vm, obj);
    CvmValue s = cvm_string_new(vm, out, (uint32_t)len);
    free(out);
    return cvm_codec_pair(vm, s, end);
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_err_backslashreplace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "backslashreplace_errors() takes exactly 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue obj = CVM_UNBOUND;
    int64_t start = 0, end = 0;
    bool is_dec = false;
    if (!cvm_codec_exc_bounds(vm, args[0], &obj, &start, &end, &is_dec)) return CVM_UNBOUND;
    size_t cap = 64, len = 0;
    char *out = (char *)malloc(cap);
    if (!out) abort();
    if (is_dec) {
        const uint8_t *bp = NULL; uint32_t bl = 0;
        if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_BYTES) {
            const CvmBytes *b = (const CvmBytes *)cvm_as_obj(obj);
            bp = b->data; bl = b->len;
        } else if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_BYTEARRAY) {
            const CvmByteArray *b = (const CvmByteArray *)cvm_as_obj(obj);
            bp = b->data; bl = b->len;
        }
        for (int64_t i = start; i < end && i >= 0 && (uint32_t)i < bl; i++) {
            char esc[8];
            int el = snprintf(esc, sizeof(esc), "\\x%02x", (unsigned)bp[i]);
            if (len + (size_t)el + 1 > cap) {
                cap = (len + (size_t)el + 1) * 2;
                out = (char *)realloc(out, cap);
                if (!out) abort();
            }
            memcpy(out + len, esc, (size_t)el);
            len += (size_t)el;
        }
    } else {
        char tmp[8]; const char *sp = NULL; uint32_t sl = 0;
        if (cvm_str_view(obj, tmp, &sp, &sl)) {
            uint32_t pos = 0;
            int64_t cp_idx = 0;
            while (pos < sl && cp_idx < end) {
                uint32_t cp = 0;
                bool valid = false;
                uint32_t adv = cvm_utf8_decode_unit((const uint8_t *)sp, sl, pos, &cp, &valid, true);
                if (adv == 0) { cp = (uint8_t)sp[pos]; adv = 1; }
                if (cp_idx >= start) {
                    char esc[16];
                    int el = (cp < 0x100U) ? snprintf(esc, sizeof(esc), "\\x%02x", cp)
                           : (cp < 0x10000U) ? snprintf(esc, sizeof(esc), "\\u%04x", cp)
                           : snprintf(esc, sizeof(esc), "\\U%08x", cp);
                    if (len + (size_t)el + 1 > cap) {
                        cap = (len + (size_t)el + 1) * 2;
                        out = (char *)realloc(out, cap);
                        if (!out) abort();
                    }
                    memcpy(out + len, esc, (size_t)el);
                    len += (size_t)el;
                }
                pos += adv;
                cp_idx++;
            }
        }
    }
    cvm_decref(vm, obj);
    CvmValue s = cvm_string_new(vm, out, (uint32_t)len);
    free(out);
    return cvm_codec_pair(vm, s, end);
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_err_delegate(CvmVM *vm, const char *name, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (vm->codec_lookup_fallback != CVM_UNBOUND) {
        CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
        CvmValue fn = cvm_call_value(vm, vm->codec_lookup_fallback, &nv, 1, NULL);
        cvm_decref(vm, nv);
        if (fn == CVM_UNBOUND) return CVM_UNBOUND;
        CvmValue res = cvm_call_value(vm, fn, args, argc, kw);
        cvm_decref(vm, fn);
        return res;
    }
    return cvm_codec_err_backslashreplace(vm, args, argc, kw);
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_err_namereplace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return cvm_codec_err_delegate(vm, "namereplace", args, argc, kw);
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_err_surrogateescape(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return cvm_codec_err_delegate(vm, "surrogateescape", args, argc, kw);
}

__attribute__((noinline, cold))
static CvmValue cvm_codec_err_surrogatepass(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return cvm_codec_err_delegate(vm, "surrogatepass", args, argc, kw);
}

__attribute__((noinline, cold))
static void cvm_codecs_reg_builtin_err(CvmVM *vm, const char *name, CvmNativeFn fn) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmValue existing = CVM_UNBOUND;
    if (!cvm_dict_get(vm->codec_error_handlers, k, &existing) || existing == CVM_UNBOUND) {
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, k);
        cvm_dict_set(vm, vm->codec_error_handlers, k, cvm_from_obj(bf));
        cvm_decref(vm, cvm_from_obj(bf));
    }
    cvm_decref(vm, k);
}

__attribute__((noinline, cold))
void cvm_codecs_install_builtin_errs(CvmVM *vm) {
    if (vm->codec_error_handlers == NULL) {
        vm->codec_error_handlers = cvm_dict_new(vm, 16);
    }
    cvm_codecs_reg_builtin_err(vm, "strict", cvm_codec_err_strict);
    cvm_codecs_reg_builtin_err(vm, "ignore", cvm_codec_err_ignore);
    cvm_codecs_reg_builtin_err(vm, "replace", cvm_codec_err_replace);
    cvm_codecs_reg_builtin_err(vm, "xmlcharrefreplace", cvm_codec_err_xmlcharrefreplace);
    cvm_codecs_reg_builtin_err(vm, "backslashreplace", cvm_codec_err_backslashreplace);
    cvm_codecs_reg_builtin_err(vm, "namereplace", cvm_codec_err_namereplace);
    cvm_codecs_reg_builtin_err(vm, "surrogateescape", cvm_codec_err_surrogateescape);
    cvm_codecs_reg_builtin_err(vm, "surrogatepass", cvm_codec_err_surrogatepass);
}

void cvm_codecs_install(CvmVM *vm, CvmValue module) {
    if (!cvm_is_obj(module) || cvm_as_obj(module)->kind != CVM_OBJ_MODULE) return;
    CvmDict *d = ((CvmModule *)cvm_as_obj(module))->dict;
    if (d == NULL) return;
    CvmValue kl = cvm_string_new(vm, "lookup_error", 12);
    if (vm->codec_lookup_fallback == CVM_UNBOUND) {
        CvmValue existing = CVM_UNBOUND;
        if (cvm_dict_get(d, kl, &existing) && existing != CVM_UNBOUND) {
            cvm_incref(existing);
            vm->codec_lookup_fallback = existing;
        }
    }
    CvmValue kr = cvm_string_new(vm, "register_error", 14);
    CvmValue nr = cvm_string_new(vm, "register_error", 14);
    CvmBuiltinFn *br = cvm_builtin_fn_new(vm, cvm_codec_register_error, nr);
    cvm_dict_set(vm, d, kr, cvm_from_obj(br));
    cvm_decref(vm, cvm_from_obj(br));
    cvm_decref(vm, nr);
    cvm_decref(vm, kr);
    CvmValue nl = cvm_string_new(vm, "lookup_error", 12);
    CvmBuiltinFn *bl = cvm_builtin_fn_new(vm, cvm_codec_lookup_error, nl);
    cvm_dict_set(vm, d, kl, cvm_from_obj(bl));
    cvm_decref(vm, cvm_from_obj(bl));
    cvm_decref(vm, nl);
    cvm_decref(vm, kl);
}

CVM_COLD_HELPER static CvmValue cvm_codec_error_obj(CvmVM *vm, bool is_encode,
                                                    const char *encoding,
                                                    const uint8_t *data, uint32_t len,
                                                    uint32_t start, uint32_t end,
                                                    const char *reason) {
    CvmValue vals[5];
    uint32_t elen = (encoding != NULL) ? (uint32_t)strlen(encoding) : 0U;
    uint32_t rlen = (reason != NULL) ? (uint32_t)strlen(reason) : 0U;
    vals[0] = cvm_string_new(vm, encoding != NULL ? encoding : "", elen);
    if (is_encode) {
        vals[1] = cvm_string_new(vm, data != NULL ? (const char *)data : "", len);
    } else {
        vals[1] = cvm_from_obj(cvm_bytes_new(vm, data, len));
    }
    vals[2] = cvm_from_smi((int64_t)start);
    vals[3] = cvm_from_smi((int64_t)end);
    vals[4] = cvm_string_new(vm, reason != NULL ? reason : "", rlen);
    CvmTuple *args = cvm_tuple_new_items(vm, vals, 5);
    CvmType *tp = is_encode ? vm->type_unicode_encode_error : vm->type_unicode_decode_error;
    if (tp == NULL) tp = vm->type_unicode_error;
    CvmException *exc = cvm_exception_new(vm, tp, args);
    static const char *attr_names[5] = { "encoding", "object", "start", "end", "reason" };
    exc->dict = cvm_dict_new(vm, 8);
    for (int i = 0; i < 5; i++) {
        CvmValue k = cvm_string_new(vm, attr_names[i], (uint32_t)strlen(attr_names[i]));
        cvm_dict_set(vm, exc->dict, k, args->items[i]);
        cvm_decref(vm, k);
    }
    cvm_decref(vm, cvm_from_obj(args));
    return cvm_from_obj(exc);
}

CVM_COLD_HELPER static bool cvm_codec_call_error_handler(
    CvmVM *vm, CvmValue handler, bool is_encode,
    const char *encoding, const uint8_t *data, uint32_t len,
    uint32_t start, uint32_t end, const char *reason,
    uint32_t pos_limit, CvmValue *out_repl, uint32_t *out_pos) {
    CvmValue err = cvm_codec_error_obj(vm, is_encode, encoding, data, len, start, end, reason);
    if (err == CVM_UNBOUND) return false;
    CvmValue cargs[1] = { err };
    CvmValue res = cvm_call_value(vm, handler, cargs, 1, NULL);
    cvm_decref(vm, err);
    if (res == CVM_UNBOUND) return false;
    bool is_seq = cvm_is_obj(res) && cvm_as_obj(res)->kind == CVM_OBJ_TUPLE;
    if (!is_seq && cvm_is_obj(res) && cvm_as_obj(res)->kind == CVM_OBJ_LIST) is_seq = true;
    uint32_t rlen = 0;
    if (is_seq) {
        if (cvm_as_obj(res)->kind == CVM_OBJ_TUPLE) {
            rlen = ((const CvmTuple *)cvm_as_obj(res))->len;
        } else {
            rlen = ((const CvmList *)cvm_as_obj(res))->len;
        }
    }
    if (!is_seq || rlen != 2U) {
        cvm_decref(vm, res);
        cvm_set_exception(vm, "TypeError", "codec error handler must return a tuple (replacement, new position)");
        return false;
    }
    CvmValue repl = CVM_UNBOUND, posv = CVM_UNBOUND;
    if (cvm_as_obj(res)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *t = (CvmTuple *)cvm_as_obj(res);
        repl = t->items[0];
        posv = t->items[1];
    } else {
        CvmList *l = (CvmList *)cvm_as_obj(res);
        repl = l->items[0];
        posv = l->items[1];
    }
    bool ok_repl;
    if (is_encode) {
        const uint8_t *rp = NULL;
        uint32_t rl = 0;
        ok_repl = cvm_bytes_view(repl, &rp, &rl);
        (void)rp;
        (void)rl;
    } else {
        char rtmp[8];
        const char *rp = NULL;
        uint32_t rl = 0;
        ok_repl = cvm_str_view(repl, rtmp, &rp, &rl);
        (void)rp;
        (void)rl;
    }
    int64_t newpos = 0;
    bool ok_pos = cvm_val_as_i64(posv, &newpos) && newpos >= 0 && (uint64_t)newpos <= (uint64_t)pos_limit;
    if (!ok_repl || !ok_pos) {
        cvm_decref(vm, res);
        if (!ok_repl) {
            cvm_set_exception(vm, "TypeError", is_encode
                ? "encoding error handler must return (bytes, int) tuple"
                : "decoding error handler must return (str, int) tuple");
        } else {
            cvm_set_exception(vm, "ValueError", "error handler returned invalid position");
        }
        return false;
    }
    cvm_incref(repl);
    *out_repl = repl;
    *out_pos = (uint32_t)newpos;
    cvm_decref(vm, res);
    return true;
}

CVM_COLD_HELPER static const char *cvm_utf8_bad_reason(const uint8_t *data, uint32_t len,
                                                      uint32_t i, uint32_t unit) {
    uint8_t b0 = data[i];
    if (b0 >= 0xC2U && b0 <= 0xF4U) {
        if (i + 1U >= len) return "unexpected end of data";
        uint8_t b1 = data[i + 1U];
        if (b1 < 0x80U || b1 > 0xBFU) {
            if (unit <= 1U) return "invalid continuation byte";
        }
        if (i + unit >= len && unit < 4U) {
            /* A valid prefix cut off by end-of-input. */
            uint32_t need = (b0 <= 0xDFU) ? 2U : (b0 <= 0xEFU) ? 3U : 4U;
            if (unit < need) return "unexpected end of data";
        }
        return "invalid continuation byte";
    }
    return "invalid start byte";
}

CVM_COLD_HELPER static CvmValue cvm_decode_custom_errors(CvmVM *vm, const uint8_t *data,
                                                         uint32_t len, const char *encoding,
                                                         CvmCodecEncoding enc_kind,
                                                         const char *errs, CvmValue handler) {
    (void)errs;
    const char *enc_name = (encoding != NULL && encoding[0] != '\0') ? encoding : "utf-8";
    CvmCodecBuf out = { NULL, 0, 0 };
    if (enc_kind == CVM_ENC_ASCII) {
        for (uint32_t i = 0; i < len;) {
            uint8_t c = data[i];
            if (c < 0x80U) {
                cvm_codec_buf_append(&out, &c, 1U);
                i++;
                continue;
            }
            CvmValue repl = CVM_UNBOUND;
            uint32_t newpos = 0;
            if (!cvm_codec_call_error_handler(vm, handler, false, enc_name, data, len,
                                              i, i + 1U, "ordinal not in range(128)",
                                              len, &repl, &newpos)) {
                free(out.data);
                cvm_decref(vm, handler);
                return CVM_UNBOUND;
            }
            char stmp[8];
            const char *sp = NULL;
            uint32_t sl = 0;
            if (cvm_str_view(repl, stmp, &sp, &sl)) {
                cvm_codec_buf_append(&out, (const uint8_t *)sp, sl);
            }
            cvm_decref(vm, repl);
            i = (newpos > i) ? newpos : i + 1U;
        }
    } else {
        for (uint32_t i = 0; i < len;) {
            uint32_t cp = 0;
            bool valid = false;
            uint32_t unit = cvm_utf8_decode_unit(data, len, i, &cp, &valid, false);
            if (valid) {
                cvm_codec_buf_append(&out, data + i, unit);
                i += unit;
                continue;
            }
            const char *reason = cvm_utf8_bad_reason(data, len, i, unit);
            CvmValue repl = CVM_UNBOUND;
            uint32_t newpos = 0;
            if (!cvm_codec_call_error_handler(vm, handler, false, enc_name, data, len,
                                              i, i + unit, reason,
                                              len, &repl, &newpos)) {
                free(out.data);
                cvm_decref(vm, handler);
                return CVM_UNBOUND;
            }
            char stmp[8];
            const char *sp = NULL;
            uint32_t sl = 0;
            if (cvm_str_view(repl, stmp, &sp, &sl)) {
                cvm_codec_buf_append(&out, (const uint8_t *)sp, sl);
            }
            cvm_decref(vm, repl);
            i = (newpos > i) ? newpos : i + unit;
        }
    }
    CvmValue result = cvm_string_new(vm, out.data != NULL ? (const char *)out.data : "", out.len);
    free(out.data);
    cvm_decref(vm, handler);
    return result;
}

CVM_COLD_HELPER static CvmValue cvm_encode_custom_errors(CvmVM *vm, const uint8_t *data,
                                                         uint32_t sl, const char *encoding,
                                                         CvmCodecEncoding enc_kind,
                                                         CvmValue handler) {
    const char *enc_name = (enc_kind == CVM_ENC_ASCII) ? "ascii"
        : (enc_kind == CVM_ENC_LATIN1) ? "latin-1"
        : (enc_kind == CVM_ENC_UTF8_SIG) ? "utf-8-sig" : "utf-8";
    CvmCodecBuf out = { NULL, 0, 0 };
    if (enc_kind == CVM_ENC_UTF8_SIG) {
        static const uint8_t bom[3] = { 0xEFU, 0xBBU, 0xBFU };
        cvm_codec_buf_append(&out, bom, 3U);
    }
    /* Build byte offsets of codepoint boundaries in the stored string. */
    uint32_t cap = sl + 1U;
    uint32_t *offs = (uint32_t *)malloc((size_t)cap * sizeof(uint32_t));
    if (offs == NULL) abort();
    uint32_t ncp = 0;
    uint32_t i = 0;
    while (i < sl) {
        offs[ncp++] = i;
        uint32_t cp = 0;
        bool valid = false;
        uint32_t unit = cvm_utf8_decode_unit(data, sl, i, &cp, &valid, true);
        if (unit == 0U) unit = 1U;
        i += unit;
    }
    offs[ncp] = sl;
    i = 0;
    (void)encoding;
    while (i < ncp) {
        uint32_t cp = 0;
        bool valid = false;
        (void)cvm_utf8_decode_unit(data, sl, offs[i], &cp, &valid, true);
        bool err = false;
        if (enc_kind == CVM_ENC_ASCII) {
            err = cp >= 0x80U;
        } else if (enc_kind == CVM_ENC_LATIN1) {
            err = cp >= 0x100U;
        } else {
            err = valid && cp >= 0xD800U && cp <= 0xDFFFU;
        }
        if (!err) {
            cvm_codec_buf_append(&out, data + offs[i], offs[i + 1U] - offs[i]);
            i++;
            continue;
        }
        const char *reason = "surrogates not allowed";
        if (enc_kind == CVM_ENC_ASCII) reason = "ordinal not in range(128)";
        else if (enc_kind == CVM_ENC_LATIN1) reason = "ordinal not in range(256)";
        CvmValue repl = CVM_UNBOUND;
        uint32_t newpos = 0;
        if (!cvm_codec_call_error_handler(vm, handler, true, enc_name, data, sl,
                                          i, i + 1U, reason,
                                          ncp, &repl, &newpos)) {
            free(offs);
            free(out.data);
            cvm_decref(vm, handler);
            return CVM_UNBOUND;
        }
        const uint8_t *rp = NULL;
        uint32_t rl = 0;
        if (cvm_bytes_view(repl, &rp, &rl)) {
            cvm_codec_buf_append(&out, rp, rl);
        }
        cvm_decref(vm, repl);
        i = (newpos > i) ? newpos : i + 1U;
    }
    free(offs);
    CvmValue result = cvm_from_obj(cvm_bytes_new(vm, out.data != NULL ? out.data : (const uint8_t *)"", out.len));
    free(out.data);
    cvm_decref(vm, handler);
    return result;
}

static bool cvm_str_is_pure_ascii(const uint8_t *data, uint32_t len);

/* Format cp as \xXX, \uXXXX or \UXXXXXXXX (lowercase hex), CPython style. */
static uint32_t cvm_escape_cp(char *out, uint32_t cp) {
    const char *hexd = "0123456789abcdef";
    if (cp < 0x100U) {
        out[0] = '\\'; out[1] = 'x';
        out[2] = hexd[(cp >> 4) & 0xFU]; out[3] = hexd[cp & 0xFU];
        return 4;
    }
    if (cp < 0x10000U) {
        out[0] = '\\'; out[1] = 'u';
        for (int s = 12; s >= 0; s -= 4) out[2 + (12 - s) / 4] = hexd[(cp >> s) & 0xFU];
        return 6;
    }
    out[0] = '\\'; out[1] = 'U';
    for (int s = 28; s >= 0; s -= 4) out[2 + (28 - s) / 4] = hexd[(cp >> s) & 0xFU];
    return 10;
}

static uint32_t cvm_xmlcharref_cp(char *out, uint32_t cp) {
    char tmp[16];
    int n = snprintf(tmp, sizeof(tmp), "&#%u;", cp);
    memcpy(out, tmp, (size_t)n);
    return (uint32_t)n;
}

static uint32_t cvm_utf8_encode_cp(char *out, uint32_t cp) {
    if (cp < 0x80U) { out[0] = (char)cp; return 1; }
    if (cp < 0x800U) {
        out[0] = (char)(0xC0U | (cp >> 6));
        out[1] = (char)(0x80U | (cp & 0x3FU));
        return 2;
    }
    if (cp < 0x10000U) {
        out[0] = (char)(0xE0U | (cp >> 12));
        out[1] = (char)(0x80U | ((cp >> 6) & 0x3FU));
        out[2] = (char)(0x80U | (cp & 0x3FU));
        return 3;
    }
    out[0] = (char)(0xF0U | (cp >> 18));
    out[1] = (char)(0x80U | ((cp >> 12) & 0x3FU));
    out[2] = (char)(0x80U | ((cp >> 6) & 0x3FU));
    out[3] = (char)(0x80U | (cp & 0x3FU));
    return 4;
}

static uint32_t cvm_utf8_decode_unit(const uint8_t *data, uint32_t len, uint32_t i,
                                     uint32_t *cp, bool *valid, bool allow_surr);

__attribute__((noinline))
static uint32_t cvm_puny_adapt(uint32_t delta, uint32_t numpoints, bool first) {
    delta = first ? delta / 700U : delta / 2U;
    delta += delta / numpoints;
    uint32_t k = 0;
    while (delta > ((36U - 1U) * 26U) / 2U) {
        delta /= 35U;
        k += 36U;
    }
    return k + (36U - 1U + 1U) * delta / (delta + 38U);
}

__attribute__((noinline))
static char cvm_puny_digit(uint32_t d) {
    return (char)(d < 26U ? ('a' + d) : ('0' + d - 26U));
}

__attribute__((noinline))
static int cvm_puny_digit_value(uint8_t c) {
    if (c >= 'a' && c <= 'z') return (int)(c - 'a');
    if (c >= 'A' && c <= 'Z') return (int)(c - 'A');
    if (c >= '0' && c <= '9') return (int)(c - '0') + 26;
    return -1;
}

__attribute__((noinline))
static uint32_t cvm_puny_encode_runes(const uint32_t *cp, uint32_t n, uint8_t **out) {
    uint32_t cap = n * 12U + 32U;
    uint8_t *buf = (uint8_t *)malloc(cap);
    if (!buf) abort();
    uint32_t len = 0;
    uint32_t basic = 0;
    for (uint32_t i = 0; i < n; i++) {
        if (cp[i] < 0x80U) {
            if (len + 1U >= cap) { cap *= 2U; buf = (uint8_t *)realloc(buf, cap); if (!buf) abort(); }
            buf[len++] = (uint8_t)cp[i];
            basic++;
        }
    }
    uint32_t h = basic;
    if (basic > 0) {
        if (len + 1U >= cap) { cap *= 2U; buf = (uint8_t *)realloc(buf, cap); if (!buf) abort(); }
        buf[len++] = (uint8_t)'-';
    }
    uint32_t nn = 128U, delta = 0, bias = 72U;
    while (h < n) {
        uint32_t m = 0xFFFFFFFFU;
        for (uint32_t i = 0; i < n; i++) {
            if (cp[i] >= nn && cp[i] < m) m = cp[i];
        }
        delta += (m - nn) * (h + 1U);
        nn = m;
        for (uint32_t i = 0; i < n; i++) {
            if (cp[i] < nn) {
                delta++;
            } else if (cp[i] == nn) {
                uint32_t q = delta;
                for (uint32_t k = 36U;; k += 36U) {
                    int32_t t = (int32_t)k - (int32_t)bias;
                    if (t < 1) t = 1;
                    else if (t > 26) t = 26;
                    if (q < (uint32_t)t) break;
                    if (len + 1U >= cap) { cap *= 2U; buf = (uint8_t *)realloc(buf, cap); if (!buf) abort(); }
                    buf[len++] = (uint8_t)cvm_puny_digit((uint32_t)t + (q - (uint32_t)t) % (36U - (uint32_t)t));
                    q = (q - (uint32_t)t) / (36U - (uint32_t)t);
                }
                if (len + 1U >= cap) { cap *= 2U; buf = (uint8_t *)realloc(buf, cap); if (!buf) abort(); }
                buf[len++] = (uint8_t)cvm_puny_digit(q);
                bias = cvm_puny_adapt(delta, h + 1U, h == basic);
                delta = 0;
                h++;
            }
        }
        delta++;
        nn++;
    }
    *out = buf;
    return len;
}

__attribute__((noinline))
static bool cvm_puny_decode_bytes(const uint8_t *in, uint32_t len, uint8_t **out, uint32_t *out_len) {
    uint32_t *cp = (uint32_t *)malloc(((size_t)len + 1U) * sizeof(uint32_t));
    if (!cp) abort();
    uint32_t n = 0;
    uint32_t pos = 0;
    bool has_delim = false;
    uint32_t delim = 0;
    for (uint32_t i = 0; i < len; i++) {
        if (in[i] == (uint8_t)'-') { has_delim = true; delim = i; }
    }
    if (has_delim) {
        for (uint32_t i = 0; i < delim; i++) {
            if (in[i] >= 0x80U) { free(cp); return false; }
            cp[n++] = (uint32_t)in[i];
        }
        pos = delim + 1U;
    } else if (len == 0) {
        *out = (uint8_t *)malloc(1U);
        if (!*out) abort();
        *out_len = 0;
        free(cp);
        return true;
    }
    uint32_t nn = 128U, i = 0, bias = 72U;
    while (pos < len) {
        uint32_t oldi = i, w = 1U;
        for (uint32_t k = 36U;; k += 36U) {
            if (pos >= len) { free(cp); return false; }
            int digit = cvm_puny_digit_value(in[pos++]);
            if (digit < 0) { free(cp); return false; }
            int32_t t = (int32_t)k - (int32_t)bias;
            if (t < 1) t = 1;
            else if (t > 26) t = 26;
            i += (uint32_t)digit * w;
            if ((uint32_t)digit < (uint32_t)t) break;
            w *= 36U - (uint32_t)t;
            if (w == 0 || w > 0x7FFFFFFFU) { free(cp); return false; }
        }
        uint32_t delta = i - oldi;
        uint32_t count = n + 1U;
        nn += i / count;
        i %= count;
        if (nn > 0x10FFFFU) { free(cp); return false; }
        for (uint32_t j = n; j > i; j--) cp[j] = cp[j - 1U];
        cp[i] = nn;
        n++;
        bias = cvm_puny_adapt(delta, n, oldi == 0U);
        i++;
    }
    *out = (uint8_t *)malloc((size_t)n * 4U + 4U);
    if (!*out) abort();
    uint32_t olen = 0;
    for (uint32_t j = 0; j < n; j++) olen += cvm_utf8_encode_cp((char *)(*out) + olen, cp[j]);
    *out_len = olen;
    free(cp);
    return true;
}

__attribute__((noinline))
static uint32_t cvm_utf8_to_runes(const uint8_t *data, uint32_t len, uint32_t *out) {
    uint32_t n = 0, pos = 0;
    while (pos < len) {
        uint32_t cp = 0;
        bool valid = false;
        uint32_t unit = cvm_utf8_decode_unit(data, len, pos, &cp, &valid, true);
        if (!valid) { cp = data[pos]; unit = 1U; }
        out[n++] = cp;
        pos += unit;
    }
    return n;
}

__attribute__((noinline))
static CvmValue cvm_encode_punycode_cold(CvmVM *vm, const uint8_t *data, uint32_t sl) {
    uint32_t *runes = (uint32_t *)malloc(((size_t)sl + 1U) * sizeof(uint32_t));
    if (!runes) abort();
    uint32_t n = cvm_utf8_to_runes(data, sl, runes);
    uint8_t *out = NULL;
    uint32_t out_len = cvm_puny_encode_runes(runes, n, &out);
    free(runes);
    CvmValue r = cvm_from_obj(cvm_bytes_new(vm, out, out_len));
    free(out);
    return r;
}

__attribute__((noinline))
static bool cvm_idna_label_ascii(CvmVM *vm, const uint8_t *data, uint32_t len, uint8_t **out, uint32_t *out_len) {
    if (len == 0 || len > 63U) return false;
    bool ascii = true;
    for (uint32_t i = 0; i < len; i++) if (data[i] >= 0x80U) { ascii = false; break; }
    if (ascii) {
        uint8_t *buf = (uint8_t *)malloc(len);
        if (!buf) abort();
        for (uint32_t i = 0; i < len; i++) {
            uint8_t c = data[i];
            buf[i] = (c >= 'A' && c <= 'Z') ? (uint8_t)(c + 32U) : c;
        }
        *out = buf; *out_len = len;
        return true;
    }
    uint32_t *runes = (uint32_t *)malloc(((size_t)len + 2U) * sizeof(uint32_t));
    if (!runes) abort();
    uint32_t n = 0;
    uint32_t pos = 0;
    while (pos < len) {
        uint32_t cp = 0;
        bool valid = false;
        uint32_t unit = cvm_utf8_decode_unit(data, len, pos, &cp, &valid, true);
        if (!valid) { free(runes); return false; }
        pos += unit;
        if (cp >= 'A' && cp <= 'Z') cp += 32U;
        if (cp == 0x00DFU) { runes[n++] = 's'; runes[n++] = 's'; }
        else if (cp == 0x03C2U) runes[n++] = 0x03C3U;
        else runes[n++] = cp;
    }
    uint8_t *encoded = NULL;
    uint32_t elen = cvm_puny_encode_runes(runes, n, &encoded);
    free(runes);
    if (elen + 4U > 63U) { free(encoded); return false; }
    uint8_t *buf = (uint8_t *)malloc(elen + 4U);
    if (!buf) abort();
    memcpy(buf, "xn--", 4);
    memcpy(buf + 4, encoded, elen);
    free(encoded);
    *out = buf; *out_len = elen + 4U;
    (void)vm;
    return true;
}

__attribute__((noinline))
static CvmValue cvm_encode_idna_cold(CvmVM *vm, const uint8_t *data, uint32_t sl) {
    if (sl == 0) return cvm_from_obj(cvm_bytes_new(vm, NULL, 0));
    uint8_t *buf = (uint8_t *)malloc((size_t)sl * 8U + 32U);
    if (!buf) abort();
    uint32_t out_len = 0;
    uint32_t pos = 0;
    while (pos < sl) {
        uint32_t dot = pos;
        while (dot < sl && data[dot] != (uint8_t)'.') dot++;
        if (dot == pos) {
            free(buf);
            cvm_set_exception(vm, "UnicodeEncodeError", "'idna' codec can't encode: label empty");
            return CVM_UNBOUND;
        }
        uint8_t *lbl = NULL;
        uint32_t llen = 0;
        if (!cvm_idna_label_ascii(vm, data + pos, dot - pos, &lbl, &llen)) {
            free(buf);
            cvm_set_exception(vm, "UnicodeEncodeError", "'idna' codec can't encode: label empty or too long");
            return CVM_UNBOUND;
        }
        buf = (uint8_t *)realloc(buf, (size_t)out_len + llen + 2U);
        if (!buf) abort();
        memcpy(buf + out_len, lbl, llen);
        out_len += llen;
        free(lbl);
        pos = dot;
        if (pos < sl && data[pos] == (uint8_t)'.') {
            buf[out_len++] = (uint8_t)'.';
            pos++;
            if (pos == sl) break;
        }
    }
    CvmValue r = cvm_from_obj(cvm_bytes_new(vm, buf, out_len));
    free(buf);
    return r;
}

/* Decode one UTF-8 unit at data[i]. Returns unit byte length (>=1) and sets
 * *cp to the codepoint when valid, *valid=false otherwise. On invalid the
 * unit covers the maximal subpart (lead byte plus any valid continuation
 * prefix), matching CPython's replace/surrogateescape segmentation. */
static uint32_t cvm_utf8_decode_unit(const uint8_t *data, uint32_t len, uint32_t i, uint32_t *cp, bool *valid, bool allow_surr) {
    uint8_t b0 = data[i];
    *valid = true;
    *cp = b0;
    if (b0 < 0x80U) return 1;
    uint32_t need = 0;
    uint32_t min_cp = 0;
    if (b0 >= 0xC2U && b0 <= 0xDFU) { need = 2; min_cp = 0x80U; }
    else if (b0 >= 0xE0U && b0 <= 0xEFU) { need = 3; min_cp = 0x800U; }
    else if (b0 >= 0xF0U && b0 <= 0xF4U) { need = 4; min_cp = 0x10000U; }
    else { *valid = false; return 1; }
    uint32_t got = 1;
    uint32_t val = (need == 2) ? (b0 & 0x1FU) : (need == 3) ? (b0 & 0x0FU) : (b0 & 0x07U);
    for (uint32_t k = 1; k < need; k++) {
        if (i + k >= len) break;
        uint8_t bk = data[i + k];
        uint8_t lo = 0x80U, hi = 0xBFU;
        if (k == 1) {
            if (b0 == 0xE0U) lo = 0xA0U;
            else if (b0 == 0xEDU && !allow_surr) hi = 0x9FU;
            else if (b0 == 0xF0U) lo = 0x90U;
            else if (b0 == 0xF4U) hi = 0x8FU;
        }
        if (bk < lo || bk > hi) break;
        val = (val << 6) | (uint32_t)(bk & 0x3FU);
        got++;
    }
    if (got < need || val < min_cp || val > 0x10FFFFU || (!allow_surr && val >= 0xD800U && val <= 0xDFFFU)) {
        *valid = false;
        *cp = 0;
        return got;
    }
    *cp = val;
    return need;
}

__attribute__((noinline))
static CvmValue cvm_decode_punycode_cold(CvmVM *vm, const uint8_t *data, uint32_t len, const char *errs) {
    uint8_t *out = NULL;
    uint32_t out_len = 0;
    if (!cvm_puny_decode_bytes(data, len, &out, &out_len)) {
        int ekind = cvm_codec_err_kind(errs);
        if (ekind == CVM_CODEC_IGNORE) return cvm_string_new(vm, "", 0);
        if (ekind == CVM_CODEC_REPLACE) return cvm_string_new(vm, "\xEF\xBF\xBD", 3);
        cvm_set_exception(vm, "UnicodeDecodeError", "'punycode' codec can't decode bytes: invalid punycode input");
        return CVM_UNBOUND;
    }
    CvmValue res = cvm_string_new(vm, (const char *)out, out_len);
    free(out);
    return res;
}

__attribute__((noinline))
static CvmValue cvm_decode_idna_cold(CvmVM *vm, const uint8_t *data, uint32_t len, const char *errs) {
    if (len == 0) return cvm_string_new(vm, "", 0);
    char *buf = (char *)malloc((size_t)len * 4U + 8U);
    if (!buf) abort();
    uint32_t out_len = 0;
    uint32_t pos = 0;
    while (pos < len) {
        uint32_t dot = pos;
        while (dot < len && data[dot] != (uint8_t)'.') dot++;
        bool ace = (dot - pos >= 4U && data[pos] == 'x' && data[pos + 1U] == 'n' &&
                    data[pos + 2U] == '-' && data[pos + 3U] == '-');
        if (ace) {
            uint8_t *dec = NULL;
            uint32_t dlen = 0;
            if (!cvm_puny_decode_bytes(data + pos + 4U, dot - pos - 4U, &dec, &dlen)) {
                free(buf);
                int ekind = cvm_codec_err_kind(errs);
                if (ekind == CVM_CODEC_IGNORE) return cvm_string_new(vm, "", 0);
                if (ekind == CVM_CODEC_REPLACE) return cvm_string_new(vm, "\xEF\xBF\xBD", 3);
                cvm_set_exception(vm, "UnicodeDecodeError", "'idna' codec can't decode bytes: invalid label");
                return CVM_UNBOUND;
            }
            buf = (char *)realloc(buf, (size_t)out_len + dlen + 2U);
            if (!buf) abort();
            memcpy(buf + out_len, dec, dlen);
            out_len += dlen;
            free(dec);
        } else {
            for (uint32_t k = pos; k < dot; k++) {
                if (data[k] >= 0x80U) {
                    free(buf);
                    cvm_set_exception(vm, "UnicodeDecodeError", "'idna' codec can't decode bytes");
                    return CVM_UNBOUND;
                }
            }
            buf = (char *)realloc(buf, (size_t)out_len + (dot - pos) + 2U);
            if (!buf) abort();
            for (uint32_t k = pos; k < dot; k++) {
                uint8_t c = data[k];
                buf[out_len++] = (char)((c >= 'A' && c <= 'Z') ? (c + 32U) : c);
            }
        }
        pos = dot;
        if (pos < len) {
            buf[out_len++] = '.';
            pos++;
        }
    }
    CvmValue res = cvm_string_new(vm, buf, out_len);
    free(buf);
    return res;
}

CvmValue cvm_bytes_decode_val_errs(CvmVM *vm, const uint8_t *data, uint32_t len, const char *enc, const char *errs) {
    int ekind = cvm_codec_err_kind(errs);
    CvmCodecEncoding enc_kind = cvm_codec_encoding_kind(enc);
    if (ekind == CVM_CODEC_UNKNOWN &&
        (enc_kind == CVM_ENC_UTF8 || enc_kind == CVM_ENC_ASCII ||
         (enc_kind == CVM_ENC_UNKNOWN && (enc == NULL || enc[0] == '\0')))) {
        CvmValue handler = CVM_UNBOUND;
        if (cvm_codec_lookup_custom(vm, errs, &handler)) {
            CvmCodecEncoding hk = (enc_kind == CVM_ENC_ASCII) ? CVM_ENC_ASCII : CVM_ENC_UTF8;
            return cvm_decode_custom_errors(vm, data, len, enc, hk, errs, handler);
        }
    }
    if (enc_kind == CVM_ENC_PUNYCODE)
        return cvm_decode_punycode_cold(vm, data, len, errs);
    if (enc_kind == CVM_ENC_IDNA)
        return cvm_decode_idna_cold(vm, data, len, errs);
    /* Unknown handlers are only looked up when an error actually occurs
     * (CPython raises LookupError lazily), so treat UNKNOWN like STRICT
     * for control flow and convert at the error site. */
    bool is_utf8_sig = (enc_kind == CVM_ENC_UTF8_SIG);
    bool is_utf16 = (enc_kind == CVM_ENC_UTF16);
    bool is_utf16_le = (enc_kind == CVM_ENC_UTF16_LE);
    bool is_utf16_be = (enc_kind == CVM_ENC_UTF16_BE);
    bool is_utf32 = (enc_kind == CVM_ENC_UTF32);
    bool is_utf32_le = (enc_kind == CVM_ENC_UTF32_LE);
    bool is_utf32_be = (enc_kind == CVM_ENC_UTF32_BE);
    if (is_utf8_sig) {
        const uint8_t *p = data;
        uint32_t n = len;
        if (n >= 3 && p[0] == 0xEFU && p[1] == 0xBBU && p[2] == 0xBFU) { p += 3; n -= 3; }
        return cvm_bytes_decode_val_errs(vm, p, n, "utf-8", errs);
    }
    if (is_utf16 || is_utf16_le || is_utf16_be) {
        const uint8_t *p = data;
        uint32_t n = len;
        bool big = false;
        if (is_utf16) {
            if (n >= 2 && p[0] == 0xFFU && p[1] == 0xFEU) { p += 2; n -= 2; }
            else if (n >= 2 && p[0] == 0xFEU && p[1] == 0xFFU) { big = true; p += 2; n -= 2; }
        } else {
            big = is_utf16_be;
        }
        char *buf = (char *)malloc((size_t)n * 3U + 8U);
        if (!buf) abort();
        uint32_t out_len = 0;
        uint32_t i = 0;
        while (i + 1 < n) {
            uint32_t u = big ? ((uint32_t)p[i] << 8) | p[i + 1] : ((uint32_t)p[i + 1] << 8) | p[i];
            i += 2;
            uint32_t cp = u;
            if (u >= 0xD800U && u <= 0xDBFFU && i + 1 < n) {
                uint32_t u2 = big ? ((uint32_t)p[i] << 8) | p[i + 1] : ((uint32_t)p[i + 1] << 8) | p[i];
                if (u2 >= 0xDC00U && u2 <= 0xDFFFU) {
                    cp = 0x10000U + ((u - 0xD800U) << 10) + (u2 - 0xDC00U);
                    i += 2;
                }
            }
            out_len += cvm_utf8_encode_cp(buf + out_len, cp);
        }
        if (i < n) {
            if (ekind == CVM_CODEC_STRICT || ekind == CVM_CODEC_UNKNOWN) {
                free(buf);
                if (ekind == CVM_CODEC_UNKNOWN) cvm_set_exception(vm, "LookupError", "unknown error handler name");
                else cvm_set_exception(vm, "UnicodeDecodeError", "'utf-16' codec can't decode byte");
                return CVM_UNBOUND;
            }
        }
        CvmValue r = cvm_string_new(vm, buf, out_len);
        free(buf);
        return r;
    }
    if (is_utf32 || is_utf32_le || is_utf32_be) {
        const uint8_t *p = data;
        uint32_t n = len;
        bool big = false;
        if (is_utf32) {
            if (n >= 4 && p[0] == 0xFFU && p[1] == 0xFEU && p[2] == 0x00U && p[3] == 0x00U) { p += 4; n -= 4; }
            else if (n >= 4 && p[0] == 0x00U && p[1] == 0x00U && p[2] == 0xFEU && p[3] == 0xFFU) { big = true; p += 4; n -= 4; }
        } else {
            big = is_utf32_be;
        }
        char *buf = (char *)malloc((size_t)n * 2U + 8U);
        if (!buf) abort();
        uint32_t out_len = 0;
        uint32_t i = 0;
        while (i + 3 < n) {
            uint32_t cp;
            if (big) cp = ((uint32_t)p[i] << 24) | ((uint32_t)p[i + 1] << 16) | ((uint32_t)p[i + 2] << 8) | p[i + 3];
            else cp = ((uint32_t)p[i + 3] << 24) | ((uint32_t)p[i + 2] << 16) | ((uint32_t)p[i + 1] << 8) | p[i];
            i += 4;
            if (cp > 0x10FFFFU || (cp >= 0xD800U && cp <= 0xDFFFU)) {
                if (ekind == CVM_CODEC_STRICT || ekind == CVM_CODEC_UNKNOWN) {
                    free(buf);
                    if (ekind == CVM_CODEC_UNKNOWN) cvm_set_exception(vm, "LookupError", "unknown error handler name");
                    else cvm_set_exception(vm, "UnicodeDecodeError", "'utf-32' codec can't decode byte");
                    return CVM_UNBOUND;
                }
                cp = 0xFFFDU;
            }
            out_len += cvm_utf8_encode_cp(buf + out_len, cp);
        }
        if (i < n && (ekind == CVM_CODEC_STRICT || ekind == CVM_CODEC_UNKNOWN)) {
            free(buf);
            if (ekind == CVM_CODEC_UNKNOWN) cvm_set_exception(vm, "LookupError", "unknown error handler name");
            else cvm_set_exception(vm, "UnicodeDecodeError", "'utf-32' codec can't decode byte");
            return CVM_UNBOUND;
        }
        CvmValue r = cvm_string_new(vm, buf, out_len);
        free(buf);
        return r;
    }
    bool is_utf8 = (enc_kind == CVM_ENC_UTF8 ||
        (enc_kind == CVM_ENC_UNKNOWN && (enc == NULL || enc[0] == '\0')));
    bool is_ascii = (!is_utf8 && enc_kind == CVM_ENC_ASCII);
    bool is_latin1 = (!is_utf8 && !is_ascii && enc_kind == CVM_ENC_LATIN1);
    bool is_cp1252 = (enc_kind == CVM_ENC_CP1252);
    bool is_raw_uesc = (!is_utf8 && !is_ascii && !is_latin1 && !is_cp1252 && enc_kind == CVM_ENC_RAW_UESC);
    if (is_raw_uesc) {
        char *buf = (char *)malloc((size_t)len * 4U + 1U);
        if (!buf) abort();
        uint32_t out_len = 0;
        uint32_t i = 0;
        while (i < len) {
            uint8_t c = data[i];
            if (c == (uint8_t)'\\' && i + 1 < len && (data[i + 1] == 'u' || data[i + 1] == 'U')) {
                uint32_t ndig = (data[i + 1] == 'u') ? 4U : 8U;
                bool ok = (i + 2U + ndig <= len);
                uint32_t val = 0;
                if (ok) {
                    for (uint32_t k = 0; k < ndig; k++) {
                        uint8_t h = data[i + 2U + k];
                        uint32_t d = (h >= '0' && h <= '9') ? (uint32_t)(h - '0')
                            : (h >= 'a' && h <= 'f') ? (uint32_t)(h - 'a' + 10)
                            : (h >= 'A' && h <= 'F') ? (uint32_t)(h - 'A' + 10) : 0xFFFFFFFFU;
                        if (d == 0xFFFFFFFFU) { ok = false; break; }
                        val = (val << 4) | d;
                    }
                }
                if (ok && val <= 0x10FFFFU) {
                    out_len += cvm_utf8_encode_cp(buf + out_len, val);
                    i += 2U + ndig;
                    continue;
                }
            }
            out_len += cvm_utf8_encode_cp(buf + out_len, (uint32_t)c);
            i++;
        }
        buf[out_len] = '\0';
        CvmValue res = cvm_string_new(vm, buf, out_len);
        free(buf);
        return res;
    }
    bool is_uesc = (!is_utf8 && !is_ascii && !is_latin1 && enc_kind == CVM_ENC_UESC);
    if (is_uesc) {
        char *buf = (char *)malloc((size_t)len * 2U + 1U);
        if (!buf) abort();
        uint32_t out_len = 0;
        uint32_t i = 0;
        while (i < len) {
            uint8_t c = data[i];
            if (c != (uint8_t)'\\' || i + 1 >= len) {
                out_len += cvm_utf8_encode_cp(buf + out_len, (uint32_t)c);
                i++;
                continue;
            }
            uint8_t e = data[i + 1];
            uint32_t cp = 0;
            uint32_t adv = 0;
            bool have = true;
            const char *bad_reason = NULL;
            uint32_t bad_pos0 = 0;
            uint32_t bad_pos1 = 0;
            switch (e) {
            case 'a': cp = 0x07; adv = 2; break;
            case 'b': cp = 0x08; adv = 2; break;
            case 'f': cp = 0x0C; adv = 2; break;
            case 'n': cp = 0x0A; adv = 2; break;
            case 'r': cp = 0x0D; adv = 2; break;
            case 't': cp = 0x09; adv = 2; break;
            case 'v': cp = 0x0B; adv = 2; break;
            case '\\': cp = (uint32_t)'\\'; adv = 2; break;
            case '\'': cp = (uint32_t)'\''; adv = 2; break;
            case '"': cp = (uint32_t)'"'; adv = 2; break;
            case 'x': case 'u': case 'U': {
                uint32_t ndig = (e == 'x') ? 2U : (e == 'u') ? 4U : 8U;
                uint32_t val = 0;
                bool ok = (i + 2U + ndig <= len);
                if (ok) {
                    for (uint32_t k = 0; k < ndig; k++) {
                        uint8_t h = data[i + 2U + k];
                        uint32_t d = (h >= '0' && h <= '9') ? (uint32_t)(h - '0')
                            : (h >= 'a' && h <= 'f') ? (uint32_t)(h - 'a' + 10)
                            : (h >= 'A' && h <= 'F') ? (uint32_t)(h - 'A' + 10) : 0xFFFFFFFFU;
                        if (d == 0xFFFFFFFFU) { ok = false; break; }
                        val = (val << 4) | d;
                    }
                }
                if (ok) {
                    cp = val; adv = 2U + ndig;
                    if (val > 0x10FFFFU) {
                        bad_reason = "illegal Unicode character";
                        bad_pos0 = i;
                        bad_pos1 = i + 1U + ndig;
                    }
                } else {
                    have = false;
                    uint32_t valid = 0;
                    while (valid < ndig && i + 2U + valid < len) {
                        uint8_t h = data[i + 2U + valid];
                        bool hexd = (h >= '0' && h <= '9') || (h >= 'a' && h <= 'f') || (h >= 'A' && h <= 'F');
                        if (!hexd) break;
                        valid++;
                    }
                    bad_reason = (e == 'x') ? "truncated \\xXX escape"
                        : (e == 'u') ? "truncated \\uXXXX escape"
                        : "truncated \\UXXXXXXXX escape";
                    bad_pos0 = i;
                    bad_pos1 = i + 1U + valid;
                }
                break;
            }
            default:
                if (e >= '0' && e <= '7') {
                    uint32_t val = 0;
                    uint32_t k = 0;
                    while (k < 3U && i + 1U + k < len && data[i + 1U + k] >= '0' && data[i + 1U + k] <= '7') {
                        val = (val << 3) | (uint32_t)(data[i + 1U + k] - '0');
                        k++;
                    }
                    cp = val;
                    adv = 1U + k;
                } else {
                    have = false;
                }
                break;
            }
            if (bad_reason != NULL && (ekind == CVM_CODEC_STRICT || ekind == CVM_CODEC_UNKNOWN)) {
                char msg[192];
                snprintf(msg, sizeof(msg),
                    "'unicodeescape' codec can't decode bytes in position %u-%u: %s",
                    bad_pos0, bad_pos1, bad_reason);
                free(buf);
                if (ekind == CVM_CODEC_UNKNOWN) {
                    cvm_set_exception(vm, "LookupError", "unknown error handler name");
                } else {
                    cvm_set_exception(vm, "UnicodeDecodeError", msg);
                }
                return CVM_UNBOUND;
            }
            if (!have) {
                out_len += cvm_utf8_encode_cp(buf + out_len, (uint32_t)'\\');
                i++;
                continue;
            }
            if (cp > 0x10FFFFU) cp = 0xFFFDU;
            out_len += cvm_utf8_encode_cp(buf + out_len, cp);
            i += adv;
        }
        CvmValue s = cvm_string_new(vm, buf, out_len);
        free(buf);
        return s;
    }
    if (is_ascii) {
        if (cvm_str_is_pure_ascii(data, len)) {
            return cvm_string_new(vm, (const char *)data, len);
        }
        char *buf = (char *)malloc((size_t)len * 4U + 1U);
        if (!buf) abort();
        uint32_t out_len = 0;
        for (uint32_t i = 0; i < len; i++) {
            uint8_t c = data[i];
            if (c < 0x80U) { buf[out_len++] = (char)c; continue; }
            if (ekind == CVM_CODEC_STRICT || ekind == CVM_CODEC_UNKNOWN || ekind == CVM_CODEC_XMLCHARREFREPLACE) {
                free(buf);
                if (ekind == CVM_CODEC_UNKNOWN) {
                    cvm_set_exception(vm, "LookupError", "unknown error handler name");
                } else {
                    cvm_set_exception(vm, "UnicodeDecodeError", "'ascii' codec can't decode byte");
                }
                return CVM_UNBOUND;
            } else if (ekind == CVM_CODEC_IGNORE) {
                continue;
            } else if (ekind == CVM_CODEC_REPLACE) {
                out_len += cvm_utf8_encode_cp(buf + out_len, 0xFFFDU);
            } else if (ekind == CVM_CODEC_BACKSLASHREPLACE) {
                out_len += cvm_escape_cp(buf + out_len, (uint32_t)c);
            } else {
                out_len += cvm_utf8_encode_cp(buf + out_len, 0xDC00U | (uint32_t)c);
            }
        }
        CvmValue s = cvm_string_new(vm, buf, out_len);
        free(buf);
        return s;
    }
    if (is_latin1 || is_cp1252) {
        static const uint16_t cp1252_80_9f[32] = {
            0x20ACU, 0xFFFD, 0x201AU, 0x0192U, 0x201EU, 0x2026U, 0x2020U, 0x2021U,
            0x02C6U, 0x2030U, 0x0160U, 0x2039U, 0x0152U, 0xFFFD, 0x017DU, 0xFFFD,
            0xFFFD, 0x2018U, 0x2019U, 0x201CU, 0x201DU, 0x2022U, 0x2013U, 0x2014U,
            0x02DCU, 0x2122U, 0x0161U, 0x203AU, 0x0153U, 0xFFFD, 0x017EU, 0x0178U,
        };
        if (!is_cp1252 && cvm_str_is_pure_ascii(data, len)) {
            return cvm_string_new(vm, (const char *)data, len);
        }
        /* Convert single-byte text to UTF-8. */
        char *buf = (char *)malloc((size_t)len * 3U + 1U);
        if (!buf) abort();
        uint32_t out_len = 0;
        for (uint32_t i = 0; i < len; i++) {
            uint8_t c = data[i];
            if (c < 0x80U) {
                buf[out_len++] = (char)c;
            } else if (!is_cp1252 || c >= 0xA0U) {
                buf[out_len++] = (char)(0xC0U | (c >> 6));
                buf[out_len++] = (char)(0x80U | (c & 0x3FU));
            } else {
                uint32_t cp = cp1252_80_9f[c - 0x80U];
                if (cp == 0xFFFDU) {
                    free(buf);
                    cvm_set_exception(vm, "UnicodeDecodeError", "'charmap' codec can't decode byte");
                    return CVM_UNBOUND;
                }
                out_len += cvm_utf8_encode_cp(buf + out_len, cp);
            }
        }
        CvmValue s = cvm_string_new(vm, buf, out_len);
        free(buf);
        return s;
    }
    if (is_utf8) {
        if (cvm_str_is_pure_ascii(data, len)) {
            return cvm_string_new(vm, (const char *)data, len);
        }
        bool allow_surr = (ekind == CVM_CODEC_SURROGATEPASS);
        bool all_valid = true;
        uint32_t scan = 0;
        while (scan < len) {
            uint32_t cp = 0;
            bool valid = false;
            uint32_t unit = cvm_utf8_decode_unit(data, len, scan, &cp, &valid, allow_surr);
            if (!valid) { all_valid = false; break; }
            scan += unit;
        }
        if (all_valid) {
            return cvm_string_new(vm, (const char *)data, len);
        }
        char *buf = (char *)malloc((size_t)len * 4U + 1U);
        if (!buf) abort();
        uint32_t out_len = 0;
        uint32_t i = 0;
        while (i < len) {
            uint32_t cp = 0;
            bool valid = false;
            uint32_t unit = cvm_utf8_decode_unit(data, len, i, &cp, &valid, ekind == CVM_CODEC_SURROGATEPASS);
            if (valid) {
                memcpy(buf + out_len, data + i, unit);
                out_len += unit;
                i += unit;
                continue;
            }
            if (ekind == CVM_CODEC_STRICT || ekind == CVM_CODEC_UNKNOWN ||
                ekind == CVM_CODEC_XMLCHARREFREPLACE || ekind == CVM_CODEC_SURROGATEPASS) {
                free(buf);
                if (ekind == CVM_CODEC_UNKNOWN) {
                    cvm_set_exception(vm, "LookupError", "unknown error handler name");
                } else {
                    cvm_set_exception(vm, "UnicodeDecodeError", "'utf-8' codec can't decode byte");
                }
                return CVM_UNBOUND;
            } else if (ekind == CVM_CODEC_IGNORE) {
                i += unit;
            } else if (ekind == CVM_CODEC_REPLACE) {
                out_len += cvm_utf8_encode_cp(buf + out_len, 0xFFFDU);
                i += unit;
            } else if (ekind == CVM_CODEC_BACKSLASHREPLACE) {
                for (uint32_t k = 0; k < unit; k++) {
                    out_len += cvm_escape_cp(buf + out_len, (uint32_t)data[i + k]);
                }
                i += unit;
            } else {
                for (uint32_t k = 0; k < unit; k++) {
                    out_len += cvm_utf8_encode_cp(buf + out_len, 0xDC00U | (uint32_t)data[i + k]);
                }
                i += unit;
            }
        }
        CvmValue s = cvm_string_new(vm, buf, out_len);
        free(buf);
        return s;
    }
    /* Fallback for other encodings: UTF-8 copy */
    return cvm_string_new(vm, (const char *)data, len);
}

CvmValue cvm_bytes_decode_val(CvmVM *vm, const uint8_t *data, uint32_t len, const char *enc) {
    return cvm_bytes_decode_val_errs(vm, data, len, enc, "strict");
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
        /* Release a BytesIO getbuffer() export so the owner may resize
         * again (release() already decremented via mv->released). */
        if (!mv->released && cvm_is_obj(mv->owner) &&
            cvm_as_obj(mv->owner)->kind == CVM_OBJ_INSTANCE) {
            CvmValue bv = ((CvmInstance *)cvm_as_obj(mv->owner))->base_val;
            if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_BYTESIO) {
                CvmBytesIO *bio = (CvmBytesIO *)cvm_as_obj(bv);
                if (bio->exports > 0) bio->exports--;
            }
        }
        if (mv->owner != CVM_UNBOUND && mv->owner != CVM_NONE) {
            cvm_decref(vm, mv->owner);
            mv->owner = CVM_NONE;
        }
    }
}

/* --- Methods --- */

/* Resolve a codec argument (positional index or keyword name) into buf.
 * Falls back to kw only when the positional slot is absent/non-str. */
static const char *cvm_codec_arg(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw,
                                 uint32_t idx, const char *kwname, uint32_t kwlen,
                                 char *buf, uint32_t buflen, const char *deflt) {
    char tmp[8];
    const char *ep = NULL;
    uint32_t el = 0;
    if (argc > idx && cvm_str_view(args[idx], tmp, &ep, &el)) {
        if (el >= buflen) el = buflen - 1;
        memcpy(buf, ep, el);
        buf[el] = '\0';
        return buf;
    }
    if (kw != NULL) {
        CvmValue k = cvm_string_new(vm, kwname, kwlen);
        CvmValue ev = CVM_UNBOUND;
        bool found = cvm_dict_get(kw, k, &ev);
        cvm_decref(vm, k);
        if (found && cvm_str_view(ev, tmp, &ep, &el)) {
            if (el >= buflen) el = buflen - 1;
            memcpy(buf, ep, el);
            buf[el] = '\0';
            return buf;
        }
    }
    return deflt;
}

static CvmValue bytes_m_decode(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "decode() requires a bytes-like object");
        return CVM_UNBOUND;
    }
    char enc_buf[64], err_buf[64];
    const char *enc = cvm_codec_arg(vm, args, argc, kw, 1, "encoding", 8, enc_buf, sizeof(enc_buf), "utf-8");
    const char *errs = cvm_codec_arg(vm, args, argc, kw, 2, "errors", 6, err_buf, sizeof(err_buf), "strict");
    return cvm_bytes_decode_val_errs(vm, p, len, enc, errs);
}

__attribute__((noinline)) static bool cvm_str_is_pure_ascii(const uint8_t *data, uint32_t len) {
    uint32_t ai = 0;
    while (ai + 8U <= len) {
        uint64_t w;
        memcpy(&w, data + ai, 8);
        if ((w & 0x8080808080808080ULL) != 0) return false;
        ai += 8U;
    }
    for (; ai < len; ai++) {
        if (data[ai] >= 0x80U) return false;
    }
    return true;
}

static CvmValue str_m_encode(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    char tmp[8];
    const char *sp = NULL;
    uint32_t sl = 0;
    if (argc < 1 || !cvm_str_view(args[0], tmp, &sp, &sl)) {
        cvm_set_exception(vm, "TypeError", "encode() requires a str object");
        return CVM_UNBOUND;
    }
    char enc_buf[64], err_buf[64];
    const char *enc = cvm_codec_arg(vm, args, argc, kw, 1, "encoding", 8, enc_buf, sizeof(enc_buf), "utf-8");
    const char *errs = cvm_codec_arg(vm, args, argc, kw, 2, "errors", 6, err_buf, sizeof(err_buf), "strict");
    int ekind = cvm_codec_err_kind(errs);
    /* Unknown handlers raise LookupError lazily, only on an actual
     * encoding error (see decode path). */
    const uint8_t *data = (const uint8_t *)sp;
    CvmCodecEncoding enc_kind = cvm_codec_encoding_kind(enc);
    if (ekind == CVM_CODEC_UNKNOWN &&
        (enc_kind == CVM_ENC_UTF8 || enc_kind == CVM_ENC_UTF8_SIG ||
         enc_kind == CVM_ENC_ASCII || enc_kind == CVM_ENC_LATIN1)) {
        CvmValue handler = CVM_UNBOUND;
        if (cvm_codec_lookup_custom(vm, errs, &handler)) {
            return cvm_encode_custom_errors(vm, data, sl, enc, enc_kind, handler);
        }
    }
    bool is_utf8 = (enc_kind == CVM_ENC_UTF8);
    bool is_ascii = (enc_kind == CVM_ENC_ASCII);
    bool is_latin1 = (enc_kind == CVM_ENC_LATIN1);
    bool is_utf8_sig = (enc_kind == CVM_ENC_UTF8_SIG);
    bool is_utf16 = (enc_kind == CVM_ENC_UTF16);
    bool is_utf16_le = (enc_kind == CVM_ENC_UTF16_LE);
    bool is_utf16_be = (enc_kind == CVM_ENC_UTF16_BE);
    bool is_utf32 = (enc_kind == CVM_ENC_UTF32);
    bool is_utf32_le = (enc_kind == CVM_ENC_UTF32_LE);
    bool is_utf32_be = (enc_kind == CVM_ENC_UTF32_BE);
    if (is_utf8_sig) {
        uint8_t *buf = (uint8_t *)malloc((size_t)sl + 3U);
        if (!buf) abort();
        buf[0] = 0xEFU; buf[1] = 0xBBU; buf[2] = 0xBFU;
        if (sl > 0) memcpy(buf + 3, data, sl);
        CvmValue r = cvm_from_obj(cvm_bytes_new(vm, buf, sl + 3U));
        free(buf);
        return r;
    }
    if (is_utf16 || is_utf16_le || is_utf16_be) {
        bool big = is_utf16_be;
        uint32_t cap = sl * 4U + 4U;
        uint8_t *buf = (uint8_t *)malloc(cap);
        if (!buf) abort();
        uint32_t out_len = 0;
        if (is_utf16) { buf[out_len++] = 0xFFU; buf[out_len++] = 0xFEU; }
        uint32_t pos = 0;
        while (pos < sl) {
            uint32_t cp = 0;
            if (!cvm_utf8_decode_unit(data, sl, pos, &cp, &(bool){false}, true)) { cp = data[pos]; pos++; }
            else {
                uint32_t need = 1;
                uint8_t b0 = data[pos];
                if ((b0 & 0xE0U) == 0xC0U) need = 2;
                else if ((b0 & 0xF0U) == 0xE0U) need = 3;
                else if ((b0 & 0xF8U) == 0xF0U) need = 4;
                pos += need;
            }
            if (cp >= 0x10000U) {
                uint32_t v = cp - 0x10000U;
                uint32_t hi = 0xD800U + (v >> 10);
                uint32_t lo = 0xDC00U + (v & 0x3FFU);
                if (big) { buf[out_len++] = hi >> 8; buf[out_len++] = hi; buf[out_len++] = lo >> 8; buf[out_len++] = lo; }
                else { buf[out_len++] = hi; buf[out_len++] = hi >> 8; buf[out_len++] = lo; buf[out_len++] = lo >> 8; }
            } else {
                if (big) { buf[out_len++] = cp >> 8; buf[out_len++] = cp; }
                else { buf[out_len++] = cp; buf[out_len++] = cp >> 8; }
            }
        }
        CvmValue r = cvm_from_obj(cvm_bytes_new(vm, buf, out_len));
        free(buf);
        return r;
    }
    if (is_utf32 || is_utf32_le || is_utf32_be) {
        bool big = is_utf32_be;
        uint32_t cap = sl * 8U + 4U;
        uint8_t *buf = (uint8_t *)malloc(cap);
        if (!buf) abort();
        uint32_t out_len = 0;
        if (is_utf32) { buf[out_len++] = 0xFFU; buf[out_len++] = 0xFEU; buf[out_len++] = 0; buf[out_len++] = 0; }
        uint32_t pos = 0;
        while (pos < sl) {
            uint32_t cp = 0;
            bool valid = false;
            uint32_t unit = cvm_utf8_decode_unit(data, sl, pos, &cp, &valid, true);
            if (!valid) { cp = data[pos]; unit = 1; }
            pos += unit;
            if (big) { buf[out_len++] = cp >> 24; buf[out_len++] = cp >> 16; buf[out_len++] = cp >> 8; buf[out_len++] = cp; }
            else { buf[out_len++] = cp; buf[out_len++] = cp >> 8; buf[out_len++] = cp >> 16; buf[out_len++] = cp >> 24; }
        }
        CvmValue r = cvm_from_obj(cvm_bytes_new(vm, buf, out_len));
        free(buf);
        return r;
    }
    bool is_raw_uesc = (!is_utf8 && !is_ascii && !is_latin1 && enc_kind == CVM_ENC_RAW_UESC);
    if (is_raw_uesc) {
        uint8_t *buf = (uint8_t *)malloc((size_t)sl * 4U + 16U);
        if (!buf) abort();
        uint32_t out_len = 0;
        uint32_t i = 0;
        while (i < sl) {
            uint32_t cp = 0;
            bool valid = false;
            uint32_t unit = cvm_utf8_decode_unit(data, sl, i, &cp, &valid, true);
            if (!valid) cp = data[i];
            i += unit;
            if (cp < 0x100U) {
                buf[out_len++] = (uint8_t)cp;
            } else if (cp <= 0xFFFFU) {
                static const char hex[] = "0123456789abcdef";
                buf[out_len++] = (uint8_t)'\\';
                buf[out_len++] = (uint8_t)'u';
                buf[out_len++] = (uint8_t)hex[(cp >> 12) & 0xF];
                buf[out_len++] = (uint8_t)hex[(cp >> 8) & 0xF];
                buf[out_len++] = (uint8_t)hex[(cp >> 4) & 0xF];
                buf[out_len++] = (uint8_t)hex[cp & 0xF];
            } else {
                static const char hex[] = "0123456789abcdef";
                buf[out_len++] = (uint8_t)'\\';
                buf[out_len++] = (uint8_t)'U';
                for (int sh = 28; sh >= 0; sh -= 4) buf[out_len++] = (uint8_t)hex[(cp >> sh) & 0xF];
            }
        }
        CvmValue r = cvm_from_obj(cvm_bytes_new(vm, buf, out_len));
        free(buf);
        return r;
    }
    bool is_uesc = (!is_utf8 && !is_ascii && !is_latin1 && enc_kind == CVM_ENC_UESC);
    if (is_uesc) {
        uint8_t *buf = (uint8_t *)malloc((size_t)sl * 4U + 1U);
        if (!buf) abort();
        uint32_t out_len = 0;
        uint32_t i = 0;
        while (i < sl) {
            uint32_t cp = 0;
            bool valid = false;
            uint32_t unit = cvm_utf8_decode_unit(data, sl, i, &cp, &valid, true);
            if (!valid) cp = data[i];
            i += unit;
            if (cp == (uint32_t)'\n') { buf[out_len++] = (uint8_t)'\\'; buf[out_len++] = (uint8_t)'n'; }
            else if (cp == (uint32_t)'\r') { buf[out_len++] = (uint8_t)'\\'; buf[out_len++] = (uint8_t)'r'; }
            else if (cp == (uint32_t)'\t') { buf[out_len++] = (uint8_t)'\\'; buf[out_len++] = (uint8_t)'t'; }
            else if (cp == (uint32_t)'\\') { buf[out_len++] = (uint8_t)'\\'; buf[out_len++] = (uint8_t)'\\'; }
            else if (cp >= 0x20U && cp < 0x7FU) { buf[out_len++] = (uint8_t)cp; }
            else { out_len += cvm_escape_cp((char *)buf + out_len, cp); }
        }
        CvmValue r = cvm_from_obj(cvm_bytes_new(vm, buf, out_len));
        free(buf);
        return r;
    }
    if (enc_kind == CVM_ENC_PUNYCODE)
        return cvm_encode_punycode_cold(vm, data, sl);
    if (enc_kind == CVM_ENC_IDNA)
        return cvm_encode_idna_cold(vm, data, sl);
    if (enc_kind == CVM_ENC_CP1252) {
        static const uint16_t cp1252_enc[32] = {
            0x20ACU, 0xFFFD, 0x201AU, 0x0192U, 0x201EU, 0x2026U, 0x2020U, 0x2021U,
            0x02C6U, 0x2030U, 0x0160U, 0x2039U, 0x0152U, 0xFFFD, 0x017DU, 0xFFFD,
            0xFFFD, 0x2018U, 0x2019U, 0x201CU, 0x201DU, 0x2022U, 0x2013U, 0x2014U,
            0x02DCU, 0x2122U, 0x0161U, 0x203AU, 0x0153U, 0xFFFD, 0x017EU, 0x0178U,
        };
        uint8_t *buf = (uint8_t *)malloc((size_t)sl + 16U);
        if (!buf) abort();
        uint32_t out_len = 0;
        uint32_t i = 0;
        while (i < sl) {
            uint32_t cp = 0;
            bool valid = false;
            uint32_t unit = cvm_utf8_decode_unit(data, sl, i, &cp, &valid, true);
            if (!valid) cp = data[i];
            int byte = -1;
            if (cp < 0x80U || (cp >= 0xA0U && cp <= 0xFFU)) {
                byte = (int)cp;
            } else if (cp > 0x9FU && cp <= 0xFFFFU) {
                for (uint32_t k = 0; k < 32U; k++) {
                    if (cp1252_enc[k] == cp) { byte = (int)(0x80U + k); break; }
                }
            }
            if (byte < 0) {
                if (ekind == CVM_CODEC_IGNORE) {
                    i += unit;
                    continue;
                }
                if (ekind == CVM_CODEC_REPLACE) {
                    buf[out_len++] = (uint8_t)'?';
                    i += unit;
                    continue;
                }
                if (ekind == CVM_CODEC_BACKSLASHREPLACE) {
                    out_len += cvm_escape_cp((char *)buf + out_len, cp);
                    i += unit;
                    continue;
                }
                if (ekind == CVM_CODEC_XMLCHARREFREPLACE) {
                    out_len += cvm_xmlcharref_cp((char *)buf + out_len, cp);
                    i += unit;
                    continue;
                }
                free(buf);
                if (ekind == CVM_CODEC_UNKNOWN) {
                    cvm_set_exception(vm, "LookupError", "unknown error handler name");
                } else {
                    cvm_set_exception(vm, "UnicodeEncodeError", "'charmap' codec can't encode character");
                }
                return CVM_UNBOUND;
            }
            buf[out_len++] = (uint8_t)byte;
            i += unit;
        }
        CvmValue r = cvm_from_obj(cvm_bytes_new(vm, buf, out_len));
        free(buf);
        return r;
    }
    if (!is_ascii && !is_latin1) {
        /* Pure-ASCII input encodes verbatim under every error handler
         * (the stored form is already UTF-8; lone surrogates only ever
         * appear as >= 0x80 WTF-8 units, which disqualify the scan). */
        if (cvm_str_is_pure_ascii(data, sl)) {
            return cvm_from_obj(cvm_bytes_new(vm, data, sl));
        }
        /* utf-8 walk: the stored form is UTF-8 bytes except that lone
         * surrogates are stored as WTF-8 units, which strict-family error
         * handlers must reject/replace/escape exactly like CPython
         * (verbatim copying would silently accept surrogates under
         * errors='strict', breaking e.g. email's _has_surrogates probe). */
        uint8_t *buf = (uint8_t *)malloc((size_t)sl * 4U + 16U);
        if (!buf) abort();
        uint32_t out_len = 0;
        uint32_t i = 0;
        while (i < sl) {
            uint32_t cp = 0;
            bool valid = false;
            uint32_t unit = cvm_utf8_decode_unit(data, sl, i, &cp, &valid, true);
            bool is_surr = valid && cp >= 0xD800U && cp <= 0xDFFFU;
            if (is_surr && ekind == CVM_CODEC_SURROGATEPASS) {
                memcpy(buf + out_len, data + i, unit);
                out_len += unit;
            } else if (is_surr && ekind == CVM_CODEC_SURROGATEESCAPE && cp >= 0xDC80U && cp <= 0xDCFFU) {
                buf[out_len++] = (uint8_t)(cp - 0xDC00U);
            } else if (is_surr && ekind == CVM_CODEC_STRICT) {
                free(buf);
                cvm_set_exception(vm, "UnicodeEncodeError",
                                  "'utf-8' codec can't encode character: surrogates not allowed");
                return CVM_UNBOUND;
            } else if (is_surr && ekind == CVM_CODEC_SURROGATEESCAPE) {
                free(buf);
                cvm_set_exception(vm, "UnicodeEncodeError", "'utf-8' codec can't encode character");
                return CVM_UNBOUND;
            } else if (is_surr && ekind == CVM_CODEC_IGNORE) {
                /* drop the surrogate */
            } else if (is_surr && ekind == CVM_CODEC_REPLACE) {
                buf[out_len++] = (uint8_t)'?';
            } else if (is_surr && ekind == CVM_CODEC_BACKSLASHREPLACE) {
                out_len += cvm_escape_cp((char *)buf + out_len, cp);
            } else if (is_surr && ekind == CVM_CODEC_XMLCHARREFREPLACE) {
                out_len += cvm_xmlcharref_cp((char *)buf + out_len, cp);
            } else if (is_surr && ekind == CVM_CODEC_UNKNOWN) {
                free(buf);
                cvm_set_exception(vm, "LookupError", "unknown error handler name");
                return CVM_UNBOUND;
            } else {
                memcpy(buf + out_len, data + i, unit);
                out_len += unit;
            }
            i += unit;
        }
        CvmValue r = cvm_from_obj(cvm_bytes_new(vm, buf, out_len));
        free(buf);
        return r;
    }
    /* ascii / latin-1 encode via codepoint walk */
    uint32_t limit = is_ascii ? 0x80U : 0x100U;
    uint8_t *buf = (uint8_t *)malloc((size_t)sl * 10U + 1U);
    if (!buf) abort();
    uint32_t out_len = 0;
    uint32_t i = 0;
    while (i < sl) {
        uint32_t cp = 0;
        bool valid = false;
        uint32_t unit = cvm_utf8_decode_unit(data, sl, i, &cp, &valid, true);
        if (!valid) cp = data[i];
        i += unit;
        if (cp < limit) { buf[out_len++] = (uint8_t)cp; continue; }
        if (ekind == CVM_CODEC_SURROGATEESCAPE && cp >= 0xDC80U && cp <= 0xDCFFU) {
            buf[out_len++] = (uint8_t)(cp - 0xDC00U);
        } else if (ekind == CVM_CODEC_IGNORE) {
            continue;
        } else if (ekind == CVM_CODEC_REPLACE) {
            buf[out_len++] = (uint8_t)'?';
        } else if (ekind == CVM_CODEC_BACKSLASHREPLACE) {
            out_len += cvm_escape_cp((char *)buf + out_len, cp);
        } else if (ekind == CVM_CODEC_XMLCHARREFREPLACE) {
            out_len += cvm_xmlcharref_cp((char *)buf + out_len, cp);
        } else if (ekind == CVM_CODEC_SURROGATEESCAPE) {
            free(buf);
            cvm_set_exception(vm, "UnicodeEncodeError", "codec can't encode character");
            return CVM_UNBOUND;
        } else if (ekind == CVM_CODEC_UNKNOWN) {
            free(buf);
            cvm_set_exception(vm, "LookupError", "unknown error handler name");
            return CVM_UNBOUND;
        } else {
            free(buf);
            cvm_set_exception(vm, "UnicodeEncodeError", is_ascii ? "'ascii' codec can't encode character" : "'latin-1' codec can't encode character");
            return CVM_UNBOUND;
        }
    }
    CvmValue r = cvm_from_obj(cvm_bytes_new(vm, buf, out_len));
    free(buf);
    return r;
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
        for (uint32_t i = 0; i < t->len; i++) {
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
        for (uint32_t i = 0; i < t->len; i++) {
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

bool cvm_bytearray_delitem(CvmVM *vm, CvmByteArray *ba, CvmValue key) {
    int64_t idx = 0;
    if (cvm_val_as_i64(key, &idx)) {
        int64_t n = (int64_t)ba->len;
        int64_t i = idx;
        if (i < 0) i += n;
        if (i < 0 || i >= n) {
            cvm_set_exception(vm, "IndexError", "bytearray index out of range");
            return false;
        }
        uint32_t tail = ba->len - (uint32_t)i - 1U;
        if (tail > 0) memmove(ba->data + i, ba->data + i + 1, tail);
        ba->len--;
        if (ba->data != NULL) ba->data[ba->len] = 0;
        return true;
    }
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
        CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
        int64_t start = 0, stop = 0, step = 1, slicelen = 0;
        if (!cvm_normalize_slice(vm, sl->start, sl->stop, sl->step, (int64_t)ba->len,
                                 &start, &stop, &step, &slicelen)) {
            return false;
        }
        if (slicelen <= 0 || ba->len == 0) return true;
        if (step == 1) {
            uint32_t tail = ba->len - (uint32_t)(start + slicelen);
            if (tail > 0) memmove(ba->data + start, ba->data + start + slicelen, tail);
            ba->len -= (uint32_t)slicelen;
            ba->data[ba->len] = 0;
            return true;
        }
        uint8_t *del = (uint8_t *)calloc(ba->len, 1);
        if (!del) abort();
        for (int64_t i = 0, cur = start; i < slicelen; i++, cur += step) {
            if (cur >= 0 && cur < (int64_t)ba->len) del[cur] = 1;
        }
        uint32_t w = 0;
        for (uint32_t i = 0; i < ba->len; i++) {
            if (!del[i]) ba->data[w++] = ba->data[i];
        }
        ba->len = w;
        ba->data[ba->len] = 0;
        free(del);
        return true;
    }
    cvm_set_exception(vm, "TypeError", "bytearray indices must be integers or slices");
    return false;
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

__attribute__((noinline))
__attribute__((noinline))
static bool cvm_bytes_is_ba(CvmValue self) {
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_BYTEARRAY) return true;
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((const CvmInstance *)cvm_as_obj(self))->base_val;
       

 if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_BYTEARRAY) return true;
    }
    return false;
}

__attribute__((noinline))
static CvmValue bytes_m_isascii(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "isascii() requires a bytes-like object");
        return CVM_UNBOUND;
    }
    for (uint32_t i = 0; i < len; i++) {
        if (p[i] >= 0x80U) return CVM_FALSE;
    }
    return CVM_TRUE;
}

__attribute__((noinline))
static CvmValue bytes_m_replace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *selfp = NULL, *oldp = NULL, *newp = NULL;
    uint32_t selflen = 0, oldlen = 0, newlen = 0;
    if (argc < 3 || !cvm_bytes_view(args[0], &selfp, &selflen) ||
        !cvm_bytes_view(args[1], &oldp, &oldlen) ||
        !cvm_bytes_view(args[2], &newp, &newlen)) {
        cvm_set_exception(vm, "TypeError", "replace() requires bytes-like arguments");
        return CVM_UNBOUND;
    }
    int64_t limit = -1;
    if (argc >= 4 && args[3] != CVM_NONE) {
        if (!cvm_val_as_i64(args[3], &limit)) {
            cvm_set_exception(vm, "TypeError", "replace() argument 3 must be int");
            return CVM_UNBOUND;
        }
    }
    bool as_ba = cvm_bytes_is_ba(args[0]);
    uint32_t cap = selflen + 16U;
    uint8_t *buf = (uint8_t *)malloc(cap);
    if (!buf) abort();
    uint32_t out = 0;
    uint32_t p = 0;
    int64_t count = 0;
    if (oldlen == 0) {
        int64_t maxrep = (int64_t)selflen + 1;
        int64_t reps = (limit < 0 || limit > maxrep) ? maxrep : limit;
        for (uint32_t i = 0; i <= selflen; i++) {
            if (count < reps) {
                while (out + newlen >= cap) { cap *= 2U; buf = (uint8_t *)realloc(buf, cap); if (!buf) abort(); }
                if (newlen) memcpy(buf + out, newp, newlen);
                out += newlen;
                count++;
            }
            if (i < selflen) {
                if (out + 1U >= cap) { cap *= 2U; buf = (uint8_t *)realloc(buf, cap); if (!buf) abort(); }
                buf[out++] = selfp[i];
            }
        }
    } else {
        while (p <= selflen) {
            if (limit >= 0 && count >= limit) break;
            uint32_t found = selflen;
            if (oldlen <= selflen - p) {
                for (uint32_t i = p; i + oldlen <= selflen; i++) {
                    if (selfp[i] == oldp[0] && (oldlen == 1U || memcmp(selfp + i, oldp, oldlen) == 0)) {
                        found = i;
                        break;
                    }
                }
            }
            uint32_t seg = found - p;
            while (out + seg + newlen + 1U >= cap) { cap *= 2U; buf = (uint8_t *)realloc(buf, cap); if (!buf) abort(); }
            if (seg) memcpy(buf + out, selfp + p, seg);
            out += seg;
            if (found < selflen) {
                if (newlen) memcpy(buf + out, newp, newlen);
                out += newlen;
                p = found + oldlen;
                count++;
            } else {
                p = selflen;
                break;
            }
        }
        if (p < selflen) {
            uint32_t rem = selflen - p;
            while (out + rem + 1U >= cap) { cap *= 2U; buf = (uint8_t *)realloc(buf, cap); if (!buf) abort(); }
            memcpy(buf + out, selfp + p, rem);
            out += rem;
        }
    }
    CvmValue res = as_ba ? cvm_from_obj(cvm_bytearray_new(vm, buf, out))
                         : cvm_from_obj(cvm_bytes_new(vm, buf, out));
    free(buf);
    return res;
}

static CvmValue bytes_m_isdigit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    const uint8_t *p = NULL; uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) return CVM_FALSE;
    if (len == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < len; i++) if (p[i] < '0' || p[i] > '9') return CVM_FALSE;
    return CVM_TRUE;
}
__attribute__((noinline))
static CvmValue bytes_m_isalpha(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    const uint8_t *p = NULL; uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) return CVM_FALSE;
    if (len == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < len; i++) {
        uint8_t c = p[i];
        if (!((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z'))) return CVM_FALSE;
    }
    return CVM_TRUE;
}
__attribute__((noinline))
static CvmValue bytes_m_isalnum(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    const uint8_t *p = NULL; uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) return CVM_FALSE;
    if (len == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < len; i++) {
        uint8_t c = p[i];
        if (!((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9'))) return CVM_FALSE;
    }
    return CVM_TRUE;
}
__attribute__((noinline))
static CvmValue bytes_m_isspace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    const uint8_t *p = NULL; uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) return CVM_FALSE;
    if (len == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < len; i++) {
        uint8_t c = p[i];
        if (!(c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f')) return CVM_FALSE;
    }
    return CVM_TRUE;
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

__attribute__((noinline))
static CvmValue bytes_m_capitalize(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "capitalize() requires bytes");
        return CVM_UNBOUND;
    }
    CvmBytes *res = cvm_bytes_new(vm, p, len);
    if (len > 0) {
        if (res->data[0] >= 'a' && res->data[0] <= 'z') res->data[0] -= 32;
        for (uint32_t i = 1; i < len; i++) {
            if (res->data[i] >= 'A' && res->data[i] <= 'Z') res->data[i] += 32;
        }
    }
    return cvm_from_obj(res);
}

__attribute__((noinline))
static CvmValue bytes_m_swapcase(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "swapcase() requires bytes");
        return CVM_UNBOUND;
    }
    CvmBytes *res = cvm_bytes_new(vm, p, len);
    for (uint32_t i = 0; i < len; i++) {
        if (res->data[i] >= 'a' && res->data[i] <= 'z') res->data[i] -= 32;
        else if (res->data[i] >= 'A' && res->data[i] <= 'Z') res->data[i] += 32;
    }
    return cvm_from_obj(res);
}

__attribute__((noinline))
static CvmValue bytes_m_title(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "title() requires bytes");
        return CVM_UNBOUND;
    }
    CvmBytes *res = cvm_bytes_new(vm, p, len);
    bool prev_cased = false;
    for (uint32_t i = 0; i < len; i++) {
        uint8_t c = res->data[i];
        bool is_lower = (c >= 'a' && c <= 'z');
        bool is_upper = (c >= 'A' && c <= 'Z');
        if (is_lower) {
            if (!prev_cased) res->data[i] = (uint8_t)(c - 32);
            prev_cased = true;
        } else if (is_upper) {
            if (prev_cased) res->data[i] = (uint8_t)(c + 32);
            prev_cased = true;
        } else {
            prev_cased = false;
        }
    }
    return cvm_from_obj(res);
}

__attribute__((noinline))
static CvmValue bytes_m_expandtabs(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if ((argc != 1 && argc != 2) || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "expandtabs() requires bytes and optional tabsize");
        return CVM_UNBOUND;
    }
    int64_t tabsize = 8;
    if (argc == 2) {
        if (!cvm_is_smi(args[1])) {
            cvm_set_exception(vm, "TypeError", "tabsize must be int");
            return CVM_UNBOUND;
        }
        tabsize = cvm_as_smi(args[1]);
    }
    size_t cap = (size_t)len;
    size_t col = 0;
    for (uint32_t i = 0; i < len; i++) {
        uint8_t c = p[i];
        if (c == '\t') {
            if (tabsize > 0) {
                size_t add = (size_t)tabsize - (col % (size_t)tabsize);
                cap += add - 1;
                col += add;
            } else {
                cap -= 1;
            }
        } else if (c == '\n' || c == '\r') {
            col = 0;
        } else {
            col++;
        }
    }
    uint8_t *buf = (uint8_t *)malloc(cap > 0 ? cap : 1);
    if (!buf) abort();
    size_t out = 0;
    col = 0;
    for (uint32_t i = 0; i < len; i++) {
        uint8_t c = p[i];
        if (c == '\t') {
            if (tabsize > 0) {
                size_t add = (size_t)tabsize - (col % (size_t)tabsize);
                memset(buf + out, ' ', add);
                out += add;
                col += add;
            }
        } else {
            buf[out++] = c;
            if (c == '\n' || c == '\r') col = 0;
            else col++;
        }
    }
    CvmBytes *res = cvm_bytes_new(vm, buf, (uint32_t)out);
    free(buf);
    return cvm_from_obj(res);
}

__attribute__((noinline))
static CvmValue bytes_m_islower(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "islower() requires bytes");
        return CVM_UNBOUND;
    }
    bool has_cased = false;
    for (uint32_t i = 0; i < len; i++) {
        uint8_t c = p[i];
        if (c >= 'A' && c <= 'Z') return CVM_FALSE;
        if (c >= 'a' && c <= 'z') has_cased = true;
    }
    return has_cased ? CVM_TRUE : CVM_FALSE;
}

__attribute__((noinline))
static CvmValue bytes_m_isupper(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "isupper() requires bytes");
        return CVM_UNBOUND;
    }
    bool has_cased = false;
    for (uint32_t i = 0; i < len; i++) {
        uint8_t c = p[i];
        if (c >= 'a' && c <= 'z') return CVM_FALSE;
        if (c >= 'A' && c <= 'Z') has_cased = true;
    }
    return has_cased ? CVM_TRUE : CVM_FALSE;
}

__attribute__((noinline))
static CvmValue bytes_m_istitle(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc != 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "istitle() requires bytes");
        return CVM_UNBOUND;
    }
    bool has_cased = false;
    bool prev_cased = false;
    for (uint32_t i = 0; i < len; i++) {
        uint8_t c = p[i];
        if (c >= 'A' && c <= 'Z') {
            if (prev_cased) return CVM_FALSE;
            has_cased = true;
            prev_cased = true;
        } else if (c >= 'a' && c <= 'z') {
            if (!prev_cased) return CVM_FALSE;
            has_cased = true;
            prev_cased = true;
        } else {
            prev_cased = false;
        }
    }
    return has_cased ? CVM_TRUE : CVM_FALSE;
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
    char ftmp[8];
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

static CvmValue mv_m_enter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_MEMORYVIEW) {
        cvm_set_exception(vm, "TypeError", "requires a memoryview");
        return CVM_UNBOUND;
    }
    CvmMemoryView *mv = (CvmMemoryView *)cvm_as_obj(args[0]);
    if (mv->released) {
        cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
        return CVM_UNBOUND;
    }
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue mv_m_exit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    if (argc >= 1 && cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_MEMORYVIEW) {
        CvmMemoryView *mv = (CvmMemoryView *)cvm_as_obj(args[0]);
        if (!mv->released) {
            mv->released = 1;
            mv->ptr = NULL;
            mv->len = 0;
            if (cvm_is_obj(mv->owner) && cvm_as_obj(mv->owner)->kind == CVM_OBJ_INSTANCE) {
                CvmValue bv = ((CvmInstance *)cvm_as_obj(mv->owner))->base_val;
                if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_BYTESIO) {
                    CvmBytesIO *bio = (CvmBytesIO *)cvm_as_obj(bv);
                    if (bio->exports > 0) bio->exports--;
                }
            }
            if (mv->owner != CVM_UNBOUND && mv->owner != CVM_NONE) {
                cvm_decref(vm, mv->owner);
                mv->owner = CVM_NONE;
            }
        }
    }
    return CVM_FALSE;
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
        if (cvm_is_obj(mv->owner) && cvm_as_obj(mv->owner)->kind == CVM_OBJ_INSTANCE) {
            CvmValue bv = ((CvmInstance *)cvm_as_obj(mv->owner))->base_val;
            if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_BYTESIO) {
                CvmBytesIO *bio = (CvmBytesIO *)cvm_as_obj(bv);
                if (bio->exports > 0) bio->exports--;
            }
        }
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
    if (cvm_is_obj(arg) && cvm_as_obj(arg)->kind == CVM_OBJ_MEMORYVIEW &&
        ((CvmMemoryView *)cvm_as_obj(arg))->released) {
        cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(arg) && cvm_as_obj(arg)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue bv = cvm_bytes_from_proxy(vm, arg, as_ba);
        if (bv == CVM_UNBOUND) return CVM_UNBOUND;
        if (bv != CVM_NOT_IMPL) return bv;
    }
    const uint8_t *bp = NULL;
    uint32_t blen = 0;
    if (cvm_bytes_view(arg, &bp, &blen)) {
        return as_ba ? cvm_from_obj(cvm_bytearray_new(vm, bp, blen))
                     : cvm_from_obj(cvm_bytes_new(vm, bp, blen));
    }
    /* bytes(obj) honors a Python-level __bytes__ (bytearray() does not). */
    if (!as_ba && cvm_is_obj(arg) && cvm_as_obj(arg)->kind == CVM_OBJ_INSTANCE) {
        CvmValue k_b = cvm_string_new(vm, "__bytes__", 9);
        CvmValue fn = cvm_type_lookup_mro(((CvmInstance *)cvm_as_obj(arg))->type, k_b);
        cvm_decref(vm, k_b);
        if (fn != CVM_UNBOUND && fn != CVM_NONE) {
            CvmValue r = cvm_call_value(vm, fn, &arg, 1, NULL);
            if (r == CVM_UNBOUND) return CVM_UNBOUND;
            const uint8_t *rp = NULL;
            uint32_t rl = 0;
            if (!cvm_bytes_view(r, &rp, &rl)) {
                cvm_decref(vm, r);
                cvm_set_exception(vm, "TypeError", "__bytes__() returned non-bytes");
                return CVM_UNBOUND;
            }
            CvmValue res = cvm_from_obj(cvm_bytes_new(vm, rp, rl));
            cvm_decref(vm, r);
            return res;
        }
    }
    char tmp[8];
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
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_GO_PROXY) {
        return cvm_proxy_memoryview(vm, (CvmGoProxy *)cvm_as_obj(args[0]));
    }
    CvmMemoryView *mv = cvm_memoryview_new(vm, args[0]);
    if (mv == NULL) return CVM_UNBOUND;
    return cvm_from_obj(mv);
}

static CvmValue bytes_m_maketrans(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "maketrans expected 2 arguments");
        return CVM_UNBOUND;
    }
    const uint8_t *fp = NULL, *tp = NULL;
    uint32_t fl = 0, tl = 0;
    if (!cvm_bytes_view(args[0], &fp, &fl) || !cvm_bytes_view(args[1], &tp, &tl)) {
        cvm_set_exception(vm, "TypeError", "maketrans arguments must be bytes-like objects");
        return CVM_UNBOUND;
    }
    if (fl != tl) {
        cvm_set_exception(vm, "ValueError", "maketrans arguments must have equal length");
        return CVM_UNBOUND;
    }
    uint8_t table[256];
    for (uint32_t i = 0; i < 256; i++) table[i] = (uint8_t)i;
    for (uint32_t i = 0; i < fl; i++) table[fp[i]] = tp[i];
    return cvm_from_obj(cvm_bytes_new(vm, table, 256));
}

static CvmValue bytes_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    const uint8_t *pa = NULL, *pb = NULL;
    uint32_t la = 0, lb = 0;
    if (!cvm_bytes_view(args[0], &pa, &la) || !cvm_bytes_view(args[1], &pb, &lb)) {
        return CVM_NOT_IMPL;
    }
    bool eq = (la == lb) && (la == 0 || memcmp(pa, pb, la) == 0);
    return cvm_from_bool(eq);
}

static CvmValue bytes_m_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmValue r = bytes_m_eq(vm, args, argc, kw);
    if (r == CVM_NOT_IMPL || r == CVM_UNBOUND) return r;
    return cvm_from_bool(r == CVM_FALSE);
}

static CvmValue bytes_m_ord(CvmVM *vm, const CvmValue *args, uint32_t argc, int op) {
    if (argc != 2) return CVM_NOT_IMPL;
    const uint8_t *pa = NULL, *pb = NULL;
    uint32_t la = 0, lb = 0;
    if (!cvm_bytes_view(args[0], &pa, &la) || !cvm_bytes_view(args[1], &pb, &lb)) {
        return CVM_NOT_IMPL;
    }
    uint32_t minl = la < lb ? la : lb;
    int c = minl ? memcmp(pa, pb, minl) : 0;
    if (c == 0) c = (la > lb) - (la < lb);
    (void)vm;
    switch (op) {
    case 0: return cvm_from_bool(c < 0);
    case 1: return cvm_from_bool(c <= 0);
    case 2: return cvm_from_bool(c > 0);
    default: return cvm_from_bool(c >= 0);
    }
}

static CvmValue bytes_m_lt(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return bytes_m_ord(vm, a, n, 0); }
static CvmValue bytes_m_le(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return bytes_m_ord(vm, a, n, 1); }
static CvmValue bytes_m_gt(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return bytes_m_ord(vm, a, n, 2); }
static CvmValue bytes_m_ge(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return bytes_m_ord(vm, a, n, 3); }

static CvmValue bytes_m_hex(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "hex() requires a bytes-like object");
        return CVM_UNBOUND;
    }
    char sep = 0;
    bool has_sep = false;
    int64_t bps = 1;
    if (argc >= 2 && args[1] != CVM_NONE) {
        char t1[8];
        const char *sp = NULL;
        uint32_t sl = 0;
        if (cvm_str_view(args[1], t1, &sp, &sl) && sl == 1) {
            sep = sp[0];
            has_sep = true;
        } else {
            const uint8_t *bp = NULL;
            uint32_t bl = 0;
            if (cvm_bytes_view(args[1], &bp, &bl) && bl == 1) {
                sep = (char)bp[0];
                has_sep = true;
            } else {
                cvm_set_exception(vm, "TypeError", "sep must be a single character str or bytes");
                return CVM_UNBOUND;
            }
        }
    }
    if (argc >= 3 && args[2] != CVM_NONE && !cvm_val_as_i64(args[2], &bps)) {
        cvm_set_exception(vm, "TypeError", "bytes_per_sep must be an integer");
        return CVM_UNBOUND;
    }
    if (kw != NULL && kw->count > 0) {
        CvmValue k1 = cvm_string_new(vm, "sep", 3);
        CvmValue v1 = CVM_UNBOUND;
        if (cvm_dict_get(kw, k1, &v1) && v1 != CVM_NONE) {
            CvmValue tmp_args[2] = { args[0], v1 };
            CvmValue r = bytes_m_hex(vm, tmp_args, 2, NULL);
            cvm_decref(vm, k1);
            return r;
        }
        cvm_decref(vm, k1);
    }
    if (bps == 0) {
        cvm_set_exception(vm, "ValueError", "bytes_per_sep must not be zero");
        return CVM_UNBOUND;
    }
    uint32_t group = (uint32_t)(bps > 0 ? bps : -bps);
    uint32_t ngroups = (len + group - 1) / (group ? group : 1);
    uint32_t nsep = (has_sep && len > 0 && ngroups > 1) ? ngroups - 1 : 0;
    if (has_sep && bps != 0 && len > 0 && group == 0) nsep = 0;
    char *buf = (char *)malloc((size_t)len * 2U + nsep + 1U);
    if (!buf) abort();
    const char *hexd = "0123456789abcdef";
    uint32_t out = 0;
    /* Groups counted from the right when bytes_per_sep > 0 (first group
     * may be shorter), from the left otherwise. */
    {
        uint32_t gsize = group;
        if (bps > 0 && len > 0) {
            uint32_t rem = len % group;
            gsize = (rem == 0) ? group : rem;
        }
        uint32_t i = 0;
        bool first = true;
        while (i < len) {
            if (!first && has_sep) buf[out++] = sep;
            first = false;
            uint32_t end = i + gsize;
            if (end > len) end = len;
            for (; i < end; i++) {
                buf[out++] = hexd[p[i] >> 4];
                buf[out++] = hexd[p[i] & 0xFU];
            }
            gsize = group;
        }
    }
    CvmValue r = cvm_string_new(vm, buf, out);
    free(buf);
    return r;
}

static CvmValue bytes_m_strip_impl(CvmVM *vm, const CvmValue *args, uint32_t argc, int mode) {
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "strip() requires a bytes-like object");
        return CVM_UNBOUND;
    }
    bool settab[256];
    bool has_set = false;
    if (argc >= 2 && args[1] != CVM_NONE) {
        const uint8_t *cp = NULL;
        uint32_t cl = 0;
        if (!cvm_bytes_view(args[1], &cp, &cl)) {
            cvm_set_exception(vm, "TypeError", "strip() argument must be bytes or None");
            return CVM_UNBOUND;
        }
        memset(settab, 0, sizeof(settab));
        for (uint32_t i = 0; i < cl; i++) settab[cp[i]] = true;
        has_set = true;
    }
    /* mode: 0=lstrip, 1=rstrip, 2=strip */
    uint32_t start = 0, end = len;
    if (mode != 1) {
        while (start < end) {
            uint8_t c = p[start];
            bool inset = has_set ? settab[c] : (c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f');
            if (!inset) break;
            start++;
        }
    }
    if (mode != 0) {
        while (end > start) {
            uint8_t c = p[end - 1];
            bool inset = has_set ? settab[c] : (c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f');
            if (!inset) break;
            end--;
        }
    }
    return cvm_from_obj(cvm_bytes_new(vm, p + start, end - start));
}

static CvmValue bytes_m_strip(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return bytes_m_strip_impl(vm, a, n, 2); }
static CvmValue bytes_m_lstrip(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return bytes_m_strip_impl(vm, a, n, 0); }
static CvmValue bytes_m_rstrip(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return bytes_m_strip_impl(vm, a, n, 1); }

static CvmValue bytes_m_just_common(CvmVM *vm, const CvmValue *args, uint32_t argc, int mode) {
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 2 || argc > 3 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "justify requires a bytes-like self");
        return CVM_UNBOUND;
    }
    int64_t width = 0;
    if (!cvm_val_as_i64(args[1], &width)) {
        cvm_set_exception(vm, "TypeError", "width must be int");
        return CVM_UNBOUND;
    }
    uint8_t fill = ' ';
    if (argc == 3) {
        const uint8_t *fp = NULL;
        uint32_t fl = 0;
        if (!cvm_bytes_view(args[2], &fp, &fl) || fl != 1) {
            cvm_set_exception(vm, "TypeError", "fillchar must be a bytes-like object of length 1");
            return CVM_UNBOUND;
        }
        fill = fp[0];
    }
    if (width <= (int64_t)len) {
        cvm_incref(args[0]);
        return args[0];
    }
    uint64_t pad64 = (uint64_t)(width - (int64_t)len);
    if (pad64 > 0x7FFFFFFFU || (uint64_t)len + pad64 > 0x7FFFFFFFU) {
        cvm_set_exception(vm, "OverflowError", "result too large");
        return CVM_UNBOUND;
    }
    uint32_t pad = (uint32_t)pad64;
    uint32_t total = len + pad;
    uint32_t left = (mode == 0) ? 0U : (mode == 1 ? pad : pad / 2U);
    uint32_t right = pad - left;
    bool is_ba = cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_BYTEARRAY;
    uint8_t *out = (uint8_t *)malloc((size_t)total + 1U);
    if (!out) abort();
    if (left) memset(out, fill, left);
    if (len) memcpy(out + left, p, len);
    if (right) memset(out + left + len, fill, right);
    out[total] = 0;
    CvmValue res = is_ba ? cvm_from_obj(cvm_bytearray_new(vm, out, total))
                         : cvm_from_obj(cvm_bytes_new(vm, out, total));
    free(out);
    return res;
}

static CvmValue bytes_m_ljust(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return bytes_m_just_common(vm, a, n, 0); }
static CvmValue bytes_m_rjust(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return bytes_m_just_common(vm, a, n, 1); }
static CvmValue bytes_m_center(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return bytes_m_just_common(vm, a, n, 2); }

static CvmValue bytes_m_zfill(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc != 2 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "zfill() requires a bytes-like object and width");
        return CVM_UNBOUND;
    }
    int64_t width = 0;
    if (!cvm_val_as_i64(args[1], &width)) {
        cvm_set_exception(vm, "TypeError", "width must be int");
        return CVM_UNBOUND;
    }
    if (width <= (int64_t)len) {
        cvm_incref(args[0]);
        return args[0];
    }
    uint64_t pad64 = (uint64_t)(width - (int64_t)len);
    if (pad64 > 0x7FFFFFFFU) {
        cvm_set_exception(vm, "OverflowError", "result too large");
        return CVM_UNBOUND;
    }
    uint32_t pad = (uint32_t)pad64;
    uint32_t total = len + pad;
    bool sign = len > 0 && (p[0] == '+' || p[0] == '-');
    bool is_ba = cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_BYTEARRAY;
    uint8_t *out = (uint8_t *)malloc((size_t)total + 1U);
    if (!out) abort();
    uint32_t o = 0;
    if (sign) out[o++] = p[0];
    memset(out + o, '0', pad);
    o += pad;
    if (len > (sign ? 1U : 0U)) memcpy(out + o, p + (sign ? 1U : 0U), len - (sign ? 1U : 0U));
    out[total] = 0;
    CvmValue res = is_ba ? cvm_from_obj(cvm_bytearray_new(vm, out, total))
                         : cvm_from_obj(cvm_bytes_new(vm, out, total));
    free(out);
    return res;
}

static CvmValue bytes_m_removeprefix(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL, *pre = NULL;
    uint32_t len = 0, plen = 0;
    if (argc != 2 || !cvm_bytes_view(args[0], &p, &len) || !cvm_bytes_view(args[1], &pre, &plen)) {
        cvm_set_exception(vm, "TypeError", "removeprefix() requires bytes-like arguments");
        return CVM_UNBOUND;
    }
    if (plen <= len && (plen == 0 || memcmp(p, pre, plen) == 0)) {
        return cvm_from_obj(cvm_bytes_new(vm, p + plen, len - plen));
    }
    return cvm_from_obj(cvm_bytes_new(vm, p, len));
}

static CvmValue bytes_m_removesuffix(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL, *suf = NULL;
    uint32_t len = 0, slen = 0;
    if (argc != 2 || !cvm_bytes_view(args[0], &p, &len) || !cvm_bytes_view(args[1], &suf, &slen)) {
        cvm_set_exception(vm, "TypeError", "removesuffix() requires bytes-like arguments");
        return CVM_UNBOUND;
    }
    if (slen <= len && (slen == 0 || memcmp(p + len - slen, suf, slen) == 0)) {
        return cvm_from_obj(cvm_bytes_new(vm, p, len - slen));
    }
    return cvm_from_obj(cvm_bytes_new(vm, p, len));
}

static bool bytes_is_space(uint8_t c) {
    return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f';
}

static CvmValue bytes_piece_new(CvmVM *vm, bool as_ba, const uint8_t *p, uint32_t n) {
    return as_ba ? cvm_from_obj(cvm_bytearray_new(vm, p, n))
                 : cvm_from_obj(cvm_bytes_new(vm, p, n));
}

static CvmValue bytes_m_split_impl(CvmVM *vm, const CvmValue *args, uint32_t argc, bool reverse) {
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "split() requires a bytes-like object");
        return CVM_UNBOUND;
    }
    bool as_ba = cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_BYTEARRAY;
    CvmValue sep_v = (argc >= 2) ? args[1] : CVM_NONE;
    int64_t maxsplit = -1;
    if (argc >= 3 && !cvm_val_as_i64(args[2], &maxsplit)) {
        cvm_set_exception(vm, "TypeError", "maxsplit must be an integer");
        return CVM_UNBOUND;
    }
    if (reverse && maxsplit < 0) {
        return bytes_m_split_impl(vm, args, argc, false);
    }
    const uint8_t *sep = NULL;
    uint32_t slen = 0;
    bool have_sep = sep_v != CVM_NONE;
    if (have_sep && !cvm_bytes_view(sep_v, &sep, &slen)) {
        cvm_set_exception(vm, "TypeError", "sep must be bytes or None");
        return CVM_UNBOUND;
    }
    if (have_sep && slen == 0) {
        cvm_set_exception(vm, "ValueError", "empty separator");
        return CVM_UNBOUND;
    }
    CvmList *out = cvm_list_new(vm, 8);
    if (!reverse) {
        if (!have_sep) {
            uint32_t i = 0;
            int64_t splits = 0;
            while (i < len) {
                while (i < len && bytes_is_space(p[i])) i++;
                if (i >= len) break;
                if (maxsplit >= 0 && splits >= maxsplit) {
                    uint32_t end = len;
                    while (end > i && bytes_is_space(p[end - 1])) end--;
                    CvmValue tok = bytes_piece_new(vm, as_ba, p + i, end - i);
                    cvm_list_append(vm, out, tok);
                    cvm_decref(vm, tok);
                    break;
                }
                uint32_t start = i;
                while (i < len && !bytes_is_space(p[i])) i++;
                CvmValue tok = bytes_piece_new(vm, as_ba, p + start, i - start);
                cvm_list_append(vm, out, tok);
                cvm_decref(vm, tok);
                splits++;
            }
            return cvm_from_obj(out);
        }
        uint32_t pos = 0;
        int64_t splits = 0;
        while (maxsplit < 0 || splits < maxsplit) {
            int64_t found = bytes_memfind(p, (int64_t)pos, (int64_t)len, sep, slen);
            if (found < 0) break;
            CvmValue tok = bytes_piece_new(vm, as_ba, p + pos, (uint32_t)found - pos);
            cvm_list_append(vm, out, tok);
            cvm_decref(vm, tok);
            pos = (uint32_t)found + slen;
            splits++;
        }
        CvmValue rem = bytes_piece_new(vm, as_ba, p + pos, len - pos);
        cvm_list_append(vm, out, rem);
        cvm_decref(vm, rem);
        return cvm_from_obj(out);
    }
    /* reverse with finite maxsplit: collect pieces from the right */
    if (!have_sep) {
        uint32_t end = len;
        int64_t splits = 0;
        while (end > 0) {
            while (end > 0 && bytes_is_space(p[end - 1])) end--;
            if (end == 0) break;
            if (splits >= maxsplit) {
                uint32_t start = 0;
                while (start < end && bytes_is_space(p[start])) start++;
                CvmValue tok = bytes_piece_new(vm, as_ba, p + start, end - start);
                cvm_list_append(vm, out, tok);
                cvm_decref(vm, tok);
                break;
            }
            uint32_t tok_end = end;
            while (end > 0 && !bytes_is_space(p[end - 1])) end--;
            CvmValue tok = bytes_piece_new(vm, as_ba, p + end, tok_end - end);
            cvm_list_append(vm, out, tok);
            cvm_decref(vm, tok);
            splits++;
        }
    } else {
        uint32_t end = len;
        int64_t splits = 0;
        while (splits < maxsplit) {
            int64_t found = bytes_memrfind(p, 0, (int64_t)end, sep, slen);
            if (found < 0) break;
            uint32_t tok_start = (uint32_t)found + slen;
            CvmValue tok = bytes_piece_new(vm, as_ba, p + tok_start, end - tok_start);
            cvm_list_append(vm, out, tok);
            cvm_decref(vm, tok);
            end = (uint32_t)found;
            splits++;
        }
        CvmValue head = bytes_piece_new(vm, as_ba, p, end);
        cvm_list_append(vm, out, head);
        cvm_decref(vm, head);
    }
    for (uint32_t i = 0; i < out->len / 2; i++) {
        CvmValue t = out->items[i];
        out->items[i] = out->items[out->len - 1 - i];
        out->items[out->len - 1 - i] = t;
    }
    return cvm_from_obj(out);
}

static CvmValue bytes_m_split(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return bytes_m_split_impl(vm, args, argc, false);
}

static CvmValue bytes_m_rsplit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return bytes_m_split_impl(vm, args, argc, true);
}

static CvmValue bytes_m_partition_impl(CvmVM *vm, const CvmValue *args, uint32_t argc, bool reverse) {
    (void)argc;
    const uint8_t *p = NULL, *sep = NULL;
    uint32_t len = 0, slen = 0;
    if (argc < 2 || !cvm_bytes_view(args[0], &p, &len) || !cvm_bytes_view(args[1], &sep, &slen)) {
        cvm_set_exception(vm, "TypeError", "partition() argument must be bytes");
        return CVM_UNBOUND;
    }
    if (slen == 0) {
        cvm_set_exception(vm, "ValueError", "empty separator");
        return CVM_UNBOUND;
    }
    bool as_ba = cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_BYTEARRAY;
    int64_t found = reverse ? bytes_memrfind(p, 0, (int64_t)len, sep, slen)
                            : bytes_memfind(p, 0, (int64_t)len, sep, slen);
    CvmTuple *out = cvm_tuple_new(vm, 3);
    if (found < 0) {
        CvmValue empty = bytes_piece_new(vm, as_ba, p, 0);
        CvmValue whole = bytes_piece_new(vm, as_ba, p, len);
        if (reverse) {
            out->items[0] = empty;
            out->items[1] = bytes_piece_new(vm, as_ba, p, 0);
            out->items[2] = whole;
        } else {
            out->items[0] = whole;
            out->items[1] = empty;
            out->items[2] = bytes_piece_new(vm, as_ba, p, 0);
        }
        return cvm_from_obj(out);
    }
    out->items[0] = bytes_piece_new(vm, as_ba, p, (uint32_t)found);
    out->items[1] = bytes_piece_new(vm, as_ba, sep, slen);
    out->items[2] = bytes_piece_new(vm, as_ba, p + found + slen, len - (uint32_t)found - slen);
    return cvm_from_obj(out);
}

static CvmValue bytes_m_partition(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return bytes_m_partition_impl(vm, args, argc, false);
}

static CvmValue bytes_m_rpartition(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return bytes_m_partition_impl(vm, args, argc, true);
}

static CvmValue bytes_m_splitlines(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    const uint8_t *p = NULL;
    uint32_t len = 0;
    if (argc < 1 || !cvm_bytes_view(args[0], &p, &len)) {
        cvm_set_exception(vm, "TypeError", "splitlines() requires a bytes-like object");
        return CVM_UNBOUND;
    }
    bool keepends = (argc >= 2) ? cvm_val_truthy(args[1]) : false;
    bool as_ba = cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_BYTEARRAY;
    CvmList *out = cvm_list_new(vm, 8);
    uint32_t start = 0, i = 0;
    while (i < len) {
        uint8_t c = p[i];
        if (c == '\n' || c == '\r') {
            uint32_t brk_end = i + 1;
            if (c == '\r' && brk_end < len && p[brk_end] == '\n') brk_end++;
            CvmValue tok = bytes_piece_new(vm, as_ba, p + start,
                                           (keepends ? brk_end : i) - start);
            cvm_list_append(vm, out, tok);
            cvm_decref(vm, tok);
            start = brk_end;
            i = brk_end;
        } else {
            i++;
        }
    }
    if (start < len) {
        CvmValue tok = bytes_piece_new(vm, as_ba, p + start, len - start);
        cvm_list_append(vm, out, tok);
        cvm_decref(vm, tok);
    }
    return cvm_from_obj(out);
}

static bool bytearray_reserve(CvmVM *vm, CvmByteArray *ba, uint32_t need) {
    (void)vm;
    if (need <= ba->cap) return true;
    uint32_t ncap = ba->cap ? ba->cap : 16U;
    while (ncap < need) ncap *= 2U;
    uint8_t *nd = (uint8_t *)realloc(ba->data, ncap);
    if (!nd) abort();
    ba->data = nd;
    ba->cap = ncap;
    return true;
}

static CvmByteArray *expect_bytearray_self(CvmVM *vm, const CvmValue *args, uint32_t argc,
                                           const char *fname) {
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_BYTEARRAY) {
        char buf[96];
        snprintf(buf, sizeof(buf), "%s() requires a bytearray", fname);
        cvm_set_exception(vm, "TypeError", buf);
        return NULL;
    }
    return (CvmByteArray *)cvm_as_obj(args[0]);
}

static bool bytearray_extend_bytes(CvmVM *vm, CvmByteArray *ba, const uint8_t *p, uint32_t n) {
    if (!bytearray_reserve(vm, ba, ba->len + n)) return false;
    if (n > 0) memcpy(ba->data + ba->len, p, n);
    ba->len += n;
    return true;
}

static CvmValue bytearray_m_append(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmByteArray *ba = expect_bytearray_self(vm, args, argc, "append");
    if (!ba) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "append() takes exactly one argument");
        return CVM_UNBOUND;
    }
    int64_t v = 0;
    if (!cvm_val_as_i64(args[1], &v)) {
        cvm_set_exception(vm, "TypeError", "append() argument must be an integer");
        return CVM_UNBOUND;
    }
    if (v < 0 || v > 255) {
        cvm_set_exception(vm, "ValueError", "bytearray must be in range(0, 256)");
        return CVM_UNBOUND;
    }
    bytearray_reserve(vm, ba, ba->len + 1);
    ba->data[ba->len++] = (uint8_t)v;
    return CVM_NONE;
}

static CvmValue bytearray_m_extend(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmByteArray *ba = expect_bytearray_self(vm, args, argc, "extend");
    if (!ba) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "extend() takes exactly one argument");
        return CVM_UNBOUND;
    }
    const uint8_t *p = NULL;
    uint32_t n = 0;
    if (cvm_bytes_view(args[1], &p, &n)) {
        bytearray_extend_bytes(vm, ba, p, n);
        return CVM_NONE;
    }
    CvmList *lst = cvm_list_new(vm, 16);
    if (!cvm_list_extend_iter(vm, lst, args[1])) {
        cvm_decref(vm, cvm_from_obj(lst));
        return CVM_UNBOUND;
    }
    for (uint32_t i = 0; i < lst->len; i++) {
        int64_t v = 0;
        if (!cvm_val_as_i64(lst->items[i], &v) || v < 0 || v > 255) {
            cvm_decref(vm, cvm_from_obj(lst));
            cvm_set_exception(vm, "ValueError", "bytearray must be in range(0, 256)");
            return CVM_UNBOUND;
        }
        bytearray_reserve(vm, ba, ba->len + 1);
        ba->data[ba->len++] = (uint8_t)v;
    }
    cvm_decref(vm, cvm_from_obj(lst));
    return CVM_NONE;
}

static CvmValue bytearray_m_insert(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmByteArray *ba = expect_bytearray_self(vm, args, argc, "insert");
    if (!ba) return CVM_UNBOUND;
    if (argc != 3) {
        cvm_set_exception(vm, "TypeError", "insert() takes exactly two arguments");
        return CVM_UNBOUND;
    }
    int64_t idx = 0, v = 0;
    if (!cvm_val_as_i64(args[1], &idx) || !cvm_val_as_i64(args[2], &v)) {
        cvm_set_exception(vm, "TypeError", "insert() arguments must be integers");
        return CVM_UNBOUND;
    }
    if (v < 0 || v > 255) {
        cvm_set_exception(vm, "ValueError", "bytearray must be in range(0, 256)");
        return CVM_UNBOUND;
    }
    if (idx < 0) idx += (int64_t)ba->len;
    if (idx < 0) idx = 0;
    if (idx > (int64_t)ba->len) idx = (int64_t)ba->len;
    bytearray_reserve(vm, ba, ba->len + 1);
    memmove(ba->data + idx + 1, ba->data + idx, ba->len - (uint32_t)idx);
    ba->data[idx] = (uint8_t)v;
    ba->len++;
    return CVM_NONE;
}

static CvmValue bytearray_m_pop(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmByteArray *ba = expect_bytearray_self(vm, args, argc, "pop");
    if (!ba) return CVM_UNBOUND;
    if (ba->len == 0) {
        cvm_set_exception(vm, "IndexError", "pop from empty bytearray");
        return CVM_UNBOUND;
    }
    int64_t idx = (int64_t)ba->len - 1;
    if (argc >= 2 && !cvm_val_as_i64(args[1], &idx)) {
        cvm_set_exception(vm, "TypeError", "pop() argument must be an integer");
        return CVM_UNBOUND;
    }
    if (idx < 0) idx += (int64_t)ba->len;
    if (idx < 0 || idx >= (int64_t)ba->len) {
        cvm_set_exception(vm, "IndexError", "pop index out of range");
        return CVM_UNBOUND;
    }
    uint8_t v = ba->data[idx];
    memmove(ba->data + idx, ba->data + idx + 1, ba->len - (uint32_t)idx - 1);
    ba->len--;
    return cvm_from_smi((int64_t)v);
}

static CvmValue bytearray_m_remove(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmByteArray *ba = expect_bytearray_self(vm, args, argc, "remove");
    if (!ba) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "remove() takes exactly one argument");
        return CVM_UNBOUND;
    }
    int64_t v = 0;
    if (!cvm_val_as_i64(args[1], &v)) {
        cvm_set_exception(vm, "TypeError", "remove() argument must be an integer");
        return CVM_UNBOUND;
    }
    for (uint32_t i = 0; i < ba->len; i++) {
        if ((int64_t)ba->data[i] == v) {
            memmove(ba->data + i, ba->data + i + 1, ba->len - i - 1);
            ba->len--;
            return CVM_NONE;
        }
    }
    cvm_set_exception(vm, "ValueError", "bytearray.remove(x): x not in bytearray");
    return CVM_UNBOUND;
}

static CvmValue bytearray_m_clear(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmByteArray *ba = expect_bytearray_self(vm, args, argc, "clear");
    if (!ba) return CVM_UNBOUND;
    ba->len = 0;
    return CVM_NONE;
}

static CvmValue bytearray_m_reverse(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmByteArray *ba = expect_bytearray_self(vm, args, argc, "reverse");
    if (!ba) return CVM_UNBOUND;
    for (uint32_t i = 0; i < ba->len / 2; i++) {
        uint8_t t = ba->data[i];
        ba->data[i] = ba->data[ba->len - 1 - i];
        ba->data[ba->len - 1 - i] = t;
    }
    return CVM_NONE;
}

static CvmValue bytearray_m_iadd(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmByteArray *ba = expect_bytearray_self(vm, args, argc, "__iadd__");
    if (!ba) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__iadd__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    const uint8_t *p = NULL;
    uint32_t n = 0;
    if (cvm_bytes_view(args[1], &p, &n)) {
        /* copy before extending in case source aliases self */
        uint8_t *tmp = NULL;
        if (n > 0) {
            tmp = (uint8_t *)malloc(n);
            if (!tmp) abort();
            memcpy(tmp, p, n);
        }
        bytearray_extend_bytes(vm, ba, tmp, n);
        free(tmp);
        cvm_incref(args[0]);
        return args[0];
    }
    CvmValue r = bytearray_m_extend(vm, args, argc, kw);
    if (r == CVM_UNBOUND) return CVM_UNBOUND;
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue bytearray_m_imul(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmByteArray *ba = expect_bytearray_self(vm, args, argc, "__imul__");
    if (!ba) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__imul__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    int64_t rep = 0;
    if (!cvm_val_as_i64(args[1], &rep)) {
        cvm_set_exception(vm, "TypeError", "__imul__() argument must be an integer");
        return CVM_UNBOUND;
    }
    if (rep <= 0) {
        ba->len = 0;
        cvm_incref(args[0]);
        return args[0];
    }
    uint32_t orig = ba->len;
    if (orig > 0) {
        bytearray_reserve(vm, ba, (uint32_t)((int64_t)orig * rep));
        for (int64_t r = 1; r < rep; r++) {
            memcpy(ba->data + (uint32_t)r * orig, ba->data, orig);
        }
        ba->len = orig * (uint32_t)rep;
    }
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue bytes_m_fromhex(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "fromhex() takes exactly one argument");
        return CVM_UNBOUND;
    }
    char tmp[8];
    const char *s = NULL;
    uint32_t n = 0;
    if (!cvm_str_view(args[0], tmp, &s, &n)) {
        cvm_set_exception(vm, "TypeError", "fromhex() argument must be str");
        return CVM_UNBOUND;
    }
    uint8_t *buf = (uint8_t *)malloc(n / 2 + 1);
    if (!buf) abort();
    uint32_t out = 0;
    int hi = -1;
    for (uint32_t i = 0; i < n; i++) {
        unsigned char c = (unsigned char)s[i];
        if (c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f') continue;
        int v;
        if (c >= '0' && c <= '9') v = c - '0';
        else if (c >= 'a' && c <= 'f') v = c - 'a' + 10;
        else if (c >= 'A' && c <= 'F') v = c - 'A' + 10;
        else {
            char msg[128];
            snprintf(msg, sizeof(msg),
                     "non-hexadecimal number found in fromhex() arg at position %u", i);
            free(buf);
            cvm_set_exception(vm, "ValueError", msg);
            return CVM_UNBOUND;
        }
        if (hi < 0) {
            hi = v;
        } else {
            buf[out++] = (uint8_t)((hi << 4) | v);
            hi = -1;
        }
    }
    if (hi >= 0) {
        char msg[128];
        snprintf(msg, sizeof(msg),
                 "non-hexadecimal number found in fromhex() arg at position %u", n);
        free(buf);
        cvm_set_exception(vm, "ValueError", msg);
        return CVM_UNBOUND;
    }
    CvmValue res = cvm_from_obj(cvm_bytes_new(vm, buf, out));
    free(buf);
    return res;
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
        reg_bytes_meth(vm, btypes[i], "capitalize", bytes_m_capitalize);
        reg_bytes_meth(vm, btypes[i], "swapcase", bytes_m_swapcase);
        reg_bytes_meth(vm, btypes[i], "title", bytes_m_title);
        reg_bytes_meth(vm, btypes[i], "expandtabs", bytes_m_expandtabs);
        reg_bytes_meth(vm, btypes[i], "islower", bytes_m_islower);
        reg_bytes_meth(vm, btypes[i], "isupper", bytes_m_isupper);
        reg_bytes_meth(vm, btypes[i], "istitle", bytes_m_istitle);
        reg_bytes_meth(vm, btypes[i], "isdigit", bytes_m_isdigit);
        reg_bytes_meth(vm, btypes[i], "isalpha", bytes_m_isalpha);
        reg_bytes_meth(vm, btypes[i], "isalnum", bytes_m_isalnum);
        reg_bytes_meth(vm, btypes[i], "isspace", bytes_m_isspace);
        reg_bytes_meth(vm, btypes[i], "isascii", bytes_m_isascii);
        reg_bytes_meth(vm, btypes[i], "replace", bytes_m_replace);
        reg_bytes_meth(vm, btypes[i], "__eq__", bytes_m_eq);
        reg_bytes_meth(vm, btypes[i], "__ne__", bytes_m_ne);
        reg_bytes_meth(vm, btypes[i], "__lt__", bytes_m_lt);
        reg_bytes_meth(vm, btypes[i], "__le__", bytes_m_le);
        reg_bytes_meth(vm, btypes[i], "__gt__", bytes_m_gt);
        reg_bytes_meth(vm, btypes[i], "__ge__", bytes_m_ge);
        reg_bytes_meth(vm, btypes[i], "hex", bytes_m_hex);
        reg_bytes_meth(vm, btypes[i], "strip", bytes_m_strip);
        reg_bytes_meth(vm, btypes[i], "lstrip", bytes_m_lstrip);
        reg_bytes_meth(vm, btypes[i], "rstrip", bytes_m_rstrip);
        reg_bytes_meth(vm, btypes[i], "ljust", bytes_m_ljust);
        reg_bytes_meth(vm, btypes[i], "rjust", bytes_m_rjust);
        reg_bytes_meth(vm, btypes[i], "center", bytes_m_center);
        reg_bytes_meth(vm, btypes[i], "zfill", bytes_m_zfill);
        reg_bytes_meth(vm, btypes[i], "removeprefix", bytes_m_removeprefix);
        reg_bytes_meth(vm, btypes[i], "removesuffix", bytes_m_removesuffix);
        reg_bytes_meth(vm, btypes[i], "split", bytes_m_split);
        reg_bytes_meth(vm, btypes[i], "rsplit", bytes_m_rsplit);
        reg_bytes_meth(vm, btypes[i], "partition", bytes_m_partition);
        reg_bytes_meth(vm, btypes[i], "rpartition", bytes_m_rpartition);
        reg_bytes_meth(vm, btypes[i], "splitlines", bytes_m_splitlines);
    }
    for (int i = 0; i < 2; i++) {
        CvmValue kf = cvm_string_new(vm, "fromhex", 7);
        CvmBuiltinFn *bff = cvm_builtin_fn_new(vm, bytes_m_fromhex, kf);
        CvmStaticMethod *smf = cvm_staticmethod_new(vm, cvm_from_obj(bff));
        cvm_dict_set(vm, btypes[i]->dict, kf, cvm_from_obj(smf));
        cvm_decref(vm, cvm_from_obj(smf));
        cvm_decref(vm, cvm_from_obj(bff));
        cvm_decref(vm, kf);
        CvmValue k = cvm_string_new(vm, "maketrans", 9);
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, bytes_m_maketrans, k);
        CvmStaticMethod *sm = cvm_staticmethod_new(vm, cvm_from_obj(bf));
        cvm_dict_set(vm, btypes[i]->dict, k, cvm_from_obj(sm));
        cvm_decref(vm, cvm_from_obj(sm));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, k);
    }
    reg_bytes_meth(vm, vm->type_bytearray, "__setitem__", bytearray_m_setitem);
    reg_bytes_meth(vm, vm->type_bytearray, "append", bytearray_m_append);
    reg_bytes_meth(vm, vm->type_bytearray, "extend", bytearray_m_extend);
    reg_bytes_meth(vm, vm->type_bytearray, "insert", bytearray_m_insert);
    reg_bytes_meth(vm, vm->type_bytearray, "pop", bytearray_m_pop);
    reg_bytes_meth(vm, vm->type_bytearray, "remove", bytearray_m_remove);
    reg_bytes_meth(vm, vm->type_bytearray, "clear", bytearray_m_clear);
    reg_bytes_meth(vm, vm->type_bytearray, "reverse", bytearray_m_reverse);
    reg_bytes_meth(vm, vm->type_bytearray, "__iadd__", bytearray_m_iadd);
    reg_bytes_meth(vm, vm->type_bytearray, "__imul__", bytearray_m_imul);

    reg_bytes_meth(vm, vm->type_memoryview, "cast", mv_m_cast);
    reg_bytes_meth(vm, vm->type_memoryview, "tobytes", mv_m_tobytes);
    reg_bytes_meth(vm, vm->type_memoryview, "tolist", mv_m_tolist);
    reg_bytes_meth(vm, vm->type_memoryview, "release", mv_m_release);
    reg_bytes_meth(vm, vm->type_memoryview, "__enter__", mv_m_enter);
    reg_bytes_meth(vm, vm->type_memoryview, "__exit__", mv_m_exit);
}
