package vm

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	AsyncTransportType *val.PyType
	AsyncServerType    *val.PyType
	AsyncSocketType    *val.PyType
	asyncNetOnce       sync.Once
)

// pyAsyncSocket exposes a socket-compatible view over a Go net.Conn or net.Listener.
type pyAsyncSocket struct {
	inst   val.PyInstance
	conn   net.Conn
	ln     net.Listener
	mu     sync.Mutex
	closed bool
	family int64
}

// pyAsyncTransport implements an asyncio Transport over a net.Conn.
type pyAsyncTransport struct {
	inst       val.PyInstance
	conn       net.Conn
	loop       *EventLoop
	mu         sync.Mutex
	cond       *sync.Cond
	protocol   val.Value
	sockVal    val.Value
	closing    bool
	readPaused bool
	lostOnce   sync.Once
	started    bool
	aborted    bool
	writeLimit int
}

// pyAsyncServer implements an asyncio Server.
type pyAsyncServer struct {
	inst        val.PyInstance
	loop        *EventLoop
	ln          net.Listener
	mu          sync.Mutex
	closed      bool
	serving     bool
	done        chan struct{}
	socketsVal  val.Value
	waiters     []*val.PyFuture
	connections []*pyAsyncTransport
}

func initAsyncNetTypes() {
	asyncNetOnce.Do(func() {
		AsyncSocketType = val.MustNewType("_AsyncSocket", []*val.PyType{val.ObjectType}, nil)
		AsyncSocketType.Dict.Set(val.InternString("__module__"), val.InternString("asyncio"))
		AsyncSocketType.Dict.Set(val.InternString("family"), val.NewPropertyVal(val.NewBuiltinFuncVal("_AsyncSocket.family", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 || !args[0].IsInstance() {
				return val.Int64Val(0)
			}
			s := (*pyAsyncSocket)(val.AsPointer(args[0]))
			return val.Int64Val(s.family)
		}), val.Value{}, val.Value{}))
		AsyncSocketType.Dict.Set(val.InternString("type"), val.NewPropertyVal(val.NewBuiltinFuncVal("_AsyncSocket.type", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.Int64Val(1)
		}), val.Value{}, val.Value{}))
		AsyncSocketType.Dict.Set(val.InternString("proto"), val.NewPropertyVal(val.NewBuiltinFuncVal("_AsyncSocket.proto", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.Int64Val(0)
		}), val.Value{}, val.Value{}))
		AsyncSocketType.Dict.Set(val.InternString("fileno"), val.NewBuiltinFuncVal("_AsyncSocket.fileno", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.Int64Val(-1)
			}
			s := (*pyAsyncSocket)(val.AsPointer(args[0]))
			return val.Int64Val(s.fileno())
		}))
		AsyncSocketType.Dict.Set(val.InternString("getsockname"), val.NewBuiltinFuncVal("_AsyncSocket.getsockname", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			s := (*pyAsyncSocket)(val.AsPointer(args[0]))
			if s.conn != nil {
				return netAddrToPy(s.conn.LocalAddr())
			}
			if s.ln != nil {
				return netAddrToPy(s.ln.Addr())
			}
			return val.NoneVal()
		}))
		AsyncSocketType.Dict.Set(val.InternString("getpeername"), val.NewBuiltinFuncVal("_AsyncSocket.getpeername", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			s := (*pyAsyncSocket)(val.AsPointer(args[0]))
			if s.conn == nil {
				ctx.Raise(val.NewException(val.OSErrorType, "Transport endpoint is not connected"))
				return val.NoneVal()
			}
			return netAddrToPy(s.conn.RemoteAddr())
		}))
		AsyncSocketType.Dict.Set(val.InternString("setsockopt"), val.NewBuiltinFuncVal("_AsyncSocket.setsockopt", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NoneVal()
		}))
		AsyncSocketType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("_AsyncSocket.close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				(*pyAsyncSocket)(val.AsPointer(args[0])).close()
			}
			return val.NoneVal()
		}))
		AsyncSocketType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("_AsyncSocket.__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NewStringVal("<asyncio socket>")
		}))
		AsyncSocketType.InvalidateVersion()

		AsyncTransportType = val.MustNewType("_AsyncTransport", []*val.PyType{val.ObjectType}, nil)
		AsyncTransportType.Dict.Set(val.InternString("__module__"), val.InternString("asyncio"))
		AsyncTransportType.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("_AsyncTransport.write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewTypeError("write() takes 1 argument"))
				return val.NoneVal()
			}
			t := (*pyAsyncTransport)(val.AsPointer(args[0]))
			data, ok := asyncPyBytes(ctx, args[1])
			if !ok {
				return val.NoneVal()
			}
			t.writeBytes(data)
			return val.NoneVal()
		}))
		AsyncTransportType.Dict.Set(val.InternString("writelines"), val.NewBuiltinFuncVal("_AsyncTransport.writelines", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NoneVal()
			}
			t := (*pyAsyncTransport)(val.AsPointer(args[0]))
			var buf []byte
			for _, chunk := range val.ExtractIterableItems(ctx, args[1]) {
				if ctx != nil && ctx.HasException() {
					return val.NoneVal()
				}
				if b, ok := asyncPyBytes(ctx, chunk); ok {
					buf = append(buf, b...)
				}
			}
			if len(buf) > 0 {
				t.writeBytes(buf)
			}
			return val.NoneVal()
		}))
		AsyncTransportType.Dict.Set(val.InternString("write_eof"), val.NewBuiltinFuncVal("_AsyncTransport.write_eof", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				t := (*pyAsyncTransport)(val.AsPointer(args[0]))
				if cw, ok := t.conn.(interface{ CloseWrite() error }); ok {
					_ = cw.CloseWrite()
				}
			}
			return val.NoneVal()
		}))
		AsyncTransportType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("_AsyncTransport.close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				(*pyAsyncTransport)(val.AsPointer(args[0])).closeTransport(false)
			}
			return val.NoneVal()
		}))
		AsyncTransportType.Dict.Set(val.InternString("abort"), val.NewBuiltinFuncVal("_AsyncTransport.abort", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				(*pyAsyncTransport)(val.AsPointer(args[0])).closeTransport(true)
			}
			return val.NoneVal()
		}))
		AsyncTransportType.Dict.Set(val.InternString("is_closing"), val.NewBuiltinFuncVal("_AsyncTransport.is_closing", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.BoolVal(true)
			}
			t := (*pyAsyncTransport)(val.AsPointer(args[0]))
			t.mu.Lock()
			v := t.closing || t.aborted
			t.mu.Unlock()
			return val.BoolVal(v)
		}))
		AsyncTransportType.Dict.Set(val.InternString("set_protocol"), val.NewBuiltinFuncVal("_AsyncTransport.set_protocol", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 2 {
				t := (*pyAsyncTransport)(val.AsPointer(args[0]))
				t.mu.Lock()
				t.protocol = args[1]
				t.mu.Unlock()
			}
			return val.NoneVal()
		}))
		AsyncTransportType.Dict.Set(val.InternString("get_protocol"), val.NewBuiltinFuncVal("_AsyncTransport.get_protocol", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				t := (*pyAsyncTransport)(val.AsPointer(args[0]))
				t.mu.Lock()
				p := t.protocol
				t.mu.Unlock()
				return p
			}
			return val.NoneVal()
		}))
		AsyncTransportType.Dict.Set(val.InternString("pause_reading"), val.NewBuiltinFuncVal("_AsyncTransport.pause_reading", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				t := (*pyAsyncTransport)(val.AsPointer(args[0]))
				t.mu.Lock()
				t.readPaused = true
				t.mu.Unlock()
			}
			return val.NoneVal()
		}))
		AsyncTransportType.Dict.Set(val.InternString("resume_reading"), val.NewBuiltinFuncVal("_AsyncTransport.resume_reading", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				t := (*pyAsyncTransport)(val.AsPointer(args[0]))
				t.mu.Lock()
				t.readPaused = false
				if t.cond != nil {
					t.cond.Broadcast()
				}
				t.mu.Unlock()
			}
			return val.NoneVal()
		}))
		AsyncTransportType.Dict.Set(val.InternString("set_write_buffer_limits"), val.NewBuiltinFuncVal("_AsyncTransport.set_write_buffer_limits", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				t := (*pyAsyncTransport)(val.AsPointer(args[0]))
				t.mu.Lock()
				t.writeLimit = 0
				t.mu.Unlock()
			}
			return val.NoneVal()
		}))
		AsyncTransportType.Dict.Set(val.InternString("get_write_buffer_size"), val.NewBuiltinFuncVal("_AsyncTransport.get_write_buffer_size", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.Int64Val(0)
		}))
		AsyncTransportType.Dict.Set(val.InternString("can_write_eof"), val.NewBuiltinFuncVal("_AsyncTransport.can_write_eof", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.BoolVal(true)
		}))
		AsyncTransportType.Dict.Set(val.InternString("get_extra_info"), val.NewBuiltinFuncVal("_AsyncTransport.get_extra_info", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NoneVal()
			}
			t := (*pyAsyncTransport)(val.AsPointer(args[0]))
			def := val.NoneVal()
			if len(args) >= 3 {
				def = args[2]
			}
			name := args[1].AsString()
			switch name {
			case "socket":
				if t.sockVal.HeaderPtr() != nil {
					return t.sockVal
				}
				return def
			case "peername":
				if t.conn != nil && t.conn.RemoteAddr() != nil {
					return netAddrToPy(t.conn.RemoteAddr())
				}
				return def
			case "sockname":
				if t.conn != nil && t.conn.LocalAddr() != nil {
					return netAddrToPy(t.conn.LocalAddr())
				}
				return def
			case "sslcontext", "ssl_object", "compression", "cipher":
				return def
			default:
				return def
			}
		}))
		AsyncTransportType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("_AsyncTransport.__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NewStringVal("<asyncio.Transport>")
		}))
		AsyncTransportType.InvalidateVersion()

		AsyncServerType = val.MustNewType("_AsyncServer", []*val.PyType{val.ObjectType}, nil)
		AsyncServerType.Dict.Set(val.InternString("__module__"), val.InternString("asyncio"))
		AsyncServerType.Dict.Set(val.InternString("sockets"), val.NewPropertyVal(val.NewBuiltinFuncVal("_AsyncServer.sockets", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			return (*pyAsyncServer)(val.AsPointer(args[0])).socketsVal
		}), val.Value{}, val.Value{}))
		AsyncServerType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("_AsyncServer.close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 {
				(*pyAsyncServer)(val.AsPointer(args[0])).close()
			}
			return val.NoneVal()
		}))
		AsyncServerType.Dict.Set(val.InternString("wait_closed"), val.NewBuiltinFuncVal("_AsyncServer.wait_closed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewFutureVal()
			}
			return (*pyAsyncServer)(val.AsPointer(args[0])).waitClosed()
		}))
		AsyncServerType.Dict.Set(val.InternString("serve_forever"), val.NewBuiltinFuncVal("_AsyncServer.serve_forever", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewFutureVal()
			}
			s := (*pyAsyncServer)(val.AsPointer(args[0]))
			fut := val.NewFutureVal()
			go func() {
				<-s.done
				fut.AsFuture().SetResult(val.NoneVal())
			}()
			return fut
		}))
		AsyncServerType.Dict.Set(val.InternString("start_serving"), val.NewBuiltinFuncVal("_AsyncServer.start_serving", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NewFutureVal()
		}))
		AsyncServerType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("_AsyncServer.__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NewStringVal("<asyncio.Server>")
		}))
		AsyncServerType.InvalidateVersion()
	})
}

func newAsyncSocketVal(conn net.Conn, ln net.Listener) val.Value {
	initAsyncNetTypes()
	family := int64(2)
	if conn != nil {
		if ta, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
			if ta.IP.To4() == nil {
				family = 10
			}
		}
	} else if ln != nil {
		if ta, ok := ln.Addr().(*net.TCPAddr); ok {
			if ta.IP.To4() == nil {
				family = 10
			}
		}
	}
	s := &pyAsyncSocket{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: AsyncSocketType},
			Shape:  AsyncSocketType.RootShape,
		},
		conn:   conn,
		ln:     ln,
		family: family,
	}
	return val.ObjectVal(&s.inst.Header)
}

func (s *pyAsyncSocket) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	if s.conn != nil {
		_ = s.conn.Close()
	}
	if s.ln != nil {
		_ = s.ln.Close()
	}
}

func (s *pyAsyncSocket) fileno() int64 {
	var fd int64 = -1
	if s.conn != nil {
		if sc, ok := s.conn.(syscall.Conn); ok {
			if raw, err := sc.SyscallConn(); err == nil {
				_ = raw.Control(func(u uintptr) { fd = int64(u) })
			}
		}
	} else if s.ln != nil {
		if sc, ok := s.ln.(syscall.Conn); ok {
			if raw, err := sc.SyscallConn(); err == nil {
				_ = raw.Control(func(u uintptr) { fd = int64(u) })
			}
		}
	}
	return fd
}

func netAddrToPy(a net.Addr) val.Value {
	if a == nil {
		return val.NoneVal()
	}
	switch x := a.(type) {
	case *net.TCPAddr:
		if x.IP.To4() != nil {
			return val.NewTupleVal(val.NewStringVal(x.IP.String()), val.Int64Val(int64(x.Port)))
		}
		return val.NewTupleVal(
			val.NewStringVal(x.IP.String()),
			val.Int64Val(int64(x.Port)),
			val.Int64Val(0),
			val.Int64Val(0),
		)
	case *net.UnixAddr:
		return val.NewStringVal(x.Name)
	default:
		return val.NewStringVal(a.String())
	}
}

func asyncPyBytes(ctx *val.ExecContext, v val.Value) ([]byte, bool) {
	switch {
	case v.IsBytes():
		return v.AsBytes().Data, true
	case v.IsByteArray():
		return v.AsByteArray().Data, true
	case v.IsMemoryView():
		return v.AsMemoryView().Buf, true
	case v.IsAnyString():
		return []byte(v.AsString()), true
	default:
		if ctx != nil {
			ctx.Raise(val.NewTypeError("a bytes-like object is required"))
		}
		return nil, false
	}
}

func (t *pyAsyncTransport) writeBytes(data []byte) {
	t.mu.Lock()
	closing := t.closing || t.aborted
	conn := t.conn
	t.mu.Unlock()
	if closing || conn == nil {
		return
	}
	if _, err := conn.Write(data); err != nil {
		t.finishLost(err, true)
	}
}

func (t *pyAsyncTransport) closeTransport(abort bool) {
	t.mu.Lock()
	already := t.closing || t.aborted
	t.closing = true
	t.aborted = t.aborted || abort
	if t.cond != nil {
		t.cond.Broadcast()
	}
	conn := t.conn
	t.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	if !already {
		t.finishLost(nil, false)
	}
}

func (t *pyAsyncTransport) finishLost(err error, fromReader bool) {
	t.lostOnce.Do(func() {
		proto := t.protocol
		loop := t.loop
		if loop == nil {
			return
		}
		loop.CallSoonThreadsafe(func() {
			loop.withLoopVM(func(v *VM, ctx *val.ExecContext) {
				if proto.HeaderPtr() != nil && !proto.IsNone() {
					if fromReader && err == nil {
						callProtocolMethod(v, ctx, proto, "eof_received", nil)
					}
					var ev val.Value
					if err != nil {
						ev = val.NewException(val.OSErrorType, err.Error())
					}
					callProtocolMethod(v, ctx, proto, "connection_lost", []val.Value{ev})
				}
			})
		})
	})
}

func (t *pyAsyncTransport) startReader() {
	go func() {
		buf := make([]byte, 65536)
		for {
			t.mu.Lock()
			for t.readPaused && !t.closing && !t.aborted {
				if t.cond == nil {
					t.cond = sync.NewCond(&t.mu)
				}
				t.cond.Wait()
			}
			if t.closing || t.aborted {
				t.mu.Unlock()
				return
			}
			conn := t.conn
			loop := t.loop
			proto := t.protocol
			t.mu.Unlock()
			if conn == nil {
				return
			}
			n, err := conn.Read(buf)
			if n > 0 {
				// Wait for resume if paused while the read was in flight.
				t.mu.Lock()
				for t.readPaused && !t.closing && !t.aborted {
					if t.cond == nil {
						t.cond = sync.NewCond(&t.mu)
					}
					t.cond.Wait()
				}
				if t.closing || t.aborted {
					t.mu.Unlock()
					return
				}
				t.mu.Unlock()
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				if loop != nil && proto.HeaderPtr() != nil && !proto.IsNone() {
					loop.CallSoonThreadsafe(func() {
						loop.withLoopVM(func(v *VM, ctx *val.ExecContext) {
							callProtocolMethod(v, ctx, proto, "data_received", []val.Value{val.NewBytesVal(chunk)})
						})
					})
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					t.finishLost(nil, true)
				} else {
					t.finishLost(err, true)
				}
				return
			}
		}
	}()
}

func callProtocolMethod(v *VM, ctx *val.ExecContext, proto val.Value, name string, args []val.Value) val.Value {
	if proto.HeaderPtr() == nil || proto.IsNone() {
		return val.NoneVal()
	}
	m := val.GetAttrCtx(ctx, proto, val.InternString(name))
	if ctx != nil && ctx.HasException() {
		ctx.ClearException()
		return val.NoneVal()
	}
	if m.IsNone() || m.IsUnbound() || m.IsNotImplemented() {
		return val.NoneVal()
	}
	res := ctx.Call(m, args, nil)
	if ctx != nil && ctx.HasException() {
		ctx.ClearException()
	}
	return res
}

func (l *EventLoop) withLoopVM(fn func(v *VM, ctx *val.ExecContext)) {
	if l == nil {
		return
	}
	v := l.vm
	if v == nil {
		v = l.engine.AcquireVM()
		defer l.engine.ReleaseVM(v)
	}
	prev := v.EventLoop()
	v.SetEventLoop(l)
	defer v.SetEventLoop(prev)
	fn(v, &v.execCtx)
}

func newAsyncTransportVal(loop *EventLoop, conn net.Conn, proto val.Value) *pyAsyncTransport {
	initAsyncNetTypes()
	t := &pyAsyncTransport{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: AsyncTransportType},
			Shape:  AsyncTransportType.RootShape,
		},
		conn:     conn,
		loop:     loop,
		protocol: proto,
		sockVal:  newAsyncSocketVal(conn, nil),
	}
	t.cond = sync.NewCond(&t.mu)
	return t
}

func (t *pyAsyncTransport) value() val.Value {
	return val.ObjectVal(&t.inst.Header)
}

func splitLoopCallArgs(args, kwnames []val.Value) ([]val.Value, map[string]val.Value) {
	npos := max(len(args)-len(kwnames), 0)
	pos := append([]val.Value(nil), args[:npos]...)
	kw := make(map[string]val.Value, len(kwnames))
	for i, k := range kwnames {
		kw[k.AsString()] = args[npos+i]
	}
	return pos, kw
}

func pyPortArg(v val.Value) (int, bool) {
	if v.IsInt64() {
		return int(v.AsInt64()), true
	}
	if v.IsFloat64() {
		return int(v.AsFloat64()), true
	}
	if v.IsAnyString() {
		var p int
		if _, err := fmt.Sscanf(v.AsString(), "%d", &p); err == nil {
			return p, true
		}
	}
	return 0, false
}

func pyHostPortTuple(v val.Value) (string, int, bool) {
	if !v.IsInstance() && !v.IsTuple() {
		return "", 0, false
	}
	items := val.ExtractIterableItems(nil, v)
	if len(items) < 2 {
		return "", 0, false
	}
	host := ""
	if items[0].IsAnyString() {
		host = items[0].AsString()
	}
	port, ok := pyPortArg(items[1])
	if !ok {
		return "", 0, false
	}
	return host, port, true
}

func (e *Engine) loopCreateConnection(ctx *val.ExecContext, loop *EventLoop, args, kwnames []val.Value) val.Value {
	pos, kw := splitLoopCallArgs(args, kwnames)
	if len(pos) < 2 {
		ctx.Raise(val.NewTypeError("create_connection() missing protocol_factory"))
		return val.NoneVal()
	}
	factory := pos[1]
	host := ""
	port := 0
	if len(pos) >= 3 {
		if pos[2].IsAnyString() {
			host = pos[2].AsString()
		}
	}
	if len(pos) >= 4 {
		port, _ = pyPortArg(pos[3])
	}
	if v, ok := kw["host"]; ok {
		if v.IsAnyString() {
			host = v.AsString()
		} else if v.IsNone() {
			host = ""
		}
	}
	if v, ok := kw["port"]; ok {
		port, _ = pyPortArg(v)
	}
	var localAddr net.Addr
	if v, ok := kw["local_addr"]; ok && !v.IsNone() && v.HeaderPtr() != nil {
		if lh, lp, ok := pyHostPortTuple(v); ok {
			localAddr = &net.TCPAddr{IP: net.ParseIP(lh), Port: lp}
		}
	}
	_ = localAddr
	futVal := val.NewFutureVal()
	fut := futVal.AsFuture()
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	go func() {
		dialer := net.Dialer{Timeout: 30 * time.Second}
		if localAddr != nil {
			dialer.LocalAddr = localAddr
		}
		conn, err := dialer.Dial("tcp", addr)
		if err != nil {
			exc := val.NewException(val.OSErrorType, err.Error())
			if strings.Contains(strings.ToLower(err.Error()), "refused") {
				exc = val.NewException(val.ConnectionRefusedErrorType, err.Error())
			}
			loop.CallSoonThreadsafe(func() {
				fut.SetException(exc)
			})
			return
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		loop.CallSoonThreadsafe(func() {
			loop.withLoopVM(func(v *VM, vmctx *val.ExecContext) {
				proto := vmctx.Call(factory, nil, nil)
				if vmctx.HasException() {
					exc := vmctx.ActiveException
					vmctx.ClearException()
					_ = conn.Close()
					fut.SetException(exc)
					return
				}
				t := newAsyncTransportVal(loop, conn, proto)
				callProtocolMethod(v, vmctx, proto, "connection_made", []val.Value{t.value()})
				fut.SetResult(val.NewTupleVal(t.value(), proto))
				t.startReader()
			})
		})
	}()
	return futVal
}

func (e *Engine) loopCreateServer(ctx *val.ExecContext, loop *EventLoop, args, kwnames []val.Value, unix bool) val.Value {
	pos, kw := splitLoopCallArgs(args, kwnames)
	if len(pos) < 2 {
		ctx.Raise(val.NewTypeError("create_server() missing protocol_factory"))
		return val.NoneVal()
	}
	factory := pos[1]
	host := ""
	port := 0
	unixPath := ""
	if unix {
		if len(pos) >= 3 && pos[2].IsAnyString() {
			unixPath = pos[2].AsString()
		}
		if v, ok := kw["path"]; ok && v.IsAnyString() {
			unixPath = v.AsString()
		}
	} else {
		if len(pos) >= 3 && pos[2].IsAnyString() {
			host = pos[2].AsString()
		}
		if len(pos) >= 4 {
			port, _ = pyPortArg(pos[3])
		}
		if v, ok := kw["host"]; ok {
			if v.IsAnyString() {
				host = v.AsString()
			} else if v.IsNone() {
				host = ""
			}
		}
		if v, ok := kw["port"]; ok {
			port, _ = pyPortArg(v)
		}
	}
	var ln net.Listener
	var err error
	if unix {
		ln, err = net.Listen("unix", unixPath)
	} else {
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		ln, err = net.Listen("tcp", addr)
	}
	if err != nil {
		exc := val.NewException(val.OSErrorType, err.Error())
		ctx.Raise(exc)
		return val.NoneVal()
	}
	if tc, ok := ln.(*net.TCPListener); ok {
		_ = tc
	}
	initAsyncNetTypes()
	srv := &pyAsyncServer{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: AsyncServerType},
			Shape:  AsyncServerType.RootShape,
		},
		loop: loop,
		ln:   ln,
		done: make(chan struct{}),
	}
	srv.socketsVal = val.NewListVal(newAsyncSocketVal(nil, ln))
	srv.serving = true
	srvVal := val.ObjectVal(&srv.inst.Header)
	fut := val.NewFutureVal()
	fut.AsFuture().SetResult(srvVal)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				srv.markDone()
				return
			}
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.SetNoDelay(true)
			}
			loop.CallSoonThreadsafe(func() {
				loop.withLoopVM(func(v *VM, vmctx *val.ExecContext) {
					proto := vmctx.Call(factory, nil, nil)
					if vmctx.HasException() {
						vmctx.ClearException()
						_ = conn.Close()
						return
					}
					t := newAsyncTransportVal(loop, conn, proto)
					srv.mu.Lock()
					srv.connections = append(srv.connections, t)
					srv.mu.Unlock()
					callProtocolMethod(v, vmctx, proto, "connection_made", []val.Value{t.value()})
					t.startReader()
				})
			})
		}
	}()
	return fut
}

func (s *pyAsyncServer) markDone() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	waiters := s.waiters
	s.waiters = nil
	s.mu.Unlock()
	for _, f := range waiters {
		if f != nil && !f.IsDone() {
			f.SetResult(val.NoneVal())
		}
	}
	close(s.done)
}

func (s *pyAsyncServer) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	ln := s.ln
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	s.markDone()
}

func (s *pyAsyncServer) waitClosed() val.Value {
	fut := val.NewFutureVal()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		fut.AsFuture().SetResult(val.NoneVal())
		return fut
	}
	s.waiters = append(s.waiters, fut.AsFuture())
	s.mu.Unlock()
	return fut
}
