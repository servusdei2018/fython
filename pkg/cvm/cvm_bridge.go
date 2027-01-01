//go:build cvm && cgo

package cvm

/*
#include "cvm_cgo_helpers.h"

extern int cvmInvokeGoProxyOp(uint64_t vm_id, uint64_t handle_id, uint8_t op,
                              uint8_t sub_op, CvmValue arg1, CvmValue arg2,
                              CvmArgDesc *args_desc, CvmValue *args,
                              uint32_t argc, CvmDict *kwargs, CvmValue *out_res);

extern void     cvmGoThreadYield(uint64_t vm_id);
extern int      cvmGoThreadSleep(uint64_t vm_id, double secs);
extern int      cvmGoThreadLockOp(uint64_t vm_id, uint64_t lock_key, uint8_t op,
                                  uint8_t blocking, double timeout, int64_t *out_val);
extern int      cvmGoThreadSpawn(uint64_t vm_id, CvmValue target, CvmValue args,
                                 CvmValue kwargs, uint8_t daemon, uint64_t *out_ident);
extern int      cvmGoThreadJoin(uint64_t vm_id, uint64_t ident, double timeout);
extern int      cvmGoThreadIsAlive(uint64_t vm_id, uint64_t ident);
extern uint64_t cvmGoThreadIdent(uint64_t vm_id);

static inline CvmGoThreadYieldFn cvm_go_thread_yield_fn_ptr(void) { return cvmGoThreadYield; }
static inline CvmGoThreadSleepFn cvm_go_thread_sleep_fn_ptr(void) { return cvmGoThreadSleep; }
static inline CvmGoThreadLockOpFn cvm_go_thread_lock_op_fn_ptr(void) { return cvmGoThreadLockOp; }
static inline CvmGoThreadSpawnFn cvm_go_thread_spawn_fn_ptr(void) { return cvmGoThreadSpawn; }
static inline CvmGoThreadJoinFn cvm_go_thread_join_fn_ptr(void) { return cvmGoThreadJoin; }
static inline CvmGoThreadIsAliveFn cvm_go_thread_is_alive_fn_ptr(void) { return cvmGoThreadIsAlive; }
static inline CvmGoThreadIdentFn cvm_go_thread_ident_fn_ptr(void) { return cvmGoThreadIdent; }

static inline int cvm_go_proxy_op_bridge(uint64_t vm_id, uint64_t handle_id, uint8_t op,
                                         uint8_t sub_op, CvmValue arg1, CvmValue arg2,
                                         const CvmArgDesc *args_desc,
                                         const CvmValue *args, uint32_t argc, CvmDict *kwargs,
                                         CvmValue *out_res) {
    return cvmInvokeGoProxyOp(vm_id, handle_id, op, sub_op, arg1, arg2,
                              (CvmArgDesc *)args_desc, (CvmValue *)args, argc, kwargs, out_res);
}

static inline CvmGoProxyOpFn cvm_go_proxy_op_fn_ptr(void) {
    return cvm_go_proxy_op_bridge;
}

static inline uint64_t cvm_go_proxy_handle_id(CvmValue v) {
    return ((const CvmGoProxy *)cvm_as_obj(v))->handle_id;
}

static inline int cvm_is_union_instance(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v)) return 0;
    CvmObjHeader *h = cvm_as_obj(v);
    return h->kind == CVM_OBJ_INSTANCE && ((CvmInstance *)h)->type == vm->type_union;
}

static inline CvmValue cvm_union_args_tuple(CvmVM *vm, CvmValue v) {
    CvmValue k = cvm_string_new(vm, "__args__", 8);
    CvmValue r = cvm_getattr(vm, v, k);
    cvm_decref(vm, k);
    return r;
}

static inline uint32_t cvm_go_proxy_flags(CvmValue v) {
    return ((const CvmGoProxy *)cvm_as_obj(v))->proxy_flags;
}

static inline CvmValue cvm_classmethod_callable(CvmValue v) {
    return ((const CvmClassMethod *)cvm_as_obj(v))->callable;
}

static inline CvmValue cvm_staticmethod_callable(CvmValue v) {
    return ((const CvmStaticMethod *)cvm_as_obj(v))->callable;
}

static inline void cvm_tuple_put_steal(CvmTuple *t, uint32_t idx, CvmValue v) {
    t->items[idx] = v;
}

static inline void cvm_list_clear_and_resize(CvmVM *vm, CvmList *lst, uint32_t new_len) {
    cvm_list_clear(vm, lst);
    if (new_len > lst->cap) {
        cvm_list_grow(vm, lst, new_len);
    }
}

static inline void cvm_list_push_steal(CvmList *lst, CvmValue v) {
    lst->items[lst->len++] = v;
}

static inline uint32_t cvm_set_cap(CvmValue v) {
    return ((const CvmSet *)cvm_as_obj(v))->cap;
}

static inline int cvm_set_item_at(CvmValue v, uint32_t idx, CvmValue *out_k) {
    const CvmSet *s = (const CvmSet *)cvm_as_obj(v);
    if (idx < s->cap && s->entries[idx].state == 1) {
        *out_k = s->entries[idx].key;
        return 1;
    }
    return 0;
}

static inline void cvm_set_replace_item(CvmVM *vm, CvmSet *s, CvmValue item) {
    cvm_set_add(vm, s, item);
    cvm_decref(vm, item);
}

static inline void cvm_dict_set_steal(CvmVM *vm, CvmDict *d, CvmValue k, CvmValue v) {
    cvm_dict_set(vm, d, k, v);
    cvm_decref(vm, k);
    cvm_decref(vm, v);
}

static inline CvmValue cvm_bytes_from_buf(CvmVM *vm, const void *ptr, uint32_t len) {
    return cvm_from_obj(cvm_bytes_new(vm, (const uint8_t *)ptr, len));
}

static inline uint32_t cvm_bytes_extract(CvmValue v, void *buf, uint32_t cap) {
    const uint8_t *p = NULL;
    uint32_t l = 0;
    if (!cvm_bytes_view(v, &p, &l)) return 0;
    uint32_t n = (l < cap) ? l : cap;
    if (n > 0 && buf != NULL) memcpy(buf, p, n);
    return l;
}

static inline CvmValue cvm_dict_as_val(CvmDict *d) {
    return cvm_from_obj(d);
}

static inline CvmValue cvm_type_dict_lookup(const CvmType *t, CvmValue name) {
    if (t == NULL || t->dict == NULL) return CVM_UNBOUND;
    CvmValue found = CVM_UNBOUND;
    if (cvm_dict_get_str(t->dict, name, &found)) {
        return found;
    }
    return CVM_UNBOUND;
}

static inline const CvmCodeObject *cvm_code_of(CvmValue v) {
    return (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_CODE)
        ? (const CvmCodeObject *)cvm_as_obj(v) : NULL;
}
static inline uint32_t cvm_code_word_at(const CvmCodeObject *co, uint32_t i) { return co->code[i]; }
static inline CvmValue cvm_code_const_at(const CvmCodeObject *co, uint32_t i) { return co->consts[i]; }
static inline CvmValue cvm_code_varname_at(const CvmCodeObject *co, uint32_t i) { return co->varnames[i]; }
static inline CvmValue cvm_code_param_at(const CvmCodeObject *co, uint32_t i) { return co->param_names[i]; }
static inline CvmValue cvm_code_cellvar_at(const CvmCodeObject *co, uint32_t i) { return co->cellvars[i]; }
static inline CvmValue cvm_code_freevar_at(const CvmCodeObject *co, uint32_t i) { return co->freevars[i]; }
static inline CvmValue cvm_code_name_val(const CvmCodeObject *co) { return co->name; }
static inline CvmValue cvm_code_qualname_val(const CvmCodeObject *co) { return co->qualname; }
static inline CvmValue cvm_code_filename_val(const CvmCodeObject *co) { return co->filename; }
static inline int32_t cvm_code_cellparam_at(const CvmCodeObject *co, uint32_t i) { return co->cell_param_indices[i]; }
static inline void cvm_code_exc_at(const CvmCodeObject *co, uint32_t i,
                                   int32_t *start, int32_t *end, int32_t *target,
                                   int32_t *depth, uint8_t *push) {
    *start = co->exc_table[i].start_ip;
    *end = co->exc_table[i].end_ip;
    *target = co->exc_table[i].target_ip;
    *depth = co->exc_table[i].target_stack_depth;
    *push = co->exc_table[i].push_lasti;
}
static inline void cvm_code_line_at(const CvmCodeObject *co, uint32_t i,
                                    uint32_t *start, uint32_t *end, uint32_t *line, uint32_t *col) {
    *start = co->line_table[i].start_ip;
    *end = co->line_table[i].end_ip;
    *line = co->line_table[i].line;
    *col = co->line_table[i].col;
}
// scalars out indexes: 0 code_len 1 consts_len 2 varnames_len 3 param_len
// 4 cellvars_len 5 freevars_len 6 cellparam_len 7 exc_len 8 line_len
// 9 num_locals 10 num_params 11 posonly 12 kwonly 13 pos_param
// 14 direct_base 15 direct_count 16 varargs 17 varkw 18 max_stack
// 19 first_lineno 20 flags (varargs/varkw sign-extended).
static inline void cvm_code_scalars(const CvmCodeObject *co, int32_t *out) {
    out[0] = (int32_t)co->code_len;
    out[1] = (int32_t)co->consts_len;
    out[2] = (int32_t)co->varnames_len;
    out[3] = (int32_t)co->param_names_len;
    out[4] = (int32_t)co->cellvars_len;
    out[5] = (int32_t)co->freevars_len;
    out[6] = (int32_t)co->cell_param_indices_len;
    out[7] = (int32_t)co->exc_len;
    out[8] = (int32_t)co->line_len;
    out[9] = (int32_t)co->num_locals;
    out[10] = (int32_t)co->num_params;
    out[11] = (int32_t)co->posonly_argcount;
    out[12] = (int32_t)co->kwonly_argcount;
    out[13] = (int32_t)co->pos_param_count;
    out[14] = (int32_t)co->direct_capture_base;
    out[15] = (int32_t)co->direct_capture_count;
    out[16] = (int32_t)co->varargs_idx;
    out[17] = (int32_t)co->varkw_idx;
    out[18] = (int32_t)co->max_stack;
    out[19] = (int32_t)co->first_lineno;
    out[20] = (int32_t)co->co_flags;
}
*/
import "C"

import (
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/capi"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

func (v *VM) initBridgeHooks() {
	v.cvm.go_proxy_op = C.cvm_go_proxy_op_fn_ptr()
	v.cvm.go_thread_yield = C.cvm_go_thread_yield_fn_ptr()
	v.cvm.go_thread_sleep = C.cvm_go_thread_sleep_fn_ptr()
	v.cvm.go_thread_lock_op = C.cvm_go_thread_lock_op_fn_ptr()
	v.cvm.go_thread_spawn = C.cvm_go_thread_spawn_fn_ptr()
	v.cvm.go_thread_join = C.cvm_go_thread_join_fn_ptr()
	v.cvm.go_thread_is_alive = C.cvm_go_thread_is_alive_fn_ptr()
	v.cvm.go_thread_ident = C.cvm_go_thread_ident_fn_ptr()
	v.initImportHooks()
}

var cgoStatsEnabled = os.Getenv("FYTHON_CVM_CGOSTATS") == "1"

var cvmNoIDCache = os.Getenv("CVM_NO_IDCACHE") != ""

type cgoStatKey struct {
	mod string
	sym string
	op  string
}

type cgoStatEntry struct {
	calls uint64
	dur   time.Duration
}

type cgoStatsCollector struct {
	mu      sync.Mutex
	entries map[cgoStatKey]*cgoStatEntry
}

func (c *cgoStatsCollector) record(mod, sym, op string, d time.Duration) {
	if c == nil {
		return
	}
	if mod == "" {
		mod = "<unknown>"
	}
	if sym == "" {
		sym = "<anon>"
	}
	key := cgoStatKey{mod: mod, sym: sym, op: op}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[cgoStatKey]*cgoStatEntry, 64)
	}
	e := c.entries[key]
	if e == nil {
		e = &cgoStatEntry{}
		c.entries[key] = e
	}
	e.calls++
	e.dur += d
	c.mu.Unlock()
}

// DumpCGOStats writes a ranked breakdown of CGO crossings to w.
func (v *VM) DumpCGOStats(w io.Writer) {
	if v == nil || v.cgoStats == nil || w == nil {
		return
	}
	v.cgoStats.mu.Lock()
	type row struct {
		key cgoStatKey
		ent cgoStatEntry
	}
	rows := make([]row, 0, len(v.cgoStats.entries))
	var totalCalls uint64
	var totalDur time.Duration
	for k, e := range v.cgoStats.entries {
		rows = append(rows, row{key: k, ent: *e})
		totalCalls += e.calls
		totalDur += e.dur
	}
	v.cgoStats.mu.Unlock()

	if len(rows) == 0 {
		return
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].ent.dur != rows[j].ent.dur {
			return rows[i].ent.dur > rows[j].ent.dur
		}
		return rows[i].ent.calls > rows[j].ent.calls
	})

	fmt.Fprintf(w, "\n[FYTHON_CVM_CGOSTATS] total_crossings=%d total_cgo_time=%.3fms\n",
		totalCalls, float64(totalDur.Nanoseconds())/1e6)
	fmt.Fprintf(w, "| %-24s | %-28s | %-12s | %10s | %10s | %7s |\n",
		"Module", "Symbol", "Op", "Calls", "Time (ms)", "% CGO")
	fmt.Fprintf(w, "|%s|%s|%s|%s|%s|%s|\n",
		strings.Repeat("-", 26), strings.Repeat("-", 30), strings.Repeat("-", 14),
		strings.Repeat("-", 12), strings.Repeat("-", 12), strings.Repeat("-", 9))
	limit := len(rows)
	if limit > 30 {
		limit = 30
	}
	for i := range limit {
		r := rows[i]
		pct := 0.0
		if totalDur > 0 {
			pct = float64(r.ent.dur) * 100.0 / float64(totalDur)
		}
		fmt.Fprintf(w, "| %-24s | %-28s | %-12s | %10d | %10.3f | %6.2f%% |\n",
			r.key.mod, r.key.sym, r.key.op, r.ent.calls,
			float64(r.ent.dur.Nanoseconds())/1e6, pct)
	}
}

func proxyOpName(op uint8) string {
	switch op {
	case C.CVM_PROXY_GETATTR:
		return "getattr"
	case C.CVM_PROXY_SETATTR:
		return "setattr"
	case C.CVM_PROXY_DELATTR:
		return "delattr"
	case C.CVM_PROXY_CALL:
		return "call"
	case C.CVM_PROXY_ITER:
		return "iter"
	case C.CVM_PROXY_ITERNEXT:
		return "iternext"
	case C.CVM_PROXY_GETITEM:
		return "getitem"
	case C.CVM_PROXY_SETITEM:
		return "setitem"
	case C.CVM_PROXY_DELITEM:
		return "delitem"
	case C.CVM_PROXY_LEN:
		return "len"
	case C.CVM_PROXY_BOOL:
		return "bool"
	case C.CVM_PROXY_RICHCMP:
		return "richcmp"
	case C.CVM_PROXY_REPR:
		return "repr"
	case C.CVM_PROXY_STR:
		return "str"
	case C.CVM_PROXY_CONTAINS:
		return "contains"
	case C.CVM_PROXY_ISINSTANCE:
		return "isinstance"
	case C.CVM_PROXY_ISSUBCLASS:
		return "issubclass"
	case C.CVM_PROXY_HASH:
		return "hash"
	case C.CVM_PROXY_BINARY_OP:
		return "binary_op"
	case C.CVM_PROXY_MEMORYVIEW:
		return "memoryview"
	case C.CVM_PROXY_TOBYTES:
		return "tobytes"
	case C.CVM_PROXY_CALLABLE:
		return "callable"
	default:
		return fmt.Sprintf("op_%d", op)
	}
}

// ensureGoHost lazily initializes the shadow Go *vm.VM stdlib host on first use.
// Pure-Python CVM programs that never touch Go-hosted stdlib modules pay zero cost.
func (v *VM) ensureGoHost() (*vm.VM, *val.ExecContext) {
	v.goHostOnce.Do(func() {
		ctx := val.AcquireExecContextDirectHook()
		gvm := ctx.VM.(*vm.VM)
		if v.hasRuntimeCfg {
			gvm.Engine().SetRuntimeConfig(v.runtimeCfg)
		}
		gvm.SetSysPathHook(func() []string { return v.liveSysPath() })
		gvm.SetHostImportHook(func(name string) (val.Value, bool) { return v.hostImportModuleForGo(name) })
		v.goCtx = ctx
		v.goVM = gvm
	})
	return v.goVM, v.goCtx
}

func (v *VM) closeGoHost() {
	if v.goCtx != nil {
		val.ReleaseExecContextDirectHook(v.goCtx)
		v.goCtx = nil
		v.goVM = nil
	}
}

func (v *VM) allocGoValHandle(pv val.Value, modName, symName string, cacheKey unsafe.Pointer) uint64 {
	var nativeStub uintptr
	if pv.Kind() == val.KindNative {
		nativeStub = cvmPtrAddr(val.ArenaToStub(pv))
	}
	v.handleMu.Lock()
	defer v.handleMu.Unlock()

	var idx int32
	if v.freeHead >= 0 {
		idx = v.freeHead
		v.freeHead = v.handles[idx].next
		v.handles[idx].gen++
		if v.handles[idx].gen == 0 {
			v.handles[idx].gen = 1
		}
		v.handles[idx].live = true
		v.handles[idx].fn = nil
		v.handles[idx].pyVal = pv
		v.handles[idx].nativeStub = nativeStub
		v.handles[idx].isVal = true
		v.handles[idx].modName = modName
		v.handles[idx].symName = symName
		v.handles[idx].cacheKey = cacheKey
		v.handles[idx].next = -1
	} else {
		idx = int32(len(v.handles))
		v.handles = append(v.handles, goHandleSlot{
			gen:        1,
			live:       true,
			pyVal:      pv,
			nativeStub: nativeStub,
			isVal:      true,
			modName:    modName,
			symName:    symName,
			cacheKey:   cacheKey,
			next:       -1,
		})
	}
	v.liveGoCnt++
	return (uint64(v.handles[idx].gen) << 32) | uint64(uint32(idx))
}

// lookupGoValHandleLocked resolves a value handle while v.handleMu is held.
func (v *VM) lookupGoValHandleLocked(handleID uint64) (val.Value, string, string, bool) {
	idx := uint32(handleID)
	gen := uint32(handleID >> 32)
	if int(idx) >= len(v.handles) {
		return val.NoneVal(), "", "", false
	}
	slot := &v.handles[idx]
	if !slot.live || slot.gen != gen || !slot.isVal {
		return val.NoneVal(), "", "", false
	}
	return slot.pyVal, slot.modName, slot.symName, true
}

func (v *VM) lookupGoValHandle(handleID uint64) (val.Value, string, string, bool) {
	v.handleMu.Lock()
	pv, modName, symName, ok := v.lookupGoValHandleLocked(handleID)
	v.handleMu.Unlock()
	return pv, modName, symName, ok
}

type typeProxyEntry struct {
	hid uint64
	cv  C.CvmValue
}

// WrapGoValue wraps an opaque Go val.Value in a CVM_OBJ_GO_PROXY with optional telemetry tags.
func (v *VM) WrapGoValue(pv val.Value, modName, symName string) C.CvmValue {
	v.drainPendingDecrefs()
	v.drainDeadGoHandles()
	strongCacheable := (pv.IsType() || pv.IsModule()) && pv.HeaderPtr() != nil && !cvmNoIDCache
	// Bound methods are created fresh on each attribute lookup; caching them
	// by Go header pointer would retain every ephemeral method and its CVM
	// proxy forever (e.g. propcache's under_cached_property.__get__).
	identityCacheable := !strongCacheable && pv.HeaderPtr() != nil && !cvmNoIDCache &&
		pv.Kind() != val.KindNone && pv.Kind() != val.KindBoundMethod
	var cacheKey unsafe.Pointer
	if strongCacheable || identityCacheable {
		cacheKey = unsafe.Pointer(pv.HeaderPtr())
	}
	if strongCacheable {
		v.handleMu.Lock()
		var stale C.CvmValue
		if v.typeHandleCache != nil {
			if ent, ok := v.typeHandleCache[cacheKey]; ok {
				idx := uint32(ent.hid)
				gen := uint32(ent.hid >> 32)
				hit := false
				if int(idx) < len(v.handles) {
					slot := &v.handles[idx]
					hit = slot.live && slot.gen == gen && slot.isVal &&
						slot.pyVal.HeaderPtr() != nil &&
						unsafe.Pointer(slot.pyVal.HeaderPtr()) == cacheKey
				}
				if hit {
					cv := ent.cv
					v.handleMu.Unlock()
					C.cvm_incref(cv)
					return cv
				}
				stale = ent.cv
				delete(v.typeHandleCache, cacheKey)
			}
		}
		v.handleMu.Unlock()
		if stale != 0 {
			C.cvm_decref(v.cvm, stale)
		}
	} else if identityCacheable {
		v.handleMu.Lock()
		var stale C.CvmValue
		if v.valueProxyCache != nil {
			if ent, ok := v.valueProxyCache[cacheKey]; ok {
				idx := uint32(ent.hid)
				gen := uint32(ent.hid >> 32)
				hit := false
				if int(idx) < len(v.handles) {
					slot := &v.handles[idx]
					hit = slot.live && slot.gen == gen && slot.isVal &&
						slot.pyVal.HeaderPtr() == pv.HeaderPtr()
				}
				if hit {
					cv := ent.cv
					v.handleMu.Unlock()
					C.cvm_incref(cv)
					return cv
				}
				stale = ent.cv
				delete(v.valueProxyCache, cacheKey)
			}
		}
		v.handleMu.Unlock()
		if stale != 0 {
			C.cvm_decref(v.cvm, stale)
		}
	}
	var allocKey unsafe.Pointer
	if identityCacheable {
		allocKey = cacheKey
	}
	hid := v.allocGoValHandle(pv, modName, symName, allocKey)
	flags := C.uint32_t(C.CVM_PROXY_FLAG_VAL)
	if pv.Kind() == val.KindBuiltinFunc {
		flags |= C.uint32_t(C.CVM_PROXY_FLAG_BUILTIN_FN)
	}
	if pv.Kind() == val.KindBoundMethod {
		flags |= C.uint32_t(C.CVM_PROXY_FLAG_BOUND_METHOD)
	}
	if pv.IsType() {
		flags |= C.uint32_t(C.CVM_PROXY_FLAG_TYPE)
		if vm.GenericType != nil && pv.AsType() == vm.GenericType {
			flags |= C.uint32_t(C.CVM_PROXY_FLAG_TYPING_GENERIC)
		}
	}
	cv := C.cvm_go_proxy_new(v.cvm, C.uint64_t(hid), flags)
	if !pv.IsType() {
		if tp := pv.Type(); tp != nil && tp.Native != nil {
			nt := tp.Native
			if nt.CMpSubscript != nil || nt.CMpAssSubscript != nil || nt.CMpLength != nil {
				var ent C.CvmProxyCCallEntry
				ent.mp_sub = nt.CMpSubscript
				ent.mp_ass_sub = nt.CMpAssSubscript
				ent.mp_len = nt.CMpLength
				ent.kind = C.CVM_CCALL_MAPPING
				ent.handle_id = C.uint32_t(hid)
				if idx := C.cvm_proxy_register_ccall(v.cvm, &ent); idx != 0 {
					C.cvm_proxy_set_ccall_idx(cv, idx, 0)
				}
			}
		}
	}
	if strongCacheable {
		C.cvm_incref(cv)
		v.handleMu.Lock()
		if v.typeHandleCache == nil {
			v.typeHandleCache = make(map[unsafe.Pointer]typeProxyEntry)
		}
		v.typeHandleCache[cacheKey] = typeProxyEntry{hid: hid, cv: cv}
		v.handleMu.Unlock()
	} else if identityCacheable {
		// The cache owns a reference to the proxy object: callers release
		// their own reference after storing it in the CVM, so without this
		// the cached CvmGoProxy would be freed while the Go value is still
		// alive and a later cache hit would resurrect a dangling pointer.
		C.cvm_incref(cv)
		v.handleMu.Lock()
		if v.valueProxyCache == nil {
			v.valueProxyCache = make(map[unsafe.Pointer]typeProxyEntry)
		}
		v.valueProxyCache[cacheKey] = typeProxyEntry{hid: hid, cv: cv}
		v.handleMu.Unlock()
	}
	return cv
}

// RegisterGoValue registers a Go val.Value as a global in the CVM (primarily for testing).
func (v *VM) RegisterGoValue(name string, pv val.Value, modName, symName string) {
	v.drainPendingDecrefs()
	cv := v.goValToCvm(pv, modName, symName)
	cname := C.CString(name)
	C.cvm_set_global_c(v.cvm, cname, C.uint32_t(len(name)), cv)
	C.free(unsafe.Pointer(cname))
	C.cvm_decref(v.cvm, cv)
}

// mutContainerSync tracks mutable CVM containers marshaled into Go so in-place
// mutations performed by Go stdlib functions (e.g., _heapq, dict.update) are
// faithfully written back to the CVM container before returning to C.
type mutContainerSync struct {
	kind    int
	cvmVal  C.CvmValue
	goVal   val.Value
	origLen int
	// dictCache marks a sync whose Go dict is retained in dictMirrorCache so
	// the cache version/snapshot can be refreshed after write-back.
	dictCache bool
	// snap records the leaf identities of the Go mirror exactly as they were
	// materialized from CVM: dict keys and values interleaved in order, or
	// list items in order. val.Value is a comparable {num, ptr} pair, so the
	// comparison is raw representation identity, never Python equality.
	// A nested mutable container carries its own sync entry, so checking this
	// level's leaves is sufficient to prove the mirror was not mutated.
	snap []val.Value
}

// mutSyncClean reports whether a mirrored Go container still holds exactly the
// leaf identities captured at registration. It is conservative: any
// structural change, reordering or leaf replacement reports dirty, so a
// genuine in-place mutation is never skipped. Kinds without a snapshot
// (set, bytearray) always report dirty and keep the previous write-back.
func mutSyncClean(s *mutContainerSync) bool {
	if s.snap == nil {
		return false
	}
	switch s.kind {
	case C.CVM_OBJ_LIST:
		items := s.goVal.AsList().Items
		if len(items) != len(s.snap) {
			return false
		}
		for i := range items {
			if items[i] != s.snap[i] {
				return false
			}
		}
		return true
	case C.CVM_OBJ_DICT:
		gd := s.goVal.AsDict()
		idx := 0
		n := 0
		for {
			it, next, ok := gd.ItemAt(idx)
			if !ok {
				break
			}
			idx = next
			if 2*n+1 >= len(s.snap) || it.Key != s.snap[2*n] || it.Value != s.snap[2*n+1] {
				return false
			}
			n++
		}
		return 2*n == len(s.snap)
	}
	return false
}

func (v *VM) flushMutSyncs(syncs []mutContainerSync) {
	if len(syncs) == 0 {
		return
	}
	// Pin every tracked CVM container for the duration of the flush so
	// clearing a parent dict/list cannot free a nested child container
	// before its own entry is flushed or reused by goValToCvmWithSyncs.
	for i := range syncs {
		C.cvm_incref(syncs[i].cvmVal)
	}
	defer func() {
		for i := range syncs {
			C.cvm_decref(v.cvm, syncs[i].cvmVal)
		}
	}()
	for i := range syncs {
		s := syncs[i]
		// Read-only calls (orjson.dumps, validate_python, ...) leave every
		// mirror byte-identical to the CVM container it was built from, so the
		// full clear-and-rebuild below is provably a no-op. Compare against the
		// registration snapshot and skip the write-back when nothing changed;
		// release the snapshot either way so no Go reference outlives the call.
		if mutSyncClean(&s) {
			syncs[i].snap = nil
			continue
		}
		snap := s.snap
		syncs[i].snap = nil
		switch s.kind {
		case C.CVM_OBJ_LIST:
			gl := s.goVal.AsList()
			cl := (*C.CvmList)(unsafe.Pointer(uintptr(s.cvmVal)))
			C.cvm_list_clear_and_resize(v.cvm, cl, C.uint32_t(len(gl.Items)))
			for _, item := range gl.Items {
				C.cvm_list_push_steal(cl, v.goValToCvmWithSyncs(item, "", "", syncs))
			}
		case C.CVM_OBJ_DICT:
			gd := s.goVal.AsDict()
			cd := (*C.CvmDict)(unsafe.Pointer(uintptr(s.cvmVal)))
			if snap == nil {
				C.cvm_dict_clear(v.cvm, cd)
				for _, it := range gd.Items() {
					ck := v.goValToCvmWithSyncs(it.Key, "", "", syncs)
					cv := v.goValToCvmWithSyncs(it.Value, "", "", syncs)
					C.cvm_dict_set_steal(v.cvm, cd, ck, cv)
				}
			} else {
				for j := 0; j+1 < len(snap); j += 2 {
					if _, still := gd.Get(snap[j]); !still {
						ck := v.goValToCvmWithSyncs(snap[j], "", "", syncs)
						C.cvm_dict_del(v.cvm, cd, ck)
						C.cvm_decref(v.cvm, ck)
					}
				}
				for _, it := range gd.Items() {
					unchanged := false
					for j := 0; j+1 < len(snap); j += 2 {
						if snap[j] == it.Key && snap[j+1] == it.Value {
							unchanged = true
							break
						}
					}
					if !unchanged {
						ck := v.goValToCvmWithSyncs(it.Key, "", "", syncs)
						cv := v.goValToCvmWithSyncs(it.Value, "", "", syncs)
						C.cvm_dict_set_steal(v.cvm, cd, ck, cv)
					}
				}
			}
			if s.dictCache {
				v.refreshDictMirror(s.cvmVal, s.goVal)
			}
		case C.CVM_OBJ_SET:
			gs := s.goVal.AsSet()
			cs := (*C.CvmSet)(unsafe.Pointer(uintptr(s.cvmVal)))
			C.cvm_set_clear(v.cvm, cs)
			gs.ForEach(func(sk val.Value) bool {
				ck := v.goValToCvmWithSyncs(sk, "", "", syncs)
				C.cvm_set_replace_item(v.cvm, cs, ck)
				return true
			})
		case C.CVM_OBJ_BYTEARRAY:
			gba := s.goVal.AsByteArray()
			var ptr *C.uint8_t
			var n C.uint32_t
			if bool(C.cvm_bytes_view(s.cvmVal, &ptr, &n)) && n > 0 && ptr != nil && int(n) == len(gba.Bytes()) {
				dst := unsafe.Slice((*byte)(unsafe.Pointer(ptr)), int(n))
				copy(dst, gba.Bytes())
			}
		}
	}
}

func (v *VM) rememberCvmExc(goExc val.Value, cv C.CvmValue) {
	if goExc.HeaderPtr() == nil {
		return
	}
	key := unsafe.Pointer(goExc.HeaderPtr())
	v.pendingMu.Lock()
	if !v.closed {
		if v.cvmExcBackrefs == nil {
			v.cvmExcBackrefs = make(map[unsafe.Pointer]C.CvmValue)
		}
		if _, exists := v.cvmExcBackrefs[key]; !exists {
			C.cvm_incref(cv)
			v.cvmExcBackrefs[key] = cv
		}
		v.cvmExcBackrefsActive.Store(true)
	}
	v.pendingMu.Unlock()
}

func (v *VM) cvmExcToGoExc(cv C.CvmValue, excType, excMsg string) val.Value {
	goExc := val.NewException(goExcTypeByName(excType), excMsg)
	v.rememberCvmExc(goExc, cv)
	return goExc
}

func lookupMutSync(syncs []mutContainerSync, pv val.Value) (C.CvmValue, bool) {
	hp := pv.HeaderPtr()
	if hp == nil {
		return 0, false
	}
	for i := range syncs {
		if syncs[i].goVal.HeaderPtr() == hp {
			return syncs[i].cvmVal, true
		}
	}
	return 0, false
}

// cvmFlatContainerKind reports whether pv is a plain tuple/list/dict eligible
// for the bulk Go->CVM transfer.
func cvmFlatContainerKind(pv val.Value) bool {
	switch pv.Kind() {
	case val.KindTuple, val.KindList, val.KindDict:
		return true
	}
	return false
}

// goValFlatEncodable reports whether pv and its whole subtree can be encoded by
// the bulk reverse transfer. Typed containers, instances, sets, bytearrays and
// values already registered by syncs fall back to the per-element path so the
// bulk encoder never has to reproduce those special cases.
func (v *VM) goValFlatEncodable(pv val.Value, syncs []mutContainerSync) bool {
	switch pv.Kind() {
	case val.KindNone, val.KindBool, val.KindInt64, val.KindFloat64,
		val.KindInlineStr, val.KindString, val.KindBytes:
		return true
	case val.KindTuple:
		if pv.Type() != nil && pv.Type() != val.TupleType {
			return false
		}
		items := pv.AsTuple().Items
		if len(items) > 0xFFFF {
			return false
		}
		for _, it := range items {
			if !v.goValFlatEncodable(it, syncs) {
				return false
			}
		}
		return true
	case val.KindList:
		if pv.Type() != nil && pv.Type() != val.ListType {
			return false
		}
		items := pv.AsList().Items
		if len(items) > 0xFFFF {
			return false
		}
		if _, ok := lookupMutSync(syncs, pv); ok {
			return false
		}
		for _, it := range items {
			if !v.goValFlatEncodable(it, syncs) {
				return false
			}
		}
		return true
	case val.KindDict:
		gd := pv.AsDict()
		if (gd.Header.Type != nil && gd.Header.Type != val.DictType) || gd.Attrs != nil {
			return false
		}
		if gd.Len() > 0xFFFF {
			return false
		}
		if _, ok := lookupMutSync(syncs, pv); ok {
			return false
		}
		for _, it := range gd.Items() {
			if !v.goValFlatEncodable(it.Key, syncs) || !v.goValFlatEncodable(it.Value, syncs) {
				return false
			}
		}
		return true
	}
	return false
}

// goValFlatEncode appends pv's subtree to the postfix item stream. String and
// bytes payloads are appended to data and referenced by offset, so the whole
// transfer buffer stays pointer-free.
func (v *VM) goValFlatEncode(pv val.Value, items *[]C.CvmBridgeItem, data *[]byte) {
	switch pv.Kind() {
	case val.KindNone:
		*items = append(*items, C.CvmBridgeItem{kind: C.CVM_BR_NONE})
	case val.KindBool:
		var pl uint64
		if pv.AsBool() {
			pl = 1
		}
		*items = append(*items, C.CvmBridgeItem{kind: C.CVM_BR_BOOL, payload: C.uint64_t(pl)})
	case val.KindInt64:
		*items = append(*items, C.CvmBridgeItem{kind: C.CVM_BR_INT, payload: C.uint64_t(pv.AsInt64())})
	case val.KindFloat64:
		*items = append(*items, C.CvmBridgeItem{kind: C.CVM_BR_FLOAT, payload: C.uint64_t(math.Float64bits(pv.AsFloat64()))})
	case val.KindInlineStr, val.KindString:
		s := pv.AsString()
		off := len(*data)
		*data = append(*data, s...)
		*items = append(*items, C.CvmBridgeItem{kind: C.CVM_BR_STR, len: C.uint32_t(len(s)), data_off: C.uint32_t(off)})
	case val.KindBytes:
		b := pv.AsBytes().Data
		off := len(*data)
		*data = append(*data, b...)
		*items = append(*items, C.CvmBridgeItem{kind: C.CVM_BR_BYTES, len: C.uint32_t(len(b)), data_off: C.uint32_t(off)})
	case val.KindTuple:
		its := pv.AsTuple().Items
		for _, it := range its {
			v.goValFlatEncode(it, items, data)
		}
		*items = append(*items, C.CvmBridgeItem{kind: C.CVM_BR_TUPLE, children: C.uint16_t(len(its))})
	case val.KindList:
		its := pv.AsList().Items
		for _, it := range its {
			v.goValFlatEncode(it, items, data)
		}
		*items = append(*items, C.CvmBridgeItem{kind: C.CVM_BR_LIST, children: C.uint16_t(len(its))})
	case val.KindDict:
		gd := pv.AsDict()
		n := 0
		for _, it := range gd.Items() {
			v.goValFlatEncode(it.Key, items, data)
			v.goValFlatEncode(it.Value, items, data)
			n++
		}
		*items = append(*items, C.CvmBridgeItem{kind: C.CVM_BR_DICT, children: C.uint16_t(n)})
	}
}

// goValToCvmFlat performs the bulk Go->CVM transfer for a validated plain
// container tree in a single crossing.
func (v *VM) goValToCvmFlat(pv val.Value) C.CvmValue {
	items := make([]C.CvmBridgeItem, 0, 16)
	data := make([]byte, 0, 64)
	v.goValFlatEncode(pv, &items, &data)
	var iptr *C.CvmBridgeItem
	if len(items) > 0 {
		iptr = &items[0]
	}
	var dptr *C.uint8_t
	if len(data) > 0 {
		dptr = (*C.uint8_t)(unsafe.Pointer(&data[0]))
	}
	return C.cvm_bridge_import(v.cvm, iptr, C.uint32_t(len(items)), dptr, C.uint32_t(len(data)))
}

// goValToCvm marshals a Go val.Value into an owned CvmValue.
// Primitives and tuples marshal by value; opaque Go stdlib objects wrap in CVM_OBJ_GO_PROXY.
func (v *VM) goValToCvm(pv val.Value, modName, symName string) C.CvmValue {
	return v.goValToCvmWithSyncs(pv, modName, symName, nil)
}

func (v *VM) goValToCvmWithSyncs(pv val.Value, modName, symName string, syncs []mutContainerSync) C.CvmValue {
	// Fast path for scalar and Go-proxy results. These kinds never carry
	// exception/mirror/context backrefs or mutable-container sync state, so
	// they can skip the generic bridge bookkeeping and its mutex traffic.
	switch pv.Kind() {
	case val.KindNone:
		return C.cvm_val_none()
	case val.KindBool:
		if pv.AsBool() {
			return C.cvm_val_true()
		}
		return C.cvm_val_false()
	case val.KindInt64:
		return C.cvm_int_from_i64(v.cvm, C.int64_t(pv.AsInt64()))
	case val.KindFloat64:
		return C.cvm_float_new(v.cvm, C.double(pv.AsFloat64()))
	case val.KindComplex:
		cx := pv.AsComplex()
		return C.cvm_complex_new(v.cvm, C.double(cx.Real), C.double(cx.Imag))
	case val.KindInlineStr, val.KindString:
		return v.newCvmString(pv.AsString())
	case val.KindBytes:
		bs := pv.AsBytes().Data
		var ptr unsafe.Pointer
		if len(bs) > 0 {
			ptr = unsafe.Pointer(&bs[0])
		}
		return C.cvm_bytes_from_buf(v.cvm, ptr, C.uint32_t(len(bs)))
	case val.KindNotImplemented:
		return C.cvm_val_not_impl()
	case val.KindEllipsis:
		return C.cvm_val_ellipsis()
	case val.KindNative:
		if cvmCtxRefType == nil || pv.Type() != cvmCtxRefType {
			return v.WrapGoValue(pv, modName, symName)
		}
	case val.KindBuiltinFunc:
		if !v.cvmCallbacksActive.Load() {
			if symName == "" {
				symName = pv.AsBuiltinFunc().Name
			}
			return v.WrapGoValue(pv, modName, symName)
		}
	case val.KindModule:
		if symName == "" {
			symName = pv.AsModule().Name
		}
		return v.WrapGoValue(pv, modName, symName)
	}
	if pv.HeaderPtr() != nil && v.cvmExcBackrefsActive.Load() {
		v.pendingMu.Lock()
		src, ok := v.cvmExcBackrefs[unsafe.Pointer(pv.HeaderPtr())]
		v.pendingMu.Unlock()
		if ok {
			C.cvm_incref(src)
			return src
		}
	}
	if pv.Kind() == val.KindInstance && pv.HeaderPtr() != nil {
		if cvmFuncProxyType != nil && pv.Type() == cvmFuncProxyType {
			if fp := lookupCvmFuncProxy(pv); fp != nil && fp.vm == v && fp.handle != nil && !fp.handle.released.Load() {
				C.cvm_incref(fp.handle.val)
				return fp.handle.val
			}
		}
		if v.mirrorActive.Load() {
			v.pendingMu.Lock()
			src, ok := v.mirrorBackrefs[instPtrOf(pv)]
			v.pendingMu.Unlock()
			if ok {
				C.cvm_incref(src)
				return src
			}
		}
		if ct, ok := v.cvmClassPtrForMirrorGoType(pv.Type()); ok {
			ci := C.cvm_instance_new(v.cvm, (*C.CvmType)(ct))
			if ci != nil {
				cInst := C.cvm_from_obj(unsafe.Pointer(ci))
				gi := pv.AsInstance()
				if gi != nil && gi.Shape != nil {
					for _, attr := range gi.Shape.Attrs {
						sv, has := gi.GetSlot(attr.Index)
						if !has {
							continue
						}
						if attr.Name.StringEquals("__dict__") && sv.IsDict() {
							cd := C.cvm_instance_get_dict(v.cvm, ci)
							if cd != nil {
								for _, it := range sv.AsDict().Items() {
									ck := v.goValToCvmWithSyncs(it.Key, modName, symName, syncs)
									cv := v.goValToCvmWithSyncs(it.Value, modName, symName, syncs)
									C.cvm_dict_set_steal(v.cvm, cd, ck, cv)
								}
							}
							continue
						}
						cv := v.goValToCvmWithSyncs(sv, modName, symName, syncs)
						ck := v.newCvmString(attr.Name.AsString())
						C.cvm_setattr(v.cvm, cInst, ck, cv)
						if C.cvm_vm_has_exc(v.cvm) != 0 {
							C.cvm_clear_exception(v.cvm)
						}
						C.cvm_decref(v.cvm, ck)
						C.cvm_decref(v.cvm, cv)
					}
				}
				return cInst
			}
		}
	}
	// Go-host deque/StringIO/BytesIO values convert to the native CVM
	// types by snapshot (content + position), matching the C2Go
	// direction: crossing the bridge copies, CVM-side use is native.
	if pv.Kind() == val.KindInstance && pv.Type() != nil {
		switch pv.Type() {
		case vm.DequeType:
			if cv := v.goToNativeDeque(pv, modName, symName); cv != C.cvm_val_unbound() {
				return cv
			}
		case vm.StringIOType:
			if cv := v.goToNativeStringIO(pv, modName, symName); cv != C.cvm_val_unbound() {
				return cv
			}
		case vm.BytesIOType:
			if cv := v.goToNativeBytesIO(pv, modName, symName); cv != C.cvm_val_unbound() {
				return cv
			}
		}
	}
	if refCv, ok := v.lookupCtxRef(pv); ok {
		return refCv
	}
	// Plain container trees cross to CVM in a single flat transfer.
	if cvmFlatContainerKind(pv) && v.goValFlatEncodable(pv, syncs) {
		return v.goValToCvmFlat(pv)
	}
	switch pv.Kind() {
	case val.KindNone:
		return C.cvm_val_none()
	case val.KindBool:
		if pv.AsBool() {
			return C.cvm_val_true()
		}
		return C.cvm_val_false()
	case val.KindInt64:
		return C.cvm_int_from_i64(v.cvm, C.int64_t(pv.AsInt64()))
	case val.KindBigInt:
		bi := pv.AsBigInt()
		if bi.Val.IsInt64() {
			return C.cvm_bigint_from_i64(v.cvm, C.int64_t(bi.Val.Int64()))
		}
		s := bi.Val.String()
		cs := C.CString(s)
		cv := C.cvm_bigint_from_str(v.cvm, cs, C.uint32_t(len(s)), 10)
		C.free(unsafe.Pointer(cs))
		return cv
	case val.KindFloat64:
		return C.cvm_float_new(v.cvm, C.double(pv.AsFloat64()))
	case val.KindInlineStr, val.KindString:
		return v.newCvmString(pv.AsString())
	case val.KindBytes:
		bs := pv.AsBytes().Data
		var ptr unsafe.Pointer
		if len(bs) > 0 {
			ptr = unsafe.Pointer(&bs[0])
		}
		return C.cvm_bytes_from_buf(v.cvm, ptr, C.uint32_t(len(bs)))
	case val.KindByteArray:
		bs := pv.AsByteArray().Bytes()
		var ptr *C.uint8_t
		if len(bs) > 0 {
			ptr = (*C.uint8_t)(unsafe.Pointer(&bs[0]))
		}
		ba := C.cvm_bytearray_new(v.cvm, ptr, C.uint32_t(len(bs)))
		return C.cvm_from_obj(unsafe.Pointer(ba))
	case val.KindNotImplemented:
		return C.cvm_val_not_impl()
	case val.KindEllipsis:
		return C.cvm_val_ellipsis()
	case val.KindSlice:
		sl := pv.AsSlice()
		start := v.goValToCvmWithSyncs(sl.Start, modName, symName, syncs)
		stop := v.goValToCvmWithSyncs(sl.Stop, modName, symName, syncs)
		step := v.goValToCvmWithSyncs(sl.Step, modName, symName, syncs)
		cs := C.cvm_slice_new(v.cvm, start, stop, step)
		C.cvm_decref(v.cvm, start)
		C.cvm_decref(v.cvm, stop)
		C.cvm_decref(v.cvm, step)
		return C.cvm_from_obj(unsafe.Pointer(cs))
	case val.KindTuple:
		if pv.Type() != nil && pv.Type() != val.TupleType {
			return v.WrapGoValue(pv, modName, symName)
		}
		items := pv.AsTuple().Items
		t := C.cvm_tuple_new(v.cvm, C.uint32_t(len(items)))
		for i, item := range items {
			C.cvm_tuple_put_steal(t, C.uint32_t(i), v.goValToCvmWithSyncs(item, modName, symName, syncs))
		}
		C.cvm_tuple_finalize_gc(v.cvm, t)
		return C.cvm_from_obj(unsafe.Pointer(t))
	case val.KindList:
		if len(syncs) > 0 {
			if orig, ok := lookupMutSync(syncs, pv); ok {
				C.cvm_incref(orig)
				return orig
			}
		}
		if pv.Type() != nil && pv.Type() != val.ListType {
			return v.WrapGoValue(pv, modName, symName)
		}
		items := pv.AsList().Items
		lst := C.cvm_list_new(v.cvm, C.uint32_t(len(items)))
		for _, item := range items {
			cv := v.goValToCvmWithSyncs(item, modName, symName, syncs)
			C.cvm_list_append(v.cvm, lst, cv)
			C.cvm_decref(v.cvm, cv)
		}
		return C.cvm_from_obj(unsafe.Pointer(lst))
	case val.KindDict:
		if len(syncs) > 0 {
			if orig, ok := lookupMutSync(syncs, pv); ok {
				C.cvm_incref(orig)
				return orig
			}
		}
		gd := pv.AsDict()
		if (gd.Header.Type != nil && gd.Header.Type != val.DictType) || gd.Attrs != nil {
			return v.WrapGoValue(pv, modName, symName)
		}
		cd := C.cvm_dict_new(v.cvm, C.uint32_t(gd.Len()*2+4))
		for _, it := range gd.Items() {
			ck := v.goValToCvmWithSyncs(it.Key, modName, symName, syncs)
			cv := v.goValToCvmWithSyncs(it.Value, modName, symName, syncs)
			C.cvm_dict_set_steal(v.cvm, cd, ck, cv)
		}
		return C.cvm_from_obj(unsafe.Pointer(cd))
	case val.KindSet:
		gs := pv.AsSet()
		cs := C.cvm_set_new(v.cvm, C.uint32_t(gs.Len()+4), C.bool(pv.IsFrozenSet()))
		gs.ForEach(func(sk val.Value) bool {
			ck := v.goValToCvm(sk, modName, symName)
			C.cvm_set_replace_item(v.cvm, cs, ck)
			return true
		})
		return C.cvm_from_obj(unsafe.Pointer(cs))
	case val.KindMappingProxy:
		// Convert to the native C mappingproxy: as a generic Go proxy
		// the mapping is invisible to CVM subscript/len/iter, which
		// empties inspect.Signature.parameters.
		mp := pv.AsMappingProxy()
		if tp := pv.Type(); tp != nil && val.FrozenDictType != nil &&
			(tp == val.FrozenDictType || val.IsSubclass(tp, val.FrozenDictType)) {
			// A Python 3.15 frozendict reaches the bridge as a
			// mappingproxy-kind value tagged with the frozendict type.
			// The CVM exposes `frozendict` as `dict` (cvm_type.c), so
			// hand the backing mapping over as a plain dict instead of
			// a read-only mappingproxy. Otherwise native extensions that
			// assemble model payloads from frozendicts (pydantic-core)
			// leave dict-typed fields holding read-only proxies, which
			// serialize as null and reject item assignment.
			return v.goValToCvmWithSyncs(mp.Mapping, modName, symName, syncs)
		}
		target := v.goValToCvm(mp.Mapping, modName, symName)
		native := C.cvm_mappingproxy_new(v.cvm, target)
		C.cvm_decref(v.cvm, target)
		return C.cvm_from_obj(unsafe.Pointer(native))
	default:
		if pv.Kind() == val.KindBuiltinFunc {
			bf := pv.AsBuiltinFunc()
			if v.cvmCallbacksActive.Load() {
				v.pendingMu.Lock()
				h := v.cvmCallbacks[bf]
				v.pendingMu.Unlock()
				if h != nil && !h.released.Load() {
					C.cvm_incref(h.val)
					return h.val
				}
			}
			if symName == "" {
				symName = bf.Name
			}
		} else if pv.Kind() == val.KindType {
			switch pv.AsType() {
			case val.TypeType:
				if v.cvm.type_type != nil {
					cv := C.cvm_from_obj(unsafe.Pointer(v.cvm.type_type))
					C.cvm_incref(cv)
					return cv
				}
			case val.ObjectType:
				if v.cvm.type_object != nil {
					cv := C.cvm_from_obj(unsafe.Pointer(v.cvm.type_object))
					C.cvm_incref(cv)
					return cv
				}
			default:
				if ct, ok := v.cvmClassPtrForMirrorGoType(pv.AsType()); ok {
					cv := C.CvmValue(uintptr(ct))
					C.cvm_incref(cv)
					return cv
				}
			}
			if symName == "" {
				symName = pv.AsType().Name
			}
		} else if symName == "" && pv.Kind() == val.KindModule {
			symName = pv.AsModule().Name
		}
		return v.WrapGoValue(pv, modName, symName)
	}
}

// tryFspathConvert converts a CVM instance implementing __fspath__
// (e.g. pathlib.Path) by invoking it in CVM, so Go stdlib path handling
// (pathArg/fspathOf) receives a plain str/bytes value.
func (v *VM) tryFspathConvert(cv C.CvmValue) (val.Value, bool) {
	if C.cvm_instance_has_fspath(v.cvm, cv) == 0 {
		return val.NoneVal(), false
	}
	name := v.newCvmString("__fspath__")
	fn := C.cvm_getattr(v.cvm, cv, name)
	C.cvm_decref(v.cvm, name)
	if fn == C.cvm_val_unbound() {
		C.cvm_clear_exception(v.cvm)
		return val.NoneVal(), false
	}
	res := C.cvm_call_value_from_go(v.cvm, fn, nil, 0, nil)
	C.cvm_decref(v.cvm, fn)
	if res == C.cvm_val_unbound() {
		C.cvm_clear_exception(v.cvm)
		return val.NoneVal(), false
	}
	gv := v.cvmValToGoVal(res, nil)
	C.cvm_decref(v.cvm, res)
	if gv.IsAnyString() || gv.IsBytes() {
		return gv, true
	}
	return val.NoneVal(), false
}

// cvmCodeObjectToGoVal reconstructs a Go *vm.CodeObject from a CVM-native
// code object (cold path only; e.g. marshal.dumps of a compiled code object).
// Nested code constants recurse through cvmValToGoVal.
// cvmValToGoValFspath converts PathLike instances, including inside
// list/tuple argument vectors, to their os.fspath() string value.
func (v *VM) cvmValToGoValFspath(cv C.CvmValue, syncs *[]mutContainerSync) val.Value {
	kind := int(C.cvm_val_kind_go(cv))
	switch kind {
	case int(C.CVM_OBJ_INSTANCE):
		if fsv, ok := v.tryFspathConvert(cv); ok {
			return fsv
		}
	case int(C.CVM_OBJ_LIST):
		n := uint32(C.cvm_list_len(cv))
		items := make([]val.Value, n)
		for i := range n {
			items[i] = v.cvmValToGoValFspath(C.cvm_list_item(cv, C.uint32_t(i)), syncs)
		}
		return val.NewListVal(items...)
	case int(C.CVM_OBJ_TUPLE):
		n := uint32(C.cvm_tuple_len(cv))
		items := make([]val.Value, n)
		for i := range n {
			items[i] = v.cvmValToGoValFspath(C.cvm_tuple_item(cv, C.uint32_t(i)), syncs)
		}
		return val.NewListVal(items...)
	}
	return v.cvmValToGoVal(cv, syncs)
}

func (v *VM) cvmCodeObjectToGoVal(cv C.CvmValue, syncs *[]mutContainerSync) val.Value {
	co := C.cvm_code_of(cv)
	if co == nil {
		return val.NoneVal()
	}
	var sc [21]C.int32_t
	C.cvm_code_scalars(co, &sc[0])
	strOf := func(cval C.CvmValue) string {
		gv := v.cvmValToGoVal(cval, syncs)
		if gv.IsAnyString() {
			return gv.AsString()
		}
		return ""
	}
	valsOf := func(n C.int32_t, at func(uint32) C.CvmValue) []val.Value {
		if n <= 0 {
			return nil
		}
		out := make([]val.Value, n)
		for i := range n {
			out[i] = v.cvmValToGoVal(at(uint32(i)), syncs)
		}
		return out
	}
	flags := uint32(sc[20])
	gco := &vm.CodeObject{
		Name:               strOf(C.cvm_code_name_val(co)),
		QualName:           strOf(C.cvm_code_qualname_val(co)),
		FileName:           strOf(C.cvm_code_filename_val(co)),
		FirstLineNo:        int(sc[19]),
		PosOnlyArgCount:    int(sc[11]),
		KWOnlyArgCount:     int(sc[12]),
		NumLocals:          int(sc[9]),
		NumParams:          int(sc[10]),
		DirectCaptureBase:  int(sc[14]),
		DirectCaptureCount: int(sc[15]),
		MaxStackSize:       int(sc[18]),
		Flags:              flags,
		IsGenerator:        flags&vm.CO_GENERATOR != 0,
		IsCoroutine:        flags&vm.CO_COROUTINE != 0,
		IsAsyncGenerator:   flags&vm.CO_ASYNC_GENERATOR != 0,
		Consts:             valsOf(sc[1], func(i uint32) C.CvmValue { return C.cvm_code_const_at(co, C.uint32_t(i)) }),
		VarNames:           valsOf(sc[2], func(i uint32) C.CvmValue { return C.cvm_code_varname_at(co, C.uint32_t(i)) }),
		ParamNames:         valsOf(sc[3], func(i uint32) C.CvmValue { return C.cvm_code_param_at(co, C.uint32_t(i)) }),
		CellVars:           valsOf(sc[4], func(i uint32) C.CvmValue { return C.cvm_code_cellvar_at(co, C.uint32_t(i)) }),
		FreeVars:           valsOf(sc[5], func(i uint32) C.CvmValue { return C.cvm_code_freevar_at(co, C.uint32_t(i)) }),
	}
	if sc[0] > 0 {
		gco.Code = make([]uint32, sc[0])
		for i := range gco.Code {
			gco.Code[i] = uint32(C.cvm_code_word_at(co, C.uint32_t(i)))
		}
	}
	if sc[6] > 0 {
		gco.CellParamIndices = make([]int, sc[6])
		for i := range gco.CellParamIndices {
			gco.CellParamIndices[i] = int(C.cvm_code_cellparam_at(co, C.uint32_t(i)))
		}
	}
	if sc[7] > 0 {
		gco.ExceptionTable = make([]vm.ExceptionEntry, sc[7])
		for i := range gco.ExceptionTable {
			var start, end, target, depth C.int32_t
			var push C.uint8_t
			C.cvm_code_exc_at(co, C.uint32_t(i), &start, &end, &target, &depth, &push)
			gco.ExceptionTable[i] = vm.ExceptionEntry{
				StartIP: int(start), EndIP: int(end), TargetIP: int(target),
				TargetStackDepth: int(depth), PushLasti: push != 0,
			}
		}
	}
	if sc[8] > 0 {
		gco.LineSpans = make([]vm.LineSpanEntry, sc[8])
		for i := range gco.LineSpans {
			var start, end, line, col C.uint32_t
			C.cvm_code_line_at(co, C.uint32_t(i), &start, &end, &line, &col)
			gco.LineSpans[i] = vm.LineSpanEntry{
				StartIP: uint32(start), EndIP: uint32(end), Line: uint32(line), Col: uint32(col),
			}
		}
	}
	return vm.NewCodeVal(gco.Init())
}

// cvmValToGoVal converts a borrowed CvmValue into a Go val.Value.
// newSharedBufferRelease returns a hook that drops the reference that keeps
// the owner of a borrowed CVM buffer alive. The hook is idempotent and is
// also invoked by Close when a native extension never released the view.
func (v *VM) newSharedBufferRelease(owner C.CvmValue) func() {
	var once sync.Once
	var id uint64
	release := func() {
		once.Do(func() {
			// This hook can run on a Go cleanup goroutine, which is not
			// synchronized with the main thread's CVM access. Never call
			// into the CVM directly here; defer the decref to the next
			// safe point on the VM thread.
			v.pendingMu.Lock()
			delete(v.pendingSharedBuffers, id)
			v.pendingDecref = append(v.pendingDecref, owner)
			v.pendingDecrefN.Add(1)
			v.pendingMu.Unlock()
		})
	}
	v.pendingMu.Lock()
	if v.pendingSharedBuffers == nil {
		v.pendingSharedBuffers = make(map[uint64]func())
	}
	v.sharedBufferSeq++
	id = v.sharedBufferSeq
	v.pendingSharedBuffers[id] = release
	v.pendingMu.Unlock()
	return release
}

// cvmSharedBufferVal borrows the backing storage of a CVM bytearray or
// memoryview and returns a Go object that aliases it. Borrowing keeps the
// real pointer, the real stride and the real mutability, so a native
// extension can see overlapping views and strided views for what they are.
// It reports false when the storage cannot be borrowed safely.
func (v *VM) cvmSharedBufferVal(cv C.CvmValue) (val.Value, bool) {
	var ptr *C.uint8_t
	var length C.int64_t
	var stride C.int64_t
	var readonly C.int
	var avail C.int64_t
	var owner C.CvmValue
	if !bool(C.cvm_shared_buffer_info(cv, &ptr, &length, &stride, &readonly, &avail, &owner)) {
		return val.Value{}, false
	}
	if length < 0 {
		length = 0
	}
	// The addressable range is bounded by the root owner of the storage.
	extent := length
	if stride != 0 {
		step := stride
		if step < 0 {
			step = -step
		}
		extent = (length-1)*step + 1
	}
	if extent < 0 {
		extent = 0
	}
	if int64(extent) > int64(avail) {
		extent = C.int64_t(avail)
	}
	var ptrAddr uintptr
	if ptr != nil && extent > 0 {
		ptrAddr = uintptr(unsafe.Pointer(ptr))
	}
	release := v.newSharedBufferRelease(owner)
	if C.cvm_val_kind_go(cv) == C.CVM_OBJ_BYTEARRAY {
		return val.NewOffHeapByteArrayVal(ptrAddr, int(length), release), true
	}
	return val.NewOffHeapMemoryViewVal(ptrAddr, int(length), int(stride), readonly != 0, release), true
}

// cvmExportSeq flattens a CVM tuple/list into Go memory in one C->Go
// crossing. The descriptor array is copied out of the VM-owned scratch before
// any nested conversion can reuse the scratch; the STR/BYTES descriptors
// borrow the owning CVM object's bytes, which stay alive for the crossing.
func (v *VM) cvmExportSeq(cv C.CvmValue) []C.CvmArgDesc {
	n := uint32(C.cvm_bridge_export_seq(v.cvm, cv))
	if n == 0 {
		return nil
	}
	src := unsafe.Slice((*C.CvmArgDesc)(unsafe.Pointer(v.cvm.bridge_items)), int(n))
	return append([]C.CvmArgDesc(nil), src...)
}

// cvmExportDict flattens a CVM dict into interleaved key/value descriptors in
// insertion order, copied into Go memory for the same reason as cvmExportSeq.
func (v *VM) cvmExportDict(cv C.CvmValue) []C.CvmArgDesc {
	n := uint32(C.cvm_bridge_export_dict(v.cvm, cv))
	if n == 0 {
		return nil
	}
	src := unsafe.Slice((*C.CvmArgDesc)(unsafe.Pointer(v.cvm.bridge_items)), int(n))
	return append([]C.CvmArgDesc(nil), src...)
}

type cvmDictMirrorEntry struct {
	cv      C.CvmValue
	version uint32
	gd      val.Value
	snap    []val.Value
	stub    uintptr
}

const cvmDictMirrorCacheLimit = 64

// lookupDictMirror returns a retained Go dict mirror when the CVM dict has not
// been mutated since the mirror was last synchronized. The CVM dict version is
// bumped on every CVM-side mutation, so a version match proves the mirror is
// current.
func (v *VM) lookupDictMirror(cv C.CvmValue) (val.Value, []val.Value, bool) {
	ver := uint32(C.cvm_dict_version_go(cv))
	v.pendingMu.Lock()
	ent := v.dictMirrorCache[uintptr(cv)]
	if ent != nil && ent.version == ver {
		gd, snap := ent.gd, ent.snap
		v.pendingMu.Unlock()
		return gd, snap, true
	}
	v.pendingMu.Unlock()
	return val.NoneVal(), nil, false
}

func (v *VM) storeDictMirror(cv C.CvmValue, gd val.Value, snap []val.Value) {
	ver := uint32(C.cvm_dict_version_go(cv))
	key := uintptr(cv)
	v.pendingMu.Lock()
	if ent := v.dictMirrorCache[key]; ent != nil && ent.gd.HeaderPtr() == gd.HeaderPtr() {
		ent.version = ver
		ent.snap = snap
		v.pendingMu.Unlock()
		return
	}
	v.pendingMu.Unlock()

	// Keep the compact dict stub alive alongside the cached Go mirror so
	// repeated attribute reads reuse the same C-visible object instead of
	// reallocating and re-activating its ownership ledger every time.
	stub := cvmPtrAddr(val.ArenaToStub(gd))

	v.pendingMu.Lock()
	if v.dictMirrorCache == nil {
		v.dictMirrorCache = make(map[uintptr]*cvmDictMirrorEntry)
	}
	if ent := v.dictMirrorCache[key]; ent != nil {
		oldStub := ent.stub
		ent.version = ver
		ent.gd = gd
		ent.snap = snap
		ent.stub = stub
		v.pendingMu.Unlock()
		if oldStub != 0 {
			capi.Py_DecRef(cvmAddrPtr(oldStub))
		}
		return
	}
	var evicted C.CvmValue
	var evictedStub uintptr
	if len(v.dictMirrorOrder) >= cvmDictMirrorCacheLimit {
		oldKey := v.dictMirrorOrder[0]
		v.dictMirrorOrder = v.dictMirrorOrder[1:]
		if old := v.dictMirrorCache[oldKey]; old != nil {
			evicted = old.cv
			evictedStub = old.stub
			delete(v.dictMirrorCache, oldKey)
		}
	}
	C.cvm_incref(cv)
	v.dictMirrorCache[key] = &cvmDictMirrorEntry{cv: cv, version: ver, gd: gd, snap: snap, stub: stub}
	v.dictMirrorOrder = append(v.dictMirrorOrder, key)
	v.pendingMu.Unlock()
	if evictedStub != 0 {
		capi.Py_DecRef(cvmAddrPtr(evictedStub))
	}
	if evicted != 0 {
		C.cvm_decref(v.cvm, evicted)
	}
}

func (v *VM) refreshDictMirror(cv C.CvmValue, gd val.Value) {
	ver := uint32(C.cvm_dict_version_go(cv))
	d := gd.AsDict()
	snap := make([]val.Value, 0, d.Len()*2)
	for _, it := range d.Items() {
		snap = append(snap, it.Key, it.Value)
	}
	var stub uintptr
	v.pendingMu.Lock()
	if ent := v.dictMirrorCache[uintptr(cv)]; ent != nil && ent.gd.HeaderPtr() == gd.HeaderPtr() {
		ent.version = ver
		ent.snap = snap
		stub = ent.stub
	}
	v.pendingMu.Unlock()
	if stub != 0 {
		val.ArenaSyncDictLen(cvmAddrPtr(stub))
	}
}

// Mutable containers are recorded in syncs so in-place mutations in Go propagate back to C.
func (v *VM) cvmValToGoVal(cv C.CvmValue, syncs *[]mutContainerSync) val.Value {
	kind := int(C.cvm_val_kind_go(cv))
	switch kind {
	case 100: // SMI
		return val.Int64Val(int64(C.cvm_as_smi(cv)))
	case 101, C.CVM_OBJ_STRING:
		return v.cvmStringValFromC(cv, kind)
	case 102: // None
		return val.NoneVal()
	case 103: // False
		return val.BoolVal(false)
	case 104: // True
		return val.BoolVal(true)
	case 105: // NotImplemented
		return val.NotImplementedVal()
	case 106: // Ellipsis
		return val.EllipsisVal()
	case C.CVM_OBJ_INT64:
		var iv C.int64_t
		C.cvm_val_as_i64(cv, &iv)
		return val.Int64Val(int64(iv))
	case C.CVM_OBJ_BIGINT:
		var iv C.int64_t
		if C.cvm_bigint_extract_i64(cv, &iv) != 0 {
			return val.Int64Val(int64(iv))
		}
		goV := v.cvmValToGo(cv)
		if bi, ok := goV.(*big.Int); ok {
			return val.NewBigIntVal(bi)
		}
		return val.Int64Val(0)
	case C.CVM_OBJ_FLOAT:
		return val.Float64Val(float64(C.cvm_float_val(cv)))
	case C.CVM_OBJ_BYTES, C.CVM_OBJ_BYTEARRAY, C.CVM_OBJ_MEMORYVIEW:
		// A bytearray or a memoryview is borrowed instead of copied: the
		// extension then sees the real pointer, the real stride and the real
		// mutability, so overlapping views stay detectable and a strided view
		// is still rejected as non-contiguous.
		if kind == C.CVM_OBJ_BYTEARRAY || kind == C.CVM_OBJ_MEMORYVIEW {
			if shared, ok := v.cvmSharedBufferVal(cv); ok {
				return shared
			}
		}
		n := uint32(C.cvm_bytes_extract(cv, nil, 0))
		buf := make([]byte, n)
		if n > 0 {
			C.cvm_bytes_extract(cv, unsafe.Pointer(&buf[0]), C.uint32_t(n))
		}
		if kind == C.CVM_OBJ_BYTEARRAY {
			ba := val.NewByteArrayVal(buf)
			// Native bytearrays marshal by copy; register a write-back so
			// in-place writes by Go consumers (e.g. a C extension writing into
			// a caller-provided output buffer) reach the CVM bytearray.
			if syncs != nil {
				*syncs = append(*syncs, mutContainerSync{
					kind:   C.CVM_OBJ_BYTEARRAY,
					cvmVal: cv,
					goVal:  ba,
				})
			}
			return ba
		}
		return val.NewBytesVal(buf)
	case C.CVM_OBJ_GO_PROXY:
		if (C.cvm_go_proxy_flags(cv) & C.CVM_PROXY_FLAG_VAL) != 0 {
			hid := uint64(C.cvm_go_proxy_handle_id(cv))
			if pv, _, _, ok := v.lookupGoValHandle(hid); ok {
				return pv
			}
		}
		return v.wrapCvmCallableCached(cv)
	case C.CVM_OBJ_SLICE:
		var cs, ce, ct C.CvmValue
		C.cvm_slice_parts(cv, &cs, &ce, &ct)
		return val.NewSliceVal(
			v.cvmValToGoVal(cs, syncs),
			v.cvmValToGoVal(ce, syncs),
			v.cvmValToGoVal(ct, syncs),
		)
	case C.CVM_OBJ_TUPLE:
		descs := v.cvmExportSeq(cv)
		items := make([]val.Value, len(descs))
		for i := range descs {
			items[i] = v.cvmArgDescToGoVal(&descs[i], syncs)
		}
		return val.NewTupleFromOwnedSlice(items)
	case C.CVM_OBJ_LIST:
		descs := v.cvmExportSeq(cv)
		items := make([]val.Value, len(descs))
		for i := range descs {
			items[i] = v.cvmArgDescToGoVal(&descs[i], syncs)
		}
		gl := val.NewListFromOwnedSlice(items)
		if syncs != nil {
			*syncs = append(*syncs, mutContainerSync{
				kind:    C.CVM_OBJ_LIST,
				cvmVal:  cv,
				goVal:   gl,
				origLen: len(items),
				snap:    append([]val.Value(nil), items...),
			})
		}
		return gl
	case C.CVM_OBJ_DICT:
		if syncs != nil {
			if gd, snap, ok := v.lookupDictMirror(cv); ok {
				*syncs = append(*syncs, mutContainerSync{
					kind:      C.CVM_OBJ_DICT,
					cvmVal:    cv,
					goVal:     gd,
					origLen:   gd.AsDict().Len(),
					snap:      snap,
					dictCache: true,
				})
				return gd
			}
		}
		descs := v.cvmExportDict(cv)
		gd := val.NewDictVal(len(descs)/2 + 4)
		d := gd.AsDict()
		var snap []val.Value
		if syncs != nil {
			snap = make([]val.Value, 0, len(descs))
		}
		for i := 0; i+1 < len(descs); i += 2 {
			gk := v.cvmArgDescToGoVal(&descs[i], syncs)
			gvv := v.cvmArgDescToGoVal(&descs[i+1], syncs)
			d.Set(gk, gvv)
			if syncs != nil {
				snap = append(snap, gk, gvv)
			}
		}
		if syncs != nil {
			v.storeDictMirror(cv, gd, snap)
			*syncs = append(*syncs, mutContainerSync{
				kind:      C.CVM_OBJ_DICT,
				cvmVal:    cv,
				goVal:     gd,
				origLen:   d.Len(),
				snap:      snap,
				dictCache: true,
			})
		}
		return gd
	case C.CVM_OBJ_SET, C.CVM_OBJ_FROZENSET:
		capN := uint32(C.cvm_set_cap(cv))
		var items []val.Value
		for i := range capN {
			var ck C.CvmValue
			if C.cvm_set_item_at(cv, C.uint32_t(i), &ck) != 0 {
				items = append(items, v.cvmValToGoVal(ck, syncs))
			}
		}
		var gs val.Value
		if kind == C.CVM_OBJ_FROZENSET {
			gs = val.NewFrozenSetVal(items...)
		} else {
			gs = val.NewSetVal(items...)
		}
		s := gs.AsSet()
		if kind == C.CVM_OBJ_SET && syncs != nil {
			*syncs = append(*syncs, mutContainerSync{
				kind:    C.CVM_OBJ_SET,
				cvmVal:  cv,
				goVal:   gs,
				origLen: s.Len(),
			})
		}
		return gs
	case C.CVM_OBJ_GEN, C.CVM_OBJ_ITER:
		C.cvm_incref(cv)
		return v.wrapCvmIterator(cv)
	case C.CVM_OBJ_RANGE, C.CVM_OBJ_DICT_VIEW:
		drained := C.cvm_iter_drain_to_list(v.cvm, cv)
		if drained == C.cvm_val_unbound() {
			return val.NoneVal()
		}
		n := uint32(C.cvm_list_len(drained))
		items := make([]val.Value, n)
		for i := range n {
			items[i] = v.cvmValToGoVal(C.cvm_list_item(drained, C.uint32_t(i)), syncs)
		}
		C.cvm_decref(v.cvm, drained)
		return val.NewListVal(items...)
	case C.CVM_OBJ_INSTANCE:
		if gv, ok := v.lookupGoValCache(cv); ok {
			return gv
		}
		{
			var re, im C.double
			if C.cvm_val_complex_parts(v.cvm, cv, &re, &im) != 0 {
				return val.NewComplexVal(float64(re), float64(im))
			}
		}
		// Native deque/StringIO/BytesIO cross as delegating mirrors when
		// possible so Go consumers that dispatch methods generically
		// (e.g. TextIOWrapper over a BytesIO buffer) share the CVM
		// backing store and identity round-trips via the mirror
		// backref. Falls back to a content snapshot otherwise.
		switch int(C.cvm_native_backing_kind(cv)) {
		case int(C.CVM_OBJ_DEQUE), int(C.CVM_OBJ_STRINGIO), int(C.CVM_OBJ_BYTESIO):
			if mr, ok := v.mirroredInstanceForGo(cv, syncs); ok {
				return v.storeGoValCache(cv, mr)
			}
		}
		switch int(C.cvm_native_backing_kind(cv)) {
		case int(C.CVM_OBJ_DEQUE):
			return v.nativeDequeToGo(cv, syncs)
		case int(C.CVM_OBJ_STRINGIO):
			return v.nativeStringIOToGo(cv)
		case int(C.CVM_OBJ_BYTESIO):
			return v.nativeBytesIOToGo(cv)
		}
		if C.cvm_is_union_instance(v.cvm, cv) != 0 {
			argsT := C.cvm_union_args_tuple(v.cvm, cv)
			if argsT != C.cvm_val_unbound() {
				n := uint32(C.cvm_tuple_len(argsT))
				hasGoItem := false
				if n > 0 && val.UnionOrHook != nil {
					for i := range n {
						it := C.cvm_tuple_item(argsT, C.uint32_t(i))
						if int(C.cvm_val_kind_go(it)) == int(C.CVM_OBJ_GO_PROXY) || goTypeForCvmType(v.cvm, it) != nil {
							hasGoItem = true
							break
						}
					}
				}
				if n > 0 && val.UnionOrHook != nil && hasGoItem {
					_, goCtx := v.ensureGoHost()
					convItem := func(item C.CvmValue) val.Value {
						if item == C.cvm_from_obj(unsafe.Pointer(v.cvm.type_none)) {
							return val.NoneVal()
						}
						if gt := goTypeForCvmType(v.cvm, item); gt != nil {
							return val.TypeVal(gt)
						}
						return v.cvmValToGoVal(item, syncs)
					}
					acc := convItem(C.cvm_tuple_item(argsT, 0))
					okAll := true
					for i := uint32(1); okAll && i < n; i++ {
						item := convItem(C.cvm_tuple_item(argsT, C.uint32_t(i)))
						u, ok := val.UnionOrHook(goCtx, acc, item)
						if !ok {
							okAll = false
							break
						}
						acc = u
					}
					C.cvm_decref(v.cvm, argsT)
					if okAll {
						return acc
					}
				} else {
					C.cvm_decref(v.cvm, argsT)
				}
			}
		}
		// A class may define __buffer__ (PEP 688). Such an instance must not
		// be unwrapped to its base value: the hook, not the base storage, is
		// what the buffer protocol has to honour.
		if tp := C.cvm_instance_type_of(cv); tp != nil {
			kn := v.newCvmString("__buffer__")
			hasBufferHook := C.cvm_type_lookup_mro(tp, kn) != C.cvm_val_unbound()
			C.cvm_decref(v.cvm, kn)
			if hasBufferHook {
				if mr, ok := v.mirroredInstanceForGo(cv, syncs); ok {
					return v.storeGoValCache(cv, mr)
				}
			}
		}
		// Base-value shortcut: scalar-subclass instances cross as their
		// plain Go scalar. Callable native instances (attrgetter stores
		// its attribute name(s) in base_val) must NOT be unwrapped: Go
		// consumers would receive the raw string instead of a callable.
		hasCall := false
		if tp := C.cvm_instance_type_of(cv); tp != nil {
			kn := v.newCvmString("__call__")
			if C.cvm_type_lookup_mro(tp, kn) != C.cvm_val_unbound() {
				hasCall = true
			}
			C.cvm_decref(v.cvm, kn)
		}
		if !hasCall {
			if bv := C.cvm_instance_base_val(cv); bv != C.cvm_val_unbound() {
				bk := int(C.cvm_val_kind_go(bv))
				if bk == int(C.CVM_OBJ_GO_PROXY) {
					gv := v.cvmValToGoVal(bv, syncs)
					// io-subclass instances (e.g. rich's _Reader) must
					// cross as mirrors so Go consumers such as
					// TextIOWrapper can dispatch their Python-level
					// read/readinto/close methods; the blank Go base
					// instance carries none of them.
					if tp := gv.Type(); tp != nil {
						switch tp.Name {
						case "RawIOBase", "BufferedIOBase", "TextIOBase", "IOBase":
							if mr, ok := v.mirroredInstanceForGo(cv, syncs); ok {
								return v.storeGoValCache(cv, mr)
							}
						}
					}
					if gv.IsCInstance() {
						v.linkCInstanceSubclass(gv, cv)
						// Only cache when the Go value owns a CVM ref to cv;
						// otherwise a later address reuse would hit a stale entry.
						if v.goValHoldsCvRef(gv, cv) {
							return v.storeGoValCache(cv, gv)
						}
						return gv
					}
					// Subclasses of Go-backed classes (e.g. RawIOBase,
					// AbstractEventLoopPolicy, AbstractEventLoop) must cross
					// as mirrors so Go consumers dispatch their Python-level
					// methods rather than receiving the blank Go base.
					if mr, ok := v.mirroredInstanceForGo(cv, syncs); ok {
						return v.storeGoValCache(cv, mr)
					}
					return gv
				}
				if bk == 100 || bk == 101 || bk == int(C.CVM_OBJ_STRING) ||
					bk == int(C.CVM_OBJ_BIGINT) || bk == int(C.CVM_OBJ_FLOAT) ||
					bk == int(C.CVM_OBJ_BYTES) {
					return v.cvmValToGoVal(bv, syncs)
				}
			} else if v.extOwnedAny.Load() {
				if tp := C.cvm_instance_type_of(cv); tp != nil {
					if cBase := v.cExtBaseForCvmType(tp); cBase != nil {
						v.pendingMu.Lock()
						if existing, ok := v.cinstByCv[uintptr(cv)]; ok {
							v.pendingMu.Unlock()
							if v.goValHoldsCvRef(existing, cv) {
								return v.storeGoValCache(cv, existing)
							}
							return existing
						}
						v.pendingMu.Unlock()
						var gv val.Value
						newFn, _, ok := cBase.LookupMRO(val.DunderNew)
						if ok && newFn.HeaderPtr() != val.ObjectNewBuiltin.HeaderPtr() {
							_, goCtx := v.ensureGoHost()
							gv = goCtx.Call(newFn, []val.Value{val.TypeVal(cBase)}, nil)
							if goCtx.HasException() {
								goCtx.ClearException()
								gv = val.NewInstanceOfType(cBase)
							}
						} else {
							gv = val.NewInstanceOfType(cBase)
						}
						v.pendingMu.Lock()
						if v.cinstByCv == nil {
							v.cinstByCv = make(map[uintptr]val.Value)
						}
						v.cinstByCv[uintptr(cv)] = gv
						v.pendingMu.Unlock()
						v.linkCInstanceSubclass(gv, cv)
						if v.goValHoldsCvRef(gv, cv) {
							return v.storeGoValCache(cv, gv)
						}
						return gv
					}
				}
			}
		}
		if bool(C.cvm_instance_is_iobase(v.cvm, cv)) {
			if mr, ok := v.mirroredInstanceForGo(cv, syncs); ok {
				return v.storeGoValCache(cv, mr)
			}
		}
		if C.cvm_instance_mirror_needed(cv) != 0 {
			if mr, ok := v.mirroredInstanceForGo(cv, syncs); ok {
				return v.storeGoValCache(cv, mr)
			}
		}
		// Instances whose CVM class has a registered Go mirror type (created
		// when the class crossed to the Go host, e.g. for a native
		// extension's imports) cross as mirror instances so Go
		// isinstance/issubclass checks against the mirrored hierarchy answer
		// consistently.
		if tp := C.cvm_instance_type_of(cv); tp != nil {
			v.pendingMu.Lock()
			_, hasMirror := v.mirrorTypeCache[cvmPtrAddr(unsafe.Pointer(tp))]
			v.pendingMu.Unlock()
			if hasMirror {
				if mr, ok := v.mirroredInstanceForGo(cv, syncs); ok {
					return v.storeGoValCache(cv, mr)
				}
			}
			// Classes owned by a loaded native extension's package cross as
			// mirror instances even before the extension lazily imports the
			// defining module, so its isinstance/issubclass checks against
			// mirrored CVM classes (e.g. hashes.HashAlgorithm) succeed.
			if v.cvmTypeOwnedByExt(tp) {
				if mr, ok := v.mirroredInstanceForGo(cv, syncs); ok {
					return v.storeGoValCache(cv, mr)
				}
			}
		}
		if tp := C.cvm_instance_type_of(cv); tp != nil {
			for _, dn := range []string{"__trunc__", "__floor__", "__ceil__", "__complex__", "__float__", "__index__"} {
				kn := v.newCvmString(dn)
				found := C.cvm_type_lookup_mro(tp, kn) != C.cvm_val_unbound()
				C.cvm_decref(v.cvm, kn)
				if found {
					if mr, ok := v.mirroredInstanceForGo(cv, syncs); ok {
						return v.storeGoValCache(cv, mr)
					}
				}
			}
		}
		if lst, ok := v.tryDrainIterableInstance(cv, syncs); ok {
			return lst
		}
		// Python-iterable and subscriptable instances mirror so Go consumers
		// (itertools.zip_longest, PyObject_GetItem, and kin) can dispatch
		// __iter__ / __getitem__ back into CVM instead of receiving an opaque
		// callable wrapper.
		if tp := C.cvm_instance_type_of(cv); tp != nil {
			for _, dn := range []string{"__iter__", "__getitem__"} {
				kn := v.newCvmString(dn)
				found := C.cvm_type_lookup_mro(tp, kn) != C.cvm_val_unbound()
				C.cvm_decref(v.cvm, kn)
				if found {
					if mr, ok := v.mirroredInstanceForGo(cv, syncs); ok {
						return v.storeGoValCache(cv, mr)
					}
				}
			}
		}
		if v.extOwnedAny.Load() {
			if mr, ok := v.mirroredInstanceForGoOpt(cv, syncs, false); ok {
				return v.storeGoValCache(cv, mr)
			}
		}
		return v.wrapCvmCallableCached(cv)
	case C.CVM_OBJ_BOUND_METHOD:
		// Bound methods already carry their receiver; the C call path binds it.
		return v.wrapCvmCallableCached(cv)
	case C.CVM_OBJ_CODE:
		return v.cvmCodeObjectToGoVal(cv, syncs)
	case C.CVM_OBJ_COROUTINE:
		return v.wrapCvmCoroutine(cv)
	case C.CVM_OBJ_TYPE:
		if gv, ok := v.lookupGoValCache(cv); ok {
			return gv
		}
		if gt := goTypeForCvmType(v.cvm, cv); gt != nil {
			return v.storeGoValCache(cv, val.TypeVal(gt))
		}
		if v.extOwnedAny.Load() || v.cvmTypeHasGoProxyBase(unsafe.Pointer(uintptr(cv))) {
			if mt := v.mirroredGoTypeForCvm(unsafe.Pointer(uintptr(cv))); mt != nil {
				return v.storeGoValCache(cv, val.TypeVal(mt))
			}
		}
		return v.wrapCvmCallableCached(cv)
	case C.CVM_OBJ_FUNC, C.CVM_OBJ_BUILTIN_FN,
		C.CVM_OBJ_METHOD_DESCR,
		C.CVM_OBJ_PARTIAL, C.CVM_OBJ_LRU_CACHE:
		return v.wrapCvmCallableCached(cv)
	case C.CVM_OBJ_CLASSMETHOD:
		return val.NewClassMethodVal(v.cvmValToGoVal(C.cvm_classmethod_callable(cv), syncs))
	case C.CVM_OBJ_STATICMETHOD:
		return val.NewStaticMethodVal(v.cvmValToGoVal(C.cvm_staticmethod_callable(cv), syncs))
	default:
		return val.NoneVal()
	}
}

// tryDrainIterableInstance converts a plain CVM iterable instance (with
// __iter__ but no __next__, and no native base_val container) to a Go list
// by draining it with the CVM-native iterator protocol. Go-side iteration
// over callback-wrapped CVM instances loses generator state (e.g.
// itertools.chain over pathlib.Path.parents yields nothing), while the
// CVM-native drain is exact for finite iterables.
func (v *VM) tryDrainIterableInstance(cv C.CvmValue, syncs *[]mutContainerSync) (val.Value, bool) {
	tp := C.cvm_instance_type_of(cv)
	if tp == nil {
		return val.NoneVal(), false
	}
	{
		// Narrow to pathlib's _PathParents: draining arbitrary iterable
		// instances breaks identity-sensitive Go consumers (weakrefs).
		nameBuf := make([]byte, 64)
		n := C.cvm_type_name_copy(tp, (*C.char)(unsafe.Pointer(&nameBuf[0])), C.uint32_t(cap(nameBuf)))
		if string(nameBuf[:n]) != "_PathParents" {
			return val.NoneVal(), false
		}
	}
	if bv := C.cvm_instance_base_val(cv); bv != C.cvm_val_unbound() {
		return val.NoneVal(), false
	}
	hasNext := false
	{
		kn := v.newCvmString("__next__")
		if C.cvm_type_lookup_mro(tp, kn) != C.cvm_val_unbound() {
			hasNext = true
		}
		C.cvm_decref(v.cvm, kn)
	}
	if hasNext {
		return val.NoneVal(), false
	}
	{
		ki := v.newCvmString("__iter__")
		found := C.cvm_type_lookup_mro(tp, ki) != C.cvm_val_unbound()
		C.cvm_decref(v.cvm, ki)
		if !found {
			return val.NoneVal(), false
		}
	}
	drained := C.cvm_iter_drain_to_list(v.cvm, cv)
	if drained == C.cvm_val_unbound() {
		C.cvm_clear_exception(v.cvm)
		return val.NoneVal(), false
	}
	n := uint32(C.cvm_list_len(drained))
	items := make([]val.Value, n)
	for i := range n {
		items[i] = v.cvmValToGoVal(C.cvm_list_item(drained, C.uint32_t(i)), syncs)
	}
	C.cvm_decref(v.cvm, drained)
	return val.NewListVal(items...), true
}

// wrapCvmIterator takes ownership of a CVM iterator value and returns a Go
// iterator that advances it lazily in place.
func (v *VM) wrapCvmIterator(iterCv C.CvmValue) val.Value {
	h := v.wrapOwnedHandle(iterCv)
	return val.NewIterValWithNext(func() (val.Value, bool) {
		if h.released.Load() || v.closed || v.cvm == nil {
			return val.NoneVal(), false
		}
		var exhausted C.bool
		item := C.cvm_iter_next(v.cvm, h.val, &exhausted)
		if bool(exhausted) {
			if C.cvm_vm_has_exc(v.cvm) != 0 {
				if C.GoString(&v.cvm.exc_type[0]) == "StopIteration" {
					C.cvm_clear_exception(v.cvm)
				} else {
					_, goCtx := v.ensureGoHost()
					v.propagateCvmExcToGoCtx(goCtx)
				}
			}
			h.Release()
			return val.NoneVal(), false
		}
		if item == C.cvm_val_unbound() {
			if C.cvm_vm_has_exc(v.cvm) != 0 {
				if C.GoString(&v.cvm.exc_type[0]) == "StopIteration" {
					C.cvm_clear_exception(v.cvm)
				} else {
					_, goCtx := v.ensureGoHost()
					v.propagateCvmExcToGoCtx(goCtx)
				}
			}
			h.Release()
			return val.NoneVal(), false
		}
		gv := v.cvmValToGoVal(item, nil)
		C.cvm_decref(v.cvm, item)
		return gv, true
	})
}

func (v *VM) cExtBaseForCvmType(tp *C.CvmType) *val.PyType {
	if tp == nil {
		return nil
	}
	v.pendingMu.Lock()
	if base, ok := v.cinstBaseByType[unsafe.Pointer(tp)]; ok {
		v.pendingMu.Unlock()
		return base
	}
	v.pendingMu.Unlock()
	var found *val.PyType
	checkBaseVal := func(e C.CvmValue) *val.PyType {
		if int(C.cvm_val_kind_go(e)) == int(C.CVM_OBJ_GO_PROXY) &&
			(C.cvm_go_proxy_flags(e)&C.CVM_PROXY_FLAG_VAL) != 0 {
			hid := uint64(C.cvm_go_proxy_handle_id(e))
			if pv, _, _, ok := v.lookupGoValHandle(hid); ok && pv.Kind() == val.KindType {
				bt := pv.AsType()
				if (bt.Flags&val.FlagHasCExtBase) != 0 || (bt.Basicsize > 16 && bt.InstanceAlloc == nil) {
					return bt
				}
				if nf, _, ok := bt.LookupMRO(val.DunderNew); ok && nf.HeaderPtr() != val.ObjectNewBuiltin.HeaderPtr() {
					return bt
				}
			}
		}
		return nil
	}
	if tp.mro != nil {
		mroV := C.cvm_from_obj(unsafe.Pointer(tp.mro))
		n := uint32(C.cvm_tuple_len(mroV))
		for i := uint32(1); i < n && found == nil; i++ {
			e := C.cvm_tuple_item(mroV, C.uint32_t(i))
			if bt := checkBaseVal(e); bt != nil {
				found = bt
				break
			}
			if int(C.cvm_val_kind_go(e)) == int(C.CVM_OBJ_TYPE) {
				mt := (*C.CvmType)(unsafe.Pointer(uintptr(e)))
				if mt != nil && mt.bases != nil {
					basesV := C.cvm_from_obj(unsafe.Pointer(mt.bases))
					nb := uint32(C.cvm_tuple_len(basesV))
					for j := range nb {
						if bt := checkBaseVal(C.cvm_tuple_item(basesV, C.uint32_t(j))); bt != nil {
							found = bt
							break
						}
					}
				}
			}
		}
	}
	v.pendingMu.Lock()
	if v.cinstBaseByType == nil {
		v.cinstBaseByType = make(map[unsafe.Pointer]*val.PyType)
	}
	v.retainTypeLocked(unsafe.Pointer(tp))
	v.cinstBaseByType[unsafe.Pointer(tp)] = found
	v.pendingMu.Unlock()
	return found
}

// retainTypeLocked keeps a CVM type alive for a Go-side cache that maps back
// to its raw CvmType pointer. Caller must hold pendingMu.
func (v *VM) retainTypeLocked(ct unsafe.Pointer) {
	tv := C.cvm_from_obj(ct)
	C.cvm_incref(tv)
	v.typeRefs = append(v.typeRefs, tv)
}

func (v *VM) linkCInstanceSubclass(gv val.Value, cv C.CvmValue) {
	ip := instPtrOf(gv)
	tp := gv.Type()
	if ip == nil || tp == nil {
		return
	}
	v.pendingMu.Lock()
	if v.mirrorBackrefs == nil {
		v.mirrorBackrefs = make(map[unsafe.Pointer]C.CvmValue)
	}
	if _, exists := v.mirrorBackrefs[ip]; !exists {
		C.cvm_incref(cv)
		v.mirrorBackrefs[ip] = cv
		v.mirrorActive.Store(true)
	}
	if v.cinstOrigGetAttr == nil {
		v.cinstOrigGetAttr = make(map[*val.PyType]func(*val.ExecContext, val.Value, val.Value) val.Value)
	}
	if _, wrapped := v.cinstOrigGetAttr[tp]; !wrapped {
		orig := tp.Slots.TpGetAttr
		v.cinstOrigGetAttr[tp] = orig
		vmSelf := v
		var inGetAttr map[unsafe.Pointer]bool
		tp.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, nameVal val.Value) val.Value {
			ip := instPtrOf(obj)
			vmSelf.pendingMu.Lock()
			src, hasSrc := vmSelf.mirrorBackrefs[ip]
			closed := vmSelf.closed || vmSelf.cvm == nil
			busy := inGetAttr != nil && inGetAttr[ip]
			if hasSrc && !closed && !busy {
				if inGetAttr == nil {
					inGetAttr = make(map[unsafe.Pointer]bool)
				}
				inGetAttr[ip] = true
			}
			vmSelf.pendingMu.Unlock()
			if hasSrc && !closed && !busy {
				cn := vmSelf.newCvmString(nameVal.AsString())
				cres := C.cvm_getattr(vmSelf.cvm, src, cn)
				C.cvm_decref(vmSelf.cvm, cn)
				vmSelf.pendingMu.Lock()
				delete(inGetAttr, ip)
				vmSelf.pendingMu.Unlock()
				if cres != C.cvm_val_unbound() {
					out := vmSelf.cvmValToGoVal(cres, nil)
					C.cvm_decref(vmSelf.cvm, cres)
					return out
				}
				if C.cvm_vm_has_exc(vmSelf.cvm) != 0 {
					C.cvm_clear_exception(vmSelf.cvm)
				}
			}
			if orig != nil {
				return orig(ctx, obj, nameVal)
			}
			return val.ObjectType.Slots.TpGetAttr(ctx, obj, nameVal)
		}
	}
	v.pendingMu.Unlock()
}

func instPtrOf(v val.Value) unsafe.Pointer {
	if v.HeaderPtr() == nil {
		return nil
	}
	return unsafe.Pointer(v.HeaderPtr())
}

// goTypeForCvmShadow returns the canonical Go type whose CVM Go-proxy base was
// materialized as the shadow CvmType ct, or nil when ct is not such a shadow.
// CVM creates a distinct CvmType for a Go-proxy base when a CVM class
// subclasses a host type (cvm_go_base_shadow); that shadow carries no
// tp_basicsize, so mapping it back to the owning Go type preserves the C
// payload size for extension subclasses.
func (v *VM) cvmTypeHasGoProxyBase(ct unsafe.Pointer) bool {
	if ct == nil {
		return false
	}
	tp := (*C.CvmType)(ct)
	if tp.mro == nil {
		return false
	}
	v.handleMu.Lock()
	hasTypeHandles := len(v.typeHandleCache) > 0
	if !hasTypeHandles {
		v.handleMu.Unlock()
		return false
	}
	mroV := C.cvm_from_obj(unsafe.Pointer(tp.mro))
	n := uint32(C.cvm_tuple_len(mroV))
	for i := uint32(0); i < n; i++ {
		e := C.cvm_tuple_item(mroV, C.uint32_t(i))
		kind := int(C.cvm_val_kind_go(e))
		if kind == int(C.CVM_OBJ_GO_PROXY) {
			v.handleMu.Unlock()
			return true
		}
		if kind == int(C.CVM_OBJ_TYPE) {
			for _, ent := range v.typeHandleCache {
				sh := C.cvm_go_proxy_cached_shadow(ent.cv)
				if sh != C.cvm_val_unbound() && unsafe.Pointer(uintptr(sh)) == unsafe.Pointer(uintptr(e)) {
					v.handleMu.Unlock()
					return true
				}
			}
		}
	}
	v.handleMu.Unlock()
	return false
}

func (v *VM) goTypeForCvmShadow(ct unsafe.Pointer) *val.PyType {
	if ct == nil {
		return nil
	}
	v.pendingMu.Lock()
	if v.shadowGoType != nil {
		if gt, ok := v.shadowGoType[cvmPtrAddr(ct)]; ok {
			v.pendingMu.Unlock()
			return gt
		}
	}
	v.pendingMu.Unlock()
	var found *val.PyType
	v.handleMu.Lock()
	for _, ent := range v.typeHandleCache {
		idx := uint32(ent.hid)
		gen := uint32(ent.hid >> 32)
		if int(idx) >= len(v.handles) {
			continue
		}
		slot := &v.handles[idx]
		if !slot.live || slot.gen != gen || !slot.isVal || !slot.pyVal.IsType() {
			continue
		}
		sh := C.cvm_go_proxy_cached_shadow(ent.cv)
		if sh != C.cvm_val_unbound() && unsafe.Pointer(uintptr(sh)) == ct {
			found = slot.pyVal.AsType()
			break
		}
	}
	v.handleMu.Unlock()
	v.pendingMu.Lock()
	if v.shadowGoType == nil {
		v.shadowGoType = make(map[uintptr]*val.PyType)
	}
	v.retainTypeLocked(ct)
	v.shadowGoType[cvmPtrAddr(ct)] = found
	v.pendingMu.Unlock()
	return found
}

func (v *VM) mirroredGoTypeForCvm(ct unsafe.Pointer) *val.PyType {
	v.pendingMu.Lock()
	pt := v.mirrorTypeCache[cvmPtrAddr(ct)]
	v.pendingMu.Unlock()
	if pt != nil {
		return pt
	}
	// A shadow CVM type materialized for a Go-proxy base (e.g. a Python
	// subclass of a native extension type) has a canonical Go type whose
	// tp_basicsize/tp_itemsize describe the C payload layout. The mirror keeps
	// its own dict/method table (so CVM-side attribute dispatch is intact) but
	// must inherit that size, otherwise allocating a mirror instance
	// under-allocates and the extension's tp_new writes past the object.
	shadowGoType := v.goTypeForCvmShadow(ct)
	nameBuf := make([]byte, 128)
	n := C.cvm_type_name_copy((*C.CvmType)(ct), (*C.char)(unsafe.Pointer(&nameBuf[0])), C.uint32_t(cap(nameBuf)))
	name := string(nameBuf[:n])
	if n > 127 {
		full := make([]byte, int(n))
		n2 := C.cvm_type_name_copy((*C.CvmType)(ct), (*C.char)(unsafe.Pointer(&full[0])), C.uint32_t(len(full)))
		name = string(full[:n2])
	}
	pt = val.MustNewType(name, v.mirrorBasesForCvmType(ct), val.NewDictVal(4).AsDict())
	pt.RefreshInstanceFlags()
	// Record the owning Go type's C payload size as a *payload hint* only:
	// effectiveBasicsize uses it to size the C stub (tp_alloc /
	// AllocCInstanceStub), while leaving Basicsize at 0 keeps the mirror a
	// shape-backed Go instance whose attribute dispatch forwards to the CVM
	// source. Writing Basicsize here would flip FlagHasCExtBase (directly and
	// through the MRO) and turn every subclass mirror into an opaque
	// PyCInstance with no shape.
	if shadowGoType != nil {
		if shadowGoType.Basicsize > pt.CExtBasicsize {
			pt.CExtBasicsize = shadowGoType.Basicsize
		}
		if shadowGoType.Itemsize > pt.CExtItemsize {
			pt.CExtItemsize = shadowGoType.Itemsize
		}
	}
	if mod := v.cvmTypeModuleName((*C.CvmType)(ct)); mod != "" {
		pt.Dict.Set(val.InternString("__module__"), val.NewStringVal(mod))
	}
	if qn := v.cvmTypeStrAttr((*C.CvmType)(ct), "__qualname__"); qn != "" {
		pt.Dict.Set(val.InternString("__qualname__"), val.NewStringVal(qn))
	}
	if tc := v.cvmTypeStrAttr((*C.CvmType)(ct), "_type_"); tc != "" {
		pt.Dict.Set(val.InternString("_type_"), val.NewStringVal(tc))
	}
	selfType := pt
	vmSelf := v
	pt.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, nameVal val.Value) val.Value {
		attr := nameVal.AsString()
		if attr == "__class__" {
			return val.TypeVal(obj.Type())
		}
		if attr == "__context__" || attr == "__cause__" || attr == "__traceback__" {
			return val.NoneVal()
		}
		if attr == "__suppress_context__" {
			return val.BoolVal(false)
		}
		if attr == "args" {
			return val.NewTupleVal()
		}
		if attr == "__dict__" {
			vmSelf.pendingMu.Lock()
			src, hasSrc := vmSelf.mirrorBackrefs[instPtrOf(obj)]
			vmSelf.pendingMu.Unlock()
			if hasSrc {
				// The CVM instance owns the authoritative dictionary; the
				// mirrored shape is only the snapshot taken when the
				// instance crossed over, so it goes stale as soon as the
				// instance is populated.
				if dv := C.cvm_instance_dict_val(vmSelf.cvm, src); dv != C.cvm_val_unbound() {
					var dictSyncs []mutContainerSync
					gd := vmSelf.cvmValToGoVal(dv, &dictSyncs)
					for _, s := range dictSyncs {
						C.cvm_incref(s.cvmVal)
						vmSelf.pendingGoToCvmSyncs = append(vmSelf.pendingGoToCvmSyncs, s)
					}
					return gd
				}
			}
			if inst := obj.AsInstanceChecked(); inst != nil {
				d := val.NewDictVal(4)
				for _, a := range inst.Shape.Attrs {
					if a.Index < len(inst.Slots) {
						d.AsDict().Set(a.Name, inst.Slots[a.Index])
					}
				}
				return d
			}
			if ci := obj.AsCInstance(); ci != nil {
				if ci.Dict == nil {
					ci.Dict = val.NewDictVal(4).AsDict()
				}
				return val.DictVal(ci.Dict)
			}
			if val.ObjectType != nil && val.ObjectType.Slots.TpGetAttr != nil {
				return val.ObjectType.Slots.TpGetAttr(ctx, obj, nameVal)
			}
			return val.NewDictVal(4)
		}
		vmSelf.pendingMu.Lock()
		src, hasSrc := vmSelf.mirrorBackrefs[instPtrOf(obj)]
		vmSelf.pendingMu.Unlock()
		if !hasSrc {
			if inst := obj.AsInstanceChecked(); inst != nil {
				if idx, ok := inst.Shape.Lookup(nameVal); ok && idx < len(inst.Slots) {
					return inst.Slots[idx]
				}
			}
		}
		if hasSrc {
			cn := vmSelf.newCvmString(attr)
			res := C.cvm_getattr(vmSelf.cvm, src, cn)
			C.cvm_decref(vmSelf.cvm, cn)
			if res != C.cvm_val_unbound() {
				rk := C.cvm_val_kind_go(res)
				var gv val.Value
				if rk == C.CVM_OBJ_DICT || rk == C.CVM_OBJ_LIST || rk == C.CVM_OBJ_SET || rk == C.CVM_OBJ_BYTEARRAY {
					var attrSyncs []mutContainerSync
					gv = vmSelf.cvmValToGoVal(res, &attrSyncs)
					for _, s := range attrSyncs {
						C.cvm_incref(s.cvmVal)
						vmSelf.pendingGoToCvmSyncs = append(vmSelf.pendingGoToCvmSyncs, s)
					}
				} else {
					gv = vmSelf.cvmValToGoVal(res, nil)
				}
				C.cvm_decref(vmSelf.cvm, res)
				return gv
			}
			C.cvm_clear_exception(vmSelf.cvm)
		} else if !vmSelf.closed && vmSelf.cvm != nil && ct != nil {
			cn := vmSelf.newCvmString(attr)
			res := C.cvm_type_lookup_mro((*C.CvmType)(ct), cn)
			C.cvm_decref(vmSelf.cvm, cn)
			if res != C.cvm_val_unbound() {
				rk := int(C.cvm_val_kind_go(res))
				if rk == int(C.CVM_OBJ_PROPERTY) {
					if ctx == nil {
						return val.NoneVal()
					}
					kfget := vmSelf.newCvmString("fget")
					fget := C.cvm_getattr(vmSelf.cvm, res, kfget)
					C.cvm_decref(vmSelf.cvm, kfget)
					if fget == C.cvm_val_unbound() {
						C.cvm_clear_exception(vmSelf.cvm)
						val.RaiseAttributeError(ctx, selfType, nameVal)
						return val.NoneVal()
					}
					if fget == C.cvm_val_none() {
						C.cvm_decref(vmSelf.cvm, fget)
						val.RaiseAttributeError(ctx, selfType, nameVal)
						return val.NoneVal()
					}
					goFget := vmSelf.cvmValToGoVal(fget, nil)
					C.cvm_decref(vmSelf.cvm, fget)
					return ctx.Call(goFget, []val.Value{obj}, nil)
				}
				gv := vmSelf.cvmValToGoVal(res, nil)
				if gv.IsFunction() || (gv.IsBuiltinFunc() && !gv.AsBuiltinFunc().NoBind) {
					return val.NewBoundMethodVal(obj, gv)
				}
				if dt := gv.Type(); dt != nil {
					if dt.Slots.TpDescrGet != nil {
						return dt.Slots.TpDescrGet(ctx, gv, obj, selfType)
					}
					if dt.Dict != nil && ctx != nil {
						if getFn, hasGet := dt.Dict.Get(val.InternString("__get__")); hasGet {
							return ctx.Call(getFn, []val.Value{gv, obj, val.TypeVal(selfType)}, nil)
						}
					}
				}
				return gv
			}
		}
		// Fall back to inherited attributes on Go-side base types in the mirror's
		// MRO (e.g. a Python subclass of a C-extension type whose C methods and
		// getset descriptors live on the Go base type's Dict rather than on the
		// CVM source instance).
		for _, base := range selfType.MRO[1:] {
			if base == nil || base == val.ObjectType || base.Dict == nil {
				continue
			}
			dv, ok := base.Dict.Get(nameVal)
			if !ok {
				continue
			}
			if dv.IsBuiltinFunc() && !dv.AsBuiltinFunc().NoBind {
				return val.NewBoundMethodVal(obj, dv)
			}
			if dv.IsFunction() {
				return val.NewBoundMethodVal(obj, dv)
			}
			if dt := dv.Type(); dt != nil {
				if dt.Slots.TpDescrGet != nil {
					return dt.Slots.TpDescrGet(ctx, dv, obj, selfType)
				}
				if dt.Dict != nil && ctx != nil {
					if getFn, hasGet := dt.Dict.Get(val.InternString("__get__")); hasGet {
						return ctx.Call(getFn, []val.Value{dv, obj, val.TypeVal(selfType)}, nil)
					}
				}
			}
			return dv
		}
		if obj.AsInstanceChecked() == nil && val.ObjectType != nil && val.ObjectType.Slots.TpGetAttr != nil {
			res := val.ObjectType.Slots.TpGetAttr(ctx, obj, nameVal)
			if ctx == nil || !ctx.HasException() {
				return res
			}
			if val.IsInstance(ctx.ActiveException, val.AttributeErrorType) {
				ctx.ClearException()
			} else {
				return res
			}
		}
		val.RaiseAttributeError(ctx, selfType, nameVal)
		return val.NoneVal()
	}
	// TpIter delegates iteration to the CVM source object so Go iteration
	// consumers (csv.reader, itertools.zip_longest and kin) work on mirrored
	// instances. The CVM iterator is wrapped lazily so Go Next() calls advance
	// the original CVM iterator instead of snapshotting/draining it.
	pt.Slots.TpIter = func(ctx *val.ExecContext, obj val.Value) val.Value {
		vmSelf.pendingMu.Lock()
		src, hasSrc := vmSelf.mirrorBackrefs[instPtrOf(obj)]
		closed := vmSelf.closed || vmSelf.cvm == nil
		vmSelf.pendingMu.Unlock()
		if !hasSrc || closed {
			if fn, _, ok := pt.LookupMRO(val.InternString("__iter__")); ok {
				return ctx.Invoke1(fn, obj)
			}
			for _, base := range pt.MRO[1:] {
				vmSelf.pendingMu.Lock()
				_, isMirror := vmSelf.mirrorTypeByGo[base]
				vmSelf.pendingMu.Unlock()
				if isMirror {
					continue
				}
				if base.Slots.TpIter != nil {
					return base.Slots.TpIter(ctx, obj)
				}
			}
			val.RaiseTypeError(ctx, "'"+pt.Name+"' object is not iterable")
			return val.NoneVal()
		}
		itCv := C.cvm_get_iter(vmSelf.cvm, src)
		if itCv == C.cvm_val_unbound() {
			if C.cvm_vm_has_exc(vmSelf.cvm) != 0 {
				C.cvm_clear_exception(vmSelf.cvm)
			}
			return val.NoneVal()
		}
		return vmSelf.wrapCvmIterator(itCv)
	}
	pt.Slots.MpSubscript = func(ctx *val.ExecContext, obj, key val.Value) val.Value {
		vmSelf.pendingMu.Lock()
		src, hasSrc := vmSelf.mirrorBackrefs[instPtrOf(obj)]
		closed := vmSelf.closed || vmSelf.cvm == nil
		vmSelf.pendingMu.Unlock()
		if !hasSrc || closed {
			for _, base := range pt.MRO[1:] {
				vmSelf.pendingMu.Lock()
				_, isMirror := vmSelf.mirrorTypeByGo[base]
				vmSelf.pendingMu.Unlock()
				if isMirror {
					continue
				}
				if base.Slots.MpSubscript != nil {
					return base.Slots.MpSubscript(ctx, obj, key)
				}
				if base.Slots.SqItem != nil {
					return base.Slots.SqItem(ctx, obj, key)
				}
				if fn, _, ok := base.LookupMRO(val.DunderGetItem); ok {
					return ctx.Invoke2(fn, obj, key)
				}
			}
			val.RaiseTypeError(ctx, "'"+pt.Name+"' object is not subscriptable")
			return val.NoneVal()
		}
		kn := vmSelf.newCvmString("__getitem__")
		fn := C.cvm_getattr(vmSelf.cvm, src, kn)
		C.cvm_decref(vmSelf.cvm, kn)
		if fn == C.cvm_val_unbound() {
			if C.cvm_vm_has_exc(vmSelf.cvm) != 0 {
				C.cvm_clear_exception(vmSelf.cvm)
			}
			val.RaiseTypeError(ctx, "'"+pt.Name+"' object is not subscriptable")
			return val.NoneVal()
		}
		res := vmSelf.invokeCvmValueForGo(ctx, fn, []val.Value{key}, nil)
		C.cvm_decref(vmSelf.cvm, fn)
		return res
	}
	pt.Slots.TpSetAttr = func(ctx *val.ExecContext, obj, nameVal, value val.Value) val.Value {
		inst := obj.AsInstanceChecked()
		vmSelf.pendingMu.Lock()
		src, hasSrc := vmSelf.mirrorBackrefs[instPtrOf(obj)]
		closed := vmSelf.closed || vmSelf.cvm == nil
		vmSelf.pendingMu.Unlock()

		if !hasSrc {
			if !closed && ct != nil {
				attr := nameVal.AsString()
				isDelete := value.IsUnbound()
				cn := vmSelf.newCvmString(attr)
				res := C.cvm_type_lookup_mro((*C.CvmType)(ct), cn)
				C.cvm_decref(vmSelf.cvm, cn)
				if res != C.cvm_val_unbound() {
					rk := int(C.cvm_val_kind_go(res))
					if rk == int(C.CVM_OBJ_PROPERTY) {
						if !isDelete {
							kfset := vmSelf.newCvmString("fset")
							fset := C.cvm_getattr(vmSelf.cvm, res, kfset)
							C.cvm_decref(vmSelf.cvm, kfset)
							if fset == C.cvm_val_unbound() {
								C.cvm_clear_exception(vmSelf.cvm)
								val.RaiseAttributeErrorMsg(ctx, "property '"+attr+"' of '"+selfType.Name+"' object has no setter")
								return val.NoneVal()
							}
							if fset == C.cvm_val_none() {
								C.cvm_decref(vmSelf.cvm, fset)
								val.RaiseAttributeErrorMsg(ctx, "property '"+attr+"' of '"+selfType.Name+"' object has no setter")
								return val.NoneVal()
							}
							goFset := vmSelf.cvmValToGoVal(fset, nil)
							C.cvm_decref(vmSelf.cvm, fset)
							if ctx != nil {
								ctx.Call(goFset, []val.Value{obj, value}, nil)
							}
							return val.NoneVal()
						}
						kfdel := vmSelf.newCvmString("fdel")
						fdel := C.cvm_getattr(vmSelf.cvm, res, kfdel)
						C.cvm_decref(vmSelf.cvm, kfdel)
						if fdel == C.cvm_val_unbound() {
							C.cvm_clear_exception(vmSelf.cvm)
							val.RaiseAttributeErrorMsg(ctx, "property '"+attr+"' of '"+selfType.Name+"' object has no deleter")
							return val.NoneVal()
						}
						if fdel == C.cvm_val_none() {
							C.cvm_decref(vmSelf.cvm, fdel)
							val.RaiseAttributeErrorMsg(ctx, "property '"+attr+"' of '"+selfType.Name+"' object has no deleter")
							return val.NoneVal()
						}
						goFdel := vmSelf.cvmValToGoVal(fdel, nil)
						C.cvm_decref(vmSelf.cvm, fdel)
						if ctx != nil {
							ctx.Call(goFdel, []val.Value{obj}, nil)
						}
						return val.NoneVal()
					}
					if rk != int(C.CVM_OBJ_GO_PROXY) {
						gv := vmSelf.cvmValToGoVal(res, nil)
						if dt := gv.Type(); dt != nil {
							if dt.Slots.TpDescrSet != nil {
								dt.Slots.TpDescrSet(ctx, gv, obj, value)
								return val.NoneVal()
							}
							if ctx != nil {
								if !isDelete {
									if setFn, _, hasSet := dt.LookupMRO(val.InternString("__set__")); hasSet {
										ctx.Call(setFn, []val.Value{gv, obj, value}, nil)
										return val.NoneVal()
									}
								} else {
									if delFn, _, hasDel := dt.LookupMRO(val.InternString("__delete__")); hasDel {
										ctx.Call(delFn, []val.Value{gv, obj}, nil)
										return val.NoneVal()
									}
								}
							}
						}
					}
				}
			}
			if inst != nil {
				if val.ObjectType != nil && val.ObjectType.Slots.TpSetAttr != nil {
					return val.ObjectType.Slots.TpSetAttr(ctx, obj, nameVal, value)
				}
				return val.NoneVal()
			}
			for _, base := range selfType.MRO[1:] {
				if base != nil && base != val.ObjectType && base.Slots.TpSetAttr != nil {
					return base.Slots.TpSetAttr(ctx, obj, nameVal, value)
				}
			}
			if val.ObjectType != nil && val.ObjectType.Slots.TpSetAttr != nil {
				return val.ObjectType.Slots.TpSetAttr(ctx, obj, nameVal, value)
			}
			return val.NoneVal()
		}

		if inst == nil {
			if !closed {
				attr := nameVal.AsString()
				cn := vmSelf.newCvmString(attr)
				cv := vmSelf.goValToCvm(value, "", "")
				C.cvm_setattr(vmSelf.cvm, src, cn, cv)
				C.cvm_decref(vmSelf.cvm, cn)
				C.cvm_decref(vmSelf.cvm, cv)
				if C.cvm_vm_has_exc(vmSelf.cvm) != 0 {
					excType := C.GoString(&vmSelf.cvm.exc_type[0])
					excMsg := C.GoString(&vmSelf.cvm.exc_msg[0])
					cvmExc := C.cvm_take_exc_val(vmSelf.cvm)
					if cvmExc != C.cvm_val_unbound() {
						var goExc val.Value
						if int(C.cvm_val_kind_go(cvmExc)) == int(C.CVM_OBJ_GO_PROXY) {
							goExc = vmSelf.cvmValToGoVal(cvmExc, nil)
						}
						if goExc.HeaderPtr() == nil || goExc.Type() == nil || !val.IsSubclass(goExc.Type(), val.BaseExceptionType) {
							goExc = vmSelf.cvmExcToGoExc(cvmExc, excType, excMsg)
						}
						C.cvm_decref(vmSelf.cvm, cvmExc)
						ctx.Raise(goExc)
						return val.NoneVal()
					}
					C.cvm_clear_exception(vmSelf.cvm)
				}
				return val.NoneVal()
			}
			for _, base := range selfType.MRO[1:] {
				if base != nil && base != val.ObjectType && base.Slots.TpSetAttr != nil {
					return base.Slots.TpSetAttr(ctx, obj, nameVal, value)
				}
			}
			if val.ObjectType != nil && val.ObjectType.Slots.TpSetAttr != nil {
				return val.ObjectType.Slots.TpSetAttr(ctx, obj, nameVal, value)
			}
			return val.NoneVal()
		}
		// A mirrored instance is a Go-side view of a CVM object, so an
		// attribute write has to reach the CVM source: the CVM keeps the
		// authoritative state. A native extension that populates a model in
		// place (pydantic-core assigning __dict__ plus the model's slot
		// attributes) would otherwise lose every field it assigns.
		attr := nameVal.AsString()
		if attr == "__dict__" && !value.IsDict() {
			return val.RaiseTypeError(ctx, "__dict__ must be set to a dictionary")
		}
		cn := vmSelf.newCvmString(attr)
		cv := vmSelf.goValToCvm(value, "", "")
		C.cvm_setattr(vmSelf.cvm, src, cn, cv)
		C.cvm_decref(vmSelf.cvm, cn)
		C.cvm_decref(vmSelf.cvm, cv)
		if C.cvm_vm_has_exc(vmSelf.cvm) != 0 {
			excType := C.GoString(&vmSelf.cvm.exc_type[0])
			excMsg := C.GoString(&vmSelf.cvm.exc_msg[0])
			cvmExc := C.cvm_take_exc_val(vmSelf.cvm)
			if cvmExc != C.cvm_val_unbound() {
				var goExc val.Value
				if int(C.cvm_val_kind_go(cvmExc)) == int(C.CVM_OBJ_GO_PROXY) {
					goExc = vmSelf.cvmValToGoVal(cvmExc, nil)
				}
				if goExc.HeaderPtr() == nil || goExc.Type() == nil || !val.IsSubclass(goExc.Type(), val.BaseExceptionType) {
					goExc = vmSelf.cvmExcToGoExc(cvmExc, excType, excMsg)
				}
				C.cvm_decref(vmSelf.cvm, cvmExc)
				ctx.Raise(goExc)
				return val.NoneVal()
			}
			C.cvm_clear_exception(vmSelf.cvm)
		}
		if attr == "__dict__" {
			return val.NoneVal()
		}
		if idx, ok := inst.Shape.Lookup(nameVal); ok && idx < len(inst.Slots) {
			inst.Slots[idx] = value
			return val.NoneVal()
		}
		child := inst.Shape.Transition(nameVal)
		inst.Shape = child
		idx := child.SlotIndex
		for len(inst.Slots) <= idx {
			inst.Slots = append(inst.Slots, val.NoneVal())
		}
		inst.Slots[idx] = value
		return val.NoneVal()
	}
	pt.Slots.TpRepr = func(ctx *val.ExecContext, obj val.Value) val.Value {
		return val.NewStringVal("<" + pt.Name + " object>")
	}
	ctVal := C.CvmValue(uintptr(ct))
	if !val.IsSubclass(pt, val.BaseExceptionType) {
		pt.Dict.Set(val.DunderNew, val.NewBuiltinFuncVal("__new__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if vmSelf.closed || vmSelf.cvm == nil {
				return val.NoneVal()
			}
			// args[0] is cls; forward remaining args to the CVM class constructor.
			callArgs := args
			if len(callArgs) > 0 {
				callArgs = callArgs[1:]
			}
			return vmSelf.invokeCvmValueForGo(ctx, ctVal, callArgs, kwnames)
		}))
		pt.Dict.Set(val.DunderInit, val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
			return val.NoneVal()
		}))
	}
	// Expose numeric-protocol dunders on the mirror type's method table so
	// Go stdlib helpers that look them up via LookupMRO (e.g. math.floor/
	// ceil/trunc) dispatch back into the CVM source object.
	for _, dunderName := range []string{"__trunc__", "__floor__", "__ceil__"} {
		name := dunderName
		pt.Dict.Set(val.InternString(name), val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
			if len(args) < 1 {
				return val.NotImplementedVal()
			}
			vmSelf.pendingMu.Lock()
			src, hasSrc := vmSelf.mirrorBackrefs[instPtrOf(args[0])]
			vmSelf.pendingMu.Unlock()
			if !hasSrc {
				return val.NotImplementedVal()
			}
			kn := vmSelf.newCvmString(name)
			fn := C.cvm_getattr(vmSelf.cvm, src, kn)
			C.cvm_decref(vmSelf.cvm, kn)
			if fn == C.cvm_val_unbound() {
				if C.cvm_vm_has_exc(vmSelf.cvm) != 0 {
					C.cvm_clear_exception(vmSelf.cvm)
				}
				return val.NotImplementedVal()
			}
			res := vmSelf.invokeCvmValueForGo(ctx, fn, nil, nil)
			C.cvm_decref(vmSelf.cvm, fn)
			return res
		}))
	}
	ck := v.newCvmString("__call__")
	hasCall := C.cvm_type_lookup_mro((*C.CvmType)(ct), ck) != C.cvm_val_unbound()
	C.cvm_decref(v.cvm, ck)
	if hasCall {
		callKey := val.InternString("__call__")
		pt.Dict.Set(callKey, val.NewBuiltinFuncVal("__call__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				val.RaiseTypeError(ctx, "unbound method __call__() needs an argument")
				return val.NoneVal()
			}
			vmSelf.pendingMu.Lock()
			src, hasSrc := vmSelf.mirrorBackrefs[instPtrOf(args[0])]
			vmSelf.pendingMu.Unlock()
			if !hasSrc {
				for _, base := range pt.MRO[1:] {
					vmSelf.pendingMu.Lock()
					_, isMirror := vmSelf.mirrorTypeByGo[base]
					vmSelf.pendingMu.Unlock()
					if isMirror || base.Dict == nil {
						continue
					}
					if baseCall, ok := base.Dict.Get(callKey); ok {
						return ctx.Call(baseCall, args, kwnames)
					}
				}
				val.RaiseTypeError(ctx, "'"+pt.Name+"' object is not callable")
				return val.NoneVal()
			}
			C.cvm_incref(src)
			res := vmSelf.invokeCvmValueForGo(ctx, src, args[1:], kwnames)
			C.cvm_decref(vmSelf.cvm, src)
			return res
		}))
	}
	pt.Slots.TpRichCompare = func(ctx *val.ExecContext, a, b val.Value, op int) val.Value {
		if op == 2 {
			return val.BoolVal(a.HeaderPtr() == b.HeaderPtr())
		}
		if op == 3 {
			return val.BoolVal(a.HeaderPtr() != b.HeaderPtr())
		}
		return val.NotImplementedVal()
	}
	v.pendingMu.Lock()
	if v.mirrorTypeCache == nil {
		v.mirrorTypeCache = make(map[uintptr]*val.PyType)
	}
	if v.mirrorTypeByGo == nil {
		v.mirrorTypeByGo = make(map[*val.PyType]uintptr)
	}
	v.mirrorTypeCache[cvmPtrAddr(ct)] = pt
	v.mirrorTypeByGo[pt] = cvmPtrAddr(ct)
	// The Go mirror type outlives the CVM type unless we hold a reference:
	// mirrorTypeByGo maps back to the raw CvmType pointer, so a freed type
	// would leave a dangling entry and allow address-reuse type confusion.
	v.retainTypeLocked(ct)
	// A newly registered mirror type can change how instances and types of
	// this class cross to Go; drop cached conversions so they re-evaluate.
	v.goValByCv = nil
	v.pendingMu.Unlock()
	registerMirrorTypeOwner(pt, v)
	if tp := (*C.CvmType)(ct); tp != nil && tp.dict != nil {
		dv := C.cvm_dict_as_val(tp.dict)
		capN := uint32(C.cvm_dict_cap(dv))
		for i := range capN {
			var ck, cv C.CvmValue
			if C.cvm_dict_entry_at(dv, C.uint32_t(i), &ck, &cv) != 0 {
				ks, ok := v.cvmValToGo(ck).(string)
				if !ok || skipMirrorTypeDunder(ks) {
					continue
				}
				kVal := val.InternString(ks)
				if _, exists := pt.Dict.Get(kVal); exists {
					continue
				}
				var gv val.Value
				if C.cvm_val_kind_go(cv) == C.CVM_OBJ_INSTANCE {
					if mr, ok := v.mirroredInstanceForGo(cv, nil); ok {
						gv = mr
					} else {
						gv = v.cvmValToGoVal(cv, nil)
					}
				} else {
					gv = v.cvmValToGoVal(cv, nil)
				}
				pt.Dict.Set(kVal, gv)
			}
		}
	}
	pt.InvalidateVersion()
	return pt
}

// mirrorBasesForCvmType builds the Go base tuple for a CVM class's mirror
// type from the class's own MRO, so Go isinstance/issubclass checks against
// a mirrored CVM class (or its bases) answer consistently. Native CVM types
// map to their Go counterparts; Go-proxy bases map to their Go types;
// everything else recurses into another mirror type.
func (v *VM) mirrorBasesForCvmType(ct unsafe.Pointer) []*val.PyType {
	tp := (*C.CvmType)(ct)
	if tp == nil || tp.mro == nil {
		return []*val.PyType{val.ObjectType}
	}
	mroV := C.cvm_from_obj(unsafe.Pointer(tp.mro))
	n := uint32(C.cvm_tuple_len(mroV))
	var bases []*val.PyType
	for i := uint32(1); i < n; i++ {
		e := C.cvm_tuple_item(mroV, C.uint32_t(i))
		switch int(C.cvm_val_kind_go(e)) {
		case int(C.CVM_OBJ_TYPE):
			if gt := goTypeForCvmType(v.cvm, e); gt != nil {
				if gt == val.ObjectType {
					continue
				}
				bases = append(bases, gt)
				continue
			}
			if sgt := v.goTypeForCvmShadow(unsafe.Pointer(uintptr(e))); sgt != nil {
				if sgt == val.ObjectType {
					continue
				}
				bases = append(bases, sgt)
				continue
			}
			bases = append(bases, v.mirroredGoTypeForCvm(unsafe.Pointer(uintptr(e))))
		case int(C.CVM_OBJ_GO_PROXY):
			if (C.cvm_go_proxy_flags(e) & C.CVM_PROXY_FLAG_VAL) != 0 {
				hid := uint64(C.cvm_go_proxy_handle_id(e))
				if pv, _, _, ok := v.lookupGoValHandle(hid); ok && pv.Kind() == val.KindType {
					bases = append(bases, pv.AsType())
				}
			}
		}
	}
	if len(bases) == 0 {
		return []*val.PyType{val.ObjectType}
	}
	return bases
}

// mirrorGoTypeForCvmType returns the Go mirror type for a CVM class value,
// building it on demand, or nil when the value is not a CVM class.
func (v *VM) mirrorGoTypeForCvmType(cv C.CvmValue) *val.PyType {
	if int(C.cvm_val_kind_go(cv)) != int(C.CVM_OBJ_TYPE) {
		return nil
	}
	return v.mirroredGoTypeForCvm(unsafe.Pointer(uintptr(cv)))
}

// markExtOwned records the top-level package that owns a loaded native
// extension so its classes and instances cross to the Go host as mirror
// objects, keeping class/exception identity unified across the boundary.
// The returned rollback removes the ownership mark if the extension fails to
// load, preventing failed imports from poisoning later imports of the package.
func (v *VM) markExtOwned(name string) func() {
	top := name
	if idx := strings.IndexByte(name, '.'); idx >= 0 {
		top = name[:idx]
	}
	if top == "" {
		return func() {}
	}
	v.pendingMu.Lock()
	if v.extOwned == nil {
		v.extOwned = make(map[string]bool)
	}
	_, existed := v.extOwned[top]
	v.extOwned[top] = true
	v.extOwnedAny.Store(true)
	// Extension ownership changes the instance/type crossing policy.
	v.goValByCv = nil
	v.pendingMu.Unlock()
	if existed {
		return func() {}
	}
	return func() {
		v.pendingMu.Lock()
		delete(v.extOwned, top)
		v.extOwnedAny.Store(len(v.extOwned) > 0)
		v.pendingMu.Unlock()
	}
}

// cvmClassPtrForMirrorGoType returns the CVM class pointer for a Go mirror
// type created by mirroredGoTypeForCvm, or false when t is not a mirror.
func (v *VM) cvmClassPtrForMirrorGoType(t *val.PyType) (unsafe.Pointer, bool) {
	if t == nil {
		return nil, false
	}
	v.pendingMu.Lock()
	ct, ok := v.mirrorTypeByGo[t]
	v.pendingMu.Unlock()
	return cvmAddrPtr(ct), ok
}

type mirrorLookupKey struct {
	tp   *val.PyType
	name string
}

type mirrorLookupEntry struct {
	cv uintptr
	gv val.Value
}

var (
	mirrorLookupOnce   sync.Once
	mirrorTypeOwnerMu  sync.RWMutex
	mirrorTypeOwners   = make(map[*val.PyType]*VM)
	mirrorLookupCached = make(map[mirrorLookupKey]mirrorLookupEntry)
)

func skipMirrorTypeDunder(k string) bool {
	switch k {
	case "__new__", "__init__", "__dict__", "__weakref__", "__doc__",
		"__module__", "__qualname__", "__slots__", "__mro__", "__bases__",
		"__base__", "__subclasses__", "__class__", "__firstlineno__",
		"__static_attributes__":
		return true
	}
	return false
}

func registerMirrorTypeOwner(pt *val.PyType, v *VM) {
	if pt == nil || v == nil {
		return
	}
	mirrorLookupOnce.Do(func() {
		capi.MirrorTypeLookupHook = mirrorTypeLookup
	})
	mirrorTypeOwnerMu.Lock()
	for k, owner := range mirrorTypeOwners {
		if owner == nil || owner.closed || owner.cvm == nil {
			delete(mirrorTypeOwners, k)
			for ck := range mirrorLookupCached {
				if ck.tp == k {
					delete(mirrorLookupCached, ck)
				}
			}
		}
	}
	mirrorTypeOwners[pt] = v
	mirrorTypeOwnerMu.Unlock()
}

func mirrorTypeLookup(base *val.PyType, name val.Value) (val.Value, bool) {
	if base == nil || !name.IsAnyString() {
		return val.NoneVal(), false
	}
	mirrorTypeOwnerMu.RLock()
	v := mirrorTypeOwners[base]
	mirrorTypeOwnerMu.RUnlock()
	if v == nil {
		return val.NoneVal(), false
	}
	if v.closed || v.cvm == nil {
		mirrorTypeOwnerMu.Lock()
		if mirrorTypeOwners[base] == v {
			delete(mirrorTypeOwners, base)
			for ck := range mirrorLookupCached {
				if ck.tp == base {
					delete(mirrorLookupCached, ck)
				}
			}
		}
		mirrorTypeOwnerMu.Unlock()
		return val.NoneVal(), false
	}
	v.pendingMu.Lock()
	ct := v.mirrorTypeByGo[base]
	v.pendingMu.Unlock()
	if ct == 0 {
		return val.NoneVal(), false
	}
	attr := name.AsString()
	cn := v.newCvmString(attr)
	cv := C.cvm_type_dict_lookup((*C.CvmType)(unsafe.Pointer(ct)), cn)
	C.cvm_decref(v.cvm, cn)
	key := mirrorLookupKey{tp: base, name: attr}
	if cv == C.cvm_val_unbound() {
		mirrorTypeOwnerMu.Lock()
		delete(mirrorLookupCached, key)
		mirrorTypeOwnerMu.Unlock()
		return val.NoneVal(), false
	}
	mirrorTypeOwnerMu.RLock()
	cached, ok := mirrorLookupCached[key]
	mirrorTypeOwnerMu.RUnlock()
	if ok && cached.cv == uintptr(cv) {
		return cached.gv, true
	}
	var gv val.Value
	if C.cvm_val_kind_go(cv) == C.CVM_OBJ_INSTANCE {
		if mr, ok := v.mirroredInstanceForGo(cv, nil); ok {
			gv = mr
		} else {
			gv = v.cvmValToGoVal(cv, nil)
		}
	} else {
		gv = v.cvmValToGoVal(cv, nil)
	}
	mirrorTypeOwnerMu.Lock()
	if mirrorTypeOwners[base] == v && !v.closed {
		mirrorLookupCached[key] = mirrorLookupEntry{cv: uintptr(cv), gv: gv}
	}
	mirrorTypeOwnerMu.Unlock()
	return gv, true
}

// cvmTypeOwnedByExt reports whether tp, or any class in its MRO, is defined in
// a package that owns a loaded native extension (or already has a Go mirror
// type). Such classes cross to the Go host as mirror objects so class and
// exception identity stays unified across the boundary — including user
// subclasses defined outside the extension's package.
func (v *VM) cvmTypeOwnedByExt(tp *C.CvmType) bool {
	if tp == nil {
		return false
	}
	if tp.mro == nil {
		return v.cvmTypeInExtPackage(tp)
	}
	mroV := C.cvm_from_obj(unsafe.Pointer(tp.mro))
	n := uint32(C.cvm_tuple_len(mroV))
	for i := range n {
		e := C.cvm_tuple_item(mroV, C.uint32_t(i))
		if int(C.cvm_val_kind_go(e)) != int(C.CVM_OBJ_TYPE) {
			continue
		}
		etp := (*C.CvmType)(unsafe.Pointer(uintptr(e)))
		v.pendingMu.Lock()
		_, hasMirror := v.mirrorTypeCache[cvmPtrAddr(unsafe.Pointer(etp))]
		v.pendingMu.Unlock()
		if hasMirror || v.cvmTypeInExtPackage(etp) {
			return true
		}
	}
	return false
}

// cvmTypeInExtPackage reports whether tp's defining module belongs to a
// package that owns a loaded native extension.
func (v *VM) cvmTypeInExtPackage(tp *C.CvmType) bool {
	v.pendingMu.Lock()
	owned := len(v.extOwned)
	v.pendingMu.Unlock()
	if owned == 0 {
		return false
	}
	mod := v.cvmTypeModuleName(tp)
	if mod == "" {
		return false
	}
	top := mod
	if idx := strings.IndexByte(mod, '.'); idx >= 0 {
		top = mod[:idx]
	}
	v.pendingMu.Lock()
	ok := v.extOwned[top]
	v.pendingMu.Unlock()
	return ok
}

// cvmTypeModuleName reads a CVM class's __module__ without converting the
// class contents.
func (v *VM) cvmTypeModuleName(tp *C.CvmType) string {
	return v.cvmTypeStrAttr(tp, "__module__")
}

// cvmTypeStrAttr reads a string attribute from a CVM class value without
// converting the class contents, returning "" when absent or non-string.
func (v *VM) cvmTypeStrAttr(tp *C.CvmType, attr string) string {
	if tp == nil {
		return ""
	}
	tv := C.cvm_from_obj(unsafe.Pointer(tp))
	kn := v.newCvmString(attr)
	av := C.cvm_getattr(v.cvm, tv, kn)
	C.cvm_decref(v.cvm, kn)
	if av == C.cvm_val_unbound() {
		if C.cvm_vm_has_exc(v.cvm) != 0 {
			C.cvm_clear_exception(v.cvm)
		}
		return ""
	}
	defer C.cvm_decref(v.cvm, av)
	switch int(C.cvm_val_kind_go(av)) {
	case int(C.CVM_OBJ_STRING), 101:
		if s, ok := v.cvmValToGo(av).(string); ok {
			return s
		}
	}
	return ""
}

func (v *VM) mirroredInstanceForGo(cv C.CvmValue, syncs *[]mutContainerSync) (val.Value, bool) {
	return v.mirroredInstanceForGoOpt(cv, syncs, true)
}

// mirroredInstanceForGoOpt builds (or returns the cached) Go mirror of a CVM
// instance. With snapshot=false the instance dict is not materialized: every
// attribute read and write is forwarded to the CVM source through
// mirrorBackrefs, which keeps the CVM instance layout untouched.
func (v *VM) mirroredInstanceForGoOpt(cv C.CvmValue, syncs *[]mutContainerSync, snapshot bool) (val.Value, bool) {
	v.pendingMu.Lock()
	if v.mirrorByCv != nil {
		if cached, ok := v.mirrorByCv[uintptr(cv)]; ok {
			v.pendingMu.Unlock()
			return cached, true
		}
	}
	v.pendingMu.Unlock()
	ct := C.cvm_instance_type_of(cv)
	if ct == nil {
		return val.NoneVal(), false
	}
	gt := v.mirroredGoTypeForCvm(unsafe.Pointer(ct))
	inst := val.NewInstanceOfType(gt)
	pi := inst.AsInstanceChecked()
	if pi == nil || pi.Shape == nil {
		return val.NoneVal(), false
	}
	// Register the mirror before materializing the dict so cyclic instances
	// (e.g. a dict that contains itself, as the libyaml emitter walks on
	// anchors/aliases) resolve to this same mirror instead of recursing
	// forever through cvmValToGoVal -> mirroredInstanceForGoOpt.
	C.cvm_incref(cv)
	v.pendingMu.Lock()
	if v.mirrorBackrefs == nil {
		v.mirrorBackrefs = make(map[unsafe.Pointer]C.CvmValue)
	}
	if v.mirrorByCv == nil {
		v.mirrorByCv = make(map[uintptr]val.Value)
	}
	v.mirrorBackrefs[instPtrOf(inst)] = cv
	v.mirrorByCv[uintptr(cv)] = inst
	v.mirrorActive.Store(true)
	v.pendingMu.Unlock()
	srcDict := C.cvm_val_unbound()
	if snapshot {
		srcDict = C.cvm_instance_dict_val(v.cvm, cv)
	}
	if srcDict != C.cvm_val_unbound() {
		n := uint32(C.cvm_dict_cap(srcDict))
		for i := range n {
			var ck, cval C.CvmValue
			if C.cvm_dict_entry_at(srcDict, C.uint32_t(i), &ck, &cval) != 0 {
				if kn := C.cvm_val_kind_go(ck); kn == C.CVM_OBJ_STRING || kn == 101 {
					ks := v.cvmValToGo(ck).(string)
					// Never drain generator/iterator attributes while
					// snapshotting a mirror; CVM-side state must remain
					// untouched by an incidental Go bridge conversion.
					attrKind := int(C.cvm_val_kind_go(cval))
					var gv val.Value
					if attrKind == C.CVM_OBJ_GEN || attrKind == C.CVM_OBJ_ITER {
						gv = val.NoneVal()
					} else {
						gv = v.cvmValToGoVal(cval, syncs)
					}
					nv := val.InternString(ks)
					if idx, ok := pi.Shape.Lookup(nv); ok && idx < len(pi.Slots) {
						pi.Slots[idx] = gv
					} else {
						child := pi.Shape.Transition(nv)
						pi.Shape = child
						idx := child.SlotIndex
						for len(pi.Slots) <= idx {
							pi.Slots = append(pi.Slots, val.NoneVal())
						}
						pi.Slots[idx] = gv
					}
				}
			}
		}
	}
	return inst, true
}

// nativeDequeToGo snapshots a native C deque into a Go-host deque.
func (v *VM) nativeDequeToGo(cv C.CvmValue, syncs *[]mutContainerSync) val.Value {
	var items *C.CvmValue
	var n C.uint32_t
	var maxlen C.int64_t
	if !bool(C.cvm_deque_snapshot_items(v.cvm, cv, &items, &n, &maxlen)) {
		return val.NoneVal()
	}
	var goItems []val.Value
	if items != nil {
		arr := unsafe.Slice((*C.CvmValue)(items), int(n))
		goItems = make([]val.Value, 0, n)
		for _, it := range arr {
			goItems = append(goItems, v.cvmValToGoVal(it, syncs))
		}
		for _, it := range arr {
			C.cvm_decref(v.cvm, it)
		}
		C.free(unsafe.Pointer(items))
	}
	goVM, goCtx := v.ensureGoHost()
	collMod, err := goVM.ImportModule("_collections", 0, true, nil)
	if err != nil {
		return val.NoneVal()
	}
	dqVal, ok := collMod.AsModule().Dict.Get(val.InternString("deque"))
	if !ok {
		return val.NoneVal()
	}
	listVal := val.NewListVal(goItems...)
	var out val.Value
	if maxlen >= 0 {
		out = goCtx.Call(dqVal, []val.Value{listVal, val.Int64Val(int64(maxlen))}, []val.Value{val.InternString("maxlen")})
	} else {
		out = goCtx.Call(dqVal, []val.Value{listVal}, nil)
	}
	if goCtx.HasException() {
		goCtx.ClearException()
		return val.NoneVal()
	}
	return out
}

func (v *VM) nativeStringIOToGo(cv C.CvmValue) val.Value {
	var buf *C.uint8_t
	var ln C.uint32_t
	var charpos C.int64_t
	if !bool(C.cvm_stringio_snapshot(v.cvm, cv, &buf, &ln, &charpos)) {
		return val.NoneVal()
	}
	s := ""
	if ln > 0 && buf != nil {
		s = string(unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(ln)))
	}
	C.free(unsafe.Pointer(buf))
	goVM, goCtx := v.ensureGoHost()
	ioMod, err := goVM.ImportModule("io", 0, true, nil)
	if err != nil {
		return val.NoneVal()
	}
	tv, ok := ioMod.AsModule().Dict.Get(val.InternString("StringIO"))
	if !ok {
		return val.NoneVal()
	}
	inst := goCtx.Call(tv, []val.Value{val.NewStringVal(s)}, nil)
	if goCtx.HasException() {
		goCtx.ClearException()
		return val.NoneVal()
	}
	if charpos != 0 {
		if seekFn, ok2 := val.LookupAttrOptional(goCtx, inst, val.InternString("seek")); ok2 {
			goCtx.Call(seekFn, []val.Value{val.Int64Val(int64(charpos))}, nil)
			if goCtx.HasException() {
				goCtx.ClearException()
			}
		}
	}
	return inst
}

func (v *VM) nativeBytesIOToGo(cv C.CvmValue) val.Value {
	var buf *C.uint8_t
	var ln C.uint32_t
	var pos C.int64_t
	if !bool(C.cvm_bytesio_snapshot(v.cvm, cv, &buf, &ln, &pos)) {
		return val.NoneVal()
	}
	data := []byte{}
	if ln > 0 && buf != nil {
		data = append(data, unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(ln))...)
	}
	C.free(unsafe.Pointer(buf))
	goVM, goCtx := v.ensureGoHost()
	ioMod, err := goVM.ImportModule("io", 0, true, nil)
	if err != nil {
		return val.NoneVal()
	}
	tv, ok := ioMod.AsModule().Dict.Get(val.InternString("BytesIO"))
	if !ok {
		return val.NoneVal()
	}
	inst := goCtx.Call(tv, []val.Value{val.NewBytesVal(data)}, nil)
	if goCtx.HasException() {
		goCtx.ClearException()
		return val.NoneVal()
	}
	if pos != 0 {
		if seekFn, ok2 := val.LookupAttrOptional(goCtx, inst, val.InternString("seek")); ok2 {
			goCtx.Call(seekFn, []val.Value{val.Int64Val(int64(pos))}, nil)
			if goCtx.HasException() {
				goCtx.ClearException()
			}
		}
	}
	return inst
}

func (v *VM) goToNativeDeque(pv val.Value, modName, symName string) C.CvmValue {
	proxy := v.WrapGoValue(pv, modName, symName)
	it := C.cvm_get_iter(v.cvm, proxy)
	C.cvm_decref(v.cvm, proxy)
	if it == C.cvm_val_unbound() {
		C.cvm_clear_exception(v.cvm)
		return C.cvm_val_unbound()
	}
	out := C.cvm_deque_empty_instance(v.cvm, -1)
	for {
		var ex C.bool
		item := C.cvm_iter_next(v.cvm, it, &ex)
		if ex {
			break
		}
		if item == C.cvm_val_unbound() {
			C.cvm_decref(v.cvm, it)
			C.cvm_decref(v.cvm, out)
			C.cvm_clear_exception(v.cvm)
			return C.cvm_val_unbound()
		}
		C.cvm_deque_push_owned(v.cvm, out, item)
	}
	C.cvm_decref(v.cvm, it)
	return out
}

func (v *VM) goToNativeStringIO(pv val.Value, modName, symName string) C.CvmValue {
	_, goCtx := v.ensureGoHost()
	gvFn, ok := val.LookupAttrOptional(goCtx, pv, val.InternString("getvalue"))
	if !ok {
		return C.cvm_val_unbound()
	}
	gv := goCtx.Call(gvFn, nil, nil)
	if goCtx.HasException() || !gv.IsAnyString() {
		goCtx.ClearException()
		return C.cvm_val_unbound()
	}
	s := gv.AsString()
	var charpos int64
	if tellFn, ok2 := val.LookupAttrOptional(goCtx, pv, val.InternString("tell")); ok2 {
		tv := goCtx.Call(tellFn, nil, nil)
		if !goCtx.HasException() && tv.IsInt64() {
			charpos = tv.AsInt64()
		}
		goCtx.ClearException()
	}
	if len(s) == 0 {
		return C.cvm_stringio_from_snapshot(v.cvm, nil, 0, C.int64_t(charpos))
	}
	return C.cvm_stringio_from_snapshot(v.cvm, (*C.uint8_t)(unsafe.Pointer(unsafe.StringData(s))), C.uint32_t(len(s)), C.int64_t(charpos))
}

func (v *VM) goToNativeBytesIO(pv val.Value, modName, symName string) C.CvmValue {
	_, goCtx := v.ensureGoHost()
	gvFn, ok := val.LookupAttrOptional(goCtx, pv, val.InternString("getvalue"))
	if !ok {
		return C.cvm_val_unbound()
	}
	gv := goCtx.Call(gvFn, nil, nil)
	if goCtx.HasException() || !gv.IsBytes() {
		goCtx.ClearException()
		return C.cvm_val_unbound()
	}
	data := gv.AsBytes().Data
	var pos int64
	if tellFn, ok2 := val.LookupAttrOptional(goCtx, pv, val.InternString("tell")); ok2 {
		tv := goCtx.Call(tellFn, nil, nil)
		if !goCtx.HasException() && tv.IsInt64() {
			pos = tv.AsInt64()
		}
		goCtx.ClearException()
	}
	if len(data) == 0 {
		return C.cvm_bytesio_from_snapshot(v.cvm, nil, 0, C.int64_t(pos))
	}
	return C.cvm_bytesio_from_snapshot(v.cvm, (*C.uint8_t)(unsafe.Pointer(&data[0])), C.uint32_t(len(data)), C.int64_t(pos))
}

func (v *VM) invokeCvmValueForGo(ctx *val.ExecContext, cv C.CvmValue, args []val.Value, kwnames []val.Value) val.Value {
	nkw := len(kwnames)
	npos := len(args) - nkw
	if npos < 0 {
		npos = 0
	}
	var cArgs []C.CvmValue
	var cArgsPtr *C.CvmValue
	type cvmByteArrayArg struct {
		goBA *val.PyByteArray
		cvm  C.CvmValue
	}
	var baArgs []cvmByteArrayArg
	if npos > 0 {
		cArgs = make([]C.CvmValue, npos)
		for i := range npos {
			cArgs[i] = v.goValToCvm(args[i], "", "")
			if args[i].Kind() == val.KindByteArray {
				baArgs = append(baArgs, cvmByteArrayArg{goBA: args[i].AsByteArray(), cvm: cArgs[i]})
			} else if v.extOwnedAny.Load() && (args[i].Kind() == val.KindList || args[i].Kind() == val.KindDict) {
				C.cvm_incref(cArgs[i])
				if args[i].Kind() == val.KindList {
					items := args[i].AsList().Items
					snap := make([]val.Value, len(items))
					copy(snap, items)
					v.pendingGoToCvmSyncs = append(v.pendingGoToCvmSyncs, mutContainerSync{
						kind:    C.CVM_OBJ_LIST,
						cvmVal:  cArgs[i],
						goVal:   args[i],
						origLen: len(items),
						snap:    snap,
					})
				} else {
					ditems := args[i].AsDict().Items()
					snap := make([]val.Value, len(ditems)*2)
					for j, it := range ditems {
						snap[j*2] = it.Key
						snap[j*2+1] = it.Value
					}
					v.pendingGoToCvmSyncs = append(v.pendingGoToCvmSyncs, mutContainerSync{
						kind:    C.CVM_OBJ_DICT,
						cvmVal:  cArgs[i],
						goVal:   args[i],
						origLen: len(ditems),
						snap:    snap,
					})
				}
			}
		}
		cArgsPtr = &cArgs[0]
	}
	var kwDict *C.CvmDict
	if nkw > 0 {
		kwDict = C.cvm_dict_new(v.cvm, C.uint32_t(nkw*2+4))
		for i := range nkw {
			ck := v.goValToCvm(kwnames[i], "", "")
			cvArg := v.goValToCvm(args[npos+i], "", "")
			C.cvm_dict_set_steal(v.cvm, kwDict, ck, cvArg)
		}
	}

	res := C.cvm_call_value_from_go(v.cvm, cv, cArgsPtr, C.uint32_t(npos), kwDict)
	for _, ba := range baArgs {
		var ptr *C.uint8_t
		var n C.uint32_t
		if bool(C.cvm_bytes_view(ba.cvm, &ptr, &n)) && n > 0 && ptr != nil {
			src := unsafe.Slice((*byte)(unsafe.Pointer(ptr)), int(n))
			copy(ba.goBA.Data, src)
		}
	}
	for _, ca := range cArgs {
		C.cvm_decref(v.cvm, ca)
	}
	if kwDict != nil {
		C.cvm_decref(v.cvm, C.cvm_dict_as_val(kwDict))
	}

	if C.cvm_vm_has_exc(v.cvm) != 0 {
		v.propagateCvmExcToGoCtx(ctx)
		return val.NoneVal()
	}

	goRes := v.cvmValToGoVal(res, nil)
	C.cvm_decref(v.cvm, res)
	return goRes
}

func (v *VM) propagateCvmExcToGoCtx(ctx *val.ExecContext) {
	if C.cvm_vm_has_exc(v.cvm) == 0 {
		return
	}
	excType := C.GoString(&v.cvm.exc_type[0])
	excMsg := C.GoString(&v.cvm.exc_msg[0])
	isOSError := bool(C.cvm_exc_is_oserror(v.cvm))
	cvmExc := C.cvm_take_exc_val(v.cvm)
	if cvmExc != C.cvm_val_unbound() {
		var goExc val.Value
		if int(C.cvm_val_kind_go(cvmExc)) == int(C.CVM_OBJ_GO_PROXY) {
			goExc = v.cvmValToGoVal(cvmExc, nil)
		}
		if goExc.HeaderPtr() == nil || goExc.Type() == nil || !val.IsSubclass(goExc.Type(), val.BaseExceptionType) {
			if isOSError {
				excType = "OSError"
			}
			goExc = v.cvmExcToGoExc(cvmExc, excType, excMsg)
		}
		C.cvm_decref(v.cvm, cvmExc)
		if ctx != nil {
			ctx.Raise(goExc)
		}
		return
	}
	C.cvm_clear_exception(v.cvm)
	if isOSError {
		excType = "OSError"
	}
	if ctx != nil {
		raiseGoExcByName(ctx, excType, excMsg)
	}
}

// goValHoldsCvRef reports whether gv is linked back to cv through
// mirrorBackrefs, which owns a CVM reference to cv. Only such conversions are
// safe to key by raw CVM address in goValByCv.
func (v *VM) goValHoldsCvRef(gv val.Value, cv C.CvmValue) bool {
	ip := instPtrOf(gv)
	if ip == nil {
		return false
	}
	v.pendingMu.Lock()
	src, ok := v.mirrorBackrefs[ip]
	v.pendingMu.Unlock()
	return ok && src == cv
}

// lookupGoValCache returns a previously converted Go value for a CVM object
// whose conversion is stable across calls (mirrors, callable wrappers, scalar
// base values, and Go types). The cache is cleared when mirror-type
// registration or extension ownership changes.
func (v *VM) lookupGoValCache(cv C.CvmValue) (val.Value, bool) {
	v.pendingMu.Lock()
	gv, ok := v.goValByCv[uintptr(cv)]
	v.pendingMu.Unlock()
	return gv, ok
}

func goValCacheableKind(kind int) bool {
	switch kind {
	case C.CVM_OBJ_TYPE, C.CVM_OBJ_FUNC, C.CVM_OBJ_BUILTIN_FN,
		C.CVM_OBJ_METHOD_DESCR, C.CVM_OBJ_PARTIAL, C.CVM_OBJ_LRU_CACHE,
		C.CVM_OBJ_INSTANCE:
		return true
	}
	return false
}

func (v *VM) storeGoValCache(cv C.CvmValue, gv val.Value) val.Value {
	if !goValCacheableKind(int(C.cvm_val_kind_go(cv))) {
		return gv
	}
	v.pendingMu.Lock()
	if v.goValByCv == nil {
		v.goValByCv = make(map[uintptr]val.Value)
	}
	if existing, ok := v.goValByCv[uintptr(cv)]; ok {
		v.pendingMu.Unlock()
		return existing
	}
	v.goValByCv[uintptr(cv)] = gv
	v.pendingMu.Unlock()
	return gv
}

func (v *VM) wrapCvmCallableCached(cv C.CvmValue) val.Value {
	if gv, ok := v.lookupGoValCache(cv); ok {
		return gv
	}
	return v.storeGoValCache(cv, v.wrapCvmCallableForGo(cv))
}

var (
	cvmFuncProxyTypeOnce sync.Once
	cvmFuncProxyType     *val.PyType
)

// cvmFuncProxy wraps an exported CVM_OBJ_FUNC for Go and C-API callers,
// delegating call and attribute operations back to the underlying CVM function.
// inst MUST be at offset 0 so ObjectHeader is at offset 0.
type cvmFuncProxy struct {
	inst   val.PyInstance
	vm     *VM
	handle *Handle
	name   string
}

func lookupCvmFuncProxy(obj val.Value) *cvmFuncProxy {
	if obj.HeaderPtr() == nil || cvmFuncProxyType == nil || obj.Type() != cvmFuncProxyType {
		return nil
	}
	inst := obj.AsInstanceChecked()
	if inst == nil {
		return nil
	}
	return (*cvmFuncProxy)(unsafe.Pointer(inst))
}

func cvmFuncProxyCall(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	fp := lookupCvmFuncProxy(callable)
	if fp == nil {
		val.RaiseTypeError(ctx, "invalid CVM function proxy")
		return val.NoneVal()
	}
	if fp.vm == nil || fp.vm.closed || fp.vm.cvm == nil {
		return val.NoneVal()
	}
	if owner := fp.vm.ownerTID.Load(); owner != 0 && uint64(C.cvm_current_tid()) != owner {
		return val.NoneVal()
	}
	if fp.handle == nil || fp.handle.released.Load() {
		val.RaiseRuntimeError(ctx, "CVM callback handle has been released")
		return val.NoneVal()
	}
	return fp.vm.invokeCvmValueForGo(ctx, fp.handle.val, args, kwnames)
}

func cvmFuncProxyDescrGet(ctx *val.ExecContext, descr, obj val.Value, owner *val.PyType) val.Value {
	if obj.IsUnbound() || obj.IsNone() {
		return descr
	}
	return val.NewBoundMethodVal(obj, descr)
}

func getCvmFuncProxyType() *val.PyType {
	cvmFuncProxyTypeOnce.Do(func() {
		t := val.MustNewType("function", []*val.PyType{val.ObjectType}, nil)
		t.Slots.TpCall = cvmFuncProxyCall
		t.UsesDefaultTpCall = false
		t.Slots.TpDescrGet = cvmFuncProxyDescrGet
		t.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, nameVal val.Value) val.Value {
			fp := lookupCvmFuncProxy(obj)
			if fp == nil {
				val.RaiseTypeError(ctx, "invalid CVM function proxy")
				return val.NoneVal()
			}
			if fp.vm == nil || fp.vm.closed || fp.vm.cvm == nil || fp.handle == nil || fp.handle.released.Load() {
				val.RaiseRuntimeError(ctx, "CVM callback handle has been released")
				return val.NoneVal()
			}
			attr := nameVal.AsString()
			cn := fp.vm.newCvmString(attr)
			res := C.cvm_getattr(fp.vm.cvm, fp.handle.val, cn)
			C.cvm_decref(fp.vm.cvm, cn)
			if res == C.cvm_val_unbound() {
				if C.cvm_vm_has_exc(fp.vm.cvm) != 0 {
					fp.vm.propagateCvmExcToGoCtx(ctx)
				} else if ctx != nil {
					val.RaiseAttributeErrorMsg(ctx, "'function' object has no attribute '"+attr+"'")
				}
				return val.NoneVal()
			}
			goRes := fp.vm.cvmValToGoVal(res, nil)
			C.cvm_decref(fp.vm.cvm, res)
			return goRes
		}
		t.Slots.TpSetAttr = func(ctx *val.ExecContext, obj, nameVal, value val.Value) val.Value {
			fp := lookupCvmFuncProxy(obj)
			if fp == nil {
				val.RaiseTypeError(ctx, "invalid CVM function proxy")
				return val.NoneVal()
			}
			if fp.vm == nil || fp.vm.closed || fp.vm.cvm == nil || fp.handle == nil || fp.handle.released.Load() {
				val.RaiseRuntimeError(ctx, "CVM callback handle has been released")
				return val.NoneVal()
			}
			attr := nameVal.AsString()
			cn := fp.vm.newCvmString(attr)
			var ok bool
			if value.IsUnbound() {
				ok = bool(C.cvm_delattr(fp.vm.cvm, fp.handle.val, cn))
			} else {
				cv := fp.vm.goValToCvm(value, "", "")
				ok = bool(C.cvm_setattr(fp.vm.cvm, fp.handle.val, cn, cv))
				C.cvm_decref(fp.vm.cvm, cv)
			}
			C.cvm_decref(fp.vm.cvm, cn)
			if !ok || C.cvm_vm_has_exc(fp.vm.cvm) != 0 {
				if C.cvm_vm_has_exc(fp.vm.cvm) != 0 {
					fp.vm.propagateCvmExcToGoCtx(ctx)
				} else if ctx != nil {
					val.RaiseAttributeErrorMsg(ctx, "'function' object has no attribute '"+attr+"'")
				}
			}
			return val.NoneVal()
		}
		t.Dict.Set(val.DunderGet, val.NewBuiltinFuncVal("function.__get__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
			if len(args) < 1 {
				val.RaiseTypeError(ctx, "descriptor '__get__' of 'function' object needs an argument")
				return val.NoneVal()
			}
			obj := val.NoneVal()
			if len(args) > 1 {
				obj = args[1]
			}
			var owner *val.PyType
			if len(args) > 2 && args[2].IsType() {
				owner = args[2].AsType()
			}
			return cvmFuncProxyDescrGet(ctx, args[0], obj, owner)
		}))
		t.Dict.Set(val.DunderCall, val.NewBuiltinFuncVal("function.__call__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				val.RaiseTypeError(ctx, "function.__call__() missing required self argument")
				return val.NoneVal()
			}
			return cvmFuncProxyCall(ctx, args[0], args[1:], kwnames)
		}))
		t.Dict.Set(val.InternString("__delattr__"), val.NewBuiltinFuncVal("function.__delattr__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
			if len(args) != 2 {
				val.RaiseTypeError(ctx, "function.__delattr__() takes exactly 2 arguments")
				return val.NoneVal()
			}
			return t.Slots.TpSetAttr(ctx, args[0], args[1], val.UnboundVal())
		}))
		t.InvalidateVersion()
		t.Slots.TpDescrGet = cvmFuncProxyDescrGet
		t.InstanceAlloc = func(cls *val.PyType) val.Value {
			fp := &cvmFuncProxy{}
			val.InitInstanceWithType(cls, &fp.inst)
			return val.ObjectVal(&fp.inst.Header)
		}
		cvmFuncProxyType = t
	})
	return cvmFuncProxyType
}

// wrapCvmCallableForGo wraps a CVM callable in a Go value holding an owned *Handle
// that safely re-enters CvmVM (C -> Go -> C), propagating exceptions in both directions.
func (v *VM) wrapCvmCallableForGo(cv C.CvmValue) val.Value {
	C.cvm_incref(cv)
	h := v.wrapOwnedHandle(cv)
	v.pendingMu.Lock()
	if !v.closed {
		v.callbackHandles = append(v.callbackHandles, h)
	}
	v.pendingMu.Unlock()
	cbName := "cvm_callback"
	if C.cvm_val_kind_go(cv) == C.CVM_OBJ_FUNC && v.cvm != nil {
		kn := v.newCvmString("__name__")
		nv := C.cvm_getattr(v.cvm, cv, kn)
		C.cvm_decref(v.cvm, kn)
		if nv != C.cvm_val_unbound() {
			if s, ok := v.cvmValToGo(nv).(string); ok && s != "" {
				cbName = s
			}
			C.cvm_decref(v.cvm, nv)
		} else {
			C.cvm_clear_exception(v.cvm)
		}
		fp := &cvmFuncProxy{
			vm:     v,
			handle: h,
			name:   cbName,
		}
		val.InitInstanceWithType(getCvmFuncProxyType(), &fp.inst)
		return val.ObjectVal(&fp.inst.Header)
	}
	bfVal := val.NewBuiltinFuncVal(cbName, func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if v.closed || v.cvm == nil {
			return val.NoneVal()
		}
		if owner := v.ownerTID.Load(); owner != 0 && uint64(C.cvm_current_tid()) != owner {
			return val.NoneVal()
		}
		if h.released.Load() {
			val.RaiseRuntimeError(ctx, "CVM callback handle has been released")
			return val.NoneVal()
		}
		return v.invokeCvmValueForGo(ctx, h.val, args, kwnames)
	})
	v.pendingMu.Lock()
	if !v.closed {
		if v.cvmCallbacks == nil {
			v.cvmCallbacks = make(map[*val.PyBuiltinFunc]*Handle)
		}
		v.cvmCallbacks[bfVal.AsBuiltinFunc()] = h
		v.cvmCallbacksActive.Store(true)
	}
	v.pendingMu.Unlock()
	return bfVal
}

func raiseGoExcByName(ctx *val.ExecContext, excType, excMsg string) {
	var t *val.PyType
	switch excType {
	case "TypeError":
		t = val.TypeErrorType
	case "ValueError":
		t = val.ValueErrorType
	case "KeyError":
		t = val.KeyErrorType
	case "IndexError":
		t = val.IndexErrorType
	case "AttributeError":
		t = val.AttributeErrorType
	case "RuntimeError":
		t = val.RuntimeErrorType
	case "ZeroDivisionError":
		t = val.ZeroDivisionErrorType
	case "StopIteration":
		t = val.StopIterationType
	case "OverflowError":
		t = val.OverflowErrorType
	case "NameError":
		t = val.NameErrorType
	case "NotImplementedError":
		t = val.NotImplementedErrorType
	case "AssertionError":
		t = val.AssertionErrorType
	case "OSError":
		t = val.OSErrorType
	case "ImportError":
		t = val.ImportErrorType
	case "ModuleNotFoundError":
		t = val.ModuleNotFoundErrorType
	default:
		t = val.ExceptionType
	}
	ctx.Raise(val.NewException(t, excMsg))
}

func propagateGoCtxExcToCvm(cvm *C.CvmVM, ctx *val.ExecContext) {
	if !ctx.HasException() {
		return
	}
	exc := ctx.ActiveException
	ctx.ClearException()
	excType := "RuntimeError"
	excMsg := ""
	useProxy := false
	var ownerVM *VM
	var argsVal val.Value
	hasArgs := false
	vmRegMu.RLock()
	ownerVM = vmReg[uint64(cvm.vm_id)]
	vmRegMu.RUnlock()
	if ownerVM != nil && exc.HeaderPtr() != nil && ownerVM.cvmExcBackrefsActive.Load() {
		ownerVM.pendingMu.Lock()
		src, ok := ownerVM.cvmExcBackrefs[unsafe.Pointer(exc.HeaderPtr())]
		ownerVM.pendingMu.Unlock()
		if ok {
			if t := exc.Type(); t != nil && t.Name != "" {
				excType = t.Name
			}
			if exc.IsExceptionGroup() {
				eg := exc.AsExceptionGroup()
				excMsg = eg.Message
			} else if av, ok := val.LookupAttrOptional(ctx, exc, val.InternString("args")); ok && av.IsTuple() {
				items := av.AsTuple().Items
				if len(items) == 1 {
					if items[0].IsAnyString() {
						excMsg = items[0].AsString()
					} else if inner, iok := val.LookupAttrOptional(ctx, items[0], val.InternString("args")); iok && inner.IsTuple() && len(inner.AsTuple().Items) == 1 && inner.AsTuple().Items[0].IsAnyString() {
						excMsg = inner.AsTuple().Items[0].AsString()
					} else {
						excMsg = items[0].String()
					}
				} else if len(items) > 1 {
					excMsg = av.String()
				}
			} else {
				excMsg = exc.String()
			}
			C.cvm_incref(src)
			ct := C.CString(excType)
			cm := C.CString(excMsg)
			C.cvm_set_exception_val(cvm, src, ct, cm)
			C.free(unsafe.Pointer(ct))
			C.free(unsafe.Pointer(cm))
			return
		}
	}
	if exc.IsInstance() || (exc.Type() != nil && val.IsSubclass(exc.Type(), val.BaseExceptionType)) {
		if t := exc.Type(); t != nil && t.Name != "" {
			excType = t.Name
			// Preserve exception semantics across the bridge: when the Go
			// exception type has no CVM-native counterpart, wrap the Go
			// exception as a proxy so raise/except matching delegates to
			// the Go host (e.g. struct.error, io.UnsupportedOperation).
			// Native-known types keep the plain C exception path.
			cname := C.CString(t.Name)
			known := C.cvm_exc_type_lookup(cvm, cname) != nil
			C.free(unsafe.Pointer(cname))
			if !known {
				if ownerVM != nil {
					useProxy = true
				} else {
					// Fallback: first native type along the MRO.
					for _, base := range t.MRO {
						if base == nil || base.Name == "" {
							continue
						}
						bc := C.CString(base.Name)
						found := C.cvm_exc_type_lookup(cvm, bc) != nil
						C.free(unsafe.Pointer(bc))
						if found {
							excType = base.Name
							break
						}
					}
				}
			}
		}
		if av, ok := val.LookupAttrOptional(ctx, exc, val.InternString("args")); ok && av.IsTuple() {
			argsVal = av
			hasArgs = true
			items := argsVal.AsTuple().Items
			if len(items) == 1 {
				if items[0].IsAnyString() {
					excMsg = items[0].AsString()
				} else if inner, iok := val.LookupAttrOptional(ctx, items[0], val.InternString("args")); iok && inner.IsTuple() && len(inner.AsTuple().Items) == 1 && inner.AsTuple().Items[0].IsAnyString() {
					excMsg = inner.AsTuple().Items[0].AsString()
				} else {
					excMsg = items[0].String()
				}
			} else if len(items) > 1 {
				excMsg = argsVal.String()
			}
		}
		ctx.ClearException()
	} else {
		excMsg = exc.String()
	}
	// When the Go exception's type mirrors a CVM class (a native extension
	// raising a CVM-defined exception through a Go mirror type), construct the
	// CVM exception through the real class so its __init__ runs — preserving
	// attributes such as UnsupportedAlgorithm._reason that the hollow mirror
	// type cannot provide.
	if ownerVM != nil && exc.IsInstance() {
		if t := exc.Type(); t != nil {
			if ctPtr, ok := ownerVM.cvmClassPtrForMirrorGoType(t); ok {
				cvClass := C.cvm_from_obj(ctPtr)
				var cArgs []C.CvmValue
				if hasArgs {
					for _, it := range argsVal.AsTuple().Items {
						cArgs = append(cArgs, ownerVM.goValToCvm(it, "", ""))
					}
				}
				var ptr *C.CvmValue
				if len(cArgs) > 0 {
					ptr = &cArgs[0]
				}
				res := C.cvm_call_value_from_go(cvm, cvClass, ptr, C.uint32_t(len(cArgs)), nil)
				for _, ca := range cArgs {
					C.cvm_decref(cvm, ca)
				}
				if res != C.cvm_val_unbound() && C.cvm_vm_has_exc(cvm) == 0 {
					ct := C.CString(excType)
					cm := C.CString(excMsg)
					C.cvm_set_exception_val(cvm, res, ct, cm)
					C.free(unsafe.Pointer(ct))
					C.free(unsafe.Pointer(cm))
					return
				}
				if C.cvm_vm_has_exc(cvm) != 0 {
					C.cvm_clear_exception(cvm)
				}
			}
		}
	}
	if useProxy && ownerVM != nil {
		pv := ownerVM.WrapGoValue(exc, "", "")
		ct := C.CString(excType)
		cm := C.CString(excMsg)
		C.cvm_set_exception_val(cvm, pv, ct, cm)
		C.free(unsafe.Pointer(ct))
		C.free(unsafe.Pointer(cm))
		return
	}
	if ownerVM != nil && hasArgs && (excType == "UnicodeDecodeError" ||
		excType == "UnicodeEncodeError" || excType == "UnicodeTranslateError") &&
		len(argsVal.AsTuple().Items) >= 5 {
		setStructuredCVMException(cvm, ownerVM, argsVal, excType, excMsg)
		return
	}
	if ownerVM != nil && hasArgs && exc.Type() != nil &&
		val.IsSubclass(exc.Type(), val.OSErrorType) {
		setStructuredCVMOSErrorException(cvm, ownerVM, exc, excType, excMsg, argsVal)
		return
	}
	setCvmException(cvm, excType, excMsg)
}

func setStructuredCVMOSErrorException(cvm *C.CvmVM, ownerVM *VM, exc val.Value, excType, excMsg string, argsVal val.Value) {
	ct := C.CString(excType)
	tp := C.cvm_exc_type_lookup(cvm, ct)
	if tp == nil {
		C.free(unsafe.Pointer(ct))
		ct = C.CString("OSError")
		tp = C.cvm_exc_type_lookup(cvm, ct)
	}
	if tp == nil {
		C.free(unsafe.Pointer(ct))
		setCvmException(cvm, "OSError", excMsg)
		return
	}
	excObj := C.cvm_exception_new(cvm, tp, nil)
	excVal := C.cvm_from_obj(unsafe.Pointer(excObj))
	setAttr := func(name string, cv C.CvmValue) {
		kn := ownerVM.newCvmString(name)
		C.cvm_setattr(cvm, excVal, kn, cv)
		C.cvm_decref(cvm, kn)
	}
	argsCv := ownerVM.goValToCvm(argsVal, "", "")
	setAttr("args", argsCv)
	C.cvm_decref(cvm, argsCv)
	inst := exc.AsInstanceChecked()
	for _, name := range []string{"errno", "strerror", "filename"} {
		gv := val.NoneVal()
		if inst != nil {
			if av, ok := inst.GetAttr(val.InternString(name)); ok {
				gv = av
			}
		}
		cv := ownerVM.goValToCvm(gv, "", "")
		setAttr(name, cv)
		C.cvm_decref(cvm, cv)
	}
	cm := C.CString(excMsg)
	C.cvm_set_exception_val(cvm, excVal, ct, cm)
	C.free(unsafe.Pointer(ct))
	C.free(unsafe.Pointer(cm))
}

func setStructuredCVMException(cvm *C.CvmVM, ownerVM *VM, argsVal val.Value, excType, excMsg string) {
	ct := C.CString(excType)
	tp := C.cvm_exc_type_by_name(cvm, ct)
	if tp == nil {
		C.free(unsafe.Pointer(ct))
		setCvmException(cvm, excType, excMsg)
		return
	}
	excObj := C.cvm_exception_new(cvm, tp, nil)
	excVal := C.cvm_from_obj(unsafe.Pointer(excObj))
	setAttr := func(name string, cv C.CvmValue) {
		kn := ownerVM.newCvmString(name)
		C.cvm_setattr(cvm, excVal, kn, cv)
		C.cvm_decref(cvm, kn)
	}
	argsCv := ownerVM.goValToCvm(argsVal, "", "")
	setAttr("args", argsCv)
	C.cvm_decref(cvm, argsCv)
	items := argsVal.AsTuple().Items
	for i, name := range []string{"encoding", "object", "start", "end", "reason"} {
		if i >= len(items) {
			break
		}
		cv := ownerVM.goValToCvm(items[i], "", "")
		setAttr(name, cv)
		C.cvm_decref(cvm, cv)
	}
	cm := C.CString(excMsg)
	C.cvm_set_exception_val(cvm, excVal, ct, cm)
	C.free(unsafe.Pointer(ct))
	C.free(unsafe.Pointer(cm))
}

func goNativeIOMatch(cvm *C.CvmVM, pv val.Value, cls C.CvmValue) bool {
	if int(C.cvm_val_kind_go(cls)) != int(C.CVM_OBJ_TYPE) {
		return false
	}
	tp := (*C.CvmType)(unsafe.Pointer(uintptr(cls)))
	var gt *val.PyType
	isInst := false
	if pv.IsType() {
		gt = pv.AsType()
	} else {
		gt = pv.Type()
		isInst = pv.Kind() == val.KindInstance
	}
	if gt == nil {
		return false
	}
	var ioBase, raw, buffered, text bool
	if vm.FileType != nil && val.IsSubclass(gt, vm.FileType) {
		ioBase = true
		if isInst && gt == vm.FileType && vm.FileIsBinary(pv) {
			buffered = true
		} else {
			text = true
		}
	} else if vm.StringIOType != nil && val.IsSubclass(gt, vm.StringIOType) {
		ioBase = true
		text = true
	} else if vm.BytesIOType != nil && val.IsSubclass(gt, vm.BytesIOType) {
		ioBase = true
		buffered = true
	} else {
		for _, c := range gt.MRO {
			if c == nil {
				continue
			}
			switch c.Name {
			case "IOBase":
				ioBase = true
			case "RawIOBase":
				ioBase = true
				raw = true
			case "BufferedIOBase":
				ioBase = true
				buffered = true
			case "TextIOBase":
				ioBase = true
				text = true
			case "StringIO", "TextIOWrapper", "_io.TextIOWrapper":
				ioBase = true
				text = true
			case "BytesIO", "BufferedReader", "BufferedWriter", "BufferedRandom":
				ioBase = true
				buffered = true
			}
		}
	}
	switch tp {
	case cvm.type_iobase:
		return ioBase
	case cvm.type_rawiobase:
		return raw
	case cvm.type_bufferediobase:
		return buffered
	case cvm.type_textiobase:
		return text
	case cvm.type_stringio:
		return vm.StringIOType != nil && val.IsSubclass(gt, vm.StringIOType)
	case cvm.type_bytesio:
		return vm.BytesIOType != nil && val.IsSubclass(gt, vm.BytesIOType)
	}
	return false
}

func goTypeForCvmType(cvm *C.CvmVM, cls C.CvmValue) *val.PyType {
	if int(C.cvm_val_kind_go(cls)) != C.CVM_OBJ_TYPE {
		return nil
	}
	tp := (*C.CvmType)(unsafe.Pointer(uintptr(cls)))
	switch tp {
	case cvm.type_object:
		return val.ObjectType
	case cvm.type_type:
		return val.TypeType
	case cvm.type_int:
		return val.IntType
	case cvm.type_bool:
		return val.BoolType
	case cvm.type_float:
		return val.FloatType
	case cvm.type_complex:
		return val.ComplexType
	case cvm.type_str:
		return val.StrType
	case cvm.type_bytes:
		return val.BytesType
	case cvm.type_tuple:
		return val.TupleType
	case cvm.type_list:
		return val.ListType
	case cvm.type_dict:
		return val.DictType
	case cvm.type_set:
		return val.SetType
	case cvm.type_frozenset:
		return val.FrozenSetType
	case cvm.type_exception:
		return val.ExceptionType
	case cvm.type_base_exception:
		return val.BaseExceptionType
	case cvm.type_os_error:
		return val.OSErrorType
	case cvm.type_file_not_found_error:
		return val.FileNotFoundErrorType
	case cvm.type_permission_error:
		return val.PermissionErrorType
	case cvm.type_timeout_error:
		return val.TimeoutErrorType
	case cvm.type_key_error:
		return val.KeyErrorType
	case cvm.type_index_error:
		return val.IndexErrorType
	case cvm.type_lookup_error:
		return val.LookupErrorType
	case cvm.type_value_error:
		return val.ValueErrorType
	case cvm.type_type_error:
		return val.TypeErrorType
	case cvm.type_attribute_error:
		return val.AttributeErrorType
	case cvm.type_runtime_error:
		return val.RuntimeErrorType
	case cvm.type_import_error:
		return val.ImportErrorType
	case cvm.type_module_not_found_error:
		return val.ModuleNotFoundErrorType
	case cvm.type_name_error:
		return val.NameErrorType
	case cvm.type_unbound_local_error:
		return val.UnboundLocalErrorType
	case cvm.type_zero_division_error:
		return val.ZeroDivisionErrorType
	case cvm.type_overflow_error:
		return val.OverflowErrorType
	case cvm.type_arithmetic_error:
		return val.ArithmeticErrorType
	case cvm.type_floating_point_error:
		return val.FloatingPointErrorType
	case cvm.type_unicode_error:
		return val.UnicodeErrorType
	case cvm.type_unicode_decode_error:
		return val.UnicodeDecodeErrorType
	case cvm.type_unicode_encode_error:
		return val.UnicodeEncodeErrorType
	case cvm.type_unicode_translate_error:
		return val.UnicodeTranslateErrorType
	case cvm.type_syntax_error:
		return val.SyntaxErrorType
	case cvm.type_indentation_error:
		return val.IndentationErrorType
	case cvm.type_tab_error:
		return val.TabErrorType
	case cvm.type_eof_error:
		return val.EOFErrorType
	case cvm.type_memory_error:
		return val.MemoryErrorType
	case cvm.type_buffer_error:
		return val.BufferErrorType
	case cvm.type_reference_error:
		return val.ReferenceErrorType
	case cvm.type_system_error:
		return val.SystemErrorType
	case cvm.type_assertion_error:
		return val.AssertionErrorType
	case cvm.type_not_implemented_error:
		return val.NotImplementedErrorType
	case cvm.type_recursion_error:
		return val.RecursionErrorType
	case cvm.type_stop_iteration:
		return val.StopIterationType
	case cvm.type_generator_exit:
		return val.GeneratorExitType
	default:
		return nil
	}
}

// goTypeOfCvmValue resolves the Go-host type for cv's type without
// converting cv's contents. Full conversion (cvmValToGoVal) recurses
// forever on cyclic containers, which a plain isinstance check against a
// Go-host type must not do (e.g. rich's isinstance(cyclic_list, _CONTAINERS)
// where _CONTAINERS includes the Go-hosted array.array). Walks the CVM
// type's MRO: native CVM types map via goTypeForCvmType, Go-proxy type
// values via their handle. Returns nil when no MRO entry maps; callers
// then fall back to full conversion.
func (v *VM) goTypeOfCvmValue(cv C.CvmValue) *val.PyType {
	if int(C.cvm_val_kind_go(cv)) == int(C.CVM_OBJ_GO_PROXY) &&
		(C.cvm_go_proxy_flags(cv)&C.CVM_PROXY_FLAG_VAL) != 0 {
		hid := uint64(C.cvm_go_proxy_handle_id(cv))
		if pv, _, _, ok := v.lookupGoValHandle(hid); ok && pv.Kind() == val.KindType {
			return pv.AsType()
		}
		return nil
	}
	tp := C.cvm_val_type(v.cvm, cv)
	if tp == nil {
		return nil
	}
	if tp.mro == nil {
		return goTypeForCvmType(v.cvm, C.cvm_from_obj(unsafe.Pointer(tp)))
	}
	mroV := C.cvm_from_obj(unsafe.Pointer(tp.mro))
	n := uint32(C.cvm_tuple_len(mroV))
	for i := range n {
		e := C.cvm_tuple_item(mroV, C.uint32_t(i))
		k := int(C.cvm_val_kind_go(e))
		if k == int(C.CVM_OBJ_TYPE) {
			if gt := goTypeForCvmType(v.cvm, e); gt != nil {
				// The object mapping is only valid when object is the
				// actual type; for an unmapped subclass (e.g. UnionType)
				// falling through to ObjectType would give wrong
				// isinstance answers against Go-host types. Keep
				// walking; if nothing else maps, caller converts.
				if i > 0 && gt == val.ObjectType {
					continue
				}
				return gt
			}
			continue
		}
		if k == int(C.CVM_OBJ_GO_PROXY) &&
			(C.cvm_go_proxy_flags(e)&C.CVM_PROXY_FLAG_VAL) != 0 {
			hid := uint64(C.cvm_go_proxy_handle_id(e))
			if pv, _, _, ok := v.lookupGoValHandle(hid); ok && pv.Kind() == val.KindType {
				return pv.AsType()
			}
		}
	}
	return nil
}

// cvmArgDescToGoVal decodes a flattened bridge argument descriptor without
// calling back into C for common value kinds. FALLBACK carries the original
// CvmValue and uses the full conversion path.
func (v *VM) cvmArgDescToGoVal(d *C.CvmArgDesc, syncs *[]mutContainerSync) val.Value {
	switch uint8(d.kind) {
	case uint8(C.CVM_ARG_NONE):
		return val.NoneVal()
	case uint8(C.CVM_ARG_BOOL):
		return val.BoolVal(d.raw != 0)
	case uint8(C.CVM_ARG_INT):
		return val.Int64Val(int64(d.raw))
	case uint8(C.CVM_ARG_FLOAT):
		return val.Float64Val(math.Float64frombits(uint64(d.raw)))
	case uint8(C.CVM_ARG_STR):
		flags := uint8(d.flags)
		if flags&uint8(C.CVM_ARG_FLAG_SSTR) != 0 {
			raw := uint64(d.raw)
			n := int((raw >> 3) & 7)
			var buf [7]byte
			for i := range n {
				buf[i] = byte(raw >> uint(8+8*i))
			}
			return val.NewStringValWithASCII(string(buf[:n]), flags&uint8(C.CVM_ARG_FLAG_ASCII) != 0)
		}
		if d.len > 0 {
			cv := C.CvmValue(d.raw)
			if gv, ok := v.cvmStringCacheLookup(cv); ok {
				return gv
			}
			// Read the borrowed CVM string bytes directly instead of crossing
			// back into C for every element of a bulk container export.
			s := string(unsafe.Slice((*byte)(unsafe.Pointer(d.ptr)), int(d.len)))
			gv := val.NewStringValWithASCII(s, flags&uint8(C.CVM_ARG_FLAG_ASCII) != 0)
			v.cvmStringCacheStore(cv, gv)
			return gv
		}
		return val.NewStringValWithASCII("", flags&uint8(C.CVM_ARG_FLAG_ASCII) != 0)
	case uint8(C.CVM_ARG_BYTES):
		n := int(d.len)
		buf := make([]byte, n)
		if n > 0 {
			copy(buf, unsafe.Slice((*byte)(unsafe.Pointer(d.ptr)), n))
		}
		return val.NewBytesVal(buf)
	case uint8(C.CVM_ARG_GO_PROXY):
		hid := uint64(d.raw)
		if pv, _, _, ok := v.lookupGoValHandle(hid); ok {
			return pv
		}
		// Rare stale-handle fallback: recover the original proxy object.
		cv := C.CvmValue(uint64(uintptr(unsafe.Pointer(d.ptr))))
		return v.wrapCvmCallableCached(cv)
	default: // CVM_ARG_FALLBACK
		return v.cvmValToGoVal(C.CvmValue(d.raw), syncs)
	}
}

// cvmProxyCallArgsFast decodes positional arguments whose descriptors are all
// scalars or Go-proxy handles. It resolves every Go-proxy handle under one
// handleMu acquisition and never touches mutable-container sync state. It
// returns false when any argument needs the generic conversion path.
func (v *VM) cvmProxyCallArgsFast(argsDesc *C.CvmArgDesc, argc int, out *[8]val.Value) bool {
	if argc > len(out) {
		return false
	}
	if argc == 0 {
		return true
	}
	if argsDesc == nil {
		return false
	}
	descs := unsafe.Slice((*C.CvmArgDesc)(unsafe.Pointer(argsDesc)), argc)
	var proxyIDs [8]uint64
	var cached [8]val.Value
	hasProxy := false
	for i := range argc {
		switch uint8(descs[i].kind) {
		case uint8(C.CVM_ARG_NONE), uint8(C.CVM_ARG_BOOL), uint8(C.CVM_ARG_INT),
			uint8(C.CVM_ARG_FLOAT), uint8(C.CVM_ARG_STR), uint8(C.CVM_ARG_BYTES):
		case uint8(C.CVM_ARG_GO_PROXY):
			proxyIDs[i] = uint64(descs[i].raw)
			hasProxy = true
		case uint8(C.CVM_ARG_FALLBACK):
			// Repeated calls with the same CVM instance/type (e.g. a cached
			// descriptor receiver) reuse the stable Go mirror or wrapper.
			gv, ok := v.lookupGoValCache(C.CvmValue(descs[i].raw))
			if !ok {
				return false
			}
			cached[i] = gv
		default:
			return false
		}
	}
	var proxyVals [8]val.Value
	if hasProxy {
		v.handleMu.Lock()
		for i := range argc {
			if uint8(descs[i].kind) != uint8(C.CVM_ARG_GO_PROXY) {
				continue
			}
			pv, _, _, ok := v.lookupGoValHandleLocked(proxyIDs[i])
			if !ok {
				v.handleMu.Unlock()
				return false
			}
			proxyVals[i] = pv
		}
		v.handleMu.Unlock()
	}
	for i := range argc {
		switch uint8(descs[i].kind) {
		case uint8(C.CVM_ARG_GO_PROXY):
			out[i] = proxyVals[i]
		case uint8(C.CVM_ARG_FALLBACK):
			out[i] = cached[i]
		default:
			out[i] = v.cvmArgDescToGoVal(&descs[i], nil)
		}
	}
	return true
}

//export cvmInvokeGoProxyOp
func cvmInvokeGoProxyOp(vmID C.uint64_t, handleID C.uint64_t, op C.uint8_t,
	subOp C.uint8_t, arg1 C.CvmValue, arg2 C.CvmValue,
	argsDesc *C.CvmArgDesc, args *C.CvmValue, argc C.uint32_t,
	kwargs *C.CvmDict, outRes *C.CvmValue) C.int {

	vmRegMu.RLock()
	v := vmReg[uint64(vmID)]
	vmRegMu.RUnlock()
	if v == nil {
		return -1
	}

	pv, modName, symName, ok := v.lookupGoValHandle(uint64(handleID))
	if !ok {
		setCvmException(v.cvm, "RuntimeError", "stale or invalid Go proxy handle")
		return -1
	}

	var t0 time.Time
	if cgoStatsEnabled {
		t0 = time.Now()
	}

	_, ctx := v.ensureGoHost()
	v.ensureSysGoExtras()

	// Save outer Go ctx exception state in case of nested Go -> C -> Go re-entrancy.
	savedExc := ctx.ActiveException
	if ctx.HasException() {
		ctx.ClearException()
	}
	var rc C.int

	switch uint8(op) {
	case C.CVM_PROXY_GETATTR:
		attrName := v.cvmValToGo(arg1).(string)
		goSyncMark := len(v.pendingGoToCvmSyncs)
		res := val.GetAttrCtx(ctx, pv, val.InternString(attrName))
		if len(v.pendingGoToCvmSyncs) > goSyncMark {
			tail := append([]mutContainerSync(nil), v.pendingGoToCvmSyncs[goSyncMark:]...)
			v.pendingGoToCvmSyncs = v.pendingGoToCvmSyncs[:goSyncMark]
			v.flushMutSyncs(tail)
			for _, s := range tail {
				C.cvm_decref(v.cvm, s.cvmVal)
			}
		}
		if ctx.HasException() {
			if attrName == "__getitem__" {
				ctx.ClearException()
				target := pv
				res = val.NewBuiltinFuncVal("__getitem__", func(c *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
					if len(args) != 1 {
						val.RaiseTypeError(c, "__getitem__() takes exactly one argument")
						return val.NoneVal()
					}
					return val.GetItemCtx(c, target, args[0])
				})
			} else if attrName == "__contains__" {
				ctx.ClearException()
				target := pv
				res = val.NewBuiltinFuncVal("__contains__", func(c *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
					if len(args) != 1 {
						val.RaiseTypeError(c, "__contains__() takes exactly one argument")
						return val.NoneVal()
					}
					return val.InCtx(c, args[0], target)
				})
			} else if attrName == "__name__" && pv.Kind() == val.KindBuiltinFunc {
				ctx.ClearException()
				res = val.InternString(pv.AsBuiltinFunc().Name)
			} else if attrName == "__doc__" && pv.Kind() == val.KindBuiltinFunc {
				ctx.ClearException()
				res = val.NoneVal()
			} else {
				propagateGoCtxExcToCvm(v.cvm, ctx)
				rc = -1
				goto done
			}
		}
		childSym := attrName
		if symName != "" && symName != modName {
			childSym = symName + "." + attrName
		}
		if attrName == "__dict__" && res.IsDict() {
			*outRes = v.WrapGoValue(res, modName, childSym)
		} else {
			*outRes = v.goValToCvm(res, modName, childSym)
		}
		rc = 0
		goto done

	case C.CVM_PROXY_SETATTR:
		attrName := v.cvmValToGo(arg1).(string)
		gval := v.cvmValToGoVal(arg2, nil)
		val.SetAttrCtx(ctx, pv, val.InternString(attrName), gval)
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		*outRes = C.cvm_val_none()
		rc = 0
		goto done

	case C.CVM_PROXY_DELATTR:
		attrName := v.cvmValToGo(arg1).(string)
		val.DelAttrCtx(ctx, pv, val.InternString(attrName))
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		*outRes = C.cvm_val_none()
		rc = 0
		goto done

	case C.CVM_PROXY_CALL:
		// Native subclass calling GoBase.__new__(cls, ...) where GoBase inherits object.__new__:
		// allocate a CVM instance of cls directly (cvm_type_call_direct attaches base_val).
		if pv.IsBuiltinFunc() && pv.AsBuiltinFunc().Name == "object.__new__" && argc >= 1 {
			arg0 := C.cvm_arg_at(args, 0)
			if int(C.cvm_val_kind_go(arg0)) == int(C.CVM_OBJ_TYPE) {
				inst := C.cvm_instance_new_from_type(v.cvm, arg0)
				if C.cvm_vm_has_exc(v.cvm) != 0 {
					rc = -1
					goto done
				}
				*outRes = inst
				rc = 0
				goto done
			}
		}
		// Fast path: _weakref.proxy(cvm_obj) returns a transparent reference to the CVM object.
		if (modName == "_weakref" || modName == "weakref") && symName == "proxy" && argc >= 1 && kwargs == nil {
			arg0 := C.cvm_arg_at(args, 0)
			C.cvm_incref(arg0)
			*outRes = arg0
			rc = 0
			goto done
		}
		// ContextVar values must preserve CVM object identity and mutation
		// semantics across the Go context store; wrap CVM values in owned
		// reference wrappers instead of snapshotting them through the bridge.
		if modName == "_contextvars" {
			if pv.IsType() && pv.AsType().Name == "ContextVar" && kwargs != nil {
				var syncs []mutContainerSync
				npos := int(argc)
				kwVal := C.cvm_dict_as_val(kwargs)
				capN := uint32(C.cvm_dict_cap(kwVal))
				kwNames := make([]val.Value, 0, capN)
				kwVals := make([]val.Value, 0, capN)
				for i := range capN {
					var ck, cv C.CvmValue
					if C.cvm_dict_entry_at(kwVal, C.uint32_t(i), &ck, &cv) != 0 {
						name := v.cvmValToGo(ck).(string)
						kwNames = append(kwNames, val.InternString(name))
						if name == "default" {
							kwVals = append(kwVals, v.makeCtxRefValue(cv))
						} else {
							kwVals = append(kwVals, v.cvmValToGoVal(cv, &syncs))
						}
					}
				}
				goArgs := make([]val.Value, npos+len(kwVals))
				for i := range npos {
					goArgs[i] = v.cvmValToGoVal(C.cvm_arg_at(args, C.uint32_t(i)), &syncs)
				}
				copy(goArgs[npos:], kwVals)
				res := ctx.Call(pv, goArgs, kwNames)
				v.flushMutSyncs(syncs)
				if ctx.HasException() {
					propagateGoCtxExcToCvm(v.cvm, ctx)
					rc = -1
					goto done
				}
				*outRes = v.goValToCvmWithSyncs(res, modName, symName, syncs)
				rc = 0
				goto done
			}
			if pv.IsBoundMethod() && kwargs == nil {
				bm := pv.AsBoundMethod()
				bt := bm.Self.Type()
				if bt != nil && bm.Func.IsBuiltinFunc() {
					fnName := bm.Func.AsBuiltinFunc().Name
					if bt.Name == "ContextVar" && fnName == "set" && argc == 1 {
						raw := C.cvm_arg_at(args, 0)
						refVal := v.makeCtxRefValue(raw)
						res := bm.Func.AsBuiltinFunc().Fn(ctx, bm.Func, []val.Value{bm.Self, refVal}, nil)
						if ctx.HasException() {
							propagateGoCtxExcToCvm(v.cvm, ctx)
							rc = -1
							goto done
						}
						*outRes = v.goValToCvm(res, modName, symName)
						rc = 0
						goto done
					}
					if bt.Name == "ContextVar" && fnName == "get" && argc <= 1 {
						callArgs := []val.Value{bm.Self}
						if argc == 1 {
							callArgs = append(callArgs, v.makeCtxRefValue(C.cvm_arg_at(args, 0)))
						}
						res := bm.Func.AsBuiltinFunc().Fn(ctx, bm.Func, callArgs, nil)
						if ctx.HasException() {
							propagateGoCtxExcToCvm(v.cvm, ctx)
							rc = -1
							goto done
						}
						*outRes = v.goValToCvm(res, modName, symName)
						rc = 0
						goto done
					}
					if bt.Name == "Context" && fnName == "get" && argc >= 1 && argc <= 2 {
						var syncs []mutContainerSync
						varGo := v.cvmValToGoVal(C.cvm_arg_at(args, 0), &syncs)
						callArgs := []val.Value{bm.Self, varGo}
						if argc == 2 {
							callArgs = append(callArgs, v.makeCtxRefValue(C.cvm_arg_at(args, 1)))
						}
						res := bm.Func.AsBuiltinFunc().Fn(ctx, bm.Func, callArgs, nil)
						v.flushMutSyncs(syncs)
						if ctx.HasException() {
							propagateGoCtxExcToCvm(v.cvm, ctx)
							rc = -1
							goto done
						}
						*outRes = v.goValToCvmWithSyncs(res, modName, symName, syncs)
						rc = 0
						goto done
					}
				}
			}
		}
		if kwargs == nil && argc <= 8 {
			var fastArgs [8]val.Value
			if v.cvmProxyCallArgsFast(argsDesc, int(argc), &fastArgs) {
				goSyncMark := len(v.pendingGoToCvmSyncs)
				res := ctx.Call(pv, fastArgs[:int(argc)], nil)
				if len(v.pendingGoToCvmSyncs) > goSyncMark {
					tail := append([]mutContainerSync(nil), v.pendingGoToCvmSyncs[goSyncMark:]...)
					v.pendingGoToCvmSyncs = v.pendingGoToCvmSyncs[:goSyncMark]
					v.flushMutSyncs(tail)
					for _, s := range tail {
						C.cvm_decref(v.cvm, s.cvmVal)
					}
				}
				if ctx.HasException() {
					propagateGoCtxExcToCvm(v.cvm, ctx)
					rc = -1
					goto done
				}
				*outRes = v.goValToCvmWithSyncs(res, modName, symName, nil)
				rc = 0
				goto done
			}
		}
		var syncs []mutContainerSync
		npos := int(argc)
		var kwNames []val.Value
		var kwVals []val.Value
		if kwargs != nil {
			kwVal := C.cvm_dict_as_val(kwargs)
			capN := uint32(C.cvm_dict_cap(kwVal))
			for i := range capN {
				var ck, cv C.CvmValue
				if C.cvm_dict_entry_at(kwVal, C.uint32_t(i), &ck, &cv) != 0 {
					kwNames = append(kwNames, val.InternString(v.cvmValToGo(ck).(string)))
					kwVals = append(kwVals, v.cvmValToGoVal(cv, &syncs))
				}
			}
		}
		var stackArgs [8]val.Value
		totalArgs := npos + len(kwVals)
		var goArgs []val.Value
		if totalArgs <= len(stackArgs) {
			goArgs = stackArgs[:totalArgs]
		} else {
			goArgs = make([]val.Value, totalArgs)
		}
		isOsMod := modName == "os" || modName == "posix" || modName == "nt" || modName == "posixpath" || strings.HasPrefix(modName, "os.") ||
			((modName == "builtins" || modName == "io") && symName == "open")
		nestedFspath := modName == "_posixsubprocess" && symName == "fork_exec"
		var descs []C.CvmArgDesc
		if npos > 0 {
			descs = unsafe.Slice((*C.CvmArgDesc)(unsafe.Pointer(argsDesc)), npos)
		}
		for i := range npos {
			d := &descs[i]
			if uint8(d.kind) == uint8(C.CVM_ARG_FALLBACK) {
				rawArg := C.CvmValue(d.raw)
				if nestedFspath {
					goArgs[i] = v.cvmValToGoValFspath(rawArg, &syncs)
					continue
				}
				if isOsMod && int(C.cvm_val_kind_go(rawArg)) == int(C.CVM_OBJ_INSTANCE) {
					if fsv, ok := v.tryFspathConvert(rawArg); ok {
						goArgs[i] = fsv
						continue
					}
				}
			}
			goArgs[i] = v.cvmArgDescToGoVal(d, &syncs)
		}
		copy(goArgs[npos:], kwVals)

		goSyncMark := len(v.pendingGoToCvmSyncs)
		res := ctx.Call(pv, goArgs, kwNames)
		if len(syncs) > 0 {
			v.flushMutSyncs(syncs)
		}
		if len(v.pendingGoToCvmSyncs) > goSyncMark {
			tail := append([]mutContainerSync(nil), v.pendingGoToCvmSyncs[goSyncMark:]...)
			v.pendingGoToCvmSyncs = v.pendingGoToCvmSyncs[:goSyncMark]
			v.flushMutSyncs(tail)
			for _, s := range tail {
				C.cvm_decref(v.cvm, s.cvmVal)
			}
		}
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		*outRes = v.goValToCvmWithSyncs(res, modName, symName, syncs)
		rc = 0
		goto done

	case C.CVM_PROXY_ITER:
		if pv.IsIter() {
			*outRes = v.WrapGoValue(pv, modName, symName)
			rc = 0
			goto done
		}
		if tp := pv.Type(); tp != nil && tp.Slots.TpIter != nil {
			it := tp.Slots.TpIter(ctx, pv)
			if ctx.HasException() {
				propagateGoCtxExcToCvm(v.cvm, ctx)
				rc = -1
				goto done
			}
			*outRes = v.WrapGoValue(it, modName, symName)
			rc = 0
			goto done
		}
		if iterFn, ok := val.LookupAttrOptional(ctx, pv, val.InternString("__iter__")); ok && !ctx.HasException() {
			it := ctx.Call(iterFn, nil, nil)
			if ctx.HasException() {
				propagateGoCtxExcToCvm(v.cvm, ctx)
				rc = -1
				goto done
			}
			*outRes = v.WrapGoValue(it, modName, symName)
			rc = 0
			goto done
		}
		ctx.ClearException()
		it := val.NewSeqIter(ctx, pv)
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		*outRes = v.WrapGoValue(it, modName, symName)
		rc = 0
		goto done

	case C.CVM_PROXY_ITERNEXT:
		if pv.IsIter() {
			item, ok := pv.AsIter().Next()
			if ctx.HasException() {
				if val.IsInstance(ctx.ActiveException, val.StopIterationType) {
					ctx.ClearException()
					rc = 1
					goto done
				}
				propagateGoCtxExcToCvm(v.cvm, ctx)
				rc = -1
				goto done
			}
			if !ok {
				rc = 1
				goto done
			}
			*outRes = v.goValToCvm(item, modName, symName)
			rc = 0
			goto done
		}
		if tp := pv.Type(); tp != nil && tp.Slots.TpIterNext != nil {
			item, status := tp.Slots.TpIterNext(ctx, pv)
			if status == val.IterExhausted {
				rc = 1
				goto done
			}
			if status == val.IterError || ctx.HasException() {
				if ctx.HasException() && val.IsInstance(ctx.ActiveException, val.StopIterationType) {
					ctx.ClearException()
					rc = 1
					goto done
				}
				propagateGoCtxExcToCvm(v.cvm, ctx)
				rc = -1
				goto done
			}
			*outRes = v.goValToCvm(item, modName, symName)
			rc = 0
			goto done
		}
		if nextFn, ok := val.LookupAttrOptional(ctx, pv, val.InternString("__next__")); ok && !ctx.HasException() {
			item := ctx.Call(nextFn, nil, nil)
			if ctx.HasException() {
				if val.IsInstance(ctx.ActiveException, val.StopIterationType) {
					ctx.ClearException()
					rc = 1
					goto done
				}
				propagateGoCtxExcToCvm(v.cvm, ctx)
				rc = -1
				goto done
			}
			*outRes = v.goValToCvm(item, modName, symName)
			rc = 0
			goto done
		}
		ctx.ClearException()
		setCvmException(v.cvm, "TypeError", "object is not an iterator")
		rc = -1
		goto done

	case C.CVM_PROXY_GETITEM:
		var key val.Value
		if argc >= 1 && argsDesc != nil {
			descs := unsafe.Slice((*C.CvmArgDesc)(unsafe.Pointer(argsDesc)), 1)
			key = v.cvmArgDescToGoVal(&descs[0], nil)
		} else {
			key = v.cvmValToGoVal(arg1, nil)
		}
		var res val.Value
		if !pv.IsType() {
			if tp := pv.Type(); tp != nil && tp.Native != nil && tp.Native.CMpSubscript != nil {
				res = capi.DirectMpSubscript(ctx, tp.Native.CMpSubscript, pv, key)
				if ctx.HasException() {
					propagateGoCtxExcToCvm(v.cvm, ctx)
					rc = -1
					goto done
				}
				*outRes = v.goValToCvm(res, modName, symName)
				rc = 0
				goto done
			}
		}
		if pv.IsType() {
			if cg, _, ok := pv.AsType().LookupMRO(val.InternString("__class_getitem__")); ok {
				if cg.Kind() == val.KindClassMethod {
					res = ctx.Call(cg.AsClassMethod().Callable, []val.Value{pv, key}, nil)
				} else {
					res = ctx.Call(cg, []val.Value{pv, key}, nil)
				}
			} else {
				res = val.GetItemCtx(ctx, pv, key)
			}
		} else {
			res = val.GetItemCtx(ctx, pv, key)
		}
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		*outRes = v.goValToCvm(res, modName, symName)
		rc = 0
		goto done

	case C.CVM_PROXY_SETITEM:
		var key, gv val.Value
		if argc >= 2 && argsDesc != nil {
			descs := unsafe.Slice((*C.CvmArgDesc)(unsafe.Pointer(argsDesc)), 2)
			key = v.cvmArgDescToGoVal(&descs[0], nil)
			gv = v.cvmArgDescToGoVal(&descs[1], nil)
		} else {
			key = v.cvmValToGoVal(arg1, nil)
			gv = v.cvmValToGoVal(arg2, nil)
		}
		if !pv.IsType() {
			if tp := pv.Type(); tp != nil && tp.Native != nil && tp.Native.CMpAssSubscript != nil {
				capi.DirectMpAssSubscript(ctx, tp.Native.CMpAssSubscript, pv, key, gv, false)
				if ctx.HasException() {
					propagateGoCtxExcToCvm(v.cvm, ctx)
					rc = -1
					goto done
				}
				*outRes = C.cvm_val_none()
				rc = 0
				goto done
			}
		}
		val.SetItemCtx(ctx, pv, key, gv)
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		*outRes = C.cvm_val_none()
		rc = 0
		goto done

	case C.CVM_PROXY_DELITEM:
		key := v.cvmValToGoVal(arg1, nil)
		delFn, ok := val.LookupAttrOptional(ctx, pv, val.InternString("__delitem__"))
		if !ok || ctx.HasException() {
			ctx.ClearException()
			setCvmException(v.cvm, "TypeError", "object does not support item deletion")
			rc = -1
			goto done
		}
		ctx.Call(delFn, []val.Value{key}, nil)
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		*outRes = C.cvm_val_none()
		rc = 0
		goto done

	case C.CVM_PROXY_LEN:
		if !pv.IsType() {
			if tp := pv.Type(); tp != nil && tp.Native != nil && tp.Native.CMpLength != nil {
				n := capi.DirectMpLength(ctx, tp.Native.CMpLength, pv)
				if ctx.HasException() {
					propagateGoCtxExcToCvm(v.cvm, ctx)
					rc = -1
					goto done
				}
				*outRes = C.cvm_int_from_i64(v.cvm, C.int64_t(n))
				rc = 0
				goto done
			}
		}
		res := val.BuiltinLen(ctx, val.NoneVal(), []val.Value{pv}, nil)
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		*outRes = v.goValToCvm(res, modName, symName)
		rc = 0
		goto done

	case C.CVM_PROXY_TOBYTES:
		if pv.IsMemoryView() {
			data, err := pv.AsMemoryView().ContiguousBytes(false)
			if err != nil {
				setCvmException(v.cvm, "BufferError", err.Error())
				rc = -1
				goto done
			}
			*outRes = v.goValToCvm(val.NewBytesVal(data), modName, symName)
			rc = 0
			goto done
		}
		if pv.IsBytes() || pv.IsByteArray() {
			*outRes = v.goValToCvm(pv, modName, symName)
			rc = 0
			goto done
		}
		rc = 1
		goto done

	case C.CVM_PROXY_CALLABLE:
		if val.IsCallable(pv) {
			*outRes = C.cvm_val_true()
		} else {
			*outRes = C.cvm_val_false()
		}
		rc = 0
		goto done

	case C.CVM_PROXY_MEMORYVIEW:
		var mv val.Value
		var mvErr string
		func() {
			defer func() {
				if r := recover(); r != nil {
					mvErr = fmt.Sprint(r)
				}
			}()
			mv = val.NewMemoryViewVal(pv)
		}()
		if mvErr != "" {
			excType := "TypeError"
			msg := mvErr
			if strings.HasPrefix(mvErr, "BufferError: ") {
				excType = "BufferError"
				msg = strings.TrimPrefix(mvErr, "BufferError: ")
			} else if strings.HasPrefix(mvErr, "TypeError: ") {
				msg = strings.TrimPrefix(mvErr, "TypeError: ")
			}
			setCvmException(v.cvm, excType, msg)
			rc = -1
			goto done
		}
		*outRes = v.goValToCvm(mv, modName, symName)
		rc = 0
		goto done

	case C.CVM_PROXY_BOOL:
		b := pv.IsTruthyCtx(ctx)
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		if b {
			*outRes = C.cvm_val_true()
		} else {
			*outRes = C.cvm_val_false()
		}
		rc = 0
		goto done

	case C.CVM_PROXY_RICHCMP:
		cmpOp := uint8(subOp) & 0x7F
		reversed := (uint8(subOp) & 0x80) != 0
		other := v.cvmValToGoVal(arg1, nil)
		// Weakref equality by CVM-side referent (see PROXY_HASH note).
		if pv.Kind() == val.KindWeakRef && other.Kind() == val.KindWeakRef &&
			(cmpOp == 2 || cmpOp == 3) { // CVM_CMP_EQ / CVM_CMP_NE
			ra := ctx.Call(pv, nil, nil)
			if ctx.HasException() {
				propagateGoCtxExcToCvm(v.cvm, ctx)
				rc = -1
				goto done
			}
			rb := ctx.Call(other, nil, nil)
			if ctx.HasException() {
				propagateGoCtxExcToCvm(v.cvm, ctx)
				rc = -1
				goto done
			}
			eq := false
			if ra.IsNone() && rb.IsNone() {
				eq = true
			} else if !ra.IsNone() && !rb.IsNone() {
				ca := v.goValToCvm(ra, "", "")
				cb := v.goValToCvm(rb, "", "")
				eq = bool(C.cvm_val_equal_vm(v.cvm, ca, cb))
				C.cvm_decref(v.cvm, ca)
				C.cvm_decref(v.cvm, cb)
				if C.cvm_vm_has_exc(v.cvm) != 0 {
					C.cvm_clear_exception(v.cvm)
				}
			}
			if cmpOp == 3 { // NE
				eq = !eq
			}
			if eq {
				*outRes = C.cvm_val_true()
			} else {
				*outRes = C.cvm_val_false()
			}
			rc = 0
			goto done
		}
		a, b := pv, other
		if reversed {
			a, b = other, pv
		}
		res := val.RichCompare(ctx, a, b, cmpOp)
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		if res.Kind() == val.KindNotImplemented {
			rc = 1
			goto done
		}
		*outRes = v.goValToCvm(res, modName, symName)
		rc = 0
		goto done

	case C.CVM_PROXY_REPR:
		s := val.PyRepr(ctx, pv)
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		*outRes = v.newCvmString(s)
		rc = 0
		goto done

	case C.CVM_PROXY_STR:
		s := val.PyStr(ctx, pv)
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		*outRes = v.newCvmString(s)
		rc = 0
		goto done

	case C.CVM_PROXY_CONTAINS:
		item := v.cvmValToGoVal(arg1, nil)
		res := val.InCtx(ctx, item, pv)
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		if res.IsTruthy() {
			*outRes = C.cvm_val_true()
		} else {
			*outRes = C.cvm_val_false()
		}
		rc = 0
		goto done

	case C.CVM_PROXY_ISINSTANCE:
		var matched bool
		if subOp == 0 {
			// pv is the class (cls), arg1 is obj
			if pv.Kind() == val.KindType {
				// Type-only resolution first: converting obj's contents
				// recurses forever on cyclic containers.
				if gt := v.goTypeOfCvmValue(arg1); gt != nil {
					matched = val.IsSubclass(gt, pv.AsType())
				} else {
					obj := v.cvmValToGoVal(arg1, nil)
					matched = val.IsInstance(obj, pv.AsType())
				}
			} else {
				setCvmException(v.cvm, "TypeError", "isinstance() arg 2 must be a type or tuple of types")
				rc = -1
				goto done
			}
		} else {
			// pv is obj, arg1 is CvmType
			if gt := goTypeForCvmType(v.cvm, arg1); gt != nil {
				matched = val.IsInstance(pv, gt)
			} else if mt := v.mirrorGoTypeForCvmType(arg1); mt != nil {
				// The CVM class has a Go mirror type: a Go value whose type
				// is that mirror (or a subclass of it) is an instance; also
				// check native IO bases (e.g. TextIOWrapper -> TextIOBase).
				matched = val.IsInstance(pv, mt) || goNativeIOMatch(v.cvm, pv, arg1)
			} else {
				matched = goNativeIOMatch(v.cvm, pv, arg1)
			}
		}
		if matched {
			*outRes = C.cvm_val_true()
		} else {
			*outRes = C.cvm_val_false()
		}
		rc = 0
		goto done

	case C.CVM_PROXY_ISSUBCLASS:
		// pv is the subclass candidate (a Go type), arg1 is the target type
		// (native C type or another proxy type).
		var matched bool
		if pv.Kind() == val.KindType {
			cand := pv.AsType()
			if int(C.cvm_val_kind_go(arg1)) == int(C.CVM_OBJ_GO_PROXY) {
				other := v.cvmValToGoVal(arg1, nil)
				if other.Kind() == val.KindType {
					matched = val.IsSubclass(cand, other.AsType())
				}
			} else if gt := goTypeForCvmType(v.cvm, arg1); gt != nil {
				matched = val.IsSubclass(cand, gt)
			} else {
				matched = goNativeIOMatch(v.cvm, pv, arg1)
			}
		}
		if matched {
			*outRes = C.cvm_val_true()
		} else {
			*outRes = C.cvm_val_false()
		}
		rc = 0
		goto done

	case C.CVM_PROXY_NEW_INSTANCE:
		if pv.Kind() != val.KindType {
			setCvmException(v.cvm, "TypeError", "new_instance target is not a type")
			rc = -1
			goto done
		}
		tp := pv.AsType()
		var inst val.Value
		newFn, _, ok := tp.LookupMRO(val.DunderNew)
		if !ok || newFn.HeaderPtr() == val.ObjectNewBuiltin.HeaderPtr() {
			// Object-default __new__: plain-instance Go types (custom-struct
			// types define their own __new__ and never reach here). Create
			// the counterpart directly so delegated __init__/methods and
			// property state (e.g. io.IOBase.closed) behave correctly.
			inst = val.NewInstanceOfType(tp)
			*outRes = v.WrapGoValue(inst, modName, symName)
			rc = 0
			goto done
		}
		inst = ctx.Call(newFn, []val.Value{val.TypeVal(tp)}, nil)
		if ctx.HasException() {
			ctx.ClearException()
			rc = -1
			goto done
		}
		*outRes = v.WrapGoValue(inst, modName, symName)
		rc = 0
		goto done

	case C.CVM_PROXY_HASH:
		// Weakrefs: Go-host counterparts of the referent are duplicated per
		// bridge conversion, so Go identity hashes differ between two refs
		// to the same CVM object. Hash by the CVM-side referent instead.
		if pv.Kind() == val.KindWeakRef {
			ref := ctx.Call(pv, nil, nil)
			if ctx.HasException() {
				propagateGoCtxExcToCvm(v.cvm, ctx)
				rc = -1
				goto done
			}
			if ref.IsNone() {
				*outRes = C.cvm_int_from_i64(v.cvm, C.int64_t(int32(0x4e6f6e65)))
				rc = 0
				goto done
			}
			cref := v.goValToCvm(ref, "", "")
			h := C.cvm_val_hash_vm(v.cvm, cref)
			if C.cvm_vm_has_exc(v.cvm) != 0 {
				C.cvm_clear_exception(v.cvm)
				h = C.cvm_val_hash(cref)
			}
			C.cvm_decref(v.cvm, cref)
			*outRes = C.cvm_int_from_i64(v.cvm, C.int64_t(int32(h)))
			rc = 0
			goto done
		}
		if tp := pv.Type(); tp != nil {
			if hfn, _, ok := tp.LookupMRO(val.InternString("__hash__")); ok {
				if hfn.IsNone() {
					setCvmException(v.cvm, "TypeError", "unhashable type: '"+tp.Name+"'")
					rc = -1
					goto done
				}
				hres := ctx.Invoke1(hfn, pv)
				if ctx.HasException() {
					propagateGoCtxExcToCvm(v.cvm, ctx)
					rc = -1
					goto done
				}
				if hres.Kind() == val.KindInt64 {
					*outRes = C.cvm_int_from_i64(v.cvm, C.int64_t(hres.AsInt64()))
					rc = 0
					goto done
				}
			}
		}
		h, exc, ok := val.TryHashValue(ctx, pv)
		if !ok || ctx.HasException() {
			if ctx.HasException() {
				propagateGoCtxExcToCvm(v.cvm, ctx)
			} else if !exc.IsNone() && exc.HeaderPtr() != nil {
				ctx.ActiveException = exc
				propagateGoCtxExcToCvm(v.cvm, ctx)
			} else {
				setCvmException(v.cvm, "TypeError", "unhashable type")
			}
			rc = -1
			goto done
		}
		*outRes = C.cvm_int_from_i64(v.cvm, C.int64_t(int32(h)))
		rc = 0
		goto done

	case C.CVM_PROXY_BINARY_OP:
		binOp := uint8(subOp) & 0x7F
		reversed := (uint8(subOp) & 0x80) != 0
		other := v.cvmValToGoVal(arg1, nil)
		a, b := pv, other
		if reversed {
			a, b = other, pv
		}
		var res val.Value
		switch binOp {
		case C.CVM_OP_BINARY_ADD:
			res = val.AddCtx(ctx, a, b)
		case C.CVM_OP_BINARY_SUB:
			res = val.SubCtx(ctx, a, b)
		case C.CVM_OP_BINARY_MUL:
			res = val.MulCtx(ctx, a, b)
		case C.CVM_OP_BINARY_TRUE_DIV:
			res = val.TrueDivCtx(ctx, a, b)
		case C.CVM_OP_BINARY_FLOOR_DIV:
			res = val.FloorDivCtx(ctx, a, b)
		case C.CVM_OP_BINARY_MOD:
			res = val.ModCtx(ctx, a, b)
		case C.CVM_OP_BINARY_POW:
			res = val.PowCtx(ctx, a, b)
		case C.CVM_OP_BINARY_MATMUL:
			res = val.MatMul(ctx, a, b)
		case C.CVM_OP_BINARY_AND:
			res = val.BitAnd(ctx, a, b)
		case C.CVM_OP_BINARY_OR:
			res = val.BitOr(ctx, a, b)
		case C.CVM_OP_BINARY_XOR:
			res = val.BitXor(ctx, a, b)
		case C.CVM_OP_BINARY_LSHIFT:
			res = val.LShift(ctx, a, b)
		case C.CVM_OP_BINARY_RSHIFT:
			res = val.RShift(ctx, a, b)
		default:
			rc = 1
			goto done
		}
		if ctx.HasException() {
			propagateGoCtxExcToCvm(v.cvm, ctx)
			rc = -1
			goto done
		}
		if res.Kind() == val.KindNotImplemented {
			rc = 1
			goto done
		}
		*outRes = v.goValToCvm(res, modName, symName)
		rc = 0
		goto done

	default:
		setCvmException(v.cvm, "RuntimeError", "unknown Go proxy operation")
		rc = -1
		goto done
	}
done:
	if !ctx.HasException() && !savedExc.IsNone() && savedExc.HeaderPtr() != nil {
		ctx.ActiveException = savedExc
	}
	if cgoStatsEnabled {
		v.cgoStats.record(modName, symName, proxyOpName(uint8(op)), time.Since(t0))
	}
	return rc
}

func (v *VM) gilLookupVM(vmID C.uint64_t) *VM {
	vmRegMu.RLock()
	res := vmReg[uint64(vmID)]
	vmRegMu.RUnlock()
	return res
}

func (v *VM) gilSaveAndUnlock() *cvmThread {
	cur := v.activeThread
	if cur != nil && v.cvm != nil {
		C.cvm_thread_state_save(v.cvm, cur.state)
		if v.goCtx != nil {
			cur.goExcSave = v.goCtx.ActiveException
			v.goCtx.ActiveException = val.NoneVal()
		}
	}
	v.activeThread = nil
	v.gilMu.Unlock()
	return cur
}

func (v *VM) gilLockAndRestore(cur *cvmThread) bool {
	v.gilMu.Lock()
	if cur != nil && v.cvm != nil {
		C.cvm_thread_state_restore(v.cvm, cur.state)
		if v.goCtx != nil {
			v.goCtx.ActiveException = cur.goExcSave
		}
	}
	v.activeThread = cur
	return !v.vmClosed
}

//export cvmGoThreadYield
func cvmGoThreadYield(vmID C.uint64_t) {
	v := (*VM)(nil).gilLookupVM(vmID)
	if v == nil || v.vmClosed || v.waitersCount == 0 {
		return
	}
	cur := v.gilSaveAndUnlock()
	runtime.Gosched()
	v.gilLockAndRestore(cur)
}

//export cvmGoThreadSleep
func cvmGoThreadSleep(vmID C.uint64_t, secs C.double) C.int {
	v := (*VM)(nil).gilLookupVM(vmID)
	if v == nil {
		return -1
	}
	if v.vmClosed {
		return -1
	}
	d := time.Duration(float64(secs) * float64(time.Second))
	shutdown := v.shutdownCh
	cur := v.gilSaveAndUnlock()
	if d > 0 {
		timer := time.NewTimer(d)
		select {
		case <-timer.C:
		case <-shutdown:
			timer.Stop()
		}
	}
	ok := v.gilLockAndRestore(cur)
	if !ok {
		return -1
	}
	return 0
}

//export cvmGoThreadLockOp
func cvmGoThreadLockOp(vmID C.uint64_t, lockKey C.uint64_t, op C.uint8_t,
	blocking C.uint8_t, timeout C.double, outVal *C.int64_t) C.int {
	v := (*VM)(nil).gilLookupVM(vmID)
	if v == nil || v.vmClosed {
		return -1
	}
	key := uint64(lockKey)
	lk := v.cvmLocks[key]
	if lk == nil {
		lk = &cvmLockEntry{}
		v.cvmLocks[key] = lk
	}
	curIdent := uint64(1)
	if v.activeThread != nil {
		curIdent = v.activeThread.ident
	}
	var deadline time.Time
	hasTimeout := float64(timeout) >= 0.0
	if hasTimeout {
		deadline = time.Now().Add(time.Duration(float64(timeout) * float64(time.Second)))
	}

	switch uint8(op) {
	case 0: // Lock.acquire
		for lk.locked {
			if blocking == 0 {
				return 0
			}
			var rem time.Duration
			if hasTimeout {
				rem = time.Until(deadline)
				if rem <= 0 {
					return 0
				}
			}
			if lk.waitCh == nil {
				lk.waitCh = make(chan struct{})
			}
			ch := lk.waitCh
			shutdown := v.shutdownCh
			cur := v.gilSaveAndUnlock()
			if hasTimeout {
				timer := time.NewTimer(rem)
				select {
				case <-ch:
					timer.Stop()
				case <-timer.C:
				case <-shutdown:
					timer.Stop()
				}
			} else {
				select {
				case <-ch:
				case <-shutdown:
				}
			}
			if !v.gilLockAndRestore(cur) {
				return -1
			}
			lk = v.cvmLocks[key]
			if lk == nil {
				lk = &cvmLockEntry{}
				v.cvmLocks[key] = lk
			}
		}
		lk.locked = true
		lk.owner = curIdent
		lk.count = 1
		if outVal != nil {
			*outVal = 1
		}
		return 1

	case 1: // Lock.release
		if !lk.locked {
			return -1
		}
		lk.locked = false
		lk.owner = 0
		lk.count = 0
		if lk.waitCh != nil {
			close(lk.waitCh)
			lk.waitCh = nil
		}
		return 0

	case 3: // RLock.acquire
		for lk.locked && lk.owner != curIdent {
			if blocking == 0 {
				return 0
			}
			var rem time.Duration
			if hasTimeout {
				rem = time.Until(deadline)
				if rem <= 0 {
					return 0
				}
			}
			if lk.waitCh == nil {
				lk.waitCh = make(chan struct{})
			}
			ch := lk.waitCh
			shutdown := v.shutdownCh
			cur := v.gilSaveAndUnlock()
			if hasTimeout {
				timer := time.NewTimer(rem)
				select {
				case <-ch:
					timer.Stop()
				case <-timer.C:
				case <-shutdown:
					timer.Stop()
				}
			} else {
				select {
				case <-ch:
				case <-shutdown:
				}
			}
			if !v.gilLockAndRestore(cur) {
				return -1
			}
			lk = v.cvmLocks[key]
			if lk == nil {
				lk = &cvmLockEntry{}
				v.cvmLocks[key] = lk
			}
		}
		lk.locked = true
		lk.owner = curIdent
		lk.count++
		if outVal != nil {
			*outVal = C.int64_t(lk.count)
		}
		return 1

	case 4: // RLock.release
		if !lk.locked || lk.owner != curIdent || lk.count <= 0 {
			return -1
		}
		lk.count--
		if outVal != nil {
			*outVal = C.int64_t(lk.count)
		}
		if lk.count == 0 {
			lk.locked = false
			lk.owner = 0
			if lk.waitCh != nil {
				close(lk.waitCh)
				lk.waitCh = nil
			}
		}
		return 0

	case 5: // RLock._release_save
		if !lk.locked || lk.owner != curIdent || lk.count <= 0 {
			return -1
		}
		if outVal != nil {
			*outVal = C.int64_t(lk.count)
		}
		lk.count = 0
		lk.locked = false
		lk.owner = 0
		if lk.waitCh != nil {
			close(lk.waitCh)
			lk.waitCh = nil
		}
		return 0

	case 6: // RLock._acquire_restore
		want := int64(1)
		if outVal != nil && *outVal > 0 {
			want = int64(*outVal)
		}
		for lk.locked && lk.owner != curIdent {
			if lk.waitCh == nil {
				lk.waitCh = make(chan struct{})
			}
			ch := lk.waitCh
			shutdown := v.shutdownCh
			cur := v.gilSaveAndUnlock()
			select {
			case <-ch:
			case <-shutdown:
			}
			if !v.gilLockAndRestore(cur) {
				return -1
			}
			lk = v.cvmLocks[key]
			if lk == nil {
				lk = &cvmLockEntry{}
				v.cvmLocks[key] = lk
			}
		}
		lk.locked = true
		lk.owner = curIdent
		lk.count = want
		if outVal != nil {
			*outVal = C.int64_t(want)
		}
		return 1

	case 7: // Lock/RLock ctor reset (guard against slab address reuse)
		delete(v.cvmLocks, key)
		return 0
	}
	return -1
}

//export cvmGoThreadSpawn
func cvmGoThreadSpawn(vmID C.uint64_t, target C.CvmValue, args C.CvmValue,
	kwargs C.CvmValue, daemon C.uint8_t, outIdent *C.uint64_t) C.int {
	v := (*VM)(nil).gilLookupVM(vmID)
	if v == nil || v.vmClosed {
		return -1
	}
	v.nextThreadID++
	ident := v.nextThreadID
	if target != 0 && target != C.cvm_val_unbound() {
		C.cvm_incref(target)
	}
	if args != 0 && args != C.cvm_val_unbound() && args != C.cvm_val_none() {
		C.cvm_incref(args)
	}
	if kwargs != 0 && kwargs != C.cvm_val_unbound() && kwargs != C.cvm_val_none() {
		C.cvm_incref(kwargs)
	}
	th := &cvmThread{
		ident:  ident,
		daemon: daemon != 0,
		state:  C.cvm_thread_state_new(C.uint32_t(ident)),
		target: target,
		args:   args,
		kwargs: kwargs,
		done:   make(chan struct{}),
		alive:  true,
	}
	v.threads[ident] = th
	v.waitersCount++
	C.cvm_thread_set_waiters(v.cvm, C.uint32_t(v.waitersCount))
	if outIdent != nil {
		*outIdent = C.uint64_t(ident)
	}
	v.threadWG.Add(1)
	go func() {
		defer v.threadWG.Done()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		v.gilMu.Lock()
		if v.vmClosed {
			v.gilMu.Unlock()
			return
		}
		C.cvm_thread_state_restore(v.cvm, th.state)
		v.activeThread = th
		tgt, ag, kw := th.target, th.args, th.kwargs
		th.target, th.args, th.kwargs = 0, 0, 0
		if !v.vmClosed && tgt != 0 && tgt != C.cvm_val_unbound() {
			C.cvm_thread_exec_callable(v.cvm, tgt, ag, kw)
		}
		if tgt != 0 && tgt != C.cvm_val_unbound() {
			C.cvm_decref(v.cvm, tgt)
		}
		if ag != 0 && ag != C.cvm_val_unbound() && ag != C.cvm_val_none() {
			C.cvm_decref(v.cvm, ag)
		}
		if kw != 0 && kw != C.cvm_val_unbound() && kw != C.cvm_val_none() {
			C.cvm_decref(v.cvm, kw)
		}
		th.alive = false
		if th.done != nil {
			close(th.done)
		}
		if v.waitersCount > 0 {
			v.waitersCount--
		}
		if v.cvm != nil {
			C.cvm_thread_state_clear_exc(v.cvm)
			C.cvm_thread_set_waiters(v.cvm, C.uint32_t(v.waitersCount))
		}
		if th.state != nil {
			C.cvm_thread_state_free_buffers(th.state)
			th.state = nil
		}
		v.activeThread = nil
		v.gilMu.Unlock()
	}()
	return 0
}

//export cvmGoThreadJoin
func cvmGoThreadJoin(vmID C.uint64_t, ident C.uint64_t, timeout C.double) C.int {
	v := (*VM)(nil).gilLookupVM(vmID)
	if v == nil || v.vmClosed {
		return -1
	}
	th := v.threads[uint64(ident)]
	if th == nil || !th.alive {
		return 0
	}
	done := th.done
	shutdown := v.shutdownCh
	cur := v.gilSaveAndUnlock()
	if float64(timeout) >= 0.0 {
		timer := time.NewTimer(time.Duration(float64(timeout) * float64(time.Second)))
		select {
		case <-done:
			timer.Stop()
		case <-timer.C:
		case <-shutdown:
			timer.Stop()
		}
	} else {
		select {
		case <-done:
		case <-shutdown:
		}
	}
	if !v.gilLockAndRestore(cur) {
		return -1
	}
	return 0
}

//export cvmGoThreadIsAlive
func cvmGoThreadIsAlive(vmID C.uint64_t, ident C.uint64_t) C.int {
	v := (*VM)(nil).gilLookupVM(vmID)
	if v == nil {
		return 0
	}
	th := v.threads[uint64(ident)]
	if th != nil && th.alive {
		return 1
	}
	return 0
}

//export cvmGoThreadIdent
func cvmGoThreadIdent(vmID C.uint64_t) C.uint64_t {
	v := (*VM)(nil).gilLookupVM(vmID)
	if v == nil || v.activeThread == nil {
		return 1
	}
	return C.uint64_t(v.activeThread.ident)
}
