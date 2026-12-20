//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>
#include <string.h>

/* --- Native io.StringIO / io.BytesIO ---
 * Python-visible objects are CvmInstance values holding the backing
 * store in base_val (the defaultdict pattern), so subclassing works
 * with the native storage. Newline handling mirrors _io semantics for
 * the modes exercised by the test suites (see struct comments). */


static bool io_kw_is(CvmValue k, const char *name, uint32_t n) {
    char tmp[8];
    const char *p = NULL;
    uint32_t l = 0;
    return cvm_str_view(k, tmp, &p, &l) && l == n && memcmp(p, name, n) == 0;
}

static void io_int_error(CvmVM *vm, CvmValue v) {
    CvmType *kt = cvm_val_type(vm, v);
    char ktmp[8];
    const char *kp = "object";
    uint32_t kl = 6;
    if (kt != NULL) cvm_str_view(kt->name, ktmp, &kp, &kl);
    char buf[128];
    snprintf(buf, sizeof(buf), "'%.*s' object cannot be interpreted as an integer",
             (int)(kl < 60 ? kl : 60), kp);
    cvm_set_exception(vm, "TypeError", buf);
}

static CvmStringIO *unwrap_stringio_val(CvmValue v) {
    if (!cvm_is_obj(v)) return NULL;
    CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_STRINGIO) return (CvmStringIO *)h;
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)h)->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_STRINGIO) return (CvmStringIO *)cvm_as_obj(bv);
    }
    return NULL;
}

static CvmBytesIO *unwrap_bytesio_val(CvmValue v) {
    if (!cvm_is_obj(v)) return NULL;
    CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_BYTESIO) return (CvmBytesIO *)h;
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)h)->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_BYTESIO) return (CvmBytesIO *)cvm_as_obj(bv);
    }
    return NULL;
}

static CvmStringIO *expect_stringio_self(CvmVM *vm, const CvmValue *args, uint32_t argc) {
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'StringIO' object");
        return NULL;
    }
    CvmStringIO *sio = unwrap_stringio_val(args[0]);
    if (sio == NULL) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'StringIO' object");
        return NULL;
    }
    return sio;
}

static CvmBytesIO *expect_bytesio_self(CvmVM *vm, const CvmValue *args, uint32_t argc) {
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'BytesIO' object");
        return NULL;
    }
    CvmBytesIO *bio = unwrap_bytesio_val(args[0]);
    if (bio == NULL) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'BytesIO' object");
        return NULL;
    }
    return bio;
}

/* --- allocation --- */

CvmStringIO *cvm_stringio_new(CvmVM *vm) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmStringIO);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmStringIO *sio = (CvmStringIO *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&sio->hdr, CVM_OBJ_STRINGIO, 0, cls, 0);
    sio->buf = NULL;
    sio->len = 0;
    sio->cap = 0;
    sio->pos = 0;
    sio->newline_mode = 0;
    sio->closed = 0;
    sio->pad[0] = sio->pad[1] = 0;
    cvm_gc_track(vm, &sio->hdr);
    return sio;
}

void cvm_stringio_dealloc(CvmVM *vm, CvmStringIO *sio) {
    (void)vm;
    free(sio->buf);
    sio->buf = NULL;
    sio->len = 0;
    sio->cap = 0;
}

CvmBytesIO *cvm_bytesio_new(CvmVM *vm) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmBytesIO);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmBytesIO *bio = (CvmBytesIO *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&bio->hdr, CVM_OBJ_BYTESIO, 0, cls, 0);
    bio->buf = NULL;
    bio->len = 0;
    bio->cap = 0;
    bio->pos = 0;
    bio->exports = 0;
    bio->closed = 0;
    cvm_gc_track(vm, &bio->hdr);
    return bio;
}

void cvm_bytesio_dealloc(CvmVM *vm, CvmBytesIO *bio) {
    (void)vm;
    free(bio->buf);
    bio->buf = NULL;
    bio->len = 0;
    bio->cap = 0;
}

static CvmValue stringio_wrap(CvmVM *vm, CvmType *cls, CvmStringIO *sio) {
    CvmInstance *inst = cvm_instance_new(vm, cls);
    inst->base_val = cvm_from_obj(sio);
    return cvm_from_obj(inst);
}

static CvmValue bytesio_wrap(CvmVM *vm, CvmType *cls, CvmBytesIO *bio) {
    CvmInstance *inst = cvm_instance_new(vm, cls);
    inst->base_val = cvm_from_obj(bio);
    return cvm_from_obj(inst);
}

/* --- buffer helpers --- */

static void sio_reserve(CvmStringIO *sio, uint32_t need) {
    if (need <= sio->cap) return;
    uint32_t nc = (sio->cap == 0) ? 64U : sio->cap * 2U;
    while (nc < need) nc *= 2U;
    uint8_t *nb = (uint8_t *)realloc(sio->buf, nc);
    if (nb == NULL) abort();
    sio->buf = nb;
    sio->cap = nc;
}

static void bio_reserve(CvmBytesIO *bio, uint32_t need) {
    if (need <= bio->cap) return;
    uint32_t nc = (bio->cap == 0) ? 64U : bio->cap * 2U;
    while (nc < need) nc *= 2U;
    uint8_t *nb = (uint8_t *)realloc(bio->buf, nc);
    if (nb == NULL) abort();
    bio->buf = nb;
    bio->cap = nc;
}

static uint32_t sio_rune_count(const uint8_t *buf, uint32_t n) {
    uint32_t cnt = 0;
    for (uint32_t i = 0; i < n; i++) {
        if ((buf[i] & 0xC0U) != 0x80U) cnt++;
    }
    return cnt;
}

static uint32_t sio_char_to_byte(const uint8_t *buf, uint32_t len, uint32_t charpos) {
    uint32_t seen = 0;
    uint32_t i = 0;
    while (i < len && seen < charpos) {
        uint8_t lead = buf[i];
        uint32_t clen = 1;
        if ((lead & 0x80U) == 0) clen = 1;
        else if ((lead & 0xE0U) == 0xC0U) clen = 2;
        else if ((lead & 0xF0U) == 0xE0U) clen = 3;
        else if ((lead & 0xF8U) == 0xF0U) clen = 4;
        if (i + clen > len) clen = len - i;
        i += clen;
        seen++;
    }
    return i;
}

static bool sio_translate_to_universal(const uint8_t *src, uint32_t n, uint32_t *out_n, uint8_t **out) {
    /* \r\n and lone \r become \n (newline=None initial value). */
    uint8_t *buf = (uint8_t *)malloc(n + 1U);
    if (buf == NULL) return false;
    uint32_t o = 0;
    for (uint32_t i = 0; i < n; i++) {
        if (src[i] == '\r') {
            if (i + 1 < n && src[i + 1] == '\n') i++;
            buf[o++] = '\n';
        } else {
            buf[o++] = src[i];
        }
    }
    *out = buf;
    *out_n = o;
    return true;
}

static bool sio_check_open(CvmVM *vm, CvmStringIO *sio) {
    if (sio->closed) {
        cvm_set_exception(vm, "ValueError", "I/O operation on closed file");
        return false;
    }
    return true;
}

static bool bio_check_open(CvmVM *vm, CvmBytesIO *bio) {
    if (bio->closed) {
        cvm_set_exception(vm, "ValueError", "I/O operation on closed file.");
        return false;
    }
    return true;
}

static bool bio_check_resize(CvmVM *vm, CvmBytesIO *bio, uint32_t new_len) {
    if (bio->exports > 0 && new_len != bio->len) {
        cvm_set_exception(vm, "BufferError", "Existing exports of data: object cannot be re-sized");
        return false;
    }
    return true;
}

/* --- StringIO core ops --- */

/* Stores n bytes at pos (after write translation by caller). Returns
 * false only on allocation failure (abort). */
static void sio_write_raw(CvmStringIO *sio, const uint8_t *data, uint32_t n) {
    uint32_t pos = (uint32_t)sio->pos;
    uint32_t end = pos + n;
    if (end > sio->cap) sio_reserve(sio, end);
    if (pos > sio->len) {
        /* gap is zero-filled by extending with the data offset */
        memset(sio->buf + sio->len, 0, pos - sio->len);
    }
    if (n > 0) memmove(sio->buf + pos, data, n);
    if (end > sio->len) sio->len = end;
    sio->pos = (int64_t)end;
}

static int64_t sio_char_pos(CvmStringIO *sio) {
    if (sio->pos <= (int64_t)sio->len) {
        return (int64_t)sio_rune_count(sio->buf, (uint32_t)sio->pos);
    }
    /* Position beyond EOF counts the virtual NUL gap as characters. */
    return (int64_t)sio_rune_count(sio->buf, sio->len) + (sio->pos - (int64_t)sio->len);
}

/* Finds the byte end (exclusive) of the next line starting at bytepos.
 * Returns sio->len when no terminator remains. *line_end_incl is the
 * terminator end (== returned len for \r\n handling simplicity: the
 * returned segment is buf[bytepos..ret)). */
static uint32_t sio_line_end(CvmStringIO *sio, uint32_t bytepos) {
    if (sio->newline_mode == 0) {
        /* "\n": split only on \n */
        for (uint32_t i = bytepos; i < sio->len; i++) {
            if (sio->buf[i] == '\n') return i + 1;
        }
        return sio->len;
    }
    /* universal: \r, \n, \r\n */
    for (uint32_t i = bytepos; i < sio->len; i++) {
        if (sio->buf[i] == '\n') return i + 1;
        if (sio->buf[i] == '\r') {
            uint32_t e = i + 1;
            if (e < sio->len && sio->buf[e] == '\n') e++;
            return e;
        }
    }
    return sio->len;
}

static CvmValue sio_read_segment(CvmVM *vm, CvmStringIO *sio, uint32_t start, uint32_t end) {
    if (sio->newline_mode == 2 && end > start) {
        /* Translate \r\n / lone \r to \n within the segment. */
        uint32_t on = 0;
        uint8_t *out = NULL;
        if (sio_translate_to_universal(sio->buf + start, end - start, &on, &out)) {
            CvmValue r = cvm_string_new(vm, (const char *)out, on);
            free(out);
            return r;
        }
    }
    return cvm_string_new(vm, (const char *)(sio->buf + start), end - start);
}

static bool sio_parse_newline(CvmVM *vm, CvmValue v, uint8_t *mode_out) {
    if (v == CVM_NONE) {
        *mode_out = 2;
        return true;
    }
    char tmp[8];
    const char *p = NULL;
    uint32_t l = 0;
    if (!cvm_str_view(v, tmp, &p, &l)) {
        CvmType *nt = cvm_val_type(vm, v);
        char ntmp[8];
        const char *np = "object";
        uint32_t nl2 = 6;
        if (nt != NULL) cvm_str_view(nt->name, ntmp, &np, &nl2);
        char nbuf[128];
        snprintf(nbuf, sizeof(nbuf), "newline must be str or None, not %.*s", (int)(nl2 < 60 ? nl2 : 60), np);
        cvm_set_exception(vm, "TypeError", nbuf);
        return false;
    }
    if (l == 1 && p[0] == '\n') {
        *mode_out = 0;
        return true;
    }
    if (l == 0) {
        *mode_out = 1;
        return true;
    }
    if (l == 1 && p[0] == '\r') {
        *mode_out = 3;
        return true;
    }
    if (l == 2 && p[0] == '\r' && p[1] == '\n') {
        *mode_out = 4;
        return true;
    }
    char buf[160];
    snprintf(buf, sizeof(buf), "illegal newline value: '%.*s'", (int)(l < 100 ? l : 100), p);
    cvm_set_exception(vm, "ValueError", buf);
    return false;
}

/* Copies a string value's bytes into a fresh malloc buffer. Required
 * because cvm_str_view may point into a caller tmp[8] for SSTR values,
 * whose stack slot later calls may reuse. Caller frees. */
static uint8_t *sio_copy_str_bytes(CvmValue v, uint32_t *len_out) {
    char tmp[8];
    const char *p = NULL;
    uint32_t l = 0;
    if (!cvm_str_view(v, tmp, &p, &l)) return NULL;
    uint8_t *copy = (uint8_t *)malloc(l + 1U);
    if (copy == NULL) abort();
    if (l > 0) memcpy(copy, p, l);
    copy[l] = 0;
    *len_out = l;
    return copy;
}

static CvmValue sio_m_init_common(CvmVM *vm, CvmStringIO *sio, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    uint8_t *init_data = NULL;
    uint32_t init_len = 0;
    uint8_t mode = 0;
    bool has_mode = false;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "StringIO() takes at most 2 arguments");
        return CVM_UNBOUND;
    }
    if (argc >= 1 && args[0] != CVM_NONE) {
        init_data = sio_copy_str_bytes(args[0], &init_len);
        if (init_data == NULL) {
            cvm_set_exception(vm, "TypeError", "initial_value must be str or None");
            return CVM_UNBOUND;
        }
    }
    if (argc >= 2) {
        if (!sio_parse_newline(vm, args[1], &mode)) {
            free(init_data);
            return CVM_UNBOUND;
        }
        has_mode = true;
    }
    if (kw != NULL && kw->count > 0) {
        uint32_t n = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            if (io_kw_is(k, "initial_value", 13)) {
                if (v == CVM_NONE) {
                    free(init_data);
                    init_data = NULL;
                    init_len = 0;
                    continue;
                }
                uint8_t *copy = sio_copy_str_bytes(v, &init_len);
                if (copy == NULL) {
                    free(init_data);
                    cvm_set_exception(vm, "TypeError", "initial_value must be str or None");
                    return CVM_UNBOUND;
                }
                free(init_data);
                init_data = copy;
            } else if (io_kw_is(k, "newline", 7)) {
                if (!sio_parse_newline(vm, v, &mode)) {
                    free(init_data);
                    return CVM_UNBOUND;
                }
                has_mode = true;
            } else {
                free(init_data);
                cvm_set_exception(vm, "TypeError", "StringIO() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    (void)has_mode;
    sio->newline_mode = mode;
    sio->closed = 0;
    sio->len = 0;
    sio->pos = 0;
    if (init_len > 0) {
        if (mode == 2) {
            uint32_t on = 0;
            uint8_t *out = NULL;
            if (!sio_translate_to_universal(init_data, init_len, &on, &out)) abort();
            sio_write_raw(sio, out, on);
            free(out);
        } else {
            sio_write_raw(sio, init_data, init_len);
        }
        sio->pos = 0;
    }
    free(init_data);
    return CVM_NONE;
}

CvmValue ctor_stringio(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmType *t = vm->type_stringio;
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_TYPE) t = (CvmType *)cvm_as_obj(cls);
    CvmStringIO *sio = cvm_stringio_new(vm);
    CvmValue obj = stringio_wrap(vm, t, sio);
    CvmValue r = sio_m_init_common(vm, sio, args, argc, kw);
    if (r == CVM_UNBOUND) {
        cvm_decref(vm, obj);
        return CVM_UNBOUND;
    }
    return obj;
}

CvmValue builtin_stringio_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)argc;
    (void)kw;
    CvmType *t = vm->type_stringio;
    if (argc >= 1 && cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_TYPE) {
        t = (CvmType *)cvm_as_obj(args[0]);
    }
    return stringio_wrap(vm, t, cvm_stringio_new(vm));
}

static CvmValue sio_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    return sio_m_init_common(vm, sio, argc > 0 ? args + 1 : args, argc > 0 ? argc - 1 : 0, kw);
}

static CvmValue sio_write_value(CvmVM *vm, CvmStringIO *sio, CvmValue s) {
    uint32_t l = 0;
    uint8_t *p = sio_copy_str_bytes(s, &l);
    if (p == NULL) {
        CvmType *kt = cvm_val_type(vm, s);
        char ktmp[8];
        const char *kp = "object";
        uint32_t kl = 6;
        if (kt != NULL) cvm_str_view(kt->name, ktmp, &kp, &kl);
        char buf[128];
        snprintf(buf, sizeof(buf), "string argument expected, got '%.*s'",
                 (int)(kl < 60 ? kl : 60), kp);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    if (!sio_check_open(vm, sio)) {
        free(p);
        return CVM_UNBOUND;
    }
    uint32_t written_chars = sio_rune_count(p, l);
    if (sio->newline_mode == 2) {
        uint32_t on = 0;
        uint8_t *out = NULL;
        if (!sio_translate_to_universal(p, l, &on, &out)) abort();
        sio_write_raw(sio, out, on);
        free(out);
    } else if (sio->newline_mode == 3 || sio->newline_mode == 4) {
        const char *repl = (sio->newline_mode == 3) ? "\r" : "\r\n";
        uint32_t repl_len = (sio->newline_mode == 3) ? 1U : 2U;
        uint32_t nls = 0;
        for (uint32_t i = 0; i < l; i++) if (p[i] == '\n') nls++;
        uint32_t on = l + nls * (repl_len - 1U);
        uint8_t *out = (uint8_t *)malloc(on + 1U);
        if (out == NULL) abort();
        uint32_t o = 0;
        for (uint32_t i = 0; i < l; i++) {
            if (p[i] == '\n') {
                memcpy(out + o, repl, repl_len);
                o += repl_len;
            } else {
                out[o++] = p[i];
            }
        }
        sio_write_raw(sio, out, on);
        free(out);
    } else {
        sio_write_raw(sio, p, l);
    }
    free(p);
    return cvm_from_smi((int64_t)written_chars);
}

static CvmValue sio_m_write(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "write() takes exactly one argument");
        return CVM_UNBOUND;
    }
    return sio_write_value(vm, sio, args[1]);
}

static CvmValue sio_m_writelines(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "writelines() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    CvmValue it = cvm_get_iter(vm, args[1]);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    for (;;) {
        bool ex = false;
        CvmValue line = cvm_iter_next(vm, it, &ex);
        if (ex) break;
        if (line == CVM_UNBOUND) {
            cvm_decref(vm, it);
            return CVM_UNBOUND;
        }
        CvmValue r = sio_write_value(vm, sio, line);
        cvm_decref(vm, line);
        if (r == CVM_UNBOUND) {
            cvm_decref(vm, it);
            return CVM_UNBOUND;
        }
        cvm_decref(vm, r);
    }
    cvm_decref(vm, it);
    return CVM_NONE;
}

static CvmValue sio_read_common(CvmVM *vm, CvmStringIO *sio, int64_t nchars) {
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    if (sio->pos >= (int64_t)sio->len) {
        return cvm_string_new(vm, "", 0);
    }
    uint32_t start = (uint32_t)sio->pos;
    uint32_t end;
    if (nchars < 0) {
        end = sio->len;
    } else {
        uint32_t cur_chars = sio_rune_count(sio->buf, start);
        uint32_t want = cur_chars + (uint32_t)nchars;
        end = sio_char_to_byte(sio->buf, sio->len, want);
    }
    CvmValue r = sio_read_segment(vm, sio, start, end);
    sio->pos = (int64_t)end;
    return r;
}

static CvmValue sio_m_read(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "read() takes at most one argument");
        return CVM_UNBOUND;
    }
    int64_t n = -1;
    if (argc == 2 && args[1] != CVM_NONE && !cvm_val_as_i64(args[1], &n)) {
        cvm_set_exception(vm, "TypeError", "read() argument must be integer or None");
        return CVM_UNBOUND;
    }
    return sio_read_common(vm, sio, n);
}

static CvmValue sio_readline_common(CvmVM *vm, CvmStringIO *sio, int64_t nchars) {
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    uint32_t start = (uint32_t)sio->pos;
    if (start >= sio->len) {
        return cvm_string_new(vm, "", 0);
    }
    uint32_t end = sio_line_end(sio, start);
    if (nchars >= 0) {
        uint32_t cur = sio_rune_count(sio->buf, start);
        uint32_t cap_end = sio_char_to_byte(sio->buf, sio->len, cur + (uint32_t)nchars);
        if (cap_end < end) end = cap_end;
    }
    CvmValue r = sio_read_segment(vm, sio, start, end);
    sio->pos = (int64_t)end;
    return r;
}

static CvmValue sio_m_readline(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "readline() takes at most one argument");
        return CVM_UNBOUND;
    }
    int64_t n = -1;
    if (argc == 2 && args[1] != CVM_NONE && !cvm_val_as_i64(args[1], &n)) {
        cvm_set_exception(vm, "TypeError", "readline() argument must be integer or None");
        return CVM_UNBOUND;
    }
    return sio_readline_common(vm, sio, n);
}

static CvmValue sio_m_readlines(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "readlines() takes at most one argument");
        return CVM_UNBOUND;
    }
    int64_t hint = -1;
    if (argc == 2 && args[1] != CVM_NONE && !cvm_val_as_i64(args[1], &hint)) {
        cvm_set_exception(vm, "TypeError", "readlines() argument must be integer or None");
        return CVM_UNBOUND;
    }
    CvmList *lst = cvm_list_new(vm, 8);
    int64_t total = 0;
    for (;;) {
        CvmValue line = sio_readline_common(vm, sio, -1);
        if (line == CVM_UNBOUND) {
            cvm_decref(vm, cvm_from_obj(lst));
            return CVM_UNBOUND;
        }
        char tmp[8];
        const char *p = NULL;
        uint32_t l = 0;
        cvm_str_view(line, tmp, &p, &l);
        if (l == 0) {
            cvm_decref(vm, line);
            break;
        }
        total += (int64_t)l;
        cvm_list_append(vm, lst, line);
        cvm_decref(vm, line);
        if (hint >= 0 && total >= hint) break;
    }
    return cvm_from_obj(lst);
}

static CvmValue sio_m_getvalue(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    return cvm_string_new(vm, (const char *)sio->buf, sio->len);
}

static CvmValue sio_m_tell(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    return cvm_from_smi(sio_char_pos(sio));
}

static CvmValue sio_m_seek(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "seek() takes at least one argument");
        return CVM_UNBOUND;
    }
    int64_t off = 0;
    if (!cvm_val_as_i64(args[1], &off)) {
        io_int_error(vm, args[1]);
        return CVM_UNBOUND;
    }
    int64_t whence = 0;
    if (argc == 3 && !cvm_val_as_i64(args[2], &whence)) {
        io_int_error(vm, args[2]);
        return CVM_UNBOUND;
    }
    int64_t base;
    if (whence == 0) base = 0;
    else if (whence == 1) {
        if (off != 0) {
            cvm_set_exception(vm, "OSError", "Can't do nonzero cur-relative seeks");
            return CVM_UNBOUND;
        }
        base = sio_char_pos(sio);
    } else if (whence == 2) {
        if (off != 0) {
            cvm_set_exception(vm, "OSError", "Can't do nonzero cur-relative seeks");
            return CVM_UNBOUND;
        }
        base = (int64_t)sio_rune_count(sio->buf, sio->len);
    } else {
        char buf[96];
        snprintf(buf, sizeof(buf), "Invalid whence (%lld, should be 0, 1 or 2)", (long long)whence);
        cvm_set_exception(vm, "ValueError", buf);
        return CVM_UNBOUND;
    }
    int64_t target = base + off;
    if (target < 0) {
        char buf[96];
        snprintf(buf, sizeof(buf), "Negative seek position %lld", (long long)target);
        cvm_set_exception(vm, "ValueError", buf);
        return CVM_UNBOUND;
    }
    {
        uint32_t total_chars = sio_rune_count(sio->buf, sio->len);
        if (target <= (int64_t)total_chars) {
            sio->pos = (int64_t)sio_char_to_byte(sio->buf, sio->len, (uint32_t)target);
        } else {
            /* Beyond EOF: byte pos overshoots len by the char gap; a
             * later write zero-fills the gap (NUL padding, as CPython). */
            sio->pos = (int64_t)sio->len + (target - (int64_t)total_chars);
        }
    }
    return cvm_from_smi(target);
}

static CvmValue sio_m_truncate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "truncate() takes at most one argument");
        return CVM_UNBOUND;
    }
    int64_t size = sio_char_pos(sio);
    if (argc == 2 && args[1] != CVM_NONE) {
        if (!cvm_val_as_i64(args[1], &size)) {
            cvm_set_exception(vm, "TypeError", "an integer is required");
            return CVM_UNBOUND;
        }
        if (size < 0) {
            char buf[96];
            snprintf(buf, sizeof(buf), "negative pos value %lld", (long long)size);
            cvm_set_exception(vm, "ValueError", buf);
            return CVM_UNBOUND;
        }
    }
    uint32_t new_len = sio_char_to_byte(sio->buf, sio->len, (uint32_t)size);
    if ((uint32_t)size > sio_rune_count(sio->buf, sio->len)) {
        new_len = sio->len;
    }
    sio->len = new_len;
    return cvm_from_smi(size);
}

static CvmValue sio_m_seekable(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    return CVM_TRUE;
}

static CvmValue sio_m_readable(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    return CVM_TRUE;
}

static CvmValue sio_m_writable(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    return CVM_TRUE;
}

static CvmValue sio_m_flush(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    (void)sio;
    return CVM_NONE;
}

static CvmValue sio_m_close(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    sio->closed = 1;
    return CVM_NONE;
}

static CvmValue sio_m_closed(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    return sio->closed ? CVM_TRUE : CVM_FALSE;
}

static CvmValue sio_m_isatty(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm;
    (void)args;
    (void)kw;
    (void)argc;
    return CVM_FALSE;
}

static CvmValue io_m_enter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm;
    (void)kw;
    (void)argc;
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue sio_m_exit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    sio->closed = 1;
    return CVM_NONE;
}

static CvmValue sio_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue sio_m_next(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    CvmValue line = sio_readline_common(vm, sio, -1);
    if (line == CVM_UNBOUND) return CVM_UNBOUND;
    char tmp[8];
    const char *p = NULL;
    uint32_t l = 0;
    cvm_str_view(line, tmp, &p, &l);
    if (l == 0) {
        cvm_decref(vm, line);
        cvm_set_exception(vm, "StopIteration", "");
        return CVM_UNBOUND;
    }
    return line;
}

/* --- BytesIO core ops --- */

static CvmValue bio_m_init_common(CvmVM *vm, CvmBytesIO *bio, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    const uint8_t *data = NULL;
    uint32_t len = 0;
    bool has_data = false;
    if (argc > 1) {
        cvm_set_exception(vm, "TypeError", "BytesIO() takes at most one argument");
        return CVM_UNBOUND;
    }
    if (argc >= 1) {
        if (!cvm_bytes_view(args[0], &data, &len)) {
            CvmType *kt = cvm_val_type(vm, args[0]);
            char ktmp[8];
            const char *kp = "object";
            uint32_t kl = 6;
            if (kt != NULL) cvm_str_view(kt->name, ktmp, &kp, &kl);
            char buf[128];
            snprintf(buf, sizeof(buf), "a bytes-like object is required, not '%.*s'",
                     (int)(kl < 60 ? kl : 60), kp);
            cvm_set_exception(vm, "TypeError", buf);
            return CVM_UNBOUND;
        }
        has_data = true;
    }
    if (kw != NULL && kw->count > 0) {
        uint32_t n = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            if (io_kw_is(k, "initial_bytes", 13)) {
                if (!cvm_bytes_view(v, &data, &len)) {
                    CvmType *kt = cvm_val_type(vm, v);
                    char ktmp[8];
                    const char *kp = "object";
                    uint32_t kl = 6;
                    if (kt != NULL) cvm_str_view(kt->name, ktmp, &kp, &kl);
                    char buf[128];
                    snprintf(buf, sizeof(buf), "a bytes-like object is required, not '%.*s'",
                             (int)(kl < 60 ? kl : 60), kp);
                    cvm_set_exception(vm, "TypeError", buf);
                    return CVM_UNBOUND;
                }
                has_data = true;
            } else {
                cvm_set_exception(vm, "TypeError", "BytesIO() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    bio->closed = 0;
    bio->exports = 0;
    bio->len = 0;
    bio->pos = 0;
    if (has_data && len > 0) {
        bio_reserve(bio, len);
        memcpy(bio->buf, data, len);
        bio->len = len;
    }
    return CVM_NONE;
}

CvmValue ctor_bytesio(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmType *t = vm->type_bytesio;
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_TYPE) t = (CvmType *)cvm_as_obj(cls);
    CvmBytesIO *bio = cvm_bytesio_new(vm);
    CvmValue obj = bytesio_wrap(vm, t, bio);
    CvmValue r = bio_m_init_common(vm, bio, args, argc, kw);
    if (r == CVM_UNBOUND) {
        cvm_decref(vm, obj);
        return CVM_UNBOUND;
    }
    return obj;
}

CvmValue builtin_bytesio_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)argc;
    (void)kw;
    CvmType *t = vm->type_bytesio;
    if (argc >= 1 && cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_TYPE) {
        t = (CvmType *)cvm_as_obj(args[0]);
    }
    return bytesio_wrap(vm, t, cvm_bytesio_new(vm));
}

static CvmValue bio_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    return bio_m_init_common(vm, bio, argc > 0 ? args + 1 : args, argc > 0 ? argc - 1 : 0, kw);
}

static CvmValue bio_write_value(CvmVM *vm, CvmBytesIO *bio, CvmValue s) {
    const uint8_t *data = NULL;
    uint32_t n = 0;
    if (!cvm_bytes_view(s, &data, &n)) {
        CvmType *kt = cvm_val_type(vm, s);
        char ktmp[8];
        const char *kp = "object";
        uint32_t kl = 6;
        if (kt != NULL) cvm_str_view(kt->name, ktmp, &kp, &kl);
        char buf[128];
        snprintf(buf, sizeof(buf), "a bytes-like object is required, not '%.*s'",
                 (int)(kl < 60 ? kl : 60), kp);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    if (bio->exports > 0 && n > 0) {
        cvm_set_exception(vm, "BufferError", "Existing exports of data: object cannot be re-sized");
        return CVM_UNBOUND;
    }
    uint32_t pos = (uint32_t)bio->pos;
    uint32_t end = pos + n;
    uint32_t new_len = end > bio->len ? end : bio->len;
    if (!bio_check_resize(vm, bio, new_len)) return CVM_UNBOUND;
    if (end > bio->cap) bio_reserve(bio, end);
    if (pos > bio->len) {
        memset(bio->buf + bio->len, 0, pos - bio->len);
    }
    if (n > 0) memmove(bio->buf + pos, data, n);
    if (end > bio->len) bio->len = end;
    bio->pos = (int64_t)end;
    return cvm_from_smi((int64_t)n);
}

static CvmValue bio_m_write(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "write() takes exactly one argument");
        return CVM_UNBOUND;
    }
    return bio_write_value(vm, bio, args[1]);
}

static CvmValue bio_m_writelines(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "writelines() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    CvmValue it = cvm_get_iter(vm, args[1]);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    for (;;) {
        bool ex = false;
        CvmValue line = cvm_iter_next(vm, it, &ex);
        if (ex) break;
        if (line == CVM_UNBOUND) {
            cvm_decref(vm, it);
            return CVM_UNBOUND;
        }
        CvmValue r = bio_write_value(vm, bio, line);
        cvm_decref(vm, line);
        if (r == CVM_UNBOUND) {
            cvm_decref(vm, it);
            return CVM_UNBOUND;
        }
        cvm_decref(vm, r);
    }
    cvm_decref(vm, it);
    return CVM_NONE;
}

static CvmValue bio_read_common(CvmVM *vm, CvmBytesIO *bio, int64_t n) {
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    uint32_t start = (uint32_t)bio->pos;
    uint32_t avail = (start < bio->len) ? (bio->len - start) : 0;
    uint32_t take = avail;
    if (n >= 0 && (uint32_t)n < take) take = (uint32_t)n;
    CvmValue r = cvm_from_obj(cvm_bytes_new(vm, bio->buf + start, take));
    bio->pos = (int64_t)(start + take);
    return r;
}

static CvmValue bio_m_read(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "read() takes at most one argument");
        return CVM_UNBOUND;
    }
    int64_t n = -1;
    if (argc == 2 && args[1] != CVM_NONE && !cvm_val_as_i64(args[1], &n)) {
        cvm_set_exception(vm, "TypeError", "read() argument must be integer or None");
        return CVM_UNBOUND;
    }
    return bio_read_common(vm, bio, n);
}

static CvmValue bio_readline_common(CvmVM *vm, CvmBytesIO *bio, int64_t n) {
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    uint32_t start = (uint32_t)bio->pos;
    uint32_t end = bio->len;
    for (uint32_t i = start; i < bio->len; i++) {
        if (bio->buf[i] == '\n') {
            end = i + 1;
            break;
        }
    }
    if (n >= 0 && start + (uint32_t)n < end) end = start + (uint32_t)n;
    CvmValue r = cvm_from_obj(cvm_bytes_new(vm, bio->buf + start, end - start));
    bio->pos = (int64_t)end;
    return r;
}

static CvmValue bio_m_readline(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "readline() takes at most one argument");
        return CVM_UNBOUND;
    }
    int64_t n = -1;
    if (argc == 2 && args[1] != CVM_NONE && !cvm_val_as_i64(args[1], &n)) {
        cvm_set_exception(vm, "TypeError", "readline() argument must be integer or None");
        return CVM_UNBOUND;
    }
    return bio_readline_common(vm, bio, n);
}

static CvmValue bio_m_readlines(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "readlines() takes at most one argument");
        return CVM_UNBOUND;
    }
    int64_t hint = -1;
    if (argc == 2 && args[1] != CVM_NONE && !cvm_val_as_i64(args[1], &hint)) {
        cvm_set_exception(vm, "TypeError", "readlines() argument must be integer or None");
        return CVM_UNBOUND;
    }
    CvmList *lst = cvm_list_new(vm, 8);
    int64_t total = 0;
    for (;;) {
        CvmValue line = bio_readline_common(vm, bio, -1);
        if (line == CVM_UNBOUND) {
            cvm_decref(vm, cvm_from_obj(lst));
            return CVM_UNBOUND;
        }
        const uint8_t *p = NULL;
        uint32_t l = 0;
        cvm_bytes_view(line, &p, &l);
        if (l == 0) {
            cvm_decref(vm, line);
            break;
        }
        total += (int64_t)l;
        cvm_list_append(vm, lst, line);
        cvm_decref(vm, line);
        if (hint >= 0 && total >= hint) break;
    }
    return cvm_from_obj(lst);
}

static CvmValue bio_m_readinto(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "readinto() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    CvmValue target = args[1];
    uint8_t *dst = NULL;
    uint32_t dst_len = 0;
    if (cvm_is_obj(target)) {
        CvmObjHeader *h = cvm_as_obj(target);
        if (h->kind == CVM_OBJ_BYTEARRAY) {
            CvmByteArray *ba = (CvmByteArray *)h;
            dst = ba->data;
            dst_len = ba->len;
        } else if (h->kind == CVM_OBJ_MEMORYVIEW) {
            CvmMemoryView *mv = (CvmMemoryView *)h;
            if (mv->released || mv->readonly || mv->stride != 1 || mv->len < 0) {
                cvm_set_exception(vm, "TypeError", "readinto() requires a writable buffer");
                return CVM_UNBOUND;
            }
            dst = mv->ptr;
            dst_len = (uint32_t)mv->len;
        }
    }
    if (dst == NULL) {
        CvmType *kt = cvm_val_type(vm, target);
        char ktmp[8];
        const char *kp = "object";
        uint32_t kl = 6;
        if (kt != NULL) cvm_str_view(kt->name, ktmp, &kp, &kl);
        char buf[160];
        snprintf(buf, sizeof(buf), "readinto() argument must be read-write bytes-like object, not %.*s",
                 (int)(kl < 60 ? kl : 60), kp);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    uint32_t start = (uint32_t)bio->pos;
    uint32_t avail = (start < bio->len) ? (bio->len - start) : 0;
    uint32_t take = avail < dst_len ? avail : dst_len;
    if (take > 0) memcpy(dst, bio->buf + start, take);
    bio->pos = (int64_t)(start + take);
    return cvm_from_smi((int64_t)take);
}

static CvmValue bio_m_getvalue(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    return cvm_from_obj(cvm_bytes_new(vm, bio->buf, bio->len));
}

static CvmValue bio_m_getbuffer(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    uint8_t cls = 0;
    CvmMemoryView *mv = (CvmMemoryView *)cvm_raw_alloc(&vm->alloc, sizeof(CvmMemoryView), &cls);
    cvm_hdr_init(&mv->hdr, CVM_OBJ_MEMORYVIEW, 0, cls, 0);
    cvm_incref(args[0]);
    mv->owner = args[0];
    mv->ptr = bio->buf;
    mv->len = (int64_t)bio->len;
    mv->stride = 1;
    mv->readonly = 0;
    mv->released = 0;
    bio->exports++;
    return cvm_from_obj(mv);
}

static CvmValue bio_m_tell(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    return cvm_from_smi(bio->pos);
}

static CvmValue bio_m_seek(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "seek() takes at least one argument");
        return CVM_UNBOUND;
    }
    int64_t off = 0;
    if (!cvm_val_as_i64(args[1], &off)) {
        io_int_error(vm, args[1]);
        return CVM_UNBOUND;
    }
    int64_t whence = 0;
    if (argc == 3 && !cvm_val_as_i64(args[2], &whence)) {
        io_int_error(vm, args[2]);
        return CVM_UNBOUND;
    }
    int64_t base;
    if (whence == 0) base = 0;
    else if (whence == 1) base = bio->pos;
    else if (whence == 2) base = (int64_t)bio->len;
    else {
        char buf[96];
        snprintf(buf, sizeof(buf), "invalid whence (%lld, should be 0, 1 or 2)", (long long)whence);
        cvm_set_exception(vm, "ValueError", buf);
        return CVM_UNBOUND;
    }
    int64_t target = base + off;
    if (target < 0) {
        char buf[96];
        snprintf(buf, sizeof(buf), "negative seek position %lld", (long long)target);
        cvm_set_exception(vm, "ValueError", buf);
        return CVM_UNBOUND;
    }
    bio->pos = target;
    return cvm_from_smi(bio->pos);
}

static CvmValue bio_m_truncate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "truncate() takes at most one argument");
        return CVM_UNBOUND;
    }
    int64_t size = bio->pos;
    if (argc == 2 && args[1] != CVM_NONE) {
        if (!cvm_val_as_i64(args[1], &size)) {
            cvm_set_exception(vm, "TypeError", "an integer is required");
            return CVM_UNBOUND;
        }
        if (size < 0) {
            char buf[96];
            snprintf(buf, sizeof(buf), "negative size value %lld", (long long)size);
            cvm_set_exception(vm, "ValueError", buf);
            return CVM_UNBOUND;
        }
    }
    uint32_t new_len = (uint32_t)size;
    if (new_len > bio->len) new_len = bio->len;
    if (!bio_check_resize(vm, bio, new_len)) return CVM_UNBOUND;
    bio->len = new_len;
    return cvm_from_smi(size);
}

static CvmValue bio_m_seekable(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    return CVM_TRUE;
}

static CvmValue bio_m_readable(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    return CVM_TRUE;
}

static CvmValue bio_m_writable(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    return CVM_TRUE;
}

static CvmValue bio_m_flush(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue bio_m_close(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    bio->closed = 1;
    return CVM_NONE;
}

static CvmValue bio_m_closed(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    return bio->closed ? CVM_TRUE : CVM_FALSE;
}

static CvmValue bio_m_exit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    bio->closed = 1;
    return CVM_NONE;
}

static CvmValue bio_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue bio_m_next(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    CvmValue line = bio_readline_common(vm, bio, -1);
    if (line == CVM_UNBOUND) return CVM_UNBOUND;
    const uint8_t *p = NULL;
    uint32_t l = 0;
    cvm_bytes_view(line, &p, &l);
    if (l == 0) {
        cvm_decref(vm, line);
        cvm_set_exception(vm, "StopIteration", "");
        return CVM_UNBOUND;
    }
    return line;
}

/* --- registration --- */

/* PyInstance __dict__ snapshot used by StringIO/BytesIO pickling states. */
__attribute__((noinline))
static CvmValue io_instance_attrs(CvmVM *vm, CvmValue self) {
    if (!cvm_is_obj(self) || cvm_as_obj(self)->kind != CVM_OBJ_INSTANCE) {
        cvm_incref(CVM_NONE);
        return CVM_NONE;
    }
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(self);
    CvmDict *copy = NULL;
    if ((inst->type->tp_flags & CVM_TPFLAG_HAS_SLOTS) == 0) {
        if (inst->dict != NULL) {
            if (cvm_dict_nentries(inst->dict) > 0) copy = cvm_dict_copy(vm, inst->dict);
        } else if (inst->shape != NULL && inst->shape->num_slots > 0) {
            CvmDict *d = cvm_dict_new(vm, inst->shape->num_slots + 2U);
            uint32_t n = 0;
            for (const CvmShape *s = inst->shape; s != NULL && s->slot_idx != 0xFFFFU; s = s->parent) {
                if (s->slot_idx < inst->slot_cap && inst->slots[s->slot_idx] != CVM_UNBOUND) {
                    cvm_dict_set(vm, d, s->attr_name, inst->slots[s->slot_idx]);
                    n++;
                }
            }
            if (n > 0) copy = d; else cvm_decref(vm, cvm_from_obj(d));
        }
    } else if (inst->dict != NULL && cvm_dict_nentries(inst->dict) > 0) {
        copy = cvm_dict_copy(vm, inst->dict);
    }
    if (copy == NULL) {
        cvm_incref(CVM_NONE);
        return CVM_NONE;
    }
    return cvm_from_obj(copy);
}

__attribute__((noinline))
static bool io_apply_instance_attrs(CvmVM *vm, CvmValue self, CvmValue attrs) {
    if (!cvm_is_obj(attrs) || cvm_as_obj(attrs)->kind != CVM_OBJ_DICT) return true;
    CvmDict *d = (CvmDict *)cvm_as_obj(attrs);
    uint32_t n = cvm_dict_nentries(d);
    for (uint32_t i = 0; i < n; i++) {
        CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
        if (!cvm_dict_entry_at_idx(d, i, &k, &v)) continue;
        if (!cvm_setattr(vm, self, k, v)) return false;
    }
    return true;
}

__attribute__((noinline))
static CvmValue bio_m_getstate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (!bio_check_open(vm, bio)) return CVM_UNBOUND;
    CvmValue items[3];
    items[0] = cvm_from_obj(cvm_bytes_new(vm, bio->buf, bio->len));
    items[1] = cvm_int_from_i64(vm, bio->pos);
    items[2] = io_instance_attrs(vm, args[0]);
    return cvm_from_obj(cvm_tuple_new_items(vm, items, 3));
}

__attribute__((noinline))
static CvmValue bio_m_setstate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmBytesIO *bio = expect_bytesio_self(vm, args, argc);
    if (bio == NULL) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__setstate__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue state = args[1];
    if (!cvm_is_obj(state) || cvm_as_obj(state)->kind != CVM_OBJ_TUPLE ||
        ((const CvmTuple *)cvm_as_obj(state))->len != 3) {
        cvm_set_exception(vm, "TypeError", "invalid BytesIO state");
        return CVM_UNBOUND;
    }
    CvmValue val = ((const CvmTuple *)cvm_as_obj(state))->items[0];
    CvmValue posv = ((const CvmTuple *)cvm_as_obj(state))->items[1];
    CvmValue attrs = ((const CvmTuple *)cvm_as_obj(state))->items[2];
    const uint8_t *data = NULL;
    uint32_t len = 0;
    if (!cvm_bytes_view(val, &data, &len)) {
        cvm_set_exception(vm, "TypeError", "BytesIO state value must be bytes");
        return CVM_UNBOUND;
    }
    int64_t pos = 0;
    if (!cvm_val_as_i64(posv, &pos)) {
        cvm_set_exception(vm, "TypeError", "BytesIO state position must be int");
        return CVM_UNBOUND;
    }
    if (pos < 0) {
        cvm_set_exception(vm, "ValueError", "negative seek value");
        return CVM_UNBOUND;
    }
    if (!bio_check_resize(vm, bio, len)) return CVM_UNBOUND;
    bio->len = 0;
    bio->pos = 0;
    bio->closed = 0;
    if (len > 0) {
        bio_reserve(bio, len);
        memcpy(bio->buf, data, len);
        bio->len = len;
    }
    bio->pos = pos;
    if (!io_apply_instance_attrs(vm, args[0], attrs)) return CVM_UNBOUND;
    return CVM_NONE;
}

__attribute__((noinline))
static CvmValue sio_m_getstate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (!sio_check_open(vm, sio)) return CVM_UNBOUND;
    CvmValue items[4];
    items[0] = cvm_string_new(vm, (const char *)sio->buf, sio->len);
    switch (sio->newline_mode) {
        case 0: items[1] = cvm_string_new(vm, "\n", 1); break;
        case 1: items[1] = cvm_string_new(vm, "", 0); break;
        case 2: items[1] = CVM_NONE; break;
        case 3: items[1] = cvm_string_new(vm, "\r", 1); break;
        default: items[1] = cvm_string_new(vm, "\r\n", 2); break;
    }
    items[2] = cvm_int_from_i64(vm, sio_char_pos(sio));
    items[3] = io_instance_attrs(vm, args[0]);
    return cvm_from_obj(cvm_tuple_new_items(vm, items, 4));
}

__attribute__((noinline))
static CvmValue sio_m_setstate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmStringIO *sio = expect_stringio_self(vm, args, argc);
    if (sio == NULL) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__setstate__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue state = args[1];
    if (!cvm_is_obj(state) || cvm_as_obj(state)->kind != CVM_OBJ_TUPLE ||
        ((const CvmTuple *)cvm_as_obj(state))->len != 4) {
        cvm_set_exception(vm, "TypeError", "invalid StringIO state");
        return CVM_UNBOUND;
    }
    CvmValue val = ((const CvmTuple *)cvm_as_obj(state))->items[0];
    CvmValue nl = ((const CvmTuple *)cvm_as_obj(state))->items[1];
    CvmValue posv = ((const CvmTuple *)cvm_as_obj(state))->items[2];
    CvmValue attrs = ((const CvmTuple *)cvm_as_obj(state))->items[3];
    uint32_t len = 0;
    uint8_t *copy = sio_copy_str_bytes(val, &len);
    if (copy == NULL) {
        cvm_set_exception(vm, "TypeError", "StringIO state value must be str");
        return CVM_UNBOUND;
    }
    uint8_t mode = 0;
    if (!sio_parse_newline(vm, nl, &mode)) {
        free(copy);
        return CVM_UNBOUND;
    }
    int64_t pos = 0;
    if (!cvm_val_as_i64(posv, &pos)) {
        cvm_set_exception(vm, "TypeError", "StringIO state position must be int");
        free(copy);
        return CVM_UNBOUND;
    }
    if (pos < 0) {
        cvm_set_exception(vm, "ValueError", "negative seek value");
        free(copy);
        return CVM_UNBOUND;
    }
    sio->len = 0;
    sio->pos = 0;
    sio->closed = 0;
    sio->newline_mode = mode;
    if (len > 0) {
        sio_reserve(sio, len);
        memcpy(sio->buf, copy, len);
        sio->len = len;
    }
    free(copy);
    uint32_t total_chars = sio_rune_count(sio->buf, sio->len);
    if (pos <= (int64_t)total_chars) {
        sio->pos = (int64_t)sio_char_to_byte(sio->buf, sio->len, (uint32_t)pos);
    } else {
        sio->pos = (int64_t)sio->len + (pos - (int64_t)total_chars);
    }
    if (!io_apply_instance_attrs(vm, args[0], attrs)) return CVM_UNBOUND;
    return CVM_NONE;
}

static void reg_io_method(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, k, tp);
    cvm_dict_set(vm, tp->dict, k, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, k);
}

static void reg_io_closed_property(CvmVM *vm, CvmType *tp, CvmNativeFn fn) {
    CvmValue k = cvm_string_new(vm, "closed", 6);
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, k);
    CvmProperty *pr = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
    pr->owner = cvm_from_obj(tp);
    cvm_incref(pr->owner);
    cvm_dict_set(vm, tp->dict, k, cvm_from_obj(pr));
    cvm_decref(vm, cvm_from_obj(pr));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, k);
}

/* --- Generic IOBase members for Python subclasses of the native
 * _io._IOBase type (e.g. zipfile._ZipWriteFile): closed state lives in the
 * instance attribute "__io_closed__" so subclasses that only override
 * close()/flush() observe CPython IOBase semantics. --- */

static bool iobase_is_closed(CvmVM *vm, CvmValue self) {
    CvmValue k = cvm_string_new(vm, "__io_closed__", 13);
    CvmValue v = cvm_getattr(vm, self, k);
    cvm_decref(vm, k);
    if (v == CVM_UNBOUND) {
        cvm_clear_exception(vm);
        return false;
    }
    bool t = cvm_val_truthy(v);
    cvm_decref(vm, v);
    return t;
}

static CvmValue iobase_m_closed(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    if (argc == 0) return CVM_UNBOUND;
    return iobase_is_closed(vm, args[0]) ? CVM_TRUE : CVM_FALSE;
}

static CvmValue iobase_m_close(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    if (argc == 0) return CVM_UNBOUND;
    CvmValue self = args[0];
    if (iobase_is_closed(vm, self)) return CVM_NONE;
    {
        CvmValue k = cvm_string_new(vm, "__io_closed__", 13);
        cvm_setattr(vm, self, k, CVM_TRUE);
        cvm_decref(vm, k);
        if (vm->exc_pending) return CVM_UNBOUND;
    }
    {
        CvmValue fk = cvm_string_new(vm, "flush", 5);
        CvmValue fv = cvm_getattr(vm, self, fk);
        cvm_decref(vm, fk);
        if (fv == CVM_UNBOUND) {
            cvm_clear_exception(vm);
            return CVM_NONE;
        }
        CvmValue r = cvm_call_value(vm, fv, NULL, 0, NULL);
        cvm_decref(vm, fv);
        if (r == CVM_UNBOUND) return CVM_UNBOUND;
        cvm_decref(vm, r);
    }
    return CVM_NONE;
}

static CvmValue iobase_m_flush(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm;
    (void)args;
    (void)kw;
    (void)argc;
    return CVM_NONE;
}

static CvmValue iobase_m_exit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    if (args == NULL || argc == 0) return CVM_NONE;
    CvmValue fk = cvm_string_new(vm, "close", 5);
    CvmValue fv = cvm_getattr(vm, args[0], fk);
    cvm_decref(vm, fk);
    if (fv == CVM_UNBOUND) {
        cvm_clear_exception(vm);
        return CVM_NONE;
    }
    CvmValue r = cvm_call_value(vm, fv, NULL, 0, NULL);
    cvm_decref(vm, fv);
    if (r == CVM_UNBOUND) return CVM_UNBOUND;
    cvm_decref(vm, r);
    return CVM_NONE;
}

static CvmValue iobase_m_seek(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args;
    (void)argc;
    (void)kw;
    cvm_set_exception(vm, "UnsupportedOperation", "seek");
    return CVM_UNBOUND;
}

static CvmValue iobase_m_tell(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "descriptor 'tell' of 'IOBase' object needs an argument");
        return CVM_UNBOUND;
    }
    CvmValue k = cvm_string_new(vm, "seek", 4);
    CvmValue fn = cvm_getattr(vm, args[0], k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) {
        cvm_clear_exception(vm);
        cvm_set_exception(vm, "UnsupportedOperation", "tell");
        return CVM_UNBOUND;
    }
    CvmValue sargs[2] = { cvm_from_smi(0), cvm_from_smi(1) };
    CvmValue r = cvm_call_value(vm, fn, sargs, 2, NULL);
    cvm_decref(vm, fn);
    return r;
}

static CvmValue iobase_get_bound(CvmVM *vm, CvmValue self, const char *name, uint32_t n) {
    CvmValue k = cvm_string_new(vm, name, n);
    CvmValue fn = cvm_getattr(vm, self, k);
    cvm_decref(vm, k);
    return fn;
}

static bool io_value_is_empty(CvmValue v) {
    char tmp[8];
    const char *sp = NULL;
    uint32_t sl = 0;
    if (cvm_str_view(v, tmp, &sp, &sl)) return sl == 0;
    const uint8_t *bp = NULL;
    uint32_t bl = 0;
    if (cvm_bytes_view(v, &bp, &bl)) return bl == 0;
    return false;
}

static bool io_self_is_text(CvmVM *vm, CvmValue self) {
    CvmType *t = cvm_val_type(vm, self);
    return t != NULL && cvm_type_is_subclass(t, vm->type_textiobase);
}

static CvmValue iobase_m_readline(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "readline() missing self");
        return CVM_UNBOUND;
    }
    CvmValue self = args[0];
    int64_t limit = -1;
    if (argc >= 2 && args[1] != CVM_NONE) {
        if (!cvm_val_as_i64(args[1], &limit)) {
            cvm_set_exception(vm, "TypeError", "argument should be integer or None");
            return CVM_UNBOUND;
        }
    }
    CvmValue rf = iobase_get_bound(vm, self, "read", 4);
    if (rf == CVM_UNBOUND) return CVM_UNBOUND;
    size_t cap = 64;
    size_t len = 0;
    uint8_t *buf = (uint8_t *)malloc(cap);
    if (!buf) abort();
    int kind = 0;
    int64_t count = 0;
    for (;;) {
        if (limit >= 0 && count >= limit) break;
        CvmValue one = cvm_from_smi(1);
        CvmValue chunk = cvm_call_value(vm, rf, &one, 1, NULL);
        if (chunk == CVM_UNBOUND) {
            free(buf);
            cvm_decref(vm, rf);
            return CVM_UNBOUND;
        }
        char tmp[8];
        const char *sp = NULL;
        uint32_t sl = 0;
        const uint8_t *bp = NULL;
        uint32_t bl = 0;
        bool is_s = cvm_str_view(chunk, tmp, &sp, &sl);
        bool is_b = !is_s && cvm_bytes_view(chunk, &bp, &bl);
        if (!is_s && !is_b) {
            cvm_decref(vm, chunk);
            cvm_decref(vm, rf);
            free(buf);
            cvm_set_exception(vm, "TypeError", "read() should return bytes or str");
            return CVM_UNBOUND;
        }
        if ((sl == 0 && is_s) || (bl == 0 && !is_s)) {
            cvm_decref(vm, chunk);
            break;
        }
        if (kind == 0) {
            kind = is_s ? 1 : 2;
        } else if ((kind == 1) != is_s) {
            cvm_decref(vm, chunk);
            cvm_decref(vm, rf);
            free(buf);
            cvm_set_exception(vm, "TypeError", "read() returned mixed str and bytes");
            return CVM_UNBOUND;
        }
        const uint8_t *ptr = is_s ? (const uint8_t *)sp : bp;
        uint32_t n = is_s ? sl : bl;
        if (len + n + 1 > cap) {
            while (len + n + 1 > cap) cap *= 2;
            uint8_t *nb = (uint8_t *)realloc(buf, cap);
            if (!nb) abort();
            buf = nb;
        }
        memcpy(buf + len, ptr, n);
        len += n;
        count += 1;
        bool nl = false;
        for (uint32_t i = 0; i < n; i++) {
            if (ptr[i] == '\n') { nl = true; break; }
        }
        cvm_decref(vm, chunk);
        if (nl) break;
    }
    cvm_decref(vm, rf);
    CvmValue res;
    if (kind == 1 || (kind == 0 && io_self_is_text(vm, self))) {
        res = cvm_string_new(vm, (const char *)buf, (uint32_t)len);
    } else {
        res = cvm_from_obj(cvm_bytes_new(vm, buf, (uint32_t)len));
    }
    free(buf);
    return res;
}

static CvmValue iobase_m_readlines(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "readlines() missing self");
        return CVM_UNBOUND;
    }
    int64_t hint = -1;
    if (argc >= 2 && args[1] != CVM_NONE) {
        if (!cvm_val_as_i64(args[1], &hint)) {
            cvm_set_exception(vm, "TypeError", "argument should be integer or None");
            return CVM_UNBOUND;
        }
    }
    CvmValue self = args[0];
    CvmValue rl = iobase_get_bound(vm, self, "readline", 8);
    if (rl == CVM_UNBOUND) return CVM_UNBOUND;
    CvmList *lst = cvm_list_new(vm, 4);
    int64_t total = 0;
    for (;;) {
        CvmValue line = cvm_call_value(vm, rl, NULL, 0, NULL);
        if (line == CVM_UNBOUND) {
            cvm_decref(vm, rl);
            cvm_decref(vm, cvm_from_obj(lst));
            return CVM_UNBOUND;
        }
        if (io_value_is_empty(line)) {
            cvm_decref(vm, line);
            break;
        }
        char tmp[8];
        const char *sp = NULL;
        uint32_t sl = 0;
        const uint8_t *bp = NULL;
        uint32_t bl = 0;
        if (cvm_str_view(line, tmp, &sp, &sl)) {
            total += (int64_t)sl;
        } else if (cvm_bytes_view(line, &bp, &bl)) {
            total += (int64_t)bl;
        }
        cvm_list_append(vm, lst, line);
        cvm_decref(vm, line);
        if (hint > 0 && total >= hint) break;
    }
    cvm_decref(vm, rl);
    return cvm_from_obj(lst);
}

static CvmValue iobase_m_writelines(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "writelines() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue wf = iobase_get_bound(vm, args[0], "write", 5);
    if (wf == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue it = cvm_get_iter(vm, args[1]);
    if (it == CVM_UNBOUND) {
        cvm_decref(vm, wf);
        return CVM_UNBOUND;
    }
    for (;;) {
        bool ex = false;
        CvmValue item = cvm_iter_next(vm, it, &ex);
        if (ex) break;
        if (item == CVM_UNBOUND) {
            cvm_decref(vm, it);
            cvm_decref(vm, wf);
            return CVM_UNBOUND;
        }
        CvmValue r = cvm_call_value(vm, wf, &item, 1, NULL);
        cvm_decref(vm, item);
        if (r == CVM_UNBOUND) {
            cvm_decref(vm, it);
            cvm_decref(vm, wf);
            return CVM_UNBOUND;
        }
        cvm_decref(vm, r);
    }
    cvm_decref(vm, it);
    cvm_decref(vm, wf);
    return CVM_NONE;
}

static CvmValue iobase_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "__iter__() missing self");
        return CVM_UNBOUND;
    }
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue iobase_m_next(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "__next__() missing self");
        return CVM_UNBOUND;
    }
    CvmValue rl = iobase_get_bound(vm, args[0], "readline", 8);
    if (rl == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue line = cvm_call_value(vm, rl, NULL, 0, NULL);
    cvm_decref(vm, rl);
    if (line == CVM_UNBOUND) return CVM_UNBOUND;
    if (io_value_is_empty(line)) {
        cvm_decref(vm, line);
        cvm_set_exception(vm, "StopIteration", "");
        return CVM_UNBOUND;
    }
    return line;
}

static CvmValue rawio_m_read(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "read() missing self");
        return CVM_UNBOUND;
    }
    CvmValue self = args[0];
    int64_t size = -1;
    if (argc >= 2 && args[1] != CVM_NONE) {
        if (!cvm_val_as_i64(args[1], &size)) {
            cvm_set_exception(vm, "TypeError", "argument should be integer or None");
            return CVM_UNBOUND;
        }
    }
    if (size < 0) {
        CvmValue raf = iobase_get_bound(vm, self, "readall", 7);
        if (raf == CVM_UNBOUND) return CVM_UNBOUND;
        CvmValue r = cvm_call_value(vm, raf, NULL, 0, NULL);
        cvm_decref(vm, raf);
        return r;
    }
    if (size == 0) return cvm_from_obj(cvm_bytes_new(vm, (const uint8_t *)"", 0));
    if (size > 0x7FFFFFFFLL) {
        cvm_set_exception(vm, "MemoryError", "");
        return CVM_UNBOUND;
    }
    CvmValue ri = iobase_get_bound(vm, self, "readinto", 8);
    if (ri == CVM_UNBOUND) return CVM_UNBOUND;
    CvmByteArray *ba = cvm_bytearray_new(vm, NULL, (uint32_t)size);
    CvmValue buf = cvm_from_obj(ba);
    CvmValue n = cvm_call_value(vm, ri, &buf, 1, NULL);
    cvm_decref(vm, ri);
    if (n == CVM_UNBOUND) {
        cvm_decref(vm, buf);
        return CVM_UNBOUND;
    }
    if (n == CVM_NONE) {
        cvm_decref(vm, n);
        cvm_decref(vm, buf);
        return CVM_NONE;
    }
    int64_t nv = 0;
    if (!cvm_val_as_i64(n, &nv) || nv < 0 || nv > (int64_t)ba->len) {
        cvm_decref(vm, n);
        cvm_decref(vm, buf);
        cvm_set_exception(vm, "ValueError", "readinto() result out of range");
        return CVM_UNBOUND;
    }
    cvm_decref(vm, n);
    CvmBytes *res = cvm_bytes_new(vm, ba->data, (uint32_t)nv);
    cvm_decref(vm, buf);
    return cvm_from_obj(res);
}

static CvmValue rawio_m_readall(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "readall() missing self");
        return CVM_UNBOUND;
    }
    CvmValue self = args[0];
    CvmValue ri = iobase_get_bound(vm, self, "readinto", 8);
    if (ri == CVM_UNBOUND) return CVM_UNBOUND;
    size_t cap = 65536;
    size_t total = 0;
    uint8_t *out = (uint8_t *)malloc(cap);
    if (!out) abort();
    for (;;) {
        CvmByteArray *ba = cvm_bytearray_new(vm, NULL, 65536);
        CvmValue buf = cvm_from_obj(ba);
        CvmValue n = cvm_call_value(vm, ri, &buf, 1, NULL);
        if (n == CVM_UNBOUND) {
            cvm_decref(vm, buf);
            cvm_decref(vm, ri);
            free(out);
            return CVM_UNBOUND;
        }
        if (n == CVM_NONE) {
            cvm_decref(vm, n);
            cvm_decref(vm, buf);
            continue;
        }
        int64_t nv = 0;
        if (!cvm_val_as_i64(n, &nv) || nv < 0 || nv > (int64_t)ba->len) {
            cvm_decref(vm, n);
            cvm_decref(vm, buf);
            cvm_decref(vm, ri);
            free(out);
            cvm_set_exception(vm, "ValueError", "readinto() result out of range");
            return CVM_UNBOUND;
        }
        cvm_decref(vm, n);
        if (nv == 0) {
            cvm_decref(vm, buf);
            break;
        }
        if (total + (size_t)nv > cap) {
            while (total + (size_t)nv > cap) cap *= 2;
            uint8_t *no = (uint8_t *)realloc(out, cap);
            if (!no) abort();
            out = no;
        }
        memcpy(out + total, ba->data, (size_t)nv);
        total += (size_t)nv;
        cvm_decref(vm, buf);
    }
    cvm_decref(vm, ri);
    CvmBytes *res = cvm_bytes_new(vm, out, (uint32_t)total);
    free(out);
    return cvm_from_obj(res);
}

static CvmValue iobase_m_false(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm;
    (void)args;
    (void)kw;
    (void)argc;
    return CVM_FALSE;
}

#define IO_UNSUP_FN(fn_name, msg) \
    static CvmValue fn_name(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { \
        (void)args; (void)argc; (void)kw; \
        cvm_set_exception(vm, "UnsupportedOperation", msg); \
        return CVM_UNBOUND; \
    }

IO_UNSUP_FN(iobase_m_truncate, "truncate")
IO_UNSUP_FN(iobase_m_fileno, "fileno")
IO_UNSUP_FN(text_m_read, "read")
IO_UNSUP_FN(text_m_readline, "readline")
IO_UNSUP_FN(text_m_write, "write")
IO_UNSUP_FN(io_m_detach, "detach")
IO_UNSUP_FN(buf_m_read, "read")
IO_UNSUP_FN(buf_m_read1, "read1")
IO_UNSUP_FN(buf_m_write, "write")

static CvmValue rawio_m_notimpl(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args;
    (void)argc;
    (void)kw;
    cvm_set_exception(vm, "NotImplementedError", "");
    return CVM_UNBOUND;
}

/* --- Bridge snapshot API (see cvm_bridge.go) --- */

CvmValue cvm_stringio_from_snapshot(CvmVM *vm, const uint8_t *buf, uint32_t len, int64_t charpos) {
    CvmStringIO *sio = cvm_stringio_new(vm);
    CvmValue obj = stringio_wrap(vm, vm->type_stringio, sio);
    if (len > 0) sio_write_raw(sio, buf, len);
    sio->pos = (int64_t)sio_char_to_byte(sio->buf, sio->len, (uint32_t)(charpos < 0 ? 0 : charpos));
    return obj;
}

bool cvm_stringio_snapshot(CvmVM *vm, CvmValue inst, uint8_t **out_buf, uint32_t *out_len, int64_t *out_charpos) {
    (void)vm;
    CvmStringIO *sio = unwrap_stringio_val(inst);
    if (sio == NULL) return false;
    uint8_t *copy = (uint8_t *)malloc(sio->len + 1U);
    if (copy == NULL) return false;
    if (sio->len > 0) memcpy(copy, sio->buf, sio->len);
    *out_buf = copy;
    *out_len = sio->len;
    *out_charpos = sio_char_pos(sio);
    return true;
}

CvmValue cvm_bytesio_from_snapshot(CvmVM *vm, const uint8_t *buf, uint32_t len, int64_t pos) {
    CvmBytesIO *bio = cvm_bytesio_new(vm);
    CvmValue obj = bytesio_wrap(vm, vm->type_bytesio, bio);
    if (len > 0) {
        bio_reserve(bio, len);
        memcpy(bio->buf, buf, len);
        bio->len = len;
    }
    bio->pos = pos < 0 ? 0 : pos;
    return obj;
}

bool cvm_bytesio_snapshot(CvmVM *vm, CvmValue inst, uint8_t **out_buf, uint32_t *out_len, int64_t *out_pos) {
    (void)vm;
    CvmBytesIO *bio = unwrap_bytesio_val(inst);
    if (bio == NULL) return false;
    uint8_t *copy = (uint8_t *)malloc(bio->len + 1U);
    if (copy == NULL) return false;
    if (bio->len > 0) memcpy(copy, bio->buf, bio->len);
    *out_buf = copy;
    *out_len = bio->len;
    *out_pos = bio->pos;
    return true;
}

void cvm_io_register_methods(CvmVM *vm) {
    if (vm->type_stringio == NULL || vm->type_bytesio == NULL) return;
    if (vm->type_iobase != NULL) {
        CvmType *ibt = vm->type_iobase;
        reg_io_closed_property(vm, ibt, iobase_m_closed);
        reg_io_method(vm, ibt, "close", iobase_m_close);
        reg_io_method(vm, ibt, "flush", iobase_m_flush);
        reg_io_method(vm, ibt, "__enter__", io_m_enter);
        reg_io_method(vm, ibt, "__exit__", iobase_m_exit);
        reg_io_method(vm, ibt, "seek", iobase_m_seek);
        reg_io_method(vm, ibt, "tell", iobase_m_tell);
        reg_io_method(vm, ibt, "readable", iobase_m_false);
        reg_io_method(vm, ibt, "writable", iobase_m_false);
        reg_io_method(vm, ibt, "seekable", iobase_m_false);
        reg_io_method(vm, ibt, "isatty", iobase_m_false);
        reg_io_method(vm, ibt, "fileno", iobase_m_fileno);
        reg_io_method(vm, ibt, "truncate", iobase_m_truncate);
        reg_io_method(vm, ibt, "readline", iobase_m_readline);
        reg_io_method(vm, ibt, "readlines", iobase_m_readlines);
        reg_io_method(vm, ibt, "writelines", iobase_m_writelines);
        reg_io_method(vm, ibt, "__iter__", iobase_m_iter);
        reg_io_method(vm, ibt, "__next__", iobase_m_next);
    }
    if (vm->type_rawiobase != NULL) {
        CvmType *rt = vm->type_rawiobase;
        reg_io_method(vm, rt, "read", rawio_m_read);
        reg_io_method(vm, rt, "readinto", rawio_m_notimpl);
        reg_io_method(vm, rt, "readall", rawio_m_readall);
        reg_io_method(vm, rt, "write", rawio_m_notimpl);
    }
    if (vm->type_textiobase != NULL) {
        CvmType *tt = vm->type_textiobase;
        reg_io_method(vm, tt, "read", text_m_read);
        reg_io_method(vm, tt, "readline", text_m_readline);
        reg_io_method(vm, tt, "write", text_m_write);
        reg_io_method(vm, tt, "detach", io_m_detach);
        CvmValue kenc = cvm_string_new(vm, "encoding", 8);
        CvmValue kerr = cvm_string_new(vm, "errors", 6);
        CvmValue knl = cvm_string_new(vm, "newlines", 8);
        cvm_dict_set(vm, tt->dict, kenc, CVM_NONE);
        cvm_dict_set(vm, tt->dict, kerr, CVM_NONE);
        cvm_dict_set(vm, tt->dict, knl, CVM_NONE);
        cvm_decref(vm, kenc);
        cvm_decref(vm, kerr);
        cvm_decref(vm, knl);
        cvm_type_modified(vm, tt);
    }
    if (vm->type_bufferediobase != NULL) {
        CvmType *bi = vm->type_bufferediobase;
        reg_io_method(vm, bi, "read", buf_m_read);
        reg_io_method(vm, bi, "read1", buf_m_read1);
        reg_io_method(vm, bi, "readinto", buf_m_read);
        reg_io_method(vm, bi, "readinto1", buf_m_read1);
        reg_io_method(vm, bi, "write", buf_m_write);
        reg_io_method(vm, bi, "detach", io_m_detach);
    }
    CvmType *st = vm->type_stringio;
    reg_io_method(vm, st, "__init__", sio_m_init);
    reg_io_method(vm, st, "__getstate__", sio_m_getstate);
    reg_io_method(vm, st, "__setstate__", sio_m_setstate);
    reg_io_method(vm, st, "write", sio_m_write);
    reg_io_method(vm, st, "writelines", sio_m_writelines);
    reg_io_method(vm, st, "read", sio_m_read);
    reg_io_method(vm, st, "readline", sio_m_readline);
    reg_io_method(vm, st, "readlines", sio_m_readlines);
    reg_io_method(vm, st, "getvalue", sio_m_getvalue);
    reg_io_method(vm, st, "tell", sio_m_tell);
    reg_io_method(vm, st, "seek", sio_m_seek);
    reg_io_method(vm, st, "truncate", sio_m_truncate);
    reg_io_method(vm, st, "seekable", sio_m_seekable);
    reg_io_method(vm, st, "readable", sio_m_readable);
    reg_io_method(vm, st, "writable", sio_m_writable);
    reg_io_method(vm, st, "flush", sio_m_flush);
    reg_io_method(vm, st, "close", sio_m_close);
    reg_io_method(vm, st, "isatty", sio_m_isatty);
    reg_io_method(vm, st, "__iter__", sio_m_iter);
    reg_io_method(vm, st, "__next__", sio_m_next);
    reg_io_method(vm, st, "__enter__", io_m_enter);
    reg_io_method(vm, st, "__exit__", sio_m_exit);
    reg_io_closed_property(vm, st, sio_m_closed);
    {
        CvmValue kenc = cvm_string_new(vm, "encoding", 8);
        CvmValue kerr = cvm_string_new(vm, "errors", 6);
        cvm_dict_set(vm, st->dict, kenc, CVM_NONE);
        cvm_dict_set(vm, st->dict, kerr, CVM_NONE);
        cvm_decref(vm, kenc);
        cvm_decref(vm, kerr);
        cvm_type_modified(vm, st);
    }

    CvmType *bt = vm->type_bytesio;
    reg_io_method(vm, bt, "__init__", bio_m_init);
    reg_io_method(vm, bt, "__getstate__", bio_m_getstate);
    reg_io_method(vm, bt, "__setstate__", bio_m_setstate);
    reg_io_method(vm, bt, "write", bio_m_write);
    reg_io_method(vm, bt, "writelines", bio_m_writelines);
    reg_io_method(vm, bt, "read", bio_m_read);
    reg_io_method(vm, bt, "read1", bio_m_read);
    reg_io_method(vm, bt, "readline", bio_m_readline);
    reg_io_method(vm, bt, "readlines", bio_m_readlines);
    reg_io_method(vm, bt, "readinto", bio_m_readinto);
    reg_io_method(vm, bt, "readinto1", bio_m_readinto);
    reg_io_method(vm, bt, "getvalue", bio_m_getvalue);
    reg_io_method(vm, bt, "getbuffer", bio_m_getbuffer);
    reg_io_method(vm, bt, "tell", bio_m_tell);
    reg_io_method(vm, bt, "seek", bio_m_seek);
    reg_io_method(vm, bt, "truncate", bio_m_truncate);
    reg_io_method(vm, bt, "seekable", bio_m_seekable);
    reg_io_method(vm, bt, "readable", bio_m_readable);
    reg_io_method(vm, bt, "writable", bio_m_writable);
    reg_io_method(vm, bt, "flush", bio_m_flush);
    reg_io_method(vm, bt, "close", bio_m_close);
    reg_io_method(vm, bt, "isatty", sio_m_isatty);
    reg_io_method(vm, bt, "__iter__", bio_m_iter);
    reg_io_method(vm, bt, "__next__", bio_m_next);
    reg_io_method(vm, bt, "__enter__", io_m_enter);
    reg_io_method(vm, bt, "__exit__", bio_m_exit);
    reg_io_closed_property(vm, bt, bio_m_closed);
}
