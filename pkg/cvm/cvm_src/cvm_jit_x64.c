//go:build cvm && cgo

#include "../cvm_vm.h"

#if defined(__x86_64__) && defined(__linux__)

/*
 * Compact register-allocating method/CFG JIT for x86_64 Linux.
 *
 * Emitted code lives in per-function W^X arenas (mmap RW, copy, mprotect RX).
 * Entry is reached only from cold interpreter paths; the hot dispatch
 * handlers are untouched. Live pinned values sit in callee-saved registers
 * (r12 = VM, r13 = locals base, r14 = fn, r15 = stub table, rbx = code,
 * rbp = one pinned SMI parameter local). Operand slots and non-pinned
 * locals stay canonical in the VM stack segment, so a guard miss hands the
 * interpreter a frame it can resume with no refcount repair: the shared
 * deopt trampoline stores pinned registers over their slots for every live
 * native level, restores the entry wrapper's stack pointer, and jumps into
 * the normal dispatch table at the recorded bytecode pc.
 */

#include <stdlib.h>
#include <time.h>
#include <unistd.h>
#include <sys/mman.h>

#if __STDC_HOSTED__
#include <stdio.h>
#include <string.h>
#endif

enum {
    JR_RAX = 0, JR_RCX = 1, JR_RDX = 2, JR_RBX = 3,
    JR_RSP = 4, JR_RBP = 5, JR_RSI = 6, JR_RDI = 7,
    JR_R8 = 8, JR_R9 = 9, JR_R10 = 10, JR_R11 = 11,
    JR_R12 = 12, JR_R13 = 13, JR_R14 = 14, JR_R15 = 15,
};

enum {
    CC_B = 2, CC_AE = 3, CC_E = 4, CC_NE = 5, CC_BE = 6, CC_A = 7,
    CC_L = 12, CC_GE = 13, CC_LE = 14, CC_G = 15,
};

enum {
    JIT_MAX_CODE = 256,
    JIT_BUDGET_BYTES = 48 * 1024,
    JIT_FRAME_BYTES = 80,
    JIT_CALL_THRESHOLD = 64,
    SIDE_RESUME = 0,
    SIDE_UNWIND = 1,
    SIDE_ENTER = 2,
};

/* ---------------------------------------------------------------- emitter */

typedef struct {
    uint8_t *buf;
    size_t   len;
    size_t   cap;
    int      err;
} Emit;

static void e8(Emit *e, uint8_t v) {
    if (e->len >= e->cap) { e->err = 1; return; }
    e->buf[e->len++] = v;
}
static void e32(Emit *e, uint32_t v) {
    e8(e, (uint8_t)v); e8(e, (uint8_t)(v >> 8)); e8(e, (uint8_t)(v >> 16)); e8(e, (uint8_t)(v >> 24));
}
static void e_rex(Emit *e, int w, int r, int x, int b) {
    uint8_t v = 0x40;
    if (w) v |= 8;
    if (r) v |= 4;
    if (x) v |= 2;
    if (b) v |= 1;
    if (v != 0x40) e8(e, v);
}

static void e_modrm(Emit *e, int mod, int reg, int rm) {
    e8(e, (uint8_t)(((mod & 3) << 6) | ((reg & 7) << 3) | (rm & 7)));
}

/* Choose mod/disp8/disp32 for [base + disp]. */
static int e_mod_for(int base, int32_t disp) {
    if (disp == 0 && (base & 7) != 5) return 0;
    if (disp >= -128 && disp <= 127) return 1;
    return 2;
}

static void e_sib_if_needed(Emit *e, int base) {
    if ((base & 7) == 4) e8(e, 0x24); /* scale 0, index none, base rsp/r12 */
}

static void e_disp(Emit *e, int mod, int32_t disp) {
    if (mod == 1) e8(e, (uint8_t)disp);
    else if (mod == 2) e32(e, (uint32_t)disp);
}

static void e_mov_rr(Emit *e, int d, int s) {
    e_rex(e, 1, s >> 3, 0, d >> 3);
    e8(e, 0x89);
    e_modrm(e, 3, s, d);
}

static void e_mov_ri32(Emit *e, int d, int32_t imm) { /* mov r64, sign-extended imm32 (C7 /0) */
    e_rex(e, 1, 0, 0, d >> 3);
    e8(e, 0xC7);
    e_modrm(e, 3, 0, d);
    e32(e, (uint32_t)imm);
}

static void e_load64(Emit *e, int d, int base, int32_t disp) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 1, d >> 3, 0, base >> 3);
    e8(e, 0x8B);
    e_modrm(e, mod, d, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_store64(Emit *e, int base, int32_t disp, int s) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 1, s >> 3, 0, base >> 3);
    e8(e, 0x89);
    e_modrm(e, mod, s, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_load32(Emit *e, int d, int base, int32_t disp) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, d >> 3, 0, base >> 3);
    e8(e, 0x8B);
    e_modrm(e, mod, d, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_store32(Emit *e, int base, int32_t disp, int s) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, s >> 3, 0, base >> 3);
    e8(e, 0x89);
    e_modrm(e, mod, s, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_load16zw(Emit *e, int d, int base, int32_t disp) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, d >> 3, 0, base >> 3);
    e8(e, 0x0F); e8(e, 0xB7);
    e_modrm(e, mod, d, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_loads16(Emit *e, int d, int base, int32_t disp) { /* movsx r64, word */
    int mod = e_mod_for(base, disp);
    e_rex(e, 1, d >> 3, 0, base >> 3);
    e8(e, 0x0F); e8(e, 0xBF);
    e_modrm(e, mod, d, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

/* [base + index*scale + disp] -> d (rm=4 selects the SIB byte) */
static void e_load64_idx(Emit *e, int d, int base, int idx, int scale_bits, int32_t disp) {
    static const uint8_t SC[4] = {0, 1, 2, 3};
    int mod = e_mod_for(base, disp);
    e_rex(e, 1, d >> 3, idx >> 3, base >> 3);
    e8(e, 0x8B);
    e_modrm(e, mod, d, 4);
    e8(e, (uint8_t)((SC[scale_bits] << 6) | ((idx & 7) << 3) | (base & 7)));
    e_disp(e, mod, disp);
}

static void e_store64_idx(Emit *e, int base, int idx, int scale_bits, int32_t disp, int s) {
    static const uint8_t SC[4] = {0, 1, 2, 3};
    int mod = e_mod_for(base, disp);
    e_rex(e, 1, s >> 3, idx >> 3, base >> 3);
    e8(e, 0x89);
    e_modrm(e, mod, s, 4);
    e8(e, (uint8_t)((SC[scale_bits] << 6) | ((idx & 7) << 3) | (base & 7)));
    e_disp(e, mod, disp);
}

static void e_lea(Emit *e, int d, int base, int32_t disp) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 1, d >> 3, 0, base >> 3);
    e8(e, 0x8D);
    e_modrm(e, mod, d, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_lea_idx(Emit *e, int d, int base, int idx, int scale_bits, int32_t disp) {
    static const uint8_t SC[4] = {0, 1, 2, 3};
    int mod = e_mod_for(base, disp);
    e_rex(e, 1, d >> 3, idx >> 3, base >> 3);
    e8(e, 0x8D);
    e_modrm(e, mod, d, 4);
    e8(e, (uint8_t)((SC[scale_bits] << 6) | ((idx & 7) << 3) | (base & 7)));
    e_disp(e, mod, disp);
}

/* ALU r/m64, r64 : opcodes add=0x01 or=0x09 and=0x21 sub=0x29 xor=0x31 cmp=0x39 */
static void e_alu_rr(Emit *e, uint8_t op, int d, int s) {
    e_rex(e, 1, s >> 3, 0, d >> 3);
    e8(e, op);
    e_modrm(e, 3, s, d);
}

/* ALU r64, imm32 : subfield n (add0 or1 and4 sub5 xor6 cmp7) */
static void e_alu_ri(Emit *e, int n, int d, int32_t imm) {
    if (imm >= -128 && imm <= 127) {
        e_rex(e, 1, 0, 0, d >> 3);
        e8(e, 0x83);
        e_modrm(e, 3, n, d);
        e8(e, (uint8_t)imm);
    } else {
        e_rex(e, 1, 0, 0, d >> 3);
        e8(e, 0x81);
        e_modrm(e, 3, n, d);
        e32(e, (uint32_t)imm);
    }
}

/* Test encoding (F7 /0), separate from the ALU-imm group. */
static void e_test_f7(Emit *e, int d, int32_t imm) {
    e_rex(e, 1, 0, 0, d >> 3);
    e8(e, 0xF7);
    e_modrm(e, 3, 0, d);
    e32(e, (uint32_t)imm);
}

static void e_cmp_ri(Emit *e, int d, int32_t imm) { e_alu_ri(e, 7, d, imm); }
static void e_add_ri(Emit *e, int d, int32_t imm) { e_alu_ri(e, 0, d, imm); }
static void e_sub_ri(Emit *e, int d, int32_t imm) { e_alu_ri(e, 5, d, imm); }
static void e_and_ri(Emit *e, int d, int32_t imm) { e_alu_ri(e, 4, d, imm); }

static void e_push(Emit *e, int r) {
    if (r >> 3) e8(e, 0x41);
    e8(e, (uint8_t)(0x50 + (r & 7)));
}
static void e_pop(Emit *e, int r) {
    if (r >> 3) e8(e, 0x41);
    e8(e, (uint8_t)(0x58 + (r & 7)));
}

static void e_imul_rr(Emit *e, int d, int s) { /* imul d, s */
    e_rex(e, 1, d >> 3, 0, s >> 3);
    e8(e, 0x0F); e8(e, 0xAF);
    e_modrm(e, 3, d, s);
}

static void e_imul_ri8(Emit *e, int d, int s, int8_t imm) { /* imul d, s, imm8 */
    e_rex(e, 1, d >> 3, 0, s >> 3);
    e8(e, 0x6B);
    e_modrm(e, 3, d, s);
    e8(e, (uint8_t)imm);
}

static void e_imul_ri32(Emit *e, int d, int s, int32_t imm) { /* imul d, s, imm32 */
    e_rex(e, 1, d >> 3, 0, s >> 3);
    e8(e, 0x69);
    e_modrm(e, 3, d, s);
    e32(e, (uint32_t)imm);
}

/* shift r64 by imm8: subfield shl=4 sar=7 */
static void e_shift_ri(Emit *e, int n, int d, uint8_t imm) {
    e_rex(e, 1, 0, 0, d >> 3);
    e8(e, 0xC1);
    e_modrm(e, 3, n, d);
    e8(e, imm);
}

/* shift r64 by cl: subfield shl=4 sar=7 */
static void e_shift_cl(Emit *e, int n, int d) {
    e_rex(e, 1, 0, 0, d >> 3);
    e8(e, 0xD3);
    e_modrm(e, 3, n, d);
}

static void e_setcc(Emit *e, int cc, int d) { /* setcc d(b) */
    e_rex(e, 0, 0, 0, d >> 3);
    e8(e, 0x0F); e8(e, (uint8_t)(0x90 + cc));
    e_modrm(e, 3, 0, d);
}

static void e_movzb(Emit *e, int d, int s) { /* movzbq d, s(b) */
    e_rex(e, 1, d >> 3, 0, s >> 3);
    e8(e, 0x0F); e8(e, 0xB6);
    e_modrm(e, 3, d, s);
}

static void e_call_mem(Emit *e, int base, int32_t disp) { /* call [base+disp] */
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, 0, 0, base >> 3);
    e8(e, 0xFF);
    e_modrm(e, mod, 2, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_cmp_mem8(Emit *e, int base, int32_t disp, uint8_t imm) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, 0, 0, base >> 3);
    e8(e, 0x80);
    e_modrm(e, mod, 7, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
    e8(e, imm);
}

static void e_dec_mem32(Emit *e, int base, int32_t disp) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, 0, 0, base >> 3);
    e8(e, 0xFF);
    e_modrm(e, mod, 1, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_inc_mem32(Emit *e, int base, int32_t disp) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, 0, 0, base >> 3);
    e8(e, 0xFF);
    e_modrm(e, mod, 0, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}



/* ------------------------------------------------------------ fixup state */

typedef struct {
    size_t disp_off;
    int32_t target; /* pc index, code_len = trampoline, -2 = entry_sysv at 0; kind1: label id */
    uint8_t kind;   /* 0 = pc label, 1 = local label */
} Fixup;

typedef struct {
    Emit    emit;
    Fixup  *fixups;
    size_t  nfix, fixcap;
    int32_t pc_off[JIT_MAX_CODE + 1]; /* code_len slot = trampoline */
    int32_t *label_off;
    size_t  nlabels, labelcap;
    int     err;
} Builder;

static int32_t b_new_label(Builder *b) {
    if (b->nlabels >= 4096) { b->err = 1; return 0; }
    if (b->nlabels >= b->labelcap) {
        size_t nc = b->labelcap ? b->labelcap * 2 : 64;
        int32_t *nb = (int32_t *)realloc(b->label_off, nc * sizeof(int32_t));
        if (!nb) { b->err = 1; return 0; }
        b->label_off = nb; b->labelcap = nc;
    }
    b->label_off[b->nlabels] = -1;
    return (int32_t)b->nlabels++;
}

static void b_bind(Builder *b, int32_t id) { b->label_off[id] = (int32_t)b->emit.len; }

static void b_fix(Builder *b, int32_t target, uint8_t kind) {
    if (b->nfix >= b->fixcap) {
        size_t nc = b->fixcap ? b->fixcap * 2 : 128;
        Fixup *nf = (Fixup *)realloc(b->fixups, nc * sizeof(Fixup));
        if (!nf) { b->err = 1; return; }
        b->fixups = nf; b->fixcap = nc;
    }
    b->fixups[b->nfix].disp_off = b->emit.len;
    b->fixups[b->nfix].target = target;
    b->fixups[b->nfix].kind = kind;
    b->nfix++;
    e32(&b->emit, 0);
}

static void b_jcc_pc(Builder *b, int cc, int32_t target) {
    e8(&b->emit, 0x0F); e8(&b->emit, (uint8_t)(0x80 + cc));
    b_fix(b, target, 0);
}
static void b_jcc_lab(Builder *b, int cc, int32_t id) {
    e8(&b->emit, 0x0F); e8(&b->emit, (uint8_t)(0x80 + cc));
    b_fix(b, id, 1);
}
static void b_jmp_pc(Builder *b, int32_t target) {
    e8(&b->emit, 0xE9);
    b_fix(b, target, 0);
}
static void b_jmp_lab(Builder *b, int32_t id) {
    e8(&b->emit, 0xE9);
    b_fix(b, id, 1);
}
static void b_call_entry(Builder *b) {
    e8(&b->emit, 0xE8);
    b_fix(b, -2, 0);
}

static int b_resolve(Builder *b, uint32_t code_len) {
    for (size_t i = 0; i < b->nfix; i++) {
        Fixup *f = &b->fixups[i];
        int32_t tgt;
        if (f->kind == 1) {
            tgt = (f->target >= 0 && (size_t)f->target < b->nlabels) ? b->label_off[f->target] : -1;
        } else if (f->target == -2) {
            tgt = 0;
        } else if (f->target >= 0 && f->target <= (int32_t)code_len) {
            tgt = b->pc_off[f->target];
        } else {
            tgt = -1;
        }
        if (tgt < 0) return -1;
        int32_t disp = tgt - (int32_t)(f->disp_off + 4);
        uint32_t dv = (uint32_t)disp;
        memcpy(b->emit.buf + f->disp_off, &dv, sizeof(dv));
    }
    return 0;
}

/* -------------------------------------------------------- compiler context */

typedef struct {
    CvmVM   *vm;
    CvmCodeObject *code;
    CvmJitCode *jit;
    Builder  b;
    int16_t *depth_before;
    CvmJitSideEntry *sides;
    size_t   nsides, sidecap;
    int16_t  pinned;  /* local index in rbp, or -1 */
    int16_t  pinned2; /* local index in r15, or -1 */
    int16_t  deref_cache[3]; /* freevar indices cached in frame slots, or -1 */
    uint32_t num_locals;
    int      align_mod; /* rsp % 16 at the current emission point */
} Ctx;

static int jit_is_pinned(const Ctx *c, uint32_t idx) {
    return (c->pinned >= 0 && idx == (uint32_t)c->pinned) ||
           (c->pinned2 >= 0 && idx == (uint32_t)c->pinned2);
}

static int32_t slot_disp(Ctx *c, int32_t operand_idx) {
    return (int32_t)((c->num_locals + (uint32_t)operand_idx) * 8u);
}

static uint32_t side_find_or_add(Ctx *c, uint32_t pc, uint16_t depth, uint16_t kind) {
    for (size_t i = 0; i < c->nsides; i++) {
        if (c->sides[i].pc == pc && c->sides[i].depth == depth && c->sides[i].kind == kind)
            return (uint32_t)i;
    }
    if (c->nsides >= c->sidecap) {
        size_t nc = c->sidecap ? c->sidecap * 2 : 32;
        CvmJitSideEntry *ns = (CvmJitSideEntry *)realloc(c->sides, nc * sizeof(CvmJitSideEntry));
        if (!ns) { c->b.err = 1; return 0; }
        c->sides = ns; c->sidecap = nc;
    }
    CvmJitSideEntry *s = &c->sides[c->nsides];
    s->pc = pc; s->depth = depth; s->kind = kind; s->pad = 0;
    return (uint32_t)c->nsides++;
}

static void emit_deopt(Ctx *c, uint32_t pc, uint16_t depth, uint16_t kind) {
    uint32_t idx = side_find_or_add(c, pc, depth, kind);
    e_mov_ri32(&c->b.emit, JR_RAX, (int32_t)idx);
    b_jmp_pc(&c->b, (int32_t)c->code->code_len); /* trampoline label */
}

/* Sync VM stack cursors before any C helper call. junk_top in rax. */
static void emit_sync_cursors(Ctx *c, int32_t operand_top_idx) {
    Emit *e = &c->b.emit;
    e_lea(e, JR_RAX, JR_R13, slot_disp(c, operand_top_idx));
    e_store64(e, JR_R12, (int32_t)offsetof(CvmVM, sp_cursor), JR_RAX);
    e_store64(e, JR_R12, (int32_t)offsetof(CvmVM, active_locals), JR_R13);
}

/* Call stub-table slot via the helpers base saved in frame slot 40;
 * SysV args already in rdi/rsi/rdx/rcx, rax is dead at every call site. */
static void emit_helper_call(Ctx *c, int32_t stub_off) {
    Emit *e = &c->b.emit;
    int adj = (c->align_mod == 8);
    e_load64(e, JR_RAX, JR_RSP, 40); /* helpers base, before alignment adjust */
    if (adj) { e_sub_ri(e, JR_RSP, 8); c->align_mod = 0; }
    e_call_mem(e, JR_RAX, stub_off);
    if (adj) { e_add_ri(e, JR_RSP, 8); c->align_mod = 8; }
}

/* Store pinned registers over their canonical local slots. */
static void emit_sync_pins(Ctx *c) {
    Emit *e = &c->b.emit;
    if (c->pinned >= 0) {
        e_store64(e, JR_R13, (int32_t)((uint32_t)c->pinned * 8u), JR_RBP);
    }
    if (c->pinned2 >= 0) {
        e_store64(e, JR_R13, (int32_t)((uint32_t)c->pinned2 * 8u), JR_R15);
    }
}

/* incref value in reg (preserved); clobbers rcx. */
static void emit_incref(Ctx *c, int r) {
    Emit *e = &c->b.emit;
    int32_t done = b_new_label(&c->b);
    e_mov_rr(e, JR_RCX, r);
    e_and_ri(e, JR_RCX, 7);
    e_cmp_ri(e, JR_RCX, 0);
    b_jcc_lab(&c->b, CC_NE, done);
    e_load32(e, JR_RCX, r, 0);
    e_test_f7(e, JR_RCX, (int32_t)CVM_OBJ_IMMORTAL);
    b_jcc_lab(&c->b, CC_NE, done); /* js == NE for sign test on ecx */
    e_add_ri(e, JR_RCX, 1);
    e_store32(e, r, 0, JR_RCX);
    b_bind(&c->b, done);
}

/* decref value in reg, inline when the count stays above zero, else via the
 * stub-table decref helper. Clobbers caller-saved regs on the helper limb;
 * the value register itself must be dead afterwards. */
static void emit_decref_or_call(Ctx *c, int r, int32_t operand_top_idx) {
    Emit *e = &c->b.emit;
    int32_t done = b_new_label(&c->b);
    int32_t use_helper = b_new_label(&c->b);
    e_mov_rr(e, JR_RCX, r);
    e_and_ri(e, JR_RCX, 7);
    e_cmp_ri(e, JR_RCX, 0);
    b_jcc_lab(&c->b, CC_NE, done);
    e_load32(e, JR_RCX, r, 0);
    e_test_f7(e, JR_RCX, (int32_t)CVM_OBJ_IMMORTAL);
    b_jcc_lab(&c->b, CC_NE, done);
    e_cmp_ri(e, JR_RCX, 1);
    b_jcc_lab(&c->b, CC_E, use_helper);
    e_add_ri(e, JR_RCX, -1);
    e_store32(e, r, 0, JR_RCX);
    b_jmp_lab(&c->b, done);
    b_bind(&c->b, use_helper);
    e_mov_rr(e, JR_RSI, r);
    e_mov_rr(e, JR_RDI, JR_R12);
    emit_sync_cursors(c, operand_top_idx);
    emit_helper_call(c, (int32_t)offsetof(CvmJitHelpers, decref));
    b_bind(&c->b, done);
}

/* Guard: value in rax must be SMI, else deopt at (pc, depth_before). */
static void emit_guard_smi(Ctx *c, int r, uint32_t pc, uint16_t depth) {
    Emit *e = &c->b.emit;
    int32_t ok = b_new_label(&c->b);
    e_mov_rr(e, JR_RCX, r);
    e_and_ri(e, JR_RCX, 7);
    e_cmp_ri(e, JR_RCX, (int32_t)CVM_TAG_SMI);
    b_jcc_lab(&c->b, CC_E, ok);
    emit_deopt(c, pc, depth, SIDE_RESUME);
    b_bind(&c->b, ok);
}

enum { CC_O = 0 };

/* SMI range check on tagged result in rax (clobbers rcx): the untagged
 * result shifted back left by 8*value must not overflow, i.e. the value
 * must lie in [SMI_MIN, SMI_MAX]. Deopts at (pc, depth) otherwise. */
/* Canonical-tag check on tagged result in rax (clobbers rcx): deopt unless
 * the value round-trips through untag/retag unchanged. Sound for bitwise
 * results, whose bits are exact (no arithmetic wrap ambiguity). */
static void emit_tag_check(Ctx *c, uint32_t pc, uint16_t depth) {
    Emit *e = &c->b.emit;
    int32_t ok = b_new_label(&c->b);
    e_mov_rr(e, JR_RCX, JR_RAX);
    e_shift_ri(e, 7, JR_RCX, 3); /* sar rcx, 3 */
    e_shift_ri(e, 4, JR_RCX, 3); /* shl rcx, 3 */
    e_alu_ri(e, 1, JR_RCX, 1);   /* or rcx, 1 */
    e_alu_rr(e, 0x39, JR_RAX, JR_RCX);
    b_jcc_lab(&c->b, CC_E, ok);
    emit_deopt(c, pc, depth, SIDE_RESUME);
    b_bind(&c->b, ok);
}

/* ------------------------------------------------------------ CFG analysis */

static int jit_eligible(const CvmCodeObject *code) {
    if (code->code == NULL || code->code_len < 2 || code->code_len > JIT_MAX_CODE) return 0;
    if (code->num_locals > 255 || code->num_params > 255 || code->max_stack > 255) return 0;
    if ((code->co_flags & (CVM_CO_GENERATOR | CVM_CO_COROUTINE | CVM_CO_ASYNC_GENERATOR)) != 0) return 0;
    if (code->cellvars_len != 0 || code->direct_capture_count != 0) return 0;
    if (code->exc_len != 0) return 0;
    if (code->varargs_idx >= 0 || code->varkw_idx >= 0 || code->kwonly_argcount != 0) return 0;
    return 1;
}

typedef struct {
    int32_t succ[2];
    int16_t succ_depth[2];
    int     nsucc;
    int     terminal;
} SuccInfo;

/* Successors (with operand depth at each) for one pc; -1 when the word is
 * outside the supported subset or its operands are malformed. */
static int op_succs(const CvmCodeObject *code, uint32_t pc, int16_t depth, SuccInfo *out) {
    uint32_t inst = code->code[pc];
    uint8_t op = cvm_decode_op(inst);
    uint16_t bx = cvm_decode_argBx(inst);
    uint32_t fall = pc + 1;
    memset(out, 0, sizeof(*out));
    out->nsucc = 1;
    out->succ[0] = (int32_t)fall;
    switch (op) {
    case CVM_OP_NOP:
        out->succ_depth[0] = depth;
        break;
    case CVM_OP_LOAD_CONST:
        if (bx >= code->consts_len) return -1;
        out->succ_depth[0] = depth + 1;
        break;
    case CVM_OP_LOAD_FAST:
        if (bx >= code->num_locals) return -1;
        out->succ_depth[0] = depth + 1;
        break;
    case CVM_OP_LOAD_FAST_2: {
        uint16_t r1 = cvm_decode_argB(inst), r2 = cvm_decode_argC(inst);
        if (r1 >= code->num_locals || r2 >= code->num_locals) return -1;
        out->succ_depth[0] = depth + 2;
        break;
    }
    case CVM_OP_LOAD_FAST_CONST: {
        uint16_t r1 = cvm_decode_argB(inst), ci = cvm_decode_argC(inst);
        if (r1 >= code->num_locals || ci >= code->consts_len) return -1;
        out->succ_depth[0] = depth + 2;
        break;
    }
    case CVM_OP_STORE_FAST:
        if (bx >= code->num_locals || depth < 1) return -1;
        out->succ_depth[0] = depth - 1;
        break;
    case CVM_OP_STORE_LOAD_FAST: {
        uint16_t dst = cvm_decode_argB(inst), src = cvm_decode_argC(inst);
        if (dst >= code->num_locals || src >= code->num_locals || depth < 1) return -1;
        out->succ_depth[0] = depth;
        break;
    }
    case CVM_OP_POP_LOAD_FAST:
        if (bx >= code->num_locals || depth < 1) return -1;
        out->succ_depth[0] = depth;
        break;
    case CVM_OP_POP_TOP:
        if (depth < 1) return -1;
        out->succ_depth[0] = depth - 1;
        break;
    case CVM_OP_LOAD_DEREF:
        if (bx >= code->freevars_len) return -1;
        out->succ_depth[0] = depth + 1;
        break;
    case CVM_OP_STORE_DEREF:
        if (bx >= code->freevars_len || depth < 1) return -1;
        out->succ_depth[0] = depth - 1;
        break;
    case CVM_OP_BINARY_ADD: case CVM_OP_BINARY_SUB: case CVM_OP_BINARY_MUL:
    case CVM_OP_BINARY_FLOOR_DIV: case CVM_OP_BINARY_MOD:
    case CVM_OP_BINARY_AND: case CVM_OP_BINARY_OR: case CVM_OP_BINARY_XOR:
    case CVM_OP_BINARY_LSHIFT: case CVM_OP_BINARY_RSHIFT:
        if (depth < 2) return -1;
        out->succ_depth[0] = depth - 1;
        break;
    case CVM_OP_COMPARE_OP:
        if (cvm_decode_argA(inst) > 9 || depth < 2) return -1;
        out->succ_depth[0] = depth - 1;
        break;
    case CVM_OP_COMPARE_JUMP_IF_FALSE:
    case CVM_OP_COMPARE_JUMP_IF_TRUE:
        if (depth < 2 || bx >= code->code_len) return -1;
        out->nsucc = 2;
        out->succ[1] = bx;
        out->succ_depth[0] = depth - 2;
        out->succ_depth[1] = depth - 2;
        break;
    case CVM_OP_CMP_CONST_JUMP_IF_FALSE:
    case CVM_OP_CMP_CONST_JUMP_IF_TRUE: {
        uint32_t tgt = pc + cvm_decode_argC(inst);
        if (depth < 1 || cvm_decode_argB(inst) >= code->consts_len || tgt >= code->code_len) return -1;
        out->nsucc = 2;
        out->succ[1] = (int32_t)tgt;
        out->succ_depth[0] = depth - 1;
        out->succ_depth[1] = depth - 1;
        break;
    }
    case CVM_OP_JUMP:
        if (bx >= code->code_len) return -1;
        out->nsucc = 1;
        out->succ[0] = bx;
        out->succ_depth[0] = depth;
        break;
    case CVM_OP_JUMP_IF_FALSE:
    case CVM_OP_JUMP_IF_TRUE:
        if (depth < 1 || bx >= code->code_len) return -1;
        out->nsucc = 2;
        out->succ[1] = bx;
        out->succ_depth[0] = depth - 1;
        out->succ_depth[1] = depth - 1;
        break;
    case CVM_OP_SETUP_RANGE:
        if (bx < 1 || bx > 3 || depth < (int16_t)bx) return -1;
        out->succ_depth[0] = depth + 1 - (int16_t)bx;
        break;
    case CVM_OP_FOR_ITER_RANGE:
        if (depth < 1 || cvm_decode_argA(inst) >= code->num_locals || bx >= code->code_len) return -1;
        out->nsucc = 2;
        out->succ[1] = bx;
        out->succ_depth[0] = depth;
        out->succ_depth[1] = depth - 1;
        break;
    case CVM_OP_BINARY_SUBSCR:
        if (depth < 2) return -1;
        out->succ_depth[0] = depth - 1;
        break;
    case CVM_OP_STORE_SUBSCR:
        if (depth < 3) return -1;
        out->succ_depth[0] = depth - 3;
        break;
    case CVM_OP_CALL:
    case CVM_OP_CALL_METHOD_PIC:
    case CVM_OP_CALL_METHOD_PIC_BUILTIN: {
        uint32_t argc = cvm_decode_argA(inst);
        if ((int32_t)argc + 1 > depth) return -1;
        out->succ_depth[0] = depth - (int16_t)argc;
        break;
    }
    case CVM_OP_LOAD_FAST_ATTR: {
        if (cvm_decode_argA(inst) >= code->num_locals) return -1;
        uint32_t next_pc = (pc + 1 < code->code_len &&
                            cvm_decode_op(code->code[pc + 1]) == CVM_OP_NOP)
                               ? (pc + 2)
                               : (pc + 1);
        out->succ[0] = (int32_t)next_pc;
        out->succ_depth[0] = depth + 1;
        break;
    }
    case CVM_OP_LOAD_GLOBAL_FAST: {
        if (cvm_decode_argB(inst) >= code->consts_len ||
            cvm_decode_argC(inst) >= code->num_locals) return -1;
        uint32_t next_pc = (pc + 1 < code->code_len &&
                            cvm_decode_op(code->code[pc + 1]) == CVM_OP_NOP)
                               ? (pc + 2)
                               : (pc + 1);
        out->succ[0] = (int32_t)next_pc;
        out->succ_depth[0] = depth + 2;
        break;
    }
    case CVM_OP_RETURN:
        if (depth < 1) return -1;
        out->nsucc = 0; out->terminal = 1;
        break;
    case CVM_OP_RETURN_CONST:
        if (bx >= code->consts_len) return -1;
        out->nsucc = 0; out->terminal = 1;
        break;
    case CVM_OP_RETURN_FAST:
        if (bx >= code->num_locals) return -1;
        out->nsucc = 0; out->terminal = 1;
        break;
    default:
        return -1;
    }
    if (!out->terminal) {
        if (out->succ[0] >= (int32_t)code->code_len) return -1;
        for (int i = 0; i < out->nsucc; i++) {
            if (out->succ_depth[i] < 0 || out->succ_depth[i] > (int16_t)code->max_stack) return -1;
        }
    }
    return 0;
}

static int jit_depth_analysis(Ctx *c) {
    uint32_t n = c->code->code_len;
    int16_t *depth = (int16_t *)malloc((n + 1) * sizeof(int16_t));
    if (!depth) return -1;
    uint8_t *is_jump_tgt = (uint8_t *)calloc(n + 1, sizeof(uint8_t));
    if (!is_jump_tgt) { free(depth); return -1; }
    for (uint32_t pc = 0; pc < n; pc++) {
        uint8_t op = cvm_decode_op(c->code->code[pc]);
        uint16_t bx = cvm_decode_argBx(c->code->code[pc]);
        if (op == CVM_OP_JUMP || op == CVM_OP_JUMP_IF_FALSE || op == CVM_OP_JUMP_IF_TRUE ||
            op == CVM_OP_COMPARE_JUMP_IF_FALSE || op == CVM_OP_COMPARE_JUMP_IF_TRUE ||
            op == CVM_OP_FOR_ITER_RANGE) {
            if (bx <= n) is_jump_tgt[bx] = 1;
        } else if (op == CVM_OP_CMP_CONST_JUMP_IF_FALSE || op == CVM_OP_CMP_CONST_JUMP_IF_TRUE) {
            uint32_t tgt = pc + cvm_decode_argC(c->code->code[pc]);
            if (tgt <= n) is_jump_tgt[tgt] = 1;
        }
    }
    for (uint32_t i = 0; i <= n; i++) depth[i] = -1;
    depth[0] = 0;
    int changed = 1;
    int rounds = 0;
    while (changed && rounds++ < 300) {
        changed = 0;
        for (uint32_t pc = 0; pc < n; pc++) {
            if (depth[pc] < 0) continue;
            uint8_t op = cvm_decode_op(c->code->code[pc]);
            if ((op == CVM_OP_LOAD_FAST_ATTR || op == CVM_OP_LOAD_GLOBAL_FAST) &&
                pc + 1 < n && cvm_decode_op(c->code->code[pc + 1]) == CVM_OP_NOP &&
                is_jump_tgt[pc + 1]) {
                free(is_jump_tgt);
                free(depth);
                return -1;
            }
            SuccInfo si;
            if (op_succs(c->code, pc, depth[pc], &si) != 0) {
                free(is_jump_tgt);
                free(depth);
                return -1;
            }
            for (int i = 0; i < si.nsucc; i++) {
                int32_t s = si.succ[i];
                if (depth[s] < 0) { depth[s] = si.succ_depth[i]; changed = 1; }
                else if (depth[s] != si.succ_depth[i]) {
                    free(is_jump_tgt);
                    free(depth);
                    return -1;
                }
            }
        }
    }
    free(is_jump_tgt);
    c->depth_before = depth;
    return 0;
}

static int16_t jit_choose_pinned(const CvmCodeObject *code) {
    uint32_t counts[256];
    memset(counts, 0, sizeof(counts));
    for (uint32_t pc = 0; pc < code->code_len; pc++) {
        uint32_t inst = code->code[pc];
        switch (cvm_decode_op(inst)) {
        case CVM_OP_LOAD_FAST: counts[cvm_decode_argBx(inst) & 0xFFu]++; break;
        case CVM_OP_LOAD_FAST_2:
            counts[cvm_decode_argB(inst)]++; counts[cvm_decode_argC(inst)]++; break;
        case CVM_OP_LOAD_FAST_CONST: counts[cvm_decode_argB(inst)]++; break;
        case CVM_OP_STORE_LOAD_FAST: counts[cvm_decode_argC(inst)]++; break;
        case CVM_OP_POP_LOAD_FAST: counts[cvm_decode_argBx(inst) & 0xFFu]++; break;
        case CVM_OP_RETURN_FAST: counts[cvm_decode_argBx(inst) & 0xFFu]++; break;
        default: break;
        }
    }
    int16_t best = -1;
    uint32_t bestn = 0;
    for (uint32_t i = 0; i < code->num_params && i < 256; i++) {
        if (counts[i] > bestn) { bestn = counts[i]; best = (int16_t)i; }
    }
    return best;
}

/* Second pinned slot: the first FOR_ITER_RANGE target that is not the
 * primary pinned local (loop counters stay in a register across the loop). */
/* Up to three freevars get their cell value cached in a frame slot at
 * entry: those never stored-to anywhere in this function, and only when
 * the entry value is a list/tuple (checked again at entry; anything else
 * caches the UNBOUND sentinel and falls back to a deopt). */
static void jit_choose_deref_cache(const CvmCodeObject *code, int16_t out[3]) {
    out[0] = out[1] = out[2] = -1;
    int nstored = 0;
    uint16_t stored[256];
    for (uint32_t pc = 0; pc < code->code_len; pc++) {
        uint32_t inst = code->code[pc];
        if (cvm_decode_op(inst) == CVM_OP_STORE_DEREF && nstored < 256) {
            stored[nstored++] = cvm_decode_argBx(inst);
        }
    }
    int n = 0;
    for (uint32_t pc = 0; pc < code->code_len && n < 3; pc++) {
        uint32_t inst = code->code[pc];
        if (cvm_decode_op(inst) != CVM_OP_LOAD_DEREF) continue;
        /* Only subscript-adjacent derefs: the container load feeding a
         * subscr within the next two words. */
        int near_subscr = 0;
        for (uint32_t q = pc + 1; q < pc + 3 && q < code->code_len; q++) {
            uint8_t qo = cvm_decode_op(code->code[q]);
            if (qo == CVM_OP_BINARY_SUBSCR || qo == CVM_OP_STORE_SUBSCR) near_subscr = 1;
        }
        if (!near_subscr) continue;
        uint16_t bx = cvm_decode_argBx(inst);
        int dup = 0, is_stored = 0;
        for (int i = 0; i < n; i++) if (out[i] == (int16_t)bx) dup = 1;
        for (int i = 0; i < nstored; i++) if (stored[i] == bx) is_stored = 1;
        if (!dup && !is_stored) out[n++] = (int16_t)bx;
    }
}

static int16_t jit_choose_pinned2(const CvmCodeObject *code, int16_t pinned1) {
    for (uint32_t pc = 0; pc < code->code_len; pc++) {
        if (cvm_decode_op(code->code[pc]) == CVM_OP_FOR_ITER_RANGE) {
            uint16_t tgt = cvm_decode_argA(code->code[pc]);
            if ((int16_t)tgt != pinned1) return (int16_t)tgt;
        }
    }
    return -1;
}

/* ------------------------------------------------------------- emission */

static void e_test_rr(Emit *e, int a, int b) { /* test a, b */
    e_rex(e, 1, b >> 3, 0, a >> 3);
    e8(e, 0x85);
    e_modrm(e, 3, b, a);
}

static void e_store8(Emit *e, int base, int32_t disp, int s) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, s >> 3, 0, base >> 3);
    e8(e, 0x88);
    e_modrm(e, mod, s, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_store_imm32_mem(Emit *e, int base, int32_t disp, int32_t imm) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, 0, 0, base >> 3);
    e8(e, 0xC7);
    e_modrm(e, mod, 0, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
    e32(e, (uint32_t)imm);
}

static void emit_load_slot(Ctx *c, int32_t idx, int r) {
    e_load64(&c->b.emit, r, JR_R13, slot_disp(c, idx));
}
static void emit_store_slot(Ctx *c, int32_t idx, int r) {
    e_store64(&c->b.emit, JR_R13, slot_disp(c, idx), r);
}

/* Load consts[cidx] into r (no incref; callers handle ownership). */
static void emit_load_const(Ctx *c, int r, uint32_t cidx) {
    Emit *e = &c->b.emit;
    CvmValue v = c->code->consts[cidx];
    if (!cvm_is_obj(v) && v <= 0x7FFFFFFFULL) {
        e_mov_ri32(e, r, (int32_t)v);
    } else {
        e_load64(e, JR_R10, JR_RBX, (int32_t)offsetof(CvmCodeObject, consts));
        e_load64(e, r, JR_R10, (int32_t)(cidx * 8u));
    }
}

/* Load locals[idx] into r with the interpreter's unbound check. */
static void emit_load_local(Ctx *c, int r, uint32_t idx, uint32_t pc, uint16_t depth) {
    Emit *e = &c->b.emit;
    if (c->pinned >= 0 && idx == (uint32_t)c->pinned) {
        e_mov_rr(e, r, JR_RBP);
        return;
    }
    if (c->pinned2 >= 0 && idx == (uint32_t)c->pinned2) {
        int32_t ok2 = b_new_label(&c->b);
        e_mov_rr(e, r, JR_R15);
        e_cmp_ri(e, r, (int32_t)CVM_UNBOUND);
        b_jcc_lab(&c->b, CC_NE, ok2);
        emit_deopt(c, pc, depth, SIDE_RESUME);
        b_bind(&c->b, ok2);
        return;
    }
    int32_t ok = b_new_label(&c->b);
    e_load64(e, r, JR_R13, (int32_t)(idx * 8u));
    e_cmp_ri(e, r, (int32_t)CVM_UNBOUND);
    b_jcc_lab(&c->b, CC_NE, ok);
    emit_deopt(c, pc, depth, SIDE_RESUME);
    b_bind(&c->b, ok);
}

/* Store rax into locals[idx] (ownership of the operand ref moves there).
 * Pinned slots take SMI values only; other slots release the displaced
 * value inline, deopting before the store when it would reach zero. */
static void emit_store_local(Ctx *c, uint32_t idx, uint32_t pc, uint16_t depth) {
    Emit *e = &c->b.emit;
    if (c->pinned >= 0 && idx == (uint32_t)c->pinned) {
        emit_guard_smi(c, JR_RAX, pc, depth);
        e_mov_rr(e, JR_RBP, JR_RAX);
        return;
    }
    if (c->pinned2 >= 0 && idx == (uint32_t)c->pinned2) {
        emit_guard_smi(c, JR_RAX, pc, depth);
        e_mov_rr(e, JR_R15, JR_RAX);
        return;
    }
    int32_t done = b_new_label(&c->b);
    int32_t store = b_new_label(&c->b);
    e_load64(e, JR_RDX, JR_R13, (int32_t)(idx * 8u)); /* old */
    e_mov_rr(e, JR_RCX, JR_RDX);
    e_and_ri(e, JR_RCX, 7);
    e_cmp_ri(e, JR_RCX, 0);
    b_jcc_lab(&c->b, CC_NE, store);
    e_load32(e, JR_RCX, JR_RDX, 0);
    e_test_f7(e, JR_RCX, (int32_t)CVM_OBJ_IMMORTAL);
    b_jcc_lab(&c->b, CC_NE, store);
    e_cmp_ri(e, JR_RCX, 1);
    b_jcc_lab(&c->b, CC_NE, store);
    emit_deopt(c, pc, depth, SIDE_RESUME);
    b_bind(&c->b, store);
    e_mov_rr(e, JR_RCX, JR_RDX);
    e_and_ri(e, JR_RCX, 7);
    e_cmp_ri(e, JR_RCX, 0);
    b_jcc_lab(&c->b, CC_NE, done);
    e_load32(e, JR_RCX, JR_RDX, 0);
    e_test_f7(e, JR_RCX, (int32_t)CVM_OBJ_IMMORTAL);
    b_jcc_lab(&c->b, CC_NE, done);
    e_add_ri(e, JR_RCX, -1);
    e_store32(e, JR_RDX, 0, JR_RCX);
    b_bind(&c->b, done);
    e_store64(e, JR_R13, (int32_t)(idx * 8u), JR_RAX);
}

static void e_cmp_reg_mem32(Emit *e, int reg, int base, int32_t disp);

static void e_store16(Emit *e, int base, int32_t disp, int s) {
    int mod = e_mod_for(base, disp);
    e8(e, 0x66); /* operand-size prefix must precede REX */
    e_rex(e, 0, s >> 3, 0, base >> 3);
    e8(e, 0x89);
    e_modrm(e, mod, s, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_load8zw(Emit *e, int d, int base, int32_t disp) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, d >> 3, 0, base >> 3);
    e8(e, 0x0F); e8(e, 0xB6);
    e_modrm(e, mod, d, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

/* Epilogue shared by every return form. Result is in rdi; junk_top slot
 * index (first slot above the junk range) in junk_idx. When every local
 * and junk slot holds a non-object value and no exception-stack entry is
 * owned by this frame, teardown is pure counter/field bookkeeping and is
 * emitted inline; anything else goes through the shared C teardown. */
static void emit_return(Ctx *c, int32_t junk_idx) {
    Emit *e = &c->b.emit;
    int32_t slow = b_new_label(&c->b);
    int32_t fast = b_new_label(&c->b);
    int32_t fdone = b_new_label(&c->b);
    int32_t epi = b_new_label(&c->b);
    int use_fast = ((int32_t)c->num_locals + junk_idx <= 16);
    emit_sync_pins(c);
    if (use_fast) {
        e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, exc_top_fp));
        e_cmp_reg_mem32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, fp));
        b_jcc_lab(&c->b, CC_B, fast);
        b_jmp_lab(&c->b, slow);
        b_bind(&c->b, fast);
        for (uint32_t i = 0; i < c->num_locals; i++) {
            e_load64(e, JR_RAX, JR_R13, (int32_t)(i * 8u));
            e_mov_rr(e, JR_RCX, JR_RAX);
            e_and_ri(e, JR_RCX, 7);
            e_cmp_ri(e, JR_RCX, 0);
            b_jcc_lab(&c->b, CC_E, slow);
        }
        for (int32_t oi = 0; oi < junk_idx; oi++) {
            emit_load_slot(c, oi, JR_RAX);
            e_mov_rr(e, JR_RCX, JR_RAX);
            e_and_ri(e, JR_RCX, 7);
            e_cmp_ri(e, JR_RCX, 0);
            b_jcc_lab(&c->b, CC_E, slow);
        }
        e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, fp));
        e_add_ri(e, JR_RAX, -1);
        e_store32(e, JR_R12, (int32_t)offsetof(CvmVM, fp), JR_RAX);
        e_imul_ri32(e, JR_RAX, JR_RAX, (int32_t)sizeof(CvmCallFrame));
        e_lea_idx(e, JR_R10, JR_R12, JR_RAX, 0, (int32_t)offsetof(CvmVM, frames));
        e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, jit_depth));
        e_add_ri(e, JR_RAX, -1);
        e_store32(e, JR_R12, (int32_t)offsetof(CvmVM, jit_depth), JR_RAX);
        e_alu_rr(e, 0x31, JR_R11, JR_R11); /* xor r11, r11 */
        e_store64(e, JR_R10, (int32_t)offsetof(CvmCallFrame, cells), JR_R11);
        e_store16(e, JR_R10, (int32_t)offsetof(CvmCallFrame, num_cells), JR_R11);
        e_store8(e, JR_R10, (int32_t)offsetof(CvmCallFrame, cells_owned), JR_R11);
        e_load8zw(e, JR_RAX, JR_R10, (int32_t)offsetof(CvmCallFrame, stop_on_return));
        e_test_rr(e, JR_RAX, JR_RAX);
        b_jcc_lab(&c->b, CC_NE, fdone);
        e_load64(e, JR_RAX, JR_R10, (int32_t)offsetof(CvmCallFrame, ret_slot));
        e_lea(e, JR_RAX, JR_RAX, 8);
        e_store64(e, JR_R12, (int32_t)offsetof(CvmVM, sp_cursor), JR_RAX);
        e_load64(e, JR_RAX, JR_R10, (int32_t)offsetof(CvmCallFrame, locals));
        e_store64(e, JR_R12, (int32_t)offsetof(CvmVM, active_locals), JR_RAX);
        b_bind(&c->b, fdone);
        e_mov_rr(e, JR_RAX, JR_RDI);
        b_jmp_lab(&c->b, epi);
    }
    b_bind(&c->b, slow);
    e_mov_rr(e, JR_R10, JR_RDI); /* save result */
    e_mov_rr(e, JR_RDI, JR_R12); /* vm */
    e_mov_rr(e, JR_RSI, JR_R10); /* result */
    e_lea(e, JR_RDX, JR_R13, slot_disp(c, junk_idx)); /* junk_top */
    e_mov_rr(e, JR_RCX, JR_R13);                      /* locals */
    emit_helper_call(c, (int32_t)offsetof(CvmJitHelpers, return_teardown));
    b_bind(&c->b, epi);
    e_add_ri(e, JR_RSP, JIT_FRAME_BYTES);
    e_pop(e, JR_R15); e_pop(e, JR_R14); e_pop(e, JR_R13);
    e_pop(e, JR_R12); e_pop(e, JR_RBX); e_pop(e, JR_RBP);
    e8(e, 0xC3); /* ret */
}

/* Entry prologue at offset 0. SysV args: rdi vm, rsi fn, rdx locals base,
 * rcx caller ip, r8 ret slot, r9 caller locals. */
static void emit_entry(Ctx *c) {
    Emit *e = &c->b.emit;
    const CvmCodeObject *code = c->code;
    e_push(e, JR_RBP);
    e_mov_rr(e, JR_RBP, JR_RSP);
    e_push(e, JR_RBX); e_push(e, JR_R12); e_push(e, JR_R13); e_push(e, JR_R14); e_push(e, JR_R15);
    e_sub_ri(e, JR_RSP, JIT_FRAME_BYTES);
    c->align_mod = 8;
    e_mov_rr(e, JR_R12, JR_RDI);
    e_mov_rr(e, JR_R14, JR_RSI);
    e_mov_rr(e, JR_R13, JR_RDX);
    e_store64(e, JR_RSP, 8, JR_RCX);
    e_store64(e, JR_RSP, 16, JR_R8);
    e_store64(e, JR_RSP, 24, JR_R9);
    e_lea(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, jit_helpers));
    e_store64(e, JR_RSP, 40, JR_RAX); /* helpers base lives in frame slot 40 */
    e_mov_rr(e, JR_R15, JR_RAX);
    e_load64(e, JR_RBX, JR_R14, (int32_t)offsetof(CvmFunc, code));
    /* native context push */
    e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, jit_depth));
    e_lea(e, JR_RCX, JR_R12, (int32_t)offsetof(CvmVM, jit_ctx));
    e_shift_ri(e, 4, JR_RAX, 5); /* shl rax, 5 (ctx stride 32) */
    e_alu_rr(e, 0x01, JR_RCX, JR_RAX);
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmJitCtx, locals), JR_R13);
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmJitCtx, code), JR_RBX);
    e_lea(e, JR_RAX, JR_RSP, JIT_FRAME_BYTES);
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmJitCtx, saved_base), JR_RAX);
    e_lea(e, JR_RAX, JR_RSP, JIT_FRAME_BYTES + 48);
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmJitCtx, saved_rsp), JR_RAX);
    e_inc_mem32(e, JR_R12, (int32_t)offsetof(CvmVM, jit_depth));
    /* interpreter frame push */
    e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, fp));
    e_imul_ri32(e, JR_RAX, JR_RAX, (int32_t)sizeof(CvmCallFrame));
    e_lea(e, JR_RCX, JR_R12, (int32_t)offsetof(CvmVM, frames));
    e_alu_rr(e, 0x01, JR_RCX, JR_RAX); /* frame ptr in rcx */
    e_load64(e, JR_RAX, JR_RSP, 8);
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, ip), JR_RAX);
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, code), JR_RBX);
    e_load64(e, JR_RAX, JR_RSP, 24);
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, locals), JR_RAX);
    /* f->consts holds the *caller's* consts (cold-return dispatch reads
     * it to resume the caller); invoke and native call sites preset it. */
    e_load64(e, JR_RAX, JR_R14, (int32_t)offsetof(CvmFunc, globals));
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, globals), JR_RAX);
    e_alu_rr(e, 0x31, JR_R10, JR_R10); /* xor r10, r10 */
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, locals_dict), JR_R10);
    e_mov_ri32(e, JR_RAX, (int32_t)CVM_UNBOUND);
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, locals_mapping), JR_RAX);
    e_load64(e, JR_RAX, JR_R14, (int32_t)offsetof(CvmFunc, globals_obj));
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, globals_obj), JR_RAX);
    e_load64(e, JR_RAX, JR_RSP, 16);
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, ret_slot), JR_RAX);
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, cells), JR_R10);
    e_store64(e, JR_RSP, 32, JR_R10);
    if (code->freevars_len > 0) {
        e_load64(e, JR_RAX, JR_R14, (int32_t)offsetof(CvmFunc, closure));
        e_lea(e, JR_RAX, JR_RAX, (int32_t)offsetof(CvmTuple, items)); /* array address, borrowed */
        e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, cells), JR_RAX);
        e_store64(e, JR_RSP, 32, JR_RAX);
    }
    e_store64(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, active_gen), JR_R10);
    e_mov_ri32(e, JR_RAX, (int32_t)(code->num_locals | ((uint32_t)code->freevars_len << 16)));
    e_store32(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, callee_num_locals), JR_RAX);
    /* stop_on_return = (ret_slot == NULL); cells_owned = borrowed ? 3 : 0 */
    e_load64(e, JR_RAX, JR_RSP, 16);
    e_test_rr(e, JR_RAX, JR_RAX);
    e_setcc(e, CC_E, JR_RAX);
    e_store8(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, stop_on_return), JR_RAX);
    e_mov_ri32(e, JR_RAX, code->freevars_len > 0 ? 3 : 0);
    e_store8(e, JR_RCX, (int32_t)offsetof(CvmCallFrame, cells_owned), JR_RAX);
    e_inc_mem32(e, JR_R12, (int32_t)offsetof(CvmVM, fp));
    for (int k = 0; k < 3; k++) {
        int16_t fv = c->deref_cache[k];
        if (fv < 0) continue;
        int32_t islist = b_new_label(&c->b);
        int32_t cend = b_new_label(&c->b);
        int32_t sentinel = b_new_label(&c->b);
        e_load64(e, JR_RAX, JR_RSP, 32); /* cells */
        e_mov_ri32(e, JR_RDX, (int32_t)fv);
        e_load64_idx(e, JR_RAX, JR_RAX, JR_RDX, 3, 0); /* cell */
        e_mov_rr(e, JR_RCX, JR_RAX);
        e_and_ri(e, JR_RCX, 7);
        e_cmp_ri(e, JR_RCX, 0);
        b_jcc_lab(&c->b, CC_NE, sentinel);
        e_cmp_mem8(e, JR_RAX, (int32_t)offsetof(CvmCell, val) - 4, CVM_OBJ_CELL);
        b_jcc_lab(&c->b, CC_NE, sentinel);
        e_load64(e, JR_RAX, JR_RAX, (int32_t)offsetof(CvmCell, val));
        e_mov_rr(e, JR_RCX, JR_RAX);
        e_and_ri(e, JR_RCX, 7);
        e_cmp_ri(e, JR_RCX, 0);
        b_jcc_lab(&c->b, CC_NE, sentinel);
        e_cmp_mem8(e, JR_RAX, (int32_t)offsetof(CvmObjHeader, kind), CVM_OBJ_LIST);
        b_jcc_lab(&c->b, CC_E, islist);
        e_cmp_mem8(e, JR_RAX, (int32_t)offsetof(CvmObjHeader, kind), CVM_OBJ_TUPLE);
        b_jcc_lab(&c->b, CC_NE, sentinel);
        b_bind(&c->b, islist);
        b_jmp_lab(&c->b, cend);
        b_bind(&c->b, sentinel);
        e_mov_ri32(e, JR_RAX, (int32_t)CVM_UNBOUND);
        b_bind(&c->b, cend);
        e_store64(e, JR_RSP, 48 + k * 8, JR_RAX);
    }
    /* locals[num_params..num_locals] = UNBOUND */
    if (code->num_locals > code->num_params) {
        int32_t loop = b_new_label(&c->b);
        int32_t done = b_new_label(&c->b);
        e_mov_ri32(e, JR_RAX, (int32_t)CVM_UNBOUND);
        e_mov_ri32(e, JR_RCX, (int32_t)code->num_params);
        b_bind(&c->b, loop);
        e_store64_idx(e, JR_R13, JR_RCX, 3, 0, JR_RAX);
        e_add_ri(e, JR_RCX, 1);
        e_cmp_ri(e, JR_RCX, (int32_t)code->num_locals);
        b_jcc_lab(&c->b, CC_B, loop);
        b_bind(&c->b, done);
        (void)done;
    }
    e_lea(e, JR_RAX, JR_R13, (int32_t)(code->num_locals * 8u));
    e_store64(e, JR_R12, (int32_t)offsetof(CvmVM, sp_cursor), JR_RAX);
    e_store64(e, JR_R12, (int32_t)offsetof(CvmVM, active_locals), JR_R13);
    if (c->pinned >= 0) {
        int32_t ok = b_new_label(&c->b);
        e_load64(e, JR_RAX, JR_R13, (int32_t)((uint32_t)c->pinned * 8u));
        e_mov_rr(e, JR_RCX, JR_RAX);
        e_and_ri(e, JR_RCX, 7);
        e_cmp_ri(e, JR_RCX, (int32_t)CVM_TAG_SMI);
        b_jcc_lab(&c->b, CC_E, ok);
        side_find_or_add(c, 0, 0, SIDE_ENTER);
        emit_deopt(c, 0, 0, SIDE_ENTER);
        b_bind(&c->b, ok);
        e_mov_rr(e, JR_RBP, JR_RAX);
    }
    if (c->pinned2 >= 0) {
        e_load64(e, JR_R15, JR_R13, (int32_t)((uint32_t)c->pinned2 * 8u));
    }
}

enum { CC_S = 8, CC_NS = 9 };

static void e_cmp_reg_mem32(Emit *e, int reg, int base, int32_t disp) { /* cmp reg, [base+disp] */
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, reg >> 3, 0, base >> 3);
    e8(e, 0x3B);
    e_modrm(e, mod, reg, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_cmp_reg_mem64(Emit *e, int reg, int base, int32_t disp) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 1, reg >> 3, 0, base >> 3);
    e8(e, 0x3B);
    e_modrm(e, mod, reg, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
}

static void e_cmp_mem32_imm8(Emit *e, int base, int32_t disp, int8_t imm) {
    int mod = e_mod_for(base, disp);
    e_rex(e, 0, 0, 0, base >> 3);
    e8(e, 0x83);
    e_modrm(e, mod, 7, base);
    e_sib_if_needed(e, base);
    e_disp(e, mod, disp);
    e8(e, (uint8_t)imm);
}

/* Truthiness branch on rax; value must be SMI or a tag immediate. */
static void emit_truthy_branch(Ctx *c, int jump_if_true, int32_t target_pc, uint32_t pc, uint16_t depth) {
    Emit *e = &c->b.emit;
    int32_t lt = b_new_label(&c->b);
    int32_t lf = b_new_label(&c->b);
    int32_t ld = b_new_label(&c->b);
    int32_t lsmi = b_new_label(&c->b);
    int32_t lend = b_new_label(&c->b);
    e_mov_rr(e, JR_RCX, JR_RAX);
    e_and_ri(e, JR_RCX, 7);
    e_cmp_ri(e, JR_RCX, (int32_t)CVM_TAG_SMI);
    b_jcc_lab(&c->b, CC_E, lsmi);
    e_cmp_ri(e, JR_RAX, (int32_t)CVM_TRUE);
    b_jcc_lab(&c->b, CC_E, lt);
    e_cmp_ri(e, JR_RAX, (int32_t)CVM_FALSE);
    b_jcc_lab(&c->b, CC_E, lf);
    e_cmp_ri(e, JR_RAX, (int32_t)CVM_NONE);
    b_jcc_lab(&c->b, CC_E, lf);
    b_jmp_lab(&c->b, ld);
    b_bind(&c->b, lsmi);
    e_cmp_ri(e, JR_RAX, (int32_t)CVM_TAG_SMI);
    b_jcc_lab(&c->b, CC_NE, lt);
    b_jmp_lab(&c->b, lf);
    b_bind(&c->b, lt);
    if (jump_if_true) b_jmp_pc(&c->b, target_pc);
    b_jmp_lab(&c->b, lend);
    b_bind(&c->b, lf);
    if (!jump_if_true) b_jmp_pc(&c->b, target_pc);
    b_jmp_lab(&c->b, lend);
    b_bind(&c->b, ld);
    emit_deopt(c, pc, depth, SIDE_RESUME);
    b_bind(&c->b, lend);
}

static int cmp_cc_for(uint8_t cmpop) {
    switch (cmpop) {
    case CVM_CMP_LT: return CC_L;
    case CVM_CMP_LTE: return CC_LE;
    case CVM_CMP_EQ: return CC_E;
    case CVM_CMP_NEQ: return CC_NE;
    case CVM_CMP_GT: return CC_G;
    case CVM_CMP_GTE: return CC_GE;
    default: return CC_E;
    }
}

/* Binary operator on slots [d-2]=a, [d-1]=b (both loaded to rax/rdx).
 * Result lands in rax; caller stores it to slot [d-2]. */
static void emit_binary(Ctx *c, uint8_t op, uint32_t pc, uint16_t depth) {
    Emit *e = &c->b.emit;
    int32_t bad = b_new_label(&c->b);
    int32_t ok = b_new_label(&c->b);
    emit_guard_smi(c, JR_RAX, pc, depth);
    emit_guard_smi(c, JR_RDX, pc, depth);
    switch (op) {
    case CVM_OP_BINARY_ADD:
        /* Untagged add + shift-overflow check: sound at the 2^60 edge
         * (a tagged-domain check cannot tell SMI_MAX+1 from SMI_MIN). */
        e_mov_rr(e, JR_RCX, JR_RAX);
        e_shift_ri(e, 7, JR_RCX, 3);
        e_mov_rr(e, JR_RSI, JR_RDX);
        e_shift_ri(e, 7, JR_RSI, 3);
        e_alu_rr(e, 0x01, JR_RCX, JR_RSI);
        b_jcc_lab(&c->b, CC_O, bad);
        e_imul_ri8(e, JR_RCX, JR_RCX, 8);
        b_jcc_lab(&c->b, CC_O, bad);
        e_alu_ri(e, 1, JR_RCX, 1);
        e_mov_rr(e, JR_RAX, JR_RCX);
        b_jmp_lab(&c->b, ok);
        b_bind(&c->b, bad);
        emit_deopt(c, pc, depth, SIDE_RESUME);
        b_bind(&c->b, ok);
        break;
    case CVM_OP_BINARY_SUB:
        e_mov_rr(e, JR_RCX, JR_RAX);
        e_shift_ri(e, 7, JR_RCX, 3);
        e_mov_rr(e, JR_RSI, JR_RDX);
        e_shift_ri(e, 7, JR_RSI, 3);
        e_alu_rr(e, 0x29, JR_RCX, JR_RSI);
        b_jcc_lab(&c->b, CC_O, bad);
        e_imul_ri8(e, JR_RCX, JR_RCX, 8);
        b_jcc_lab(&c->b, CC_O, bad);
        e_alu_ri(e, 1, JR_RCX, 1);
        e_mov_rr(e, JR_RAX, JR_RCX);
        b_jmp_lab(&c->b, ok);
        b_bind(&c->b, bad);
        emit_deopt(c, pc, depth, SIDE_RESUME);
        b_bind(&c->b, ok);
        break;
    case CVM_OP_BINARY_MUL:
        e_shift_ri(e, 7, JR_RAX, 3);
        e_shift_ri(e, 7, JR_RDX, 3);
        e_imul_rr(e, JR_RAX, JR_RDX);
        b_jcc_lab(&c->b, CC_O, bad);
        e_imul_ri8(e, JR_RAX, JR_RAX, 8);
        b_jcc_lab(&c->b, CC_O, bad);
        e_alu_ri(e, 1, JR_RAX, 1); /* or rax, 1 */
        b_jmp_lab(&c->b, ok);
        b_bind(&c->b, bad);
        emit_deopt(c, pc, depth, SIDE_RESUME);
        b_bind(&c->b, ok);
        break;
    case CVM_OP_BINARY_AND:
        e_alu_rr(e, 0x21, JR_RAX, JR_RDX);
        emit_tag_check(c, pc, depth);
        break;
    case CVM_OP_BINARY_OR:
        e_alu_rr(e, 0x09, JR_RAX, JR_RDX);
        emit_tag_check(c, pc, depth);
        break;
    case CVM_OP_BINARY_XOR:
        e_alu_rr(e, 0x31, JR_RAX, JR_RDX);
        e_alu_ri(e, 1, JR_RAX, 1);
        emit_tag_check(c, pc, depth);
        break;
    case CVM_OP_BINARY_LSHIFT: {
        e_mov_rr(e, JR_RCX, JR_RDX);
        e_shift_ri(e, 7, JR_RCX, 3);
        e_cmp_ri(e, JR_RCX, 62);
        b_jcc_lab(&c->b, CC_A, bad); /* also rejects negative counts */
        e_shift_ri(e, 7, JR_RAX, 3);
        e_mov_rr(e, JR_RDX, JR_RAX);
        e_shift_cl(e, 4, JR_RAX);
        e_mov_rr(e, JR_RSI, JR_RAX);
        e_shift_cl(e, 7, JR_RSI);
        e_alu_rr(e, 0x39, JR_RSI, JR_RDX);
        b_jcc_lab(&c->b, CC_NE, bad);
        e_imul_ri8(e, JR_RAX, JR_RAX, 8);
        b_jcc_lab(&c->b, CC_O, bad);
        e_alu_ri(e, 1, JR_RAX, 1);
        b_jmp_lab(&c->b, ok);
        b_bind(&c->b, bad);
        emit_deopt(c, pc, depth, SIDE_RESUME);
        b_bind(&c->b, ok);
        break;
    }
    case CVM_OP_BINARY_RSHIFT:
        e_mov_rr(e, JR_RCX, JR_RDX);
        e_shift_ri(e, 7, JR_RCX, 3);
        e_cmp_ri(e, JR_RCX, 62);
        b_jcc_lab(&c->b, CC_A, bad);
        e_shift_ri(e, 7, JR_RAX, 3);
        e_shift_cl(e, 7, JR_RAX);
        e_imul_ri8(e, JR_RAX, JR_RAX, 8); /* cannot overflow: magnitude shrinks */
        e_alu_ri(e, 1, JR_RAX, 1);
        b_jmp_lab(&c->b, ok);
        b_bind(&c->b, bad);
        emit_deopt(c, pc, depth, SIDE_RESUME);
        b_bind(&c->b, ok);
        break;
    case CVM_OP_BINARY_FLOOR_DIV:
    case CVM_OP_BINARY_MOD: {
        int is_mod = (op == CVM_OP_BINARY_MOD);
        int32_t ddiv = b_new_label(&c->b);
        int32_t done = b_new_label(&c->b);
        e_mov_rr(e, JR_RCX, JR_RDX);
        e_shift_ri(e, 7, JR_RCX, 3); /* rcx = divisor */
        e_test_rr(e, JR_RCX, JR_RCX);
        b_jcc_lab(&c->b, CC_E, bad);
        e_shift_ri(e, 7, JR_RAX, 3); /* rax = dividend */
        e_cmp_ri(e, JR_RCX, -1);
        b_jcc_lab(&c->b, CC_NE, ddiv);
        /* divisor -1: INT64_MIN dividend would fault */
        e_lea_idx(e, JR_RSI, JR_RAX, JR_RAX, 0, 0);
        e_test_rr(e, JR_RSI, JR_RSI);
        b_jcc_lab(&c->b, CC_NE, ddiv);
        e_test_rr(e, JR_RAX, JR_RAX);
        b_jcc_lab(&c->b, CC_NE, bad);
        b_bind(&c->b, ddiv);
        e8(e, 0x48); e8(e, 0x99); /* cqo */
        e_rex(e, 1, 0, 0, JR_RCX >> 3); /* idiv rcx (divisor in rcx) */
        e8(e, 0xF7);
        e_modrm(e, 3, 7, JR_RCX); /* idiv rcx */
        if (is_mod) {
            e_test_rr(e, JR_RDX, JR_RDX);
            b_jcc_lab(&c->b, CC_E, done);
            e_mov_rr(e, JR_RSI, JR_RDX);
            e_alu_rr(e, 0x31, JR_RSI, JR_RCX);
            b_jcc_lab(&c->b, CC_NS, done);
            e_alu_rr(e, 0x01, JR_RDX, JR_RCX);
            b_bind(&c->b, done);
            e_mov_rr(e, JR_RAX, JR_RDX);
        } else {
            e_test_rr(e, JR_RDX, JR_RDX);
            b_jcc_lab(&c->b, CC_E, done);
            e_mov_rr(e, JR_RSI, JR_RDX);
            e_alu_rr(e, 0x31, JR_RSI, JR_RCX);
            b_jcc_lab(&c->b, CC_NS, done);
            e_add_ri(e, JR_RAX, -1);
            b_bind(&c->b, done);
        }
        e_imul_ri8(e, JR_RAX, JR_RAX, 8);
        b_jcc_lab(&c->b, CC_O, bad);
        e_alu_ri(e, 1, JR_RAX, 1);
        b_jmp_lab(&c->b, ok);
        b_bind(&c->b, bad);
        emit_deopt(c, pc, depth, SIDE_RESUME);
        b_bind(&c->b, ok);
        break;
    }
    default:
        emit_deopt(c, pc, depth, SIDE_RESUME);
        break;
    }
}

static void emit_body(Ctx *c) {
    Emit *e = &c->b.emit;
    const CvmCodeObject *code = c->code;
    for (uint32_t pc = 0; pc < code->code_len; pc++) {
        uint32_t inst = code->code[pc];
        uint8_t op = cvm_decode_op(inst);
        uint16_t bx = cvm_decode_argBx(inst);
        uint16_t depth = (uint16_t)c->depth_before[pc];
        c->b.pc_off[pc] = (int32_t)e->len;
        switch (op) {
        case CVM_OP_NOP:
            break;
        case CVM_OP_LOAD_CONST: {
            emit_load_const(c, JR_RAX, bx);
            if (cvm_is_obj(code->consts[bx])) emit_incref(c, JR_RAX);
            emit_store_slot(c, depth, JR_RAX);
            break;
        }
        case CVM_OP_LOAD_FAST:
            emit_load_local(c, JR_RAX, bx, pc, depth);
            if (!jit_is_pinned(c, bx)) emit_incref(c, JR_RAX);
            emit_store_slot(c, depth, JR_RAX);
            break;
        case CVM_OP_LOAD_FAST_2: {
            uint16_t r1 = cvm_decode_argB(inst), r2 = cvm_decode_argC(inst);
            emit_load_local(c, JR_RAX, r1, pc, depth);
            emit_load_local(c, JR_RDX, r2, pc, depth);
            if (!jit_is_pinned(c, r1)) emit_incref(c, JR_RAX);
            if (!jit_is_pinned(c, r2)) emit_incref(c, JR_RDX);
            emit_store_slot(c, depth, JR_RAX);
            emit_store_slot(c, depth + 1, JR_RDX);
            break;
        }
        case CVM_OP_LOAD_FAST_CONST: {
            uint16_t r1 = cvm_decode_argB(inst), ci = cvm_decode_argC(inst);
            emit_load_local(c, JR_RAX, r1, pc, depth);
            emit_load_const(c, JR_RDX, ci);
            if (!jit_is_pinned(c, r1)) emit_incref(c, JR_RAX);
            if (cvm_is_obj(code->consts[ci])) emit_incref(c, JR_RDX);
            emit_store_slot(c, depth, JR_RAX);
            emit_store_slot(c, depth + 1, JR_RDX);
            break;
        }
        case CVM_OP_STORE_FAST:
            emit_load_slot(c, depth - 1, JR_RAX);
            emit_store_local(c, bx, pc, depth);
            break;
        case CVM_OP_STORE_LOAD_FAST: {
            uint16_t dst = cvm_decode_argB(inst), src = cvm_decode_argC(inst);
            emit_load_slot(c, depth - 1, JR_RAX);
            emit_store_local(c, dst, pc, depth);
            emit_load_local(c, JR_RAX, src, pc, depth);
            if (!jit_is_pinned(c, src)) emit_incref(c, JR_RAX);
            emit_store_slot(c, depth - 1, JR_RAX);
            break;
        }
        case CVM_OP_POP_LOAD_FAST: {
            emit_load_slot(c, depth - 1, JR_RAX);
            emit_load_local(c, JR_RDX, bx, pc, depth);
            if (!jit_is_pinned(c, bx)) emit_incref(c, JR_RDX);
            emit_store_slot(c, depth - 1, JR_RDX);
            emit_decref_or_call(c, JR_RAX, depth);
            (void)0;
            break;
        }
        case CVM_OP_POP_TOP:
            emit_load_slot(c, depth - 1, JR_RAX);
            emit_decref_or_call(c, JR_RAX, depth);
            break;
        case CVM_OP_LOAD_DEREF: {
            int cache_k = -1;
            for (int k = 0; k < 3; k++) if (c->deref_cache[k] == (int16_t)bx) cache_k = k;
            if (cache_k >= 0) {
                int32_t cok = b_new_label(&c->b);
                e_load64(e, JR_RAX, JR_RSP, 48 + cache_k * 8);
                e_cmp_ri(e, JR_RAX, (int32_t)CVM_UNBOUND);
                b_jcc_lab(&c->b, CC_NE, cok);
                emit_deopt(c, pc, depth, SIDE_RESUME);
                b_bind(&c->b, cok);
                emit_incref(c, JR_RAX);
                emit_store_slot(c, depth, JR_RAX);
                break;
            }
            int32_t bad = b_new_label(&c->b);
            int32_t ok = b_new_label(&c->b);
            e_load64(e, JR_RAX, JR_RSP, 32); /* borrowed closure items */
            e_test_rr(e, JR_RAX, JR_RAX);
            b_jcc_lab(&c->b, CC_E, bad);
            e_mov_ri32(e, JR_RDX, (int32_t)bx);
            e_load64_idx(e, JR_RCX, JR_RAX, JR_RDX, 3, 0); /* cell value */
            e_mov_rr(e, JR_RDX, JR_RCX);
            e_and_ri(e, JR_RDX, 7);
            e_cmp_ri(e, JR_RDX, 0);
            b_jcc_lab(&c->b, CC_NE, bad);
            e_cmp_mem8(e, JR_RCX, (int32_t)offsetof(CvmObjHeader, kind), CVM_OBJ_CELL);
            b_jcc_lab(&c->b, CC_E, ok);
            b_jmp_lab(&c->b, bad);
            b_bind(&c->b, ok);
            e_load64(e, JR_RDX, JR_RCX, (int32_t)offsetof(CvmCell, val));
            e_cmp_ri(e, JR_RDX, (int32_t)CVM_UNBOUND);
            b_jcc_lab(&c->b, CC_E, bad);
            /* bad block sits past the store via the ok2 hop */
            {
                int32_t ok2 = b_new_label(&c->b);
                b_jmp_lab(&c->b, ok2);
                b_bind(&c->b, bad);
                emit_deopt(c, pc, depth, SIDE_RESUME);
                b_bind(&c->b, ok2);
            }
            emit_incref(c, JR_RDX);
            emit_store_slot(c, depth, JR_RDX);
            break;
        }
        case CVM_OP_STORE_DEREF: {
            int32_t bad = b_new_label(&c->b);
            int32_t ok = b_new_label(&c->b);
            emit_load_slot(c, depth - 1, JR_RAX); /* value */
            e_store64(e, JR_RSP, 0, JR_RAX);     /* keep val in frame slot 0 */
            e_load64(e, JR_RCX, JR_RSP, 32);
            e_test_rr(e, JR_RCX, JR_RCX);
            b_jcc_lab(&c->b, CC_E, bad);
            e_mov_ri32(e, JR_RDX, (int32_t)bx);
            e_load64_idx(e, JR_RDX, JR_RCX, JR_RDX, 3, 0);
            e_mov_rr(e, JR_RSI, JR_RDX);
            e_and_ri(e, JR_RSI, 7);
            e_cmp_ri(e, JR_RSI, 0);
            b_jcc_lab(&c->b, CC_NE, bad);
            e_cmp_mem8(e, JR_RDX, (int32_t)offsetof(CvmObjHeader, kind), CVM_OBJ_CELL);
            b_jcc_lab(&c->b, CC_E, ok);
            b_jmp_lab(&c->b, bad);
            b_bind(&c->b, ok);
            e_load64(e, JR_RSI, JR_RDX, (int32_t)offsetof(CvmCell, val)); /* old */
            e_load64(e, JR_RAX, JR_RSP, 0);
            e_store64(e, JR_RDX, (int32_t)offsetof(CvmCell, val), JR_RAX);
            emit_decref_or_call(c, JR_RSI, depth);
            {
                int32_t okend = b_new_label(&c->b);
                b_jmp_lab(&c->b, okend);
                b_bind(&c->b, bad);
                emit_deopt(c, pc, depth, SIDE_RESUME);
                b_bind(&c->b, okend);
            }
            break;
        }
        case CVM_OP_BINARY_ADD: case CVM_OP_BINARY_SUB: case CVM_OP_BINARY_MUL:
        case CVM_OP_BINARY_FLOOR_DIV: case CVM_OP_BINARY_MOD:
        case CVM_OP_BINARY_AND: case CVM_OP_BINARY_OR: case CVM_OP_BINARY_XOR:
        case CVM_OP_BINARY_LSHIFT: case CVM_OP_BINARY_RSHIFT:
            emit_load_slot(c, depth - 2, JR_RAX);
            emit_load_slot(c, depth - 1, JR_RDX);
            emit_binary(c, op, pc, depth);
            emit_store_slot(c, depth - 2, JR_RAX);
            break;
        case CVM_OP_COMPARE_OP: {
            uint8_t cmpop = cvm_decode_argA(inst);
            emit_load_slot(c, depth - 2, JR_RAX);
            emit_load_slot(c, depth - 1, JR_RDX);
            if (cmpop <= CVM_CMP_GTE) {
                emit_guard_smi(c, JR_RAX, pc, depth);
                emit_guard_smi(c, JR_RDX, pc, depth);
                e_alu_rr(e, 0x39, JR_RAX, JR_RDX);
                e_setcc(e, cmp_cc_for(cmpop), JR_RCX);
                e_movzb(e, JR_RCX, JR_RCX);
                e_shift_ri(e, 4, JR_RCX, 3);
                e_add_ri(e, JR_RCX, (int32_t)CVM_FALSE);
                emit_store_slot(c, depth - 2, JR_RCX);
            } else if (cmpop == CVM_CMP_IS || cmpop == CVM_CMP_IS_NOT) {
                /* Identity: usable on any values, but consumption of heap
                 * operands with a single reference stays with the interpreter. */
                int32_t bad = b_new_label(&c->b);
                int32_t ok = b_new_label(&c->b);
                e_mov_rr(e, JR_RCX, JR_RAX);
                e_and_ri(e, JR_RCX, 7);
                e_cmp_ri(e, JR_RCX, 0);
                b_jcc_lab(&c->b, CC_NE, ok);
                e_load32(e, JR_RCX, JR_RAX, 0);
                e_test_f7(e, JR_RCX, (int32_t)CVM_OBJ_IMMORTAL);
                b_jcc_lab(&c->b, CC_NE, ok);
                e_cmp_ri(e, JR_RCX, 1);
                b_jcc_lab(&c->b, CC_NE, ok);
                b_jmp_lab(&c->b, bad);
                b_bind(&c->b, ok);
                e_store64(e, JR_RSP, 0, JR_RAX);
                e_store64(e, JR_RSP, 8, JR_RDX);
                e_alu_rr(e, 0x39, JR_RAX, JR_RDX);
                e_setcc(e, cmpop == CVM_CMP_IS ? CC_E : CC_NE, JR_RCX);
                e_movzb(e, JR_RCX, JR_RCX);
                e_shift_ri(e, 4, JR_RCX, 3);
                e_add_ri(e, JR_RCX, (int32_t)CVM_FALSE);
                emit_store_slot(c, depth - 2, JR_RCX);
                e_load64(e, JR_RDX, JR_RSP, 0);
                emit_decref_or_call(c, JR_RAX, depth);
                e_load64(e, JR_RDX, JR_RSP, 8);
                emit_decref_or_call(c, JR_RDX, depth);
                {
                    int32_t done2 = b_new_label(&c->b);
                    b_jmp_lab(&c->b, done2);
                    b_bind(&c->b, bad);
                    emit_deopt(c, pc, depth, SIDE_RESUME);
                    b_bind(&c->b, done2);
                }
            } else {
                emit_deopt(c, pc, depth, SIDE_RESUME);
            }
            break;
        }
        case CVM_OP_COMPARE_JUMP_IF_FALSE:
        case CVM_OP_COMPARE_JUMP_IF_TRUE: {
            uint8_t cmpop = cvm_decode_argA(inst);
            if (cmpop > CVM_CMP_GTE) {
                emit_deopt(c, pc, depth, SIDE_RESUME);
                break;
            }
            emit_load_slot(c, depth - 2, JR_RAX);
            emit_load_slot(c, depth - 1, JR_RDX);
            emit_guard_smi(c, JR_RAX, pc, depth);
            emit_guard_smi(c, JR_RDX, pc, depth);
            e_alu_rr(e, 0x39, JR_RAX, JR_RDX);
            e_setcc(e, cmp_cc_for(cmpop), JR_RCX);
            e_test_rr(e, JR_RCX, JR_RCX);
            if (op == CVM_OP_COMPARE_JUMP_IF_FALSE) {
                b_jcc_pc(&c->b, CC_E, bx);
            } else {
                b_jcc_pc(&c->b, CC_NE, bx);
            }
            break;
        }
        case CVM_OP_CMP_CONST_JUMP_IF_FALSE:
        case CVM_OP_CMP_CONST_JUMP_IF_TRUE: {
            uint8_t cmpop = cvm_decode_argA(inst);
            uint32_t tgt = pc + cvm_decode_argC(inst);
            if (cmpop > CVM_CMP_GTE) {
                emit_deopt(c, pc, depth, SIDE_RESUME);
                break;
            }
            emit_load_slot(c, depth - 1, JR_RAX);
            emit_load_const(c, JR_RDX, cvm_decode_argB(inst));
            emit_guard_smi(c, JR_RAX, pc, depth);
            emit_guard_smi(c, JR_RDX, pc, depth);
            e_alu_rr(e, 0x39, JR_RAX, JR_RDX);
            e_setcc(e, cmp_cc_for(cmpop), JR_RCX);
            e_test_rr(e, JR_RCX, JR_RCX);
            if (op == CVM_OP_CMP_CONST_JUMP_IF_FALSE) {
                b_jcc_pc(&c->b, CC_E, (int32_t)tgt);
            } else {
                b_jcc_pc(&c->b, CC_NE, (int32_t)tgt);
            }
            break;
        }
        case CVM_OP_JUMP:
            if (bx < pc) {
                int32_t safe = b_new_label(&c->b);
                e_cmp_mem32_imm8(e, JR_R12, (int32_t)offsetof(CvmVM, eval_breaker), 0);
                b_jcc_lab(&c->b, CC_E, safe);
                emit_deopt(c, pc, depth, SIDE_RESUME);
                b_bind(&c->b, safe);
            }
            b_jmp_pc(&c->b, bx);
            break;
        case CVM_OP_JUMP_IF_FALSE:
            emit_load_slot(c, depth - 1, JR_RAX);
            emit_truthy_branch(c, 0, bx, pc, depth);
            break;
        case CVM_OP_JUMP_IF_TRUE:
            emit_load_slot(c, depth - 1, JR_RAX);
            emit_truthy_branch(c, 1, bx, pc, depth);
            break;
        case CVM_OP_SETUP_RANGE: {
            uint32_t count = bx;
            int32_t done1 = -1;
            if (count == 1) {
                int32_t gen = b_new_label(&c->b);
                done1 = b_new_label(&c->b);
                int32_t smiok = b_new_label(&c->b);
                emit_load_slot(c, depth - 1, JR_RAX);
                e_mov_rr(e, JR_RCX, JR_RAX);
                e_and_ri(e, JR_RCX, 7);
                e_cmp_ri(e, JR_RCX, (int32_t)CVM_TAG_SMI);
                b_jcc_lab(&c->b, CC_E, smiok);
                b_jmp_lab(&c->b, gen);
                b_bind(&c->b, smiok);
                e_shift_ri(e, 7, JR_RAX, 3);
                e_mov_rr(e, JR_R8, JR_RAX);
                emit_sync_pins(c);
                emit_sync_cursors(c, (int32_t)depth);
                e_mov_rr(e, JR_RDI, JR_R12);
                e_mov_rr(e, JR_RSI, JR_R8);
                emit_helper_call(c, (int32_t)offsetof(CvmJitHelpers, range1));
                emit_store_slot(c, (int32_t)depth - 1, JR_RAX);
                b_jmp_lab(&c->b, done1);
                b_bind(&c->b, gen);
            }
            emit_sync_pins(c);
            emit_sync_cursors(c, (int32_t)depth);
            e_lea(e, JR_RSI, JR_R13, slot_disp(c, (int32_t)depth - (int32_t)count));
            e_mov_rr(e, JR_RDI, JR_R12);
            e_mov_ri32(e, JR_RDX, (int32_t)count);
            emit_helper_call(c, (int32_t)offsetof(CvmJitHelpers, setup_range));
            {
                int32_t okst = b_new_label(&c->b);
                e_cmp_ri(e, JR_RAX, (int32_t)CVM_UNBOUND);
                b_jcc_lab(&c->b, CC_NE, okst);
                emit_deopt(c, pc, (uint16_t)(depth - count), SIDE_UNWIND);
                b_bind(&c->b, okst);
            }
            emit_store_slot(c, (int32_t)depth - (int32_t)count, JR_RAX);
            if (done1 >= 0) b_bind(&c->b, done1);
            break;
        }
        case CVM_OP_FOR_ITER_RANGE: {
            uint16_t target = cvm_decode_argA(inst);
            int target_pin_reg = (c->pinned >= 0 && target == (uint32_t)c->pinned) ? JR_RBP
                                 : (c->pinned2 >= 0 && target == (uint32_t)c->pinned2) ? JR_R15 : -1;
            int target_pinned = (target_pin_reg >= 0);
            int32_t bad = b_new_label(&c->b);
            int32_t exh = b_new_label(&c->b);
            int32_t neg = b_new_label(&c->b);
            int32_t sok = b_new_label(&c->b);
            int32_t succ = b_new_label(&c->b);
            int32_t endop = b_new_label(&c->b);
            emit_load_slot(c, depth - 1, JR_RAX); /* iter ptr */
            e_mov_rr(e, JR_RCX, JR_RAX);
            e_and_ri(e, JR_RCX, 7);
            e_cmp_ri(e, JR_RCX, 0);
            b_jcc_lab(&c->b, CC_NE, bad);
            e_cmp_mem8(e, JR_RAX, (int32_t)offsetof(CvmObjHeader, kind), CVM_OBJ_ITER);
            b_jcc_lab(&c->b, CC_E, succ);
            b_jmp_lab(&c->b, bad);
            b_bind(&c->b, succ);
            e_load64(e, JR_RCX, JR_RAX, (int32_t)offsetof(CvmIter, index)); /* cur */
            e_load64(e, JR_RDX, JR_RAX, (int32_t)offsetof(CvmIter, stop));
            e_load64(e, JR_R8, JR_RAX, (int32_t)offsetof(CvmIter, step));
            e_test_rr(e, JR_R8, JR_R8);
            b_jcc_lab(&c->b, CC_E, bad);
            b_jcc_lab(&c->b, CC_S, neg);
            e_alu_rr(e, 0x39, JR_RCX, JR_RDX);
            b_jcc_lab(&c->b, CC_GE, exh);
            b_jmp_lab(&c->b, sok);
            b_bind(&c->b, neg);
            e_alu_rr(e, 0x39, JR_RCX, JR_RDX);
            b_jcc_lab(&c->b, CC_LE, exh);
            b_bind(&c->b, sok);
            /* success: fits check in r9 (tagged cur), rcx/r8 preserved */
            e_mov_rr(e, JR_R9, JR_RCX);
            e_imul_ri8(e, JR_R9, JR_R9, 8);
            b_jcc_lab(&c->b, CC_O, bad);
            e_alu_ri(e, 1, JR_R9, 1);
            if (!target_pinned) {
                int32_t feas = b_new_label(&c->b);
                e_load64(e, JR_R10, JR_R13, (int32_t)(target * 8u)); /* old */
                e_mov_rr(e, JR_R11, JR_R10);
                e_and_ri(e, JR_R11, 7);
                e_cmp_ri(e, JR_R11, 0);
                b_jcc_lab(&c->b, CC_NE, feas);
                e_load32(e, JR_R11, JR_R10, 0);
                e_test_f7(e, JR_R11, (int32_t)CVM_OBJ_IMMORTAL);
                b_jcc_lab(&c->b, CC_NE, feas);
                e_cmp_ri(e, JR_R11, 1);
                b_jcc_lab(&c->b, CC_NE, feas);
                b_jmp_lab(&c->b, bad);
                b_bind(&c->b, feas);
            }
            emit_load_slot(c, depth - 1, JR_RAX);
            e_alu_rr(e, 0x01, JR_RCX, JR_R8); /* cur += step */
            e_store64(e, JR_RAX, (int32_t)offsetof(CvmIter, index), JR_RCX);
            if (target_pinned) {
                e_mov_rr(e, target_pin_reg, JR_R9);
            } else {
                int32_t nod = b_new_label(&c->b);
                e_mov_rr(e, JR_R11, JR_R10);
                e_and_ri(e, JR_R11, 7);
                e_cmp_ri(e, JR_R11, 0);
                b_jcc_lab(&c->b, CC_NE, nod);
                e_load32(e, JR_R11, JR_R10, 0);
                e_test_f7(e, JR_R11, (int32_t)CVM_OBJ_IMMORTAL);
                b_jcc_lab(&c->b, CC_NE, nod);
                e_add_ri(e, JR_R11, -1);
                e_store32(e, JR_R10, 0, JR_R11);
                b_bind(&c->b, nod);
                e_store64(e, JR_R13, (int32_t)(target * 8u), JR_R9);
            }
            b_jmp_lab(&c->b, endop);
            b_bind(&c->b, exh);
            emit_load_slot(c, depth - 1, JR_RAX);
            emit_decref_or_call(c, JR_RAX, depth);
            b_jmp_pc(&c->b, bx);
            b_bind(&c->b, bad);
            emit_deopt(c, pc, depth, SIDE_RESUME);
            b_bind(&c->b, endop);
            break;
        }
        case CVM_OP_BINARY_SUBSCR: {
            static_assert(offsetof(CvmList, len) == offsetof(CvmTuple, len), "len offsets differ");
            static_assert(offsetof(CvmList, items) == offsetof(CvmTuple, items), "items offsets differ");
            int32_t bad = b_new_label(&c->b);
            int32_t islist = b_new_label(&c->b);
            int32_t idxp = b_new_label(&c->b);
            int32_t posidx = b_new_label(&c->b);
            int32_t endop = b_new_label(&c->b);
            emit_load_slot(c, depth - 2, JR_RAX); /* container */
            e_store64(e, JR_RSP, 0, JR_RAX);      /* keep cont ptr in frame slot 0 */
            emit_load_slot(c, depth - 1, JR_RDX); /* key */
            e_mov_rr(e, JR_RCX, JR_RAX);
            e_and_ri(e, JR_RCX, 7);
            e_cmp_ri(e, JR_RCX, 0);
            b_jcc_lab(&c->b, CC_NE, bad);
            e_cmp_mem8(e, JR_RAX, (int32_t)offsetof(CvmObjHeader, kind), CVM_OBJ_LIST);
            b_jcc_lab(&c->b, CC_E, islist);
            e_cmp_mem8(e, JR_RAX, (int32_t)offsetof(CvmObjHeader, kind), CVM_OBJ_TUPLE);
            b_jcc_lab(&c->b, CC_NE, bad);
            e_lea(e, JR_R9, JR_RAX, (int32_t)offsetof(CvmTuple, items)); /* inline array address */
            b_jmp_lab(&c->b, idxp);
            b_bind(&c->b, islist);
            e_load64(e, JR_R9, JR_RAX, (int32_t)offsetof(CvmList, items));
            b_bind(&c->b, idxp);
            e_mov_rr(e, JR_RCX, JR_RDX);
            e_and_ri(e, JR_RCX, 7);
            e_cmp_ri(e, JR_RCX, (int32_t)CVM_TAG_SMI);
            b_jcc_lab(&c->b, CC_NE, bad);
            e_mov_rr(e, JR_RCX, JR_RDX);
            e_shift_ri(e, 7, JR_RCX, 3); /* idx */
            e_load32(e, JR_RSI, JR_RAX, (int32_t)offsetof(CvmList, len));
            e_cmp_ri(e, JR_RCX, 0);
            b_jcc_lab(&c->b, CC_GE, posidx);
            e_alu_rr(e, 0x01, JR_RCX, JR_RSI);
            b_bind(&c->b, posidx);
            e_test_rr(e, JR_RCX, JR_RCX);
            b_jcc_lab(&c->b, CC_S, bad);
            e_alu_rr(e, 0x39, JR_RCX, JR_RSI);
            b_jcc_lab(&c->b, CC_AE, bad);
            e_load64_idx(e, JR_RSI, JR_R9, JR_RCX, 3, 0); /* result */
            emit_incref(c, JR_RSI);
            emit_store_slot(c, depth - 2, JR_RSI);
            e_load64(e, JR_RDX, JR_RSP, 0);
            emit_decref_or_call(c, JR_RDX, depth);
            b_jmp_lab(&c->b, endop);
            b_bind(&c->b, bad);
            emit_deopt(c, pc, depth, SIDE_RESUME);
            b_bind(&c->b, endop);
            break;
        }
        case CVM_OP_STORE_SUBSCR: {
            int32_t bad = b_new_label(&c->b);
            int32_t okp = b_new_label(&c->b);
            int32_t posidx = b_new_label(&c->b);
            int32_t feas = b_new_label(&c->b);
            int32_t endop = b_new_label(&c->b);
            emit_load_slot(c, depth - 2, JR_RAX); /* container */
            emit_load_slot(c, depth - 1, JR_RDX); /* key */
            e_mov_rr(e, JR_RCX, JR_RAX);
            e_and_ri(e, JR_RCX, 7);
            e_cmp_ri(e, JR_RCX, 0);
            b_jcc_lab(&c->b, CC_NE, bad);
            e_cmp_mem8(e, JR_RAX, (int32_t)offsetof(CvmObjHeader, kind), CVM_OBJ_LIST);
            b_jcc_lab(&c->b, CC_E, okp);
            b_jmp_lab(&c->b, bad);
            b_bind(&c->b, okp);
            e_mov_rr(e, JR_RCX, JR_RDX);
            e_and_ri(e, JR_RCX, 7);
            e_cmp_ri(e, JR_RCX, (int32_t)CVM_TAG_SMI);
            b_jcc_lab(&c->b, CC_NE, bad);
            e_mov_rr(e, JR_RCX, JR_RDX);
            e_shift_ri(e, 7, JR_RCX, 3);
            e_load64(e, JR_R9, JR_RAX, (int32_t)offsetof(CvmList, items));
            e_load32(e, JR_RSI, JR_RAX, (int32_t)offsetof(CvmList, len));
            e_cmp_ri(e, JR_RCX, 0);
            b_jcc_lab(&c->b, CC_GE, posidx);
            e_alu_rr(e, 0x01, JR_RCX, JR_RSI);
            b_bind(&c->b, posidx);
            e_test_rr(e, JR_RCX, JR_RCX);
            b_jcc_lab(&c->b, CC_S, bad);
            e_alu_rr(e, 0x39, JR_RCX, JR_RSI);
            b_jcc_lab(&c->b, CC_AE, bad);
            e_load64_idx(e, JR_R10, JR_R9, JR_RCX, 3, 0); /* old item */
            e_mov_rr(e, JR_R11, JR_R10);
            e_and_ri(e, JR_R11, 7);
            e_cmp_ri(e, JR_R11, 0);
            b_jcc_lab(&c->b, CC_NE, feas);
            e_load32(e, JR_R11, JR_R10, 0);
            e_test_f7(e, JR_R11, (int32_t)CVM_OBJ_IMMORTAL);
            b_jcc_lab(&c->b, CC_NE, feas);
            e_cmp_ri(e, JR_R11, 1);
            b_jcc_lab(&c->b, CC_NE, feas);
            b_jmp_lab(&c->b, bad);
            b_bind(&c->b, feas);
            emit_load_slot(c, depth - 3, JR_R11); /* value */
            e_store64_idx(e, JR_R9, JR_RCX, 3, 0, JR_R11);
            /* inline decref of old (feasibility checked above) */
            {
                int32_t nod = b_new_label(&c->b);
                e_mov_rr(e, JR_R11, JR_R10);
                e_and_ri(e, JR_R11, 7);
                e_cmp_ri(e, JR_R11, 0);
                b_jcc_lab(&c->b, CC_NE, nod);
                e_load32(e, JR_R11, JR_R10, 0);
                e_test_f7(e, JR_R11, (int32_t)CVM_OBJ_IMMORTAL);
                b_jcc_lab(&c->b, CC_NE, nod);
                e_add_ri(e, JR_R11, -1);
                e_store32(e, JR_R10, 0, JR_R11);
                b_bind(&c->b, nod);
            }
            emit_load_slot(c, depth - 2, JR_RAX);
            emit_decref_or_call(c, JR_RAX, depth);
            b_jmp_lab(&c->b, endop);
            b_bind(&c->b, bad);
            emit_deopt(c, pc, depth, SIDE_RESUME);
            b_bind(&c->b, endop);
            break;
        }
        case CVM_OP_CALL: {
            uint32_t argc = cvm_decode_argA(inst);
            if (bx != CVM_CALL_FROM_STACK || argc != code->num_params) {
                emit_deopt(c, pc, depth, SIDE_RESUME);
                break;
            }
            int32_t bad = b_new_label(&c->b);
            int32_t okp = b_new_label(&c->b);
            int32_t callee_done = b_new_label(&c->b);
            int32_t endop = b_new_label(&c->b);
            emit_load_slot(c, (int32_t)depth - (int32_t)argc - 1, JR_RAX);
            e_alu_rr(e, 0x39, JR_RAX, JR_R14);
            b_jcc_lab(&c->b, CC_E, okp);
            b_jmp_lab(&c->b, bad);
            b_bind(&c->b, okp);
            e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, fp));
            e_cmp_reg_mem32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, max_frames));
            b_jcc_lab(&c->b, CC_AE, bad);
            e_lea(e, JR_RAX, JR_R13, slot_disp(c, (int32_t)depth - (int32_t)argc - 1));
            e_lea(e, JR_RAX, JR_RAX,
                  (int32_t)(8u + (code->num_locals + code->max_stack) * 8u));
            e_cmp_reg_mem64(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, stack_limit));
            b_jcc_lab(&c->b, CC_A, bad);
            e_load32(e, JR_RCX, JR_R14, 0);
            e_test_f7(e, JR_RCX, (int32_t)CVM_OBJ_IMMORTAL);
            b_jcc_lab(&c->b, CC_NE, callee_done);
            e_cmp_ri(e, JR_RCX, 1);
            b_jcc_lab(&c->b, CC_NE, callee_done);
            b_jmp_lab(&c->b, bad);
            b_bind(&c->b, callee_done); /* immortal or rc>1 continue below */
            {
                int32_t skipdec = b_new_label(&c->b);
                e_test_f7(e, JR_RCX, (int32_t)CVM_OBJ_IMMORTAL);
                b_jcc_lab(&c->b, CC_NE, skipdec);
                e_add_ri(e, JR_RCX, -1);
                e_store32(e, JR_R14, 0, JR_RCX);
                b_bind(&c->b, skipdec);
            }
            e_mov_ri32(e, JR_RAX, (int32_t)CVM_UNBOUND);
            emit_store_slot(c, (int32_t)depth - (int32_t)argc - 1, JR_RAX);
            /* preset the callee frame's caller-consts field (cold-return
             * dispatch reads it to resume this frame), then enter. */
            e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, fp));
            e_imul_ri32(e, JR_RAX, JR_RAX, (int32_t)sizeof(CvmCallFrame));
            e_lea(e, JR_RDX, JR_R12, (int32_t)offsetof(CvmVM, frames));
            e_alu_rr(e, 0x01, JR_RDX, JR_RAX);
            e_load64(e, JR_RAX, JR_RBX, (int32_t)offsetof(CvmCodeObject, consts));
            e_store64(e, JR_RDX, (int32_t)offsetof(CvmCallFrame, consts), JR_RAX);
            /* preset entry_sysv registers, then direct native call */
            e_mov_rr(e, JR_RSI, JR_R14);
            e_lea(e, JR_RDX, JR_R13, slot_disp(c, (int32_t)depth - (int32_t)argc));
            e_load64(e, JR_RCX, JR_RBX, (int32_t)offsetof(CvmCodeObject, code));
            e_lea(e, JR_RCX, JR_RCX, (int32_t)((pc + 1) * 4u));
            e_lea(e, JR_R8, JR_R13, slot_disp(c, (int32_t)depth - (int32_t)argc - 1));
            e_mov_rr(e, JR_R9, JR_R13);
            e_mov_rr(e, JR_RDI, JR_R12);
            {
                int adj = (c->align_mod == 8);
                if (adj) { e_sub_ri(e, JR_RSP, 8); c->align_mod = 0; }
                b_call_entry(&c->b);
                if (adj) { e_add_ri(e, JR_RSP, 8); c->align_mod = 8; }
            }
            emit_store_slot(c, (int32_t)depth - (int32_t)argc - 1, JR_RAX);
            b_jmp_lab(&c->b, endop);
            b_bind(&c->b, bad);
            emit_deopt(c, pc, depth, SIDE_RESUME);
            b_bind(&c->b, endop);
            break;
        }
        case CVM_OP_LOAD_FAST_ATTR: {
            uint16_t reg = cvm_decode_argA(inst);
            int32_t bad = b_new_label(&c->b);
            int32_t endop = b_new_label(&c->b);
            emit_load_local(c, JR_RAX, reg, pc, depth);
            /* Guard obj is a CVM_OBJ_INSTANCE. */
            e_mov_rr(e, JR_RCX, JR_RAX);
            e_and_ri(e, JR_RCX, 7);
            e_cmp_ri(e, JR_RCX, 0);
            b_jcc_lab(&c->b, CC_NE, bad);
            e_cmp_mem8(e, JR_RAX, (int32_t)offsetof(CvmObjHeader, kind), CVM_OBJ_INSTANCE);
            b_jcc_lab(&c->b, CC_NE, bad);
            /* Load attr_pic[pc] and guard CVM_IC_INSTANCE_SLOT. */
            e_load64(e, JR_RDX, JR_RBX, (int32_t)offsetof(CvmCodeObject, attr_pic));
            e_test_rr(e, JR_RDX, JR_RDX);
            b_jcc_lab(&c->b, CC_E, bad);
            e_add_ri(e, JR_RDX, (int32_t)(pc * sizeof(CvmAttrPICEntry)));
            e_cmp_mem8(e, JR_RDX, (int32_t)offsetof(CvmAttrPICEntry, kind), CVM_IC_INSTANCE_SLOT);
            b_jcc_lab(&c->b, CC_NE, bad);
            /* Guard shape_id (hdr.aux) and monotonic type_version. */
            e_load16zw(e, JR_RCX, JR_RDX, (int32_t)offsetof(CvmAttrPICEntry, shape_id));
            e_load16zw(e, JR_R8, JR_RAX, (int32_t)offsetof(CvmObjHeader, aux));
            e_alu_rr(e, 0x39, JR_RCX, JR_R8);
            b_jcc_lab(&c->b, CC_NE, bad);
            e_load64(e, JR_R8, JR_RAX, (int32_t)offsetof(CvmInstance, type));
            e_load64(e, JR_R8, JR_R8, (int32_t)offsetof(CvmType, type_version));
            e_cmp_reg_mem64(e, JR_R8, JR_RDX, (int32_t)offsetof(CvmAttrPICEntry, type_ver));
            b_jcc_lab(&c->b, CC_NE, bad);
            /* Load slots[slot_idx], guard != CVM_UNBOUND, incref, store. */
            e_load16zw(e, JR_RCX, JR_RDX, (int32_t)offsetof(CvmAttrPICEntry, slot_idx));
            e_load64(e, JR_RAX, JR_RAX, (int32_t)offsetof(CvmInstance, slots));
            e_load64_idx(e, JR_RAX, JR_RAX, JR_RCX, 3, 0);
            e_cmp_ri(e, JR_RAX, (int32_t)CVM_UNBOUND);
            b_jcc_lab(&c->b, CC_E, bad);
            emit_incref(c, JR_RAX);
            emit_store_slot(c, depth, JR_RAX);
            b_jmp_lab(&c->b, endop);
            b_bind(&c->b, bad);
            emit_deopt(c, pc, depth, SIDE_RESUME);
            b_bind(&c->b, endop);
            break;
        }
        case CVM_OP_LOAD_GLOBAL_FAST: {
            uint16_t reg = cvm_decode_argC(inst);
            int32_t bad = b_new_label(&c->b);
            int32_t skip_bver = b_new_label(&c->b);
            int32_t endop = b_new_label(&c->b);
            /* Load local first (deopts cleanly on CVM_UNBOUND, respects pins). */
            emit_load_local(c, JR_R9, reg, pc, depth);
            /* Locate current frame f = &vm->frames[vm->fp - 1]. */
            e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, fp));
            e_add_ri(e, JR_RAX, -1);
            e_imul_ri32(e, JR_RAX, JR_RAX, (int32_t)sizeof(CvmCallFrame));
            e_lea(e, JR_R8, JR_R12, (int32_t)offsetof(CvmVM, frames));
            e_alu_rr(e, 0x01, JR_R8, JR_RAX);
            /* Load gdict = f->globals and ics = code->global_ic. */
            e_load64(e, JR_R10, JR_R8, (int32_t)offsetof(CvmCallFrame, globals));
            e_test_rr(e, JR_R10, JR_R10);
            b_jcc_lab(&c->b, CC_E, bad);
            e_load64(e, JR_RDX, JR_RBX, (int32_t)offsetof(CvmCodeObject, global_ic));
            e_test_rr(e, JR_RDX, JR_RDX);
            b_jcc_lab(&c->b, CC_E, bad);
            e_add_ri(e, JR_RDX, (int32_t)(pc * sizeof(CvmGlobalICEntry)));
            /* Guard valid, globals ptr, globals version, and builtins version. */
            e_cmp_mem8(e, JR_RDX, (int32_t)offsetof(CvmGlobalICEntry, valid), 0);
            b_jcc_lab(&c->b, CC_E, bad);
            e_cmp_reg_mem64(e, JR_R10, JR_RDX, (int32_t)offsetof(CvmGlobalICEntry, globals));
            b_jcc_lab(&c->b, CC_NE, bad);
            e_load32(e, JR_RAX, JR_R10, (int32_t)offsetof(CvmDict, version));
            e_cmp_reg_mem32(e, JR_RAX, JR_RDX, (int32_t)offsetof(CvmGlobalICEntry, gver));
            b_jcc_lab(&c->b, CC_NE, bad);
            e_load64(e, JR_R10, JR_R12, (int32_t)offsetof(CvmVM, builtins));
            e_alu_rr(e, 0x31, JR_RAX, JR_RAX);
            e_test_rr(e, JR_R10, JR_R10);
            b_jcc_lab(&c->b, CC_E, skip_bver);
            e_load32(e, JR_RAX, JR_R10, (int32_t)offsetof(CvmDict, version));
            b_bind(&c->b, skip_bver);
            e_cmp_reg_mem32(e, JR_RAX, JR_RDX, (int32_t)offsetof(CvmGlobalICEntry, bver));
            b_jcc_lab(&c->b, CC_NE, bad);
            /* Load cached_val, guard != CVM_UNBOUND and not a PEP 810 lazy placeholder. */
            e_load64(e, JR_RAX, JR_RDX, (int32_t)offsetof(CvmGlobalICEntry, cached_val));
            e_cmp_ri(e, JR_RAX, (int32_t)CVM_UNBOUND);
            b_jcc_lab(&c->b, CC_E, bad);
            {
                int32_t not_lazy = b_new_label(&c->b);
                e_mov_rr(e, JR_RCX, JR_RAX);
                e_and_ri(e, JR_RCX, 7);
                e_cmp_ri(e, JR_RCX, 0);
                b_jcc_lab(&c->b, CC_NE, not_lazy);
                e_cmp_mem8(e, JR_RAX, (int32_t)offsetof(CvmObjHeader, kind), CVM_OBJ_LAZY_IMPORT);
                b_jcc_lab(&c->b, CC_E, bad);
                b_bind(&c->b, not_lazy);
            }
            emit_incref(c, JR_RAX);
            emit_incref(c, JR_R9);
            emit_store_slot(c, depth, JR_RAX);
            emit_store_slot(c, depth + 1, JR_R9);
            b_jmp_lab(&c->b, endop);
            b_bind(&c->b, bad);
            emit_deopt(c, pc, depth, SIDE_RESUME);
            b_bind(&c->b, endop);
            break;
        }
        case CVM_OP_CALL_METHOD_PIC:
        case CVM_OP_CALL_METHOD_PIC_BUILTIN: {
            uint32_t argc = cvm_decode_argA(inst);
            int32_t ret_slot_idx = (int32_t)depth - (int32_t)argc - 1;
            int32_t check_exc = b_new_label(&c->b);
            int32_t do_resume = b_new_label(&c->b);
            int32_t endop = b_new_label(&c->b);
            /* Sync VM stack cursors before helper call; call_method_pic returns
             * CVM_UNBOUND with exc_pending==1 on exception (args already decref'd),
             * or CVM_UNBOUND with exc_pending==0 on PIC miss (args still owned). */
            emit_sync_cursors(c, (int32_t)depth);
            e_mov_rr(e, JR_RDI, JR_R12);                          /* vm */
            e_lea(e, JR_RSI, JR_R13, slot_disp(c, ret_slot_idx)); /* new_base */
            e_mov_ri32(e, JR_RDX, (int32_t)argc);                 /* argc */
            e_mov_rr(e, JR_RCX, JR_RBX);                          /* co */
            e_mov_ri32(e, JR_R8, (int32_t)pc);                    /* pc */
            {
                int adj = (c->align_mod == 8);
                if (adj) { e_sub_ri(e, JR_RSP, 8); c->align_mod = 0; }
                e_call_mem(e, JR_R12, (int32_t)offsetof(CvmVM, jit_call_method_pic));
                if (adj) { e_add_ri(e, JR_RSP, 8); c->align_mod = 8; }
            }
            e_cmp_ri(e, JR_RAX, (int32_t)CVM_UNBOUND);
            b_jcc_lab(&c->b, CC_E, check_exc);
            emit_store_slot(c, ret_slot_idx, JR_RAX);
            b_jmp_lab(&c->b, endop);
            b_bind(&c->b, check_exc);
            e_cmp_mem8(e, JR_R12, (int32_t)offsetof(CvmVM, exc_pending), 0);
            b_jcc_lab(&c->b, CC_E, do_resume);
            emit_deopt(c, pc, (uint16_t)ret_slot_idx, SIDE_UNWIND);
            b_bind(&c->b, do_resume);
            emit_deopt(c, pc, depth, SIDE_RESUME);
            b_bind(&c->b, endop);
            break;
        }
        case CVM_OP_RETURN:
            emit_load_slot(c, depth - 1, JR_RDI);
            emit_return(c, (int32_t)depth - 1);
            break;
        case CVM_OP_RETURN_CONST:
            emit_load_const(c, JR_RDI, bx);
            if (cvm_is_obj(code->consts[bx])) emit_incref(c, JR_RDI);
            emit_return(c, (int32_t)depth);
            break;
        case CVM_OP_RETURN_FAST:
            emit_load_local(c, JR_RDI, bx, pc, depth);
            if (!jit_is_pinned(c, bx)) emit_incref(c, JR_RDI);
            emit_return(c, (int32_t)depth);
            break;
        default:
            emit_deopt(c, pc, depth, SIDE_RESUME);
            break;
        }
    }
}

/* Deopt trampoline: eax = side index; r12/r13/rbx/rbp/r15 hold the top
 * level's VM, locals, code, pinned value and stub table. Stores pinned
 * registers for every live level, then jumps into the dispatch table. */
static void emit_trampoline(Ctx *c) {
    Emit *e = &c->b.emit;
    const CvmCodeObject *code = c->code;
    int32_t skip_pin = b_new_label(&c->b);
    int32_t loop = b_new_label(&c->b);
    int32_t nextit = b_new_label(&c->b);
    int32_t donesync = b_new_label(&c->b);
    int32_t keephandler = b_new_label(&c->b);
    int32_t pin2chk = b_new_label(&c->b);
    int32_t notunwind = b_new_label(&c->b);
    /* rcx = &side[idx] */
    e_load64(e, JR_RCX, JR_RBX, (int32_t)offsetof(CvmCodeObject, jit));
    e_load64(e, JR_RCX, JR_RCX, (int32_t)offsetof(CvmJitCode, deopt_map));
    e_imul_ri32(e, JR_RAX, JR_RAX, (int32_t)sizeof(CvmJitSideEntry));
    e_alu_rr(e, 0x01, JR_RCX, JR_RAX);
    e_store64(e, JR_RSP, 0, JR_RCX); /* save entry ptr in frame slot 0 */
    e_load16zw(e, JR_RDX, JR_RCX, (int32_t)offsetof(CvmJitSideEntry, kind));
    e_cmp_ri(e, JR_RDX, SIDE_ENTER);
    b_jcc_lab(&c->b, CC_E, skip_pin);
    emit_sync_pins(c);
    b_bind(&c->b, skip_pin);
    /* Preserve the outermost invoke wrapper's callee-saved registers: the
     * resume chain below clobbers them and the abandoned entry epilogue
     * never pops them. Copied now while the saved area is intact. */
    {
        int32_t nocopy = b_new_label(&c->b);
        e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, jit_invoke_depth));
        e_cmp_ri(e, JR_RAX, 1);
        b_jcc_lab(&c->b, CC_B, nocopy);
        e_cmp_ri(e, JR_RAX, 64);
        b_jcc_lab(&c->b, CC_AE, nocopy);
        e_add_ri(e, JR_RAX, -1);
        e_imul_ri32(e, JR_RAX, JR_RAX, 48);
        e_lea(e, JR_RDX, JR_R12, (int32_t)offsetof(CvmVM, jit_ctx));
        e_load64(e, JR_RDX, JR_RDX, (int32_t)offsetof(CvmJitCtx, saved_base));
        e_lea(e, JR_R8, JR_R12, (int32_t)offsetof(CvmVM, jit_saved_regs));
        e_alu_rr(e, 0x01, JR_R8, JR_RAX);
        for (int ri = 0; ri < 6; ri++) {
            e_load64(e, JR_R10, JR_RDX, ri * 8);
            e_store64(e, JR_R8, ri * 8, JR_R10);
        }
        b_bind(&c->b, nocopy);
    }
    /* Block re-entry while the interpreter runs the resumed activation:
     * nested invokes would nest without bound (each resumed level that
     * calls back in abandons another invoke frame). */
    e_inc_mem32(e, JR_R12, (int32_t)offsetof(CvmVM, jit_no_enter));
    /* sync lower levels: rcx = level+1 counter from depth-1 down to 1 */
    e_load32(e, JR_RCX, JR_R12, (int32_t)offsetof(CvmVM, jit_depth));
    e_cmp_ri(e, JR_RCX, 1);
    b_jcc_lab(&c->b, CC_BE, donesync);
    e_add_ri(e, JR_RCX, -1);
    b_bind(&c->b, loop);
    e_lea(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, jit_ctx));
    e_mov_rr(e, JR_RDX, JR_RCX);
    e_add_ri(e, JR_RDX, -1);
    e_shift_ri(e, 4, JR_RDX, 5);
    e_alu_rr(e, 0x01, JR_RAX, JR_RDX); /* rax = &ctx[L] */
    e_load64(e, JR_R9, JR_RAX, (int32_t)offsetof(CvmJitCtx, code));
    e_load64(e, JR_R10, JR_RAX, (int32_t)offsetof(CvmJitCtx, locals));
    e_lea(e, JR_RDX, JR_R12, (int32_t)offsetof(CvmVM, jit_ctx));
    e_mov_rr(e, JR_R8, JR_RCX);
    e_shift_ri(e, 4, JR_R8, 5);
    e_alu_rr(e, 0x01, JR_RDX, JR_R8);
    e_load64(e, JR_R11, JR_RDX, (int32_t)offsetof(CvmJitCtx, saved_base));
    e_load64(e, JR_R9, JR_RAX, (int32_t)offsetof(CvmJitCtx, code));
    e_load64(e, JR_RDX, JR_R9, (int32_t)offsetof(CvmCodeObject, jit));
    e_loads16(e, JR_RSI, JR_RDX, (int32_t)offsetof(CvmJitCode, pinned_local));
    e_cmp_ri(e, JR_RSI, 0);
    b_jcc_lab(&c->b, CC_L, pin2chk);
    e_load64(e, JR_RDX, JR_R11, 40); /* saved rbp at +40 from saved_base */
    e_store64_idx(e, JR_R10, JR_RSI, 3, 0, JR_RDX);
    b_bind(&c->b, pin2chk);
    e_load64(e, JR_R9, JR_RAX, (int32_t)offsetof(CvmJitCtx, code));
    e_load64(e, JR_RDX, JR_R9, (int32_t)offsetof(CvmCodeObject, jit));
    e_loads16(e, JR_RSI, JR_RDX, (int32_t)offsetof(CvmJitCode, pinned2_local));
    e_cmp_ri(e, JR_RSI, 0);
    b_jcc_lab(&c->b, CC_L, nextit);
    e_load64(e, JR_RDX, JR_R11, 0); /* saved r15 at +0 from base */
    e_store64_idx(e, JR_R10, JR_RSI, 3, 0, JR_RDX);
    b_bind(&c->b, nextit);
    e_cmp_ri(e, JR_RCX, 1);
    b_jcc_lab(&c->b, CC_E, donesync);
    e_add_ri(e, JR_RCX, -1);
    b_jmp_lab(&c->b, loop);
    b_bind(&c->b, donesync);
    /* materialise resume state */
    e_load64(e, JR_RCX, JR_RSP, 0); /* side entry */
    e_load32(e, JR_RSI, JR_RCX, (int32_t)offsetof(CvmJitSideEntry, pc));
    e_load64(e, JR_RAX, JR_RBX, (int32_t)offsetof(CvmCodeObject, code));
    e_lea_idx(e, JR_RSI, JR_RAX, JR_RSI, 2, 0); /* ip = &code[pc] */
    e_load32(e, JR_R9, JR_RSI, 0);             /* inst word at pc */
    e_add_ri(e, JR_RSI, 4);                    /* handlers receive ip past the word */
    e_load16zw(e, JR_RDX, JR_RCX, (int32_t)offsetof(CvmJitSideEntry, depth));
    e_load16zw(e, JR_RAX, JR_RBX, (int32_t)offsetof(CvmCodeObject, num_locals));
    e_alu_rr(e, 0x01, JR_RAX, JR_RDX);
    e_lea_idx(e, JR_RDX, JR_R13, JR_RAX, 3, 0); /* sp */
    /* The top frame's ip field stays the caller return address: cold
     * return dispatches through it, and unwind derives the faulting pc
     * from the ip argument instead. */
    e_load64(e, JR_R8, JR_RBX, (int32_t)offsetof(CvmCodeObject, consts));
    (void)notunwind;
    /* Resume through C helpers so dispatch entry gets the same pinned
     * register setup as any other C dispatch call. Both paths set the
     * landed flag, reset rsp to the invoke call site, call, and ret with
     * the sync activation's final result back into the invoke wrapper. */
    e_load64(e, JR_RCX, JR_RSP, 0);
    e_load16zw(e, JR_R11, JR_RCX, (int32_t)offsetof(CvmJitSideEntry, kind));
    e_cmp_ri(e, JR_R11, SIDE_UNWIND);
    b_jcc_lab(&c->b, CC_NE, keephandler);
    /* unwind kind: pinned regs + direct call to the unwind handler */
    e_mov_rr(e, JR_RCX, JR_R13);
    e_mov_rr(e, JR_R15, JR_RCX);
    e_mov_rr(e, JR_R14, JR_RDX);
    e_mov_rr(e, JR_R13, JR_RSI);
    e_inc_mem32(e, JR_R12, (int32_t)offsetof(CvmVM, jit_deopts));
    e_store_imm32_mem(e, JR_R12, (int32_t)offsetof(CvmVM, jit_landed), 1);
    e_store_imm32_mem(e, JR_R12, (int32_t)offsetof(CvmVM, jit_depth), 0);
    e_mov_rr(e, JR_RDI, JR_R12);
    e_load64(e, JR_RAX, JR_RSP, 40); /* helpers base */
    e_lea(e, JR_R11, JR_R12, (int32_t)offsetof(CvmVM, jit_ctx));
    e_load64(e, JR_R11, JR_R11, (int32_t)offsetof(CvmJitCtx, saved_rsp));
    e_mov_rr(e, JR_RSP, JR_R11);
    e_sub_ri(e, JR_RSP, 8);
    e_call_mem(e, JR_RAX, (int32_t)offsetof(CvmJitHelpers, unwind_exception));
    e_add_ri(e, JR_RSP, 8);
    e_dec_mem32(e, JR_R12, (int32_t)offsetof(CvmVM, jit_no_enter));
    {
        int32_t noskip = b_new_label(&c->b);
        e_mov_rr(e, JR_R10, JR_RAX); /* keep the result across the restore */
        e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, jit_invoke_depth));
        e_cmp_ri(e, JR_RAX, 1);
        b_jcc_lab(&c->b, CC_B, noskip);
        e_cmp_ri(e, JR_RAX, 64);
        b_jcc_lab(&c->b, CC_AE, noskip);
        e_add_ri(e, JR_RAX, -1);
        e_imul_ri32(e, JR_RAX, JR_RAX, 48);
        e_lea(e, JR_R11, JR_R12, (int32_t)offsetof(CvmVM, jit_saved_regs));
        e_alu_rr(e, 0x01, JR_R11, JR_RAX);
        e_load64(e, JR_R15, JR_R11, 0);
        e_load64(e, JR_R14, JR_R11, 8);
        e_load64(e, JR_R13, JR_R11, 16);
        e_load64(e, JR_RBX, JR_R11, 32);
        e_load64(e, JR_RBP, JR_R11, 40);
        e_load64(e, JR_R12, JR_R11, 24);
        e_mov_rr(e, JR_RAX, JR_R10);
        b_bind(&c->b, noskip);
    }
    e8(e, 0xC3); /* ret */
    b_bind(&c->b, keephandler);
    e_inc_mem32(e, JR_R12, (int32_t)offsetof(CvmVM, jit_deopts));
    e_store_imm32_mem(e, JR_R12, (int32_t)offsetof(CvmVM, jit_landed), 1);
    e_store_imm32_mem(e, JR_R12, (int32_t)offsetof(CvmVM, jit_depth), 0);
    e_mov_rr(e, JR_RDI, JR_R12);
    e_mov_rr(e, JR_RCX, JR_R13);
    e_load64(e, JR_RAX, JR_RSP, 40); /* helpers base */
    e_lea(e, JR_R11, JR_R12, (int32_t)offsetof(CvmVM, jit_ctx));
    e_load64(e, JR_R11, JR_R11, (int32_t)offsetof(CvmJitCtx, saved_rsp));
    e_mov_rr(e, JR_RSP, JR_R11);
    e_sub_ri(e, JR_RSP, 8);
    e_call_mem(e, JR_RAX, (int32_t)offsetof(CvmJitHelpers, resume_dispatch));
    e_add_ri(e, JR_RSP, 8);
    e_dec_mem32(e, JR_R12, (int32_t)offsetof(CvmVM, jit_no_enter));
    {
        int32_t noskip = b_new_label(&c->b);
        e_mov_rr(e, JR_R10, JR_RAX); /* keep the result across the restore */
        e_load32(e, JR_RAX, JR_R12, (int32_t)offsetof(CvmVM, jit_invoke_depth));
        e_cmp_ri(e, JR_RAX, 1);
        b_jcc_lab(&c->b, CC_B, noskip);
        e_cmp_ri(e, JR_RAX, 64);
        b_jcc_lab(&c->b, CC_AE, noskip);
        e_add_ri(e, JR_RAX, -1);
        e_imul_ri32(e, JR_RAX, JR_RAX, 48);
        e_lea(e, JR_R11, JR_R12, (int32_t)offsetof(CvmVM, jit_saved_regs));
        e_alu_rr(e, 0x01, JR_R11, JR_RAX);
        e_load64(e, JR_R15, JR_R11, 0);
        e_load64(e, JR_R14, JR_R11, 8);
        e_load64(e, JR_R13, JR_R11, 16);
        e_load64(e, JR_RBX, JR_R11, 32);
        e_load64(e, JR_RBP, JR_R11, 40);
        e_load64(e, JR_R12, JR_R11, 24);
        e_mov_rr(e, JR_RAX, JR_R10);
        b_bind(&c->b, noskip);
    }
    e8(e, 0xC3); /* ret */
    (void)code;
}

/* ------------------------------------------------------------ C runtime */

static void jit_decref_thunk(CvmVM *vm, CvmValue v) { cvm_decref(vm, v); }

static CvmValue jit_setup_range_thunk(CvmVM *vm, CvmValue *args, uint16_t count) {
    return cvm_setup_range_helper(vm, args, count);
}

CvmValue cvm_jit_resume_dispatch(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    return cvm_dispatch_table[inst >> 24](vm, ip, sp, locals, consts, inst);
}

static CvmValue jit_range1_thunk(CvmVM *vm, int64_t stop) {
    return cvm_from_obj(iter_alloc(vm, CVM_ITER_RANGE, 0, CVM_NONE, CVM_NONE, 0, stop, 1));
}

static uint16_t jit_builtin_recv_key(CvmValue receiver) {
    if (cvm_is_sstr(receiver)) return CVM_OBJ_STRING;
    if (cvm_is_obj(receiver)) {
        uint8_t k = cvm_as_obj(receiver)->kind;
        switch (k) {
        case CVM_OBJ_STRING:
        case CVM_OBJ_LIST:
        case CVM_OBJ_DICT:
        case CVM_OBJ_SET:
        case CVM_OBJ_FROZENSET:
        case CVM_OBJ_TUPLE:
        case CVM_OBJ_BYTES:
        case CVM_OBJ_SRE_PATTERN:
        case CVM_OBJ_SRE_MATCH:
            return (uint16_t)k;
        default:
            return 0U;
        }
    }
    return 0U;
}

__attribute__((noinline))
static CvmValue jit_call_method_pic_thunk(CvmVM *vm, CvmValue *new_base, uint32_t argc,
                                          const CvmCodeObject *co, uint32_t pc) {
    const CvmMethodPICEntry *pics = co->method_pic;
    if (pics == NULL || pc >= co->code_len) return CVM_UNBOUND;
    const CvmMethodPICEntry *e = &pics[pc];
    CvmValue receiver = new_base[0];
    if (e->kind == CVM_METHOD_IC_BUILTIN_DESCR) {
        uint16_t rkey = jit_builtin_recv_key(receiver);
        if (rkey == 0U || rkey != e->shape_id) return CVM_UNBOUND;
        CvmNativeFn descr_fn = (CvmNativeFn)(uintptr_t)e->target_fn;
        CvmValue *prev_sp = vm->sp_cursor;
        CvmValue *prev_loc = vm->active_locals;
        CvmValue res = descr_fn(vm, new_base, argc + 1U, NULL);
        for (uint32_t i = 0; i <= argc; i++) cvm_decref(vm, new_base[i]);
        vm->sp_cursor = prev_sp;
        vm->active_locals = prev_loc;
        return res;
    }
    if (e->kind == CVM_METHOD_IC_FUNC &&
        cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_INSTANCE) {
        const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(receiver);
        if (inst->hdr.aux != e->shape_id || inst->type->type_version != e->type_ver) {
            return CVM_UNBOUND;
        }
        CvmValue *prev_sp = vm->sp_cursor;
        CvmValue *prev_loc = vm->active_locals;
        CvmValue res = cvm_call_value(vm, e->target_fn, new_base, argc + 1U, NULL);
        for (uint32_t i = 0; i <= argc; i++) cvm_decref(vm, new_base[i]);
        vm->sp_cursor = prev_sp;
        vm->active_locals = prev_loc;
        return res;
    }
    return CVM_UNBOUND;
}

static uint64_t jit_now_ns(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (uint64_t)ts.tv_sec * 1000000000ULL + (uint64_t)ts.tv_nsec;
}

CvmValue cvm_jit_return_teardown(CvmVM *vm, CvmValue result, CvmValue *junk_top,
                                 CvmValue *locals) {
    uint32_t fp = vm->fp - 1;
    CvmCallFrame *f = &vm->frames[fp];
    uint16_t nloc = f->callee_num_locals;
    CvmValue *stack_base = locals + nloc + cvm_frame_cells_pad(f);
    vm->fp = fp;
    if (vm->jit_depth > 0) vm->jit_depth--;
    vm->sp_cursor = junk_top + 1;
    vm->active_locals = locals;
    while (junk_top > stack_base) {
        junk_top--;
        cvm_decref(vm, *junk_top);
    }
    for (uint16_t i = 0; i < nloc; i++) {
        cvm_decref(vm, locals[i]);
        locals[i] = CVM_UNBOUND;
    }
    if (f->cells_owned == 3U) {
        f->cells = NULL;
        f->num_cells = 0;
        f->cells_owned = 0;
    } else if (f->cells_owned != 0) {
        cvm_frame_free_cells(vm, f);
    }
    cvm_exc_pop_owned(vm, fp + 1U);
    if (f->stop_on_return) {
        return result;
    }
    vm->sp_cursor = f->ret_slot + 1;
    vm->active_locals = f->locals;
    return result;
}

/* The emitted blob sits 16 bytes into its arena so the entry point is never
 * at a page boundary: sanitizer-injected indirect-call checks read a cookie
 * word at entry-8, which must land on mapped (zero) pad, not fault. */
enum { JIT_ARENA_PAD = 16 };

static void *jit_arena_map(CvmVM *vm, const uint8_t *bytes, size_t len) {
    size_t total = ((len + JIT_ARENA_PAD) + 4095u) & ~(size_t)4095u;
    void *p = mmap(NULL, total, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    if (p == MAP_FAILED) return NULL;
    CvmJitArena *node = (CvmJitArena *)malloc(sizeof(CvmJitArena));
    if (!node) { munmap(p, total); return NULL; }
    memcpy((uint8_t *)p + JIT_ARENA_PAD, bytes, len);
    if (mprotect(p, total, PROT_READ | PROT_EXEC) != 0) {
        munmap(p, total);
        free(node);
        return NULL;
    }
    node->base = p;
    node->len = total;
    node->next = vm->jit_arenas;
    vm->jit_arenas = node;
    vm->jit_live_arenas++;
    return (uint8_t *)p + JIT_ARENA_PAD;
}

static int jit_compile(CvmVM *vm, CvmCodeObject *code, CvmJitCode *jit) {
    uint64_t t0 = jit_now_ns();
    Ctx c;
    memset(&c, 0, sizeof(c));
    c.vm = vm;
    c.code = code;
    c.jit = jit;
    c.num_locals = code->num_locals;
    c.pinned = -1;
    c.b.emit.cap = (size_t)code->code_len * 128u + 16384u;
    c.b.emit.buf = (uint8_t *)malloc(c.b.emit.cap);
    if (!c.b.emit.buf) return -1;
    for (uint32_t i = 0; i <= code->code_len; i++) c.b.pc_off[i] = -1;
    if (jit_depth_analysis(&c) != 0) { free(c.b.emit.buf); return -1; }
    c.pinned = jit_choose_pinned(code);
    c.pinned2 = jit_choose_pinned2(code, c.pinned);
    jit_choose_deref_cache(code, c.deref_cache);
    emit_entry(&c);
    emit_body(&c);
    c.b.pc_off[code->code_len] = (int32_t)c.b.emit.len;
    emit_trampoline(&c);
    if (c.b.err || c.b.emit.err || c.nsides > 0xFFFFu) {
        free(c.b.emit.buf); free(c.b.fixups); free(c.b.label_off);
        free(c.depth_before); free(c.sides);
        return -1;
    }
    if (b_resolve(&c.b, code->code_len) != 0) {
        free(c.b.emit.buf); free(c.b.fixups); free(c.b.label_off);
        free(c.depth_before); free(c.sides);
        return -1;
    }
    size_t bytes = c.b.emit.len;
    if (vm->jit_emitted_bytes + bytes > JIT_BUDGET_BYTES) {
        free(c.b.emit.buf); free(c.b.fixups); free(c.b.label_off);
        free(c.depth_before); free(c.sides);
        return -1;
    }
    void *arena = jit_arena_map(vm, c.b.emit.buf, bytes);
    free(c.b.emit.buf);
    free(c.b.fixups);
    free(c.b.label_off);
    free(c.depth_before);
    if (!arena) { free(c.sides); return -1; }
    jit->entry = arena;
    jit->deopt_stub = (uint8_t *)arena + (size_t)c.b.pc_off[code->code_len];
    jit->deopt_map = c.sides;
    jit->deopt_len = (uint32_t)c.nsides;
    jit->emitted_bytes = (uint16_t)bytes;
    jit->pinned_local = c.pinned;
    jit->pinned2_local = c.pinned2;
    vm->jit_emitted_bytes += bytes;
    vm->jit_compiled_funcs++;
    vm->jit_compile_ns += jit_now_ns() - t0;
    return 0;
}

void *cvm_jit_note_call(CvmVM *vm, CvmCodeObject *code) {
    if (!vm->jit_enabled) return NULL;
    if (!jit_eligible(code)) return NULL;
    CvmJitCode *jit = code->jit;
    if (jit == NULL) {
        jit = (CvmJitCode *)calloc(1, sizeof(CvmJitCode));
        if (!jit) return NULL;
        jit->pinned_local = -1;
        jit->pinned2_local = -1;
        code->jit = jit;
    }
    if (jit->state == 1) return jit->entry;
    if (jit->state == 2) return NULL;
    if (++jit->call_count < JIT_CALL_THRESHOLD) return NULL;
    if (jit_compile(vm, code, jit) != 0) {
        jit->state = 2;
        return NULL;
    }
    jit->state = 1;
    return jit->entry;
}

typedef CvmValue (*CvmJitEntryFn)(CvmVM *vm, CvmFunc *fn, CvmValue *locals,
                                  const uint32_t *ip, CvmValue *ret_slot,
                                  CvmValue *caller_locals);

/* The entry call crosses into generated code; keep sanitizer cookie checks
 * (which probe entry-8) out of this one call site. */
#if defined(__clang__) || defined(__GNUC__)
__attribute__((no_sanitize_address)) __attribute__((noinline))
#endif
static CvmValue jit_call_entry(CvmJitEntryFn entry, CvmVM *vm, CvmFunc *fn,
                               CvmValue *locals, const uint32_t *ip,
                               CvmValue *ret_slot, CvmValue *caller_locals) {
    return entry(vm, fn, locals, ip, ret_slot, caller_locals);
}

CvmJitInvokeResult cvm_jit_invoke(CvmVM *vm, CvmFunc *fn, CvmValue *arg_base, uint32_t argc,
                                  CvmValue *ret_slot, bool callee_on_stack,
                                  const uint32_t *caller_ip, CvmValue *caller_locals,
                                  const CvmValue *caller_consts, CvmValue *out_result) {
    CvmCodeObject *code = fn->code;
    if (!vm->jit_enabled || vm->jit_no_enter > 0 || code->jit == NULL || code->jit->entry == NULL) return CVM_JIT_NOT_HANDLED;
    if (argc != code->num_params) return CVM_JIT_NOT_HANDLED;
    if (fn->defaults != NULL || fn->kwdefaults != NULL) return CVM_JIT_NOT_HANDLED;
    if (code->cellvars_len != 0) return CVM_JIT_NOT_HANDLED;
    if (code->freevars_len > 0 && (fn->closure == NULL || fn->closure->len < code->freevars_len))
        return CVM_JIT_NOT_HANDLED;
    if (vm->fp >= vm->max_frames) return CVM_JIT_NOT_HANDLED;
    if (arg_base + code->num_locals + code->max_stack > vm->stack_limit) return CVM_JIT_NOT_HANDLED;
    uint32_t prev_landed = vm->jit_landed;
    vm->jit_landed = 0;
    if (vm->jit_invoke_depth < 64) vm->jit_invoke_depth++;
    cvm_incref(cvm_from_obj(fn)); /* owned across the outermost activation */
    if (callee_on_stack) {
        uint32_t rc = fn->hdr.refcnt;
        if ((rc & CVM_OBJ_IMMORTAL) == 0 && rc <= 1U) {
            if (vm->jit_invoke_depth > 0) vm->jit_invoke_depth--;
            cvm_decref(vm, cvm_from_obj(fn));
            vm->jit_landed = prev_landed;
            return CVM_JIT_NOT_HANDLED;
        }
        if ((rc & CVM_OBJ_IMMORTAL) == 0) fn->hdr.refcnt = rc - 1U;
        *ret_slot = CVM_UNBOUND;
    }
    vm->frames[vm->fp].consts = caller_consts; /* cold-return dispatch reads caller's */
    CvmValue res = jit_call_entry((CvmJitEntryFn)code->jit->entry, vm, fn, arg_base,
                                  caller_ip, ret_slot, caller_locals);
    if (vm->jit_landed) {
        if (vm->jit_invoke_depth > 0) vm->jit_invoke_depth--;
        vm->jit_landed = prev_landed;
        vm->jit_resume_result = res;
        vm->jit_resume_valid = 1;
        cvm_decref(vm, cvm_from_obj(fn));
        *out_result = res;
        return CVM_JIT_LANDED;
    }
    if (vm->jit_invoke_depth > 0) vm->jit_invoke_depth--;
    vm->jit_landed = prev_landed;
    cvm_decref(vm, cvm_from_obj(fn));
    *out_result = res;
    return CVM_JIT_HANDLED;
}

void cvm_jit_vm_init(CvmVM *vm) {
    const char *no = getenv("FYTHON_CVM_NO_JIT");
    const char *stats = getenv("FYTHON_CVM_JITSTATS");
    vm->jit_enabled = !(no != NULL && strcmp(no, "1") == 0);
    vm->jit_stats_enabled = (stats != NULL && strcmp(stats, "1") == 0);
    vm->jit_helpers.decref = jit_decref_thunk;
    vm->jit_helpers.setup_range = jit_setup_range_thunk;
    vm->jit_helpers.return_teardown = cvm_jit_return_teardown;
    vm->jit_helpers.dispatch_table = (const void *)cvm_dispatch_table;
    vm->jit_helpers.unwind_exception = (void *)cvm_unwind_exception;
    vm->jit_helpers.range1 = jit_range1_thunk;
    vm->jit_helpers.resume_dispatch = cvm_jit_resume_dispatch;
    vm->jit_call_method_pic = jit_call_method_pic_thunk;
}

void cvm_jit_vm_teardown(CvmVM *vm) {
    if (vm->jit_stats_enabled) {
        fprintf(stderr,
                "[FYTHON_CVM_JITSTATS] funcs=%llu bytes=%llu compile_ms=%.3f deopts=%llu arenas_live=%u\n",
                (unsigned long long)vm->jit_compiled_funcs,
                (unsigned long long)vm->jit_emitted_bytes,
                (double)vm->jit_compile_ns / 1e6,
                (unsigned long long)vm->jit_deopts,
                vm->jit_live_arenas);
    }
    while (vm->jit_arenas != NULL) {
        CvmJitArena *node = vm->jit_arenas;
        vm->jit_arenas = node->next;
        munmap(node->base, node->len);
        free(node);
        if (vm->jit_live_arenas > 0) vm->jit_live_arenas--;
    }
}

uint64_t cvm_jit_live_arenas(const CvmVM *vm) { return vm->jit_live_arenas; }

#else /* not x86_64 Linux: interpreter fallback, inert stubs */

void cvm_jit_vm_init(CvmVM *vm) { vm->jit_enabled = 0; }
void cvm_jit_vm_teardown(CvmVM *vm) { (void)vm; }
void *cvm_jit_note_call(CvmVM *vm, CvmCodeObject *code) { (void)vm; (void)code; return NULL; }
CvmJitInvokeResult cvm_jit_invoke(CvmVM *vm, CvmFunc *fn, CvmValue *arg_base, uint32_t argc,
                                  CvmValue *ret_slot, bool callee_on_stack,
                                  const uint32_t *caller_ip, CvmValue *caller_locals,
                                  const CvmValue *caller_consts, CvmValue *out_result) {
    (void)vm; (void)fn; (void)arg_base; (void)argc; (void)ret_slot;
    (void)callee_on_stack; (void)caller_ip; (void)caller_locals;
    (void)caller_consts; (void)out_result;
    return CVM_JIT_NOT_HANDLED;
}
uint64_t cvm_jit_live_arenas(const CvmVM *vm) { return vm->jit_live_arenas; }

#endif /* defined(__x86_64__) && defined(__linux__) */
