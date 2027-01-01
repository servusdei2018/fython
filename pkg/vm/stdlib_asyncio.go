package vm

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	StreamReaderType      *val.PyType
	StreamWriterType      *val.PyType
	ServerType            *val.PyType
	CancelledErrorType    *val.PyType
	InvalidStateErrorType *val.PyType
	TimeoutErrorType      *val.PyType
	RunnerType            *val.PyType
	asyncioInitOnce       sync.Once
)

type pyRunner struct {
	Header      val.ObjectHeader
	loop        *EventLoop
	loopVal     val.Value
	state       int
	debug       val.Value
	loopFactory val.Value
	runCtx      *val.PyContext
	setLoop     bool
	mu          sync.Mutex
}

type pyStreamReader struct {
	inst   val.PyInstance
	conn   net.Conn
	reader *bufio.Reader
	mu     sync.Mutex
	closed bool
}

type pyStreamWriter struct {
	inst   val.PyInstance
	conn   net.Conn
	buf    []byte
	mu     sync.Mutex
	closed bool
}

type pyServer struct {
	inst     val.PyInstance
	ln       net.Listener
	sockets  val.Value
	closed   bool
	mu       sync.Mutex
	doneChan chan struct{}
}

func initAsyncIOTypes() {
	asyncioInitOnce.Do(func() {
		StreamReaderType = val.MustNewType("StreamReader", []*val.PyType{val.ObjectType}, nil)

		// StreamReader.read(n=-1) -> returns awaitable Future
		StreamReaderType.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "read() takes at least 1 argument"))
				return val.NoneVal()
			}
			sr := (*pyStreamReader)(val.AsPointer(args[0]))
			n := -1
			if len(args) >= 2 && args[1].IsInt64() {
				n = int(args[1].AsInt64())
			}

			futVal := val.NewFutureVal()
			fut := futVal.AsFuture()

			go func() {
				sr.mu.Lock()
				defer sr.mu.Unlock()

				if sr.closed {
					fut.SetResult(val.NewBytesVal(nil))
					return
				}

				if n > 0 {
					buf := make([]byte, n)
					nr, err := io.ReadAtLeast(sr.reader, buf, 1)
					if err != nil && err != io.EOF {
						fut.SetException(val.NewException(val.RuntimeErrorType, err.Error()))
					} else {
						fut.SetResult(val.NewBytesVal(buf[:nr]))
					}
				} else {
					buf := make([]byte, 4096)
					nr, err := sr.reader.Read(buf)
					if err != nil && err != io.EOF {
						fut.SetException(val.NewException(val.RuntimeErrorType, err.Error()))
					} else {
						fut.SetResult(val.NewBytesVal(buf[:nr]))
					}
				}
			}()

			return futVal
		}))

		// StreamReader.readline() -> returns awaitable Future
		StreamReaderType.Dict.Set(val.InternString("readline"), val.NewBuiltinFuncVal("readline", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "readline() takes at least 1 argument"))
				return val.NoneVal()
			}
			sr := (*pyStreamReader)(val.AsPointer(args[0]))
			futVal := val.NewFutureVal()
			fut := futVal.AsFuture()

			go func() {
				sr.mu.Lock()
				defer sr.mu.Unlock()

				line, err := sr.reader.ReadBytes('\n')
				if err != nil && err != io.EOF {
					fut.SetException(val.NewException(val.RuntimeErrorType, err.Error()))
				} else {
					fut.SetResult(val.NewBytesVal(line))
				}
			}()

			return futVal
		}))

		// StreamReader.readexactly(n) -> returns awaitable Future
		StreamReaderType.Dict.Set(val.InternString("readexactly"), val.NewBuiltinFuncVal("readexactly", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "readexactly() takes at least 1 argument"))
				return val.NoneVal()
			}
			sr := (*pyStreamReader)(val.AsPointer(args[0]))
			n := int(args[1].AsInt64())
			futVal := val.NewFutureVal()
			fut := futVal.AsFuture()

			go func() {
				sr.mu.Lock()
				defer sr.mu.Unlock()

				buf := make([]byte, n)
				_, err := io.ReadFull(sr.reader, buf)
				if err != nil {
					fut.SetException(val.NewException(val.RuntimeErrorType, err.Error()))
				} else {
					fut.SetResult(val.NewBytesVal(buf))
				}
			}()

			return futVal
		}))

		StreamWriterType = val.MustNewType("StreamWriter", []*val.PyType{val.ObjectType}, nil)

		// StreamWriter.write(data)
		StreamWriterType.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "write() takes exactly 1 argument"))
				return val.NoneVal()
			}
			sw := (*pyStreamWriter)(val.AsPointer(args[0]))
			sw.mu.Lock()
			defer sw.mu.Unlock()

			var data []byte
			switch {
			case args[1].IsBytes():
				data = args[1].AsBytes().Data
			case args[1].IsByteArray():
				data = args[1].AsByteArray().Data
			case args[1].IsMemoryView():
				data = args[1].AsMemoryView().Buf
			default:
				ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
				return val.NoneVal()
			}

			sw.buf = append(sw.buf, data...)
			return val.NoneVal()
		}))

		// StreamWriter.drain() -> flushes buffer to net.Conn
		StreamWriterType.Dict.Set(val.InternString("drain"), val.NewBuiltinFuncVal("drain", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "drain() takes at least 1 argument"))
				return val.NoneVal()
			}
			sw := (*pyStreamWriter)(val.AsPointer(args[0]))
			sw.mu.Lock()

			if len(sw.buf) == 0 {
				sw.mu.Unlock()
				// Fast-path: already drained!
				futVal := val.NewFutureVal()
				futVal.AsFuture().SetResult(val.NoneVal())
				return futVal
			}

			toWrite := sw.buf
			sw.buf = nil
			sw.mu.Unlock()

			futVal := val.NewFutureVal()
			fut := futVal.AsFuture()

			go func() {
				_, err := sw.conn.Write(toWrite)
				if err != nil {
					fut.SetException(val.NewException(val.RuntimeErrorType, err.Error()))
				} else {
					fut.SetResult(val.NoneVal())
				}
			}()

			return futVal
		}))

		// StreamWriter.close()
		StreamWriterType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "close() takes at least 1 argument"))
				return val.NoneVal()
			}
			sw := (*pyStreamWriter)(val.AsPointer(args[0]))
			sw.mu.Lock()
			defer sw.mu.Unlock()
			if !sw.closed {
				sw.closed = true
				if sw.conn != nil {
					_ = sw.conn.Close()
				}
			}
			return val.NoneVal()
		}))

		// StreamWriter.wait_closed()
		StreamWriterType.Dict.Set(val.InternString("wait_closed"), val.NewBuiltinFuncVal("wait_closed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			futVal := val.NewFutureVal()
			futVal.AsFuture().SetResult(val.NoneVal())
			return futVal
		}))

		// StreamWriter.get_extra_info(name)
		StreamWriterType.Dict.Set(val.InternString("get_extra_info"), val.NewBuiltinFuncVal("get_extra_info", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NoneVal()
			}
			sw := (*pyStreamWriter)(val.AsPointer(args[0]))
			key := args[1].AsString()
			if key == "peername" && sw.conn != nil {
				if rAddr, ok := sw.conn.RemoteAddr().(*net.TCPAddr); ok {
					return val.NewTupleVal(val.NewStringVal(rAddr.IP.String()), val.Int64Val(int64(rAddr.Port)))
				}
			}
			if key == "sockname" && sw.conn != nil {
				if lAddr, ok := sw.conn.LocalAddr().(*net.TCPAddr); ok {
					return val.NewTupleVal(val.NewStringVal(lAddr.IP.String()), val.Int64Val(int64(lAddr.Port)))
				}
			}
			return val.NoneVal()
		}))

		// Server type
		ServerType = val.MustNewType("Server", []*val.PyType{val.ObjectType}, nil)

		ServerType.Dict.Set(val.InternString("sockets"), val.NewPropertyVal(
			val.NewBuiltinFuncVal("sockets", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 1 {
					return val.NoneVal()
				}
				srv := (*pyServer)(val.AsPointer(args[0]))
				return srv.sockets
			}),
			val.NoneVal(),
			val.NoneVal(),
		))

		ServerType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "close() takes at least 1 argument"))
				return val.NoneVal()
			}
			srv := (*pyServer)(val.AsPointer(args[0]))
			srv.mu.Lock()
			defer srv.mu.Unlock()
			if !srv.closed {
				srv.closed = true
				if srv.ln != nil {
					_ = srv.ln.Close()
				}
				close(srv.doneChan)
			}
			return val.NoneVal()
		}))

		ServerType.Dict.Set(val.InternString("wait_closed"), val.NewBuiltinFuncVal("wait_closed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "wait_closed() takes at least 1 argument"))
				return val.NoneVal()
			}
			srv := (*pyServer)(val.AsPointer(args[0]))
			futVal := val.NewFutureVal()
			fut := futVal.AsFuture()
			go func() {
				<-srv.doneChan
				fut.SetResult(val.NoneVal())
			}()
			return futVal
		}))

		ServerType.Dict.Set(val.InternString("serve_forever"), val.NewBuiltinFuncVal("serve_forever", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "serve_forever() takes at least 1 argument"))
				return val.NoneVal()
			}
			srv := (*pyServer)(val.AsPointer(args[0]))
			futVal := val.NewFutureVal()
			fut := futVal.AsFuture()
			go func() {
				<-srv.doneChan
				fut.SetResult(val.NoneVal())
			}()
			return futVal
		}))

		// Exceptions
		CancelledErrorType = val.MustNewType("CancelledError", []*val.PyType{val.BaseExceptionType}, nil)
		InvalidStateErrorType = val.MustNewType("InvalidStateError", []*val.PyType{val.ExceptionType}, nil)
		TimeoutErrorType = val.TimeoutErrorType

		val.CancelledErrorFactory = func(msg string) val.Value {
			return val.NewException(CancelledErrorType, msg)
		}

		RunnerType = val.MustNewType("Runner", []*val.PyType{val.ObjectType}, nil)
		RunnerType.Dict.Set(val.InternString("__module__"), val.InternString("asyncio"))
		RunnerType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", runnerInit))
		RunnerType.Dict.Set(val.InternString("__enter__"), val.NewBuiltinFuncVal("__enter__", runnerEnter))
		RunnerType.Dict.Set(val.InternString("__exit__"), val.NewBuiltinFuncVal("__exit__", runnerExit))
		RunnerType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", runnerClose))
		RunnerType.Dict.Set(val.InternString("get_loop"), val.NewBuiltinFuncVal("get_loop", runnerGetLoop))
		RunnerType.Dict.Set(val.InternString("run"), val.NewBuiltinFuncVal("run", runnerRun))
		RunnerType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			r := &pyRunner{
				Header: val.ObjectHeader{Kind: val.KindNative, Type: RunnerType},
			}
			inst := val.ObjectVal(&r.Header)
			// Invoke __init__ with self + user args.
			initFn, ok := RunnerType.Dict.Get(val.InternString("__init__"))
			if !ok {
				ctx.Raise(val.NewException(val.TypeErrorType, "Runner.__init__ missing"))
				return val.NoneVal()
			}
			fullArgs := make([]val.Value, 0, len(args)+1)
			fullArgs = append(fullArgs, inst)
			// args[0] is RunnerType when called as Runner(...); skip it.
			userArgs := args
			if len(args) > 0 && args[0].IsType() && args[0].AsType() == RunnerType {
				userArgs = args[1:]
			}
			fullArgs = append(fullArgs, userArgs...)
			ctx.Call(initFn, fullArgs, kwnames)
			if ctx.HasException() {
				return val.NoneVal()
			}
			return inst
		}
		RunnerType.InvalidateVersion()

		initAsyncIOQueueTypes()
		initAsyncIOSyncTypes()
	})
}

func asRunner(v val.Value) *pyRunner {
	if v.HeaderPtr() == nil {
		return nil
	}
	return (*pyRunner)(val.AsPointer(v))
}

func runnerInit(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		ctx.Raise(val.NewException(val.TypeErrorType, "__init__() missing self"))
		return val.NoneVal()
	}
	r := asRunner(args[0])
	if r == nil {
		ctx.Raise(val.NewException(val.TypeErrorType, "Runner.__init__() missing self"))
		return val.NoneVal()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state = 0
	r.loop = nil
	r.loopVal = val.NoneVal()
	r.debug = val.NoneVal()
	r.loopFactory = val.NoneVal()
	r.runCtx = nil
	r.setLoop = false
	// Parse kwargs: debug, loop_factory. Positional not allowed except self.
	nkw := len(kwnames)
	posCount := len(args) - nkw
	if posCount > 1 {
		ctx.Raise(val.NewException(val.TypeErrorType, "Runner() takes no positional arguments"))
		return val.NoneVal()
	}
	for i, kn := range kwnames {
		v := args[posCount+i]
		switch kn.AsString() {
		case "debug":
			r.debug = v
		case "loop_factory":
			r.loopFactory = v
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "Runner() got an unexpected keyword argument '"+kn.AsString()+"'"))
			return val.NoneVal()
		}
	}
	return val.NoneVal()
}

func runnerLazyInit(ctx *val.ExecContext, r *pyRunner, e *Engine) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state == 2 {
		return errRunnerClosed
	}
	if r.state == 1 {
		return nil
	}
	var curVM *VM
	if ctx != nil && ctx.VM != nil {
		curVM, _ = ctx.VM.(*VM)
	}
	// Create loop with its own VM (ownsVM=True) so multiple run() calls reuse the loop.
	// Using the caller VM would be consumed by RunUntilCompleteIn (sets l.vm=nil).
	var loop *EventLoop
	var loopVal val.Value
	hasCustomFactory := !r.loopFactory.IsNone() && r.loopFactory.HeaderPtr() != nil
	if hasCustomFactory {
		factoryRes := ctx.Call(r.loopFactory, nil, nil)
		if ctx.HasException() {
			return errRunnerFactoryFailed
		}
		loopVal = factoryRes
	} else if curVM != nil && curVM.modules != nil {
		if aioMod, ok := curVM.modules.Get(val.InternString("asyncio")); ok && aioMod.IsModule() {
			if newLoopFn, ok := aioMod.AsModule().Dict.Get(val.InternString("new_event_loop")); ok && !newLoopFn.IsNone() {
				loopVal = ctx.Call(newLoopFn, nil, nil)
				if ctx.HasException() {
					return errRunnerFactoryFailed
				}
			}
		}
	}
	if loopVal.HeaderPtr() != nil && !loopVal.IsNone() {
		if loopVal.Type() == EventLoopType {
			loop = asEventLoopObj(loopVal).loop
		}
	} else {
		loop = NewEventLoopWithVM(e, e.asyncMode, curVM)
		loopVal = newPyEventLoopVal(loop)
	}
	if !r.debug.IsNone() && loopVal.HeaderPtr() != nil && !loopVal.IsNone() {
		if setDebugFn, ok := val.LookupAttrOptional(ctx, loopVal, val.InternString("set_debug")); ok && !setDebugFn.IsNone() {
			ctx.Call(setDebugFn, []val.Value{r.debug}, nil)
			if ctx.HasException() {
				return errRunnerFactoryFailed
			}
		}
	}
	r.loop = loop
	r.loopVal = loopVal
	// Copy current context for persistence across run() calls.
	if curVM != nil {
		r.runCtx = curVM.ActiveContext().ShallowCopy()
	}
	if r.runCtx == nil {
		r.runCtx = val.NewPyContext()
	}
	// Set as current event loop once (mirrors CPython set_event_loop).
	if !r.setLoop {
		if loop != nil {
			SetCurrentEventLoop(loop)
			if curVM != nil {
				curVM.eventLoop = loop
			}
			r.setLoop = true
		} else if !hasCustomFactory && curVM != nil && curVM.modules != nil {
			if aioMod, ok := curVM.modules.Get(val.InternString("asyncio")); ok && aioMod.IsModule() {
				if setLoopFn, ok := aioMod.AsModule().Dict.Get(val.InternString("set_event_loop")); ok && !setLoopFn.IsNone() {
					ctx.Call(setLoopFn, []val.Value{loopVal}, nil)
					if ctx.HasException() {
						return errRunnerFactoryFailed
					}
					r.setLoop = true
				}
			}
		}
	}
	r.state = 1
	return nil
}

func runnerEnter(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		ctx.Raise(val.NewException(val.TypeErrorType, "__enter__() missing self"))
		return val.NoneVal()
	}
	r := asRunner(args[0])
	if r == nil {
		ctx.Raise(val.NewException(val.TypeErrorType, "__enter__() missing self"))
		return val.NoneVal()
	}
	var e *Engine
	if ctx != nil && ctx.VM != nil {
		if vm, ok := ctx.VM.(*VM); ok {
			e = vm.engine
		}
	}
	if e == nil {
		e = DefaultEngine()
	}
	if err := runnerLazyInit(ctx, r, e); err != nil {
		if err == errRunnerClosed {
			ctx.Raise(val.NewException(val.RuntimeErrorType, "Runner is closed"))
			return val.NoneVal()
		}
		return val.NoneVal()
	}
	return args[0]
}

func runnerExit(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		ctx.Raise(val.NewException(val.TypeErrorType, "__exit__() missing self"))
		return val.NoneVal()
	}
	r := asRunner(args[0])
	if r == nil {
		return val.NoneVal()
	}
	runnerDoClose(ctx, r)
	return val.NoneVal()
}

func runnerClose(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		ctx.Raise(val.NewException(val.TypeErrorType, "close() missing self"))
		return val.NoneVal()
	}
	r := asRunner(args[0])
	if r == nil {
		return val.NoneVal()
	}
	runnerDoClose(ctx, r)
	return val.NoneVal()
}

func runnerDoClose(ctx *val.ExecContext, r *pyRunner) {
	savedExc := val.NoneVal()
	if ctx != nil && ctx.HasException() {
		savedExc = ctx.ActiveException
		ctx.ClearException()
	}
	defer func() {
		if ctx != nil && !savedExc.IsNone() && savedExc.HeaderPtr() != nil {
			ctx.Raise(savedExc)
		}
	}()
	r.mu.Lock()
	if r.state != 1 {
		r.mu.Unlock()
		return
	}
	loop := r.loop
	loopVal := r.loopVal
	r.mu.Unlock()
	// Cancel all tasks.
	if loop != nil {
		for _, t := range loop.AllTasks() {
			t.Cancel(val.NewException(CancelledErrorType, ""))
		}
		// Best-effort drain: run a no-op to let cancellations propagate if loop not running.
		// Avoid running if already running (close called from within loop).
		if !loop.IsRunning() {
			done := make(chan struct{})
			go func() {
				defer close(done)
				// Run trivial coroutine to pump cancellations.
				// Use a completed future to avoid creating tasks.
				fut := val.NewFutureVal()
				fut.AsFuture().SetResult(val.NoneVal())
				_, _ = loop.RunUntilComplete(fut)
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}
		loop.closed.Store(true)
	} else if !loopVal.IsNone() && loopVal.HeaderPtr() != nil && ctx != nil {
		for _, methodName := range []string{"shutdown_asyncgens", "shutdown_default_executor"} {
			if fn, ok := val.LookupAttrOptional(ctx, loopVal, val.InternString(methodName)); ok && !fn.IsNone() {
				coro := ctx.Call(fn, nil, nil)
				if ctx.HasException() {
					ctx.ClearException()
					continue
				}
				if !coro.IsNone() && coro.HeaderPtr() != nil {
					if ruc, rok := val.LookupAttrOptional(ctx, loopVal, val.InternString("run_until_complete")); rok && !ruc.IsNone() {
						ctx.Call(ruc, []val.Value{coro}, nil)
						if ctx.HasException() {
							ctx.ClearException()
						}
					}
				}
			}
		}
		if closeFn, ok := val.LookupAttrOptional(ctx, loopVal, val.InternString("close")); ok && !closeFn.IsNone() {
			ctx.Call(closeFn, nil, nil)
			if ctx.HasException() {
				ctx.ClearException()
			}
		}
	}
	r.mu.Lock()
	r.state = 2
	r.loop = nil
	r.loopVal = val.NoneVal()
	r.runCtx = nil
	wasSet := r.setLoop
	r.setLoop = false
	r.mu.Unlock()
	if wasSet {
		SetCurrentEventLoop(nil)
		if ctx != nil && ctx.VM != nil {
			if vm, ok := ctx.VM.(*VM); ok {
				vm.eventLoop = nil
				vm.extEventLoop = val.NoneVal()
				if vm.modules != nil {
					if aioMod, ok := vm.modules.Get(val.InternString("asyncio")); ok && aioMod.IsModule() {
						if setLoopFn, ok := aioMod.AsModule().Dict.Get(val.InternString("set_event_loop")); ok && !setLoopFn.IsNone() {
							ctx.Call(setLoopFn, []val.Value{val.NoneVal()}, nil)
							if ctx.HasException() {
								ctx.ClearException()
							}
						}
					}
				}
			}
		}
	}
}

func runnerGetLoop(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		ctx.Raise(val.NewException(val.TypeErrorType, "get_loop() missing self"))
		return val.NoneVal()
	}
	r := asRunner(args[0])
	if r == nil {
		ctx.Raise(val.NewException(val.TypeErrorType, "get_loop() missing self"))
		return val.NoneVal()
	}
	r.mu.Lock()
	st := r.state
	loop := r.loop
	loopVal := r.loopVal
	r.mu.Unlock()
	if st == 2 {
		ctx.Raise(val.NewException(val.RuntimeErrorType, "Runner is closed"))
		return val.NoneVal()
	}
	if st != 1 || (loop == nil && (loopVal.IsNone() || loopVal.HeaderPtr() == nil)) {
		var e *Engine
		if ctx != nil && ctx.VM != nil {
			if vm, ok := ctx.VM.(*VM); ok {
				e = vm.engine
			}
		}
		if e == nil {
			e = DefaultEngine()
		}
		if err := runnerLazyInit(ctx, r, e); err != nil {
			if !ctx.HasException() {
				ctx.Raise(val.NewException(val.RuntimeErrorType, "Runner is closed"))
			}
			return val.NoneVal()
		}
		r.mu.Lock()
		loop = r.loop
		loopVal = r.loopVal
		r.mu.Unlock()
	}
	if loopVal.HeaderPtr() != nil {
		return loopVal
	}
	return newPyEventLoopVal(loop)
}

func runnerRun(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		ctx.Raise(val.NewException(val.TypeErrorType, "run() missing self"))
		return val.NoneVal()
	}
	r := asRunner(args[0])
	if r == nil {
		ctx.Raise(val.NewException(val.TypeErrorType, "run() missing self"))
		return val.NoneVal()
	}
	// Parse coro + context kw.
	nkw := len(kwnames)
	posCount := len(args) - nkw
	if posCount < 2 {
		ctx.Raise(val.NewException(val.TypeErrorType, "run() missing 1 required positional argument: 'coro'"))
		return val.NoneVal()
	}
	coro := args[1]
	var contextVal = val.NoneVal()
	// Additional positional beyond coro not allowed.
	if posCount > 2 {
		ctx.Raise(val.NewException(val.TypeErrorType, "run() takes 2 positional arguments but more were given"))
		return val.NoneVal()
	}
	for i, kn := range kwnames {
		if kn.AsString() == "context" {
			contextVal = args[posCount+i]
		} else {
			ctx.Raise(val.NewException(val.TypeErrorType, "run() got an unexpected keyword argument '"+kn.AsString()+"'"))
			return val.NoneVal()
		}
	}
	// Reject nested run inside running loop.
	if cur := GetCurrentEventLoopCtx(ctx); cur != nil && cur.IsRunning() {
		ctx.Raise(val.NewException(val.RuntimeErrorType, "Runner.run() cannot be called from a running event loop"))
		return val.NoneVal()
	}
	if ctx != nil && ctx.VM != nil {
		if vm, ok := ctx.VM.(*VM); ok && !vm.extEventLoop.IsNone() && vm.extEventLoop.HeaderPtr() != nil {
			ctx.Raise(val.NewException(val.RuntimeErrorType, "Runner.run() cannot be called from a running event loop"))
			return val.NoneVal()
		}
	}
	r.mu.Lock()
	if r.state == 2 {
		r.mu.Unlock()
		ctx.Raise(val.NewException(val.RuntimeErrorType, "Runner is closed"))
		return val.NoneVal()
	}
	r.mu.Unlock()
	var e *Engine
	if ctx != nil && ctx.VM != nil {
		if vm, ok := ctx.VM.(*VM); ok {
			e = vm.engine
		}
	}
	if e == nil {
		e = DefaultEngine()
	}
	if err := runnerLazyInit(ctx, r, e); err != nil {
		if !ctx.HasException() {
			ctx.Raise(val.NewException(val.RuntimeErrorType, "Runner is closed"))
		}
		return val.NoneVal()
	}
	r.mu.Lock()
	loop := r.loop
	loopVal := r.loopVal
	storedCtx := r.runCtx
	r.mu.Unlock()
	if loop == nil {
		if loopVal.IsNone() || loopVal.HeaderPtr() == nil {
			ctx.Raise(val.NewException(val.RuntimeErrorType, "Runner is closed"))
			return val.NoneVal()
		}
		ruc, ok := val.LookupAttrOptional(ctx, loopVal, val.InternString("run_until_complete"))
		if !ok || ruc.IsNone() {
			ctx.Raise(val.NewException(val.TypeErrorType, "event loop has no run_until_complete method"))
			return val.NoneVal()
		}
		return ctx.Call(ruc, []val.Value{coro}, nil)
	}
	// RunUntilCompleteIn consumes loop.vm (sets nil); ensure valid VM for this run.
	if loop.vm == nil {
		loop.vm = e.AcquireVM()
		loop.ownsVM = true
		loop.vm.eventLoop = loop
	}
	// Determine parent context.
	var parent *val.PyContext
	if !contextVal.IsNone() && contextVal.HeaderPtr() != nil {
		if contextVal.Type() == contextType {
			parent = asContext(contextVal).Ctx
		} else {
			ctx.Raise(val.NewException(val.TypeErrorType, "context must be a Context or None"))
			return val.NoneVal()
		}
	} else {
		parent = storedCtx
	}
	// Validate awaitable.
	isAwait := false
	if coro.IsCoroutine() || coro.IsTask() || coro.IsFuture() {
		isAwait = true
	} else if aw, ok := vmGetAttrSafe(ctx, coro, "__await__"); ok && !aw.IsNone() && !aw.IsUnbound() {
		isAwait = true
	}
	if !isAwait {
		if coro.IsCoroutine() {
			isAwait = true
		}
	}
	if !isAwait {
		// Check isawaitable via inspect-like logic: coroutine/task/future or __await__.
		ctx.Raise(val.NewException(val.TypeErrorType, "An asyncio.Future, a coroutine or an awaitable is required"))
		return val.NoneVal()
	}
	res, err := loop.RunUntilCompleteIn(coro, parent)
	if err != nil {
		if ctx != nil && !ctx.HasException() {
			if pyErr, ok := err.(*asyncPyError); ok {
				ctx.Raise(pyErr.exc)
			} else if msg, ok := strings.CutPrefix(err.Error(), "TypeError: "); ok {
				ctx.Raise(val.NewException(val.TypeErrorType, msg))
			} else {
				ctx.Raise(val.NewException(val.RuntimeErrorType, err.Error()))
			}
		}
		return val.NoneVal()
	}
	return res
}

var (
	errRunnerClosed        = errors.New("Runner is closed")    //nolint:staticcheck // must match CPython message
	errRunnerFactoryFailed = errors.New("loop_factory failed") //nolint:staticcheck // internal only
)

func newPyStreamReader(conn net.Conn) val.Value {
	sr := &pyStreamReader{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: StreamReaderType},
			Shape:  StreamReaderType.RootShape,
		},
		conn:   conn,
		reader: bufio.NewReader(conn),
	}
	return val.ObjectVal(&sr.inst.Header)
}

func newPyStreamWriter(conn net.Conn) val.Value {
	sw := &pyStreamWriter{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: StreamWriterType},
			Shape:  StreamWriterType.RootShape,
		},
		conn: conn,
		buf:  make([]byte, 0, 1024),
	}
	return val.ObjectVal(&sw.inst.Header)
}

func (e *Engine) createAsyncioModule() val.Value {
	initAsyncIOTypes()

	modVal := val.NewModuleVal("asyncio", "")
	mod := modVal.AsModule()

	// Classes
	mod.Dict.Set(val.InternString("Future"), val.TypeVal(val.FutureType))
	mod.Dict.Set(val.InternString("Task"), val.TypeVal(val.TaskType))
	mod.Dict.Set(val.InternString("Runner"), val.TypeVal(RunnerType))
	mod.Dict.Set(val.InternString("StreamReader"), val.TypeVal(StreamReaderType))
	mod.Dict.Set(val.InternString("StreamWriter"), val.TypeVal(StreamWriterType))
	mod.Dict.Set(val.InternString("Server"), val.TypeVal(ServerType))
	mod.Dict.Set(val.InternString("Queue"), val.TypeVal(AsyncQueueType))
	mod.Dict.Set(val.InternString("LifoQueue"), val.TypeVal(LifoQueueType))
	mod.Dict.Set(val.InternString("PriorityQueue"), val.TypeVal(PriorityQueueType))
	mod.Dict.Set(val.InternString("Event"), val.TypeVal(AsyncEventType))
	mod.Dict.Set(val.InternString("Lock"), val.TypeVal(AsyncLockType))
	mod.Dict.Set(val.InternString("Semaphore"), val.TypeVal(AsyncSemaphoreType))
	mod.Dict.Set(val.InternString("BoundedSemaphore"), val.TypeVal(AsyncBoundedSemaphoreType))
	mod.Dict.Set(val.InternString("Condition"), val.TypeVal(AsyncConditionType))
	mod.Dict.Set(val.InternString("Timeout"), val.TypeVal(AsyncTimeoutType))
	mod.Dict.Set(val.InternString("TaskGroup"), val.TypeVal(AsyncTaskGroupType))

	// Exceptions
	mod.Dict.Set(val.InternString("CancelledError"), val.TypeVal(CancelledErrorType))
	mod.Dict.Set(val.InternString("InvalidStateError"), val.TypeVal(InvalidStateErrorType))
	mod.Dict.Set(val.InternString("TimeoutError"), val.TypeVal(TimeoutErrorType))
	mod.Dict.Set(val.InternString("QueueEmpty"), val.TypeVal(QueueEmptyType))
	mod.Dict.Set(val.InternString("QueueFull"), val.TypeVal(QueueFullType))
	mod.Dict.Set(val.InternString("QueueShutDown"), val.TypeVal(QueueShutDownType))

	// coroutines submodule
	coroSubmodVal := val.NewModuleVal("asyncio.coroutines", "")
	isCoroSentinel := val.NewInstanceOfType(val.ObjectType)
	coroSubmodVal.AsModule().Dict.Set(val.InternString("_is_coroutine"), isCoroSentinel)
	mod.Dict.Set(val.InternString("coroutines"), coroSubmodVal)

	mod.Dict.Set(val.InternString("iscoroutinefunction"), val.NewBuiltinFuncVal("iscoroutinefunction", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		target := args[0]
		if target.IsInstance() {
			if v, ok := target.AsInstance().GetAttr(val.InternString("_is_coroutine")); ok && !v.IsNone() {
				return val.BoolVal(true)
			}
			if v, ok := target.AsInstance().GetAttr(val.InternString("_is_coroutine_marker")); ok && !v.IsNone() {
				return val.BoolVal(true)
			}
		}
		co := callableCode(args)
		return val.BoolVal(co != nil && co.IsCoroutine && !co.IsGenerator)
	}))

	// asyncio.run(main, *, debug=None, loop_factory=None)
	mod.Dict.Set(val.InternString("run"), val.NewBuiltinFuncVal("run", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		nkw := len(kwnames)
		posCount := len(args) - nkw
		if posCount < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "run() takes at least 1 argument"))
			return val.NoneVal()
		}
		if posCount > 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "run() takes 1 positional argument but more were given"))
			return val.NoneVal()
		}
		target := args[0]
		debugVal := val.NoneVal()
		loopFactoryVal := val.NoneVal()
		for i, kn := range kwnames {
			v := args[posCount+i]
			switch kn.AsString() {
			case "debug":
				debugVal = v
			case "loop_factory":
				loopFactoryVal = v
			default:
				ctx.Raise(val.NewException(val.TypeErrorType, "run() got an unexpected keyword argument '"+kn.AsString()+"'"))
				return val.NoneVal()
			}
		}
		r := &pyRunner{
			Header:      val.ObjectHeader{Kind: val.KindNative, Type: RunnerType},
			debug:       debugVal,
			loopFactory: loopFactoryVal,
		}
		rVal := val.ObjectVal(&r.Header)
		defer runnerDoClose(ctx, r)
		return runnerRun(ctx, val.NoneVal(), []val.Value{rVal, target}, nil)
	}))

	// asyncio.sleep(delay, result=None)
	mod.Dict.Set(val.InternString("sleep"), val.NewBuiltinFuncVal("sleep", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "sleep() takes at least 1 argument"))
			return val.NoneVal()
		}
		var secs float64
		if args[0].IsFloat64() {
			secs = args[0].AsFloat64()
		} else if args[0].IsInt64() {
			secs = float64(args[0].AsInt64())
		}
		result := val.NoneVal()
		if len(args) >= 2 {
			result = args[1]
		}

		if ctx != nil && ctx.VM != nil {
			if vmInst, ok := ctx.VM.(*VM); ok && !vmInst.extEventLoop.IsNone() && vmInst.extEventLoop.HeaderPtr() != nil {
				extLoop := vmInst.extEventLoop
				if cf, cok := val.LookupAttrOptional(ctx, extLoop, val.InternString("create_future")); cok && !cf.IsNone() {
					efut := ctx.Call(cf, nil, nil)
					if !ctx.HasException() {
						if secs > 1e15 {
							return efut
						}
						setResCB := val.NewBuiltinFuncVal("sleep._set_result", func(cctx *val.ExecContext, callable val.Value, cargs []val.Value, ckwnames []val.Value) val.Value {
							if cancFn, ok := val.LookupAttrOptional(cctx, efut, val.InternString("cancelled")); ok && !cancFn.IsNone() {
								isCanc := cctx.Call(cancFn, nil, nil)
								if cctx.HasException() {
									cctx.ClearException()
									return val.NoneVal()
								}
								if isCanc.IsBool() && isCanc.AsBool() {
									return val.NoneVal()
								}
							}
							if sr, srok := val.LookupAttrOptional(cctx, efut, val.InternString("set_result")); srok && !sr.IsNone() {
								cctx.Call(sr, []val.Value{result}, nil)
								if cctx.HasException() {
									cctx.ClearException()
								}
							}
							return val.NoneVal()
						})
						if secs <= 0 {
							if cs, csok := val.LookupAttrOptional(ctx, extLoop, val.InternString("call_soon")); csok && !cs.IsNone() {
								ctx.Call(cs, []val.Value{setResCB}, nil)
								if !ctx.HasException() {
									return efut
								}
								ctx.ClearException()
							}
						} else {
							if cl, clok := val.LookupAttrOptional(ctx, extLoop, val.InternString("call_later")); clok && !cl.IsNone() {
								ctx.Call(cl, []val.Value{val.Float64Val(secs), setResCB}, nil)
								if !ctx.HasException() {
									return efut
								}
								ctx.ClearException()
							}
						}
					} else {
						ctx.ClearException()
					}
				}
			}
		}

		futVal := val.NewFutureVal()
		fut := futVal.AsFuture()

		if secs <= 0 {
			loop := GetCurrentEventLoopCtx(ctx)
			if loop != nil && loop.running.Load() {
				loop.CallSoonThreadsafe(func() {
					fut.SetResult(result)
				})
				return futVal
			}
			fut.SetResult(result)
			return futVal
		}
		if secs > 1e15 {
			/* Effectively infinite sleep (e.g. anyio.sleep_forever):
			 * leave the future pending until task cancellation. */
			return futVal
		}

		time.AfterFunc(time.Duration(secs*float64(time.Second)), func() {
			fut.SetResult(result)
		})
		return futVal
	}))

	// asyncio.create_task(coro, *, name=None, context=None)
	mod.Dict.Set(val.InternString("create_task"), val.NewBuiltinFuncVal("create_task", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewTypeError("create_task() takes at least 1 argument"))
			return val.NoneVal()
		}
		loop := GetCurrentEventLoopCtx(ctx)
		if loop == nil {
			loop = NewEventLoop(e, e.asyncMode)
			SetCurrentEventLoop(loop)
		}
		return createTaskOnLoop(ctx, loop, args, kwnames)
	}))

	// asyncio.timeout(delay)
	mod.Dict.Set(val.InternString("timeout"), val.NewBuiltinFuncVal("timeout", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewTypeError("timeout() missing 1 required positional argument: 'delay'"))
			return val.NoneVal()
		}
		if args[0].IsNone() {
			return newTimeoutVal(false, 0)
		}
		var delay float64
		switch {
		case args[0].IsFloat64():
			delay = args[0].AsFloat64()
		case args[0].IsInt64():
			delay = float64(args[0].AsInt64())
		default:
			ctx.Raise(val.NewTypeError("delay must be float, int, or None"))
			return val.NoneVal()
		}
		loop := GetCurrentEventLoopCtx(ctx)
		if loop == nil || !loop.IsRunning() {
			ctx.Raise(val.NewRuntimeError("no running event loop"))
			return val.NoneVal()
		}
		return newTimeoutVal(true, loop.Time()+delay)
	}))

	// asyncio.timeout_at(when)
	mod.Dict.Set(val.InternString("timeout_at"), val.NewBuiltinFuncVal("timeout_at", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewTypeError("timeout_at() missing 1 required positional argument: 'when'"))
			return val.NoneVal()
		}
		if args[0].IsNone() {
			return newTimeoutVal(false, 0)
		}
		var when float64
		switch {
		case args[0].IsFloat64():
			when = args[0].AsFloat64()
		case args[0].IsInt64():
			when = float64(args[0].AsInt64())
		default:
			ctx.Raise(val.NewTypeError("when must be float, int, or None"))
			return val.NoneVal()
		}
		return newTimeoutVal(true, when)
	}))

	// asyncio.current_task(loop=None)
	mod.Dict.Set(val.InternString("current_task"), val.NewBuiltinFuncVal("current_task", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 || args[0].IsNone() {
			loop := GetCurrentEventLoopCtx(ctx)
			if loop == nil || !loop.IsRunning() {
				ctx.Raise(val.NewRuntimeError("no running event loop"))
				return val.NoneVal()
			}
		}
		if ctx != nil && ctx.VM != nil {
			if t := ctx.VM.(*VM).activeTask; t != nil {
				return val.ObjectVal(&t.Header)
			}
		}
		return val.NoneVal()
	}))

	// asyncio.all_tasks(loop=None)
	mod.Dict.Set(val.InternString("all_tasks"), val.NewBuiltinFuncVal("all_tasks", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		var loop *EventLoop
		if len(args) >= 1 && !args[0].IsNone() {
			if args[0].HeaderPtr() != nil && args[0].Type() == EventLoopType {
				loop = asEventLoopObj(args[0]).loop
			}
		}
		if loop == nil {
			loop = GetCurrentEventLoopCtx(ctx)
			if loop == nil || !loop.IsRunning() {
				ctx.Raise(val.NewRuntimeError("no running event loop"))
				return val.NoneVal()
			}
		}
		tasks := loop.AllTasks()
		s := val.NewSetVal()
		ps := s.AsSet()
		for _, t := range tasks {
			ps.Add(val.ObjectVal(&t.Header))
		}
		return s
	}))

	// asyncio.wait_for(fut, timeout)
	mod.Dict.Set(val.InternString("wait_for"), val.NewBuiltinFuncVal("wait_for", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		numKw := len(kwnames)
		posCount := len(args) - numKw
		if posCount < 1 {
			ctx.Raise(val.NewTypeError("wait_for() missing 1 required positional argument: 'fut'"))
			return val.NoneVal()
		}
		target := args[0]
		timeoutVal := val.NoneVal()
		hasTimeout := false
		if posCount >= 2 {
			timeoutVal = args[1]
			hasTimeout = true
		}
		for i, kw := range kwnames {
			kwStr := kw.AsString()
			v := args[posCount+i]
			switch kwStr {
			case "timeout":
				if hasTimeout {
					ctx.Raise(val.NewTypeError("wait_for() got multiple values for argument 'timeout'"))
					return val.NoneVal()
				}
				timeoutVal = v
				hasTimeout = true
			case "fut":
				ctx.Raise(val.NewTypeError("wait_for() got multiple values for argument 'fut'"))
				return val.NoneVal()
			default:
				ctx.Raise(val.NewTypeError("wait_for() got an unexpected keyword argument '" + kwStr + "'"))
				return val.NoneVal()
			}
		}

		loop := GetCurrentEventLoopCtx(ctx)
		if loop == nil {
			loop = NewEventLoop(e, e.asyncMode)
			SetCurrentEventLoop(loop)
		}
		var parent *val.PyContext
		if ctx != nil && ctx.VM != nil {
			parent = ctx.VM.(*VM).ActiveContext()
		}

		var innerFut *val.PyFuture
		var cancelInner func(val.Value) bool
		var innerVal val.Value

		switch {
		case target.IsFuture():
			innerFut = target.AsFuture()
			cancelInner = innerFut.Cancel
			innerVal = target
		case target.IsTask():
			t := target.AsTask()
			innerFut = &t.Future
			cancelInner = t.Cancel
			innerVal = target
		case target.IsCoroutine():
			t := loop.CreateTaskIn(target, parent)
			innerFut = &t.Future
			cancelInner = t.Cancel
			innerVal = val.ObjectVal(&t.Header)
		case target.Type().Slots.TpIterNext != nil:
			t := loop.CreateTaskFromAwaitableIn(target, parent)
			innerFut = &t.Future
			cancelInner = t.Cancel
			innerVal = val.ObjectVal(&t.Header)
		default:
			ctx.Raise(val.NewTypeError("wait_for() expects a coroutine, Task, or Future"))
			return val.NoneVal()
		}

		if timeoutVal.IsNone() {
			return innerVal
		}

		var secs float64
		switch {
		case timeoutVal.IsFloat64():
			secs = timeoutVal.AsFloat64()
		case timeoutVal.IsInt64():
			secs = float64(timeoutVal.AsInt64())
		default:
			ctx.Raise(val.NewTypeError("timeout must be None, int, or float"))
			return val.NoneVal()
		}

		outerVal := val.NewFutureVal()
		outer := outerVal.AsFuture()

		if secs <= 0 {
			if innerFut.IsDone() {
				res, exc := innerFut.Result()
				if !exc.IsNone() && exc.HeaderPtr() != nil {
					if innerFut.IsCancelled() {
						outer.Cancel(exc)
					} else {
						outer.SetException(exc)
					}
				} else {
					outer.SetResult(res)
				}
				return outerVal
			}
			cancelInner(newCancelledError(""))
			outer.SetException(val.NewException(TimeoutErrorType, ""))
			return outerVal
		}

		var finished atomic.Bool
		timer := time.AfterFunc(time.Duration(secs*float64(time.Second)), func() {
			loop.CallSoonThreadsafe(func() {
				if finished.CompareAndSwap(false, true) {
					cancelInner(newCancelledError(""))
					outer.SetException(val.NewException(TimeoutErrorType, ""))
				}
			})
		})

		innerFut.AddDoneCallback(func(v val.Value) {
			if finished.CompareAndSwap(false, true) {
				timer.Stop()
				res, exc := innerFut.Result()
				if !exc.IsNone() && exc.HeaderPtr() != nil {
					if innerFut.IsCancelled() {
						outer.Cancel(exc)
					} else {
						outer.SetException(exc)
					}
				} else {
					outer.SetResult(res)
				}
			}
		})

		outer.AddDoneCallback(func(v val.Value) {
			if outer.IsCancelled() && finished.CompareAndSwap(false, true) {
				timer.Stop()
				_, exc := outer.Result()
				if exc.IsNone() || exc.HeaderPtr() == nil {
					exc = newCancelledError("")
				}
				cancelInner(exc)
			}
		})

		return outerVal
	}))

	// asyncio.ensure_future(coro_or_future, *, loop=None)
	mod.Dict.Set(val.InternString("ensure_future"), val.NewBuiltinFuncVal("ensure_future", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			if ctx != nil {
				ctx.Raise(val.NewTypeError("ensure_future() takes at least 1 argument"))
				return val.NoneVal()
			}
			ctx.Raise(val.NewException(val.TypeErrorType, "ensure_future() takes at least 1 argument"))
			return val.NoneVal()
		}
		target := args[0]
		if target.IsFuture() || target.IsTask() {
			return target
		}
		var extLoop val.Value
		posCount := len(args) - len(kwnames)
		if posCount >= 2 {
			extLoop = args[1]
		}
		for i, kw := range kwnames {
			if kw.AsString() == "loop" {
				extLoop = args[posCount+i]
			}
		}
		if !extLoop.IsNone() && extLoop.HeaderPtr() != nil && extLoop.Type() != EventLoopType {
			if ct, ok := val.LookupAttrOptional(ctx, extLoop, val.InternString("create_task")); ok && !ct.IsNone() {
				return ctx.Call(ct, []val.Value{target}, nil)
			}
		}
		if target.IsCoroutine() {
			loop := GetCurrentEventLoopCtx(ctx)
			if loop == nil {
				loop = NewEventLoop(e, e.asyncMode)
				SetCurrentEventLoop(loop)
			}
			var parent *val.PyContext
			if ctx != nil && ctx.VM != nil {
				parent = ctx.VM.(*VM).ActiveContext()
			}
			task := loop.CreateTaskIn(target, parent)
			return val.ObjectVal(&task.Header)
		}
		awaitMethod := val.GetAttrCtx(ctx, target, val.InternString("__await__"))
		if ctx != nil && ctx.HasException() {
			ctx.ClearException()
		} else if !awaitMethod.IsUnbound() && !awaitMethod.IsNone() {
			var coro val.Value
			if ctx != nil && ctx.VM != nil {
				vm := ctx.VM.(*VM)
				coro = vm.Vectorcall(awaitMethod, nil, nil)
			}
			if ctx != nil && ctx.HasException() {
				return val.NoneVal()
			}
			if coro.IsFuture() || coro.IsTask() {
				return coro
			}
			loop := GetCurrentEventLoopCtx(ctx)
			if loop == nil {
				loop = NewEventLoop(e, e.asyncMode)
				SetCurrentEventLoop(loop)
			}
			var parent *val.PyContext
			if ctx != nil && ctx.VM != nil {
				parent = ctx.VM.(*VM).ActiveContext()
			}
			if coro.IsCoroutine() {
				task := loop.CreateTaskIn(coro, parent)
				return val.ObjectVal(&task.Header)
			}
			task := loop.CreateTaskFromAwaitableIn(coro, parent)
			return val.ObjectVal(&task.Header)
		}
		if ctx != nil {
			ctx.Raise(val.NewTypeError("An asyncio.Future, a coroutine, or an awaitable is required"))
			return val.NoneVal()
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "An asyncio.Future, a coroutine, or an awaitable is required"))
		return val.NoneVal()
	}))

	// asyncio.gather(*aws, return_exceptions=False)
	mod.Dict.Set(val.InternString("gather"), val.NewBuiltinFuncVal("gather", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		returnExceptions := false
		posArgs := args
		if len(kwnames) > 0 {
			// check for return_exceptions
			for i, kw := range kwnames {
				if kw.AsString() == "return_exceptions" {
					returnExceptions = args[len(args)-len(kwnames)+i].AsBool()
				}
			}
			posArgs = args[:len(args)-len(kwnames)]
		}

		futVal := val.NewFutureVal()
		fut := futVal.AsFuture()

		if len(posArgs) == 0 {
			fut.SetResult(val.NewListVal())
			return futVal
		}

		if ctx != nil && ctx.VM != nil {
			if vmInst, ok := ctx.VM.(*VM); ok && !vmInst.extEventLoop.IsNone() && vmInst.extEventLoop.HeaderPtr() != nil {
				extLoop := vmInst.extEventLoop
				if cf, cok := val.LookupAttrOptional(ctx, extLoop, val.InternString("create_future")); cok && !cf.IsNone() {
					aggFut := ctx.Call(cf, nil, nil)
					if ctx.HasException() {
						return val.NoneVal()
					}
					n := len(posArgs)
					results := make([]val.Value, n)
					remaining := n
					failed := false
					createTaskFn, hasCT := val.LookupAttrOptional(ctx, extLoop, val.InternString("create_task"))
					addCBName := val.InternString("add_done_callback")
					resName := val.InternString("result")
					excName := val.InternString("exception")
					setResName := val.InternString("set_result")
					setExcName := val.InternString("set_exception")
					for i, aw := range posArgs {
						idx := i
						child := aw
						if _, hasAdd := val.LookupAttrOptional(ctx, child, addCBName); !hasAdd {
							if hasCT && !createTaskFn.IsNone() {
								child = ctx.Call(createTaskFn, []val.Value{aw}, nil)
								if ctx.HasException() {
									return val.NoneVal()
								}
							}
						}
						cb := val.NewBuiltinFuncVal("gather.__done", func(cctx *val.ExecContext, callable val.Value, cargs []val.Value, ckwnames []val.Value) val.Value {
							if failed && !returnExceptions {
								return val.NoneVal()
							}
							cfut := child
							if len(cargs) > 0 {
								cfut = cargs[0]
							}
							if ef, eok := val.LookupAttrOptional(cctx, cfut, excName); eok && !ef.IsNone() {
								fexc := cctx.Call(ef, nil, nil)
								if cctx.HasException() {
									fexc = cctx.ActiveException
									cctx.ClearException()
								}
								if !fexc.IsNone() && fexc.HeaderPtr() != nil {
									if returnExceptions {
										results[idx] = fexc
									} else {
										failed = true
										if se, seok := val.LookupAttrOptional(cctx, aggFut, setExcName); seok {
											cctx.Call(se, []val.Value{fexc}, nil)
											if cctx.HasException() {
												cctx.ClearException()
											}
										}
										return val.NoneVal()
									}
									remaining--
									if remaining == 0 {
										if sr, srok := val.LookupAttrOptional(cctx, aggFut, setResName); srok {
											cctx.Call(sr, []val.Value{val.NewListVal(results...)}, nil)
											if cctx.HasException() {
												cctx.ClearException()
											}
										}
									}
									return val.NoneVal()
								}
							}
							if rf, rok := val.LookupAttrOptional(cctx, cfut, resName); rok && !rf.IsNone() {
								results[idx] = cctx.Call(rf, nil, nil)
								if cctx.HasException() {
									rexc := cctx.ActiveException
									cctx.ClearException()
									if returnExceptions {
										results[idx] = rexc
									} else {
										failed = true
										if se, seok := val.LookupAttrOptional(cctx, aggFut, setExcName); seok {
											cctx.Call(se, []val.Value{rexc}, nil)
											if cctx.HasException() {
												cctx.ClearException()
											}
										}
										return val.NoneVal()
									}
								}
							} else {
								results[idx] = val.NoneVal()
							}
							remaining--
							if remaining == 0 {
								if sr, srok := val.LookupAttrOptional(cctx, aggFut, setResName); srok {
									cctx.Call(sr, []val.Value{val.NewListVal(results...)}, nil)
									if cctx.HasException() {
										cctx.ClearException()
									}
								}
							}
							return val.NoneVal()
						})
						if addCB, aok := val.LookupAttrOptional(ctx, child, addCBName); aok && !addCB.IsNone() {
							ctx.Call(addCB, []val.Value{cb}, nil)
							if ctx.HasException() {
								return val.NoneVal()
							}
						}
					}
					return aggFut
				}
			}
		}

		loop := GetCurrentEventLoopCtx(ctx)
		if loop == nil {
			loop = NewEventLoop(e, e.asyncMode)
			SetCurrentEventLoop(loop)
		}

		n := len(posArgs)
		results := make([]val.Value, n)
		var mu sync.Mutex
		remaining := n
		hasFailed := false

		for i, aw := range posArgs {
			idx := i
			var childFut *val.PyFuture

			switch {
			case aw.IsCoroutine():
				var parent *val.PyContext
				if ctx != nil && ctx.VM != nil {
					parent = ctx.VM.(*VM).ActiveContext()
				}
				task := loop.CreateTaskIn(aw, parent)
				childFut = &task.Future
			case aw.IsTask():
				childFut = &aw.AsTask().Future
			case aw.IsFuture():
				childFut = aw.AsFuture()
			case aw.Type().Slots.TpIterNext != nil:
				var parent *val.PyContext
				if ctx != nil && ctx.VM != nil {
					parent = ctx.VM.(*VM).ActiveContext()
				}
				task := loop.CreateTaskFromAwaitableIn(aw, parent)
				childFut = &task.Future
			default:
				results[idx] = aw
				remaining--
				if remaining == 0 {
					fut.SetResult(val.NewListVal(results...))
				}
				continue
			}

			childFut.AddDoneCallback(func(v val.Value) {
				mu.Lock()
				defer mu.Unlock()

				if hasFailed && !returnExceptions {
					return
				}

				res, exc := childFut.Result()
				if !exc.IsNone() && exc.HeaderPtr() != nil {
					if returnExceptions {
						results[idx] = exc
					} else {
						hasFailed = true
						fut.SetException(exc)
						return
					}
				} else {
					results[idx] = res
				}

				remaining--
				if remaining == 0 {
					fut.SetResult(val.NewListVal(results...))
				}
			})
		}

		return futVal
	}))

	// asyncio.open_connection(host, port)
	mod.Dict.Set(val.InternString("open_connection"), val.NewBuiltinFuncVal("open_connection", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "open_connection() takes at least 2 arguments"))
			return val.NoneVal()
		}
		host := args[0].AsString()
		port := int(args[1].AsInt64())

		futVal := val.NewFutureVal()
		fut := futVal.AsFuture()

		go func() {
			addr := net.JoinHostPort(host, strconv.Itoa(port))
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				fut.SetException(val.NewException(val.RuntimeErrorType, err.Error()))
				return
			}
			readerVal := newPyStreamReader(conn)
			writerVal := newPyStreamWriter(conn)
			fut.SetResult(val.NewTupleVal(readerVal, writerVal))
		}()

		return futVal
	}))

	// asyncio.start_server(client_connected_cb, host, port)
	mod.Dict.Set(val.InternString("start_server"), val.NewBuiltinFuncVal("start_server", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, "start_server() takes at least 3 arguments"))
			return val.NoneVal()
		}
		cb := args[0]
		host := args[1].AsString()
		port := int(args[2].AsInt64())

		futVal := val.NewFutureVal()
		fut := futVal.AsFuture()

		loop := GetCurrentEventLoopCtx(ctx)
		if loop == nil {
			loop = NewEventLoop(e, e.asyncMode)
			SetCurrentEventLoop(loop)
		}

		go func() {
			addr := net.JoinHostPort(host, strconv.Itoa(port))
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				fut.SetException(val.NewException(val.RuntimeErrorType, err.Error()))
				return
			}

			// Format socket info
			var sockTuples []val.Value
			if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
				sockTuples = append(sockTuples, val.NewTupleVal(val.NewStringVal(tcpAddr.IP.String()), val.Int64Val(int64(tcpAddr.Port))))
			}

			srv := &pyServer{
				inst: val.PyInstance{
					Header: val.ObjectHeader{Kind: val.KindInstance, Type: ServerType},
					Shape:  ServerType.RootShape,
				},
				ln:       ln,
				sockets:  val.NewListVal(sockTuples...),
				doneChan: make(chan struct{}),
			}
			srvVal := val.ObjectVal(&srv.inst.Header)

			// Accept loop on Go netpoll
			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						break
					}
					rVal := newPyStreamReader(conn)
					wVal := newPyStreamWriter(conn)
					loop.ScheduleCallback(cb, rVal, wVal)
				}
			}()

			fut.SetResult(srvVal)
		}()

		return futVal
	}))

	// Event loop policy & management
	abstractPolicyType := val.MustNewType("AbstractEventLoopPolicy", []*val.PyType{val.ObjectType}, nil)
	abstractPolicyType.Dict.Set(val.InternString("__module__"), val.InternString("asyncio"))
	for _, mname := range []string{"get_event_loop", "set_event_loop", "new_event_loop", "get_child_watcher", "set_child_watcher"} {
		mn := mname
		abstractPolicyType.Dict.Set(val.InternString(mn), val.NewBuiltinFuncVal(mn, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			ctx.Raise(val.NewException(val.NotImplementedErrorType, mn))
			return val.NoneVal()
		}))
	}
	abstractPolicyType.InvalidateVersion()
	mod.Dict.Set(val.InternString("AbstractEventLoopPolicy"), val.TypeVal(abstractPolicyType))

	defaultPolicyType := val.MustNewType("_DefaultEventLoopPolicy", []*val.PyType{abstractPolicyType}, nil)
	defaultPolicyType.Dict.Set(val.InternString("__module__"), val.InternString("asyncio"))
	defaultPolicyType.Dict.Set(val.InternString("get_event_loop"), val.NewBuiltinFuncVal("get_event_loop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if ctx != nil && ctx.VM != nil {
			if vmInst, ok := ctx.VM.(*VM); ok && !vmInst.extEventLoop.IsNone() && vmInst.extEventLoop.HeaderPtr() != nil {
				return vmInst.extEventLoop
			}
		}
		loop := GetCurrentEventLoopCtx(ctx)
		if loop == nil {
			var curVM *VM
			if ctx != nil && ctx.VM != nil {
				curVM, _ = ctx.VM.(*VM)
			}
			var prevLoop *EventLoop
			if curVM != nil {
				prevLoop = curVM.EventLoop()
			}
			loop = NewEventLoopWithVM(e, e.asyncMode, curVM)
			if curVM != nil && prevLoop != nil {
				curVM.SetEventLoop(prevLoop)
			}
			SetCurrentEventLoop(loop)
		}
		return newPyEventLoopVal(loop)
	}))
	defaultPolicyType.Dict.Set(val.InternString("new_event_loop"), val.NewBuiltinFuncVal("new_event_loop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		var curVM *VM
		if ctx != nil && ctx.VM != nil {
			curVM, _ = ctx.VM.(*VM)
		}
		var prevLoop *EventLoop
		if curVM != nil {
			prevLoop = curVM.EventLoop()
		}
		loop := NewEventLoopWithVM(e, e.asyncMode, curVM)
		if curVM != nil && prevLoop != nil {
			curVM.SetEventLoop(prevLoop)
		}
		return newPyEventLoopVal(loop)
	}))
	defaultPolicyType.Dict.Set(val.InternString("set_event_loop"), val.NewBuiltinFuncVal("set_event_loop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewTypeError("set_event_loop() missing 1 required positional argument: 'loop'"))
			return val.NoneVal()
		}
		loopVal := args[1]
		var vmInst *VM
		if ctx != nil && ctx.VM != nil {
			vmInst, _ = ctx.VM.(*VM)
		}
		if loopVal.IsNone() {
			SetCurrentEventLoop(nil)
			if vmInst != nil {
				vmInst.extEventLoop = val.NoneVal()
			}
			return val.NoneVal()
		}
		if loopVal.HeaderPtr() != nil && loopVal.Type() == EventLoopType {
			pe := (*pyEventLoop)(val.AsPointer(loopVal))
			SetCurrentEventLoop(pe.loop)
			if vmInst != nil {
				vmInst.extEventLoop = val.NoneVal()
			}
			return val.NoneVal()
		}
		if vmInst != nil {
			vmInst.extEventLoop = loopVal
		}
		return val.NoneVal()
	}))
	defaultPolicyType.InvalidateVersion()

	var policyMu sync.Mutex
	defaultPolicyVal := val.NewInstanceOfType(defaultPolicyType)
	currentPolicyVal := defaultPolicyVal

	getRunningLoopVal := func(ctx *val.ExecContext) val.Value {
		if ctx != nil && ctx.VM != nil {
			if v, ok := ctx.VM.(*VM); ok {
				if !v.extEventLoop.IsNone() && v.extEventLoop.HeaderPtr() != nil {
					return v.extEventLoop
				}
				if loop := v.EventLoop(); loop != nil && loop.IsRunning() {
					return newPyEventLoopVal(loop)
				}
			}
		}
		return val.NoneVal()
	}

	mod.Dict.Set(val.InternString("get_event_loop_policy"), val.NewBuiltinFuncVal("get_event_loop_policy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		policyMu.Lock()
		p := currentPolicyVal
		policyMu.Unlock()
		return p
	}))

	mod.Dict.Set(val.InternString("set_event_loop_policy"), val.NewBuiltinFuncVal("set_event_loop_policy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewTypeError("set_event_loop_policy() missing 1 required positional argument: 'policy'"))
			return val.NoneVal()
		}
		p := args[0]
		if p.IsNone() {
			policyMu.Lock()
			currentPolicyVal = defaultPolicyVal
			policyMu.Unlock()
			return val.NoneVal()
		}
		if !val.IsInstance(p, abstractPolicyType) {
			ctx.Raise(val.NewTypeError("policy must be an instance of AbstractEventLoopPolicy or None"))
			return val.NoneVal()
		}
		policyMu.Lock()
		currentPolicyVal = p
		policyMu.Unlock()
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("_get_running_loop"), val.NewBuiltinFuncVal("_get_running_loop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return getRunningLoopVal(ctx)
	}))

	mod.Dict.Set(val.InternString("_set_running_loop"), val.NewBuiltinFuncVal("_set_running_loop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewTypeError("_set_running_loop() missing 1 required positional argument: 'loop'"))
			return val.NoneVal()
		}
		loopVal := args[0]
		if ctx != nil && ctx.VM != nil {
			if v, ok := ctx.VM.(*VM); ok {
				switch {
				case loopVal.IsNone():
					v.extEventLoop = val.NoneVal()
					if cur := v.EventLoop(); cur != nil && !cur.IsRunning() {
						v.SetEventLoop(nil)
					}
				case loopVal.HeaderPtr() != nil && loopVal.Type() == EventLoopType:
					v.extEventLoop = val.NoneVal()
					v.SetEventLoop((*pyEventLoop)(val.AsPointer(loopVal)).loop)
				default:
					v.extEventLoop = loopVal
				}
			}
		}
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("get_running_loop"), val.NewBuiltinFuncVal("get_running_loop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		res := getRunningLoopVal(ctx)
		if res.IsNone() {
			ctx.Raise(val.NewRuntimeError("no running event loop"))
			return val.NoneVal()
		}
		return res
	}))

	mod.Dict.Set(val.InternString("get_event_loop"), val.NewBuiltinFuncVal("get_event_loop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if cur := getRunningLoopVal(ctx); !cur.IsNone() {
			return cur
		}
		policyMu.Lock()
		p := currentPolicyVal
		policyMu.Unlock()
		fn, ok := val.LookupAttrOptional(ctx, p, val.InternString("get_event_loop"))
		if !ok || fn.IsNone() {
			ctx.Raise(val.NewTypeError("event loop policy has no get_event_loop method"))
			return val.NoneVal()
		}
		return ctx.Call(fn, nil, nil)
	}))

	mod.Dict.Set(val.InternString("new_event_loop"), val.NewBuiltinFuncVal("new_event_loop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		policyMu.Lock()
		p := currentPolicyVal
		policyMu.Unlock()
		fn, ok := val.LookupAttrOptional(ctx, p, val.InternString("new_event_loop"))
		if !ok || fn.IsNone() {
			ctx.Raise(val.NewTypeError("event loop policy has no new_event_loop method"))
			return val.NoneVal()
		}
		return ctx.Call(fn, nil, nil)
	}))

	mod.Dict.Set(val.InternString("set_event_loop"), val.NewBuiltinFuncVal("set_event_loop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		var loopArg = val.NoneVal()
		if len(args) >= 1 {
			loopArg = args[0]
		}
		policyMu.Lock()
		p := currentPolicyVal
		policyMu.Unlock()
		fn, ok := val.LookupAttrOptional(ctx, p, val.InternString("set_event_loop"))
		if !ok || fn.IsNone() {
			ctx.Raise(val.NewTypeError("event loop policy has no set_event_loop method"))
			return val.NoneVal()
		}
		return ctx.Call(fn, []val.Value{loopArg}, nil)
	}))

	// Abstract & base loop/protocol/transport classes
	mod.Dict.Set(val.InternString("AbstractEventLoop"), val.TypeVal(EventLoopType))
	mod.Dict.Set(val.InternString("BaseEventLoop"), val.TypeVal(EventLoopType))
	mod.Dict.Set(val.InternString("SelectorEventLoop"), val.TypeVal(EventLoopType))
	mod.Dict.Set(val.InternString("EventLoop"), val.TypeVal(EventLoopType))
	for _, clsName := range []string{
		"BaseProtocol", "Protocol", "BufferedProtocol", "DatagramProtocol", "SubprocessProtocol",
		"BaseTransport", "ReadTransport", "WriteTransport", "Transport", "DatagramTransport", "SubprocessTransport",
		"Handle", "TimerHandle", "AbstractChildWatcher",
	} {
		t := val.MustNewType(clsName, []*val.PyType{val.ObjectType}, nil)
		t.Dict.Set(val.InternString("__module__"), val.InternString("asyncio"))
		t.InvalidateVersion()
		mod.Dict.Set(val.InternString(clsName), val.TypeVal(t))
	}

	// Python 3.12+ eager_task_factory (real PyFunction so __code__ is a CodeType)
	eagerCO := &CodeObject{
		Header:   val.ObjectHeader{Kind: val.KindCode, Type: val.CodeType},
		Name:     "eager_task_factory",
		QualName: "eager_task_factory",
		FileName: "<asyncio>",
		Flags:    CO_OPTIMIZED | CO_NEWLOCALS | CO_VARKEYWORDS,
	}
	eagerFn := &val.PyFunction{
		Header:  val.ObjectHeader{Kind: val.KindFunction, Type: val.FunctionType},
		Name:    "eager_task_factory",
		Code:    NewCodeVal(eagerCO),
		Globals: mod.Dict,
	}
	mod.Dict.Set(val.InternString("eager_task_factory"), val.ObjectVal(&eagerFn.Header))
	mod.Dict.Set(val.InternString("create_eager_task_factory"), val.NewBuiltinFuncVal("create_eager_task_factory", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.ObjectVal(&eagerFn.Header)
	}))

	// Python 3.14+ async stack introspection hooks
	mod.Dict.Set(val.InternString("future_add_to_awaited_by"), val.NewBuiltinFuncVal("future_add_to_awaited_by", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	mod.Dict.Set(val.InternString("future_discard_from_awaited_by"), val.NewBuiltinFuncVal("future_discard_from_awaited_by", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))

	// Submodules
	mod.Dict.Set(val.InternString("futures"), e.createAsyncioFuturesModule())
	mod.Dict.Set(val.InternString("subprocess"), e.createAsyncioSubprocessModule())

	mod.Dict.Set(val.InternString("FIRST_COMPLETED"), val.InternString("FIRST_COMPLETED"))
	mod.Dict.Set(val.InternString("FIRST_EXCEPTION"), val.InternString("FIRST_EXCEPTION"))
	mod.Dict.Set(val.InternString("ALL_COMPLETED"), val.InternString("ALL_COMPLETED"))

	mod.Dict.Set(val.InternString("iscoroutine"), val.NewBuiltinFuncVal("iscoroutine", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsCoroutine())
	}))

	mod.Dict.Set(val.InternString("shield"), val.NewBuiltinFuncVal("shield", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "shield() missing 1 required positional argument: 'arg'"))
			return val.NoneVal()
		}
		ensureFn, _ := mod.Dict.Get(val.InternString("ensure_future"))
		return ctx.Invoke1(ensureFn, args[0])
	}))

	mod.Dict.Set(val.InternString("wait"), val.NewBuiltinFuncVal("wait", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "wait() missing 1 required positional argument: 'fs'"))
			return val.NoneVal()
		}
		timeoutVal := val.NoneVal()
		hasTimeout := false
		returnWhen := "ALL_COMPLETED"
		for i, kw := range kwnames {
			v := args[len(args)-len(kwnames)+i]
			switch kw.AsString() {
			case "timeout":
				timeoutVal = v
				hasTimeout = true
			case "return_when":
				if v.IsAnyString() {
					returnWhen = v.AsString()
				}
			}
		}
		rawItems := val.ExtractIterableItems(ctx, args[0])
		if ctx != nil && ctx.HasException() {
			return val.NoneVal()
		}
		if len(rawItems) == 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "Set of Tasks/Futures is empty."))
			return val.NoneVal()
		}
		loop := GetCurrentEventLoopCtx(ctx)
		if loop == nil {
			loop = NewEventLoop(e, e.asyncMode)
			SetCurrentEventLoop(loop)
		}
		var parent *val.PyContext
		if ctx != nil && ctx.VM != nil {
			parent = ctx.VM.(*VM).ActiveContext()
		}
		type waitItem struct {
			val  val.Value
			fut  *val.PyFuture
			done bool
		}
		items := make([]*waitItem, 0, len(rawItems))
		for _, it := range rawItems {
			var childFut *val.PyFuture
			orig := it
			switch {
			case it.IsTask():
				childFut = &it.AsTask().Future
			case it.IsFuture():
				childFut = it.AsFuture()
			case it.IsCoroutine():
				t := loop.CreateTaskIn(it, parent)
				childFut = &t.Future
				orig = val.ObjectVal(&t.Header)
			case it.HeaderPtr() != nil && it.Type() != nil && it.Type().Slots.TpIterNext != nil:
				t := loop.CreateTaskFromAwaitableIn(it, parent)
				childFut = &t.Future
				orig = val.ObjectVal(&t.Header)
			default:
				continue
			}
			items = append(items, &waitItem{val: orig, fut: childFut, done: childFut.IsDone()})
		}
		if len(items) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "Passing coroutines is forbidden, use tasks explicitly."))
			return val.NoneVal()
		}
		outerVal := val.NewFutureVal()
		outer := outerVal.AsFuture()
		var mu sync.Mutex
		finished := false
		remaining := 0
		for _, wi := range items {
			if !wi.done {
				remaining++
			}
		}
		buildSets := func() (val.Value, val.Value) {
			done := val.NewSetVal()
			pending := val.NewSetVal()
			for _, wi := range items {
				if wi.done {
					done.AsSet().Add(wi.val)
				} else {
					pending.AsSet().Add(wi.val)
				}
			}
			return done, pending
		}
		resolve := func() {
			mu.Lock()
			if finished {
				mu.Unlock()
				return
			}
			finished = true
			done, pending := buildSets()
			mu.Unlock()
			outer.SetResult(val.NewTupleVal(done, pending))
		}
		checkComplete := func() {
			mu.Lock()
			if finished {
				mu.Unlock()
				return
			}
			need := false
			switch returnWhen {
			case "FIRST_COMPLETED":
				for _, wi := range items {
					if wi.done {
						need = true
						break
					}
				}
			case "FIRST_EXCEPTION":
				for _, wi := range items {
					if wi.done {
						_, exc := wi.fut.Result()
						if !exc.IsNone() && exc.HeaderPtr() != nil && !wi.fut.IsCancelled() {
							need = true
							break
						}
					}
				}
				if !need && remaining == 0 {
					need = true
				}
			default:
				need = remaining == 0
			}
			if need {
				finished = true
				done, pending := buildSets()
				mu.Unlock()
				outer.SetResult(val.NewTupleVal(done, pending))
				return
			}
			mu.Unlock()
		}
		if hasTimeout && !timeoutVal.IsNone() {
			var secs float64
			switch {
			case timeoutVal.IsFloat64():
				secs = timeoutVal.AsFloat64()
			case timeoutVal.IsInt64():
				secs = float64(timeoutVal.AsInt64())
			}
			if secs <= 0 {
				resolve()
				return outerVal
			}
			timer := time.AfterFunc(time.Duration(secs*float64(time.Second)), func() {
				resolve()
			})
			outer.AddDoneCallback(func(v val.Value) { timer.Stop() })
		}
		for _, wi := range items {
			w := wi
			w.fut.AddDoneCallback(func(v val.Value) {
				mu.Lock()
				changed := false
				if !w.done {
					w.done = true
					if remaining > 0 {
						remaining--
					}
					changed = true
				}
				mu.Unlock()
				if changed {
					checkComplete()
				}
			})
		}
		for _, wi := range items {
			if !wi.done && wi.fut.IsDone() {
				mu.Lock()
				if !wi.done {
					wi.done = true
					if remaining > 0 {
						remaining--
					}
				}
				mu.Unlock()
			}
		}
		checkComplete()
		return outerVal
	}))

	mod.Dict.Set(val.InternString("wrap_future"), val.NewBuiltinFuncVal("wrap_future", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "wrap_future() missing 1 required positional argument: 'future'"))
			return val.NoneVal()
		}
		if args[0].IsFuture() || args[0].IsTask() {
			return args[0]
		}
		return val.NewFutureVal()
	}))

	mod.Dict.Set(val.InternString("run_coroutine_threadsafe"), val.NewBuiltinFuncVal("run_coroutine_threadsafe", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "run_coroutine_threadsafe() takes 2 positional arguments"))
			return val.NoneVal()
		}
		var loop *EventLoop
		if args[1].HeaderPtr() != nil && args[1].Type() == EventLoopType {
			loop = (*pyEventLoop)(val.AsPointer(args[1])).loop
		}
		if loop == nil {
			loop = NewEventLoop(e, e.asyncMode)
		}
		futVal := val.NewFutureVal()
		go func() {
			res, err := loop.RunUntilComplete(args[0])
			if err != nil {
				futVal.AsFuture().SetException(panicToPyException(err))
			} else {
				futVal.AsFuture().SetResult(res)
			}
		}()
		return futVal
	}))

	mod.Dict.Set(val.InternString("base_events"), e.createAsyncioBaseEventsModule())

	// Helper to set execution mode from Python
	mod.Dict.Set(val.InternString("set_mode"), val.NewBuiltinFuncVal("set_mode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "set_mode() takes exactly 1 argument"))
			return val.NoneVal()
		}
		modeStr := args[0].AsString()
		if modeStr == "multicore" {
			e.SetAsyncMode(AsyncModeMultiCore)
		} else {
			e.SetAsyncMode(AsyncModeSingleThread)
		}
		return val.NoneVal()
	}))

	return modVal
}

// createAsyncioFuturesModule builds the asyncio.futures submodule.
func (e *Engine) createAsyncioFuturesModule() val.Value {
	initAsyncIOTypes()
	modVal := val.NewModuleVal("asyncio.futures", "")
	mod := modVal.AsModule()
	mod.Package = "asyncio"
	mod.Dict.Set(val.InternString("Future"), val.TypeVal(val.FutureType))
	mod.Dict.Set(val.InternString("isfuture"), val.NewBuiltinFuncVal("isfuture", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsFuture() || args[0].IsTask())
	}))
	return modVal
}

// createAsyncioSubprocessModule builds the asyncio.subprocess submodule.
func (e *Engine) createAsyncioSubprocessModule() val.Value {
	initAsyncIOTypes()
	modVal := val.NewModuleVal("asyncio.subprocess", "")
	mod := modVal.AsModule()
	mod.Package = "asyncio"
	mod.Dict.Set(val.InternString("PIPE"), val.Int64Val(-1))
	mod.Dict.Set(val.InternString("STDOUT"), val.Int64Val(-2))
	mod.Dict.Set(val.InternString("DEVNULL"), val.Int64Val(-3))
	for _, clsName := range []string{"SubprocessStreamProtocol", "Process"} {
		t := val.MustNewType(clsName, []*val.PyType{val.ObjectType}, nil)
		t.Dict.Set(val.InternString("__module__"), val.InternString("asyncio.subprocess"))
		t.InvalidateVersion()
		mod.Dict.Set(val.InternString(clsName), val.TypeVal(t))
	}
	return modVal
}

// createAsyncioBaseEventsModule builds the asyncio.base_events submodule.
func (e *Engine) createAsyncioBaseEventsModule() val.Value {
	initAsyncIOTypes()
	modVal := val.NewModuleVal("asyncio.base_events", "")
	mod := modVal.AsModule()
	mod.Package = "asyncio"
	mod.Dict.Set(val.InternString("BaseEventLoop"), val.TypeVal(EventLoopType))
	mod.Dict.Set(val.InternString("_run_until_complete_cb"), val.NewBuiltinFuncVal("_run_until_complete_cb", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.NoneVal()
		}
		fut := args[0]
		if getLoopFn, ok := val.LookupAttrOptional(ctx, fut, val.InternString("get_loop")); ok {
			loopVal := ctx.Call(getLoopFn, nil, nil)
			if !ctx.HasException() {
				if stopFn, ok := val.LookupAttrOptional(ctx, loopVal, val.InternString("stop")); ok {
					ctx.Call(stopFn, nil, nil)
				}
			}
		}
		return val.NoneVal()
	}))
	return modVal
}

// bytes.Buffer helper
var _ = bytes.Buffer{}
