//go:build unix

package vm

import (
	"encoding/binary"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/servusdei2018/fython/pkg/val"
)

type socketState struct {
	mu      sync.Mutex
	id      int64
	fd      int
	family  int
	typ     int
	proto   int
	timeout float64 // <0: blocking, 0: non-blocking, >0: timeout in seconds
	closed  bool
}

type socketNative struct {
	inst val.PyInstance // must be first: Header lives at offset 0
	id   int64
}

var (
	_ [0 - unsafe.Offsetof(socketNative{}.inst)]byte

	socketByID           sync.Map // int64 -> *socketState
	socketIDCounter      atomic.Int64
	socketRegistry       sync.Map // map[int]*socketState
	globalDefaultTimeout *float64
	globalTimeoutMu      sync.RWMutex
	socketIDAttr         = val.InternString("\x00fython_socket_id")
	socketBaseType       *val.PyType
)

func socketNativeIDOf(self val.Value) (int64, bool) {
	if !self.IsInstance() {
		return 0, false
	}
	inst := self.AsInstance()
	if inst.Header.Type == nil {
		return 0, false
	}
	if v, ok := inst.GetAttr(socketIDAttr); ok && v.IsInt64() && v.AsInt64() != 0 {
		return v.AsInt64(), true
	}
	if socketBaseType != nil && inst.Header.Type == socketBaseType {
		if nat := (*socketNative)(val.AsPointer(self)); nat.id != 0 {
			return nat.id, true
		}
	}
	return 0, false
}

func cleanupSocketByID(id int64) {
	v, ok := socketByID.LoadAndDelete(id)
	if !ok {
		return
	}
	st := v.(*socketState)
	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		return
	}
	st.closed = true
	fd := st.fd
	st.mu.Unlock()
	socketRegistry.CompareAndDelete(fd, st)
	_ = syscall.Close(fd)
}

func allocSocketNative(sockType *val.PyType, id int64) val.Value {
	nat := &socketNative{
		inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: sockType}, Shape: sockType.RootShape},
		id:   id,
	}
	return val.ObjectVal(&nat.inst.Header)
}

func (s *socketState) getTimeout() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.timeout
}

func (s *socketState) setTimeout(t float64) {
	s.mu.Lock()
	s.timeout = t
	s.mu.Unlock()
}

func (e *Engine) createSocketModule() val.Value {
	modVal := val.NewModuleVal("_socket", "Low-level socket interface")
	mod := modVal.AsModule()

	// Constants
	// Address families
	mod.Dict.Set(val.InternString("AF_UNSPEC"), val.Int64Val(0))
	mod.Dict.Set(val.InternString("AF_UNIX"), val.Int64Val(syscall.AF_UNIX))
	mod.Dict.Set(val.InternString("AF_INET"), val.Int64Val(syscall.AF_INET))
	mod.Dict.Set(val.InternString("AF_INET6"), val.Int64Val(syscall.AF_INET6))
	installSocketPlatformConstants(mod)

	// Socket types
	mod.Dict.Set(val.InternString("SOCK_STREAM"), val.Int64Val(syscall.SOCK_STREAM))
	mod.Dict.Set(val.InternString("SOCK_DGRAM"), val.Int64Val(syscall.SOCK_DGRAM))
	mod.Dict.Set(val.InternString("SOCK_RAW"), val.Int64Val(syscall.SOCK_RAW))

	// Protocols
	mod.Dict.Set(val.InternString("IPPROTO_IP"), val.Int64Val(syscall.IPPROTO_IP))
	mod.Dict.Set(val.InternString("IPPROTO_TCP"), val.Int64Val(syscall.IPPROTO_TCP))
	mod.Dict.Set(val.InternString("IPPROTO_UDP"), val.Int64Val(syscall.IPPROTO_UDP))

	// Socket options
	mod.Dict.Set(val.InternString("SOL_SOCKET"), val.Int64Val(syscall.SOL_SOCKET))
	mod.Dict.Set(val.InternString("SOL_TCP"), val.Int64Val(unix.IPPROTO_TCP))
	mod.Dict.Set(val.InternString("SO_REUSEADDR"), val.Int64Val(syscall.SO_REUSEADDR))
	mod.Dict.Set(val.InternString("SO_REUSEPORT"), val.Int64Val(unix.SO_REUSEPORT))
	mod.Dict.Set(val.InternString("SO_TYPE"), val.Int64Val(unix.SO_TYPE))
	mod.Dict.Set(val.InternString("SO_ERROR"), val.Int64Val(unix.SO_ERROR))
	mod.Dict.Set(val.InternString("SO_KEEPALIVE"), val.Int64Val(syscall.SO_KEEPALIVE))
	mod.Dict.Set(val.InternString("SO_BROADCAST"), val.Int64Val(syscall.SO_BROADCAST))
	mod.Dict.Set(val.InternString("SO_RCVBUF"), val.Int64Val(syscall.SO_RCVBUF))
	mod.Dict.Set(val.InternString("SO_SNDBUF"), val.Int64Val(syscall.SO_SNDBUF))
	mod.Dict.Set(val.InternString("TCP_NODELAY"), val.Int64Val(syscall.TCP_NODELAY))
	mod.Dict.Set(val.InternString("SOMAXCONN"), val.Int64Val(int64(unix.SOMAXCONN)))
	mod.Dict.Set(val.InternString("MSG_PEEK"), val.Int64Val(int64(unix.MSG_PEEK)))
	mod.Dict.Set(val.InternString("MSG_DONTWAIT"), val.Int64Val(int64(unix.MSG_DONTWAIT)))
	mod.Dict.Set(val.InternString("MSG_NOSIGNAL"), val.Int64Val(int64(unix.MSG_NOSIGNAL)))

	// Shutdown
	mod.Dict.Set(val.InternString("SHUT_RD"), val.Int64Val(0))
	mod.Dict.Set(val.InternString("SHUT_WR"), val.Int64Val(1))
	mod.Dict.Set(val.InternString("SHUT_RDWR"), val.Int64Val(2))

	// Special IP
	mod.Dict.Set(val.InternString("INADDR_ANY"), val.Int64Val(0))
	mod.Dict.Set(val.InternString("INADDR_BROADCAST"), val.Int64Val(4294967295))
	mod.Dict.Set(val.InternString("has_ipv6"), val.BoolVal(true))

	// AI / NI / EAI flags are OS-specific (darwin values differ from glibc).
	aiPassive, aiCanonname, aiNumerichost := 1, 2, 4
	aiV4mapped, aiAll, aiAddrconfig, aiNumericserv := 8, 16, 32, 1024
	niNumerichost, niNumericserv, niNofqdn, niNamereqd, niDgram := 1, 2, 4, 8, 16
	eaiAgain, eaiBadflags, eaiFail, eaiFamily := -3, -1, -4, -6
	eaiMemory, eaiNodata, eaiNoname := -10, -5, -2
	eaiService, eaiSocktype := -8, -7
	if runtime.GOOS == "darwin" {
		aiV4mapped, aiAll, aiAddrconfig, aiNumericserv = 2048, 256, 1024, 4096
		niNumerichost, niNumericserv, niNofqdn, niNamereqd, niDgram = 2, 8, 1, 4, 16
		eaiAgain, eaiBadflags, eaiFail, eaiFamily = 2, 3, 4, 5
		eaiMemory, eaiNodata, eaiNoname = 6, 7, 8
		eaiService, eaiSocktype = 9, 10
	}

	// AI / NI flags
	mod.Dict.Set(val.InternString("AI_PASSIVE"), val.Int64Val(int64(aiPassive)))
	mod.Dict.Set(val.InternString("AI_CANONNAME"), val.Int64Val(int64(aiCanonname)))
	mod.Dict.Set(val.InternString("AI_NUMERICHOST"), val.Int64Val(int64(aiNumerichost)))
	mod.Dict.Set(val.InternString("AI_V4MAPPED"), val.Int64Val(int64(aiV4mapped)))
	mod.Dict.Set(val.InternString("AI_ALL"), val.Int64Val(int64(aiAll)))
	mod.Dict.Set(val.InternString("AI_ADDRCONFIG"), val.Int64Val(int64(aiAddrconfig)))
	mod.Dict.Set(val.InternString("AI_NUMERICSERV"), val.Int64Val(int64(aiNumericserv)))

	mod.Dict.Set(val.InternString("NI_NUMERICHOST"), val.Int64Val(int64(niNumerichost)))
	mod.Dict.Set(val.InternString("NI_NUMERICSERV"), val.Int64Val(int64(niNumericserv)))
	mod.Dict.Set(val.InternString("NI_NOFQDN"), val.Int64Val(int64(niNofqdn)))
	mod.Dict.Set(val.InternString("NI_NAMEREQD"), val.Int64Val(int64(niNamereqd)))
	mod.Dict.Set(val.InternString("NI_DGRAM"), val.Int64Val(int64(niDgram)))

	mod.Dict.Set(val.InternString("EAI_AGAIN"), val.Int64Val(int64(eaiAgain)))
	mod.Dict.Set(val.InternString("EAI_BADFLAGS"), val.Int64Val(int64(eaiBadflags)))
	mod.Dict.Set(val.InternString("EAI_FAIL"), val.Int64Val(int64(eaiFail)))
	mod.Dict.Set(val.InternString("EAI_FAMILY"), val.Int64Val(int64(eaiFamily)))
	mod.Dict.Set(val.InternString("EAI_MEMORY"), val.Int64Val(int64(eaiMemory)))
	mod.Dict.Set(val.InternString("EAI_NODATA"), val.Int64Val(int64(eaiNodata)))
	mod.Dict.Set(val.InternString("EAI_NONAME"), val.Int64Val(int64(eaiNoname)))
	mod.Dict.Set(val.InternString("EAI_SERVICE"), val.Int64Val(int64(eaiService)))
	mod.Dict.Set(val.InternString("EAI_SOCKTYPE"), val.Int64Val(int64(eaiSocktype)))

	// Exceptions
	socketGaiErrorType := val.MustNewType("gaierror", []*val.PyType{val.OSErrorType}, nil)
	socketGaiErrorType.Dict.Set(val.InternString("__module__"), val.InternString("socket"))
	mod.Dict.Set(val.InternString("error"), val.TypeVal(val.OSErrorType))
	mod.Dict.Set(val.InternString("herror"), val.TypeVal(val.OSErrorType))
	mod.Dict.Set(val.InternString("gaierror"), val.TypeVal(socketGaiErrorType))
	mod.Dict.Set(val.InternString("timeout"), val.TypeVal(val.TimeoutErrorType))

	raiseGaierror := func(ctx *val.ExecContext, errnoNum int, msg string) val.Value {
		full := "[Errno " + itoa(errnoNum) + "] " + msg
		exc := val.NewException(socketGaiErrorType, full)
		inst := exc.AsInstance()
		inst.SetAttr(val.InternString("errno"), val.Int64Val(int64(errnoNum)))
		inst.SetAttr(val.InternString("strerror"), val.NewStringVal(msg))
		return exc
	}
	_ = raiseGaierror

	// Timeout helpers
	mod.Dict.Set(val.InternString("getdefaulttimeout"), val.NewModuleFuncVal("getdefaulttimeout", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		globalTimeoutMu.RLock()
		defer globalTimeoutMu.RUnlock()
		if globalDefaultTimeout == nil {
			return val.NoneVal()
		}
		return val.Float64Val(*globalDefaultTimeout)
	}))

	mod.Dict.Set(val.InternString("setdefaulttimeout"), val.NewModuleFuncVal("setdefaulttimeout", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "setdefaulttimeout() takes 1 argument"))
			return val.NoneVal()
		}
		globalTimeoutMu.Lock()
		defer globalTimeoutMu.Unlock()
		switch {
		case args[0].IsNone():
			globalDefaultTimeout = nil
		case args[0].IsFloat64():
			v := args[0].AsFloat64()
			globalDefaultTimeout = &v
		default:
			n, ok := socketInt64(ctx, args[0], "timeout")
			if !ok {
				return val.NoneVal()
			}
			v := float64(n)
			globalDefaultTimeout = &v
		}
		return val.NoneVal()
	}))

	// Hostname and DNS
	mod.Dict.Set(val.InternString("gethostname"), val.NewModuleFuncVal("gethostname", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		h, err := os.Hostname()
		if err != nil {
			h = "localhost"
		}
		return val.NewStringVal(h)
	}))

	mod.Dict.Set(val.InternString("gethostbyname"), val.NewModuleFuncVal("gethostbyname", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "gethostbyname() takes 1 argument"))
			return val.NoneVal()
		}
		host := args[0].AsString()
		ips, err := net.LookupIP(host)
		if err != nil {
			ctx.Raise(raiseGaierror(ctx, eaiNoname, "Name or service not known"))
			return val.NoneVal()
		}
		for _, ip := range ips {
			if ip4 := ip.To4(); ip4 != nil {
				return val.NewStringVal(ip4.String())
			}
		}
		ctx.Raise(raiseGaierror(ctx, eaiNoname, "Name or service not known"))
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("gethostbyaddr"), val.NewModuleFuncVal("gethostbyaddr", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "gethostbyaddr() takes 1 argument"))
			return val.NoneVal()
		}
		ipStr := args[0].AsString()
		names, err := net.LookupAddr(ipStr)
		h := "localhost"
		if err == nil && len(names) > 0 {
			h = strings.TrimSuffix(names[0], ".")
		}
		return val.NewTupleVal(
			val.NewStringVal(h),
			val.NewListVal(),
			val.NewListVal(val.NewStringVal(ipStr)),
		)
	}))

	// Byte order
	mod.Dict.Set(val.InternString("htons"), val.NewModuleFuncVal("htons", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "htons() takes 1 argument"))
			return val.NoneVal()
		}
		n, ok := socketInt64(ctx, args[0], "htons()")
		if !ok {
			return val.NoneVal()
		}
		if n < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "Cannot convert negative int"))
			return val.NoneVal()
		}
		if n > 0xFFFF {
			ctx.Raise(val.NewException(val.OverflowErrorType, "htons() argument out of range"))
			return val.NoneVal()
		}
		x := uint16(n)
		return val.Int64Val(int64((x >> 8) | (x << 8)))
	}))
	mod.Dict.Set(val.InternString("ntohs"), val.NewModuleFuncVal("ntohs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "ntohs() takes 1 argument"))
			return val.NoneVal()
		}
		n, ok := socketInt64(ctx, args[0], "ntohs()")
		if !ok {
			return val.NoneVal()
		}
		if n < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "Cannot convert negative int"))
			return val.NoneVal()
		}
		if n > 0xFFFF {
			ctx.Raise(val.NewException(val.OverflowErrorType, "ntohs() argument out of range"))
			return val.NoneVal()
		}
		x := uint16(n)
		return val.Int64Val(int64((x >> 8) | (x << 8)))
	}))
	mod.Dict.Set(val.InternString("htonl"), val.NewModuleFuncVal("htonl", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "htonl() takes 1 argument"))
			return val.NoneVal()
		}
		n, ok := socketInt64(ctx, args[0], "htonl()")
		if !ok {
			return val.NoneVal()
		}
		if n < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "Cannot convert negative int"))
			return val.NoneVal()
		}
		if n > 0xFFFFFFFF {
			ctx.Raise(val.NewException(val.OverflowErrorType, "htonl() argument out of range"))
			return val.NoneVal()
		}
		x := uint32(n)
		res := ((x & 0xFF) << 24) | ((x & 0xFF00) << 8) | ((x & 0xFF0000) >> 8) | ((x >> 24) & 0xFF)
		return val.Int64Val(int64(res))
	}))
	mod.Dict.Set(val.InternString("ntohl"), val.NewModuleFuncVal("ntohl", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "ntohl() takes 1 argument"))
			return val.NoneVal()
		}
		n, ok := socketInt64(ctx, args[0], "ntohl()")
		if !ok {
			return val.NoneVal()
		}
		if n < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "Cannot convert negative int"))
			return val.NoneVal()
		}
		if n > 0xFFFFFFFF {
			ctx.Raise(val.NewException(val.OverflowErrorType, "ntohl() argument out of range"))
			return val.NoneVal()
		}
		x := uint32(n)
		res := ((x & 0xFF) << 24) | ((x & 0xFF00) << 8) | ((x & 0xFF0000) >> 8) | ((x >> 24) & 0xFF)
		return val.Int64Val(int64(res))
	}))

	// inet_aton, inet_ntoa, inet_pton, inet_ntop
	mod.Dict.Set(val.InternString("inet_aton"), val.NewModuleFuncVal("inet_aton", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "inet_aton() takes 1 argument"))
			return val.NoneVal()
		}
		ipStr := args[0].AsString()
		ip := net.ParseIP(ipStr)
		if ip == nil {
			ctx.Raise(val.NewException(val.OSErrorType, "illegal IP address string passed to inet_aton"))
			return val.NoneVal()
		}
		ip4 := ip.To4()
		if ip4 == nil {
			ctx.Raise(val.NewException(val.OSErrorType, "illegal IP address string passed to inet_aton"))
			return val.NoneVal()
		}
		return val.NewBytesVal(ip4)
	}))

	mod.Dict.Set(val.InternString("inet_ntoa"), val.NewModuleFuncVal("inet_ntoa", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsBytes() || len(args[0].AsBytes().Data) != 4 {
			ctx.Raise(val.NewException(val.OSErrorType, "packed IP wrong length for inet_ntoa"))
			return val.NoneVal()
		}
		b := args[0].AsBytes().Data
		ip := net.IPv4(b[0], b[1], b[2], b[3])
		return val.NewStringVal(ip.String())
	}))

	mod.Dict.Set(val.InternString("inet_pton"), val.NewModuleFuncVal("inet_pton", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "inet_pton() takes 2 arguments"))
			return val.NoneVal()
		}
		af64, ok := socketInt64(ctx, args[0], "family")
		if !ok {
			return val.NoneVal()
		}
		af := int(af64)
		ipStr := args[1].AsString()
		ip := net.ParseIP(ipStr)
		if ip == nil {
			ctx.Raise(val.NewException(val.OSErrorType, "illegal IP address string passed to inet_pton"))
			return val.NoneVal()
		}
		switch af {
		case syscall.AF_INET:
			ip4 := ip.To4()
			if ip4 == nil {
				ctx.Raise(val.NewException(val.OSErrorType, "illegal IP address string passed to inet_pton"))
				return val.NoneVal()
			}
			return val.NewBytesVal(ip4)
		case syscall.AF_INET6:
			ip16 := ip.To16()
			if ip16 == nil {
				ctx.Raise(val.NewException(val.OSErrorType, "illegal IP address string passed to inet_pton"))
				return val.NoneVal()
			}
			return val.NewBytesVal(ip16)
		default:
			ctx.Raise(val.NewException(val.OSErrorType, "unknown address family"))
			return val.NoneVal()
		}
	}))

	mod.Dict.Set(val.InternString("inet_ntop"), val.NewModuleFuncVal("inet_ntop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 || !args[1].IsBytes() {
			ctx.Raise(val.NewException(val.TypeErrorType, "inet_ntop() takes 2 arguments"))
			return val.NoneVal()
		}
		af64, ok := socketInt64(ctx, args[0], "family")
		if !ok {
			return val.NoneVal()
		}
		af := int(af64)
		b := args[1].AsBytes().Data
		switch af {
		case syscall.AF_INET:
			if len(b) != 4 {
				ctx.Raise(val.NewException(val.ValueErrorType, "invalid length of packed IP address string"))
				return val.NoneVal()
			}
			ip := net.IPv4(b[0], b[1], b[2], b[3])
			return val.NewStringVal(ip.String())
		case syscall.AF_INET6:
			if len(b) != 16 {
				ctx.Raise(val.NewException(val.ValueErrorType, "invalid length of packed IP address string"))
				return val.NoneVal()
			}
			ip := net.IP(b)
			return val.NewStringVal(ip.String())
		default:
			ctx.Raise(val.NewException(val.ValueErrorType, "unknown address family"))
			return val.NoneVal()
		}
	}))

	// getservbyname
	mod.Dict.Set(val.InternString("getservbyname"), val.NewModuleFuncVal("getservbyname", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || len(args) > 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getservbyname() takes 1 or 2 arguments"))
			return val.NoneVal()
		}
		if !args[0].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "getservbyname() argument 1 must be str"))
			return val.NoneVal()
		}
		service := args[0].AsString()
		proto := "tcp"
		if len(args) == 2 && !args[1].IsNone() {
			if !args[1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "getservbyname() argument 2 must be str"))
				return val.NoneVal()
			}
			proto = args[1].AsString()
		}
		port, err := net.LookupPort(proto, service)
		if err != nil {
			ctx.Raise(val.NewException(val.OSErrorType, "service/proto not found"))
			return val.NoneVal()
		}
		return val.Int64Val(int64(port))
	}))

	// getaddrinfo
	mod.Dict.Set(val.InternString("getaddrinfo"), val.NewModuleFuncVal("getaddrinfo", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getaddrinfo() takes at least 2 arguments"))
			return val.NoneVal()
		}
		host := ""
		if !args[0].IsNone() {
			host = args[0].AsString()
		}

		var port int
		switch {
		case args[1].IsNone():
		case args[1].IsAnyString():
			pStr := args[1].AsString()
			pInt, err := strconv.Atoi(pStr)
			if err == nil {
				port = pInt
			} else {
				switch pStr {
				case "http":
					port = 80
				case "https":
					port = 443
				case "ftp":
					port = 21
				case "ssh":
					port = 22
				default:
					port = 0
				}
			}
		default:
			p64, ok := socketInt64(ctx, args[1], "port")
			if !ok {
				return val.NoneVal()
			}
			port = int(p64)
		}

		family := 0
		if len(args) > 2 {
			f64, ok := socketInt64(ctx, args[2], "family")
			if !ok {
				return val.NoneVal()
			}
			family = int(f64)
		}
		sockType := 0
		if len(args) > 3 {
			t64, ok := socketInt64(ctx, args[3], "type")
			if !ok {
				return val.NoneVal()
			}
			sockType = int(t64)
		}
		proto := 0
		if len(args) > 4 {
			p64, ok := socketInt64(ctx, args[4], "protocol")
			if !ok {
				return val.NoneVal()
			}
			proto = int(p64)
		}
		flags := 0
		if len(args) > 5 {
			f64, ok := socketInt64(ctx, args[5], "flags")
			if !ok {
				return val.NoneVal()
			}
			flags = int(f64)
		}
		if v, ok := kwArg(args, kwnames, "family"); ok && len(args)-len(kwnames) <= 2 {
			f64, ok := socketInt64(ctx, v, "family")
			if !ok {
				return val.NoneVal()
			}
			family = int(f64)
		}
		if v, ok := kwArg(args, kwnames, "type"); ok && len(args)-len(kwnames) <= 3 {
			t64, ok := socketInt64(ctx, v, "type")
			if !ok {
				return val.NoneVal()
			}
			sockType = int(t64)
		}
		if v, ok := kwArg(args, kwnames, "proto"); ok && len(args)-len(kwnames) <= 4 {
			p64, ok := socketInt64(ctx, v, "protocol")
			if !ok {
				return val.NoneVal()
			}
			proto = int(p64)
		}
		if v, ok := kwArg(args, kwnames, "flags"); ok && len(args)-len(kwnames) <= 5 {
			f64, ok := socketInt64(ctx, v, "flags")
			if !ok {
				return val.NoneVal()
			}
			flags = int(f64)
		}

		var results []val.Value

		makeEntry := func(f, t, p int, ipStr string, port int) val.Value {
			if p == 0 {
				if t == syscall.SOCK_DGRAM {
					p = 17 // IPPROTO_UDP
				} else {
					p = 6 // IPPROTO_TCP
				}
			}
			var addrTuple val.Value
			if f == syscall.AF_INET6 {
				addrTuple = val.NewTupleVal(
					val.NewStringVal(ipStr),
					val.Int64Val(int64(port)),
					val.Int64Val(0),
					val.Int64Val(0),
				)
			} else {
				addrTuple = val.NewTupleVal(
					val.NewStringVal(ipStr),
					val.Int64Val(int64(port)),
				)
			}
			return val.NewTupleVal(
				val.Int64Val(int64(f)),
				val.Int64Val(int64(t)),
				val.Int64Val(int64(p)),
				val.NewStringVal(""),
				addrTuple,
			)
		}

		types := []int{syscall.SOCK_STREAM}
		switch sockType {
		case syscall.SOCK_DGRAM:
			types = []int{syscall.SOCK_DGRAM}
		case 0:
			types = []int{syscall.SOCK_STREAM, syscall.SOCK_DGRAM}
		}

		if host == "" {
			if flags&aiPassive != 0 {
				if family == 0 || family == syscall.AF_INET {
					for _, st := range types {
						results = append(results, makeEntry(syscall.AF_INET, st, proto, "0.0.0.0", port))
					}
				}
				if family == 0 || family == syscall.AF_INET6 {
					for _, st := range types {
						results = append(results, makeEntry(syscall.AF_INET6, st, proto, "::", port))
					}
				}
			} else {
				if family == 0 || family == syscall.AF_INET {
					for _, st := range types {
						results = append(results, makeEntry(syscall.AF_INET, st, proto, "127.0.0.1", port))
					}
				}
				if family == 0 || family == syscall.AF_INET6 {
					for _, st := range types {
						results = append(results, makeEntry(syscall.AF_INET6, st, proto, "::1", port))
					}
				}
			}
			return val.NewListVal(results...)
		}

		// Try literal IP first
		if parsed := net.ParseIP(host); parsed != nil {
			if ip4 := parsed.To4(); ip4 != nil {
				if family == 0 || family == syscall.AF_INET {
					for _, st := range types {
						results = append(results, makeEntry(syscall.AF_INET, st, proto, ip4.String(), port))
					}
				}
			} else {
				if family == 0 || family == syscall.AF_INET6 {
					for _, st := range types {
						results = append(results, makeEntry(syscall.AF_INET6, st, proto, parsed.String(), port))
					}
				}
			}
			return val.NewListVal(results...)
		}

		// Hostname resolution
		ips, err := net.LookupIP(host)
		if err != nil {
			ctx.Raise(raiseGaierror(ctx, eaiNoname, "Name or service not known"))
			return val.NoneVal()
		}

		for _, ip := range ips {
			if ip4 := ip.To4(); ip4 != nil {
				if family == 0 || family == syscall.AF_INET {
					for _, st := range types {
						results = append(results, makeEntry(syscall.AF_INET, st, proto, ip4.String(), port))
					}
				}
			} else {
				if family == 0 || family == syscall.AF_INET6 {
					for _, st := range types {
						results = append(results, makeEntry(syscall.AF_INET6, st, proto, ip.String(), port))
					}
				}
			}
		}

		return val.NewListVal(results...)
	}))

	// Helper functions to parse and format addresses
	pyToSockaddr := func(ctx *val.ExecContext, family int, addrVal val.Value) (syscall.Sockaddr, bool) {
		coercePort := func(v val.Value) (int, bool) {
			p64, ok := socketInt64(ctx, v, "port")
			if !ok {
				return 0, false
			}
			if p64 < 0 || p64 > 65535 {
				ctx.Raise(val.NewException(val.OverflowErrorType, "port must be 0-65535"))
				return 0, false
			}
			return int(p64), true
		}
		if family == syscall.AF_UNIX {
			return &syscall.SockaddrUnix{Name: addrVal.AsString()}, true
		}
		if family == syscall.AF_INET {
			if !addrVal.IsTuple() && !addrVal.IsList() {
				ctx.Raise(val.NewException(val.TypeErrorType, "AF_INET address must be a tuple (host, port)"))
				return nil, false
			}
			var items []val.Value
			if addrVal.IsTuple() {
				items = addrVal.AsTuple().Items
			} else {
				items = addrVal.AsList().Items
			}
			if len(items) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "AF_INET address must be a tuple (host, port)"))
				return nil, false
			}
			if !items[0].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "AF_INET address host must be str, not "+typeNameOf(items[0])))
				return nil, false
			}
			hostStr := items[0].AsString()
			port, ok := coercePort(items[1])
			if !ok {
				return nil, false
			}
			var ip [4]byte
			if hostStr == "" || hostStr == "0.0.0.0" || hostStr == "INADDR_ANY" {
				ip = [4]byte{0, 0, 0, 0}
			} else {
				p := net.ParseIP(hostStr)
				if p == nil {
					ips, err := net.LookupIP(hostStr)
					if err != nil || len(ips) == 0 {
						ctx.Raise(raiseGaierror(ctx, eaiNoname, "Name or service not known"))
						return nil, false
					}
					p = ips[0]
				}
				p4 := p.To4()
				if p4 == nil {
					ctx.Raise(raiseGaierror(ctx, eaiNoname, "Name or service not known"))
					return nil, false
				}
				copy(ip[:], p4)
			}
			return &syscall.SockaddrInet4{Port: port, Addr: ip}, true
		}
		if family == syscall.AF_INET6 {
			if !addrVal.IsTuple() && !addrVal.IsList() {
				ctx.Raise(val.NewException(val.TypeErrorType, "AF_INET6 address must be a tuple"))
				return nil, false
			}
			var items []val.Value
			if addrVal.IsTuple() {
				items = addrVal.AsTuple().Items
			} else {
				items = addrVal.AsList().Items
			}
			if len(items) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "AF_INET6 address must be a tuple"))
				return nil, false
			}
			if !items[0].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "AF_INET6 address host must be str, not "+typeNameOf(items[0])))
				return nil, false
			}
			hostStr := items[0].AsString()
			port, ok := coercePort(items[1])
			if !ok {
				return nil, false
			}
			var zone uint32
			if len(items) > 3 {
				z64, ok := socketInt64(ctx, items[3], "scope_id")
				if !ok {
					return nil, false
				}
				zone = uint32(z64)
			}
			var ip [16]byte
			p := net.ParseIP(hostStr)
			if p != nil {
				copy(ip[:], p.To16())
			}
			return &syscall.SockaddrInet6{Port: port, ZoneId: zone, Addr: ip}, true
		}
		ctx.Raise(val.NewException(val.ValueErrorType, "unsupported address family"))
		return nil, false
	}

	sockaddrToPy := func(sa syscall.Sockaddr) val.Value {
		if sa == nil {
			return val.NoneVal()
		}
		switch a := sa.(type) {
		case *syscall.SockaddrInet4:
			ip := net.IP(a.Addr[:]).String()
			return val.NewTupleVal(val.NewStringVal(ip), val.Int64Val(int64(a.Port)))
		case *syscall.SockaddrInet6:
			ip := net.IP(a.Addr[:]).String()
			return val.NewTupleVal(val.NewStringVal(ip), val.Int64Val(int64(a.Port)), val.Int64Val(0), val.Int64Val(int64(a.ZoneId)))
		case *syscall.SockaddrUnix:
			return val.NewStringVal(a.Name)
		}
		return val.NoneVal()
	}

	// Helper to wait for socket readiness on timeout
	waitReady := func(fd int, forWriting bool, timeout float64) error {
		if timeout <= 0 {
			return nil
		}
		var rSet, wSet unix.FdSet
		if forWriting {
			wSet.Bits[fd/64] |= 1 << (uint(fd) % 64)
		} else {
			rSet.Bits[fd/64] |= 1 << (uint(fd) % 64)
		}
		dur := time.Duration(timeout * float64(time.Second))
		tv := unix.NsecToTimeval(dur.Nanoseconds())
		var rPtr, wPtr *unix.FdSet
		if forWriting {
			wPtr = &wSet
		} else {
			rPtr = &rSet
		}
		n, err := unix.Select(fd+1, rPtr, wPtr, nil, &tv)
		if err != nil {
			return err
		}
		if n == 0 {
			return syscall.ETIMEDOUT
		}
		return nil
	}

	// Socket class definition
	socketTypeDict := val.NewDictVal(32).AsDict()

	socketType, err := val.NewType("socket", []*val.PyType{val.ObjectType}, socketTypeDict)
	if err != nil {
		panic(err)
	}
	socketBaseType = socketType
	socketType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		inst := allocSocketNative(socketType, 0)
		initArgs := append([]val.Value{inst}, args...)
		if initFn, ok := socketTypeDict.Get(val.InternString("__init__")); ok && initFn.IsBuiltinFunc() {
			initFn.AsBuiltinFunc().Fn(ctx, initFn, initArgs, kwnames)
			if ctx.HasException() {
				return val.NoneVal()
			}
		}
		return inst
	}

	mod.Dict.Set(val.InternString("SocketType"), val.TypeVal(socketType))
	mod.Dict.Set(val.InternString("socket"), val.TypeVal(socketType))

	getSockState := func(ctx *val.ExecContext, self val.Value) (*socketState, bool) {
		if !self.IsInstance() {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'socket' object"))
			return nil, false
		}
		id, ok := socketNativeIDOf(self)
		if !ok {
			ctx.Raise(val.NewException(val.OSErrorType, "[Errno 9] Bad file descriptor"))
			return nil, false
		}
		v, ok := socketByID.Load(id)
		if !ok {
			ctx.Raise(val.NewException(val.OSErrorType, "[Errno 9] Bad file descriptor"))
			return nil, false
		}
		st := v.(*socketState)
		st.mu.Lock()
		closed := st.closed
		st.mu.Unlock()
		if closed {
			ctx.Raise(val.NewException(val.OSErrorType, "[Errno 9] Bad file descriptor"))
			return nil, false
		}
		return st, true
	}

	makeProp := func(name string, getter func(st *socketState) val.Value) {
		socketTypeDict.Set(val.InternString(name), val.NewPropertyVal(
			val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 1 {
					ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '"+name+"' of 'socket' object needs an argument"))
					return val.NoneVal()
				}
				st, ok := getSockState(ctx, args[0])
				if !ok {
					return val.NoneVal()
				}
				return getter(st)
			}),
			val.NoneVal(),
			val.NoneVal(),
		))
	}

	makeProp("family", func(st *socketState) val.Value { return val.Int64Val(int64(st.family)) })
	makeProp("type", func(st *socketState) val.Value { return val.Int64Val(int64(st.typ)) })
	makeProp("proto", func(st *socketState) val.Value { return val.Int64Val(int64(st.proto)) })
	makeProp("timeout", func(st *socketState) val.Value {
		if st.getTimeout() < 0 {
			return val.NoneVal()
		}
		return val.Float64Val(st.getTimeout())
	})

	// socket.__init__(family=AF_INET, type=SOCK_STREAM, proto=0, fileno=None)
	socketTypeDict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("socket.__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "socket.__init__() takes at least 1 argument"))
			return val.NoneVal()
		}
		self := args[0]
		pargs := posArgs(args, kwnames) // [self, positional...]

		getSockArg := func(idx int, name string) (val.Value, bool) {
			if len(pargs) > idx {
				if _, isKw := kwArg(args, kwnames, name); isKw {
					ctx.Raise(val.NewException(val.TypeErrorType, "socket() got multiple values for argument '"+name+"'"))
					return val.NoneVal(), false
				}
				return pargs[idx], true
			}
			if v, ok := kwArg(args, kwnames, name); ok {
				return v, true
			}
			return val.NoneVal(), false
		}
		coerceSockArg := func(idx int, name string, dflt int) (int, bool) {
			v, present := getSockArg(idx, name)
			if !present || v.IsNone() {
				return dflt, true
			}
			n, ok := socketInt64(ctx, v, name)
			if !ok {
				return 0, false
			}
			return int(n), true
		}

		family, ok := coerceSockArg(1, "family", syscall.AF_INET)
		if !ok {
			return val.NoneVal()
		}
		typ, ok := coerceSockArg(2, "type", syscall.SOCK_STREAM)
		if !ok {
			return val.NoneVal()
		}
		proto, ok := coerceSockArg(3, "proto", 0)
		if !ok {
			return val.NoneVal()
		}

		var fileno *int
		if v, present := getSockArg(4, "fileno"); present && !v.IsNone() {
			f64, ok := socketInt64(ctx, v, "fileno")
			if !ok {
				return val.NoneVal()
			}
			f := int(f64)
			fileno = &f
		}

		var fd int
		if fileno != nil {
			fd = *fileno
		} else {
			newFd, err := syscall.Socket(family, typ, proto)
			if err != nil {
				return raiseOSError(ctx, err, "")
			}
			fd = newFd
		}

		initialTimeout := -1.0
		globalTimeoutMu.RLock()
		if globalDefaultTimeout != nil {
			initialTimeout = *globalDefaultTimeout
		}
		globalTimeoutMu.RUnlock()

		switch {
		case initialTimeout >= 0:
			_ = syscall.SetNonblock(fd, true)
		default:
			_ = syscall.SetNonblock(fd, false)
		}

		st := &socketState{
			fd:      fd,
			family:  family,
			typ:     typ,
			proto:   proto,
			timeout: initialTimeout,
			closed:  false,
		}
		id := socketIDCounter.Add(1)
		st.id = id
		socketByID.Store(id, st)
		socketRegistry.Store(fd, st)
		if self.IsInstance() {
			inst := self.AsInstance()
			if inst.Header.Type == socketType {
				nat := (*socketNative)(val.AsPointer(self))
				nat.id = id
				runtime.AddCleanup(nat, cleanupSocketByID, id)
			} else {
				inst.SetAttr(socketIDAttr, val.Int64Val(id))
				runtime.AddCleanup(inst, cleanupSocketByID, id)
			}
		}

		return val.NoneVal()
	}))

	// fileno
	socketTypeDict.Set(val.InternString("fileno"), val.NewBuiltinFuncVal("fileno", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsInstance() {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor 'fileno' of 'socket' object needs an argument"))
			return val.NoneVal()
		}
		id, ok := socketNativeIDOf(args[0])
		if !ok {
			return val.Int64Val(-1)
		}
		if v, ok := socketByID.Load(id); ok {
			st := v.(*socketState)
			st.mu.Lock()
			closed := st.closed
			fd := st.fd
			st.mu.Unlock()
			if closed {
				return val.Int64Val(-1)
			}
			return val.Int64Val(int64(fd))
		}
		return val.Int64Val(-1)
	}))

	// bind
	socketTypeDict.Set(val.InternString("bind"), val.NewBuiltinFuncVal("bind", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "bind() takes 1 argument"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		sa, ok := pyToSockaddr(ctx, st.family, args[1])
		if !ok {
			return val.NoneVal()
		}
		err := syscall.Bind(st.fd, sa)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return val.NoneVal()
	}))

	// listen
	socketTypeDict.Set(val.InternString("listen"), val.NewBuiltinFuncVal("listen", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		backlog := 128
		if len(args) > 1 && !args[1].IsNone() {
			b64, ok := socketInt64(ctx, args[1], "backlog")
			if !ok {
				return val.NoneVal()
			}
			backlog = int(b64)
		}
		err := syscall.Listen(st.fd, backlog)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return val.NoneVal()
	}))

	// _accept -> (client_fd, addr)
	socketTypeDict.Set(val.InternString("_accept"), val.NewBuiltinFuncVal("_accept", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		for {
			nfd, sa, err := syscall.Accept(st.fd)
			if err == nil {
				return val.NewTupleVal(val.Int64Val(int64(nfd)), sockaddrToPy(sa))
			}
			if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
				if st.getTimeout() == 0 {
					ctx.Raise(val.NewException(val.BlockingIOErrorType, "[Errno 11] Resource temporarily unavailable"))
					return val.NoneVal()
				} else if st.getTimeout() > 0 {
					waitErr := waitReady(st.fd, false, st.getTimeout())
					if waitErr == syscall.ETIMEDOUT {
						ctx.Raise(val.NewException(val.TimeoutErrorType, "timed out"))
						return val.NoneVal()
					}
					if waitErr != nil {
						return raiseOSError(ctx, waitErr, "")
					}
					continue
				}
			}
			return raiseOSError(ctx, err, "")
		}
	}))

	// connect
	socketTypeDict.Set(val.InternString("connect"), val.NewBuiltinFuncVal("connect", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "connect() takes 1 argument"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		sa, ok := pyToSockaddr(ctx, st.family, args[1])
		if !ok {
			return val.NoneVal()
		}

		err := syscall.Connect(st.fd, sa)
		if err == nil {
			return val.NoneVal()
		}
		if err == syscall.EINPROGRESS {
			if st.getTimeout() == 0 {
				ctx.Raise(val.NewException(val.BlockingIOErrorType, "[Errno 115] Operation now in progress"))
				return val.NoneVal()
			}
			timeoutVal := st.getTimeout()
			if timeoutVal < 0 {
				timeoutVal = 60.0
			}
			waitErr := waitReady(st.fd, true, timeoutVal)
			if waitErr == syscall.ETIMEDOUT {
				ctx.Raise(val.NewException(val.TimeoutErrorType, "timed out"))
				return val.NoneVal()
			}
			if waitErr != nil {
				return raiseOSError(ctx, waitErr, "")
			}
			// Check socket error
			soErr, getsockErr := syscall.GetsockoptInt(st.fd, syscall.SOL_SOCKET, unix.SO_ERROR)
			if getsockErr != nil {
				return raiseOSError(ctx, getsockErr, "")
			}
			if soErr != 0 {
				return raiseOSError(ctx, syscall.Errno(soErr), "")
			}
			return val.NoneVal()
		}
		raiseOSError(ctx, err, "")
		return val.NoneVal()
	}))

	// connect_ex
	socketTypeDict.Set(val.InternString("connect_ex"), val.NewBuiltinFuncVal("connect_ex", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "connect_ex() takes 1 argument"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		sa, ok := pyToSockaddr(ctx, st.family, args[1])
		if !ok {
			return val.NoneVal()
		}

		err := syscall.Connect(st.fd, sa)
		if err == nil {
			return val.Int64Val(0)
		}
		if err == syscall.EINPROGRESS {
			timeoutVal := st.getTimeout()
			if timeoutVal <= 0 {
				timeoutVal = 10.0
			}
			waitErr := waitReady(st.fd, true, timeoutVal)
			if waitErr != nil {
				return val.Int64Val(110) // ETIMEDOUT
			}
			soErr, _ := syscall.GetsockoptInt(st.fd, syscall.SOL_SOCKET, unix.SO_ERROR)
			return val.Int64Val(int64(soErr))
		}
		if errno, ok := err.(syscall.Errno); ok {
			return val.Int64Val(int64(errno))
		}
		return val.Int64Val(1)
	}))

	// send
	socketTypeDict.Set(val.InternString("send"), val.NewBuiltinFuncVal("send", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "send() takes at least 1 argument"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		var data []byte
		switch {
		case args[1].IsBytes():
			data = args[1].AsBytes().Data
		case args[1].IsByteArray():
			data = args[1].AsByteArray().Data
		case args[1].IsMemoryView():
			data = args[1].AsMemoryView().Buf
		default:
			data = []byte(args[1].AsString())
		}

		for {
			n, err := syscall.Write(st.fd, data)
			if err == nil {
				return val.Int64Val(int64(n))
			}
			if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
				if st.getTimeout() == 0 {
					ctx.Raise(val.NewException(val.BlockingIOErrorType, "[Errno 11] Resource temporarily unavailable"))
					return val.NoneVal()
				} else if st.getTimeout() > 0 {
					waitErr := waitReady(st.fd, true, st.getTimeout())
					if waitErr == syscall.ETIMEDOUT {
						ctx.Raise(val.NewException(val.TimeoutErrorType, "timed out"))
						return val.NoneVal()
					}
					if waitErr != nil {
						return raiseOSError(ctx, waitErr, "")
					}
					continue
				}
			}
			return raiseOSError(ctx, err, "")
		}
	}))

	// sendall
	socketTypeDict.Set(val.InternString("sendall"), val.NewBuiltinFuncVal("sendall", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "sendall() takes at least 1 argument"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		var data []byte
		switch {
		case args[1].IsBytes():
			data = args[1].AsBytes().Data
		case args[1].IsByteArray():
			data = args[1].AsByteArray().Data
		case args[1].IsMemoryView():
			data = args[1].AsMemoryView().Buf
		default:
			data = []byte(args[1].AsString())
		}

		for len(data) > 0 {
			n, err := syscall.Write(st.fd, data)
			if err == nil {
				data = data[n:]
				continue
			}
			if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
				if st.getTimeout() == 0 {
					ctx.Raise(val.NewException(val.BlockingIOErrorType, "[Errno 11] Resource temporarily unavailable"))
					return val.NoneVal()
				} else if st.getTimeout() > 0 {
					waitErr := waitReady(st.fd, true, st.getTimeout())
					if waitErr == syscall.ETIMEDOUT {
						ctx.Raise(val.NewException(val.TimeoutErrorType, "timed out"))
						return val.NoneVal()
					}
					if waitErr != nil {
						return raiseOSError(ctx, waitErr, "")
					}
					continue
				}
			}
			return raiseOSError(ctx, err, "")
		}
		return val.NoneVal()
	}))

	// recv
	socketTypeDict.Set(val.InternString("recv"), val.NewBuiltinFuncVal("recv", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "recv() takes at least 1 argument"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		bufSize64, ok := socketInt64(ctx, args[1], "bufsize")
		if !ok {
			return val.NoneVal()
		}
		bufSize := int(bufSize64)
		if bufSize < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "negative buffersize in recv"))
			return val.NoneVal()
		}
		buf := make([]byte, bufSize)

		for {
			n, err := syscall.Read(st.fd, buf)
			if err == nil {
				return val.NewBytesVal(buf[:n])
			}
			if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
				if st.getTimeout() == 0 {
					ctx.Raise(val.NewException(val.BlockingIOErrorType, "[Errno 11] Resource temporarily unavailable"))
					return val.NoneVal()
				} else if st.getTimeout() > 0 {
					waitErr := waitReady(st.fd, false, st.getTimeout())
					if waitErr == syscall.ETIMEDOUT {
						ctx.Raise(val.NewException(val.TimeoutErrorType, "timed out"))
						return val.NoneVal()
					}
					if waitErr != nil {
						return raiseOSError(ctx, waitErr, "")
					}
					continue
				}
			}
			return raiseOSError(ctx, err, "")
		}
	}))

	// recv_into(buffer, [nbytes, [flags]])
	socketTypeDict.Set(val.InternString("recv_into"), val.NewBuiltinFuncVal("recv_into", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "recv_into() takes at least 1 argument"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		var target []byte
		switch {
		case args[1].IsByteArray():
			target = args[1].AsByteArray().Data
		case args[1].IsMemoryView():
			target = args[1].AsMemoryView().Buf
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
			return val.NoneVal()
		}

		if len(args) > 2 && !args[2].IsNone() {
			nb64, ok := socketInt64(ctx, args[2], "nbytes")
			if !ok {
				return val.NoneVal()
			}
			nbytes := int(nb64)
			if nbytes < 0 {
				ctx.Raise(val.NewException(val.ValueErrorType, "negative buffersize in recv_into"))
				return val.NoneVal()
			}
			if nbytes < len(target) {
				target = target[:nbytes]
			}
		}

		for {
			n, err := syscall.Read(st.fd, target)
			if err == nil {
				return val.Int64Val(int64(n))
			}
			if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
				if st.getTimeout() == 0 {
					ctx.Raise(val.NewException(val.BlockingIOErrorType, "[Errno 11] Resource temporarily unavailable"))
					return val.NoneVal()
				} else if st.getTimeout() > 0 {
					waitErr := waitReady(st.fd, false, st.getTimeout())
					if waitErr == syscall.ETIMEDOUT {
						ctx.Raise(val.NewException(val.TimeoutErrorType, "timed out"))
						return val.NoneVal()
					}
					if waitErr != nil {
						return raiseOSError(ctx, waitErr, "")
					}
					continue
				}
			}
			return raiseOSError(ctx, err, "")
		}
	}))

	// sendto(data, [flags,] address)
	socketTypeDict.Set(val.InternString("sendto"), val.NewBuiltinFuncVal("sendto", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, "sendto() takes at least 2 arguments"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		var data []byte
		if args[1].IsBytes() {
			data = args[1].AsBytes().Data
		} else {
			data = []byte(args[1].AsString())
		}
		addrArg := args[2]
		if len(args) > 3 {
			addrArg = args[3]
		}
		sa, ok := pyToSockaddr(ctx, st.family, addrArg)
		if !ok {
			return val.NoneVal()
		}
		err := syscall.Sendto(st.fd, data, 0, sa)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return val.Int64Val(int64(len(data)))
	}))

	// recvfrom(bufsize, [flags])
	socketTypeDict.Set(val.InternString("recvfrom"), val.NewBuiltinFuncVal("recvfrom", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "recvfrom() takes at least 1 argument"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		bufSize64, ok := socketInt64(ctx, args[1], "bufsize")
		if !ok {
			return val.NoneVal()
		}
		bufSize := int(bufSize64)
		if bufSize < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "negative buffersize in recvfrom"))
			return val.NoneVal()
		}
		buf := make([]byte, bufSize)
		for {
			n, sa, err := syscall.Recvfrom(st.fd, buf, 0)
			if err == nil {
				return val.NewTupleVal(val.NewBytesVal(buf[:n]), sockaddrToPy(sa))
			}
			if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
				if st.getTimeout() == 0 {
					ctx.Raise(val.NewException(val.BlockingIOErrorType, "[Errno 11] Resource temporarily unavailable"))
					return val.NoneVal()
				} else if st.getTimeout() > 0 {
					waitErr := waitReady(st.fd, false, st.getTimeout())
					if waitErr == syscall.ETIMEDOUT {
						ctx.Raise(val.NewException(val.TimeoutErrorType, "timed out"))
						return val.NoneVal()
					}
					if waitErr != nil {
						return raiseOSError(ctx, waitErr, "")
					}
					continue
				}
			}
			return raiseOSError(ctx, err, "")
		}
	}))

	// settimeout
	socketTypeDict.Set(val.InternString("settimeout"), val.NewBuiltinFuncVal("settimeout", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if len(args) < 2 || args[1].IsNone() {
			st.setTimeout(-1.0)
			_ = syscall.SetNonblock(st.fd, false)
		} else {
			var t float64
			if args[1].IsFloat64() {
				t = args[1].AsFloat64()
			} else {
				n, ok := socketInt64(ctx, args[1], "timeout")
				if !ok {
					return val.NoneVal()
				}
				t = float64(n)
			}
			st.setTimeout(t)
			_ = syscall.SetNonblock(st.fd, true)
		}
		return val.NoneVal()
	}))

	// gettimeout
	socketTypeDict.Set(val.InternString("gettimeout"), val.NewBuiltinFuncVal("gettimeout", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if st.getTimeout() < 0 {
			return val.NoneVal()
		}
		return val.Float64Val(st.getTimeout())
	}))

	// setblocking
	socketTypeDict.Set(val.InternString("setblocking"), val.NewBuiltinFuncVal("setblocking", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "setblocking() takes 1 argument"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if args[1].IsTruthy() {
			st.setTimeout(-1.0)
			_ = syscall.SetNonblock(st.fd, false)
		} else {
			st.setTimeout(0.0)
			_ = syscall.SetNonblock(st.fd, true)
		}
		return val.NoneVal()
	}))

	// getblocking
	socketTypeDict.Set(val.InternString("getblocking"), val.NewBuiltinFuncVal("getblocking", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.BoolVal(st.getTimeout() != 0.0)
	}))

	// setsockopt
	socketTypeDict.Set(val.InternString("setsockopt"), val.NewBuiltinFuncVal("setsockopt", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 4 {
			ctx.Raise(val.NewException(val.TypeErrorType, "setsockopt() takes 3 arguments"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		level64, ok := socketInt64(ctx, args[1], "level")
		if !ok {
			return val.NoneVal()
		}
		level := int(level64)
		opt64, ok := socketInt64(ctx, args[2], "option")
		if !ok {
			return val.NoneVal()
		}
		opt := int(opt64)
		if args[3].IsBytes() {
			b := args[3].AsBytes().Data
			err := syscall.SetsockoptString(st.fd, level, opt, string(b))
			if err != nil {
				return raiseOSError(ctx, err, "")
			}
		} else {
			v64, ok := socketInt64(ctx, args[3], "value")
			if !ok {
				return val.NoneVal()
			}
			val := int(v64)
			err := syscall.SetsockoptInt(st.fd, level, opt, val)
			if err != nil {
				return raiseOSError(ctx, err, "")
			}
		}
		return val.NoneVal()
	}))

	// getsockopt
	socketTypeDict.Set(val.InternString("getsockopt"), val.NewBuiltinFuncVal("getsockopt", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getsockopt() takes at least 2 arguments"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		level64, ok := socketInt64(ctx, args[1], "level")
		if !ok {
			return val.NoneVal()
		}
		level := int(level64)
		opt64, ok := socketInt64(ctx, args[2], "option")
		if !ok {
			return val.NoneVal()
		}
		opt := int(opt64)
		v, err := syscall.GetsockoptInt(st.fd, level, opt)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return val.Int64Val(int64(v))
	}))

	// getsockname
	socketTypeDict.Set(val.InternString("getsockname"), val.NewBuiltinFuncVal("getsockname", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		sa, err := syscall.Getsockname(st.fd)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return sockaddrToPy(sa)
	}))

	// getpeername
	socketTypeDict.Set(val.InternString("getpeername"), val.NewBuiltinFuncVal("getpeername", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		sa, err := syscall.Getpeername(st.fd)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return sockaddrToPy(sa)
	}))

	// shutdown
	socketTypeDict.Set(val.InternString("shutdown"), val.NewBuiltinFuncVal("shutdown", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "shutdown() takes 1 argument"))
			return val.NoneVal()
		}
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		how64, ok := socketInt64(ctx, args[1], "how")
		if !ok {
			return val.NoneVal()
		}
		how := int(how64)
		err := syscall.Shutdown(st.fd, how)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return val.NoneVal()
	}))

	// close
	socketTypeDict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if args[0].IsInstance() {
			if id, ok := socketNativeIDOf(args[0]); ok {
				inst := args[0].AsInstance()
				nat := (*socketNative)(val.AsPointer(args[0]))
				if inst.Header.Type == socketType {
					nat.id = 0
				} else {
					inst.SetAttr(socketIDAttr, val.Int64Val(0))
				}
				cleanupSocketByID(id)
			}
		}
		return val.NoneVal()
	}))

	// detach
	socketTypeDict.Set(val.InternString("detach"), val.NewBuiltinFuncVal("detach", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSockState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		fd := st.fd
		id, ok := socketNativeIDOf(args[0])
		if !ok {
			return val.Int64Val(int64(fd))
		}
		inst := args[0].AsInstance()
		if inst.Header.Type == socketType {
			(*socketNative)(val.AsPointer(args[0])).id = 0
		} else {
			inst.SetAttr(socketIDAttr, val.Int64Val(0))
		}
		if v, ok := socketByID.LoadAndDelete(id); ok {
			s := v.(*socketState)
			s.mu.Lock()
			s.closed = true
			s.mu.Unlock()
			socketRegistry.CompareAndDelete(fd, s)
		}
		return val.Int64Val(int64(fd))
	}))

	// socketpair
	mod.Dict.Set(val.InternString("socketpair"), val.NewModuleFuncVal("socketpair", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		family := syscall.AF_UNIX
		typ := syscall.SOCK_STREAM
		proto := 0
		if len(args) > 0 {
			f64, ok := socketInt64(ctx, args[0], "family")
			if !ok {
				return val.NoneVal()
			}
			family = int(f64)
		}
		if len(args) > 1 {
			t64, ok := socketInt64(ctx, args[1], "type")
			if !ok {
				return val.NoneVal()
			}
			typ = int(t64)
		}
		if len(args) > 2 {
			p64, ok := socketInt64(ctx, args[2], "protocol")
			if !ok {
				return val.NoneVal()
			}
			proto = int(p64)
		}
		fds, err := syscall.Socketpair(family, typ, proto)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}

		makeSock := func(fd int) val.Value {
			st := &socketState{
				fd:      fd,
				family:  family,
				typ:     typ,
				proto:   proto,
				timeout: -1.0,
			}
			id := socketIDCounter.Add(1)
			st.id = id
			socketByID.Store(id, st)
			socketRegistry.Store(fd, st)
			nat := &socketNative{
				inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: socketType}, Shape: socketType.RootShape},
				id:   id,
			}
			runtime.AddCleanup(nat, cleanupSocketByID, id)
			return val.ObjectVal(&nat.inst.Header)
		}

		return val.NewTupleVal(makeSock(fds[0]), makeSock(fds[1]))
	}))

	// dup
	mod.Dict.Set(val.InternString("dup"), val.NewModuleFuncVal("dup", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "dup() takes 1 argument"))
			return val.NoneVal()
		}
		fd64, ok := socketInt64(ctx, args[0], "fileno")
		if !ok {
			return val.NoneVal()
		}
		fd := int(fd64)
		nfd, err := syscall.Dup(fd)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return val.Int64Val(int64(nfd))
	}))

	_ = binary.BigEndian
	return modVal
}
