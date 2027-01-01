//go:build unix

package vm

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	fdMap   = make(map[int]*os.File)
	fdMutex sync.Mutex
)

// physicalGetwd returns the kernel cwd rather than a logical $PWD spelling,
// matching CPython os.getcwd() on platforms where /tmp is a symlink.
func physicalGetwd() (string, error) {
	if syscall.ImplementsGetwd {
		return syscall.Getwd()
	}
	return os.Getwd()
}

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

// allocSyntheticFD registers f under its real OS descriptor. Using the real
// descriptor as the fdMap key keeps Python-level descriptors in one namespace:
// a synthetic key can never collide with a descriptor the kernel later hands
// to an unrelated open() call while the wrapped file is still alive.
//
//go:noinline
func allocSyntheticFD(f *os.File) int {
	fd := int(f.Fd())
	fdMutex.Lock()
	fdMap[fd] = f
	fdMutex.Unlock()
	return fd
}

//go:noinline
func realFDForPyFD(fd int) int {
	if f, ok := pyFileForFD(fd); ok && f != nil {
		return int(f.Fd())
	}
	return fd
}

var (
	environOnce sync.Once
	environType *val.PyType
)

func environEntries() [][2]string {
	raw := os.Environ()
	out := make([][2]string, 0, len(raw))
	for _, item := range raw {
		if k, v, ok := strings.Cut(item, "="); ok {
			out = append(out, [2]string{k, v})
		}
	}
	return out
}

func environKeys() []val.Value {
	raw := os.Environ()
	keys := make([]val.Value, 0, len(raw))
	for _, item := range raw {
		if k, _, ok := strings.Cut(item, "="); ok {
			keys = append(keys, val.NewStringVal(k))
		}
	}
	return keys
}

func initEnvironType() *val.PyType {
	environOnce.Do(func() {
		t := val.MustNewType("_Environ", []*val.PyType{val.ObjectType}, nil)
		t.Slots.MpSubscript = func(ctx *val.ExecContext, o, key val.Value) val.Value {
			k := key.AsString()
			if v, ok := os.LookupEnv(k); ok {
				return val.NewStringVal(v)
			}
			ctx.Raise(val.NewException(val.KeyErrorType, k))
			return val.NoneVal()
		}
		t.Slots.MpAssSubscript = func(ctx *val.ExecContext, o, key, value val.Value) val.Value {
			if !key.IsAnyString() || !value.IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "str expected"))
				return val.NoneVal()
			}
			_ = os.Setenv(key.AsString(), value.AsString())
			return val.NoneVal()
		}
		t.Dict.Set(val.InternString("__delitem__"), val.NewBuiltinFuncVal("__delitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 || !args[1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "str expected"))
				return val.NoneVal()
			}
			k := args[1].AsString()
			if _, ok := os.LookupEnv(k); !ok {
				ctx.Raise(val.NewException(val.KeyErrorType, k))
				return val.NoneVal()
			}
			_ = os.Unsetenv(k)
			return val.NoneVal()
		}))
		envLen := func(ctx *val.ExecContext, o val.Value) int64 {
			return int64(len(os.Environ()))
		}
		t.Slots.MpLen = envLen
		t.Slots.SqLen = envLen
		t.Slots.SqContains = func(ctx *val.ExecContext, o, key val.Value) val.Value {
			if !key.IsAnyString() {
				return val.BoolVal(false)
			}
			_, ok := os.LookupEnv(key.AsString())
			return val.BoolVal(ok)
		}
		t.Slots.TpIter = func(ctx *val.ExecContext, o val.Value) val.Value {
			lst := val.NewListVal(environKeys()...)
			if iter := lst.Type().Slots.TpIter; iter != nil {
				return iter(ctx, lst)
			}
			return val.NewListVal(environKeys()...)
		}
		t.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal("__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 || !args[1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "str expected"))
				return val.NoneVal()
			}
			k := args[1].AsString()
			if v, ok := os.LookupEnv(k); ok {
				return val.NewStringVal(v)
			}
			ctx.Raise(val.NewException(val.KeyErrorType, k))
			return val.NoneVal()
		}))
		t.Dict.Set(val.InternString("get"), val.NewBuiltinFuncVal("get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 || !args[1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "get() argument must be str"))
				return val.NoneVal()
			}
			if v, ok := os.LookupEnv(args[1].AsString()); ok {
				return val.NewStringVal(v)
			}
			if len(args) >= 3 {
				return args[2]
			}
			return val.NoneVal()
		}))
		t.Dict.Set(val.InternString("keys"), val.NewBuiltinFuncVal("keys", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NewListVal(environKeys()...)
		}))
		t.Dict.Set(val.InternString("items"), val.NewBuiltinFuncVal("items", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			entries := environEntries()
			items := make([]val.Value, 0, len(entries))
			for _, e := range entries {
				items = append(items, val.NewTuple2(val.NewStringVal(e[0]), val.NewStringVal(e[1])))
			}
			return val.NewListVal(items...)
		}))
		t.Dict.Set(val.InternString("values"), val.NewBuiltinFuncVal("values", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			entries := environEntries()
			items := make([]val.Value, 0, len(entries))
			for _, e := range entries {
				items = append(items, val.NewStringVal(e[1]))
			}
			return val.NewListVal(items...)
		}))
		t.Dict.Set(val.InternString("copy"), val.NewBuiltinFuncVal("copy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			d := val.NewDictVal(32).AsDict()
			for _, e := range environEntries() {
				d.Set(val.NewStringVal(e[0]), val.NewStringVal(e[1]))
			}
			return val.DictVal(d)
		}))
		t.Dict.Set(val.InternString("pop"), val.NewBuiltinFuncVal("pop", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 || !args[1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "pop() argument must be str"))
				return val.NoneVal()
			}
			k := args[1].AsString()
			if v, ok := os.LookupEnv(k); ok {
				_ = os.Unsetenv(k)
				return val.NewStringVal(v)
			}
			if len(args) >= 3 {
				return args[2]
			}
			ctx.Raise(val.NewException(val.KeyErrorType, k))
			return val.NoneVal()
		}))
		t.Dict.Set(val.InternString("setdefault"), val.NewBuiltinFuncVal("setdefault", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 || !args[1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "setdefault() argument must be str"))
				return val.NoneVal()
			}
			k := args[1].AsString()
			if v, ok := os.LookupEnv(k); ok {
				return val.NewStringVal(v)
			}
			dv := ""
			if len(args) >= 3 {
				dv = args[2].AsString()
			}
			_ = os.Setenv(k, dv)
			return val.NewStringVal(dv)
		}))
		t.Dict.Set(val.InternString("update"), val.NewBuiltinFuncVal("update", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			for _, a := range args[1:] {
				if a.IsDict() {
					for _, it := range a.AsDict().Items() {
						if it.Key.IsAnyString() && it.Value.IsAnyString() {
							_ = os.Setenv(it.Key.AsString(), it.Value.AsString())
						}
					}
				} else if a.IsInstance() && a.Type() == environType {
					for _, e := range environEntries() {
						_ = os.Setenv(e[0], e[1])
					}
				}
			}
			return val.NoneVal()
		}))
		t.Dict.Set(val.InternString("__copy__"), val.NewBuiltinFuncVal("__copy__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			d := val.NewDictVal(32).AsDict()
			for _, e := range environEntries() {
				d.Set(val.NewStringVal(e[0]), val.NewStringVal(e[1]))
			}
			return val.DictVal(d)
		}))
		t.Dict.Set(val.InternString("__deepcopy__"), val.NewBuiltinFuncVal("__deepcopy__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			d := val.NewDictVal(32).AsDict()
			for _, e := range environEntries() {
				d.Set(val.NewStringVal(e[0]), val.NewStringVal(e[1]))
			}
			return val.DictVal(d)
		}))
		t.Dict.Set(val.InternString("__eq__"), val.NewBuiltinFuncVal("__eq__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NotImplementedVal()
			}
			other := args[1]
			entries := environEntries()
			if other.IsDict() {
				it := other.AsDict().Items()
				if len(it) != len(entries) {
					return val.BoolVal(false)
				}
				for _, e := range entries {
					found := false
					for _, oit := range it {
						if oit.Key.IsAnyString() && oit.Key.AsString() == e[0] && oit.Value.IsAnyString() && oit.Value.AsString() == e[1] {
							found = true
							break
						}
					}
					if !found {
						return val.BoolVal(false)
					}
				}
				return val.BoolVal(true)
			}
			if other.IsInstance() && other.Type() == environType {
				return val.BoolVal(true)
			}
			return val.NotImplementedVal()
		}))
		t.Dict.Set(val.InternString("__ne__"), val.NewBuiltinFuncVal("__ne__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NotImplementedVal()
			}
			other := args[1]
			if other.IsDict() || (other.IsInstance() && other.Type() == environType) {
				eq := t.Dict
				_ = eq
				entries := environEntries()
				if other.IsDict() {
					it := other.AsDict().Items()
					if len(it) != len(entries) {
						return val.BoolVal(true)
					}
					for _, e := range entries {
						found := false
						for _, oit := range it {
							if oit.Key.IsAnyString() && oit.Key.AsString() == e[0] && oit.Value.IsAnyString() && oit.Value.AsString() == e[1] {
								found = true
								break
							}
						}
						if !found {
							return val.BoolVal(true)
						}
					}
					return val.BoolVal(false)
				}
				return val.BoolVal(false)
			}
			return val.NotImplementedVal()
		}))
		environType = t
		t.InvalidateVersion()
	})
	return environType
}

func newEnvironVal() val.Value {
	return val.NewInstanceOfType(initEnvironType())
}

func (e *Engine) createOSModule() val.Value {
	osModVal := val.NewModuleVal("os", "<stdlib>/lib/os.py")
	osMod := osModVal.AsModule()

	// Constants
	osMod.Dict.Set(val.InternString("sep"), val.NewStringVal(string(filepath.Separator)))
	osMod.Dict.Set(val.InternString("linesep"), val.NewStringVal("\n"))
	osMod.Dict.Set(val.InternString("pathsep"), val.NewStringVal(string(filepath.ListSeparator)))
	osMod.Dict.Set(val.InternString("name"), val.NewStringVal("posix"))

	// Environment: a write-through mapping backed by the process environment
	// so mutations are visible to os.getenv, time.tzset and subprocesses.
	osMod.Dict.Set(val.InternString("environ"), newEnvironVal())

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

	// getcwd() — physical path like CPython (Go os.Getwd prefers logical $PWD).
	osMod.Dict.Set(val.InternString("getcwd"), val.NewBuiltinFuncVal("getcwd", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		wd, err := physicalGetwd()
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

	// renames(old, new) — super-rename: create parent dirs for new, rename, prune empty parent dirs of old.
	osMod.Dict.Set(val.InternString("renames"), val.NewBuiltinFuncVal("renames", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "renames() takes 2 arguments"))
			return val.NoneVal()
		}
		oldPath := pathArg(ctx, args[0])
		newPath := pathArg(ctx, args[1])
		if head := filepath.Dir(newPath); head != "" && head != "." {
			if _, err := os.Stat(head); os.IsNotExist(err) {
				if err := os.MkdirAll(head, 0777); err != nil {
					return raiseOSError(ctx, err, head)
				}
			}
		}
		if err := os.Rename(oldPath, newPath); err != nil {
			return raiseOSError(ctx, err, oldPath)
		}
		head := filepath.Dir(oldPath)
		for head != "" && head != "." && head != string(filepath.Separator) {
			if err := os.Remove(head); err != nil {
				break
			}
			next := filepath.Dir(head)
			if next == head {
				break
			}
			head = next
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

	// cpu_count()
	osMod.Dict.Set(val.InternString("cpu_count"), val.NewBuiltinFuncVal("cpu_count", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 0 || len(kwnames) != 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "os.cpu_count() takes no arguments"))
			return val.NoneVal()
		}
		return val.Int64Val(int64(runtime.NumCPU()))
	}))

	// os.path is bound to the upstream posixpath module on first import of os
	// (see bindOSPath); it cannot load while the engine builds its modules.
	installPosix(osMod)

	return osModVal
}

func installSysconf(mod *val.PyModule) {
	names := sysconfNamesMap()
	namesDict := val.NewDictVal(len(names))
	d := namesDict.AsDict()
	for k, code := range names {
		d.Set(val.InternString(k), val.Int64Val(code))
	}
	mod.Dict.Set(val.InternString("sysconf_names"), namesDict)
	mod.Dict.Set(val.InternString("sysconf"), val.NewBuiltinFuncVal("sysconf", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) != 0 || len(args) != 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "sysconf() takes exactly one argument"))
			return val.NoneVal()
		}
		arg := args[0]
		var code int64
		if arg.IsAnyString() {
			c, ok := names[arg.AsString()]
			if !ok {
				ctx.Raise(val.NewException(val.ValueErrorType, "unrecognized configuration name"))
				return val.NoneVal()
			}
			code = c
		} else if n, ok := intOf(ctx, arg); ok {
			code = n
		} else {
			ctx.Raise(val.NewException(val.TypeErrorType, "configuration names must be strings or integers"))
			return val.NoneVal()
		}
		v, err := sysconfByCode(code)
		if err != nil {
			return raiseOSError(ctx, err, "")
		}
		return val.Int64Val(v)
	}))
}
