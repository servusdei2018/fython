//go:build unix

package vm

import (
	"bytes"
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// mmapType is the native type of the mmap.mmap class.
var mmapType *val.PyType

// Compile-time layout assertion: inst must be at offset 0.
var _ [0 - unsafe.Offsetof(pyMmap{}.inst)]byte

// mmapRegion holds the mapped byte slice separately from pyMmap so that
// runtime.AddCleanup can unmap it without retaining a reference to pyMmap.
type mmapRegion struct {
	mu   sync.Mutex
	data []byte
}

func (r *mmapRegion) unmap() {
	if r == nil {
		return
	}
	r.mu.Lock()
	data := r.data
	r.data = nil
	r.mu.Unlock()
	if len(data) > 0 {
		_ = syscall.Munmap(data)
	}
}

func cleanupMmapRegion(r *mmapRegion) {
	r.unmap()
}

// pyMmap is the native payload of an mmap.mmap object.
type pyMmap struct {
	inst     val.PyInstance // must be first: Header lives at offset 0
	data     []byte
	region   *mmapRegion
	cleanup  runtime.Cleanup
	pos      int
	readOnly bool
	closed   bool
	exports  atomic.Int32
	mu       sync.RWMutex
}

func (m *pyMmap) closeLocked(ctx *val.ExecContext) bool {
	if m.closed {
		return true
	}
	if m.exports.Load() > 0 {
		ctx.Raise(val.NewException(val.BufferErrorType, "cannot close exported pointers exist"))
		return false
	}
	m.closed = true
	m.data = nil
	m.cleanup.Stop()
	if m.region != nil {
		m.region.unmap()
		m.region = nil
	}
	return true
}

func mmapCheckOpen(ctx *val.ExecContext, m *pyMmap) bool {
	if m.closed {
		ctx.Raise(val.NewException(val.ValueErrorType, "mmap closed or invalid"))
		return false
	}
	return true
}

func mmapBytesLike(v val.Value) ([]byte, func(), bool) {
	switch {
	case v.IsBytes():
		return v.AsBytes().Data, nil, true
	case v.IsByteArray():
		return v.AsByteArray().Data, nil, true
	case v.IsMemoryView():
		mv := v.AsMemoryView()
		return mv.Buf, nil, true
	default:
		tp := v.Type()
		if tp != nil && tp.Slots.TpAsBuffer != nil {
			var view val.PyBuffer
			if err := tp.Slots.TpAsBuffer(nil, v, &view, val.PyBUF_SIMPLE); err == nil {
				return view.Buf, view.Release, true
			}
		}
		return nil, nil, false
	}
}

// initMmapType creates the native mmap type.
func initMmapType() {
	if mmapType != nil {
		return
	}
	mmapType = val.MustNewType("mmap", []*val.PyType{val.ObjectType}, nil)
	mmapType.Dict.Set(val.InternString("__module__"), val.InternString("mmap"))

	mmapType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		nPos := len(args) - len(kwnames)
		if nPos < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "mmap() takes at least 2 positional arguments"))
			return val.NoneVal()
		}
		if nPos > 6 {
			ctx.Raise(val.NewException(val.TypeErrorType, "mmap() takes at most 6 positional arguments"))
			return val.NoneVal()
		}
		fileno, ok := pyInt(ctx, args, 0, "mmap")
		if !ok {
			return val.NoneVal()
		}
		length, ok := pyInt(ctx, args, 1, "mmap")
		if !ok {
			return val.NoneVal()
		}
		flags := syscall.MAP_SHARED
		prot := syscall.PROT_READ | syscall.PROT_WRITE
		access := val.ACCESS_DEFAULT
		var offset int64
		flagsSet := false
		protSet := false
		accessSet := false

		if nPos >= 3 {
			v, ok := pyInt(ctx, args, 2, "mmap")
			if !ok {
				return val.NoneVal()
			}
			flags = v
			flagsSet = true
		}
		if nPos >= 4 {
			v, ok := pyInt(ctx, args, 3, "mmap")
			if !ok {
				return val.NoneVal()
			}
			prot = v
			protSet = true
		}
		if nPos >= 5 {
			v, ok := pyInt(ctx, args, 4, "mmap")
			if !ok {
				return val.NoneVal()
			}
			access = v
			accessSet = true
		}
		if nPos >= 6 {
			v, ok := pyInt(ctx, args, 5, "mmap")
			if !ok {
				return val.NoneVal()
			}
			offset = int64(v)
		}

		for i, k := range kwnames {
			kv := args[nPos+i]
			switch k.AsString() {
			case "flags":
				if flagsSet {
					ctx.Raise(val.NewException(val.TypeErrorType, "mmap() got multiple values for argument 'flags'"))
					return val.NoneVal()
				}
				if !kv.IsInt64() {
					ctx.Raise(val.NewException(val.TypeErrorType, "an integer is required"))
					return val.NoneVal()
				}
				flags = int(kv.AsInt64())
				flagsSet = true
			case "prot":
				if protSet {
					ctx.Raise(val.NewException(val.TypeErrorType, "mmap() got multiple values for argument 'prot'"))
					return val.NoneVal()
				}
				if !kv.IsInt64() {
					ctx.Raise(val.NewException(val.TypeErrorType, "an integer is required"))
					return val.NoneVal()
				}
				prot = int(kv.AsInt64())
				protSet = true
			case "access":
				if accessSet {
					ctx.Raise(val.NewException(val.TypeErrorType, "mmap() got multiple values for argument 'access'"))
					return val.NoneVal()
				}
				if !kv.IsInt64() {
					ctx.Raise(val.NewException(val.TypeErrorType, "an integer is required"))
					return val.NoneVal()
				}
				access = int(kv.AsInt64())
				accessSet = true
			case "offset":
				if !kv.IsInt64() {
					ctx.Raise(val.NewException(val.TypeErrorType, "an integer is required"))
					return val.NoneVal()
				}
				offset = kv.AsInt64()
			default:
				ctx.Raise(val.NewException(val.TypeErrorType, "'"+k.AsString()+"' is an invalid keyword argument for mmap()"))
				return val.NoneVal()
			}
		}

		if access != val.ACCESS_DEFAULT && (flagsSet || protSet) {
			ctx.Raise(val.NewException(val.ValueErrorType, "mmap can't specify both access and flags, prot."))
			return val.NoneVal()
		}
		if access != val.ACCESS_DEFAULT {
			switch access {
			case val.ACCESS_READ:
				flags = syscall.MAP_SHARED
				prot = syscall.PROT_READ
			case val.ACCESS_WRITE:
				flags = syscall.MAP_SHARED
				prot = syscall.PROT_READ | syscall.PROT_WRITE
			case val.ACCESS_COPY:
				flags = syscall.MAP_PRIVATE
				prot = syscall.PROT_READ | syscall.PROT_WRITE
			default:
				ctx.Raise(val.NewException(val.ValueErrorType, "mmap invalid access parameter."))
				return val.NoneVal()
			}
		}
		if length < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "memory mapped length must be positive"))
			return val.NoneVal()
		}
		if offset < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "memory mapped offset must be positive"))
			return val.NoneVal()
		}

		if fileno == -1 {
			flags |= syscall.MAP_ANON
			if length == 0 {
				ctx.Raise(val.NewException(val.ValueErrorType, "cannot mmap an empty file"))
				return val.NoneVal()
			}
		} else if length == 0 {
			var st syscall.Stat_t
			if err := syscall.Fstat(fileno, &st); err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			avail := st.Size - offset
			if avail <= 0 {
				ctx.Raise(val.NewException(val.ValueErrorType, "cannot mmap an empty file"))
				return val.NoneVal()
			}
			length = int(avail)
		}

		data, err := syscall.Mmap(fileno, offset, length, prot, flags)
		if err != nil {
			ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
			return val.NoneVal()
		}
		// No *os.File is created here: the descriptor belongs to the caller,
		// and a wrapper would close it when this object is finalized,
		// recycling a number other code may already be using.
		region := &mmapRegion{data: data}
		m := &pyMmap{
			inst:     val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: mmapType}, Shape: mmapType.RootShape},
			data:     data,
			region:   region,
			readOnly: (prot & syscall.PROT_WRITE) == 0,
		}
		m.cleanup = runtime.AddCleanup(m, cleanupMmapRegion, region)
		return val.ObjectVal(&m.inst.Header)
	}

	mmapType.Slots.TpAsBuffer = func(ctx *val.ExecContext, obj val.Value, view *val.PyBuffer, flags int) error {
		m := (*pyMmap)(val.AsPointer(obj))
		m.mu.RLock()
		defer m.mu.RUnlock()
		if m.closed {
			return errors.New("mmap closed or invalid")
		}
		if m.readOnly && (flags&val.PyBUF_WRITABLE) != 0 {
			return errors.New("mmap can't modify a readonly memory map")
		}
		m.exports.Add(1)
		var released atomic.Bool
		view.Buf = m.data
		view.ReadOnly = m.readOnly
		view.Foreign = true
		view.ItemSize = 1
		view.Format = "B"
		view.NDim = 1
		view.Shape = []int{len(m.data)}
		view.Strides = []int{1}
		view.Release = func() {
			if released.CompareAndSwap(false, true) {
				m.exports.Add(-1)
			}
		}
		return nil
	}

	setMethod := func(name string, fn func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value) {
		mmapType.Dict.Set(val.InternString(name), val.NewBuiltinFuncVal("mmap."+name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			m := (*pyMmap)(val.AsPointer(args[0]))
			m.mu.Lock()
			defer m.mu.Unlock()
			return fn(ctx, m, args)
		}))
	}

	setMethod("read", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		n := len(m.data) - m.pos
		if len(args) > 1 && !args[1].IsNone() {
			if !args[1].IsInt64() {
				ctx.Raise(val.NewException(val.TypeErrorType, "read() argument must be an integer or None"))
				return val.NoneVal()
			}
			req := int(args[1].AsInt64())
			if req >= 0 && req < n {
				n = req
			}
		}
		if n <= 0 {
			return val.NewBytesVal(nil)
		}
		out := make([]byte, n)
		copy(out, m.data[m.pos:m.pos+n])
		m.pos += n
		return val.NewBytesVal(out)
	})

	setMethod("read_byte", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		if m.pos >= len(m.data) {
			ctx.Raise(val.NewException(val.ValueErrorType, "read byte out of range"))
			return val.NoneVal()
		}
		b := m.data[m.pos]
		m.pos++
		return val.Int64Val(int64(b))
	})

	setMethod("write", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		if m.readOnly {
			ctx.Raise(val.NewException(val.TypeErrorType, "mmap can't modify a readonly memory map."))
			return val.NoneVal()
		}
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "write() takes exactly one argument"))
			return val.NoneVal()
		}
		data, rel, ok := mmapBytesLike(args[1])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
			return val.NoneVal()
		}
		if rel != nil {
			defer rel()
		}
		if m.pos+len(data) > len(m.data) {
			ctx.Raise(val.NewException(val.ValueErrorType, "data out of range"))
			return val.NoneVal()
		}
		copy(m.data[m.pos:], data)
		m.pos += len(data)
		return val.Int64Val(int64(len(data)))
	})

	setMethod("write_byte", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		if m.readOnly {
			ctx.Raise(val.NewException(val.TypeErrorType, "mmap can't modify a readonly memory map."))
			return val.NoneVal()
		}
		if len(args) < 2 || !args[1].IsInt64() {
			ctx.Raise(val.NewException(val.TypeErrorType, "an integer is required"))
			return val.NoneVal()
		}
		v := args[1].AsInt64()
		if v < 0 || v > 255 {
			ctx.Raise(val.NewException(val.ValueErrorType, "write byte out of range"))
			return val.NoneVal()
		}
		if m.pos >= len(m.data) {
			ctx.Raise(val.NewException(val.ValueErrorType, "write byte out of range"))
			return val.NoneVal()
		}
		m.data[m.pos] = byte(v)
		m.pos++
		return val.NoneVal()
	})

	setMethod("seek", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "seek() takes at least 1 argument"))
			return val.NoneVal()
		}
		pos, ok := pyInt(ctx, args, 1, "seek")
		if !ok {
			return val.NoneVal()
		}
		whence := 0
		if len(args) > 2 {
			whence, ok = pyInt(ctx, args, 2, "seek")
			if !ok {
				return val.NoneVal()
			}
		}
		var next int
		switch whence {
		case 0:
			next = pos
		case 1:
			next = m.pos + pos
		case 2:
			next = len(m.data) + pos
		default:
			ctx.Raise(val.NewException(val.ValueErrorType, "unknown seek type"))
			return val.NoneVal()
		}
		if next < 0 || next > len(m.data) {
			ctx.Raise(val.NewException(val.ValueErrorType, "seek out of range"))
			return val.NoneVal()
		}
		m.pos = next
		return val.Int64Val(int64(m.pos))
	})

	setMethod("tell", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		return val.Int64Val(int64(m.pos))
	})

	setMethod("flush", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		return val.NoneVal()
	})

	setMethod("close", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		m.closeLocked(ctx)
		return val.NoneVal()
	})

	setMethod("size", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		return val.Int64Val(int64(len(m.data)))
	})

	setMethod("find", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "find() takes at least 1 argument"))
			return val.NoneVal()
		}
		sub, rel, ok := mmapBytesLike(args[1])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
			return val.NoneVal()
		}
		if rel != nil {
			defer rel()
		}
		start := m.pos
		end := len(m.data)
		if len(args) > 2 && args[2].IsInt64() {
			start = int(args[2].AsInt64())
			if start < 0 {
				start += len(m.data)
			}
			if start < 0 {
				start = 0
			}
		}
		if len(args) > 3 && args[3].IsInt64() {
			end = int(args[3].AsInt64())
			if end < 0 {
				end += len(m.data)
			}
			if end > len(m.data) {
				end = len(m.data)
			}
		}
		if start > end || start > len(m.data) {
			return val.Int64Val(-1)
		}
		idx := bytes.Index(m.data[start:end], sub)
		if idx < 0 {
			return val.Int64Val(-1)
		}
		return val.Int64Val(int64(start + idx))
	})

	setMethod("readline", func(ctx *val.ExecContext, m *pyMmap, args []val.Value) val.Value {
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		if m.pos >= len(m.data) {
			return val.NewBytesVal(nil)
		}
		rem := m.data[m.pos:]
		if nl := bytes.IndexByte(rem, '\n'); nl >= 0 {
			out := make([]byte, nl+1)
			copy(out, rem[:nl+1])
			m.pos += nl + 1
			return val.NewBytesVal(out)
		}
		out := make([]byte, len(rem))
		copy(out, rem)
		m.pos = len(m.data)
		return val.NewBytesVal(out)
	})

	closedProp := val.NewPropertyVal(
		val.NewBuiltinFuncVal("mmap.closed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			m := (*pyMmap)(val.AsPointer(args[0]))
			m.mu.RLock()
			c := m.closed
			m.mu.RUnlock()
			return val.BoolVal(c)
		}),
		val.NoneVal(),
		val.NoneVal(),
	)
	mmapType.Dict.Set(val.InternString("closed"), closedProp)

	mmapType.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal("mmap.__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		m := (*pyMmap)(val.AsPointer(args[0]))
		m.mu.RLock()
		defer m.mu.RUnlock()
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		return val.Int64Val(int64(len(m.data)))
	}))

	mmapType.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal("mmap.__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		m := (*pyMmap)(val.AsPointer(args[0]))
		m.mu.RLock()
		defer m.mu.RUnlock()
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "mmap indices must be integers or slices"))
			return val.NoneVal()
		}
		if args[1].IsSlice() {
			sl := args[1].AsSlice()
			start, _, step, length, err := val.NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(m.data))
			if err != nil {
				ctx.Raise(val.NewException(val.ValueErrorType, err.Error()))
				return val.NoneVal()
			}
			out := make([]byte, length)
			if step == 1 {
				copy(out, m.data[start:start+length])
			} else {
				for i := range length {
					out[i] = m.data[start+i*step]
				}
			}
			return val.NewBytesVal(out)
		}
		if !args[1].IsInt64() {
			ctx.Raise(val.NewException(val.TypeErrorType, "mmap indices must be integers or slices"))
			return val.NoneVal()
		}
		idx := int(args[1].AsInt64())
		if idx < 0 {
			idx += len(m.data)
		}
		if idx < 0 || idx >= len(m.data) {
			ctx.Raise(val.NewException(val.IndexErrorType, "mmap index out of range"))
			return val.NoneVal()
		}
		return val.Int64Val(int64(m.data[idx]))
	}))

	mmapType.Dict.Set(val.InternString("__setitem__"), val.NewBuiltinFuncVal("mmap.__setitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		m := (*pyMmap)(val.AsPointer(args[0]))
		m.mu.Lock()
		defer m.mu.Unlock()
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		if m.readOnly {
			ctx.Raise(val.NewException(val.TypeErrorType, "mmap can't modify a readonly memory map."))
			return val.NoneVal()
		}
		if len(args) < 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, "mmap indices must be integers or slices"))
			return val.NoneVal()
		}
		if args[1].IsSlice() {
			sl := args[1].AsSlice()
			start, _, step, length, err := val.NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(m.data))
			if err != nil {
				ctx.Raise(val.NewException(val.ValueErrorType, err.Error()))
				return val.NoneVal()
			}
			src, rel, ok := mmapBytesLike(args[2])
			if !ok {
				ctx.Raise(val.NewException(val.TypeErrorType, "mmap slice assignment must be a bytes-like object"))
				return val.NoneVal()
			}
			if rel != nil {
				defer rel()
			}
			if len(src) != length {
				ctx.Raise(val.NewException(val.ValueErrorType, "mmap slice assignment is wrong size"))
				return val.NoneVal()
			}
			if step == 1 {
				copy(m.data[start:start+length], src)
			} else {
				for i := range length {
					m.data[start+i*step] = src[i]
				}
			}
			return val.NoneVal()
		}
		if !args[1].IsInt64() {
			ctx.Raise(val.NewException(val.TypeErrorType, "mmap indices must be integers or slices"))
			return val.NoneVal()
		}
		idx := int(args[1].AsInt64())
		if idx < 0 {
			idx += len(m.data)
		}
		if idx < 0 || idx >= len(m.data) {
			ctx.Raise(val.NewException(val.IndexErrorType, "mmap index out of range"))
			return val.NoneVal()
		}
		if !args[2].IsInt64() {
			ctx.Raise(val.NewException(val.TypeErrorType, "an integer is required"))
			return val.NoneVal()
		}
		v := args[2].AsInt64()
		if v < 0 || v > 255 {
			ctx.Raise(val.NewException(val.ValueErrorType, "mmap item value must be in range(0, 256)"))
			return val.NoneVal()
		}
		m.data[idx] = byte(v)
		return val.NoneVal()
	}))

	mmapType.Dict.Set(val.InternString("__enter__"), val.NewBuiltinFuncVal("mmap.__enter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		m := (*pyMmap)(val.AsPointer(args[0]))
		m.mu.RLock()
		defer m.mu.RUnlock()
		if !mmapCheckOpen(ctx, m) {
			return val.NoneVal()
		}
		return args[0]
	}))

	mmapType.Dict.Set(val.InternString("__exit__"), val.NewBuiltinFuncVal("mmap.__exit__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		m := (*pyMmap)(val.AsPointer(args[0]))
		m.mu.Lock()
		defer m.mu.Unlock()
		m.closeLocked(ctx)
		return val.NoneVal()
	}))

	mmapType.InvalidateVersion()
}

// createMmapModule builds the mmap module.
func (e *Engine) createMmapModule() val.Value {
	initMmapType()
	modVal := val.NewModuleVal("mmap", "memory mapped files")
	mod := modVal.AsModule()
	mod.Dict.Set(val.InternString("mmap"), val.TypeVal(mmapType))
	mod.Dict.Set(val.InternString("error"), val.TypeVal(val.OSErrorType))
	mod.Dict.Set(val.InternString("ACCESS_READ"), val.Int64Val(val.ACCESS_READ))
	mod.Dict.Set(val.InternString("ACCESS_WRITE"), val.Int64Val(val.ACCESS_WRITE))
	mod.Dict.Set(val.InternString("ACCESS_COPY"), val.Int64Val(val.ACCESS_COPY))
	mod.Dict.Set(val.InternString("ACCESS_DEFAULT"), val.Int64Val(val.ACCESS_DEFAULT))
	mod.Dict.Set(val.InternString("MAP_SHARED"), val.Int64Val(int64(syscall.MAP_SHARED)))
	mod.Dict.Set(val.InternString("MAP_PRIVATE"), val.Int64Val(int64(syscall.MAP_PRIVATE)))
	mod.Dict.Set(val.InternString("MAP_ANON"), val.Int64Val(int64(syscall.MAP_ANON)))
	mod.Dict.Set(val.InternString("MAP_ANONYMOUS"), val.Int64Val(int64(syscall.MAP_ANON)))
	mod.Dict.Set(val.InternString("PROT_READ"), val.Int64Val(int64(syscall.PROT_READ)))
	mod.Dict.Set(val.InternString("PROT_WRITE"), val.Int64Val(int64(syscall.PROT_WRITE)))
	mod.Dict.Set(val.InternString("PROT_EXEC"), val.Int64Val(int64(syscall.PROT_EXEC)))
	ps := int64(os.Getpagesize())
	mod.Dict.Set(val.InternString("PAGESIZE"), val.Int64Val(ps))
	mod.Dict.Set(val.InternString("ALLOCATIONGRANULARITY"), val.Int64Val(ps))
	return modVal
}
