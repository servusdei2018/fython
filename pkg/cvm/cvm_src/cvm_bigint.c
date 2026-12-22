//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdio.h>
#include <stdlib.h>

/* --- Sign-magnitude extraction & normalization --- */

bool cvm_is_int_like(CvmValue v) {
    if (cvm_is_smi(v) || v == CVM_FALSE || v == CVM_TRUE) {
        return true;
    }
    if (cvm_is_obj(v)) {
        uint8_t k = cvm_as_obj(v)->kind;
        if (k == CVM_OBJ_INT64 || k == CVM_OBJ_BIGINT) return true;
        if (k == CVM_OBJ_INSTANCE) {
            const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(v);
            return inst->base_val != CVM_UNBOUND && cvm_is_int_like(inst->base_val);
        }
    }
    return false;
}

typedef struct BigView {
    const uint32_t *limbs;
    uint32_t        len;
    bool            neg;
    uint32_t        inline_limbs[2];
} BigView;

static void big_view_from_val(CvmValue v, BigView *out) {
    if (cvm_is_smi(v)) {
        int64_t n = cvm_as_smi(v);
        if (n == 0) {
            out->limbs = out->inline_limbs;
            out->len = 0;
            out->neg = false;
            return;
        }
        uint64_t mag = (n < 0) ? (uint64_t)(-(n + 1)) + 1ULL : (uint64_t)n;
        out->neg = (n < 0);
        out->inline_limbs[0] = (uint32_t)mag;
        out->inline_limbs[1] = (uint32_t)(mag >> 32);
        out->len = (out->inline_limbs[1] != 0) ? 2U : 1U;
        out->limbs = out->inline_limbs;
        return;
    }
    if (v == CVM_FALSE) {
        out->limbs = out->inline_limbs;
        out->len = 0;
        out->neg = false;
        return;
    }
    if (v == CVM_TRUE) {
        out->inline_limbs[0] = 1U;
        out->limbs = out->inline_limbs;
        out->len = 1;
        out->neg = false;
        return;
    }
    const CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_INSTANCE) {
        const CvmInstance *inst = (const CvmInstance *)h;
        if (inst->base_val != CVM_UNBOUND) {
            big_view_from_val(inst->base_val, out);
            return;
        }
    }
    if (h->kind == CVM_OBJ_INT64) {
        int64_t n = ((const CvmInt64 *)h)->val;
        if (n == 0) {
            out->limbs = out->inline_limbs;
            out->len = 0;
            out->neg = false;
            return;
        }
        uint64_t mag = (n < 0) ? (uint64_t)(-(n + 1)) + 1ULL : (uint64_t)n;
        out->neg = (n < 0);
        out->inline_limbs[0] = (uint32_t)mag;
        out->inline_limbs[1] = (uint32_t)(mag >> 32);
        out->len = (out->inline_limbs[1] != 0) ? 2U : 1U;
        out->limbs = out->inline_limbs;
        return;
    }
    const CvmBigInt *bi = (const CvmBigInt *)h;
    out->limbs = bi->limbs;
    out->len = bi->len;
    out->neg = (bi->hdr.aux != 0);
}

static CvmValue bigint_normalize(CvmVM *vm, const uint32_t *limbs, uint32_t len, bool neg) {
    while (len > 0 && limbs[len - 1] == 0) {
        len--;
    }
    if (len == 0) {
        return cvm_from_smi(0);
    }
    if (len <= 2) {
        uint64_t mag = (uint64_t)limbs[0];
        if (len == 2) {
            mag |= ((uint64_t)limbs[1]) << 32;
        }
        if (!neg && mag <= (uint64_t)CVM_SMI_MAX) {
            return cvm_from_smi((int64_t)mag);
        }
        if (neg && mag <= (1ULL << 60)) {
            if (mag == (1ULL << 60)) {
                return cvm_from_smi(CVM_SMI_MIN);
            }
            return cvm_from_smi(-(int64_t)mag);
        }
    }
    size_t total = sizeof(CvmBigInt) + (size_t)len * sizeof(uint32_t);
    uint8_t cls = 0;
    CvmBigInt *bi = (CvmBigInt *)cvm_raw_alloc(&vm->alloc, total, &cls);
    cvm_hdr_init(&bi->hdr, CVM_OBJ_BIGINT, 0, cls, neg ? 1U : 0U);
    bi->len = len;
    memcpy(bi->limbs, limbs, (size_t)len * sizeof(uint32_t));
    return cvm_from_obj(bi);
}

__attribute__((noinline)) CvmValue cvm_bigint_from_i64(CvmVM *vm, int64_t n) {
    if (CVM_LIKELY(cvm_smi_fits(n))) {
        return cvm_from_smi(n);
    }
    bool neg = (n < 0);
    uint64_t mag = neg ? (uint64_t)(-(n + 1)) + 1ULL : (uint64_t)n;
    uint32_t limbs[2] = { (uint32_t)mag, (uint32_t)(mag >> 32) };
    uint32_t len = (limbs[1] != 0) ? 2U : 1U;
    return bigint_normalize(vm, limbs, len, neg);
}

CvmValue cvm_bigint_from_u64(CvmVM *vm, uint64_t n, bool neg) {
    if (n == 0) return cvm_from_smi(0);
    uint32_t limbs[2] = { (uint32_t)n, (uint32_t)(n >> 32) };
    uint32_t len = (limbs[1] != 0) ? 2U : 1U;
    return bigint_normalize(vm, limbs, len, neg);
}

bool cvm_bigint_to_i64(const CvmBigInt *bi, int64_t *out) {
    if (bi->len == 0) {
        *out = 0;
        return true;
    }
    if (bi->len > 2) {
        return false;
    }
    uint64_t mag = (uint64_t)bi->limbs[0];
    if (bi->len == 2) {
        mag |= ((uint64_t)bi->limbs[1]) << 32;
    }
    if (bi->hdr.aux == 0) {
        if (mag > (uint64_t)INT64_MAX) return false;
        *out = (int64_t)mag;
        return true;
    }
    if (mag > (1ULL << 63)) return false;
    if (mag == (1ULL << 63)) {
        *out = INT64_MIN;
        return true;
    }
    *out = -(int64_t)mag;
    return true;
}

double cvm_int_to_double(CvmValue v) {
    BigView bv;
    big_view_from_val(v, &bv);
    double d = 0.0;
    for (uint32_t i = bv.len; i > 0; i--) {
        d = d * 4294967296.0 + (double)bv.limbs[i - 1];
    }
    return bv.neg ? -d : d;
}

uint32_t cvm_bigint_hash(const CvmBigInt *bi) {
    int64_t iv = 0;
    if (cvm_bigint_to_i64(bi, &iv)) {
        return cvm_py_hash_i64_u32(iv);
    }
    const uint64_t mod = (1ULL << 61) - 1ULL;
    uint64_t h = 0;
    for (uint32_t i = bi->len; i > 0; i--) {
        h = (uint64_t)((((unsigned __int128)h << 32) + bi->limbs[i - 1]) % mod);
    }
    int64_t sh = (bi->hdr.aux != 0 && h != 0) ? -(int64_t)h : (int64_t)h;
    if (sh == -1) sh = -2;
    return (uint32_t)(uint64_t)sh;
}

/* --- Magnitude helpers --- */

static int mag_cmp(const uint32_t *a, uint32_t alen, const uint32_t *b, uint32_t blen) {
    if (alen != blen) return (alen > blen) ? 1 : -1;
    for (uint32_t i = alen; i > 0; i--) {
        if (a[i - 1] != b[i - 1]) {
            return (a[i - 1] > b[i - 1]) ? 1 : -1;
        }
    }
    return 0;
}

static uint32_t mag_add(const uint32_t *a, uint32_t alen,
                        const uint32_t *b, uint32_t blen,
                        uint32_t *out) {
    uint32_t maxl = (alen > blen) ? alen : blen;
    uint64_t carry = 0;
    for (uint32_t i = 0; i < maxl; i++) {
        uint64_t av = (i < alen) ? a[i] : 0;
        uint64_t bv = (i < blen) ? b[i] : 0;
        uint64_t sum = av + bv + carry;
        out[i] = (uint32_t)sum;
        carry = sum >> 32;
    }
    if (carry) {
        out[maxl++] = (uint32_t)carry;
    }
    return maxl;
}

/* Assumes |a| >= |b| */
static uint32_t mag_sub(const uint32_t *a, uint32_t alen,
                        const uint32_t *b, uint32_t blen,
                        uint32_t *out) {
    int64_t borrow = 0;
    for (uint32_t i = 0; i < alen; i++) {
        int64_t av = (int64_t)a[i];
        int64_t bv = (i < blen) ? (int64_t)b[i] : 0;
        int64_t diff = av - bv - borrow;
        if (diff < 0) {
            diff += (1LL << 32);
            borrow = 1;
        } else {
            borrow = 0;
        }
        out[i] = (uint32_t)diff;
    }
    uint32_t len = alen;
    while (len > 0 && out[len - 1] == 0) {
        len--;
    }
    return len;
}

static uint32_t mag_mul(const uint32_t *a, uint32_t alen,
                        const uint32_t *b, uint32_t blen,
                        uint32_t *out) {
    uint32_t total = alen + blen;
    memset(out, 0, (size_t)total * sizeof(uint32_t));
    for (uint32_t i = 0; i < alen; i++) {
        uint64_t av = a[i];
        uint64_t carry = 0;
        for (uint32_t j = 0; j < blen; j++) {
            uint64_t cur = (uint64_t)out[i + j] + av * (uint64_t)b[j] + carry;
            out[i + j] = (uint32_t)cur;
            carry = cur >> 32;
        }
        out[i + blen] += (uint32_t)carry;
    }
    while (total > 0 && out[total - 1] == 0) {
        total--;
    }
    return total;
}

/* Divide magnitude a[0..alen-1] by single 32-bit limb d (> 0). */
static uint32_t mag_divmod_u32(const uint32_t *a, uint32_t alen, uint32_t d,
                               uint32_t *q, uint32_t *out_rem) {
    uint64_t rem = 0;
    for (uint32_t i = alen; i > 0; i--) {
        uint64_t cur = (rem << 32) | a[i - 1];
        if (q != NULL) {
            q[i - 1] = (uint32_t)(cur / d);
        }
        rem = cur % d;
    }
    if (out_rem != NULL) {
        *out_rem = (uint32_t)rem;
    }
    uint32_t qlen = alen;
    if (q != NULL) {
        while (qlen > 0 && q[qlen - 1] == 0) qlen--;
    }
    return qlen;
}

/*
 * General unsigned division: a / b = q remainder r.
 * b must be non-zero (blen >= 1, b[blen-1] != 0).
 * q has space for alen limbs; r has space for blen limbs.
 */
static void mag_divmod(const uint32_t *a, uint32_t alen,
                       const uint32_t *b, uint32_t blen,
                       uint32_t *q, uint32_t *qlen_out,
                       uint32_t *r, uint32_t *rlen_out) {
    int c = mag_cmp(a, alen, b, blen);
    if (c < 0) {
        *qlen_out = 0;
        if (alen > 0) memcpy(r, a, (size_t)alen * sizeof(uint32_t));
        *rlen_out = alen;
        return;
    }
    if (c == 0) {
        q[0] = 1;
        *qlen_out = 1;
        *rlen_out = 0;
        return;
    }
    if (blen == 1) {
        uint32_t rem = 0;
        *qlen_out = mag_divmod_u32(a, alen, b[0], q, &rem);
        if (rem != 0) {
            r[0] = rem;
            *rlen_out = 1;
        } else {
            *rlen_out = 0;
        }
        return;
    }

    /* Knuth Algorithm D (base 2^32) */
    uint32_t n = blen;
    uint32_t m = alen - n;
    uint32_t shift = (uint32_t)__builtin_clz(b[n - 1]);

    uint32_t *vn = (uint32_t *)malloc((size_t)n * sizeof(uint32_t));
    uint32_t *un = (uint32_t *)malloc((size_t)(alen + 1) * sizeof(uint32_t));
    if (!vn || !un) abort();

    if (shift > 0) {
        for (uint32_t i = n - 1; i > 0; i--) {
            vn[i] = (b[i] << shift) | (b[i - 1] >> (32U - shift));
        }
        vn[0] = b[0] << shift;

        un[alen] = a[alen - 1] >> (32U - shift);
        for (uint32_t i = alen - 1; i > 0; i--) {
            un[i] = (a[i] << shift) | (a[i - 1] >> (32U - shift));
        }
        un[0] = a[0] << shift;
    } else {
        memcpy(vn, b, (size_t)n * sizeof(uint32_t));
        memcpy(un, a, (size_t)alen * sizeof(uint32_t));
        un[alen] = 0;
    }

    memset(q, 0, (size_t)(m + 1) * sizeof(uint32_t));

    for (int64_t j = (int64_t)m; j >= 0; j--) {
        uint64_t num = ((uint64_t)un[j + n] << 32) | (uint64_t)un[j + n - 1];
        uint64_t qhat = num / (uint64_t)vn[n - 1];
        uint64_t rhat = num % (uint64_t)vn[n - 1];
        while (qhat >= (1ULL << 32) ||
               qhat * (uint64_t)vn[n - 2] > ((rhat << 32) | (uint64_t)un[j + n - 2])) {
            qhat--;
            rhat += (uint64_t)vn[n - 1];
            if (rhat >= (1ULL << 32)) break;
        }

        /* Multiply and subtract: un[j..j+n] -= qhat * vn[0..n-1] */
        int64_t borrow = 0;
        for (uint32_t i = 0; i < n; i++) {
            uint64_t p = qhat * (uint64_t)vn[i];
            int64_t t = (int64_t)un[j + i] - (int64_t)(uint32_t)p - borrow;
            un[j + i] = (uint32_t)t;
            borrow = (int64_t)(p >> 32) - (t >> 32);
        }
        int64_t t = (int64_t)un[j + n] - borrow;
        un[j + n] = (uint32_t)t;

        q[j] = (uint32_t)qhat;
        if (t < 0) {
            /* Add back */
            q[j]--;
            uint64_t carry = 0;
            for (uint32_t i = 0; i < n; i++) {
                uint64_t s = (uint64_t)un[j + i] + (uint64_t)vn[i] + carry;
                un[j + i] = (uint32_t)s;
                carry = s >> 32;
            }
            un[j + n] += (uint32_t)carry;
        }
    }

    /* Unnormalize remainder */
    if (shift > 0) {
        for (uint32_t i = 0; i < n - 1; i++) {
            r[i] = (un[i] >> shift) | (un[i + 1] << (32U - shift));
        }
        r[n - 1] = un[n - 1] >> shift;
    } else {
        memcpy(r, un, (size_t)n * sizeof(uint32_t));
    }

    uint32_t qlen = m + 1;
    while (qlen > 0 && q[qlen - 1] == 0) qlen--;
    uint32_t rlen = n;
    while (rlen > 0 && r[rlen - 1] == 0) rlen--;

    *qlen_out = qlen;
    *rlen_out = rlen;

    free(vn);
    free(un);
}

/* --- Public Comparisons & Arithmetic --- */

int cvm_int_cmp(CvmValue a, CvmValue b) {
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        int64_t ia = cvm_as_smi(a), ib = cvm_as_smi(b);
        return (ia > ib) - (ia < ib);
    }
    BigView va, vb;
    big_view_from_val(a, &va);
    big_view_from_val(b, &vb);
    if (va.len == 0 && vb.len == 0) return 0;
    if (va.neg != vb.neg) {
        return va.neg ? -1 : 1;
    }
    int c = mag_cmp(va.limbs, va.len, vb.limbs, vb.len);
    return va.neg ? -c : c;
}

static CvmValue add_signed(CvmVM *vm, const BigView *va, const BigView *vb, bool b_neg) {
    if (va->len == 0) {
        return bigint_normalize(vm, vb->limbs, vb->len, b_neg);
    }
    if (vb->len == 0) {
        return bigint_normalize(vm, va->limbs, va->len, va->neg);
    }
    if (va->neg == b_neg) {
        uint32_t cap = ((va->len > vb->len) ? va->len : vb->len) + 1U;
        uint32_t stack_buf[16];
        uint32_t *out = (cap <= 16) ? stack_buf : (uint32_t *)malloc((size_t)cap * sizeof(uint32_t));
        if (!out) abort();
        uint32_t olen = mag_add(va->limbs, va->len, vb->limbs, vb->len, out);
        CvmValue res = bigint_normalize(vm, out, olen, va->neg);
        if (out != stack_buf) free(out);
        return res;
    }
    int c = mag_cmp(va->limbs, va->len, vb->limbs, vb->len);
    if (c == 0) {
        return cvm_from_smi(0);
    }
    if (c > 0) {
        uint32_t stack_buf[16];
        uint32_t *out = (va->len <= 16) ? stack_buf : (uint32_t *)malloc((size_t)va->len * sizeof(uint32_t));
        if (!out) abort();
        uint32_t olen = mag_sub(va->limbs, va->len, vb->limbs, vb->len, out);
        CvmValue res = bigint_normalize(vm, out, olen, va->neg);
        if (out != stack_buf) free(out);
        return res;
    }
    uint32_t stack_buf[16];
    uint32_t *out = (vb->len <= 16) ? stack_buf : (uint32_t *)malloc((size_t)vb->len * sizeof(uint32_t));
    if (!out) abort();
    uint32_t olen = mag_sub(vb->limbs, vb->len, va->limbs, va->len, out);
    CvmValue res = bigint_normalize(vm, out, olen, b_neg);
    if (out != stack_buf) free(out);
    return res;
}

CvmValue cvm_int_add(CvmVM *vm, CvmValue a, CvmValue b) {
    BigView va, vb;
    big_view_from_val(a, &va);
    big_view_from_val(b, &vb);
    return add_signed(vm, &va, &vb, vb.neg);
}

CvmValue cvm_int_sub(CvmVM *vm, CvmValue a, CvmValue b) {
    BigView va, vb;
    big_view_from_val(a, &va);
    big_view_from_val(b, &vb);
    return add_signed(vm, &va, &vb, !vb.neg);
}

CvmValue cvm_int_mul(CvmVM *vm, CvmValue a, CvmValue b) {
    BigView va, vb;
    big_view_from_val(a, &va);
    big_view_from_val(b, &vb);
    if (va.len == 0 || vb.len == 0) {
        return cvm_from_smi(0);
    }
    uint32_t cap = va.len + vb.len;
    uint32_t stack_buf[32];
    uint32_t *out = (cap <= 32) ? stack_buf : (uint32_t *)malloc((size_t)cap * sizeof(uint32_t));
    if (!out) abort();
    uint32_t olen = mag_mul(va.limbs, va.len, vb.limbs, vb.len, out);
    CvmValue res = bigint_normalize(vm, out, olen, va.neg != vb.neg);
    if (out != stack_buf) free(out);
    return res;
}

bool cvm_int_divmod(CvmVM *vm, CvmValue a, CvmValue b, CvmValue *out_q, CvmValue *out_r) {
    BigView va, vb;
    big_view_from_val(a, &va);
    big_view_from_val(b, &vb);
    if (vb.len == 0) {
        cvm_set_exception(vm, "ZeroDivisionError", "integer division or modulo by zero");
        return false;
    }
    if (va.len == 0) {
        *out_q = cvm_from_smi(0);
        *out_r = cvm_from_smi(0);
        return true;
    }

    uint32_t *q = (uint32_t *)malloc((size_t)(va.len + 1) * sizeof(uint32_t));
    uint32_t *r = (uint32_t *)malloc((size_t)(vb.len + 1) * sizeof(uint32_t));
    if (!q || !r) abort();
    uint32_t qlen = 0, rlen = 0;
    mag_divmod(va.limbs, va.len, vb.limbs, vb.len, q, &qlen, r, &rlen);

    bool diff_sign = (va.neg != vb.neg);
    if (diff_sign && rlen > 0) {
        /* Python floor division: q = -(q + 1), r = b_sign * (|b| - r) */
        uint32_t one = 1;
        uint32_t *q2 = (uint32_t *)malloc((size_t)(qlen + 2) * sizeof(uint32_t));
        uint32_t *r2 = (uint32_t *)malloc((size_t)(vb.len + 1) * sizeof(uint32_t));
        if (!q2 || !r2) abort();
        uint32_t q2len = mag_add(q, qlen, &one, 1, q2);
        uint32_t r2len = mag_sub(vb.limbs, vb.len, r, rlen, r2);
        *out_q = bigint_normalize(vm, q2, q2len, true);
        *out_r = bigint_normalize(vm, r2, r2len, vb.neg);
        free(q2);
        free(r2);
    } else {
        *out_q = bigint_normalize(vm, q, qlen, diff_sign);
        *out_r = bigint_normalize(vm, r, rlen, vb.neg);
    }
    free(q);
    free(r);
    return true;
}

CvmValue cvm_int_floordiv(CvmVM *vm, CvmValue a, CvmValue b) {
    CvmValue q = CVM_UNBOUND, r = CVM_UNBOUND;
    if (!cvm_int_divmod(vm, a, b, &q, &r)) {
        return CVM_UNBOUND;
    }
    cvm_decref(vm, r);
    return q;
}

CvmValue cvm_int_mod(CvmVM *vm, CvmValue a, CvmValue b) {
    CvmValue q = CVM_UNBOUND, r = CVM_UNBOUND;
    if (!cvm_int_divmod(vm, a, b, &q, &r)) {
        return CVM_UNBOUND;
    }
    cvm_decref(vm, q);
    return r;
}

CvmValue cvm_int_neg(CvmVM *vm, CvmValue a) {
    BigView va;
    big_view_from_val(a, &va);
    if (va.len == 0) return cvm_from_smi(0);
    return bigint_normalize(vm, va.limbs, va.len, !va.neg);
}

CvmValue cvm_int_abs(CvmVM *vm, CvmValue a) {
    BigView va;
    big_view_from_val(a, &va);
    if (va.len == 0) return cvm_from_smi(0);
    return bigint_normalize(vm, va.limbs, va.len, false);
}

CvmValue cvm_int_invert(CvmVM *vm, CvmValue a) {
    /* ~x == -(x + 1) */
    CvmValue p1 = cvm_int_add(vm, a, cvm_from_smi(1));
    CvmValue res = cvm_int_neg(vm, p1);
    cvm_decref(vm, p1);
    return res;
}

/* --- Bitwise shifts --- */

CvmValue cvm_int_lshift(CvmVM *vm, CvmValue a, CvmValue b) {
    int64_t shift = 0;
    if (!cvm_val_as_i64(b, &shift)) {
        cvm_set_exception(vm, "OverflowError", "shift count too large");
        return CVM_UNBOUND;
    }
    if (shift < 0) {
        cvm_set_exception(vm, "ValueError", "negative shift count");
        return CVM_UNBOUND;
    }
    BigView va;
    big_view_from_val(a, &va);
    if (va.len == 0 || shift == 0) {
        return bigint_normalize(vm, va.limbs, va.len, va.neg);
    }
    if (shift > (1LL << 26)) {
        cvm_set_exception(vm, "OverflowError", "shift count too large");
        return CVM_UNBOUND;
    }
    uint32_t word_shift = (uint32_t)(shift >> 5);
    uint32_t bit_shift = (uint32_t)(shift & 31);
    uint32_t out_len = va.len + word_shift + (bit_shift ? 1U : 0U);
    uint32_t *out = (uint32_t *)calloc(out_len, sizeof(uint32_t));
    if (!out) abort();
    if (bit_shift == 0) {
        memcpy(out + word_shift, va.limbs, (size_t)va.len * sizeof(uint32_t));
    } else {
        uint32_t carry = 0;
        for (uint32_t i = 0; i < va.len; i++) {
            uint32_t limb = va.limbs[i];
            out[i + word_shift] = (limb << bit_shift) | carry;
            carry = limb >> (32U - bit_shift);
        }
        if (carry) {
            out[va.len + word_shift] = carry;
        }
    }
    CvmValue res = bigint_normalize(vm, out, out_len, va.neg);
    free(out);
    return res;
}

CvmValue cvm_int_rshift(CvmVM *vm, CvmValue a, CvmValue b) {
    int64_t shift = 0;
    if (!cvm_val_as_i64(b, &shift)) {
        /* Huge positive shift -> 0 or -1 */
        BigView vb;
        big_view_from_val(b, &vb);
        if (vb.neg) {
            cvm_set_exception(vm, "ValueError", "negative shift count");
            return CVM_UNBOUND;
        }
        BigView va;
        big_view_from_val(a, &va);
        return cvm_from_smi(va.neg ? -1 : 0);
    }
    if (shift < 0) {
        cvm_set_exception(vm, "ValueError", "negative shift count");
        return CVM_UNBOUND;
    }
    BigView va;
    big_view_from_val(a, &va);
    if (va.len == 0 || shift == 0) {
        return bigint_normalize(vm, va.limbs, va.len, va.neg);
    }
    if (va.neg) {
        /* Python: (-x) >> k == ~((x - 1) >> k) */
        CvmValue inv = cvm_int_invert(vm, a);
        CvmValue shifted = cvm_int_rshift(vm, inv, b);
        cvm_decref(vm, inv);
        if (shifted == CVM_UNBOUND) return CVM_UNBOUND;
        CvmValue res = cvm_int_invert(vm, shifted);
        cvm_decref(vm, shifted);
        return res;
    }
    uint32_t word_shift = (uint32_t)(shift >> 5);
    uint32_t bit_shift = (uint32_t)(shift & 31);
    if (word_shift >= va.len) {
        return cvm_from_smi(0);
    }
    uint32_t out_len = va.len - word_shift;
    uint32_t *out = (uint32_t *)malloc((size_t)out_len * sizeof(uint32_t));
    if (!out) abort();
    if (bit_shift == 0) {
        memcpy(out, va.limbs + word_shift, (size_t)out_len * sizeof(uint32_t));
    } else {
        for (uint32_t i = 0; i < out_len; i++) {
            uint32_t lo = va.limbs[i + word_shift] >> bit_shift;
            uint32_t hi = (i + word_shift + 1 < va.len) ? (va.limbs[i + word_shift + 1] << (32U - bit_shift)) : 0U;
            out[i] = lo | hi;
        }
    }
    CvmValue res = bigint_normalize(vm, out, out_len, false);
    free(out);
    return res;
}

/* --- Bitwise &, |, ^ (infinite two's complement) --- */

static void to_twos_comp(const BigView *v, uint32_t *dst, uint32_t n) {
    if (!v->neg) {
        for (uint32_t i = 0; i < n; i++) {
            dst[i] = (i < v->len) ? v->limbs[i] : 0U;
        }
        return;
    }
    /* Two's complement of -mag: (~mag) + 1 */
    uint64_t carry = 1;
    for (uint32_t i = 0; i < n; i++) {
        uint32_t limb = (i < v->len) ? v->limbs[i] : 0U;
        uint64_t sum = (uint64_t)(~limb) + carry;
        dst[i] = (uint32_t)sum;
        carry = sum >> 32;
    }
}

static CvmValue from_twos_comp(CvmVM *vm, uint32_t *buf, uint32_t n, bool neg) {
    if (!neg) {
        return bigint_normalize(vm, buf, n, false);
    }
    /* Magnitude of negative two's complement: (~buf) + 1 */
    uint64_t carry = 1;
    for (uint32_t i = 0; i < n; i++) {
        uint64_t sum = (uint64_t)(~buf[i]) + carry;
        buf[i] = (uint32_t)sum;
        carry = sum >> 32;
    }
    if (carry) {
        uint32_t *ext = (uint32_t *)malloc((size_t)(n + 1) * sizeof(uint32_t));
        if (!ext) abort();
        memcpy(ext, buf, (size_t)n * sizeof(uint32_t));
        ext[n] = (uint32_t)carry;
        CvmValue res = bigint_normalize(vm, ext, n + 1, true);
        free(ext);
        return res;
    }
    return bigint_normalize(vm, buf, n, true);
}

static CvmValue bigint_bitwise(CvmVM *vm, CvmValue a, CvmValue b, int op) {
    BigView va, vb;
    big_view_from_val(a, &va);
    big_view_from_val(b, &vb);
    uint32_t n = (va.len > vb.len) ? va.len : vb.len;
    if (n == 0) n = 1;
    uint32_t *ta = (uint32_t *)malloc((size_t)n * sizeof(uint32_t));
    uint32_t *tb = (uint32_t *)malloc((size_t)n * sizeof(uint32_t));
    uint32_t *out = (uint32_t *)malloc((size_t)n * sizeof(uint32_t));
    if (!ta || !tb || !out) abort();

    to_twos_comp(&va, ta, n);
    to_twos_comp(&vb, tb, n);

    bool res_neg = false;
    if (op == 0) { /* AND */
        for (uint32_t i = 0; i < n; i++) out[i] = ta[i] & tb[i];
        res_neg = va.neg && vb.neg;
    } else if (op == 1) { /* OR */
        for (uint32_t i = 0; i < n; i++) out[i] = ta[i] | tb[i];
        res_neg = va.neg || vb.neg;
    } else { /* XOR */
        for (uint32_t i = 0; i < n; i++) out[i] = ta[i] ^ tb[i];
        res_neg = va.neg != vb.neg;
    }

    CvmValue res = from_twos_comp(vm, out, n, res_neg);
    free(ta);
    free(tb);
    free(out);
    return res;
}

CvmValue cvm_int_and(CvmVM *vm, CvmValue a, CvmValue b) { return bigint_bitwise(vm, a, b, 0); }
CvmValue cvm_int_or (CvmVM *vm, CvmValue a, CvmValue b) { return bigint_bitwise(vm, a, b, 1); }
CvmValue cvm_int_xor(CvmVM *vm, CvmValue a, CvmValue b) { return bigint_bitwise(vm, a, b, 2); }

/* --- pow(base, exp[, mod]) --- */

CvmValue cvm_int_pow(CvmVM *vm, CvmValue base, CvmValue exp, CvmValue mod) {
    BigView ve;
    big_view_from_val(exp, &ve);

    if (mod == CVM_NONE) {
        if (ve.neg) {
            double db = cvm_int_to_double(base);
            if (db == 0.0) {
                cvm_set_exception(vm, "ZeroDivisionError", "0.0 cannot be raised to a negative power");
                return CVM_UNBOUND;
            }
            /* Integer negative exponent: 1.0 / (db ** |exp|) */
            double r = 1.0;
            double cur = db;
            for (uint32_t wi = 0; wi < ve.len; wi++) {
                uint32_t word = ve.limbs[wi];
                uint32_t bits = (wi + 1 < ve.len) ? 32U : (32U - (uint32_t)__builtin_clz(word));
                for (uint32_t b = 0; b < bits; b++) {
                    if ((word >> b) & 1U) r *= cur;
                    if (wi + 1 < ve.len || b + 1 < bits) cur *= cur;
                }
            }
            return cvm_float_new(vm, 1.0 / r);
        }
        if (ve.len == 0) {
            return cvm_from_smi(1);
        }
        /* Fast path for 0, 1, -1 */
        if (cvm_int_cmp(base, cvm_from_smi(0)) == 0) return cvm_from_smi(0);
        if (cvm_int_cmp(base, cvm_from_smi(1)) == 0) return cvm_from_smi(1);
        if (cvm_int_cmp(base, cvm_from_smi(-1)) == 0) {
            return cvm_from_smi((ve.limbs[0] & 1U) ? -1 : 1);
        }

        CvmValue result = cvm_from_smi(1);
        CvmValue cur = base;
        cvm_incref(cur);
        for (uint32_t wi = 0; wi < ve.len; wi++) {
            uint32_t word = ve.limbs[wi];
            uint32_t bits = (wi + 1 < ve.len) ? 32U : (32U - (uint32_t)__builtin_clz(word));
            for (uint32_t b = 0; b < bits; b++) {
                if ((word >> b) & 1U) {
                    CvmValue nr = cvm_int_mul(vm, result, cur);
                    cvm_decref(vm, result);
                    result = nr;
                }
                if (wi + 1 < ve.len || b + 1 < bits) {
                    CvmValue nc = cvm_int_mul(vm, cur, cur);
                    cvm_decref(vm, cur);
                    cur = nc;
                }
            }
        }
        cvm_decref(vm, cur);
        return result;
    }

    /* 3-arg modular exponentiation pow(base, exp, mod) */
    BigView vm_v;
    big_view_from_val(mod, &vm_v);
    if (vm_v.len == 0) {
        cvm_set_exception(vm, "ValueError", "pow() 3rd argument cannot be 0");
        return CVM_UNBOUND;
    }
    if (ve.neg) {
        cvm_set_exception(vm, "ValueError", "negative exponent in 3-arg pow() not supported");
        return CVM_UNBOUND;
    }

    CvmValue abs_mod = cvm_int_abs(vm, mod);
    if (cvm_int_cmp(abs_mod, cvm_from_smi(1)) == 0) {
        cvm_decref(vm, abs_mod);
        return cvm_from_smi(0);
    }

    CvmValue cur = cvm_int_mod(vm, base, abs_mod);
    CvmValue result = cvm_from_smi(1);
    for (uint32_t wi = 0; wi < ve.len; wi++) {
        uint32_t word = ve.limbs[wi];
        uint32_t bits = (wi + 1 < ve.len) ? 32U : (32U - (uint32_t)__builtin_clz(word));
        for (uint32_t b = 0; b < bits; b++) {
            if ((word >> b) & 1U) {
                CvmValue p = cvm_int_mul(vm, result, cur);
                CvmValue nr = cvm_int_mod(vm, p, abs_mod);
                cvm_decref(vm, p);
                cvm_decref(vm, result);
                result = nr;
            }
            if (wi + 1 < ve.len || b + 1 < bits) {
                CvmValue sq = cvm_int_mul(vm, cur, cur);
                CvmValue nc = cvm_int_mod(vm, sq, abs_mod);
                cvm_decref(vm, sq);
                cvm_decref(vm, cur);
                cur = nc;
            }
        }
    }
    cvm_decref(vm, cur);
    cvm_decref(vm, abs_mod);

    if (vm_v.neg && cvm_int_cmp(result, cvm_from_smi(0)) != 0) {
        CvmValue adj = cvm_int_add(vm, result, mod);
        cvm_decref(vm, result);
        return adj;
    }
    return result;
}

/* --- String conversion --- */

CvmValue cvm_bigint_to_str(CvmVM *vm, CvmValue v, int base) {
    if (base != 2 && base != 8 && base != 10 && base != 16) {
        cvm_set_exception(vm, "ValueError", "unsupported base for bigint_to_str");
        return CVM_UNBOUND;
    }
    BigView bv;
    big_view_from_val(v, &bv);
    if (bv.len == 0) {
        if (base == 16) return cvm_string_new(vm, "0x0", 3);
        if (base == 8)  return cvm_string_new(vm, "0o0", 3);
        if (base == 2)  return cvm_string_new(vm, "0b0", 3);
        return cvm_string_new(vm, "0", 1);
    }

    static const char kDigits[] = "0123456789abcdef";

    if (base == 10) {
        /* Divide repeatedly by 10^9 for speed */
        uint32_t *tmp = (uint32_t *)malloc((size_t)bv.len * sizeof(uint32_t));
        if (!tmp) abort();
        memcpy(tmp, bv.limbs, (size_t)bv.len * sizeof(uint32_t));
        uint32_t tlen = bv.len;

        size_t max_chars = (size_t)bv.len * 10U + 4U;
        char *buf = (char *)malloc(max_chars);
        if (!buf) abort();
        size_t pos = 0;

        while (tlen > 0) {
            uint32_t rem = 0;
            tlen = mag_divmod_u32(tmp, tlen, 1000000000U, tmp, &rem);
            if (tlen > 0) {
                for (int k = 0; k < 9; k++) {
                    buf[pos++] = (char)('0' + (rem % 10U));
                    rem /= 10U;
                }
            } else {
                do {
                    buf[pos++] = (char)('0' + (rem % 10U));
                    rem /= 10U;
                } while (rem > 0);
            }
        }
        if (bv.neg) {
            buf[pos++] = '-';
        }
        /* Reverse */
        for (size_t i = 0; i < pos / 2; i++) {
            char c = buf[i];
            buf[i] = buf[pos - 1 - i];
            buf[pos - 1 - i] = c;
        }
        CvmValue res = cvm_string_new(vm, buf, (uint32_t)pos);
        free(buf);
        free(tmp);
        return res;
    }

    /* Power-of-two bases: 2, 8, 16 */
    uint32_t bits_per_digit = (base == 16) ? 4U : (base == 8 ? 3U : 1U);
    uint32_t mask = (1U << bits_per_digit) - 1U;
    size_t max_chars = (size_t)bv.len * 32U / bits_per_digit + 8U;
    char *buf = (char *)malloc(max_chars);
    if (!buf) abort();
    size_t pos = 0;

    uint32_t total_bits = (bv.len - 1U) * 32U + (32U - (uint32_t)__builtin_clz(bv.limbs[bv.len - 1]));
    for (uint32_t bit = 0; bit < total_bits; bit += bits_per_digit) {
        uint32_t wi = bit >> 5;
        uint32_t bi = bit & 31U;
        uint32_t val = (bv.limbs[wi] >> bi);
        if (bi + bits_per_digit > 32U && wi + 1 < bv.len) {
            val |= bv.limbs[wi + 1] << (32U - bi);
        }
        buf[pos++] = kDigits[val & mask];
    }
    if (base == 16) { buf[pos++] = 'x'; buf[pos++] = '0'; }
    else if (base == 8) { buf[pos++] = 'o'; buf[pos++] = '0'; }
    else { buf[pos++] = 'b'; buf[pos++] = '0'; }
    if (bv.neg) buf[pos++] = '-';

    for (size_t i = 0; i < pos / 2; i++) {
        char c = buf[i];
        buf[i] = buf[pos - 1 - i];
        buf[pos - 1 - i] = c;
    }
    CvmValue res = cvm_string_new(vm, buf, (uint32_t)pos);
    free(buf);
    return res;
}

static int digit_val(char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'z') return 10 + (c - 'a');
    if (c >= 'A' && c <= 'Z') return 10 + (c - 'A');
    return -1;
}

CvmValue cvm_bigint_from_str(CvmVM *vm, const char *s, uint32_t len, int base) {
    if (base != 0 && (base < 2 || base > 36)) {
        cvm_set_exception(vm, "ValueError", "int() base must be >= 2 and <= 36, or 0");
        return CVM_UNBOUND;
    }
    uint32_t i = 0;
    while (i < len && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r')) i++;
    while (len > i && (s[len - 1] == ' ' || s[len - 1] == '\t' || s[len - 1] == '\n' || s[len - 1] == '\r')) len--;
    if (i >= len) {
        cvm_set_exception(vm, "ValueError", "invalid literal for int()");
        return CVM_UNBOUND;
    }
    bool neg = false;
    if (s[i] == '-') { neg = true; i++; }
    else if (s[i] == '+') { i++; }

    if (base == 0) {
        if (i + 1 < len && s[i] == '0') {
            char p = s[i + 1];
            if (p == 'x' || p == 'X') { base = 16; i += 2; }
            else if (p == 'o' || p == 'O') { base = 8; i += 2; }
            else if (p == 'b' || p == 'B') { base = 2; i += 2; }
            else { base = 10; }
        } else {
            base = 10;
        }
    } else if (i + 1 < len && s[i] == '0') {
        char p = s[i + 1];
        if ((base == 16 && (p == 'x' || p == 'X')) ||
            (base == 8  && (p == 'o' || p == 'O')) ||
            (base == 2  && (p == 'b' || p == 'B'))) {
            i += 2;
        }
    }

    /* sys.set_int_max_str_digits enforcement for non-power-of-2 bases. */
    if (vm->int_max_str_digits > 0 && base != 2 && base != 8 && base != 16) {
        uint32_t ndigits = 0;
        for (uint32_t k = i; k < len; k++) {
            if (s[k] != '_') ndigits++;
        }
        if (ndigits > (uint32_t)vm->int_max_str_digits) {
            char msg[160];
            snprintf(msg, sizeof(msg),
                     "Exceeds the limit (%d digits) for integer string conversion; "
                     "use sys.set_int_max_str_digits() to increase the limit",
                     (int)vm->int_max_str_digits);
            cvm_set_exception(vm, "ValueError", msg);
            return CVM_UNBOUND;
        }
    }

    uint32_t cap = 4;
    uint32_t *limbs = (uint32_t *)calloc(cap, sizeof(uint32_t));
    if (!limbs) abort();
    uint32_t llen = 0;
    bool got_digit = false;

    for (; i < len; i++) {
        if (s[i] == '_') continue;
        int d = digit_val(s[i]);
        if (d < 0 || d >= base) {
            free(limbs);
            cvm_set_exception(vm, "ValueError", "invalid literal for int()");
            return CVM_UNBOUND;
        }
        got_digit = true;
        uint64_t carry = (uint64_t)d;
        for (uint32_t j = 0; j < llen; j++) {
            uint64_t cur = (uint64_t)limbs[j] * (uint64_t)base + carry;
            limbs[j] = (uint32_t)cur;
            carry = cur >> 32;
        }
        if (carry > 0) {
            if (llen == cap) {
                cap *= 2U;
                limbs = (uint32_t *)realloc(limbs, (size_t)cap * sizeof(uint32_t));
                if (!limbs) abort();
            }
            limbs[llen++] = (uint32_t)carry;
        }
    }
    if (!got_digit) {
        free(limbs);
        cvm_set_exception(vm, "ValueError", "invalid literal for int()");
        return CVM_UNBOUND;
    }
    CvmValue res = bigint_normalize(vm, limbs, llen, neg);
    free(limbs);
    return res;
}
