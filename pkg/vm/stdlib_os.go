//go:build unix

package vm

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	fdMap   = make(map[int]*os.File)
	fdNext  = 10
	fdMutex sync.Mutex
)

//go:noinline
func pyFileForFD(fd int) (*os.File, bool) {
	if fd == 0 {
		return os.Stdin, true
	}
	if fd == 1 {
		return os.Stdout, true
	}
	if fd == 2 {
		return os.Stderr, true
	}
	fdMutex.Lock()
	f, ok := fdMap[fd]
	fdMutex.Unlock()
	return f, ok
}

//go:noinline
func allocSyntheticFD(f *os.File) int {
	fdMutex.Lock()
	defer fdMutex.Unlock()
	for {
		cand := fdNext
		fdNext++
		if _, exists := fdMap[cand]; !exists {
			fdMap[cand] = f
			return cand
		}
	}
}

//go:noinline
func realFDForPyFD(fd int) int {
	if f, ok := pyFileForFD(fd); ok && f != nil {
		return int(f.Fd())
	}
	return fd
}

func (e *Engine) createOSModule() val.Value {
	osModVal := val.NewModuleVal("os", "")
	osMod := osModVal.AsModule()

	// Constants
	osMod.Dict.Set(val.InternString("sep"), val.NewStringVal(string(filepath.Separator)))
	osMod.Dict.Set(val.InternString("linesep"), val.NewStringVal("\n"))
	osMod.Dict.Set(val.InternString("pathsep"), val.NewStringVal(string(filepath.ListSeparator)))
	osMod.Dict.Set(val.InternString("name"), val.NewStringVal("posix"))

	// Environment
	envDictVal := val.NewDictVal(32)
	envDict := envDictVal.AsDict()
	for _, env := range os.Environ() {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) == 2 {
			envDict.Set(val.NewStringVal(parts[0]), val.NewStringVal(parts[1]))
		}
	}
	osMod.Dict.Set(val.InternString("environ"), envDictVal)

	// getenv(key, default=None)
	osMod.Dict.Set(val.InternString("getenv"), val.NewBuiltinFuncVal("getenv", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getenv() takes at least 1 argument"))
			return val.NoneVal()
		}
		key := args[0].AsString()
		if v, ok := os.LookupEnv(key); ok {
			return val.NewStringVal(v)
		}
		if len(args) >= 2 {
			return args[1]
		}
		return val.NoneVal()
	}))

	// putenv(key, val)
	osMod.Dict.Set(val.InternString("putenv"), val.NewBuiltinFuncVal("putenv", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "putenv() takes 2 arguments"))
			return val.NoneVal()
		}
		key := args[0].AsString()
		v := args[1].AsString()
		_ = os.Setenv(key, v)
		envDict.Set(args[0], args[1])
		return val.NoneVal()
	}))

	// unsetenv(key)
	osMod.Dict.Set(val.InternString("unsetenv"), val.NewBuiltinFuncVal("unsetenv", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "unsetenv() takes 1 argument"))
			return val.NoneVal()
		}
		key := args[0].AsString()
		_ = os.Unsetenv(key)
		return val.NoneVal()
	}))

	// getcwd()
	osMod.Dict.Set(val.InternString("getcwd"), val.NewBuiltinFuncVal("getcwd", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		wd, err := os.Getwd()
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return val.NewStringVal(wd)
	}))

	// chdir(path)
	osMod.Dict.Set(val.InternString("chdir"), val.NewBuiltinFuncVal("chdir", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "chdir() takes 1 argument"))
			return val.NoneVal()
		}
		path := pathArg(ctx, args[0])
		if err := os.Chdir(path); err != nil {
			return raiseOSError(ctx, err, path)
		}
		return val.NoneVal()
	}))

	// listdir(path=".")
	osMod.Dict.Set(val.InternString("listdir"), val.NewBuiltinFuncVal("listdir", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dir := "."
		if len(args) >= 1 && !args[0].IsNone() {
			dir = pathArg(ctx, args[0])
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return raiseOSError(ctx, err, dir)
		}
		items := make([]val.Value, len(entries))
		for i, ent := range entries {
			items[i] = val.NewStringVal(ent.Name())
		}
		return val.NewListVal(items...)
	}))

	// mkdir(path)
	osMod.Dict.Set(val.InternString("mkdir"), val.NewBuiltinFuncVal("mkdir", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "mkdir() takes 1 argument"))
			return val.NoneVal()
		}
		path := pathArg(ctx, args[0])
		if err := os.Mkdir(path, 0777); err != nil {
			return raiseOSError(ctx, err, path)
		}
		return val.NoneVal()
	}))

	// makedirs(path, exist_ok=False)
	osMod.Dict.Set(val.InternString("makedirs"), val.NewBuiltinFuncVal("makedirs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "makedirs() takes at least 1 argument"))
			return val.NoneVal()
		}
		path := pathArg(ctx, args[0])
		existOk := false
		if v, ok := kwArg(args, kwnames, "exist_ok"); ok {
			existOk = v.IsTruthy()
		} else if len(args) >= 2 {
			existOk = args[1].IsTruthy()
		}
		if _, serr := os.Stat(path); serr == nil && !existOk {
			ctx.Raise(newOSError(syscall.EEXIST, path, true))
			return val.NoneVal()
		}
		err := os.MkdirAll(path, 0777)
		if err != nil {
			return raiseOSError(ctx, err, path)
		}
		return val.NoneVal()
	}))

	// remove(path) / unlink(path)
	removeFn := val.NewBuiltinFuncVal("remove", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "remove() takes 1 argument"))
			return val.NoneVal()
		}
		path := pathArg(ctx, args[0])
		if err := os.Remove(path); err != nil {
			return raiseOSError(ctx, err, path)
		}
		return val.NoneVal()
	})
	osMod.Dict.Set(val.InternString("remove"), removeFn)
	osMod.Dict.Set(val.InternString("unlink"), removeFn)

	// rmdir(path)
	osMod.Dict.Set(val.InternString("rmdir"), val.NewBuiltinFuncVal("rmdir", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "rmdir() takes 1 argument"))
			return val.NoneVal()
		}
		path := pathArg(ctx, args[0])
		if err := os.Remove(path); err != nil {
			return raiseOSError(ctx, err, path)
		}
		return val.NoneVal()
	}))

	// rename(src, dst)
	osMod.Dict.Set(val.InternString("rename"), val.NewBuiltinFuncVal("rename", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "rename() takes 2 arguments"))
			return val.NoneVal()
		}
		src := pathArg(ctx, args[0])
		dst := pathArg(ctx, args[1])
		if err := os.Rename(src, dst); err != nil {
			return raiseOSError(ctx, err, src)
		}
		return val.NoneVal()
	}))

	// getpid()
	osMod.Dict.Set(val.InternString("getpid"), val.NewBuiltinFuncVal("getpid", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(int64(os.Getpid()))
	}))

	// Low-level fd operations
	osMod.Dict.Set(val.InternString("open"), val.NewBuiltinFuncVal("open", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "open() takes at least 2 arguments"))
			return val.NoneVal()
		}
		name := pathArg(ctx, args[0])
		flag := int(args[1].AsInt64())
		perm := os.FileMode(0666)
		if len(args) >= 3 {
			perm = os.FileMode(args[2].AsInt64())
		}
		f, err := os.OpenFile(name, flag, perm)
		if err != nil {
			return raiseOSError(ctx, err, name)
		}
		fd := allocSyntheticFD(f)
		return val.Int64Val(int64(fd))
	}))

	osMod.Dict.Set(val.InternString("fdopen"), val.NewBuiltinFuncVal("fdopen", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			if v, ok := kwArg(args, kwnames, "fd"); ok {
				pa = []val.Value{v}
			} else {
				ctx.Raise(val.NewException(val.TypeErrorType, "fdopen() missing required argument 'fd' (pos 1)"))
				return val.NoneVal()
			}
		}
		fdVal := pa[0]
		if !fdVal.IsInt64() {
			ctx.Raise(val.NewException(val.TypeErrorType, "fdopen() argument 1 must be int, not '"+fdVal.Type().Name+"'"))
			return val.NoneVal()
		}
		mode := "r"
		if len(pa) >= 2 && pa[1].IsAnyString() {
			mode = pa[1].AsString()
		} else if v, ok := kwArg(args, kwnames, "mode"); ok && v.IsAnyString() {
			mode = v.AsString()
		}
		for _, r := range mode {
			switch r {
			case 'r', 'w', 'a', '+', 'x', 'b', 't':
			default:
				ctx.Raise(val.NewException(val.ValueErrorType, "invalid mode: '"+mode+"'"))
				return val.NoneVal()
			}
		}
		buffering := int64(-1)
		if len(pa) >= 3 && pa[2].IsInt64() {
			buffering = pa[2].AsInt64()
		} else if v, ok := kwArg(args, kwnames, "buffering"); ok && v.IsInt64() {
			buffering = v.AsInt64()
		}
		isBinary := strings.Contains(mode, "b")
		if buffering == 0 && !isBinary {
			ctx.Raise(val.NewException(val.ValueErrorType, "can't have unbuffered text I/O"))
			return val.NoneVal()
		}
		if buffering < -1 {
			ctx.Raise(val.NewException(val.ValueErrorType, "invalid buffering size"))
			return val.NoneVal()
		}
		var encVal = val.NoneVal()
		hasEnc := false
		if len(pa) >= 4 {
			encVal, hasEnc = pa[3], true
		} else if v, ok := kwArg(args, kwnames, "encoding"); ok {
			encVal, hasEnc = v, true
		}
		var errsVal = val.NoneVal()
		hasErrs := false
		if len(pa) >= 5 {
			errsVal, hasErrs = pa[4], true
		} else if v, ok := kwArg(args, kwnames, "errors"); ok {
			errsVal, hasErrs = v, true
		}
		var newlineVal = val.NoneVal()
		hasNewline := false
		if len(pa) >= 6 {
			newlineVal, hasNewline = pa[5], true
		} else if v, ok := kwArg(args, kwnames, "newline"); ok {
			newlineVal, hasNewline = v, true
		}
		closefd := true
		if len(pa) >= 7 {
			closefd = pa[6].IsTruthy()
		} else if v, ok := kwArg(args, kwnames, "closefd"); ok {
			closefd = v.IsTruthy()
		}
		return openFileBuiltinValCtxEx(ctx, fdVal, mode, newlineVal, hasNewline, val.NoneVal(), encVal, hasEnc, errsVal, hasErrs, !closefd)
	}))

	osMod.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "close() takes 1 argument"))
			return val.NoneVal()
		}
		fd := int(args[0].AsInt64())
		fdMutex.Lock()
		f, ok := fdMap[fd]
		delete(fdMap, fd)
		fdMutex.Unlock()
		if !ok {
			if err := syscall.Close(fd); err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, "[Errno 9] Bad file descriptor"))
				return val.NoneVal()
			}
			return val.NoneVal()
		}
		_ = f.Close()
		return val.NoneVal()
	}))

	osMod.Dict.Set(val.InternString("dup"), val.NewBuiltinFuncVal("dup", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "dup() takes 1 argument"))
			return val.NoneVal()
		}
		fd := int(args[0].AsInt64())
		real := realFDForPyFD(fd)
		newReal, err := syscall.Dup(real)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		nf := os.NewFile(uintptr(newReal), "dup")
		if nf == nil {
			return raiseOSError(ctx, syscall.EBADF, "")
		}
		synth := allocSyntheticFD(nf)
		return val.Int64Val(int64(synth))
	}))

	osMod.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "read() takes 2 arguments"))
			return val.NoneVal()
		}
		fd := int(args[0].AsInt64())
		n := int(args[1].AsInt64())
		if f, ok := pyFileForFD(fd); ok {
			buf := make([]byte, n)
			readN, err := f.Read(buf)
			if err != nil && readN == 0 {
				return val.NewBytesVal(nil)
			}
			return val.NewBytesVal(buf[:readN])
		}
		buf := make([]byte, n)
		readN, err := syscall.Read(fd, buf)
		if err != nil && readN == 0 {
			return val.NewBytesVal(nil)
		}
		return val.NewBytesVal(buf[:readN])
	}))

	osMod.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "write() takes 2 arguments"))
			return val.NoneVal()
		}
		fd := int(args[0].AsInt64())
		var data []byte
		switch {
		case args[1].IsBytes():
			data = args[1].AsBytes().Data
		case args[1].IsByteArray():
			data = args[1].AsByteArray().Data
		case args[1].IsAnyString():
			data = []byte(args[1].AsString())
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
			return val.NoneVal()
		}
		if f, ok := pyFileForFD(fd); ok {
			writtenN, err := f.Write(data)
			if err != nil {
				return raiseOSError(ctx, err, "")
			}
			return val.Int64Val(int64(writtenN))
		}
		writtenN, err := syscall.Write(fd, data)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return val.Int64Val(int64(writtenN))
	}))

	// os.path is bound to the upstream posixpath module on first import of os
	// (see bindOSPath); it cannot load while the engine builds its modules.
	installPosix(osMod)

	return osModVal
}
