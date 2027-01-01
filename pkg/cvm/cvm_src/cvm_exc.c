//go:build cvm && cgo

#include "../cvm_opcodes.h"
#include "../cvm_val.h"

#include <errno.h>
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
    char tmp[8];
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
    if (exc_type == vm->type_stop_iteration && exc->args != NULL && exc->args->len > 0) {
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
                                CvmValue funcname, CvmValue filename,
                                CvmValue code, uint32_t lasti,
                                CvmValue globals_v, CvmValue locals_v) {
    CvmTraceback *tb = (CvmTraceback *)alloc_gc_exc_obj(vm, CVM_OBJ_TRACEBACK, sizeof(CvmTraceback));
    tb->tb_next = tb_next;
    cvm_incref(tb_next);
    tb->tb_funcname = funcname;
    cvm_incref(funcname);
    tb->tb_filename = filename;
    cvm_incref(filename);
    tb->code = code;
    cvm_incref(code);
    tb->tb_lineno = lineno;
    tb->tb_lasti = lasti * 2U;
    tb->tb_globals = globals_v;
    if (globals_v != CVM_UNBOUND) cvm_incref(globals_v);
    tb->tb_locals = locals_v;
    if (locals_v != CVM_UNBOUND) cvm_incref(locals_v);
    return tb;
}

CvmFrameObj *cvm_frame_obj_new(CvmVM *vm, CvmValue code, CvmValue globals_v,
                               CvmValue locals_v, CvmValue back,
                               int64_t lineno, int64_t lasti) {
    CvmFrameObj *fr = (CvmFrameObj *)alloc_gc_exc_obj(vm, CVM_OBJ_FRAME, sizeof(CvmFrameObj));
    fr->code = code;
    if (code != CVM_UNBOUND) cvm_incref(code);
    fr->globals = globals_v;
    if (globals_v != CVM_UNBOUND) cvm_incref(globals_v);
    fr->locals = locals_v;
    if (locals_v != CVM_UNBOUND) cvm_incref(locals_v);
    fr->back = back;
    if (back != CVM_UNBOUND) cvm_incref(back);
    fr->lineno = lineno;
    fr->lasti = lasti;
    return fr;
}

CvmValue cvm_exc_tb_locals_snapshot(CvmVM *vm, const CvmCodeObject *co,
                                    const CvmValue *locals, uint16_t nlocals) {
    if (vm == NULL || co == NULL || locals == NULL || co->varnames == NULL ||
        co->varnames_len == 0) {
        return CVM_UNBOUND;
    }
    uint32_t nmap = co->varnames_len < (uint32_t)nlocals ? co->varnames_len : (uint32_t)nlocals;
    if (nmap == 0) return CVM_UNBOUND;
    /* Allocating the snapshot dict must not trigger a GC pass while the
     * unwinding stack cursors still describe the raising frame. Disable
     * automatic collection for the bounded snapshot allocation only. */
    bool gc_was_enabled = vm->gc.enabled;
    vm->gc.enabled = false;
    CvmDict *snap = cvm_dict_new(vm, nmap > 0 ? nmap : 1);
    for (uint32_t i = 0; i < nmap; i++) {
        CvmValue v = locals[i];
        if (v == CVM_UNBOUND) continue;
        char tt[8]; const char *tp2 = NULL; uint32_t tl2 = 0;
        if (cvm_str_view(co->varnames[i], tt, &tp2, &tl2) &&
            tl2 >= 6 && memcmp(tp2, ".temp_", 6) == 0) continue;
        cvm_dict_set(vm, snap, co->varnames[i], v);
    }
    vm->gc.enabled = gc_was_enabled;
    return cvm_from_obj(snap);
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

CvmType *cvm_exc_type_lookup(CvmVM *vm, const char *name) {
    if (name == NULL) return NULL;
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
    if (strcmp(name, "BufferError") == 0)         return vm->type_buffer_error;
    if (strcmp(name, "FloatingPointError") == 0)  return vm->type_floating_point_error;
    if (strcmp(name, "ReferenceError") == 0)      return vm->type_reference_error;
    if (strcmp(name, "SystemError") == 0)         return vm->type_system_error;
    if (strcmp(name, "IndentationError") == 0)    return vm->type_indentation_error;
    if (strcmp(name, "TabError") == 0)            return vm->type_tab_error;
    if (strcmp(name, "UnicodeTranslateError") == 0) return vm->type_unicode_translate_error;
    if (strcmp(name, "UnsupportedOperation") == 0) return vm->type_unsupported_operation;
    if (strcmp(name, "Exception") == 0)           return vm->type_exception;
    if (strcmp(name, "BaseException") == 0)       return vm->type_base_exception;
    if (strcmp(name, "BaseExceptionGroup") == 0)  return vm->type_base_excgroup;
    if (strcmp(name, "ExceptionGroup") == 0)      return vm->type_excgroup;
    if (strcmp(name, "ValueError") == 0)          return vm->type_value_error;
    if (vm->builtins != NULL) {
        CvmValue nm = cvm_string_new(vm, name, (uint32_t)strlen(name));
        CvmValue tv = CVM_UNBOUND;
        bool found = cvm_dict_get_str(vm->builtins, nm, &tv);
        cvm_decref(vm, nm);
        if (found && cvm_is_obj(tv) && cvm_as_obj(tv)->kind == CVM_OBJ_TYPE) {
            CvmType *t = (CvmType *)cvm_as_obj(tv);
            if (cvm_type_is_subclass(t, vm->type_base_exception)) return t;
        }
    }
    return NULL;
}

__attribute__((noinline))
bool cvm_exc_is_oserror(CvmVM *vm) {
    if (vm == NULL || !vm->exc_pending) return false;
    CvmType *target = vm->type_os_error;
    if (target == NULL) return false;
    CvmValue ev = vm->exc_val;
    if (ev != CVM_UNBOUND && ev != CVM_NONE && cvm_is_obj(ev)) {
        CvmType *et = NULL;
        if (cvm_as_obj(ev)->kind == CVM_OBJ_EXC) {
            et = ((CvmException *)cvm_as_obj(ev))->exc_type;
        } else {
            et = cvm_val_type(vm, ev);
        }
        if (et != NULL) return cvm_type_is_subclass(et, target);
    }
    return strcmp(vm->exc_type, "OSError") == 0;
}

CvmType *cvm_exc_type_by_name(CvmVM *vm, const char *name) {
    CvmType *found = cvm_exc_type_lookup(vm, name);
    return (found != NULL) ? found : vm->type_runtime_error;
}

static void sync_exc_strings(CvmVM *vm, CvmValue exc_obj) {
    CvmType *tp = cvm_val_type(vm, exc_obj);
    if (tp != NULL) {
        char tmp[8];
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
        if (e->args != NULL && e->args->len > 0) {
            CvmValue arg0 = e->args->items[0];
            char tmp[8];
            const char *p = NULL;
            uint32_t len = 0;
            if (cvm_str_view(arg0, tmp, &p, &len)) {
                size_t n = (len < sizeof(vm->exc_msg) - 1) ? len : (sizeof(vm->exc_msg) - 1);
                memcpy(vm->exc_msg, p, n);
                vm->exc_msg[n] = '\0';
            }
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

/* Set a pending exception from an already-built exception value (owned ref
 * transferred), used for Go-host proxy exceptions with no native type. */
void cvm_set_exception_val(CvmVM *vm, CvmValue exc_val, const char *exc_type, const char *msg) {
    CvmValue old = vm->exc_val;
    vm->exc_val = CVM_UNBOUND;
    if (old != CVM_UNBOUND) cvm_decref(vm, old);
    vm->exc_val = exc_val;
    vm->exc_pending = true;
    copy_cstr_trunc(vm->exc_type, sizeof(vm->exc_type), exc_type);
    copy_cstr_trunc(vm->exc_msg, sizeof(vm->exc_msg), msg);
}

bool cvm_instance_exc_chain(CvmVM *vm, CvmValue obj, CvmValue active, bool is_cause) {
    if (!cvm_is_obj(obj) || cvm_as_obj(obj)->kind != CVM_OBJ_INSTANCE) return false;
    if (active == CVM_UNBOUND || active == CVM_NONE || active == obj) return false;
    CvmType *tp = cvm_val_type(vm, obj);
    if (tp == NULL || (tp->tp_flags & CVM_TPFLAG_IS_EXC) == 0) return false;
    CvmValue k = cvm_string_new(vm, is_cause ? "__cause__" : "__context__", is_cause ? 9 : 11);
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
    CvmValue cur = CVM_NONE;
    bool has_cur = cvm_instance_get_slot(inst, k, &cur, NULL);
    bool set = (!has_cur || cur == CVM_NONE || cur == CVM_UNBOUND);
    if (set) cvm_instance_set_slot(vm, inst, k, active, NULL, NULL);
    if (is_cause && set) {
        CvmValue ks = cvm_string_new(vm, "__suppress_context__", 20);
        cvm_instance_set_slot(vm, inst, ks, CVM_TRUE, NULL, NULL);
        cvm_decref(vm, ks);
    }
    cvm_decref(vm, k);
    return set;
}

void cvm_raise_exc(CvmVM *vm, CvmValue exc_obj) {
    CvmValue obj = exc_obj;
    bool owned = false;
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_GO_PROXY) {
        /* Go-host proxy exception class or instance: validate by delegating
         * the subclass/instance check to the Go host (cold path only). */
        CvmValue base = cvm_from_obj(vm->type_base_exception);
        int r = cvm_proxy_issubclass(vm, obj, base);
        if (r < 0) return;
        if (r > 0) {
            obj = cvm_call_value(vm, obj, NULL, 0, NULL);
            if (obj == CVM_UNBOUND) return;
            owned = true;
        } else {
            r = cvm_proxy_isinstance(vm, obj, base);
            if (r < 0) return;
            if (r == 0) {
                cvm_set_exception(vm, "TypeError", "exceptions must derive from BaseException");
                return;
            }
        }
    } else if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_TYPE) {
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
    } else if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
        (void)cvm_instance_exc_chain(vm, obj, vm->active_exc, false);
        if (vm->exc_pending) cvm_clear_exception(vm);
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
        /* Go-host proxy exceptions / targets: delegate to the Go host.
         * Gated strictly on CVM_OBJ_GO_PROXY so native exceptions pay
         * zero overhead (tuple targets fall through to the loop below,
         * which recurses per element). */
        if (th->kind != CVM_OBJ_TUPLE &&
            ((cvm_is_obj(exc_val) && cvm_as_obj(exc_val)->kind == CVM_OBJ_GO_PROXY) ||
             th->kind == CVM_OBJ_GO_PROXY)) {
            int r = cvm_proxy_isinstance(vm, exc_val, target);
            if (r < 0) {
                cvm_clear_exception(vm);
                return false;
            }
            return r != 0;
        }
        if (th->kind == CVM_OBJ_TYPE) {
            const CvmType *ttp = (const CvmType *)th;
            return (exc_tp == ttp) || cvm_type_is_subclass(exc_tp, ttp);
        }
        if (th->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)th;
            bool exc_is_proxy = cvm_is_obj(exc_val) && cvm_as_obj(exc_val)->kind == CVM_OBJ_GO_PROXY;
            for (uint32_t i = 0; i < t->len; i++) {
                CvmValue elem = t->items[i];
                if (cvm_is_obj(elem)) {
                    CvmObjHeader *eh = cvm_as_obj(elem);
                    if (eh->kind == CVM_OBJ_TYPE) {
                        const CvmType *etp = (const CvmType *)eh;
                        if (exc_tp == etp || cvm_type_is_subclass(exc_tp, etp)) {
                            return true;
                        }
                        if (!exc_is_proxy) {
                            continue;
                        }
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

static void cvm_exc_stack_push_raw(CvmVM *vm, CvmValue val, uint32_t owner_fp) {
    if (vm->exc_stack_len == vm->exc_stack_cap) {
        uint32_t new_cap = (vm->exc_stack_cap == 0) ? 16U : (vm->exc_stack_cap * 2U);
        CvmExcStackEntry *nb = (CvmExcStackEntry *)realloc(vm->exc_stack,
                                                           (size_t)new_cap * sizeof(CvmExcStackEntry));
        if (!nb) abort();
        vm->exc_stack = nb;
        vm->exc_stack_cap = new_cap;
    }
    vm->exc_stack[vm->exc_stack_len].val = val;
    vm->exc_stack[vm->exc_stack_len].owner_fp = owner_fp;
    vm->exc_stack[vm->exc_stack_len].pad = 0;
    vm->exc_stack_len++;
    vm->exc_top_fp = owner_fp;
}

static void cvm_exc_stack_recompute_top(CvmVM *vm) {
    vm->exc_top_fp = (vm->exc_stack_len > 0)
        ? vm->exc_stack[vm->exc_stack_len - 1].owner_fp : 0;
}

void cvm_exc_push_info(CvmVM *vm, CvmValue exc_val) {
    /* Move current active_exc onto exc_stack (steals ownership), tagged
     * with the executing frame's 1-based fp. */
    cvm_exc_stack_push_raw(vm, vm->active_exc, vm->fp);
    cvm_incref(exc_val);
    vm->active_exc = exc_val;
}

void cvm_exc_pop_info(CvmVM *vm) {
    CvmValue discarded = vm->active_exc;
    if (vm->exc_stack_len > 0) {
        vm->active_exc = vm->exc_stack[--vm->exc_stack_len].val;
    } else {
        vm->active_exc = CVM_UNBOUND;
    }
    cvm_exc_stack_recompute_top(vm);
    if (discarded != CVM_UNBOUND) {
        cvm_decref(vm, discarded);
    }
}

/* Pop every exc_stack entry owned by frame_no or deeper. Each pop_info
 * decrefs the discarded active and restores the previous one, so after
 * the loop active_exc is exactly the value live at frame entry -- the
 * same net effect as the old per-frame snapshot/restore, with no
 * snapshot incref ever taken. Used on cold return and on unwind past a
 * frame whose POP_EXCEPT never ran. */
void cvm_exc_pop_owned(CvmVM *vm, uint32_t frame_no) {
    while (vm->exc_stack_len > 0 && vm->exc_top_fp >= frame_no) {
        cvm_exc_pop_info(vm);
    }
}

/* Generator suspend (yield): move the top contiguous segment of entries
 * owned by the yielding frame into generator-owned storage (refs
 * transferred, no decref) so the resumer runs with a clean stack.
 * Refcounts: entry refs move slot->storage; storage takes one new incref
 * on active_exc; vm->active_exc becomes the deepest transferred entry
 * (its ref moves storage->active, storage keeps no copy). */
void cvm_gen_exc_detach(CvmVM *vm, CvmGenerator *gen) {
    uint32_t fp = vm->fp;
    uint32_t n = 0;
    while (n < vm->exc_stack_len &&
           vm->exc_stack[vm->exc_stack_len - 1U - n].owner_fp == fp) {
        n++;
    }
    if (n == 0 && vm->active_exc == CVM_UNBOUND) {
        /* Common suspend (await/yield outside any except): no exception
         * state to save; exc_stack_saved stays CVM_NONE so reattach is
         * a no-op. */
        gen->saved_exc_len = 0;
        return;
    }
    cvm_incref(vm->active_exc);
    gen->exc_stack_saved = vm->active_exc;
    if (n == 0) {
        gen->saved_exc_len = 0;
        return;
    }
    if (gen->saved_exc_cap < n) {
        CvmValue *nb = (CvmValue *)realloc(gen->saved_exc_stack, (size_t)n * sizeof(CvmValue));
        if (!nb) abort();
        gen->saved_exc_stack = nb;
        gen->saved_exc_cap = n;
    }
    uint32_t base = vm->exc_stack_len - n;
    for (uint32_t i = 0; i < n; i++) {
        gen->saved_exc_stack[i] = vm->exc_stack[base + i].val;
    }
    gen->saved_exc_len = n;
    {
        CvmValue old_active = gen->exc_stack_saved;
        vm->active_exc = gen->saved_exc_stack[0];
        /* Storage took its own incref above; the pre-detach active ref
         * (from push_info) is orphaned by the active_exc replacement. */
        if (old_active != CVM_UNBOUND && old_active != CVM_NONE &&
            old_active != gen->saved_exc_stack[0]) {
            cvm_decref(vm, old_active);
        }
    }
    vm->exc_stack_len = base;
    cvm_exc_stack_recompute_top(vm);
}

/* Generator resume: inverse of detach, at the (possibly different) resume
 * depth. Entry 0 is synthesized from the resumer's current active_exc
 * (ref transferred into the slot; the stored yield-time entry 0 owns no
 * ref -- it was transferred to vm->active_exc at detach), entries 1..n-1
 * and the stored active transfer back. With n == 0 a single synthetic
 * entry still rebases active_exc so the generator's exit pop_owned
 * restores the resumer's active. */
void cvm_gen_exc_reattach(CvmVM *vm, CvmGenerator *gen, uint32_t frame_no) {
    if (gen->exc_stack_saved == CVM_NONE) {
        return; /* never detached (fresh or already reattached) */
    }
    CvmValue saved_active = gen->exc_stack_saved;
    gen->exc_stack_saved = CVM_NONE;
    uint32_t n = gen->saved_exc_len;
    cvm_exc_stack_push_raw(vm, vm->active_exc, frame_no);
    if (n > 0) {
        /* Entry 0's ref was transferred to vm->active_exc at detach, so
         * the stored copy owns nothing; just drop it (no decref). */
        for (uint32_t i = 1; i < n; i++) {
            cvm_exc_stack_push_raw(vm, gen->saved_exc_stack[i], frame_no);
        }
    }
    vm->active_exc = saved_active;
    free(gen->saved_exc_stack);
    gen->saved_exc_stack = NULL;
    gen->saved_exc_len = 0;
    gen->saved_exc_cap = 0;
}

void cvm_exc_prepend_tb(CvmVM *vm, CvmValue exc_val, const CvmCodeObject *co, uint32_t pc,
                        CvmValue globals_v, CvmValue locals_v) {
    if (!cvm_is_obj(exc_val) || co == NULL) return;
    uint32_t lineno = cvm_code_ip_to_lineno(co, pc);
    CvmObjHeader *h = cvm_as_obj(exc_val);
    if (h->kind == CVM_OBJ_EXC) {
        CvmException *exc = (CvmException *)h;
        CvmTraceback *tb = cvm_traceback_new(vm, exc->tb, lineno, co->name, co->filename, cvm_from_obj((void *)co), pc, globals_v, locals_v);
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
        CvmTraceback *tb = cvm_traceback_new(vm, cur_tb, lineno, co->name, co->filename, cvm_from_obj((void *)co), pc, globals_v, locals_v);
        cvm_instance_set_slot(vm, inst, k, cvm_from_obj(tb), NULL, NULL);
        cvm_decref(vm, cvm_from_obj(tb));
        cvm_decref(vm, k);
    }
}

bool cvm_excgroup_is_group(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_EXC) return false;
    CvmException *exc = (CvmException *)cvm_as_obj(v);
    return exc->exc_type != NULL && cvm_type_is_subclass(exc->exc_type, vm->type_base_excgroup);
}

CvmValue cvm_excgroup_new(CvmVM *vm, CvmType *cls, CvmValue msg, const CvmValue *items, uint32_t n) {
    if (cls == NULL) cls = vm->type_excgroup;
    CvmTuple *excs = cvm_tuple_new(vm, n);
    for (uint32_t i = 0; i < n; i++) {
        cvm_incref(items[i]);
        excs->items[i] = items[i];
    }
    CvmTuple *args = cvm_tuple_new(vm, 2);
    cvm_incref(msg);
    args->items[0] = msg;
    args->items[1] = cvm_from_obj(excs);
    CvmException *exc = cvm_exception_new(vm, cls, args);
    cvm_decref(vm, cvm_from_obj(args));
    return cvm_from_obj(exc);
}

static bool excgroup_is_str_val(CvmValue v) {
    return cvm_is_sstr(v) ||
           (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_STRING);
}

static bool excgroup_item_is_baseexc(CvmValue v) {
    if (!cvm_is_obj(v)) return false;
    uint8_t k = cvm_as_obj(v)->kind;
    return k == CVM_OBJ_EXC || k == CVM_OBJ_INSTANCE || k == CVM_OBJ_GO_PROXY;
}

CvmValue cvm_excgroup_tp_call(CvmVM *vm, CvmValue callable, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmType *cls = vm->type_excgroup;
    if (cvm_is_obj(callable) && cvm_as_obj(callable)->kind == CVM_OBJ_TYPE) {
        cls = (CvmType *)cvm_as_obj(callable);
    }
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "ExceptionGroup requires a message and a sequence of exceptions");
        return CVM_UNBOUND;
    }
    if (!excgroup_is_str_val(args[0])) {
        cvm_set_exception(vm, "TypeError", "argument 1 must be str");
        return CVM_UNBOUND;
    }
    CvmValue *items = NULL;
    uint32_t n = 0;
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_LIST) {
        CvmList *lst = (CvmList *)cvm_as_obj(args[1]);
        items = lst->items;
        n = lst->len;
    } else if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_TUPLE) {
        CvmTuple *tup = (CvmTuple *)cvm_as_obj(args[1]);
        items = tup->items;
        n = tup->len;
    } else {
        cvm_set_exception(vm, "TypeError", "second argument (exceptions) must be a sequence");
        return CVM_UNBOUND;
    }
    if (n == 0) {
        cvm_set_exception(vm, "ValueError", "second argument (exceptions) must be a non-empty sequence");
        return CVM_UNBOUND;
    }
    bool all_exception = true;
    for (uint32_t i = 0; i < n; i++) {
        CvmValue e = items[i];
        bool item_ok = false;
        bool item_exception = false;
        if (excgroup_item_is_baseexc(e)) {
            if (cvm_is_obj(e) && cvm_as_obj(e)->kind == CVM_OBJ_GO_PROXY) {
                int r1 = cvm_proxy_isinstance(vm, e, cvm_from_obj(vm->type_base_exception));
                if (r1 < 0) return CVM_UNBOUND;
                if (r1 != 0) {
                    int r2 = cvm_proxy_isinstance(vm, e, cvm_from_obj(vm->type_exception));
                    if (r2 < 0) return CVM_UNBOUND;
                    item_ok = true;
                    item_exception = (r2 != 0);
                }
            } else {
                CvmType *et = cvm_val_type(vm, e);
                item_ok = et != NULL && cvm_type_is_subclass(et, vm->type_base_exception);
                item_exception = item_ok && cvm_type_is_subclass(et, vm->type_exception);
            }
        }
        if (!item_ok) {
            cvm_set_exception(vm, "ValueError", "Item in exceptions is not a BaseException");
            return CVM_UNBOUND;
        }
        if (!item_exception) all_exception = false;
    }
    if (cvm_type_is_subclass(cls, vm->type_excgroup) && !all_exception) {
        cvm_set_exception(vm, "TypeError", "Cannot nest BaseExceptions in an ExceptionGroup");
        return CVM_UNBOUND;
    }
    if (cls == vm->type_base_excgroup && all_exception) cls = vm->type_excgroup;
    return cvm_excgroup_new(vm, cls, args[0], items, n);
}

static bool excgroup_pred(CvmVM *vm, CvmValue cond, CvmValue exc, bool *out) {
    *out = false;
    if (cvm_is_obj(cond) && cvm_as_obj(cond)->kind == CVM_OBJ_TYPE) {
        if (cvm_is_obj(exc) && cvm_as_obj(exc)->kind == CVM_OBJ_GO_PROXY) {
            int r = cvm_proxy_isinstance(vm, exc, cond);
            if (r < 0) return false;
            *out = r != 0;
            return true;
        }
        CvmType *et = cvm_val_type(vm, exc);
        *out = et != NULL && cvm_type_is_subclass(et, (CvmType *)cvm_as_obj(cond));
        return true;
    }
    if (cvm_is_obj(cond) && cvm_as_obj(cond)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *tup = (CvmTuple *)cvm_as_obj(cond);
        if (cvm_is_obj(exc) && cvm_as_obj(exc)->kind == CVM_OBJ_GO_PROXY) {
            for (uint32_t i = 0; i < tup->len; i++) {
                CvmValue it = tup->items[i];
                if (cvm_is_obj(it) && cvm_as_obj(it)->kind == CVM_OBJ_TYPE) {
                    int r = cvm_proxy_isinstance(vm, exc, it);
                    if (r < 0) return false;
                    if (r != 0) { *out = true; return true; }
                }
            }
            return true;
        }
        CvmType *et = cvm_val_type(vm, exc);
        if (et == NULL) return true;
        for (uint32_t i = 0; i < tup->len; i++) {
            CvmValue it = tup->items[i];
            if (cvm_is_obj(it) && cvm_as_obj(it)->kind == CVM_OBJ_TYPE &&
                cvm_type_is_subclass(et, (CvmType *)cvm_as_obj(it))) {
                *out = true;
                return true;
            }
        }
        return true;
    }
    CvmValue r = cvm_call_value(vm, cond, &exc, 1, NULL);
    if (r == CVM_UNBOUND) return false;
    *out = cvm_val_truthy(r);
    cvm_decref(vm, r);
    return true;
}

static CvmType *cvm_excgroup_derive(CvmVM *vm, CvmException *src, const CvmValue *items, uint32_t n) {
    if (src->exc_type == vm->type_base_excgroup) {
        bool all_exc = true;
        for (uint32_t i = 0; i < n; i++) {
            CvmType *et = cvm_val_type(vm, items[i]);
            if (et == NULL || !cvm_type_is_subclass(et, vm->type_exception)) {
                all_exc = false;
                break;
            }
        }
        if (all_exc) return vm->type_excgroup;
    }
    return src->exc_type;
}

static bool excgroup_partition(CvmVM *vm, CvmValue cond, const CvmValue *items, uint32_t n,
                               CvmValue **out_match, uint32_t *out_nmatch,
                               CvmValue **out_rest, uint32_t *out_nrest) {
    CvmValue *match = NULL, *rest = NULL;
    uint32_t nmatch = 0, nrest = 0, cmatch = 0, crest = 0;
    for (uint32_t i = 0; i < n; i++) {
        CvmValue e = items[i];
        bool matched = false;
        if (!excgroup_pred(vm, cond, e, &matched)) {
            for (uint32_t j = 0; j < nmatch; j++) cvm_decref(vm, match[j]);
            for (uint32_t j = 0; j < nrest; j++) cvm_decref(vm, rest[j]);
            free(match);
            free(rest);
            return false;
        }
        if (matched) {
            if (nmatch == cmatch) {
                cmatch = cmatch ? cmatch * 2 : 4;
                match = (CvmValue *)realloc(match, (size_t)cmatch * sizeof(CvmValue));
                if (!match) abort();
            }
            cvm_incref(e);
            match[nmatch++] = e;
            continue;
        }
        if (cvm_excgroup_is_group(vm, e)) {
            CvmException *sub = (CvmException *)cvm_as_obj(e);
            CvmValue *sm = NULL, *sr = NULL;
            uint32_t nsm = 0, nsr = 0;
            CvmTuple *sub_excs = sub->args->items[1] != CVM_UNBOUND &&
                                 cvm_is_obj(sub->args->items[1]) &&
                                 cvm_as_obj(sub->args->items[1])->kind == CVM_OBJ_TUPLE
                                     ? (CvmTuple *)cvm_as_obj(sub->args->items[1]) : NULL;
            bool ok = sub_excs != NULL &&
                        excgroup_partition(vm, cond, sub_excs->items, sub_excs->len,
                                           &sm, &nsm, &sr, &nsr);
            if (!ok) {
                for (uint32_t j = 0; j < nmatch; j++) cvm_decref(vm, match[j]);
                for (uint32_t j = 0; j < nrest; j++) cvm_decref(vm, rest[j]);
                free(match);
                free(rest);
                free(sm);
                free(sr);
                return false;
            }
            if (nsm > 0) {
                CvmType *dt = cvm_excgroup_derive(vm, sub, sm, nsm);
                CvmValue sub_match = cvm_excgroup_new(vm, dt, sub->args->items[0], sm, nsm);
                for (uint32_t j = 0; j < nsm; j++) cvm_decref(vm, sm[j]);
                if (nmatch == cmatch) {
                    cmatch = cmatch ? cmatch * 2 : 4;
                    match = (CvmValue *)realloc(match, (size_t)cmatch * sizeof(CvmValue));
                    if (!match) abort();
                }
                match[nmatch++] = sub_match;
            }
            if (nsr > 0) {
                CvmType *dt = cvm_excgroup_derive(vm, sub, sr, nsr);
                CvmValue sub_rest = cvm_excgroup_new(vm, dt, sub->args->items[0], sr, nsr);
                for (uint32_t j = 0; j < nsr; j++) cvm_decref(vm, sr[j]);
                if (nrest == crest) {
                    crest = crest ? crest * 2 : 4;
                    rest = (CvmValue *)realloc(rest, (size_t)crest * sizeof(CvmValue));
                    if (!rest) abort();
                }
                rest[nrest++] = sub_rest;
            }
            free(sm);
            free(sr);
            continue;
        }
        if (nrest == crest) {
            crest = crest ? crest * 2 : 4;
            rest = (CvmValue *)realloc(rest, (size_t)crest * sizeof(CvmValue));
            if (!rest) abort();
        }
        cvm_incref(e);
        rest[nrest++] = e;
    }
    *out_match = match;
    *out_nmatch = nmatch;
    *out_rest = rest;
    *out_nrest = nrest;
    return true;
}

bool cvm_excgroup_split(CvmVM *vm, CvmValue group, CvmValue cond, CvmValue *out_match, CvmValue *out_rest) {
    *out_match = CVM_NONE;
    *out_rest = CVM_NONE;
    if (!cvm_excgroup_is_group(vm, group)) {
        cvm_set_exception(vm, "TypeError", "expected an exception group");
        return false;
    }
    if (cvm_is_obj(cond) && cvm_as_obj(cond)->kind == CVM_OBJ_GO_PROXY) {
        int r = cvm_proxy_issubclass(vm, cond, cvm_from_obj(vm->type_base_exception));
        if (r < 0) return false;
        if (r == 0) {
            cvm_set_exception(vm, "TypeError", "expected a BaseException subclass");
            return false;
        }
    } else if (cvm_is_obj(cond) && cvm_as_obj(cond)->kind == CVM_OBJ_TYPE) {
        if (!cvm_type_is_subclass((CvmType *)cvm_as_obj(cond), vm->type_base_exception)) {
            cvm_set_exception(vm, "TypeError", "expected a BaseException subclass");
            return false;
        }
    } else if (cvm_is_obj(cond) && cvm_as_obj(cond)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *tup = (CvmTuple *)cvm_as_obj(cond);
        for (uint32_t i = 0; i < tup->len; i++) {
            CvmValue it = tup->items[i];
            bool ok_it = false;
            if (cvm_is_obj(it) && cvm_as_obj(it)->kind == CVM_OBJ_TYPE) {
                ok_it = cvm_type_is_subclass((CvmType *)cvm_as_obj(it), vm->type_base_exception);
            } else if (cvm_is_obj(it) && cvm_as_obj(it)->kind == CVM_OBJ_GO_PROXY) {
                int rr = cvm_proxy_issubclass(vm, it, cvm_from_obj(vm->type_base_exception));
                if (rr < 0) return false;
                ok_it = rr != 0;
            }
            if (!ok_it) {
                cvm_set_exception(vm, "TypeError", "expected a tuple of BaseException subclasses");
                return false;
            }
        }
        if (tup->len == 0) {
            cvm_set_exception(vm, "TypeError", "expected a tuple of BaseException subclasses");
            return false;
        }
    } else {
        uint8_t k = cvm_is_obj(cond) ? cvm_as_obj(cond)->kind : 0xFF;
        if (!(k == CVM_OBJ_FUNC || k == CVM_OBJ_BUILTIN_FN || k == CVM_OBJ_BOUND_METHOD ||
              k == CVM_OBJ_INSTANCE || k == CVM_OBJ_PARTIAL || k == CVM_OBJ_GO_PROXY ||
              k == CVM_OBJ_LRU_CACHE)) {
            cvm_set_exception(vm, "TypeError", "expected an exception type, tuple of exception types, or callable");
            return false;
        }
    }
    CvmException *exc = (CvmException *)cvm_as_obj(group);
    CvmTuple *excs = (CvmTuple *)cvm_as_obj(exc->args->items[1]);
    CvmValue *match = NULL, *rest = NULL;
    uint32_t nmatch = 0, nrest = 0;
    if (!excgroup_partition(vm, cond, excs->items, excs->len, &match, &nmatch, &rest, &nrest)) {
        return false;
    }
    if (nmatch > 0) {
        CvmType *dt = cvm_excgroup_derive(vm, exc, match, nmatch);
        *out_match = cvm_excgroup_new(vm, dt, exc->args->items[0], match, nmatch);
    }
    if (nrest > 0) {
        CvmType *dt = cvm_excgroup_derive(vm, exc, rest, nrest);
        *out_rest = cvm_excgroup_new(vm, dt, exc->args->items[0], rest, nrest);
    }
    for (uint32_t i = 0; i < nmatch; i++) cvm_decref(vm, match[i]);
    for (uint32_t i = 0; i < nrest; i++) cvm_decref(vm, rest[i]);
    free(match);
    free(rest);
    return true;
}

static CvmValue excgroup_m_split(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "split() requires a condition argument");
        return CVM_UNBOUND;
    }
    CvmValue match = CVM_NONE, rest = CVM_NONE;
    if (!cvm_excgroup_split(vm, args[0], args[1], &match, &rest)) return CVM_UNBOUND;
    CvmTuple *t = cvm_tuple_new(vm, 2);
    t->items[0] = match;
    t->items[1] = rest;
    return cvm_from_obj(t);
}

static CvmValue excgroup_m_subgroup(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "subgroup() requires a condition argument");
        return CVM_UNBOUND;
    }
    CvmValue match = CVM_NONE, rest = CVM_NONE;
    if (!cvm_excgroup_split(vm, args[0], args[1], &match, &rest)) return CVM_UNBOUND;
    cvm_decref(vm, rest);
    return match;
}

void cvm_excgroup_register_methods(CvmVM *vm) {
    CvmValue k1 = cvm_string_new(vm, "split", 5);
    CvmMethodDescr *md1 = cvm_method_descr_new(vm, excgroup_m_split, k1, vm->type_base_excgroup);
    cvm_dict_set(vm, vm->type_base_excgroup->dict, k1, cvm_from_obj(md1));
    cvm_decref(vm, cvm_from_obj(md1));
    cvm_decref(vm, k1);
    CvmValue k2 = cvm_string_new(vm, "subgroup", 8);
    CvmMethodDescr *md2 = cvm_method_descr_new(vm, excgroup_m_subgroup, k2, vm->type_base_excgroup);
    cvm_dict_set(vm, vm->type_base_excgroup->dict, k2, cvm_from_obj(md2));
    cvm_decref(vm, cvm_from_obj(md2));
    cvm_decref(vm, k2);
}

CvmValue cvm_exc_with_traceback(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "with_traceback() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue self = args[0];
    CvmValue tb = args[1];
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_EXC) {
        CvmException *exc = (CvmException *)cvm_as_obj(self);
        cvm_decref(vm, exc->tb);
        cvm_incref(tb);
        exc->tb = tb;
    } else if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        CvmValue k = cvm_string_new(vm, "__traceback__", 13);
        cvm_instance_set_slot(vm, (CvmInstance *)cvm_as_obj(self), k, tb, NULL, NULL);
        cvm_decref(vm, k);
    } else {
        cvm_set_exception(vm, "TypeError", "with_traceback() argument must be a traceback object");
        return CVM_UNBOUND;
    }
    cvm_incref(self);
    return self;
}

CvmValue cvm_exc_add_note(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "add_note() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue self = args[0];
    CvmValue k = cvm_string_new(vm, "__notes__", 9);
    CvmValue notes = CVM_UNBOUND;
    bool is_exc = cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_EXC;
    if (is_exc) {
        CvmException *exc = (CvmException *)cvm_as_obj(self);
        if (exc->dict == NULL) exc->dict = cvm_dict_new(vm, 4);
        if (!cvm_dict_get(exc->dict, k, &notes)) {
            notes = cvm_from_obj(cvm_list_new(vm, 4));
            cvm_dict_set(vm, exc->dict, k, notes);
        } else {
            cvm_incref(notes);
        }
    } else if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        notes = cvm_getattr(vm, self, k);
        if (notes == CVM_UNBOUND) {
            cvm_clear_exception(vm);
            notes = cvm_from_obj(cvm_list_new(vm, 4));
            if (!cvm_instance_set_slot(vm, (CvmInstance *)cvm_as_obj(self), k, notes, NULL, NULL)) {
                cvm_decref(vm, k);
                cvm_decref(vm, notes);
                return CVM_UNBOUND;
            }
        }
    } else {
        cvm_decref(vm, k);
        cvm_set_exception(vm, "TypeError", "add_note() argument must be an exception");
        return CVM_UNBOUND;
    }
    cvm_decref(vm, k);
    if (cvm_is_obj(notes) && cvm_as_obj(notes)->kind == CVM_OBJ_LIST) {
        cvm_list_append(vm, (CvmList *)cvm_as_obj(notes), args[1]);
    }
    cvm_decref(vm, notes);
    return CVM_NONE;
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
    if (exc->exc_type != NULL && cvm_type_is_subclass(exc->exc_type, vm->type_base_excgroup) &&
        exc->args != NULL && exc->args->len >= 2) {
        if (val_eq_cstr_exc(name, "message")) {
            cvm_incref(exc->args->items[0]);
            return exc->args->items[0];
        }
        if (val_eq_cstr_exc(name, "exceptions")) {
            cvm_incref(exc->args->items[1]);
            return exc->args->items[1];
        }
    }
    if (val_eq_cstr_exc(name, "__dict__")) {
        if (exc->dict == NULL) exc->dict = cvm_dict_new(vm, 4);
        cvm_incref(cvm_from_obj(exc->dict));
        return cvm_from_obj(exc->dict);
    }
    if (exc->dict != NULL) {
        CvmValue dv = CVM_UNBOUND;
        if (cvm_dict_get(exc->dict, name, &dv)) {
            cvm_incref(dv);
            return dv;
        }
    }
    if (exc->exc_type != NULL && vm->type_import_error != NULL &&
        cvm_type_is_subclass(exc->exc_type, vm->type_import_error)) {
        if (val_eq_cstr_exc(name, "msg")) {
            if (exc->args != NULL && exc->args->len == 1) {
                cvm_incref(exc->args->items[0]);
                return exc->args->items[0];
            }
            return CVM_NONE;
        }
        if (val_eq_cstr_exc(name, "name") || val_eq_cstr_exc(name, "path")) {
            return CVM_NONE;
        }
    }
    if (val_eq_cstr_exc(name, "__class__") && exc->exc_type != NULL) {
        cvm_incref(cvm_from_obj(exc->exc_type));
        return cvm_from_obj(exc->exc_type);
    }
    /* SyntaxError structured attributes default to None/msg when the
     * exception was synthesised from a message-only error (loader). */
    if (exc->exc_type != NULL && vm->type_syntax_error != NULL &&
        cvm_type_is_subclass(exc->exc_type, vm->type_syntax_error)) {
        if (val_eq_cstr_exc(name, "filename") || val_eq_cstr_exc(name, "lineno") ||
            val_eq_cstr_exc(name, "text") || val_eq_cstr_exc(name, "offset") ||
            val_eq_cstr_exc(name, "end_lineno") || val_eq_cstr_exc(name, "end_offset")) {
            return CVM_NONE;
        }
        if (val_eq_cstr_exc(name, "msg")) {
            if (exc->args != NULL && exc->args->len >= 1) {
                cvm_incref(exc->args->items[0]);
                return exc->args->items[0];
            }
            return cvm_string_new(vm, "", 0);
        }
    }
    if (val_eq_cstr_exc(name, "value") && exc->exc_type != NULL &&
        cvm_type_is_subclass(exc->exc_type, vm->type_stop_iteration)) {
        cvm_incref(exc->stop_val);
        return exc->stop_val;
    }
    if (val_eq_cstr_exc(name, "code") && exc->exc_type != NULL &&
        vm->type_system_exit != NULL &&
        cvm_type_is_subclass(exc->exc_type, vm->type_system_exit)) {
        if (exc->args == NULL || exc->args->len == 0) {
            cvm_incref(CVM_NONE);
            return CVM_NONE;
        }
        if (exc->args->len == 1) {
            cvm_incref(exc->args->items[0]);
            return exc->args->items[0];
        }
        cvm_incref(cvm_from_obj(exc->args));
        return cvm_from_obj(exc->args);
    }
    if (exc->exc_type != NULL) {
        CvmValue found = cvm_type_lookup_mro(exc->exc_type, name);
        if (found != CVM_UNBOUND) {
            if (cvm_is_obj(found) && cvm_as_obj(found)->kind == CVM_OBJ_METHOD_DESCR) {
                CvmBoundMethod *bm = cvm_bound_method_new(vm, found, cvm_from_obj(exc));
                cvm_decref(vm, found);
                return cvm_from_obj(bm);
            }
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
    if (val_eq_cstr_exc(name, "tb_lasti")) {
        return cvm_from_smi((int64_t)tb->tb_lasti);
    }
    if (val_eq_cstr_exc(name, "tb_frame")) {
        CvmValue code = (tb->code != CVM_UNBOUND) ? tb->code : CVM_NONE;
        CvmValue fg = (tb->tb_globals != CVM_UNBOUND) ? tb->tb_globals
                                                     : cvm_from_obj(vm->globals);
        CvmValue fl = (tb->tb_locals != CVM_UNBOUND) ? tb->tb_locals : CVM_UNBOUND;
        CvmFrameObj *fr = cvm_frame_obj_new(vm, code, fg, fl, CVM_NONE,
                                            (int64_t)tb->tb_lineno,
                                            (int64_t)tb->tb_lasti);
        return cvm_from_obj(fr);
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
            if (vm->exc_stack[i].val != CVM_UNBOUND) {
                cvm_decref(vm, vm->exc_stack[i].val);
            }
        }
        free(vm->exc_stack);
        vm->exc_stack = NULL;
        vm->exc_stack_len = 0;
        vm->exc_stack_cap = 0;
        vm->exc_top_fp = 0;
    }
}

/* --- OSError structured args / attributes / __str__ ------------------- */

static bool oserror_get_attr(CvmVM *vm, CvmValue self, const char *name, CvmValue *out) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmValue v = cvm_getattr(vm, self, k);
    cvm_decref(vm, k);
    if (v == CVM_UNBOUND) {
        if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
            cvm_clear_exception(vm);
        }
        return false;
    }
    *out = v;
    return true;
}

static bool oserror_set_attr(CvmVM *vm, CvmValue self, const char *name, CvmValue val) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    bool ok = cvm_setattr(vm, self, k, val);
    cvm_decref(vm, k);
    return ok;
}

static CvmTuple *oserror_build_args(CvmVM *vm, const CvmValue *args, uint32_t argc,
                                    bool *special, CvmValue *errno_v, CvmValue *strerror_v,
                                    CvmValue *filename_v, CvmValue *filename2_v) {
    *errno_v = CVM_NONE;
    *strerror_v = CVM_NONE;
    *filename_v = CVM_NONE;
    *filename2_v = CVM_NONE;
    *special = (argc >= 2 && argc <= 5);
    uint32_t tlen = argc;
    if (*special) {
        *errno_v = args[0];
        *strerror_v = args[1];
        if (argc >= 3) *filename_v = args[2];
        if (argc >= 5) *filename2_v = args[4];
        bool norm2 = (argc == 2) ||
                     (argc >= 3 && args[2] != CVM_NONE) ||
                     (argc >= 5 && args[4] != CVM_NONE);
        if (norm2) tlen = 2;
    }
    CvmTuple *t = cvm_tuple_new(vm, tlen);
    for (uint32_t i = 0; i < tlen; i++) {
        cvm_incref(args[i]);
        t->items[i] = args[i];
    }
    return t;
}

static const char *oserror_type_name_for_errno(int64_t en) {
    switch ((int)en) {
    case ENOENT: return "FileNotFoundError";
    case EACCES:
    case EPERM: return "PermissionError";
    case EEXIST: return "FileExistsError";
    case EISDIR: return "IsADirectoryError";
    case ENOTDIR: return "NotADirectoryError";
    case EINTR: return "InterruptedError";
    case ESRCH: return "ProcessLookupError";
    case ETIMEDOUT: return "TimeoutError";
    case EPIPE: return "BrokenPipeError";
    case ECONNABORTED: return "ConnectionAbortedError";
    case ECONNREFUSED: return "ConnectionRefusedError";
    case ECONNRESET: return "ConnectionResetError";
    case ECHILD: return "ChildProcessError";
    case EAGAIN: return "BlockingIOError";
    default: return NULL;
    }
}

static CvmType *oserror_lookup_type(CvmVM *vm, const char *name) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmValue v = CVM_UNBOUND;
    CvmType *t = NULL;
    if (cvm_dict_get(vm->builtins, k, &v) && cvm_is_obj(v) &&
        cvm_as_obj(v)->kind == CVM_OBJ_TYPE) {
        t = (CvmType *)cvm_as_obj(v);
    }
    cvm_decref(vm, k);
    return t;
}

CvmValue cvm_oserror_call(CvmVM *vm, CvmType *t, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (kw != NULL && kw->count > 0) {
        cvm_set_exception(vm, "TypeError", "OSError() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    bool special = false;
    CvmValue en_v, se_v, fn_v, fn2_v;
    CvmTuple *tup = oserror_build_args(vm, args, argc, &special, &en_v, &se_v, &fn_v, &fn2_v);
    CvmType *target = t;
    if (t == vm->type_os_error && special) {
        int64_t en = 0;
        if (cvm_val_as_i64(en_v, &en)) {
            const char *nm = oserror_type_name_for_errno(en);
            if (nm != NULL) {
                CvmType *sub = oserror_lookup_type(vm, nm);
                if (sub != NULL) target = sub;
            }
        }
    }
    CvmException *exc = cvm_exception_new(vm, target, tup);
    cvm_decref(vm, cvm_from_obj(tup));
    CvmValue self = cvm_from_obj(exc);
    if (!oserror_set_attr(vm, self, "errno", en_v)) {
        if (!vm->exc_pending) cvm_set_exception(vm, "TypeError", "OSError() attribute setup failed");
        cvm_decref(vm, self);
        return CVM_UNBOUND;
    }
    if (!oserror_set_attr(vm, self, "strerror", se_v) ||
        !oserror_set_attr(vm, self, "filename", fn_v) ||
        !oserror_set_attr(vm, self, "filename2", fn2_v)) {
        cvm_decref(vm, self);
        return CVM_UNBOUND;
    }
    return self;
}

bool cvm_oserror_apply_args(CvmVM *vm, CvmValue self, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (kw != NULL && kw->count > 0) {
        cvm_set_exception(vm, "TypeError", "OSError() takes no keyword arguments");
        return false;
    }
    bool special = false;
    CvmValue en_v, se_v, fn_v, fn2_v;
    CvmTuple *tup = oserror_build_args(vm, args, argc, &special, &en_v, &se_v, &fn_v, &fn2_v);
    CvmValue tupv = cvm_from_obj(tup);
    bool ok = oserror_set_attr(vm, self, "args", tupv);
    cvm_decref(vm, tupv);
    if (!ok) return false;
    if (!oserror_set_attr(vm, self, "errno", en_v)) return false;
    if (!oserror_set_attr(vm, self, "strerror", se_v)) return false;
    if (!oserror_set_attr(vm, self, "filename", fn_v)) return false;
    if (!oserror_set_attr(vm, self, "filename2", fn2_v)) return false;
    return true;
}

static CvmValue oserror_cat(CvmVM *vm, CvmValue a, CvmValue b) {
    if (a == CVM_UNBOUND) return a;
    CvmValue r = cvm_string_concat(vm, a, b);
    cvm_decref(vm, a);
    return r;
}

static CvmValue oserror_cat_cstr(CvmVM *vm, CvmValue a, const char *s, uint32_t n) {
    if (a == CVM_UNBOUND) return a;
    CvmValue b = cvm_string_new(vm, s, n);
    CvmValue r = oserror_cat(vm, a, b);
    cvm_decref(vm, b);
    return r;
}

CvmValue cvm_oserror_format_str(CvmVM *vm, CvmValue self) {
    CvmValue en_v = CVM_UNBOUND;
    bool has_en = oserror_get_attr(vm, self, "errno", &en_v);
    if (!has_en || en_v == CVM_NONE) {
        if (has_en) cvm_decref(vm, en_v);
        CvmValue av = CVM_UNBOUND;
        if (!oserror_get_attr(vm, self, "args", &av) || !cvm_is_obj(av) ||
            cvm_as_obj(av)->kind != CVM_OBJ_TUPLE) {
            if (av != CVM_UNBOUND) cvm_decref(vm, av);
            return cvm_string_new(vm, "", 0);
        }
        CvmTuple *t = (CvmTuple *)cvm_as_obj(av);
        if (t->len == 0) {
            cvm_decref(vm, av);
            return cvm_string_new(vm, "", 0);
        }
        if (t->len == 1) {
            CvmValue r = cvm_val_to_str(vm, t->items[0]);
            cvm_decref(vm, av);
            return r;
        }
        CvmValue r = cvm_val_to_repr(vm, av);
        cvm_decref(vm, av);
        return r;
    }

    CvmValue se_v = CVM_UNBOUND, fn_v = CVM_UNBOUND, fn2_v = CVM_UNBOUND;
    bool has_se = oserror_get_attr(vm, self, "strerror", &se_v);
    bool has_fn = oserror_get_attr(vm, self, "filename", &fn_v);
    bool has_fn2 = oserror_get_attr(vm, self, "filename2", &fn2_v);

    CvmValue res = cvm_string_new(vm, "[Errno ", 7);
    CvmValue es = cvm_val_to_str(vm, en_v);
    cvm_decref(vm, en_v);
    res = oserror_cat(vm, res, es);
    cvm_decref(vm, es);
    res = oserror_cat_cstr(vm, res, "] ", 2);
    if (has_se) {
        CvmValue ss = cvm_val_to_str(vm, se_v);
        cvm_decref(vm, se_v);
        res = oserror_cat(vm, res, ss);
        cvm_decref(vm, ss);
    } else {
        res = oserror_cat_cstr(vm, res, "None", 4);
    }
    if (has_fn) {
        if (fn_v != CVM_NONE) {
            res = oserror_cat_cstr(vm, res, ": ", 2);
            CvmValue rs = cvm_val_to_repr(vm, fn_v);
            res = oserror_cat(vm, res, rs);
            cvm_decref(vm, rs);
        }
        cvm_decref(vm, fn_v);
    }
    if (has_fn2) {
        if (fn2_v != CVM_NONE) {
            res = oserror_cat_cstr(vm, res, " -> ", 4);
            CvmValue rs2 = cvm_val_to_repr(vm, fn2_v);
            res = oserror_cat(vm, res, rs2);
            cvm_decref(vm, rs2);
        }
        cvm_decref(vm, fn2_v);
    }
    return res;
}
