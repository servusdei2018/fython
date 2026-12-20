//go:build cvm && cgo

/* Native C _json extension: make_scanner / make_encoder / scanstring /
 * encode_basestring / encode_basestring_ascii. CPython-compatible JSON
 * scanner+encoder operating directly on CvmString bytes (0 CGO crossings).
 * Lib/json (decoder.py/encoder.py) runs on top of this module in CVM. */

#include "../cvm_val.h"

#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#ifndef M_PI
#define M_PI 3.14159265358979323846
#endif

/* ---------------- growable byte buffer ---------------- */

typedef struct {
    char *data;
    size_t len;
    size_t cap;
    char inline_buf[4096];
} JBuf;

static void jb_init(JBuf *b) {
    b->data = b->inline_buf;
    b->cap = sizeof(b->inline_buf);
    b->len = 0;
    b->inline_buf[0] = '\0';
}

static void jb_dispose(JBuf *b) {
    if (b->data != b->inline_buf) free(b->data);
    b->data = b->inline_buf;
    b->cap = sizeof(b->inline_buf);
    b->len = 0;
    b->inline_buf[0] = '\0';
}

static void jb_grow(JBuf *b, size_t extra) {
    if (b->len + extra + 1 > b->cap) {
        size_t ncap = b->cap;
        while (ncap < b->len + extra + 1) ncap *= 2;
        char *nd;
        if (b->data == b->inline_buf) {
            nd = (char *)malloc(ncap);
            if (!nd) abort();
            memcpy(nd, b->data, b->len);
        } else {
            nd = (char *)realloc(b->data, ncap);
            if (!nd) abort();
        }
        b->data = nd;
        b->cap = ncap;
    }
}

static void jb_putn(JBuf *b, const char *p, size_t n) {
    if (n == 0) return;
    jb_grow(b, n);
    memcpy(b->data + b->len, p, n);
    b->len += n;
    b->data[b->len] = '\0';
}

static void jb_putc(JBuf *b, char c) { jb_putn(b, &c, 1); }

static void jb_puts(JBuf *b, const char *s) { jb_putn(b, s, strlen(s)); }

static void jb_put_cp(JBuf *b, uint32_t cp) {
    char tmp[4];
    uint32_t n = 0;
    if (cp < 0x80) {
        tmp[n++] = (char)cp;
    } else if (cp < 0x800) {
        tmp[n++] = (char)(0xC0 | (cp >> 6));
        tmp[n++] = (char)(0x80 | (cp & 0x3F));
    } else if (cp < 0x10000) {
        tmp[n++] = (char)(0xE0 | (cp >> 12));
        tmp[n++] = (char)(0x80 | ((cp >> 6) & 0x3F));
        tmp[n++] = (char)(0x80 | (cp & 0x3F));
    } else {
        tmp[n++] = (char)(0xF0 | (cp >> 18));
        tmp[n++] = (char)(0x80 | ((cp >> 12) & 0x3F));
        tmp[n++] = (char)(0x80 | ((cp >> 6) & 0x3F));
        tmp[n++] = (char)(0x80 | (cp & 0x3F));
    }
    jb_putn(b, tmp, n);
}

/* ---------------- UTF-8 helpers ---------------- */

static uint32_t utf8_decode(const char *s, uint32_t len, uint32_t *adv) {
    if (len == 0) { *adv = 0; return 0; }
    uint8_t c = (uint8_t)s[0];
    if (c < 0x80) { *adv = 1; return c; }
    if ((c & 0xE0) == 0xC0 && len >= 2) {
        *adv = 2;
        return ((uint32_t)(c & 0x1F) << 6) | (uint32_t)((uint8_t)s[1] & 0x3F);
    }
    if ((c & 0xF0) == 0xE0 && len >= 3) {
        *adv = 3;
        return ((uint32_t)(c & 0x0F) << 12) | ((uint32_t)((uint8_t)s[1] & 0x3F) << 6) |
               (uint32_t)((uint8_t)s[2] & 0x3F);
    }
    if ((c & 0xF8) == 0xF0 && len >= 4) {
        *adv = 4;
        return ((uint32_t)(c & 0x07) << 18) | ((uint32_t)((uint8_t)s[1] & 0x3F) << 12) |
               ((uint32_t)((uint8_t)s[2] & 0x3F) << 6) | (uint32_t)((uint8_t)s[3] & 0x3F);
    }
    *adv = 1;
    return c;
}



/* ---------------- errors ---------------- */

static void json_raise_error(CvmVM *vm, const char *msg, CvmValue doc, uint32_t pos_cp) {
    /* Compute CPython-style formatted message up front (also used to fix
     * exc.args on the JSONDecodeError path, whose __init__ super() call
     * does not reliably replace args when invoked from C). */
    char fbuf[512];
    {
        char tdoc[8];
        const char *dp = NULL;
        uint32_t dl = 0;
        uint32_t line = 1, line_start_cp = 0;
        if (cvm_str_view(doc, tdoc, &dp, &dl)) {
            uint32_t i = 0, cp = 0;
            while (i < dl && cp < pos_cp) {
                uint32_t adv = 0;
                uint32_t c = utf8_decode(dp + i, dl - i, &adv);
                if (c == '\n') { line++; line_start_cp = cp + 1; }
                i += adv;
                cp++;
            }
        }
        snprintf(fbuf, sizeof(fbuf), "%s: line %u column %u (char %u)", msg, line,
                 (unsigned)(pos_cp - line_start_cp + 1), (unsigned)pos_cp);
    }
    /* Build JSONDecodeError(msg, doc, pos) if json.decoder is loaded;
     * fall back to ValueError with CPython-formatted message. */
    {
        CvmValue mod_name = cvm_string_new(vm, "json.decoder", 12);
        CvmValue mod = CVM_UNBOUND;
        bool have = false;
        if (vm->modules != NULL) {
            have = cvm_dict_get(vm->modules, mod_name, &mod);
            if (have && mod != CVM_UNBOUND) cvm_incref(mod);
        }
        cvm_decref(vm, mod_name);
        if (have && mod != CVM_UNBOUND) {
            CvmValue kname = cvm_string_new(vm, "JSONDecodeError", 15);
            CvmValue cls = cvm_getattr(vm, mod, kname);
            cvm_decref(vm, kname);
            cvm_decref(vm, mod);
            if (cls != CVM_UNBOUND && !vm->exc_pending) {
                CvmValue m = cvm_string_new(vm, msg, (uint32_t)strlen(msg));
                CvmValue args[3] = { m, doc, cvm_from_smi((int64_t)pos_cp) };
                CvmValue exc = cvm_call_value(vm, cls, args, 3, NULL);
                cvm_decref(vm, m);
                cvm_decref(vm, cls);
                if (exc != CVM_UNBOUND && cvm_is_obj(exc) &&
                    cvm_as_obj(exc)->kind == CVM_OBJ_EXC) {
                    /* Fix args to (formatted,) on the C struct directly —
                     * Python-level `args` assignment is read-only in CVM and
                     * the __init__ super() call does not overwrite the
                     * constructor-captured args tuple. */
                    CvmValue fm = cvm_string_new(vm, fbuf, (uint32_t)strlen(fbuf));
                    CvmTuple *at = cvm_tuple_new(vm, 1);
                    at->items[0] = fm;
                    CvmException *ce = (CvmException *)cvm_as_obj(exc);
                    if (ce->args != NULL) cvm_decref(vm, cvm_from_obj(ce->args));
                    ce->args = at;
                    cvm_raise_exc(vm, exc);
                    cvm_decref(vm, exc);
                    return;
                }
                if (exc != CVM_UNBOUND && cvm_is_obj(exc) &&
                    cvm_as_obj(exc)->kind == CVM_OBJ_INSTANCE) {
                    /* Heap exception subclass instance: set args=(formatted,)
                     * via instance attribute (mirrors CPython super().__init__). */
                    CvmValue fm = cvm_string_new(vm, fbuf, (uint32_t)strlen(fbuf));
                    CvmTuple *at = cvm_tuple_new(vm, 1);
                    at->items[0] = fm;
                    CvmValue kargs = cvm_string_new(vm, "args", 4);
                    cvm_setattr(vm, exc, kargs, cvm_from_obj((void *)at));
                    cvm_decref(vm, cvm_from_obj((void *)at));
                    cvm_decref(vm, kargs);
                    cvm_clear_exception(vm);
                    cvm_raise_exc(vm, exc);
                    cvm_decref(vm, exc);
                    return;
                }
                if (exc != CVM_UNBOUND) {
                    cvm_raise_exc(vm, exc);
                    cvm_decref(vm, exc);
                    return;
                }
                cvm_clear_exception(vm);
            } else {
                cvm_clear_exception(vm);
                if (cls != CVM_UNBOUND) cvm_decref(vm, cls);
            }
        }
    }
    /* Fallback: ValueError "<msg>: line L column C (char P)" */
    cvm_set_exception(vm, "ValueError", fbuf);
}

/* ---------------- scanner ---------------- */

typedef struct {
    const char *s;
    uint32_t len;
    uint32_t byte_pos;
    uint32_t cp_pos;
    CvmValue doc;
    CvmJsonScanner *sc;
    CvmVM *vm;
    int depth;
} JScan;

static void js_skip_ws(JScan *js) {
    while (js->byte_pos < js->len) {
        char c = js->s[js->byte_pos];
        if (c == ' ' || c == '\t' || c == '\n' || c == '\r') {
            js->byte_pos++;
            js->cp_pos++;
        } else {
            break;
        }
    }
}

static int js_peek(JScan *js) {
    if (js->byte_pos >= js->len) return -1;
    return (uint8_t)js->s[js->byte_pos];
}

static bool js_expect_lit(JScan *js, const char *lit) {
    size_t n = strlen(lit);
    if (js->byte_pos + n > js->len) return false;
    if (memcmp(js->s + js->byte_pos, lit, n) != 0) return false;
    js->byte_pos += (uint32_t)n;
    js->cp_pos += (uint32_t)n;
    return true;
}

static int hexval(char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    if (c >= 'A' && c <= 'F') return c - 'A' + 10;
    return -1;
}

/* Scan plain ASCII bytes (0x20..0x7F, excluding '"' and '\\') for fast JSON string parsing. */
static inline uint32_t json_scan_plain_ascii(const char *s, uint32_t start, uint32_t len) {
    uint32_t i = start;
#if defined(__AVX2__)
    const __m256i v_quote = _mm256_set1_epi8('"');
    const __m256i v_bslash = _mm256_set1_epi8('\\');
    const __m256i v_ctrl = _mm256_set1_epi8(0x20);
    while (i + 32U <= len) {
        __m256i v = _mm256_loadu_si256((const __m256i *)(const void *)(s + i));
        __m256i m_q = _mm256_cmpeq_epi8(v, v_quote);
        __m256i m_b = _mm256_cmpeq_epi8(v, v_bslash);
        /* Signed comparison: bytes < 0x20 include both 0x00..0x1F and 0x80..0xFF! */
        __m256i m_c = _mm256_cmpgt_epi8(v_ctrl, v);
        __m256i m = _mm256_or_si256(_mm256_or_si256(m_q, m_b), m_c);
        uint32_t bits = (uint32_t)_mm256_movemask_epi8(m);
        if (bits != 0U) {
            return i + (uint32_t)__builtin_ctz(bits);
        }
        i += 32U;
    }
#endif
    while (i + 8U <= len) {
        uint64_t w;
        memcpy(&w, s + i, 8U);
        /* Check non-ASCII (>= 0x80), '"' (0x22), '\\' (0x5C), or control (< 0x20). */
        uint64_t high = w & 0x8080808080808080ULL;
        uint64_t xq = w ^ 0x2222222222222222ULL;
        uint64_t has_q = (xq - 0x0101010101010101ULL) & ~xq & 0x8080808080808080ULL;
        uint64_t xb = w ^ 0x5C5C5C5C5C5C5C5CULL;
        uint64_t has_b = (xb - 0x0101010101010101ULL) & ~xb & 0x8080808080808080ULL;
        /* For bytes < 0x80, (byte - 0x20) sets high bit iff byte < 0x20. */
        uint64_t has_ctrl = (w - 0x2020202020202020ULL) & ~w & 0x8080808080808080ULL;
        uint64_t stop = high | has_q | has_b | has_ctrl;
        if (stop != 0ULL) {
            break;
        }
        i += 8U;
    }
    while (i < len) {
        uint8_t c = (uint8_t)s[i];
        if (c == '"' || c == '\\' || c < 0x20U || c >= 0x80U) {
            break;
        }
        i++;
    }
    return i;
}

/* Parse string content (cursor just past the opening quote).
 * On success returns owned string value; cursor ends after closing quote. */
static CvmValue json_parse_string_content(JScan *js, bool strict, uint32_t start_cp) {
    CvmVM *vm = js->vm;
    uint32_t start_b = js->byte_pos;
    uint32_t stop_b = json_scan_plain_ascii(js->s, start_b, js->len);
    if (CVM_LIKELY(stop_b < js->len && js->s[stop_b] == '"')) {
        uint32_t run_len = stop_b - start_b;
        js->byte_pos = stop_b + 1U;
        js->cp_pos += run_len + 1U;
        return cvm_string_new_ascii(vm, js->s + start_b, run_len);
    }
    JBuf b;
    jb_init(&b);
    if (stop_b > start_b) {
        uint32_t run_len = stop_b - start_b;
        jb_putn(&b, js->s + start_b, run_len);
        js->byte_pos = stop_b;
        js->cp_pos += run_len;
    }
    for (;;) {
        if (js->byte_pos >= js->len) {
            jb_dispose(&b);
            json_raise_error(vm, "Unterminated string starting at", js->doc, start_cp);
            return CVM_UNBOUND;
        }
        uint32_t adv = 0;
        uint32_t cp = utf8_decode(js->s + js->byte_pos, js->len - js->byte_pos, &adv);
        if (cp == '"') {
            js->byte_pos += adv;
            js->cp_pos++;
            break;
        }
        if (cp == '\\') {
            uint32_t esc_cp = js->cp_pos;
            js->byte_pos += adv;
            js->cp_pos++;
            if (js->byte_pos >= js->len) {
                jb_dispose(&b);
                json_raise_error(vm, "Unterminated string starting at", js->doc, start_cp);
                return CVM_UNBOUND;
            }
            char e = js->s[js->byte_pos];
            js->byte_pos++;
            js->cp_pos++;
            switch (e) {
            case '"': jb_putc(&b, '"'); break;
            case '\\': jb_putc(&b, '\\'); break;
            case '/': jb_putc(&b, '/'); break;
            case 'b': jb_putc(&b, '\b'); break;
            case 'f': jb_putc(&b, '\f'); break;
            case 'n': jb_putc(&b, '\n'); break;
            case 'r': jb_putc(&b, '\r'); break;
            case 't': jb_putc(&b, '\t'); break;
            case 'u': {
                if (js->byte_pos + 4 > js->len) {
                    jb_dispose(&b);
                    json_raise_error(vm, "Invalid \\uXXXX escape", js->doc, esc_cp);
                    return CVM_UNBOUND;
                }
                int v0 = hexval(js->s[js->byte_pos]);
                int v1 = hexval(js->s[js->byte_pos + 1]);
                int v2 = hexval(js->s[js->byte_pos + 2]);
                int v3 = hexval(js->s[js->byte_pos + 3]);
                if (v0 < 0 || v1 < 0 || v2 < 0 || v3 < 0) {
                    jb_dispose(&b);
                    json_raise_error(vm, "Invalid \\uXXXX escape", js->doc, esc_cp);
                    return CVM_UNBOUND;
                }
                uint32_t cpv = (uint32_t)((v0 << 12) | (v1 << 8) | (v2 << 4) | v3);
                js->byte_pos += 4;
                js->cp_pos += 4;
                if (cpv >= 0xD800 && cpv <= 0xDBFF) {
                    /* Try to combine with a following low surrogate escape. */
                    if (js->byte_pos + 6 <= js->len && js->s[js->byte_pos] == '\\' &&
                        js->s[js->byte_pos + 1] == 'u') {
                        int w0 = hexval(js->s[js->byte_pos + 2]);
                        int w1 = hexval(js->s[js->byte_pos + 3]);
                        int w2 = hexval(js->s[js->byte_pos + 4]);
                        int w3 = hexval(js->s[js->byte_pos + 5]);
                        if (w0 >= 0 && w1 >= 0 && w2 >= 0 && w3 >= 0) {
                            uint32_t lo = (uint32_t)((w0 << 12) | (w1 << 8) | (w2 << 4) | w3);
                            if (lo >= 0xDC00 && lo <= 0xDFFF) {
                                cpv = 0x10000 + ((cpv - 0xD800) << 10) + (lo - 0xDC00);
                                js->byte_pos += 6;
                                js->cp_pos += 6;
                            }
                        }
                    }
                }
                jb_put_cp(&b, cpv);
                break;
            }
            default:
                jb_dispose(&b);
                json_raise_error(vm, "Invalid \\escape", js->doc, esc_cp);
                return CVM_UNBOUND;
            }
            continue;
        }
        if (cp < 0x20) {
            if (strict) {
                jb_dispose(&b);
                json_raise_error(vm, "Invalid control character at", js->doc, js->cp_pos);
                return CVM_UNBOUND;
            }
        }
        jb_putn(&b, js->s + js->byte_pos, adv);
        js->byte_pos += adv;
        js->cp_pos++;
    }
    CvmValue res = cvm_string_new(vm, b.data, (uint32_t)b.len);
    jb_dispose(&b);
    return res;
}

/* Parse a JSON string starting at the opening quote (cursor at quote). */
static CvmValue json_parse_string(JScan *js, bool strict) {
    uint32_t start_cp = js->cp_pos;
    js->byte_pos++; /* opening quote */
    js->cp_pos++;
    return json_parse_string_content(js, strict, start_cp);
}

static CvmValue json_memoize(CvmVM *vm, CvmJsonScanner *sc, CvmValue s) {
    if (sc->memo != CVM_UNBOUND && cvm_is_obj(sc->memo) &&
        cvm_as_obj(sc->memo)->kind == CVM_OBJ_DICT) {
        CvmDict *d = (CvmDict *)cvm_as_obj(sc->memo);
        CvmValue hit = CVM_UNBOUND;
        if (cvm_dict_get_str(d, s, &hit)) {
            cvm_decref(vm, s);
            cvm_incref(hit);
            return hit;
        }
        if (cvm_is_obj(s) && cvm_as_obj(s)->kind == CVM_OBJ_STRING &&
            ((const CvmString *)cvm_as_obj(s))->len <= 32U) {
            s = cvm_string_intern_take(vm, s);
        }
        cvm_dict_set_str(vm, d, s, s);
    }
    return s;
}

static CvmValue json_parse_value(JScan *js);

static CvmValue json_parse_number(JScan *js) {
    CvmVM *vm = js->vm;
    uint32_t start_b = js->byte_pos;
    uint32_t start_cp = js->cp_pos;
    const char *s = js->s;
    uint32_t i = start_b;
    if (i < js->len && s[i] == '-') i++;
    bool is_float = false;
    if (i < js->len && s[i] == '0') {
        i++;
    } else if (i < js->len && s[i] >= '1' && s[i] <= '9') {
        while (i < js->len && s[i] >= '0' && s[i] <= '9') i++;
    } else {
        json_raise_error(vm, "Expecting value", js->doc, start_cp);
        return CVM_UNBOUND;
    }
    if (i < js->len && s[i] == '.' && i + 1 < js->len && s[i + 1] >= '0' && s[i + 1] <= '9') {
        is_float = true;
        i++;
        while (i < js->len && s[i] >= '0' && s[i] <= '9') i++;
    }
    if (i < js->len && (s[i] == 'e' || s[i] == 'E')) {
        uint32_t j = i + 1;
        if (j < js->len && (s[j] == '+' || s[j] == '-')) j++;
        if (j < js->len && s[j] >= '0' && s[j] <= '9') {
            is_float = true;
            i = j;
            while (i < js->len && s[i] >= '0' && s[i] <= '9') i++;
        }
    }
    uint32_t nlen = i - start_b;
    js->cp_pos += nlen; /* ASCII number: cp == bytes */
    js->byte_pos = i;
    CvmValue hook = is_float ? js->sc->parse_float : js->sc->parse_int;
    if (hook != CVM_UNBOUND && hook != CVM_NONE) {
        CvmValue slice = cvm_string_new(vm, s + start_b, nlen);
        CvmValue args[1] = { slice };
        CvmValue r = cvm_call_value(vm, hook, args, 1, NULL);
        cvm_decref(vm, slice);
        return r;
    }
    /* No parse hook: decode the already-validated span in place. */
    {
        const char *p = s + start_b;
        const char *end = p + nlen;
        bool neg = false;
        if (p < end && *p == '-') { neg = true; p++; }
        uint64_t mant = 0;
        uint32_t sig_digits = 0;
        bool seen_nonzero = false;
        bool too_many = false;
        int32_t frac_digits = 0;
        bool in_frac = false;
        int32_t exp_val = 0;
        bool exp_neg = false;
        bool in_exp = false;
        for (; p < end; p++) {
            char ch = *p;
            if (ch >= '0' && ch <= '9') {
                uint32_t dgt = (uint32_t)(ch - '0');
                if (in_exp) {
                    if (exp_val < 100000) exp_val = exp_val * 10 + (int32_t)dgt;
                } else {
                    if (in_frac) frac_digits++;
                    if (dgt != 0 || seen_nonzero) {
                        seen_nonzero = true;
                        sig_digits++;
                        if (sig_digits > 15U) too_many = true;
                        else mant = mant * 10U + dgt;
                    }
                }
            } else if (ch == '.') {
                in_frac = true;
            } else { /* e/E */
                in_exp = true;
                if (p + 1 < end && (p[1] == '+' || p[1] == '-')) {
                    exp_neg = (p[1] == '-');
                    p++;
                }
            }
        }
        if (!is_float) {
            /* Small-int fast path with overflow check (span is digits only
             * apart from the sign; sig_digits counted without leading
             * zeros, so recover magnitude via a bounded re-accumulation
             * when significant digits could still overflow uint64). */
            if (sig_digits <= 18U && !too_many) {
                uint64_t mag = mant;
                if (!neg && mag <= (uint64_t)INT64_MAX) {
                    return cvm_int_from_i64(vm, (int64_t)mag);
                }
                if (neg && mag <= (uint64_t)INT64_MAX + 1U) {
                    int64_t v = (mag == (uint64_t)INT64_MAX + 1U) ? INT64_MIN : -(int64_t)mag;
                    return cvm_int_from_i64(vm, v);
                }
            }
            return cvm_bigint_from_str(vm, s + start_b, nlen, 10);
        }
        /* Float fast path: at most 15 significant digits (mantissa exact
         * in double) and decimal exponent in [-22, 22] (power of ten
         * exact in double), so the single multiply/divide below is the
         * correctly rounded value of the decimal span. Everything else
         * falls back to strtod. */
        int32_t e10 = (exp_neg ? -exp_val : exp_val) - frac_digits;
        if (!too_many && sig_digits <= 15U && e10 >= -22 && e10 <= 22) {
            static const double kPow10[23] = {
                1e0, 1e1, 1e2, 1e3, 1e4, 1e5, 1e6, 1e7, 1e8, 1e9, 1e10, 1e11,
                1e12, 1e13, 1e14, 1e15, 1e16, 1e17, 1e18, 1e19, 1e20, 1e21, 1e22
            };
            double d = (double)mant;
            if (e10 > 0) d *= kPow10[e10];
            else if (e10 < 0) d /= kPow10[-e10];
            if (neg) d = -d;
            return cvm_float_new(vm, d);
        }
        char stack_tmp[64];
        char *tmp = stack_tmp;
        if (nlen + 1 > sizeof(stack_tmp)) {
            tmp = (char *)malloc(nlen + 1);
            if (!tmp) abort();
        }
        memcpy(tmp, s + start_b, nlen);
        tmp[nlen] = '\0';
        double d = strtod(tmp, NULL);
        if (tmp != stack_tmp) free(tmp);
        return cvm_float_new(vm, d);
    }
}

static CvmValue json_parse_object(JScan *js) {
    CvmVM *vm = js->vm;
    js->byte_pos++; /* { */
    js->cp_pos++;
    CvmValue dict = CVM_UNBOUND;
    CvmValue pairs = CVM_UNBOUND;
    bool use_pairs = (js->sc->object_pairs_hook != CVM_UNBOUND &&
                      js->sc->object_pairs_hook != CVM_NONE);
    if (use_pairs) {
        pairs = cvm_from_obj((void *)cvm_list_new(vm, 0));
    } else {
        dict = cvm_from_obj((void *)cvm_dict_new(vm, 8));
    }
    js_skip_ws(js);
    if (js_peek(js) == '}') {
        js->byte_pos++;
        js->cp_pos++;
    } else {
        for (;;) {
            if (js_peek(js) != '"') {
                if (dict != CVM_UNBOUND) cvm_decref(vm, dict);
                if (pairs != CVM_UNBOUND) cvm_decref(vm, pairs);
                json_raise_error(vm, "Expecting property name enclosed in double quotes",
                                 js->doc, js->cp_pos);
                return CVM_UNBOUND;
            }
            CvmValue key = json_parse_string(js, js->sc->strict);
            if (key == CVM_UNBOUND) {
                if (dict != CVM_UNBOUND) cvm_decref(vm, dict);
                if (pairs != CVM_UNBOUND) cvm_decref(vm, pairs);
                return CVM_UNBOUND;
            }
            key = json_memoize(vm, js->sc, key);
            js_skip_ws(js);
            if (js_peek(js) != ':') {
                cvm_decref(vm, key);
                if (dict != CVM_UNBOUND) cvm_decref(vm, dict);
                if (pairs != CVM_UNBOUND) cvm_decref(vm, pairs);
                json_raise_error(vm, "Expecting ':' delimiter", js->doc, js->cp_pos);
                return CVM_UNBOUND;
            }
            js->byte_pos++;
            js->cp_pos++;
            js_skip_ws(js);
            CvmValue val = json_parse_value(js);
            if (val == CVM_UNBOUND) {
                cvm_decref(vm, key);
                if (dict != CVM_UNBOUND) cvm_decref(vm, dict);
                if (pairs != CVM_UNBOUND) cvm_decref(vm, pairs);
                return CVM_UNBOUND;
            }
            if (use_pairs) {
                CvmTuple *t = cvm_tuple_new(vm, 2);
                t->items[0] = key;
                t->items[1] = val;
                cvm_list_append(vm, (CvmList *)cvm_as_obj(pairs), cvm_from_obj((void *)t));
                cvm_decref(vm, cvm_from_obj((void *)t));
            } else {
                cvm_dict_set_str(vm, (CvmDict *)cvm_as_obj(dict), key, val);
                cvm_decref(vm, key);
                cvm_decref(vm, val);
            }
            js_skip_ws(js);
            int c = js_peek(js);
            if (c == ',') {
                uint32_t comma_cp = js->cp_pos;
                js->byte_pos++;
                js->cp_pos++;
                js_skip_ws(js);
                if (js_peek(js) == '}') {
                    if (dict != CVM_UNBOUND) cvm_decref(vm, dict);
                    if (pairs != CVM_UNBOUND) cvm_decref(vm, pairs);
                    json_raise_error(vm, "Illegal trailing comma before end of object",
                                     js->doc, comma_cp);
                    return CVM_UNBOUND;
                }
                continue;
            }
            if (c == '}') {
                js->byte_pos++;
                js->cp_pos++;
                break;
            }
            if (dict != CVM_UNBOUND) cvm_decref(vm, dict);
            if (pairs != CVM_UNBOUND) cvm_decref(vm, pairs);
            json_raise_error(vm, "Expecting ',' delimiter", js->doc, js->cp_pos);
            return CVM_UNBOUND;
        }
    }
    if (use_pairs) {
        CvmValue args[1] = { pairs };
        CvmValue r = cvm_call_value(vm, js->sc->object_pairs_hook, args, 1, NULL);
        cvm_decref(vm, pairs);
        return r;
    }
    if (js->sc->object_hook != CVM_UNBOUND && js->sc->object_hook != CVM_NONE) {
        CvmValue args[1] = { dict };
        CvmValue r = cvm_call_value(vm, js->sc->object_hook, args, 1, NULL);
        cvm_decref(vm, dict);
        return r;
    }
    return dict;
}

static CvmValue json_parse_array(JScan *js) {
    CvmVM *vm = js->vm;
    js->byte_pos++; /* [ */
    js->cp_pos++;
    CvmList *lst = cvm_list_new(vm, 0);
    js_skip_ws(js);
    if (js_peek(js) == ']') {
        js->byte_pos++;
        js->cp_pos++;
        return cvm_from_obj((void *)lst);
    }
    for (;;) {
        CvmValue val = json_parse_value(js);
        if (val == CVM_UNBOUND) {
            cvm_decref(vm, cvm_from_obj((void *)lst));
            return CVM_UNBOUND;
        }
        cvm_list_append(vm, lst, val);
        cvm_decref(vm, val);
        js_skip_ws(js);
        int c = js_peek(js);
        if (c == ',') {
            uint32_t comma_cp = js->cp_pos;
            js->byte_pos++;
            js->cp_pos++;
            js_skip_ws(js);
            if (js_peek(js) == ']') {
                cvm_decref(vm, cvm_from_obj((void *)lst));
                json_raise_error(vm, "Illegal trailing comma before end of array",
                                 js->doc, comma_cp);
                return CVM_UNBOUND;
            }
            continue;
        }
        if (c == ']') {
            js->byte_pos++;
            js->cp_pos++;
            break;
        }
        cvm_decref(vm, cvm_from_obj((void *)lst));
        json_raise_error(vm, "Expecting ',' delimiter", js->doc, js->cp_pos);
        return CVM_UNBOUND;
    }
    return cvm_from_obj((void *)lst);
}

static CvmValue json_parse_constant(JScan *js, const char *lit, double dv) {
    CvmVM *vm = js->vm;
    if (!js_expect_lit(js, lit)) {
        json_raise_error(vm, "Expecting value", js->doc, js->cp_pos);
        return CVM_UNBOUND;
    }
    if (js->sc->parse_constant != CVM_UNBOUND && js->sc->parse_constant != CVM_NONE) {
        CvmValue name = cvm_string_new(vm, lit, (uint32_t)strlen(lit));
        CvmValue args[1] = { name };
        CvmValue r = cvm_call_value(vm, js->sc->parse_constant, args, 1, NULL);
        cvm_decref(vm, name);
        return r;
    }
    return cvm_float_new(vm, dv);
}

static CvmValue json_parse_value(JScan *js) {
    CvmVM *vm = js->vm;
    if (js->depth > 1000) {
        cvm_set_exception(vm, "RecursionError", "maximum recursion depth exceeded while decoding JSON");
        return CVM_UNBOUND;
    }
    js_skip_ws(js);
    int c = js_peek(js);
    if (c < 0) {
        json_raise_error(vm, "Expecting value", js->doc, js->cp_pos);
        return CVM_UNBOUND;
    }
    switch (c) {
    case '{': {
        js->depth++;
        CvmValue r = json_parse_object(js);
        js->depth--;
        return r;
    }
    case '[': {
        js->depth++;
        CvmValue r = json_parse_array(js);
        js->depth--;
        return r;
    }
    case '"':
        return json_parse_string(js, js->sc->strict);
    case 't':
        if (js_expect_lit(js, "true")) return CVM_TRUE;
        break;
    case 'f':
        if (js_expect_lit(js, "false")) return CVM_FALSE;
        break;
    case 'n':
        if (js_expect_lit(js, "null")) return CVM_NONE;
        break;
    case 'N':
        return json_parse_constant(js, "NaN", NAN);
    case 'I':
        return json_parse_constant(js, "Infinity", INFINITY);
    case '-':
        if (js->byte_pos + 1 < js->len && js->s[js->byte_pos + 1] == 'I') {
            return json_parse_constant(js, "-Infinity", -INFINITY);
        }
        return json_parse_number(js);
    default:
        if ((c >= '0' && c <= '9')) {
            return json_parse_number(js);
        }
        break;
    }
    json_raise_error(vm, "Expecting value", js->doc, js->cp_pos);
    return CVM_UNBOUND;
}

/* ---------------- module-level string codecs ---------------- */

/* Emit a JSON string literal (with quotes and escapes) into b. */
static void jb_put_json_string(JBuf *b, const char *p, uint32_t len, bool ascii_only) {
    /* Clean-ASCII fast path: when no byte needs escaping, emit the
     * whole string with one bulk copy instead of per-codepoint
     * decode/append steps. Bytes >= 0x80 (and 0x7F under ascii_only)
     * disqualify, matching the escape rules of the loop below. */
    {
        bool clean = true;
        uint32_t ci = 0;
        const uint8_t *pu = (const uint8_t *)p;
        while (ci + 8U <= len) {
            uint64_t w;
            memcpy(&w, pu + ci, 8);
            if ((w & 0x8080808080808080ULL) != 0) { clean = false; break; }
            if ((((w - 0x2020202020202020ULL) & ~w) & 0x8080808080808080ULL) != 0) { clean = false; break; }
            {
                uint64_t x = w ^ 0x2222222222222222ULL;
                if (((x - 0x0101010101010101ULL) & ~x & 0x8080808080808080ULL) != 0) { clean = false; break; }
                x = w ^ 0x5C5C5C5C5C5C5C5CULL;
                if (((x - 0x0101010101010101ULL) & ~x & 0x8080808080808080ULL) != 0) { clean = false; break; }
                if (ascii_only) {
                    x = w ^ 0x7F7F7F7F7F7F7F7FULL;
                    if (((x - 0x0101010101010101ULL) & ~x & 0x8080808080808080ULL) != 0) { clean = false; break; }
                }
            }
            ci += 8U;
        }
        if (clean) {
            for (; ci < len; ci++) {
                unsigned char c = pu[ci];
                if (c < 0x20 || c == '"' || c == '\\' || c >= 0x80 || (ascii_only && c == 0x7F)) {
                    clean = false;
                    break;
                }
            }
        }
        if (clean) {
            jb_putc(b, '"');
            jb_putn(b, p, len);
            jb_putc(b, '"');
            return;
        }
    }
    jb_putc(b, '"');
    uint32_t i = 0;
    while (i < len) {
        uint32_t adv = 0;
        uint32_t cp = utf8_decode(p + i, len - i, &adv);
        switch (cp) {
        case '"': jb_puts(b, "\\\""); break;
        case '\\': jb_puts(b, "\\\\"); break;
        case '\n': jb_puts(b, "\\n"); break;
        case '\r': jb_puts(b, "\\r"); break;
        case '\t': jb_puts(b, "\\t"); break;
        case '\b': jb_puts(b, "\\b"); break;
        case '\f': jb_puts(b, "\\f"); break;
        default:
            if (cp < 0x20 || (ascii_only && (cp < 0x20 || cp == 0x7F || cp >= 0x80))) {
                if (cp < 0x10000) {
                    char esc[8];
                    snprintf(esc, sizeof(esc), "\\u%04x", (unsigned)cp);
                    jb_puts(b, esc);
                } else {
                    char esc[16];
                    uint32_t v = cp - 0x10000;
                    snprintf(esc, sizeof(esc), "\\u%04x\\u%04x",
                             (unsigned)(0xD800 + (v >> 10)), (unsigned)(0xDC00 + (v & 0x3FF)));
                    jb_puts(b, esc);
                }
            } else {
                jb_putn(b, p + i, adv);
            }
            break;
        }
        i += adv;
    }
    jb_putc(b, '"');
}

static CvmValue json_encode_basestring_impl(CvmVM *vm, const CvmValue *args, uint32_t argc, bool ascii_only) {
    (void)argc;
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (argc < 1 || !cvm_str_view(args[0], tmp, &p, &len)) {
        cvm_set_exception(vm, "TypeError", "expected a string");
        return CVM_UNBOUND;
    }
    JBuf b;
    jb_init(&b);
    jb_put_json_string(&b, p, len, ascii_only);
    CvmValue res = cvm_string_new(vm, b.data, (uint32_t)b.len);
    jb_dispose(&b);
    return res;
}

static CvmValue json_fn_encode_basestring(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return json_encode_basestring_impl(vm, args, argc, false);
}

static CvmValue json_fn_encode_basestring_ascii(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return json_encode_basestring_impl(vm, args, argc, true);
}

static CvmValue json_fn_scanstring(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "scanstring() takes at least 2 arguments");
        return CVM_UNBOUND;
    }
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (!cvm_str_view(args[0], tmp, &p, &len)) {
        cvm_set_exception(vm, "TypeError", "expected a string");
        return CVM_UNBOUND;
    }
    int64_t end = 0;
    if (!cvm_val_as_i64(args[1], &end) || end < 0) {
        cvm_set_exception(vm, "TypeError", "end must be a non-negative integer");
        return CVM_UNBOUND;
    }
    bool strict = true;
    if (argc >= 3) {
        strict = !(args[2] == CVM_FALSE || args[2] == CVM_NONE);
    }
    /* Convert the CPython character index `end` to a byte offset. */
    uint32_t byte_pos = 0;
    uint32_t cp = 0;
    while (byte_pos < len && (int64_t)cp < end) {
        uint32_t adv = 0;
        (void)utf8_decode(p + byte_pos, len - byte_pos, &adv);
        byte_pos += adv;
        cp++;
    }
    /* CPython scanstring: `end` is the index just past the opening quote
     * (content starts there), matching Lib/json callers that consume it. */
    JScan js;
    js.s = p;
    js.len = len;
    js.byte_pos = byte_pos;
    js.cp_pos = (uint32_t)end;
    js.doc = args[0];
    js.sc = NULL;
    js.vm = vm;
    js.depth = 0;
    uint32_t start_cp = (end > 0) ? (uint32_t)end - 1 : 0;
    CvmValue val = json_parse_string_content(&js, strict, start_cp);
    if (val == CVM_UNBOUND) return CVM_UNBOUND;
    CvmTuple *t = cvm_tuple_new(vm, 2);
    t->items[0] = val;
    t->items[1] = cvm_from_smi((int64_t)js.cp_pos);
    return cvm_from_obj((void *)t);
}

/* ---------------- object allocation helpers ---------------- */

static void *json_gc_new(CvmVM *vm, size_t obj_size, uint8_t kind) {
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, sizeof(CvmGCHead) + obj_size, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    void *obj = (void *)cvm_gc_to_obj(gc);
    memset(obj, 0, obj_size);
    cvm_hdr_init((CvmObjHeader *)obj, kind, 0, cls, 0);
    cvm_gc_track(vm, (CvmObjHeader *)obj);
    return obj;
}

static CvmType *json_make_type(CvmVM *vm, const char *name) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    cvm_incref(cvm_from_obj(vm->type_object));
    bases->items[0] = cvm_from_obj(vm->type_object);
    CvmType *t = cvm_type_new(vm, nv, bases, NULL, vm->type_type, 0);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    return t;
}

static void json_ensure_types(CvmVM *vm) {
    if (vm->type_json_scanner == NULL) {
        vm->type_json_scanner = json_make_type(vm, "JSONScanner");
    }
    if (vm->type_json_encoder == NULL) {
        vm->type_json_encoder = json_make_type(vm, "JSONEncoder");
    }
}

static CvmValue json_getattr_or(CvmVM *vm, CvmValue obj, const char *name, CvmValue fallback) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmValue v = cvm_getattr(vm, obj, k);
    cvm_decref(vm, k);
    if (v == CVM_UNBOUND) {
        cvm_clear_exception(vm);
        cvm_incref(fallback);
        return fallback;
    }
    return v;
}

static bool json_truthy(CvmValue v) {
    return !(v == CVM_FALSE || v == CVM_NONE || v == CVM_UNBOUND);
}

/* ---------------- scanner callable ---------------- */

CvmValue cvm_json_scanner_call(CvmVM *vm, CvmJsonScanner *sc, const CvmValue *args, uint32_t argc) {
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "scanner() takes at least 2 arguments");
        return CVM_UNBOUND;
    }
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (!cvm_str_view(args[0], tmp, &p, &len)) {
        cvm_set_exception(vm, "TypeError", "expected a string");
        return CVM_UNBOUND;
    }
    int64_t idx = 0;
    if (!cvm_val_as_i64(args[1], &idx) || idx < 0) {
        cvm_set_exception(vm, "TypeError", "index must be a non-negative integer");
        return CVM_UNBOUND;
    }
    uint32_t byte_pos = 0;
    uint32_t cp = 0;
    while (byte_pos < len && (int64_t)cp < idx) {
        uint32_t adv = 0;
        (void)utf8_decode(p + byte_pos, len - byte_pos, &adv);
        byte_pos += adv;
        cp++;
    }
    JScan js;
    js.s = p;
    js.len = len;
    js.byte_pos = byte_pos;
    js.cp_pos = (uint32_t)idx;
    js.doc = args[0];
    js.sc = sc;
    js.vm = vm;
    js.depth = 0;
    CvmValue val = json_parse_value(&js);
    if (val == CVM_UNBOUND) return CVM_UNBOUND;
    CvmTuple *t = cvm_tuple_new(vm, 2);
    t->items[0] = val;
    t->items[1] = cvm_from_smi((int64_t)js.cp_pos);
    return cvm_from_obj((void *)t);
}

static CvmValue json_fn_make_scanner(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "make_scanner() takes exactly one argument");
        return CVM_UNBOUND;
    }
    json_ensure_types(vm);
    CvmJsonScanner *sc = (CvmJsonScanner *)json_gc_new(vm, sizeof(CvmJsonScanner), CVM_OBJ_JSON_SCANNER);
    CvmValue ctx = args[0];
    cvm_incref(ctx);
    sc->context = ctx;
    sc->object_hook = json_getattr_or(vm, ctx, "object_hook", CVM_NONE);
    sc->object_pairs_hook = json_getattr_or(vm, ctx, "object_pairs_hook", CVM_NONE);
    sc->parse_int = json_getattr_or(vm, ctx, "parse_int", CVM_NONE);
    sc->parse_float = json_getattr_or(vm, ctx, "parse_float", CVM_NONE);
    sc->parse_constant = json_getattr_or(vm, ctx, "parse_constant", CVM_NONE);
    sc->memo = json_getattr_or(vm, ctx, "memo", CVM_NONE);
    CvmValue strict = json_getattr_or(vm, ctx, "strict", CVM_TRUE);
    sc->strict = json_truthy(strict);
    cvm_decref(vm, strict);
    if (sc->memo == CVM_NONE) {
        sc->memo = cvm_from_obj((void *)cvm_dict_new(vm, 16));
    }
    return cvm_from_obj((void *)sc);
}

/* ---------------- encoder ---------------- */

static const char *json_kind_type_name(CvmValue v) {
    if (!cvm_is_obj(v)) return "object";
    switch ((CvmObjKind)cvm_as_obj(v)->kind) {
    case CVM_OBJ_TUPLE: return "tuple";
    case CVM_OBJ_LIST: return "list";
    case CVM_OBJ_DICT: return "dict";
    case CVM_OBJ_SET: return "set";
    case CVM_OBJ_FROZENSET: return "frozenset";
    case CVM_OBJ_BYTES: return "bytes";
    case CVM_OBJ_BYTEARRAY: return "bytearray";
    case CVM_OBJ_SLICE: return "slice";
    case CVM_OBJ_INSTANCE: {
        const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(v);
        if (inst->type != NULL && inst->type->name != CVM_UNBOUND) {
            char ttmp[8];
            const char *tp = NULL;
            uint32_t tl = 0;
            static char buf[64];
            if (cvm_str_view(inst->type->name, ttmp, &tp, &tl)) {
                if (tl >= sizeof(buf)) tl = sizeof(buf) - 1;
                memcpy(buf, tp, tl);
                buf[tl] = '\0';
                return buf;
            }
        }
        return "object";
    }
    default: return "object";
    }
}

typedef struct {
    CvmVM *vm;
    CvmJsonEncoder *enc;
    const void **active;
    size_t active_len;
    size_t active_cap;
    int depth;
} EncCtx;

static bool enc_active_contains(EncCtx *c, const void *p) {
    for (size_t i = 0; i < c->active_len; i++) {
        if (c->active[i] == p) return true;
    }
    return false;
}

static void enc_active_push(EncCtx *c, const void *p) {
    if (c->active_len == c->active_cap) {
        size_t ncap = c->active_cap ? c->active_cap * 2 : 16;
        const void **nd = (const void **)realloc(c->active, ncap * sizeof(void *));
        if (!nd) abort();
        c->active = nd;
        c->active_cap = ncap;
    }
    c->active[c->active_len++] = p;
}

static bool enc_append_strval(EncCtx *c, JBuf *b, CvmValue v) {
    CvmVM *vm = c->vm;
    CvmValue args[1] = { v };
    CvmValue r = cvm_call_value(vm, c->enc->encoder_fn, args, 1, NULL);
    if (r == CVM_UNBOUND) return false;
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (cvm_str_view(r, tmp, &p, &len)) {
        jb_putn(b, p, len);
    }
    cvm_decref(vm, r);
    return true;
}

static bool enc_is_intlike(CvmValue v, CvmValue *base_out) {
    if (cvm_is_smi(v) || v == CVM_TRUE || v == CVM_FALSE) { *base_out = v; return true; }
    if (cvm_is_obj(v)) {
        uint8_t k = cvm_as_obj(v)->kind;
        if (k == CVM_OBJ_INT64 || k == CVM_OBJ_BIGINT) { *base_out = v; return true; }
        if (k == CVM_OBJ_INSTANCE) {
            const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(v);
            if (inst->base_val != CVM_UNBOUND) return enc_is_intlike(inst->base_val, base_out);
        }
    }
    return false;
}

static bool enc_is_floatlike(CvmValue v, CvmValue *base_out) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_FLOAT) { *base_out = v; return true; }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(v);
        if (inst->base_val != CVM_UNBOUND) return enc_is_floatlike(inst->base_val, base_out);
    }
    return false;
}

static bool enc_encode(EncCtx *c, JBuf *b, CvmValue v, int level);

static bool enc_append_indent(EncCtx *c, JBuf *b, int level) {
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (!cvm_str_view(c->enc->indent, tmp, &p, &len)) return false;
    for (int i = 0; i < level; i++) {
        jb_putn(b, p, len);
    }
    return true;
}

static bool enc_encode_seq(EncCtx *c, JBuf *b, CvmValue v, int level, const CvmValue *items, uint32_t n) {
    CvmVM *vm = c->vm;
    if (n == 0) {
        jb_puts(b, "[]");
        return true;
    }
    void *ptr = (void *)cvm_as_obj(v);
    if (c->enc->check_circular && enc_active_contains(c, ptr)) {
        cvm_set_exception(vm, "ValueError", "Circular reference detected");
        return false;
    }
    enc_active_push(c, ptr);
    jb_putc(b, '[');
    bool indented = (c->enc->indent != CVM_NONE);
    for (uint32_t i = 0; i < n; i++) {
        if (i > 0) {
            char stmp[8];
            const char *sp = NULL;
            uint32_t sl = 0;
            if (cvm_str_view(c->enc->item_sep, stmp, &sp, &sl)) jb_putn(b, sp, sl);
        }
        if (indented) {
            jb_putc(b, '\n');
            if (!enc_append_indent(c, b, level + 1)) { c->active_len--; return false; }
        }
        cvm_incref(items[i]);
        bool ok = enc_encode(c, b, items[i], level + 1);
        cvm_decref(vm, items[i]);
        if (!ok) { c->active_len--; return false; }
    }
    if (indented) {
        jb_putc(b, '\n');
        if (!enc_append_indent(c, b, level)) { c->active_len--; return false; }
    }
    jb_putc(b, ']');
    c->active_len--;
    return true;
}

typedef struct {
    CvmValue key;
    CvmValue val;
    CvmValue display; /* owned string form of key */
} EncEntry;

static int enc_entry_cmp(const void *a, const void *b) {
    const EncEntry *x = (const EncEntry *)a;
    const EncEntry *y = (const EncEntry *)b;
    char tx[8], ty[8];
    const char *px = NULL, *py = NULL;
    uint32_t lx = 0, ly = 0;
    cvm_str_view(x->display, tx, &px, &lx);
    cvm_str_view(y->display, ty, &py, &ly);
    uint32_t m = lx < ly ? lx : ly;
    int r = m ? memcmp(px, py, m) : 0;
    if (r != 0) return r;
    return (lx > ly) - (lx < ly);
}

/* Convert a dict key to its JSON display string (owned). Returns UNBOUND on
 * unsupported type (exception set unless *skip). */
static CvmValue enc_key_display(CvmVM *vm, CvmValue key, bool *skip_out) {
    *skip_out = false;
    if (key == CVM_NONE) return cvm_string_new(vm, "null", 4);
    if (key == CVM_TRUE) return cvm_string_new(vm, "true", 4);
    if (key == CVM_FALSE) return cvm_string_new(vm, "false", 5);
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (cvm_str_view(key, tmp, &p, &len)) {
        cvm_incref(key);
        return key;
    }
    CvmValue base = CVM_UNBOUND;
    if (enc_is_intlike(key, &base)) {
        return cvm_val_to_str(vm, base);
    }
    if (enc_is_floatlike(key, &base)) {
        double d = ((const CvmFloat *)cvm_as_obj(base))->val;
        if (isnan(d)) return cvm_string_new(vm, "NaN", 3);
        if (isinf(d)) return cvm_string_new(vm, d > 0 ? "Infinity" : "-Infinity", d > 0 ? 8 : 9);
        return cvm_val_to_repr(vm, base);
    }
    if (base == CVM_UNBOUND) {
        /* not intlike/floatlike */
    }
    return CVM_UNBOUND;
}

static bool enc_encode_dict(EncCtx *c, JBuf *b, CvmValue v, int level) {
    CvmVM *vm = c->vm;
    CvmDict *d = (CvmDict *)cvm_as_obj(v);
    uint32_t n = cvm_dict_nentries(d);
    if (n == 0) {
        jb_puts(b, "{}");
        return true;
    }
    void *ptr = (void *)cvm_as_obj(v);
    if (c->enc->check_circular && enc_active_contains(c, ptr)) {
        cvm_set_exception(vm, "ValueError", "Circular reference detected");
        return false;
    }
    EncEntry *entries = (EncEntry *)calloc(n, sizeof(EncEntry));
    if (!entries) abort();
    uint32_t m = 0;
    bool ok = true;
    for (uint32_t idx = 0; idx < n; idx++) {
        CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
        if (!cvm_dict_entry_at_idx(d, idx, &k, &val)) continue;
        bool skip = false;
        CvmValue disp = enc_key_display(vm, k, &skip);
        if (disp == CVM_UNBOUND) {
            if (c->enc->skipkeys) continue;
            char buf[256];
            snprintf(buf, sizeof(buf),
                     "keys must be str, int, float, bool or None, not %s",
                     json_kind_type_name(k));
            cvm_set_exception(vm, "TypeError", buf);
            ok = false;
            break;
        }
        cvm_incref(k);
        cvm_incref(val);
        entries[m].key = k;
        entries[m].val = val;
        entries[m].display = disp;
        m++;
    }
    if (ok && m == 0) {
        jb_puts(b, "{}");
        free(entries);
        return true;
    }
    if (ok && c->enc->sort_keys && m > 1) {
        qsort(entries, m, sizeof(EncEntry), enc_entry_cmp);
    }
    if (ok) {
        enc_active_push(c, ptr);
        jb_putc(b, '{');
        bool indented = (c->enc->indent != CVM_NONE);
        for (uint32_t i = 0; i < m; i++) {
            if (i > 0) {
                char stmp[8];
                const char *sp = NULL;
                uint32_t sl = 0;
                if (cvm_str_view(c->enc->item_sep, stmp, &sp, &sl)) jb_putn(b, sp, sl);
                if (indented) jb_putc(b, '\n');
            } else if (indented) {
                jb_putc(b, '\n');
            }
            if (indented && !enc_append_indent(c, b, level + 1)) { ok = false; break; }
            if (!enc_append_strval(c, b, entries[i].display)) { ok = false; break; }
            {
                char stmp[8];
                const char *sp = NULL;
                uint32_t sl = 0;
                if (cvm_str_view(c->enc->key_sep, stmp, &sp, &sl)) jb_putn(b, sp, sl);
            }
            if (!enc_encode(c, b, entries[i].val, level + 1)) { ok = false; break; }
        }
        if (ok && indented) {
            jb_putc(b, '\n');
            ok = enc_append_indent(c, b, level);
        }
        if (ok) jb_putc(b, '}');
        c->active_len--;
    }
    for (uint32_t i = 0; i < m; i++) {
        cvm_decref(vm, entries[i].key);
        cvm_decref(vm, entries[i].val);
        cvm_decref(vm, entries[i].display);
    }
    free(entries);
    return ok;
}

static bool enc_encode(EncCtx *c, JBuf *b, CvmValue v, int level) {
    CvmVM *vm = c->vm;
    if (c->depth > 1000) {
        cvm_set_exception(vm, "RecursionError", "maximum recursion depth exceeded while encoding JSON");
        return false;
    }
    if (v == CVM_NONE) { jb_puts(b, "null"); return true; }
    if (v == CVM_TRUE) { jb_puts(b, "true"); return true; }
    if (v == CVM_FALSE) { jb_puts(b, "false"); return true; }
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (cvm_str_view(v, tmp, &p, &len)) {
        return enc_append_strval(c, b, v);
    }
    CvmValue base = CVM_UNBOUND;
    if (enc_is_intlike(v, &base)) {
        CvmValue s = cvm_val_to_str(vm, base);
        if (s == CVM_UNBOUND) return false;
        char t2[8];
        const char *p2 = NULL;
        uint32_t l2 = 0;
        if (cvm_str_view(s, t2, &p2, &l2)) jb_putn(b, p2, l2);
        cvm_decref(vm, s);
        return true;
    }
    if (enc_is_floatlike(v, &base)) {
        double d = ((const CvmFloat *)cvm_as_obj(base))->val;
        if (isnan(d) || isinf(d)) {
            if (!c->enc->allow_nan) {
                CvmValue r = cvm_val_to_repr(vm, base);
                char rtmp[8];
                const char *rp = NULL;
                uint32_t rl = 0;
                char buf[160];
                const char *rstr = "nan";
                if (r != CVM_UNBOUND && cvm_str_view(r, rtmp, &rp, &rl)) {
                    if (rl >= sizeof(buf)) rl = sizeof(buf) - 1;
                    memcpy(buf, rp, rl);
                    buf[rl] = '\0';
                    rstr = buf;
                }
                char msg[256];
                snprintf(msg, sizeof(msg),
                         "Out of range float values are not JSON compliant: %s", rstr);
                cvm_set_exception(vm, "ValueError", msg);
                if (r != CVM_UNBOUND) cvm_decref(vm, r);
                return false;
            }
            jb_puts(b, isnan(d) ? "NaN" : (d > 0 ? "Infinity" : "-Infinity"));
            return true;
        }
        CvmValue r = cvm_val_to_repr(vm, base);
        if (r == CVM_UNBOUND) return false;
        char t2[8];
        const char *p2 = NULL;
        uint32_t l2 = 0;
        if (cvm_str_view(r, t2, &p2, &l2)) jb_putn(b, p2, l2);
        cvm_decref(vm, r);
        return true;
    }
    if (cvm_is_obj(v)) {
        uint8_t k = cvm_as_obj(v)->kind;
        if (k == CVM_OBJ_INSTANCE) {
            const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(v);
            CvmType *it = inst->type;
            if (it != NULL && (cvm_type_is_subclass(it, vm->type_dict) ||
                               cvm_type_is_subclass(it, vm->type_list) ||
                               cvm_type_is_subclass(it, vm->type_tuple) ||
                               cvm_type_is_subclass(it, vm->type_str))) {
                CvmValue bv = inst->base_val;
                if (bv != CVM_UNBOUND && cvm_is_obj(bv)) {
                    cvm_incref(bv);
                    bool ok = enc_encode(c, b, bv, level);
                    cvm_decref(vm, bv);
                    return ok;
                }
            }
        }
        c->depth++;
        bool ok;
        if (k == CVM_OBJ_LIST) {
            CvmList *lst = (CvmList *)cvm_as_obj(v);
            cvm_incref(v);
            ok = enc_encode_seq(c, b, v, level, lst->items, lst->len);
            cvm_decref(vm, v);
        } else if (k == CVM_OBJ_TUPLE) {
            CvmTuple *t = (CvmTuple *)cvm_as_obj(v);
            cvm_incref(v);
            ok = enc_encode_seq(c, b, v, level, t->items, t->len);
            cvm_decref(vm, v);
        } else if (k == CVM_OBJ_DICT) {
            cvm_incref(v);
            ok = enc_encode_dict(c, b, v, level);
            cvm_decref(vm, v);
        } else {
            CvmValue args[1] = { v };
            CvmValue r = cvm_call_value(vm, c->enc->default_fn, args, 1, NULL);
            if (r == CVM_UNBOUND) {
                ok = false;
            } else {
                ok = enc_encode(c, b, r, level);
                cvm_decref(vm, r);
            }
        }
        c->depth--;
        return ok;
    }
    cvm_set_exception(vm, "TypeError", "Object of type object is not JSON serializable");
    return false;
}

/* ---- flat-container fast encoder (exact types only) ---- */

static bool enc_exact_str_view(CvmValue v, char tmp[8], const char **p_out, uint32_t *len_out) {
    if (cvm_is_sstr(v)) return cvm_str_view(v, tmp, p_out, len_out);
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_STRING) {
        return cvm_str_view(v, tmp, p_out, len_out);
    }
    return false;
}

static bool enc_flat_encode(EncCtx *c, JBuf *b, CvmValue v, int level, bool ascii_only) {
    CvmVM *vm = c->vm;
    (void)level;
    if (c->depth > 1000) {
        cvm_set_exception(vm, "RecursionError", "maximum recursion depth exceeded while encoding JSON");
        return false;
    }
    if (v == CVM_NONE) { jb_puts(b, "null"); return true; }
    if (v == CVM_TRUE) { jb_puts(b, "true"); return true; }
    if (v == CVM_FALSE) { jb_puts(b, "false"); return true; }
    {
        char tmp[8];
        const char *p = NULL;
        uint32_t len = 0;
        if (enc_exact_str_view(v, tmp, &p, &len)) {
            jb_put_json_string(b, p, len, ascii_only);
            return true;
        }
    }
    if (cvm_is_smi(v)) {
        int64_t n = cvm_as_smi(v);
        char buf[24];
        uint32_t pos = (uint32_t)sizeof(buf);
        uint64_t mag = (n < 0) ? (uint64_t)(-(n + 1)) + 1U : (uint64_t)n;
        do {
            buf[--pos] = (char)('0' + (mag % 10U));
            mag /= 10U;
        } while (mag != 0);
        if (n < 0) buf[--pos] = '-';
        jb_putn(b, buf + pos, (uint32_t)sizeof(buf) - pos);
        return true;
    }
    if (cvm_is_obj(v)) {
        uint8_t k = cvm_as_obj(v)->kind;
        if (k == CVM_OBJ_INSTANCE) {
            const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(v);
            CvmType *it = inst->type;
            if (it != NULL && (cvm_type_is_subclass(it, vm->type_dict) ||
                               cvm_type_is_subclass(it, vm->type_list) ||
                               cvm_type_is_subclass(it, vm->type_tuple) ||
                               cvm_type_is_subclass(it, vm->type_str))) {
                CvmValue bv = inst->base_val;
                if (bv != CVM_UNBOUND && cvm_is_obj(bv)) {
                    return enc_flat_encode(c, b, bv, level + 1, ascii_only);
                }
            }
        }
        if (k == CVM_OBJ_FLOAT) {
            double d = ((const CvmFloat *)cvm_as_obj(v))->val;
            if (isnan(d) || isinf(d)) {
                if (!c->enc->allow_nan) return enc_encode(c, b, v, level);
                jb_puts(b, isnan(d) ? "NaN" : (d > 0 ? "Infinity" : "-Infinity"));
                return true;
            }
            CvmValue r = cvm_val_to_repr(vm, v);
            if (r == CVM_UNBOUND) return false;
            char tmp[8];
            const char *p = NULL;
            uint32_t len = 0;
            if (cvm_str_view(r, tmp, &p, &len)) jb_putn(b, p, len);
            cvm_decref(vm, r);
            return true;
        }
        if (k == CVM_OBJ_LIST || k == CVM_OBJ_TUPLE) {
            const CvmValue *items;
            uint32_t n;
            if (k == CVM_OBJ_LIST) {
                CvmList *lst = (CvmList *)cvm_as_obj(v);
                items = lst->items;
                n = lst->len;
            } else {
                CvmTuple *t = (CvmTuple *)cvm_as_obj(v);
                items = t->items;
                n = t->len;
            }
            if (n == 0) { jb_puts(b, "[]"); return true; }
            void *ptr = (void *)cvm_as_obj(v);
            if (c->enc->check_circular && enc_active_contains(c, ptr)) {
                cvm_set_exception(vm, "ValueError", "Circular reference detected");
                return false;
            }
            cvm_incref(v);
            c->depth++;
            enc_active_push(c, ptr);
            jb_putc(b, '[');
            bool ok = true;
            for (uint32_t i = 0; i < n; i++) {
                if (i > 0) {
                    char stmp[8];
                    const char *sp = NULL;
                    uint32_t sl = 0;
                    if (cvm_str_view(c->enc->item_sep, stmp, &sp, &sl)) jb_putn(b, sp, sl);
                }
                cvm_incref(items[i]);
                ok = enc_flat_encode(c, b, items[i], level + 1, ascii_only);
                cvm_decref(vm, items[i]);
                if (!ok) break;
            }
            if (ok) jb_putc(b, ']');
            c->active_len--;
            c->depth--;
            cvm_decref(vm, v);
            return ok;
        }
        if (k == CVM_OBJ_DICT) {
            CvmDict *d = (CvmDict *)cvm_as_obj(v);
            uint32_t n = cvm_dict_nentries(d);
            if (n == 0) { jb_puts(b, "{}"); return true; }
            if (n > 16U) return enc_encode(c, b, v, level);
            void *ptr = (void *)cvm_as_obj(v);
            if (c->enc->check_circular && enc_active_contains(c, ptr)) {
                cvm_set_exception(vm, "ValueError", "Circular reference detected");
                return false;
            }
            /* Snapshot pairs (bounded stack buffer) after an exact-str key
             * pre-scan; any inexact key sends the whole dict generic. */
            CvmValue snap_k[16];
            CvmValue snap_v[16];
            uint32_t m = 0;
            bool exact_keys = true;
            for (uint32_t idx = 0; idx < n; idx++) {
                CvmValue kk = CVM_UNBOUND, vv = CVM_UNBOUND;
                if (!cvm_dict_entry_at_idx(d, idx, &kk, &vv)) continue;
                char tmp[8];
                const char *p = NULL;
                uint32_t len = 0;
                if (!enc_exact_str_view(kk, tmp, &p, &len)) { exact_keys = false; break; }
                cvm_incref(kk);
                cvm_incref(vv);
                snap_k[m] = kk;
                snap_v[m] = vv;
                m++;
            }
            if (!exact_keys) {
                for (uint32_t i = 0; i < m; i++) {
                    cvm_decref(vm, snap_k[i]);
                    cvm_decref(vm, snap_v[i]);
                }
                return enc_encode(c, b, v, level);
            }
            if (m == 0) { jb_puts(b, "{}"); return true; }
            cvm_incref(v);
            c->depth++;
            enc_active_push(c, ptr);
            jb_putc(b, '{');
            bool ok = true;
            for (uint32_t i = 0; i < m; i++) {
                if (i > 0) {
                    char stmp[8];
                    const char *sp = NULL;
                    uint32_t sl = 0;
                    if (cvm_str_view(c->enc->item_sep, stmp, &sp, &sl)) jb_putn(b, sp, sl);
                }
                {
                    char tmp[8];
                    const char *p = NULL;
                    uint32_t len = 0;
                    enc_exact_str_view(snap_k[i], tmp, &p, &len);
                    jb_put_json_string(b, p, len, ascii_only);
                }
                {
                    char stmp[8];
                    const char *sp = NULL;
                    uint32_t sl = 0;
                    if (cvm_str_view(c->enc->key_sep, stmp, &sp, &sl)) jb_putn(b, sp, sl);
                }
                ok = enc_flat_encode(c, b, snap_v[i], level + 1, ascii_only);
                if (!ok) break;
            }
            if (ok) jb_putc(b, '}');
            c->active_len--;
            c->depth--;
            cvm_decref(vm, v);
            for (uint32_t i = 0; i < m; i++) {
                cvm_decref(vm, snap_k[i]);
                cvm_decref(vm, snap_v[i]);
            }
            return ok;
        }
    }
    return enc_encode(c, b, v, level);
}

CvmValue cvm_json_encoder_call(CvmVM *vm, CvmJsonEncoder *enc, const CvmValue *args, uint32_t argc) {
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "encoder() takes exactly one argument");
        return CVM_UNBOUND;
    }
    EncCtx ctx;
    ctx.vm = vm;
    ctx.enc = enc;
    ctx.active = NULL;
    ctx.active_len = 0;
    ctx.active_cap = 0;
    ctx.depth = 0;
    JBuf b;
    jb_init(&b);
    bool flat_ok = false;
    bool flat_ascii = false;
    if (!enc->skipkeys && !enc->sort_keys && enc->indent == CVM_NONE &&
        cvm_is_obj(enc->encoder_fn) &&
        cvm_as_obj(enc->encoder_fn)->kind == CVM_OBJ_BUILTIN_FN) {
        CvmNativeFn efn = ((CvmBuiltinFn *)cvm_as_obj(enc->encoder_fn))->fn;
        if (efn == json_fn_encode_basestring) {
            flat_ok = true;
        } else if (efn == json_fn_encode_basestring_ascii) {
            flat_ok = true;
            flat_ascii = true;
        }
    }
    bool ok = flat_ok ? enc_flat_encode(&ctx, &b, args[0], 0, flat_ascii)
                      : enc_encode(&ctx, &b, args[0], 0);
    free(ctx.active);
    if (!ok) {
        jb_dispose(&b);
        return CVM_UNBOUND;
    }
    CvmValue res = cvm_string_new(vm, b.data, (uint32_t)b.len);
    jb_dispose(&b);
    /* Return a 1-element list [res] matching CPython's _json.Encoder.__call__ contract,
     * so Lib/json/encoder.py skips list(chunks) char-by-char iteration and str.join
     * returns res directly with 0 copy. */
    CvmList *lst = cvm_list_new(vm, 1);
    cvm_list_append(vm, lst, res);
    cvm_decref(vm, res);
    return cvm_from_obj(lst);
}

static CvmValue json_fn_make_encoder(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 9) {
        cvm_set_exception(vm, "TypeError", "make_encoder() takes exactly 9 arguments");
        return CVM_UNBOUND;
    }
    json_ensure_types(vm);
    CvmJsonEncoder *e = (CvmJsonEncoder *)json_gc_new(vm, sizeof(CvmJsonEncoder), CVM_OBJ_JSON_ENCODER);
    e->check_circular = (args[0] != CVM_NONE && args[0] != CVM_UNBOUND);
    e->default_fn = args[1];
    e->encoder_fn = args[2];
    e->indent = args[3];
    e->key_sep = args[4];
    e->item_sep = args[5];
    e->sort_keys = json_truthy(args[6]);
    e->skipkeys = json_truthy(args[7]);
    e->allow_nan = json_truthy(args[8]);
    CvmValue vals[] = { e->default_fn, e->encoder_fn, e->indent, e->key_sep, e->item_sep };
    for (size_t i = 0; i < sizeof(vals) / sizeof(vals[0]); i++) {
        if (vals[i] != CVM_UNBOUND) cvm_incref(vals[i]);
    }
    return cvm_from_obj((void *)e);
}

/* ---------------- module registration ---------------- */

static void json_mod_set_fn(CvmVM *vm, CvmDict *d, const char *name, CvmNativeFn fn) {
    CvmValue kv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, kv);
    cvm_dict_set(vm, d, kv, cvm_from_obj((void *)bf));
    cvm_decref(vm, cvm_from_obj((void *)bf));
    cvm_decref(vm, kv);
}

CvmValue cvm_json_module_new(CvmVM *vm) {
    json_ensure_types(vm);
    CvmValue name = cvm_string_new(vm, "_json", 5);
    CvmModule *mod = cvm_module_new(vm, name);
    CvmDict *d = mod->dict;
    json_mod_set_fn(vm, d, "make_scanner", json_fn_make_scanner);
    json_mod_set_fn(vm, d, "make_encoder", json_fn_make_encoder);
    json_mod_set_fn(vm, d, "scanstring", json_fn_scanstring);
    json_mod_set_fn(vm, d, "encode_basestring", json_fn_encode_basestring);
    json_mod_set_fn(vm, d, "encode_basestring_ascii", json_fn_encode_basestring_ascii);
    cvm_decref(vm, name);
    return cvm_from_obj((void *)mod);
}
