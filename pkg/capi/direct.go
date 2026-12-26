package capi

import (
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// DirectMpSubscript invokes a C tp_as_mapping->mp_subscript slot directly,
// bypassing Go method/dict lookup. Preserves GIL, CurrentContext, and
// tstate->current_exception invariants.
func DirectMpSubscript(ctx *val.ExecContext, fn unsafe.Pointer, self, key val.Value) val.Value {
	prev, outer := enterGIL(ctx)
	defer leaveGIL(prev, outer)
	res := cCallPtr2(fn, val.ArenaBorrowStub(self), val.ArenaBorrowStub(key))
	if res == nil {
		pullErrorFromTstate(ctx)
		if ctx != nil && !ctx.HasException() {
			pyErrSetString(val.RuntimeErrorType, "mp_subscript returned NULL")
		}
		return val.NoneVal()
	}
	syncErrorFromTstate()
	return val.ArenaFromStub(res)
}

// DirectMpAssSubscript invokes a C tp_as_mapping->mp_ass_subscript slot
// directly. A zero value deletes the key (CPython convention).
func DirectMpAssSubscript(ctx *val.ExecContext, fn unsafe.Pointer, self, key, value val.Value, isDel bool) int32 {
	prev, outer := enterGIL(ctx)
	defer leaveGIL(prev, outer)
	var vStub unsafe.Pointer
	if !isDel {
		vStub = val.ArenaBorrowStub(value)
	}
	ret := cCallPtr3I32(fn, val.ArenaBorrowStub(self), val.ArenaBorrowStub(key), vStub)
	if ret < 0 {
		pullErrorFromTstate(ctx)
		if ctx != nil && !ctx.HasException() {
			pyErrSetString(val.RuntimeErrorType, "mp_ass_subscript failed")
		}
	} else {
		syncErrorFromTstate()
	}
	return ret
}

// DirectMpLength invokes a C mp_length / sq_length slot directly.
func DirectMpLength(ctx *val.ExecContext, fn unsafe.Pointer, self val.Value) int64 {
	prev, outer := enterGIL(ctx)
	defer leaveGIL(prev, outer)
	n := cCallPtr1I64(fn, val.ArenaBorrowStub(self))
	if n < 0 {
		pullErrorFromTstate(ctx)
		if ctx != nil && !ctx.HasException() {
			pyErrSetString(val.RuntimeErrorType, "mp_length failed")
		}
	} else {
		syncErrorFromTstate()
	}
	return n
}
