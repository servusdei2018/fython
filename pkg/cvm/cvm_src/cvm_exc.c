//go:build cvm && cgo

#include "../cvm_opcodes.h"
#include "../cvm_val.h"

#include <stdlib.h>

static void copy_cstr_trunc(char *dst, size_t dst_cap, const char *src) {
    if (dst_cap == 0) return;
    if (src == NULL) {
        dst[0] = '\0';
        return;
    }
    size_t n = strlen(src);
    if (n >= dst_cap) n = dst_cap - 1;
    memcpy(dst, src, n);
    dst[n] = '\0';
}

static bool val_eq_cstr_exc(CvmValue v, const char *s) {
    char tmp[7];
    const char *p = NULL;
    uint32_t len = 0;
    if (!cvm_str_view(v, tmp, &p, &len)) return false;
    size_t slen = strlen(s);
    return len == slen && (len == 0 || memcmp(p, s, len) == 0);
}

static CvmObjHeader *alloc_gc_exc_obj(CvmVM *vm, CvmObjKind kind, size_t payload_bytes) {
    size_t total = sizeof(CvmGCHead) + payload_bytes;
    uint8_t cls = 0;
    void *raw = cvm_raw_alloc(&vm->alloc, total, &cls);
    memset(raw, 0, total);
    CvmObjHeader *h = (CvmObjHeader *)((uint8_t *)raw + sizeof(CvmGCHead));
    cvm_hdr_init(h, kind, 0, cls, 0);
    cvm_gc_track(vm, h);
    return h;
}

CvmException *cvm_exception_new(CvmVM *vm, CvmType *exc_type, CvmTuple *args) {
    if (exc_type == NULL) exc_type = vm->type_runtime_error;
    CvmException *exc = (CvmException *)alloc_gc_exc_obj(vm, CVM_OBJ_EXC, sizeof(CvmException));
    exc->exc_type = exc_type;
    if (exc_type != NULL) cvm_incref(cvm_from_obj(exc_type));
    if (args != NULL) {
        exc->args = args;
        cvm_incref(cvm_from_obj(args));
    } else {
        exc->args = cvm_tuple_new(vm, 0);
    }
    exc->tb = CVM_NONE;
    exc->cause = CVM_NONE;
    exc->context = CVM_NONE;
    exc->stop_val = CVM_NONE;
    exc->suppress_context = 0;
    if (exc_type == vm->type_stop_iteration && exc->args != NULL && exc->args->hdr.aux > 0) {
        exc->stop_val = exc->args->items[0];
        cvm_incref(exc->stop_val);
    }
    return exc;
}

CvmException *cvm_exception_from_cstr(CvmVM *vm, CvmType *exc_type, const char *msg) {
    CvmTuple *args = NULL;
    if (msg != NULL && msg[0] != '\0') {
        args = cvm_tuple_new(vm, 1);
        args->items[0] = cvm_string_new(vm, msg, (uint32_t)strlen(msg));
    } else {
        args = cvm_tuple_new(vm, 0);
    }
    CvmException *exc = cvm_exception_new(vm, exc_type, args);
    cvm_decref(vm, cvm_from_obj(args));
    return exc;
}

CvmTraceback *cvm_traceback_new(CvmVM *vm, CvmValue tb_next, uint32_t lineno,
                                CvmValue funcname, CvmValue filename) {
    CvmTraceback *tb = (CvmTraceback *)alloc_gc_exc_obj(vm, CVM_OBJ_TRACEBACK, sizeof(CvmTraceback));
    tb->tb_next = tb_next;
    cvm_incref(tb_next);
    tb->tb_funcname = funcname;
    cvm_incref(funcname);
    tb->tb_filename = filename;
    cvm_incref(filename);
    tb->tb_lineno = lineno;
    tb->reserved = 0;
    return tb;
}

uint32_t cvm_code_ip_to_lineno(const CvmCodeObject *co, uint32_t pc) {
    if (co == NULL) return 0;
    if (co->line_table != NULL && co->line_len > 0) {
        /* Binary search or linear scan over line spans (StartIP <= pc < EndIP). */
        uint32_t lo = 0;
        uint32_t hi = co->line_len;
        while (lo < hi) {
            uint32_t mid = lo + (hi - lo) / 2U;
            const CvmLineSpan *ls = &co->line_table[mid];
            if (pc < ls->start_ip) {
                hi = mid;
            } else if (pc >= ls->end_ip) {
                lo = mid + 1U;
            } else {
                return ls->line;
            }
        }
        /* Fallback: linear scan in case spans are unsorted or overlap. */
        for (uint32_t i = 0; i < co->line_len; i++) {
            const CvmLineSpan *ls = &co->line_table[i];
            if (pc >= ls->start_ip && pc < ls->end_ip) {
                return ls->line;
            }
        }
    }
    return (uint32_t)co->first_lineno;
}

CvmType *cvm_exc_type_by_name(CvmVM *vm, const char *name) {
    if (name == NULL) return vm->type_runtime_error;
    if (strcmp(name, "AttributeError") == 0)      return vm->type_attribute_error;
    if (strcmp(name, "TypeError") == 0)           return vm->type_type_error;
    if (strcmp(name, "ValueError") == 0)          return vm->type_value_error;
    if (strcmp(name, "KeyError") == 0)            return vm->type_key_error;
    if (strcmp(name, "IndexError") == 0)          return vm->type_index_error;
    if (strcmp(name, "ZeroDivisionError") == 0)   return vm->type_zero_division_error;
    if (strcmp(name, "StopIteration") == 0)       return vm->type_stop_iteration;
    if (strcmp(name, "NameError") == 0)           return vm->type_name_error;
    if (strcmp(name, "UnboundLocalError") == 0)   return vm->type_unbound_local_error;
    if (strcmp(name, "RuntimeError") == 0)        return vm->type_runtime_error;
    if (strcmp(name, "RecursionError") == 0)      return vm->type_recursion_error;
    if (strcmp(name, "OverflowError") == 0)       return vm->type_overflow_error;
    if (strcmp(name, "NotImplementedError") == 0) return vm->type_not_implemented_error;
    if (strcmp(name, "AssertionError") == 0)      return vm->type_assertion_error;
    if (strcmp(name, "OSError") == 0)             return vm->type_os_error;
    if (strcmp(name, "ImportError") == 0)         return vm->type_import_error;
    if (strcmp(name, "ModuleNotFoundError") == 0) return vm->type_module_not_found_error;
    if (strcmp(name, "SyntaxError") == 0)         return vm->type_syntax_error;
    if (strcmp(name, "SystemExit") == 0)          return vm->type_system_exit;
    if (strcmp(name, "KeyboardInterrupt") == 0)   return vm->type_keyboard_interrupt;
    if (strcmp(name, "EOFError") == 0)            return vm->type_eof_error;
    if (strcmp(name, "MemoryError") == 0)         return vm->type_memory_error;
    if (strcmp(name, "UnicodeError") == 0)        return vm->type_unicode_error;
    if (strcmp(name, "UnicodeDecodeError") == 0)  return vm->type_unicode_decode_error;
    if (strcmp(name, "UnicodeEncodeError") == 0)  return vm->type_unicode_encode_error;
    if (strcmp(name, "FileNotFoundError") == 0)   return vm->type_file_not_found_error;
    if (strcmp(name, "PermissionError") == 0)     return vm->type_permission_error;
    if (strcmp(name, "TimeoutError") == 0)        return vm->type_timeout_error;
    if (strcmp(name, "StopAsyncIteration") == 0)  return vm->type_stop_async_iteration;
    if (strcmp(name, "Warning") == 0)             return vm->type_warning;
    if (strcmp(name, "DeprecationWarning") == 0)  return vm->type_deprecation_warning;
    if (strcmp(name, "UserWarning") == 0)         return vm->type_user_warning;
    if (strcmp(name, "RuntimeWarning") == 0)      return vm->type_runtime_warning;
    if (strcmp(name, "FutureWarning") == 0)       return vm->type_future_warning;
    if (strcmp(name, "LookupError") == 0)         return vm->type_lookup_error;
    if (strcmp(name, "ArithmeticError") == 0)     return vm->type_arithmetic_error;
    if (strcmp(name, "GeneratorExit") == 0)       return vm->type_generator_exit;
    if (strcmp(name, "Exception") == 0)           return vm->type_exception;
    if (strcmp(name, "BaseException") == 0)       return vm->type_base_exception;
    return vm->type_runtime_error;
}

static void sync_exc_strings(CvmVM *vm, CvmValue exc_obj) {
    CvmType *tp = cvm_val_type(vm, exc_obj);
    if (tp != NULL) {
        char tmp[7];
        const char *p = NULL;
        uint32_t len = 0;
        if (cvm_str_view(tp->name, tmp, &p, &len)) {
            size_t n = (len < sizeof(vm->exc_type) - 1) ? len : (sizeof(vm->exc_type) - 1);
            memcpy(vm->exc_type, p, n);
            vm->exc_type[n] = '\0';
        }
    }
    vm->exc_msg[0] = '\0';
    if (cvm_is_obj(exc_obj) && cvm_as_obj(exc_obj)->kind == CVM_OBJ_EXC) {
        CvmException *e = (CvmException *)cvm_as_obj(exc_obj);
        if (e->args != NULL && e->args->hdr.aux > 0) {
            CvmValue msg_v = cvm_val_to_str(vm, e->args->items[0]);
            char tmp[7];
            const char *p = NULL;
            uint32_t len = 0;
            if (cvm_str_view(msg_v, tmp, &p, &len)) {
                size_t n = (len < sizeof(vm->exc_msg) - 1) ? len : (sizeof(vm->exc_msg) - 1);
                memcpy(vm->exc_msg, p, n);
                vm->exc_msg[n] = '\0';
            }
            cvm_decref(vm, msg_v);
        }
    }
}

void cvm_set_exception(CvmVM *vm, const char *exc_type, const char *msg) {
    CvmType *tp = cvm_exc_type_by_name(vm, exc_type);
    CvmValue old = vm->exc_val;
    vm->exc_val = CVM_UNBOUND;
    if (old != CVM_UNBOUND) cvm_decref(vm, old);

    if (tp != NULL) {
        CvmException *exc = cvm_exception_from_cstr(vm, tp, msg);
        if (vm->active_exc != CVM_UNBOUND && vm->active_exc != CVM_NONE) {
            cvm_incref(vm->active_exc);
            cvm_decref(vm, exc->context);
            exc->context = vm->active_exc;
        }
        vm->exc_val = cvm_from_obj(exc);
    }
    vm->exc_pending = true;
    copy_cstr_trunc(vm->exc_type, sizeof(vm->exc_type), exc_type);
    copy_cstr_trunc(vm->exc_msg, sizeof(vm->exc_msg), msg);
}

void cvm_raise_exc(CvmVM *vm, CvmValue exc_obj) {
    CvmValue obj = exc_obj;
    bool owned = false;
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_TYPE) {
        CvmType *tp = (CvmType *)cvm_as_obj(obj);
        if ((tp->tp_flags & CVM_TPFLAG_IS_EXC) == 0 &&
            !cvm_type_is_subclass(tp, vm->type_base_exception)) {
            cvm_set_exception(vm, "TypeError", "exceptions must derive from BaseException");
            return;
        }
        obj = cvm_type_call(vm, tp, NULL, 0, NULL);
        if (obj == CVM_UNBOUND) return;
        owned = true;
    } else if (cvm_is_obj(obj)) {
        uint8_t k = cvm_as_obj(obj)->kind;
        if (k != CVM_OBJ_EXC) {
            CvmType *tp = cvm_val_type(vm, obj);
            if (tp == NULL || !cvm_type_is_subclass(tp, vm->type_base_exception)) {
                cvm_set_exception(vm, "TypeError", "exceptions must derive from BaseException");
                return;
            }
        }
    } else {
        cvm_set_exception(vm, "TypeError", "exceptions must derive from BaseException");
        return;
    }

    if (!owned) cvm_incref(obj);

    /* Implicit __context__ chaining when raising while another exception is active. */
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_EXC) {
        CvmException *e = (CvmException *)cvm_as_obj(obj);
        if (e->context == CVM_NONE && vm->active_exc != CVM_UNBOUND &&
            vm->active_exc != CVM_NONE && vm->active_exc != obj) {
            cvm_incref(vm->active_exc);
            cvm_decref(vm, e->context);
            e->context = vm->active_exc;
        }
    }

    CvmValue old = vm->exc_val;
    vm->exc_val = obj;
    if (old != CVM_UNBOUND) cvm_decref(vm, old);
    vm->exc_pending = true;
    sync_exc_strings(vm, obj);
}

void cvm_raise_stop_iteration(CvmVM *vm, CvmValue stop_val) {
    CvmTuple *args = NULL;
    if (stop_val != CVM_NONE) {
        args = cvm_tuple_new(vm, 1);
        cvm_incref(stop_val);
        args->items[0] = stop_val;
    } else {
        args = cvm_tuple_new(vm, 0);
    }
    CvmException *exc = cvm_exception_new(vm, vm->type_stop_iteration, args);
    cvm_decref(vm, cvm_from_obj(args));
    cvm_incref(stop_val);
    cvm_decref(vm, exc->stop_val);
    exc->stop_val = stop_val;

    CvmValue old = vm->exc_val;
    vm->exc_val = cvm_from_obj(exc);
    if (old != CVM_UNBOUND) cvm_decref(vm, old);
    vm->exc_pending = true;
    copy_cstr_trunc(vm->exc_type, sizeof(vm->exc_type), "StopIteration");
    vm->exc_msg[0] = '\0';
}

void cvm_clear_exception(CvmVM *vm) {
    vm->exc_pending = false;
    vm->exc_type[0] = '\0';
    vm->exc_msg[0] = '\0';
    if (vm->exc_val != CVM_UNBOUND) {
        CvmValue old = vm->exc_val;
        vm->exc_val = CVM_UNBOUND;
        cvm_decref(vm, old);
    }
}

bool cvm_exc_matches(CvmVM *vm, CvmValue exc_val, CvmValue target) {
    CvmType *exc_tp = cvm_val_type(vm, exc_val);
    if (CVM_UNLIKELY(exc_tp == NULL)) return false;
    if (CVM_LIKELY(cvm_is_obj(target))) {
        CvmObjHeader *th = cvm_as_obj(target);
        if (th->kind == CVM_OBJ_TYPE) {
            const CvmType *ttp = (const CvmType *)th;
            return (exc_tp == ttp) || cvm_type_is_subclass(exc_tp, ttp);
        }
        if (th->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)th;
            for (uint16_t i = 0; i < t->hdr.aux; i++) {
                CvmValue elem = t->items[i];
                if (cvm_is_obj(elem)) {
                    CvmObjHeader *eh = cvm_as_obj(elem);
                    if (eh->kind == CVM_OBJ_TYPE) {
                        const CvmType *etp = (const CvmType *)eh;
                        if (exc_tp == etp || cvm_type_is_subclass(exc_tp, etp)) {
                            return true;
                        }
                        continue;
                    }
                }
                if (cvm_exc_matches(vm, exc_val, elem)) {
                    return true;
                }
            }
            return false;
        }
    }
    return false;
}

void cvm_exc_push_info(CvmVM *vm, CvmValue exc_val) {
    if (vm->exc_stack_len == vm->exc_stack_cap) {
        uint32_t new_cap = (vm->exc_stack_cap == 0) ? 16U : (vm->exc_stack_cap * 2U);
        CvmValue *nb = (CvmValue *)realloc(vm->exc_stack, (size_t)new_cap * sizeof(CvmValue));
        if (!nb) abort();
        vm->exc_stack = nb;
        vm->exc_stack_cap = new_cap;
    }
    /* Move current active_exc onto exc_stack (steals ownership). */
    vm->exc_stack[vm->exc_stack_len++] = vm->active_exc;
    cvm_incref(exc_val);
    vm->active_exc = exc_val;
}

void cvm_exc_pop_info(CvmVM *vm) {
    CvmValue discarded = vm->active_exc;
    if (vm->exc_stack_len > 0) {
        vm->active_exc = vm->exc_stack[--vm->exc_stack_len];
    } else {
        vm->active_exc = CVM_UNBOUND;
    }
    if (discarded != CVM_UNBOUND) {
        cvm_decref(vm, discarded);
    }
}

void cvm_exc_prepend_tb(CvmVM *vm, CvmValue exc_val, const CvmCodeObject *co, uint32_t pc) {
    if (!cvm_is_obj(exc_val) || co == NULL) return;
    uint32_t lineno = cvm_code_ip_to_lineno(co, pc);
    CvmObjHeader *h = cvm_as_obj(exc_val);
    if (h->kind == CVM_OBJ_EXC) {
        CvmException *exc = (CvmException *)h;
        CvmTraceback *tb = cvm_traceback_new(vm, exc->tb, lineno, co->name, co->filename);
        CvmValue old_tb = exc->tb;
        exc->tb = cvm_from_obj(tb);
        cvm_decref(vm, old_tb);
    } else if (h->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)h;
        CvmValue k = cvm_string_new(vm, "__traceback__", 13);
        CvmValue cur_tb = CVM_NONE;
        uint16_t slot = 0;
        if (cvm_instance_get_slot(inst, k, &cur_tb, &slot)) {
            /* found in slot */
        } else if (inst->dict != NULL) {
            cvm_dict_get(inst->dict, k, &cur_tb);
        }
        CvmTraceback *tb = cvm_traceback_new(vm, cur_tb, lineno, co->name, co->filename);
        cvm_setattr(vm, exc_val, k, cvm_from_obj(tb));
        cvm_decref(vm, cvm_from_obj(tb));
        cvm_decref(vm, k);
    }
}

CvmValue cvm_exc_getattr(CvmVM *vm, CvmException *exc, CvmValue name) {
    if (val_eq_cstr_exc(name, "args")) {
        if (exc->args != NULL) {
            cvm_incref(cvm_from_obj(exc->args));
            return cvm_from_obj(exc->args);
        }
        return cvm_from_obj(cvm_tuple_new(vm, 0));
    }
    if (val_eq_cstr_exc(name, "__traceback__")) {
        cvm_incref(exc->tb);
        return exc->tb;
    }
    if (val_eq_cstr_exc(name, "__cause__")) {
        cvm_incref(exc->cause);
        return exc->cause;
    }
    if (val_eq_cstr_exc(name, "__context__")) {
        cvm_incref(exc->context);
        return exc->context;
    }
    if (val_eq_cstr_exc(name, "__suppress_context__")) {
        return cvm_from_bool(exc->suppress_context != 0);
    }
    if (val_eq_cstr_exc(name, "value") && exc->exc_type != NULL &&
        cvm_type_is_subclass(exc->exc_type, vm->type_stop_iteration)) {
        cvm_incref(exc->stop_val);
        return exc->stop_val;
    }
    if (exc->exc_type != NULL) {
        CvmValue found = cvm_type_lookup_mro(exc->exc_type, name);
        if (found != CVM_UNBOUND) {
            cvm_incref(found);
            return found;
        }
    }
    cvm_set_exception(vm, "AttributeError", "exception object has no such attribute");
    return CVM_UNBOUND;
}

CvmValue cvm_tb_getattr(CvmVM *vm, CvmTraceback *tb, CvmValue name) {
    if (val_eq_cstr_exc(name, "tb_lineno")) {
        return cvm_from_smi((int64_t)tb->tb_lineno);
    }
    if (val_eq_cstr_exc(name, "tb_next")) {
        cvm_incref(tb->tb_next);
        return tb->tb_next;
    }
    cvm_set_exception(vm, "AttributeError", "'traceback' object has no such attribute");
    return CVM_UNBOUND;
}

/*
 * GUARDRAIL 4: Tier A `except AttributeError: pass` zero-unwind fast path.
 * Lazily analyzes co->exc_table for pc and caches the jump target and stack depth.
 * Strictly guarded by globals->version and vm->builtins->version so shadowing
 * AttributeError (e.g. `AttributeError = CustomErr`) falls back to full unwinding.
 */
bool cvm_tier_a_check_attr_miss(CvmVM *vm, CvmCodeObject *co, uint32_t pc,
                                CvmDict *globals, int32_t *out_target_ip,
                                int32_t *out_stack_depth) {
    if (co == NULL || co->exc_len == 0 || pc >= co->code_len) {
        return false;
    }
    if (co->tier_a_attr == NULL) {
        co->tier_a_attr = (CvmTierAAttrEntry *)calloc(co->code_len, sizeof(CvmTierAAttrEntry));
        if (co->tier_a_attr == NULL) abort();
    }
    CvmTierAAttrEntry *e = &co->tier_a_attr[pc];
    if (CVM_UNLIKELY(!e->checked)) {
        e->checked = 1;
        e->target_ip = -1;
        e->target_stack_depth = 0;
        e->ver_valid = 0;

        /* Find innermost matching exc_table entry for pc. */
        const CvmExcEntry *best = NULL;
        for (uint32_t i = 0; i < co->exc_len; i++) {
            const CvmExcEntry *ex = &co->exc_table[i];
            if ((int32_t)pc >= ex->start_ip && (int32_t)pc < ex->end_ip) {
                if (best == NULL ||
                    (ex->end_ip - ex->start_ip) < (best->end_ip - best->start_ip)) {
                    best = ex;
                }
            }
        }
        if (best != NULL && !best->push_lasti && best->target_ip >= 0) {
            uint32_t tip = (uint32_t)best->target_ip;
            /*
             * Match compiler-emitted `except AttributeError: pass`:
             *   tip+0: OP_DUP_TOP
             *   tip+1: OP_LOAD_GLOBAL or OP_LOAD_NAME "AttributeError"
             *   tip+2: OP_CHECK_EXC_MATCH
             *   tip+3: OP_JUMP_IF_FALSE
             *   tip+4: OP_PUSH_EXC_INFO
             *   tip+5: OP_POP_TOP
             *   tip+6: OP_POP_EXCEPT
             *   tip+7: OP_JUMP dest (optional)
             */
            if (tip + 7 <= co->code_len) {
                uint32_t i0 = co->code[tip + 0];
                uint32_t i1 = co->code[tip + 1];
                uint32_t i2 = co->code[tip + 2];
                uint32_t i3 = co->code[tip + 3];
                uint32_t i4 = co->code[tip + 4];
                uint32_t i5 = co->code[tip + 5];
                uint32_t i6 = co->code[tip + 6];
                uint8_t op1 = cvm_decode_op(i1);
                uint16_t bx1 = cvm_decode_argBx(i1);
                if (cvm_decode_op(i0) == CVM_OP_DUP_TOP &&
                    (op1 == CVM_OP_LOAD_GLOBAL || op1 == CVM_OP_LOAD_NAME) &&
                    bx1 < co->consts_len &&
                    val_eq_cstr_exc(co->consts[bx1], "AttributeError") &&
                    cvm_decode_op(i2) == CVM_OP_CHECK_EXC_MATCH &&
                    cvm_decode_op(i3) == CVM_OP_JUMP_IF_FALSE &&
                    cvm_decode_op(i4) == CVM_OP_PUSH_EXC_INFO &&
                    cvm_decode_op(i5) == CVM_OP_POP_TOP &&
                    cvm_decode_op(i6) == CVM_OP_POP_EXCEPT) {
                    int32_t dest = (int32_t)(tip + 7);
                    if (tip + 7 < co->code_len && cvm_decode_op(co->code[tip + 7]) == CVM_OP_JUMP) {
                        dest = (int32_t)cvm_decode_argBx(co->code[tip + 7]);
                    }
                    e->target_ip = dest;
                    e->target_stack_depth = best->target_stack_depth;
                    e->check_type_error = 0;
                }
            }
            /*
             * Also match compiler-emitted `except (TypeError, AttributeError): pass`
             * (or `(AttributeError, TypeError)`):
             *   tip+0: OP_DUP_TOP
             *   tip+1: OP_LOAD_GLOBAL or OP_LOAD_NAME "TypeError" / "AttributeError"
             *   tip+2: OP_LOAD_GLOBAL or OP_LOAD_NAME "AttributeError" / "TypeError"
             *   tip+3: OP_BUILD_TUPLE 2
             *   tip+4: OP_CHECK_EXC_MATCH
             *   tip+5: OP_JUMP_IF_FALSE
             *   tip+6: OP_PUSH_EXC_INFO
             *   tip+7: OP_POP_TOP
             *   tip+8: OP_POP_EXCEPT
             *   tip+9: OP_JUMP dest (optional)
             */
            if (e->target_ip < 0 && tip + 9 <= co->code_len) {
                uint32_t i0 = co->code[tip + 0];
                uint32_t i1 = co->code[tip + 1];
                uint32_t i2 = co->code[tip + 2];
                uint32_t i3 = co->code[tip + 3];
                uint32_t i4 = co->code[tip + 4];
                uint32_t i5 = co->code[tip + 5];
                uint32_t i6 = co->code[tip + 6];
                uint32_t i7 = co->code[tip + 7];
                uint32_t i8 = co->code[tip + 8];
                uint8_t op1 = cvm_decode_op(i1);
                uint8_t op2 = cvm_decode_op(i2);
                uint16_t bx1 = cvm_decode_argBx(i1);
                uint16_t bx2 = cvm_decode_argBx(i2);
                if (cvm_decode_op(i0) == CVM_OP_DUP_TOP &&
                    (op1 == CVM_OP_LOAD_GLOBAL || op1 == CVM_OP_LOAD_NAME) &&
                    (op2 == CVM_OP_LOAD_GLOBAL || op2 == CVM_OP_LOAD_NAME) &&
                    bx1 < co->consts_len && bx2 < co->consts_len &&
                    cvm_decode_op(i3) == CVM_OP_BUILD_TUPLE && cvm_decode_argBx(i3) == 2 &&
                    cvm_decode_op(i4) == CVM_OP_CHECK_EXC_MATCH &&
                    cvm_decode_op(i5) == CVM_OP_JUMP_IF_FALSE &&
                    cvm_decode_op(i6) == CVM_OP_PUSH_EXC_INFO &&
                    cvm_decode_op(i7) == CVM_OP_POP_TOP &&
                    cvm_decode_op(i8) == CVM_OP_POP_EXCEPT) {
                    bool pair_ok =
                        (val_eq_cstr_exc(co->consts[bx1], "TypeError") &&
                         val_eq_cstr_exc(co->consts[bx2], "AttributeError")) ||
                        (val_eq_cstr_exc(co->consts[bx1], "AttributeError") &&
                         val_eq_cstr_exc(co->consts[bx2], "TypeError"));
                    if (pair_ok) {
                        int32_t dest = (int32_t)(tip + 9);
                        if (tip + 9 < co->code_len && cvm_decode_op(co->code[tip + 9]) == CVM_OP_JUMP) {
                            dest = (int32_t)cvm_decode_argBx(co->code[tip + 9]);
                        }
                        e->target_ip = dest;
                        e->target_stack_depth = best->target_stack_depth;
                        e->check_type_error = 1;
                    }
                }
            }
        }
    }

    if (e->target_ip < 0) {
        return false;
    }

    /* Guard against shadowing in globals or builtins via dict version counters. */
    uint32_t gver = (globals != NULL) ? globals->version : 0U;
    uint32_t bver = (vm->builtins != NULL) ? vm->builtins->version : 0U;
    if (CVM_UNLIKELY(!e->ver_valid || e->globals_ver != gver || e->builtins_ver != bver)) {
        CvmValue attr_err_name = cvm_string_new(vm, "AttributeError", 14);
        CvmValue v = CVM_UNBOUND;
        bool ok = true;
        if (globals != NULL && cvm_dict_get(globals, attr_err_name, &v)) {
            /* Shadowed in globals unless it literally points to builtin AttributeError. */
            if (v != cvm_from_obj(vm->type_attribute_error)) {
                ok = false;
            }
        }
        if (ok) {
            if (vm->builtins == NULL || !cvm_dict_get(vm->builtins, attr_err_name, &v) ||
                v != cvm_from_obj(vm->type_attribute_error)) {
                ok = false;
            }
        }
        cvm_decref(vm, attr_err_name);
        if (ok && e->check_type_error) {
            CvmValue type_err_name = cvm_string_new(vm, "TypeError", 9);
            if (globals != NULL && cvm_dict_get(globals, type_err_name, &v)) {
                if (v != cvm_from_obj(vm->type_type_error)) {
                    ok = false;
                }
            }
            if (ok) {
                if (vm->builtins == NULL || !cvm_dict_get(vm->builtins, type_err_name, &v) ||
                    v != cvm_from_obj(vm->type_type_error)) {
                    ok = false;
                }
            }
            cvm_decref(vm, type_err_name);
        }
        if (!ok) {
            e->ver_valid = 0;
            return false;
        }
        e->globals_ver = gver;
        e->builtins_ver = bver;
        e->ver_valid = 1;
    }

    *out_target_ip = e->target_ip;
    *out_stack_depth = e->target_stack_depth;
    return true;
}

void cvm_exc_destroy(CvmVM *vm) {
    cvm_clear_exception(vm);
    if (vm->active_exc != CVM_UNBOUND) {
        CvmValue old = vm->active_exc;
        vm->active_exc = CVM_UNBOUND;
        cvm_decref(vm, old);
    }
    if (vm->exc_stack != NULL) {
        for (uint32_t i = 0; i < vm->exc_stack_len; i++) {
            if (vm->exc_stack[i] != CVM_UNBOUND) {
                cvm_decref(vm, vm->exc_stack[i]);
            }
        }
        free(vm->exc_stack);
        vm->exc_stack = NULL;
        vm->exc_stack_len = 0;
        vm->exc_stack_cap = 0;
    }
}
