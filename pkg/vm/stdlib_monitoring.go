package vm

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

const (
	monitoringToolCount = 6
	monitoringValidMask = int64(1<<19) - 1
)

type monitoringToolState struct {
	inUse     bool
	name      string
	events    uint32
	callbacks map[int64]val.Value
	local     map[uintptr]uint32
}

type monitoringState struct {
	mu         sync.Mutex
	tools      [monitoringToolCount]monitoringToolState
	generation uint64
	disable    val.Value
	missing    val.Value
}

func newMonitoringState() *monitoringState {
	st := &monitoringState{}
	st.disable = val.NewInstanceOfType(val.ObjectType)
	st.missing = val.NewInstanceOfType(val.ObjectType)
	return st
}

func (st *monitoringState) toolID(ctx *val.ExecContext, v val.Value) (int, bool) {
	var n int64
	switch {
	case v.IsInt64():
		n = v.AsInt64()
	case v.IsBool():
		if v.AsBool() {
			n = 1
		}
	default:
		ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("'%s' object cannot be interpreted as an integer", v.Type().Name)))
		return 0, false
	}
	if n < 0 || n >= monitoringToolCount {
		ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("invalid tool %d (must be between 0 and 5)", n)))
		return 0, false
	}
	return int(n), true
}

func monitoringEventMask(ctx *val.ExecContext, v val.Value) (uint32, bool) {
	var n int64
	switch {
	case v.IsInt64():
		n = v.AsInt64()
	case v.IsBool():
		if v.AsBool() {
			n = 1
		}
	default:
		ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("'%s' object cannot be interpreted as an integer", v.Type().Name)))
		return 0, false
	}
	if n < 0 || n > monitoringValidMask {
		ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("invalid event set 0x%x", uint64(n))))
		return 0, false
	}
	return uint32(n), true
}

func monitoringOneEvent(ctx *val.ExecContext, v val.Value) (int64, bool) {
	var n int64
	switch {
	case v.IsInt64():
		n = v.AsInt64()
	case v.IsBool():
		if v.AsBool() {
			n = 1
		}
	default:
		ctx.Raise(val.NewException(val.ValueErrorType, "The callback can only be set for one event at a time"))
		return 0, false
	}
	if n <= 0 || n > monitoringValidMask || (n&(n-1)) != 0 {
		ctx.Raise(val.NewException(val.ValueErrorType, "The callback can only be set for one event at a time"))
		return 0, false
	}
	return n, true
}

func monitoringArgCount(ctx *val.ExecContext, args, kwnames []val.Value, want int, name string) bool {
	if len(kwnames) != 0 || len(args) != want {
		ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("%s expected %d arguments, got %d", name, want, len(args))))
		return false
	}
	return true
}

func (e *Engine) newMonitoringModule() val.Value {
	st := e.monitoring
	if st == nil {
		st = newMonitoringState()
		e.monitoring = st
	}

	eventsMod := val.NewModuleVal("sys.monitoring.events", "")
	evDict := eventsMod.AsModule().Dict
	eventConsts := []struct {
		name string
		v    int64
	}{
		{"NO_EVENTS", 0},
		{"PY_START", 1},
		{"PY_RESUME", 2},
		{"PY_RETURN", 4},
		{"PY_YIELD", 8},
		{"CALL", 16},
		{"LINE", 32},
		{"INSTRUCTION", 64},
		{"JUMP", 128},
		{"BRANCH_LEFT", 256},
		{"BRANCH_RIGHT", 512},
		{"STOP_ITERATION", 1024},
		{"RAISE", 2048},
		{"EXCEPTION_HANDLED", 4096},
		{"PY_UNWIND", 8192},
		{"PY_THROW", 16384},
		{"RERAISE", 32768},
		{"C_RETURN", 65536},
		{"C_RAISE", 131072},
		{"BRANCH", 262144},
	}
	for _, c := range eventConsts {
		evDict.Set(val.InternString(c.name), val.Int64Val(c.v))
	}

	modVal := val.NewModuleVal("sys.monitoring", "")
	mod := modVal.AsModule().Dict
	mod.Set(val.InternString("events"), eventsMod)
	mod.Set(val.InternString("DEBUGGER_ID"), val.Int64Val(0))
	mod.Set(val.InternString("COVERAGE_ID"), val.Int64Val(1))
	mod.Set(val.InternString("PROFILER_ID"), val.Int64Val(2))
	mod.Set(val.InternString("OPTIMIZER_ID"), val.Int64Val(5))
	mod.Set(val.InternString("DISABLE"), st.disable)
	mod.Set(val.InternString("MISSING"), st.missing)

	setFn := func(name string, fn func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value) {
		mod.Set(val.InternString(name), val.NewBuiltinFuncVal(name, fn))
	}

	setFn("use_tool_id", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !monitoringArgCount(ctx, args, kwnames, 2, "use_tool_id") {
			return val.NoneVal()
		}
		id, ok := st.toolID(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if !args[1].IsAnyString() {
			ctx.Raise(val.NewException(val.ValueErrorType, "tool name must be a str"))
			return val.NoneVal()
		}
		name := args[1].AsString()
		st.mu.Lock()
		defer st.mu.Unlock()
		t := &st.tools[id]
		if t.inUse {
			ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("tool %d is already in use", id)))
			return val.NoneVal()
		}
		t.inUse = true
		t.name = name
		t.events = 0
		t.callbacks = nil
		t.local = nil
		return val.NoneVal()
	})

	setFn("free_tool_id", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !monitoringArgCount(ctx, args, kwnames, 1, "free_tool_id") {
			return val.NoneVal()
		}
		id, ok := st.toolID(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		st.tools[id] = monitoringToolState{}
		return val.NoneVal()
	})

	setFn("clear_tool_id", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !monitoringArgCount(ctx, args, kwnames, 1, "clear_tool_id") {
			return val.NoneVal()
		}
		id, ok := st.toolID(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		t := &st.tools[id]
		t.events = 0
		t.callbacks = nil
		t.local = nil
		return val.NoneVal()
	})

	setFn("get_tool", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !monitoringArgCount(ctx, args, kwnames, 1, "get_tool") {
			return val.NoneVal()
		}
		id, ok := st.toolID(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		if !st.tools[id].inUse {
			return val.NoneVal()
		}
		return val.NewStringVal(st.tools[id].name)
	})

	setFn("register_callback", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !monitoringArgCount(ctx, args, kwnames, 3, "register_callback") {
			return val.NoneVal()
		}
		id, ok := st.toolID(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		ev, ok := monitoringOneEvent(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		t := &st.tools[id]
		if !t.inUse {
			return val.NoneVal()
		}
		if t.callbacks == nil {
			t.callbacks = make(map[int64]val.Value)
		}
		old, had := t.callbacks[ev]
		t.callbacks[ev] = args[2]
		if had {
			return old
		}
		return val.NoneVal()
	})

	setFn("set_events", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !monitoringArgCount(ctx, args, kwnames, 2, "set_events") {
			return val.NoneVal()
		}
		id, ok := st.toolID(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		mask, ok := monitoringEventMask(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		t := &st.tools[id]
		if !t.inUse {
			ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("tool %d is not in use", id)))
			return val.NoneVal()
		}
		t.events = mask
		return val.NoneVal()
	})

	setFn("get_events", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !monitoringArgCount(ctx, args, kwnames, 1, "get_events") {
			return val.NoneVal()
		}
		id, ok := st.toolID(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		if !st.tools[id].inUse {
			return val.Int64Val(0)
		}
		return val.Int64Val(int64(st.tools[id].events))
	})

	setFn("set_local_events", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !monitoringArgCount(ctx, args, kwnames, 3, "set_local_events") {
			return val.NoneVal()
		}
		id, ok := st.toolID(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		mask, ok := monitoringEventMask(ctx, args[2])
		if !ok {
			return val.NoneVal()
		}
		var key uintptr
		if h := args[1].HeaderPtr(); h != nil {
			key = uintptr(unsafe.Pointer(h))
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		t := &st.tools[id]
		if !t.inUse {
			ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("tool %d is not in use", id)))
			return val.NoneVal()
		}
		if t.local == nil {
			t.local = make(map[uintptr]uint32)
		}
		if mask == 0 {
			delete(t.local, key)
		} else {
			t.local[key] = mask
		}
		return val.NoneVal()
	})

	setFn("get_local_events", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !monitoringArgCount(ctx, args, kwnames, 2, "get_local_events") {
			return val.NoneVal()
		}
		id, ok := st.toolID(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		var key uintptr
		if h := args[1].HeaderPtr(); h != nil {
			key = uintptr(unsafe.Pointer(h))
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		t := &st.tools[id]
		if !t.inUse || t.local == nil {
			return val.Int64Val(0)
		}
		return val.Int64Val(int64(t.local[key]))
	})

	setFn("restart_events", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) != 0 || len(args) != 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("sys.monitoring.restart_events() takes no arguments (%d given)", len(args))))
			return val.NoneVal()
		}
		st.mu.Lock()
		st.generation++
		st.mu.Unlock()
		return val.NoneVal()
	})

	return modVal
}
