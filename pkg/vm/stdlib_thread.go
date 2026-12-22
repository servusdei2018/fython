package vm

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/servusdei2018/fython/pkg/val"
)

type threadState struct {
	target  val.Value
	args    []val.Value
	kwnames []val.Value
	ident   int64
	daemon  bool
	name    string
	started bool
	alive   bool
	done    chan struct{}
	ready   chan struct{}
	mu      sync.Mutex
}

type lockState struct {
	sem chan struct{}
}

type rlockState struct {
	mu     sync.Mutex
	cond   *sync.Cond
	owner  int64
	count  int
	wakeCh chan struct{}
}

type condState struct {
	lock    val.Value
	mu      sync.Mutex
	cond    *sync.Cond
	waiters []chan struct{}
}

var (
	threadLockType  *val.PyType
	threadRLockType *val.PyType
	threadCondType  *val.PyType
	threadType      *val.PyType
	localType       *val.PyType
	threadStateMap  sync.Map // map[*val.PyInstance]*threadState
	lockStateMap    sync.Map // map[*val.PyInstance]*lockState
	rlockStateMap   sync.Map // map[*val.PyInstance]*rlockState
	condStateMap    sync.Map // map[*val.PyInstance]*condState
	threadOnce      sync.Once
	threadCounter   int64 = 1
)

func getCurrentThreadIdent(ctx *val.ExecContext) int64 {
	if ctx != nil && ctx.ThreadID != 0 {
		return ctx.ThreadID
	}
	return 1
}

func initThreadModule() {
	threadOnce.Do(func() {
		getLockState := func(ctx *val.ExecContext, self val.Value) (*lockState, bool) {
			if !self.IsInstance() {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Lock' object"))
				return nil, false
			}
			inst := self.AsInstance()
			if v, ok := lockStateMap.Load(inst); ok {
				return v.(*lockState), true
			}
			st := &lockState{sem: make(chan struct{}, 1)}
			st.sem <- struct{}{}
			lockStateMap.Store(inst, st)
			return st, true
		}

		threadLockType = val.MustNewType("LockType", []*val.PyType{val.ObjectType}, nil)
		threadLockType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			inst := val.NewInstanceOfType(threadLockType)
			st := &lockState{sem: make(chan struct{}, 1)}
			st.sem <- struct{}{}
			lockStateMap.Store(inst.AsInstance(), st)
			return inst
		}

		threadLockType.Dict.Set(val.InternString("acquire"), val.NewBuiltinFuncVal("acquire", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "acquire() requires at least 0 arguments"))
				return val.NoneVal()
			}
			st, ok := getLockState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			numPos := len(args) - len(kwnames)
			blocking := true
			var timeout time.Duration = -1
			if numPos > 1 {
				blocking = args[1].IsTruthy()
			}
			if numPos > 2 && !args[2].IsNone() {
				if args[2].IsFloat64() {
					timeout = time.Duration(args[2].AsFloat64() * float64(time.Second))
				} else if args[2].IsInt64() {
					timeout = time.Duration(args[2].AsInt64()) * time.Second
				}
			}
			for i, kw := range kwnames {
				kwStr := kw.AsString()
				valIdx := len(args) - len(kwnames) + i
				v := args[valIdx]
				switch kwStr {
				case "blocking":
					blocking = v.IsTruthy()
				case "timeout":
					if !v.IsNone() {
						if v.IsFloat64() {
							timeout = time.Duration(v.AsFloat64() * float64(time.Second))
						} else if v.IsInt64() {
							timeout = time.Duration(v.AsInt64()) * time.Second
						}
					}
				}
			}

			if !blocking {
				select {
				case <-st.sem:
					return val.BoolVal(true)
				default:
					return val.BoolVal(false)
				}
			}
			if timeout < 0 {
				<-st.sem
				return val.BoolVal(true)
			}
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			select {
			case <-st.sem:
				return val.BoolVal(true)
			case <-timer.C:
				return val.BoolVal(false)
			}
		}))

		threadLockType.Dict.Set(val.InternString("release"), val.NewBuiltinFuncVal("release", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "release() requires at least 0 arguments"))
				return val.NoneVal()
			}
			st, ok := getLockState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			select {
			case st.sem <- struct{}{}:
				return val.NoneVal()
			default:
				ctx.Raise(val.NewException(val.RuntimeErrorType, "release unlocked lock"))
				return val.NoneVal()
			}
		}))

		threadLockType.Dict.Set(val.InternString("locked"), val.NewBuiltinFuncVal("locked", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "locked() requires at least 0 arguments"))
				return val.NoneVal()
			}
			st, ok := getLockState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			return val.BoolVal(len(st.sem) == 0)
		}))

		threadLockType.Dict.Set(val.InternString("__enter__"), val.NewBuiltinFuncVal("__enter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '__enter__' requires 1 argument"))
				return val.NoneVal()
			}
			self := args[0]
			st, ok := getLockState(ctx, self)
			if !ok {
				return val.NoneVal()
			}
			<-st.sem
			return self
		}))

		threadLockType.Dict.Set(val.InternString("__exit__"), val.NewBuiltinFuncVal("__exit__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '__exit__' requires at least 1 argument"))
				return val.NoneVal()
			}
			st, ok := getLockState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			select {
			case st.sem <- struct{}{}:
				return val.NoneVal()
			default:
				ctx.Raise(val.NewException(val.RuntimeErrorType, "release unlocked lock"))
				return val.NoneVal()
			}
		}))

		// RLock
		getRLockState := func(ctx *val.ExecContext, self val.Value) (*rlockState, bool) {
			if !self.IsInstance() {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires an 'RLock' object"))
				return nil, false
			}
			inst := self.AsInstance()
			if v, ok := rlockStateMap.Load(inst); ok {
				return v.(*rlockState), true
			}
			st := &rlockState{wakeCh: make(chan struct{})}
			st.cond = sync.NewCond(&st.mu)
			rlockStateMap.Store(inst, st)
			return st, true
		}

		threadRLockType = val.MustNewType("RLock", []*val.PyType{val.ObjectType}, nil)
		threadRLockType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			inst := val.NewInstanceOfType(threadRLockType)
			st := &rlockState{wakeCh: make(chan struct{})}
			st.cond = sync.NewCond(&st.mu)
			rlockStateMap.Store(inst.AsInstance(), st)
			return inst
		}

		threadRLockType.Dict.Set(val.InternString("acquire"), val.NewBuiltinFuncVal("RLock.acquire", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "acquire() requires at least 0 arguments"))
				return val.NoneVal()
			}
			st, ok := getRLockState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			ident := getCurrentThreadIdent(ctx)
			numPos := len(args) - len(kwnames)
			blocking := true
			var timeout time.Duration = -1

			if numPos > 1 {
				blocking = args[1].IsTruthy()
			}
			if numPos > 2 && !args[2].IsNone() {
				if args[2].IsFloat64() {
					timeout = time.Duration(args[2].AsFloat64() * float64(time.Second))
				} else if args[2].IsInt64() {
					timeout = time.Duration(args[2].AsInt64()) * time.Second
				}
			}
			for i, kw := range kwnames {
				valIdx := len(args) - len(kwnames) + i
				if valIdx < 0 || valIdx >= len(args) {
					continue
				}
				switch kw.AsString() {
				case "blocking":
					blocking = args[valIdx].IsTruthy()
				case "timeout":
					if !args[valIdx].IsNone() {
						if args[valIdx].IsFloat64() {
							timeout = time.Duration(args[valIdx].AsFloat64() * float64(time.Second))
						} else if args[valIdx].IsInt64() {
							timeout = time.Duration(args[valIdx].AsInt64()) * time.Second
						}
					}
				}
			}

			st.mu.Lock()

			if st.owner == ident {
				st.count++
				st.mu.Unlock()
				return val.BoolVal(true)
			}
			if st.owner == 0 {
				st.owner = ident
				st.count = 1
				st.mu.Unlock()
				return val.BoolVal(true)
			}
			if !blocking {
				st.mu.Unlock()
				return val.BoolVal(false)
			}

			if timeout < 0 {
				for st.owner != 0 {
					st.cond.Wait()
				}
				st.owner = ident
				st.count = 1
				st.mu.Unlock()
				return val.BoolVal(true)
			}

			deadline := time.Now().Add(timeout)
			ch := st.wakeCh
			for st.owner != 0 {
				rem := time.Until(deadline)
				if rem <= 0 {
					st.mu.Unlock()
					return val.BoolVal(false)
				}
				st.mu.Unlock()
				timer := time.NewTimer(rem)
				select {
				case <-ch:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
				case <-timer.C:
				}
				st.mu.Lock()
				if st.owner == 0 || st.owner == ident {
					break
				}
				ch = st.wakeCh
				if rem2 := time.Until(deadline); rem2 <= 0 {
					st.mu.Unlock()
					return val.BoolVal(false)
				}
			}
			if st.owner == ident {
				st.count++
			} else {
				st.owner = ident
				st.count = 1
			}
			st.mu.Unlock()
			return val.BoolVal(true)
		}))

		threadRLockType.Dict.Set(val.InternString("release"), val.NewBuiltinFuncVal("RLock.release", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "release() requires at least 0 arguments"))
				return val.NoneVal()
			}
			st, ok := getRLockState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			ident := getCurrentThreadIdent(ctx)

			st.mu.Lock()

			if st.owner != ident {
				st.mu.Unlock()
				ctx.Raise(val.NewException(val.RuntimeErrorType, "cannot release un-acquired lock"))
				return val.NoneVal()
			}
			st.count--
			if st.count == 0 {
				st.owner = 0
				st.cond.Signal()
				close(st.wakeCh)
				st.wakeCh = make(chan struct{})
			}
			st.mu.Unlock()
			return val.NoneVal()
		}))

		threadRLockType.Dict.Set(val.InternString("__enter__"), val.NewBuiltinFuncVal("__enter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '__enter__' requires 1 argument"))
				return val.NoneVal()
			}
			self := args[0]
			st, ok := getRLockState(ctx, self)
			if !ok {
				return val.NoneVal()
			}
			ident := getCurrentThreadIdent(ctx)
			st.mu.Lock()
			if st.owner == ident {
				st.count++
				st.mu.Unlock()
				return self
			}
			for st.owner != 0 {
				st.cond.Wait()
			}
			st.owner = ident
			st.count = 1
			st.mu.Unlock()
			return self
		}))

		threadRLockType.Dict.Set(val.InternString("__exit__"), val.NewBuiltinFuncVal("__exit__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '__exit__' requires at least 1 argument"))
				return val.NoneVal()
			}
			st, ok := getRLockState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			ident := getCurrentThreadIdent(ctx)
			st.mu.Lock()
			if st.owner != ident {
				st.mu.Unlock()
				ctx.Raise(val.NewException(val.RuntimeErrorType, "cannot release un-acquired lock"))
				return val.NoneVal()
			}
			st.count--
			if st.count == 0 {
				st.owner = 0
				st.cond.Signal()
				close(st.wakeCh)
				st.wakeCh = make(chan struct{})
			}
			st.mu.Unlock()
			return val.NoneVal()
		}))

		// Condition
		getCondState := func(ctx *val.ExecContext, self val.Value) (*condState, bool) {
			if !self.IsInstance() {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Condition' object"))
				return nil, false
			}
			inst := self.AsInstance()
			if v, ok := condStateMap.Load(inst); ok {
				return v.(*condState), true
			}
			st := &condState{}
			st.cond = sync.NewCond(&st.mu)
			condStateMap.Store(inst, st)
			return st, true
		}

		threadCondDict := val.NewDictVal(16).AsDict()
		threadCondType = val.MustNewType("Condition", []*val.PyType{val.ObjectType}, threadCondDict)

		threadCondType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			inst := val.NewInstanceOfType(threadCondType)
			st := &condState{}
			st.cond = sync.NewCond(&st.mu)
			var lockVal val.Value
			if len(args) > 0 && !args[0].IsNone() {
				lockVal = args[0]
			} else {
				lockVal = val.NewInstanceOfType(threadRLockType)
				rst := &rlockState{wakeCh: make(chan struct{})}
				rst.cond = sync.NewCond(&rst.mu)
				rlockStateMap.Store(lockVal.AsInstance(), rst)
			}
			st.lock = lockVal
			condStateMap.Store(inst.AsInstance(), st)
			return inst
		}

		threadCondDict.Set(val.InternString("acquire"), val.NewBuiltinFuncVal("Condition.acquire", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "acquire() requires self"))
				return val.NoneVal()
			}
			st, ok := getCondState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			if fn, _, ok := st.lock.Type().LookupMRO(val.InternString("acquire")); ok {
				passArgs := append([]val.Value{st.lock}, args[1:]...)
				if tpCall := fn.Type().Slots.TpCall; tpCall != nil {
					return tpCall(ctx, fn, passArgs, nil)
				}
			}
			return val.BoolVal(true)
		}))

		threadCondDict.Set(val.InternString("release"), val.NewBuiltinFuncVal("Condition.release", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "release() requires self"))
				return val.NoneVal()
			}
			st, ok := getCondState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			if fn, _, ok := st.lock.Type().LookupMRO(val.InternString("release")); ok {
				return ctx.Invoke1(fn, st.lock)
			}
			return val.NoneVal()
		}))

		threadCondDict.Set(val.InternString("wait"), val.NewBuiltinFuncVal("Condition.wait", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "wait() requires self"))
				return val.NoneVal()
			}
			st, ok := getCondState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			numPos := len(args) - len(kwnames)
			var timeout time.Duration = -1
			if numPos > 1 && !args[1].IsNone() {
				if args[1].IsFloat64() {
					timeout = time.Duration(args[1].AsFloat64() * float64(time.Second))
				} else if args[1].IsInt64() {
					timeout = time.Duration(args[1].AsInt64()) * time.Second
				}
			}
			for i, kw := range kwnames {
				valIdx := len(args) - len(kwnames) + i
				if valIdx < 0 || valIdx >= len(args) {
					continue
				}
				if kw.AsString() == "timeout" && !args[valIdx].IsNone() {
					if args[valIdx].IsFloat64() {
						timeout = time.Duration(args[valIdx].AsFloat64() * float64(time.Second))
					} else if args[valIdx].IsInt64() {
						timeout = time.Duration(args[valIdx].AsInt64()) * time.Second
					}
				}
			}

			ch := make(chan struct{}, 1)
			st.mu.Lock()
			st.waiters = append(st.waiters, ch)
			st.mu.Unlock()
			// Release lock
			if relFn, _, ok := st.lock.Type().LookupMRO(val.InternString("release")); ok {
				ctx.Invoke1(relFn, st.lock)
			}
			reacquire := func() {
				if acqFn, _, ok := st.lock.Type().LookupMRO(val.InternString("acquire")); ok {
					ctx.Invoke1(acqFn, st.lock)
				}
			}
			removeWaiter := func() {
				st.mu.Lock()
				for i, w := range st.waiters {
					if w == ch {
						st.waiters = append(st.waiters[:i], st.waiters[i+1:]...)
						break
					}
				}
				st.mu.Unlock()
			}
			if timeout < 0 {
				<-ch
				reacquire()
				return val.BoolVal(true)
			}

			timer := time.NewTimer(timeout)
			defer timer.Stop()
			select {
			case <-ch:
				reacquire()
				return val.BoolVal(true)
			case <-timer.C:
				removeWaiter()
				reacquire()
				return val.BoolVal(false)
			}
		}))

		threadCondDict.Set(val.InternString("notify"), val.NewBuiltinFuncVal("Condition.notify", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "notify() requires self"))
				return val.NoneVal()
			}
			st, ok := getCondState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			n := 1
			if len(args) > 1 && args[1].IsInt64() {
				n = int(args[1].AsInt64())
			}
			st.mu.Lock()
			for i := 0; i < n && len(st.waiters) > 0; i++ {
				w := st.waiters[0]
				st.waiters = st.waiters[1:]
				select {
				case w <- struct{}{}:
				default:
				}
			}
			st.mu.Unlock()
			return val.NoneVal()
		}))

		threadCondDict.Set(val.InternString("notify_all"), val.NewBuiltinFuncVal("Condition.notify_all", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st, ok := getCondState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			st.mu.Lock()
			for _, w := range st.waiters {
				select {
				case w <- struct{}{}:
				default:
				}
			}
			st.waiters = nil
			st.mu.Unlock()
			return val.NoneVal()
		}))
		threadCondDict.Set(val.InternString("notifyAll"), threadCondDict.Items()[len(threadCondDict.Items())-1].Value)

		threadCondDict.Set(val.InternString("__enter__"), val.NewBuiltinFuncVal("Condition.__enter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '__enter__' requires 1 argument"))
				return val.NoneVal()
			}
			self := args[0]
			st, ok := getCondState(ctx, self)
			if !ok {
				return val.NoneVal()
			}
			if fn, _, ok := st.lock.Type().LookupMRO(val.InternString("acquire")); ok {
				ctx.Invoke1(fn, st.lock)
			}
			return self
		}))

		threadCondDict.Set(val.InternString("__exit__"), val.NewBuiltinFuncVal("Condition.__exit__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '__exit__' requires at least 1 argument"))
				return val.NoneVal()
			}
			st, ok := getCondState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			if fn, _, ok := st.lock.Type().LookupMRO(val.InternString("release")); ok {
				ctx.Invoke1(fn, st.lock)
			}
			return val.NoneVal()
		}))

		threadTypeDict := val.NewDictVal(16).AsDict()
		threadType = val.MustNewType("Thread", []*val.PyType{val.ObjectType}, threadTypeDict)
		localType = initLocalType()
		threadType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			inst := val.NewInstanceOfType(threadType)
			initArgs := append([]val.Value{inst}, args...)
			if initFn, ok := threadTypeDict.Get(val.InternString("__init__")); ok && initFn.IsBuiltinFunc() {
				initFn.AsBuiltinFunc().Fn(ctx, initFn, initArgs, kwnames)
			}
			return inst
		}

		getThreadState := func(ctx *val.ExecContext, self val.Value) (*threadState, bool) {
			if !self.IsInstance() {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Thread' object"))
				return nil, false
			}
			if v, ok := threadStateMap.Load(self.AsInstance()); ok {
				return v.(*threadState), true
			}
			ctx.Raise(val.NewException(val.RuntimeErrorType, "Thread.__init__() not called"))
			return nil, false
		}

		threadTypeDict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("Thread.__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "Thread.__init__() takes at least 1 argument"))
				return val.NoneVal()
			}
			self := args[0]
			st := &threadState{
				name:   "Thread",
				daemon: false,
				done:   make(chan struct{}),
				ready:  make(chan struct{}),
			}

			// Parse keyword arguments
			for i, kw := range kwnames {
				kwStr := kw.AsString()
				valIdx := len(args) - len(kwnames) + i
				val := args[valIdx]
				switch kwStr {
				case "target":
					st.target = val
				case "name":
					st.name = val.AsString()
				case "daemon":
					st.daemon = val.IsTruthy()
				case "args":
					if val.IsTuple() {
						st.args = append(st.args, val.AsTuple().Items...)
					} else if val.IsList() {
						st.args = append(st.args, val.AsList().Items...)
					}
				case "kwargs":
					if val.IsDict() {
						val.AsDict().EnsureCombined()
						for _, entry := range val.AsDict().Entries {
							if entry.Active {
								st.kwnames = append(st.kwnames, entry.Key)
								st.args = append(st.args, entry.Value)
							}
						}
					}
				}
			}

			// Positional arguments (excluding self and keyword args)
			numPos := len(args) - len(kwnames)
			if numPos > 1 && st.target.IsNone() {
				st.target = args[1]
			}
			if numPos > 2 && len(st.args) == 0 {
				if args[2].IsTuple() {
					st.args = append(st.args, args[2].AsTuple().Items...)
				} else if args[2].IsList() {
					st.args = append(st.args, args[2].AsList().Items...)
				}
			}

			threadStateMap.Store(self.AsInstance(), st)
			return val.NoneVal()
		}))

		threadTypeDict.Set(val.InternString("run"), val.NewBuiltinFuncVal("run", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "run() missing required argument 'self'"))
				return val.NoneVal()
			}
			st, ok := getThreadState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			if !st.target.IsNone() {
				return ctx.Call(st.target, st.args, st.kwnames)
			}
			return val.NoneVal()
		}))

		threadTypeDict.Set(val.InternString("start"), val.NewBuiltinFuncVal("start", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			val.SetMultiThreaded(true)
			st, ok := getThreadState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			st.mu.Lock()
			if st.started {
				st.mu.Unlock()
				ctx.Raise(val.NewException(val.RuntimeErrorType, "threads can only be started once"))
				return val.NoneVal()
			}
			st.started = true
			st.alive = true
			st.ident = atomic.AddInt64(&threadCounter, 1)
			st.mu.Unlock()

			target := st.target
			callArgs := st.args
			kwNames := st.kwnames
			doneCh := st.done
			readyCh := st.ready
			ident := st.ident
			self := args[0]

			go func() {
				// Signal bootstrap completion before running target, without
				// holding st.mu. Matches CPython's _started event: start()
				// itself never blocks, so no deadlock when start() is called
				// under a user lock.
				close(readyCh)
				defer close(doneCh)
				defer func() {
					st.mu.Lock()
					st.alive = false
					st.mu.Unlock()
				}()
				defer func() {
					_ = recover()
				}()

				threadCtx, release := val.AcquireExecContextHook()
				defer release()
				threadCtx.ThreadID = ident
				runName := val.InternString("run")
				runAttr := val.GetAttrCtx(threadCtx, self, runName)
				if !threadCtx.HasException() && !runAttr.IsNone() && !runAttr.IsUnbound() {
					threadCtx.Invoke0(runAttr)
				} else if !target.IsNone() && !threadCtx.HasException() {
					threadCtx.Call(target, callArgs, kwNames)
				}
			}()

			return val.NoneVal()
		}))

		threadTypeDict.Set(val.InternString("join"), val.NewBuiltinFuncVal("join", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st, ok := getThreadState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			if !st.started {
				ctx.Raise(val.NewException(val.RuntimeErrorType, "cannot join thread before it is started"))
				return val.NoneVal()
			}
			var timeout time.Duration = -1
			if len(args) > 1 && !args[1].IsNone() {
				if args[1].IsFloat64() {
					timeout = time.Duration(args[1].AsFloat64() * float64(time.Second))
				} else if args[1].IsInt64() {
					timeout = time.Duration(args[1].AsInt64()) * time.Second
				}
			}

			if timeout >= 0 {
				timer := time.NewTimer(timeout)
				select {
				case <-st.done:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
				case <-timer.C:
				}
			} else {
				<-st.done
			}
			return val.NoneVal()
		}))

		threadTypeDict.Set(val.InternString("is_alive"), val.NewBuiltinFuncVal("is_alive", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st, ok := getThreadState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			st.mu.Lock()
			defer st.mu.Unlock()
			return val.BoolVal(st.alive)
		}))

		makeProp := func(name string, getter func(st *threadState) val.Value, setter func(st *threadState, v val.Value)) {
			setFn := val.NoneVal()
			if setter != nil {
				setFn = val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
					st, ok := getThreadState(ctx, args[0])
					if !ok {
						return val.NoneVal()
					}
					setter(st, args[1])
					return val.NoneVal()
				})
			}
			getFn := val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				st, ok := getThreadState(ctx, args[0])
				if !ok {
					return val.NoneVal()
				}
				return getter(st)
			})
			threadTypeDict.Set(val.InternString(name), val.NewPropertyVal(getFn, setFn, val.NoneVal()))
		}

		makeProp("ident", func(st *threadState) val.Value {
			if st.ident == 0 {
				return val.NoneVal()
			}
			return val.Int64Val(st.ident)
		}, nil)

		makeProp("daemon", func(st *threadState) val.Value {
			return val.BoolVal(st.daemon)
		}, func(st *threadState, v val.Value) {
			st.daemon = v.IsTruthy()
		})

		makeProp("name", func(st *threadState) val.Value {
			return val.NewStringVal(st.name)
		}, func(st *threadState, v val.Value) {
			st.name = v.AsString()
		})
	})
}

func (e *Engine) createThreadModule() val.Value {
	initThreadModule()
	modVal := val.NewModuleVal("_thread", "")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("LockType"), val.TypeVal(threadLockType))
	mod.Dict.Set(val.InternString("RLock"), val.TypeVal(threadRLockType))
	mod.Dict.Set(val.InternString("_local"), val.TypeVal(localType))
	mod.Dict.Set(val.InternString("allocate_lock"), val.NewBuiltinFuncVal("allocate_lock", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewInstanceOfType(threadLockType)
	}))
	mod.Dict.Set(val.InternString("get_ident"), val.NewBuiltinFuncVal("get_ident", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		id := atomic.LoadInt64(&threadCounter)
		return val.Int64Val(id)
	}))
	mod.Dict.Set(val.InternString("TIMEOUT_MAX"), val.Int64Val(9223372036))
	mod.Dict.Set(val.InternString("error"), val.TypeVal(val.RuntimeErrorType))

	mod.Dict.Set(val.InternString("start_new_thread"), val.NewBuiltinFuncVal("start_new_thread", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "start_new_thread expected at least 2 arguments"))
			return val.NoneVal()
		}
		fn := args[0]
		var callArgs []val.Value
		if args[1].IsTuple() {
			callArgs = args[1].AsTuple().Items
		} else if args[1].IsList() {
			callArgs = args[1].AsList().Items
		}
		var kwNames []val.Value
		if len(args) > 2 && args[2].IsDict() {
			args[2].AsDict().EnsureCombined()
			for _, entry := range args[2].AsDict().Entries {
				if entry.Active {
					kwNames = append(kwNames, entry.Key)
					callArgs = append(callArgs, entry.Value)
				}
			}
		}

		val.SetMultiThreaded(true)
		thID := atomic.AddInt64(&threadCounter, 1)

		go func() {
			threadCtx, release := val.AcquireExecContextHook()
			defer release()
			threadCtx.ThreadID = thID
			defer func() {
				_ = recover()
			}()
			if tpCall := fn.Type().Slots.TpCall; tpCall != nil {
				tpCall(threadCtx, fn, callArgs, kwNames)
			}
		}()

		return val.Int64Val(thID)
	}))

	return modVal
}

func (e *Engine) createThreadingModule() val.Value {
	initThreadModule()
	modVal := val.NewModuleVal("threading", "")
	mod := modVal.AsModule()

	// Event type
	eventTypeDict := val.NewDictVal(8).AsDict()
	eventType := val.MustNewType("Event", []*val.PyType{val.ObjectType}, eventTypeDict)
	type eventState struct {
		flag   bool
		cond   *sync.Cond
		mu     sync.Mutex
		waitCh chan struct{}
	}
	var eventStateMap sync.Map

	newEventState := func() *eventState {
		es := &eventState{waitCh: make(chan struct{})}
		es.cond = sync.NewCond(&es.mu)
		return es
	}

	eventType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		inst := val.NewInstanceOfType(eventType)
		es := newEventState()
		eventStateMap.Store(inst.AsInstance(), es)
		return inst
	}

	getEventState := func(ctx *val.ExecContext, self val.Value) (*eventState, bool) {
		if !self.IsInstance() {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires an 'Event' object"))
			return nil, false
		}
		if v, ok := eventStateMap.Load(self.AsInstance()); ok {
			return v.(*eventState), true
		}
		es := newEventState()
		eventStateMap.Store(self.AsInstance(), es)
		return es, true
	}

	eventTypeDict.Set(val.InternString("is_set"), val.NewBuiltinFuncVal("is_set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		es, ok := getEventState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		es.mu.Lock()
		defer es.mu.Unlock()
		return val.BoolVal(es.flag)
	}))
	eventTypeDict.Set(val.InternString("isSet"), eventTypeDict.Items()[len(eventTypeDict.Items())-1].Value)

	eventTypeDict.Set(val.InternString("set"), val.NewBuiltinFuncVal("set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		es, ok := getEventState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		es.mu.Lock()
		if !es.flag {
			es.flag = true
			close(es.waitCh)
		}
		es.mu.Unlock()
		return val.NoneVal()
	}))

	eventTypeDict.Set(val.InternString("clear"), val.NewBuiltinFuncVal("clear", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		es, ok := getEventState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		es.mu.Lock()
		if es.flag {
			es.flag = false
			es.waitCh = make(chan struct{})
		}
		es.mu.Unlock()
		return val.NoneVal()
	}))

	eventTypeDict.Set(val.InternString("wait"), val.NewBuiltinFuncVal("wait", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		es, ok := getEventState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		numPos := len(args) - len(kwnames)
		var timeout time.Duration = -1
		if numPos > 1 && !args[1].IsNone() {
			if args[1].IsFloat64() {
				timeout = time.Duration(args[1].AsFloat64() * float64(time.Second))
			} else if args[1].IsInt64() {
				timeout = time.Duration(args[1].AsInt64()) * time.Second
			}
		}
		for i, kw := range kwnames {
			valIdx := len(args) - len(kwnames) + i
			if valIdx < 0 || valIdx >= len(args) {
				continue
			}
			if kw.AsString() == "timeout" && !args[valIdx].IsNone() {
				if args[valIdx].IsFloat64() {
					timeout = time.Duration(args[valIdx].AsFloat64() * float64(time.Second))
				} else if args[valIdx].IsInt64() {
					timeout = time.Duration(args[valIdx].AsInt64()) * time.Second
				}
			}
		}

		es.mu.Lock()
		if es.flag {
			es.mu.Unlock()
			return val.BoolVal(true)
		}
		if timeout < 0 {
			ch := es.waitCh
			for !es.flag {
				es.mu.Unlock()
				<-ch
				es.mu.Lock()
				if es.flag {
					break
				}
				ch = es.waitCh
			}
			v := es.flag
			es.mu.Unlock()
			return val.BoolVal(v)
		}

		ch := es.waitCh
		es.mu.Unlock()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-ch:
			es.mu.Lock()
			v := es.flag
			es.mu.Unlock()
			return val.BoolVal(v)
		case <-timer.C:
			es.mu.Lock()
			v := es.flag
			es.mu.Unlock()
			return val.BoolVal(v)
		}
	}))

	// Semaphore & BoundedSemaphore
	type semaphoreState struct {
		value     int64
		maxValue  int64
		isBounded bool
		mu        sync.Mutex
		cond      *sync.Cond
		wakeCh    chan struct{}
	}
	var semStateMap sync.Map

	newSemaphoreState := func(v int64, max int64, bounded bool) *semaphoreState {
		st := &semaphoreState{value: v, maxValue: max, isBounded: bounded, wakeCh: make(chan struct{})}
		st.cond = sync.NewCond(&st.mu)
		return st
	}

	semTypeDict := val.NewDictVal(8).AsDict()
	semType := val.MustNewType("Semaphore", []*val.PyType{val.ObjectType}, semTypeDict)
	semType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		inst := val.NewInstanceOfType(semType)
		var v int64 = 1
		if len(args) > 0 && args[0].IsInt64() {
			v = args[0].AsInt64()
		}
		if v < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "semaphore initial value must be >= 0"))
			return val.NoneVal()
		}
		st := newSemaphoreState(v, v, false)
		semStateMap.Store(inst.AsInstance(), st)
		return inst
	}

	getSemState := func(ctx *val.ExecContext, self val.Value) (*semaphoreState, bool) {
		if !self.IsInstance() {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Semaphore' object"))
			return nil, false
		}
		if v, ok := semStateMap.Load(self.AsInstance()); ok {
			return v.(*semaphoreState), true
		}
		st := newSemaphoreState(1, 1, false)
		semStateMap.Store(self.AsInstance(), st)
		return st, true
	}

	semTypeDict.Set(val.InternString("acquire"), val.NewBuiltinFuncVal("acquire", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSemState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		numPos := len(args) - len(kwnames)
		blocking := true
		var timeout time.Duration = -1
		if numPos > 1 {
			blocking = args[1].IsTruthy()
		}
		if numPos > 2 && !args[2].IsNone() {
			if args[2].IsFloat64() {
				timeout = time.Duration(args[2].AsFloat64() * float64(time.Second))
			} else if args[2].IsInt64() {
				timeout = time.Duration(args[2].AsInt64()) * time.Second
			}
		}
		for i, kw := range kwnames {
			valIdx := len(args) - len(kwnames) + i
			if valIdx < 0 || valIdx >= len(args) {
				continue
			}
			switch kw.AsString() {
			case "blocking":
				blocking = args[valIdx].IsTruthy()
			case "timeout":
				if !args[valIdx].IsNone() {
					if args[valIdx].IsFloat64() {
						timeout = time.Duration(args[valIdx].AsFloat64() * float64(time.Second))
					} else if args[valIdx].IsInt64() {
						timeout = time.Duration(args[valIdx].AsInt64()) * time.Second
					}
				}
			}
		}

		st.mu.Lock()
		if !blocking {
			if st.value > 0 {
				st.value--
				st.mu.Unlock()
				return val.BoolVal(true)
			}
			st.mu.Unlock()
			return val.BoolVal(false)
		}
		if st.value > 0 {
			st.value--
			st.mu.Unlock()
			return val.BoolVal(true)
		}
		if timeout < 0 {
			ch := st.wakeCh
			for st.value <= 0 {
				st.mu.Unlock()
				<-ch
				st.mu.Lock()
				if st.value > 0 {
					break
				}
				ch = st.wakeCh
			}
			st.value--
			st.mu.Unlock()
			return val.BoolVal(true)
		}

		deadline := time.Now().Add(timeout)
		ch := st.wakeCh
		for {
			rem := time.Until(deadline)
			if rem <= 0 {
				st.mu.Unlock()
				return val.BoolVal(false)
			}
			st.mu.Unlock()
			timer := time.NewTimer(rem)
			select {
			case <-ch:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			case <-timer.C:
			}
			st.mu.Lock()
			if st.value > 0 {
				st.value--
				st.mu.Unlock()
				return val.BoolVal(true)
			}
			if time.Until(deadline) <= 0 {
				st.mu.Unlock()
				return val.BoolVal(false)
			}
			ch = st.wakeCh
		}
	}))

	semTypeDict.Set(val.InternString("release"), val.NewBuiltinFuncVal("release", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSemState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		var n int64 = 1
		if len(args) > 1 && args[1].IsInt64() {
			n = args[1].AsInt64()
		}
		st.mu.Lock()
		if st.isBounded && st.value+n > st.maxValue {
			st.mu.Unlock()
			ctx.Raise(val.NewException(val.ValueErrorType, "Semaphore released too many times"))
			return val.NoneVal()
		}
		st.value += n
		close(st.wakeCh)
		st.wakeCh = make(chan struct{})
		st.mu.Unlock()
		return val.NoneVal()
	}))

	semTypeDict.Set(val.InternString("__enter__"), val.NewBuiltinFuncVal("__enter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSemState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		ch := st.wakeCh
		for st.value <= 0 {
			st.mu.Unlock()
			<-ch
			st.mu.Lock()
			ch = st.wakeCh
		}
		st.value--
		st.mu.Unlock()
		return args[0]
	}))

	semTypeDict.Set(val.InternString("__exit__"), val.NewBuiltinFuncVal("__exit__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSemState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		st.value++
		close(st.wakeCh)
		st.wakeCh = make(chan struct{})
		st.mu.Unlock()
		return val.NoneVal()
	}))

	bsemTypeDict := val.NewDictVal(8).AsDict()
	bsemType := val.MustNewType("BoundedSemaphore", []*val.PyType{semType}, bsemTypeDict)
	bsemType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		inst := val.NewInstanceOfType(bsemType)
		var v int64 = 1
		if len(args) > 0 && args[0].IsInt64() {
			v = args[0].AsInt64()
		}
		if v < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "semaphore initial value must be >= 0"))
			return val.NoneVal()
		}
		st := newSemaphoreState(v, v, true)
		semStateMap.Store(inst.AsInstance(), st)
		return inst
	}

	mod.Dict.Set(val.InternString("Lock"), val.TypeVal(threadLockType))
	mod.Dict.Set(val.InternString("RLock"), val.TypeVal(threadRLockType))
	mod.Dict.Set(val.InternString("Condition"), val.TypeVal(threadCondType))
	mod.Dict.Set(val.InternString("Thread"), val.TypeVal(threadType))
	mod.Dict.Set(val.InternString("Event"), val.TypeVal(eventType))
	mod.Dict.Set(val.InternString("Semaphore"), val.TypeVal(semType))
	mod.Dict.Set(val.InternString("BoundedSemaphore"), val.TypeVal(bsemType))

	brokenBarrierErrType := val.MustNewType("BrokenBarrierError", []*val.PyType{val.RuntimeErrorType}, nil)
	mod.Dict.Set(val.InternString("BrokenBarrierError"), val.TypeVal(brokenBarrierErrType))

	type barrierState struct {
		mu      sync.Mutex
		cond    *sync.Cond
		parties int64
		action  val.Value
		timeout float64
		hasTout bool
		count   int64
		gen     int64
		broken  bool
	}
	var barrierStateMap sync.Map // map[*val.PyInstance]*barrierState
	barrierDict := val.NewDictVal(8).AsDict()
	barrierType := val.MustNewType("Barrier", []*val.PyType{val.ObjectType}, barrierDict)
	barrierType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		var partiesVal val.Value
		haveParties := false
		if len(pa) >= 1 {
			partiesVal = pa[0]
			haveParties = true
		} else if v, ok := kwArg(args, kwnames, "parties"); ok {
			partiesVal = v
			haveParties = true
		}
		if !haveParties {
			ctx.Raise(val.NewException(val.TypeErrorType, "Barrier() missing required argument: 'parties'"))
			return val.NoneVal()
		}
		if partiesVal.Kind() != val.KindInt64 {
			ctx.Raise(val.NewException(val.TypeErrorType, "Barrier() parties must be an integer"))
			return val.NoneVal()
		}
		parties := partiesVal.AsInt64()
		action := val.NoneVal()
		if len(pa) >= 2 {
			action = pa[1]
		} else if v, ok := kwArg(args, kwnames, "action"); ok {
			action = v
		}
		var timeout float64
		hasTout := false
		var toutVal val.Value
		if len(pa) >= 3 {
			toutVal = pa[2]
		} else if v, ok := kwArg(args, kwnames, "timeout"); ok {
			toutVal = v
		}
		if toutVal != (val.Value{}) && toutVal.Kind() != val.KindNone {
			switch toutVal.Kind() {
			case val.KindFloat64:
				timeout = toutVal.AsFloat64()
				hasTout = true
			case val.KindInt64:
				timeout = float64(toutVal.AsInt64())
				hasTout = true
			}
		}
		cls := barrierType
		if callable.Kind() == val.KindType {
			cls = callable.AsType()
		}
		inst := val.NewInstanceOfType(cls)
		st := &barrierState{parties: parties, action: action, timeout: timeout, hasTout: hasTout}
		st.cond = sync.NewCond(&st.mu)
		barrierStateMap.Store(inst.AsInstance(), st)
		return inst
	}
	getBarrier := func(ctx *val.ExecContext, self val.Value) *barrierState {
		if !self.IsInstance() {
			ctx.Raise(val.NewException(val.TypeErrorType, "expected Barrier object"))
			return nil
		}
		v, ok := barrierStateMap.Load(self.AsInstance())
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "uninitialized Barrier object"))
			return nil
		}
		return v.(*barrierState)
	}
	barrierDict.Set(val.InternString("wait"), val.NewBuiltinFuncVal("wait", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "wait() missing self"))
			return val.NoneVal()
		}
		st := getBarrier(ctx, args[0])
		if st == nil {
			return val.NoneVal()
		}
		pa := posArgs(args[1:], kwnames)
		timeout := st.timeout
		hasTout := st.hasTout
		var tv val.Value
		if len(pa) >= 1 {
			tv = pa[0]
		} else if v, ok := kwArg(args, kwnames, "timeout"); ok {
			tv = v
		}
		if tv != (val.Value{}) && tv.Kind() != val.KindNone {
			switch tv.Kind() {
			case val.KindFloat64:
				timeout = tv.AsFloat64()
				hasTout = true
			case val.KindInt64:
				timeout = float64(tv.AsInt64())
				hasTout = true
			}
		}
		st.mu.Lock()
		if st.broken {
			st.mu.Unlock()
			ctx.Raise(val.NewException(brokenBarrierErrType, "Barrier is broken"))
			return val.NoneVal()
		}
		index := st.count
		st.count++
		gen := st.gen
		if st.count >= st.parties {
			st.count = 0
			st.gen++
			action := st.action
			st.cond.Broadcast()
			st.mu.Unlock()
			if action.Kind() != val.KindNone {
				ctx.Call(action, nil, nil)
				if ctx.HasException() {
					st.mu.Lock()
					st.broken = true
					st.cond.Broadcast()
					st.mu.Unlock()
					return val.NoneVal()
				}
			}
			return val.Int64Val(index)
		}
		if hasTout {
			done := make(chan struct{})
			go func() {
				timer := time.NewTimer(time.Duration(timeout * float64(time.Second)))
				defer timer.Stop()
				select {
				case <-timer.C:
					st.mu.Lock()
					if st.gen == gen && !st.broken {
						st.broken = true
						st.cond.Broadcast()
					}
					st.mu.Unlock()
				case <-done:
				}
			}()
			for st.gen == gen && !st.broken {
				st.cond.Wait()
			}
			close(done)
		} else {
			for st.gen == gen && !st.broken {
				st.cond.Wait()
			}
		}
		broken := st.broken
		st.mu.Unlock()
		if broken {
			ctx.Raise(val.NewException(brokenBarrierErrType, "Barrier is broken"))
			return val.NoneVal()
		}
		return val.Int64Val(index)
	}))
	barrierDict.Set(val.InternString("reset"), val.NewBuiltinFuncVal("reset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.NoneVal()
		}
		st := getBarrier(ctx, args[0])
		if st == nil {
			return val.NoneVal()
		}
		st.mu.Lock()
		st.count = 0
		st.gen++
		st.broken = false
		st.cond.Broadcast()
		st.mu.Unlock()
		return val.NoneVal()
	}))
	barrierDict.Set(val.InternString("abort"), val.NewBuiltinFuncVal("abort", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.NoneVal()
		}
		st := getBarrier(ctx, args[0])
		if st == nil {
			return val.NoneVal()
		}
		st.mu.Lock()
		st.broken = true
		st.cond.Broadcast()
		st.mu.Unlock()
		return val.NoneVal()
	}))
	barrierDict.Set(val.InternString("parties"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("parties", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st := getBarrier(ctx, args[0])
			if st == nil {
				return val.NoneVal()
			}
			return val.Int64Val(st.parties)
		}), val.NoneVal(), val.NoneVal(),
	))
	barrierDict.Set(val.InternString("n_waiting"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("n_waiting", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st := getBarrier(ctx, args[0])
			if st == nil {
				return val.NoneVal()
			}
			st.mu.Lock()
			c := st.count
			st.mu.Unlock()
			return val.Int64Val(c)
		}), val.NoneVal(), val.NoneVal(),
	))
	barrierDict.Set(val.InternString("broken"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("broken", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st := getBarrier(ctx, args[0])
			if st == nil {
				return val.NoneVal()
			}
			st.mu.Lock()
			b := st.broken
			st.mu.Unlock()
			return val.BoolVal(b)
		}), val.NoneVal(), val.NoneVal(),
	))
	barrierType.InvalidateVersion()
	mod.Dict.Set(val.InternString("Barrier"), val.TypeVal(barrierType))
	mod.Dict.Set(val.InternString("_register_atexit"), val.NewBuiltinFuncVal("_register_atexit", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	mod.Dict.Set(val.InternString("get_ident"), val.NewBuiltinFuncVal("get_ident", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		id := getCurrentThreadIdent(ctx)
		return val.Int64Val(id)
	}))
	mod.Dict.Set(val.InternString("TIMEOUT_MAX"), val.Int64Val(9223372036))

	mod.Dict.Set(val.InternString("current_thread"), val.NewBuiltinFuncVal("current_thread", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		inst := val.NewInstanceOfType(threadType)
		st := &threadState{
			name:   "MainThread",
			ident:  atomic.LoadInt64(&threadCounter),
			daemon: false,
		}
		threadStateMap.Store(inst.AsInstance(), st)
		return inst
	}))

	mod.Dict.Set(val.InternString("main_thread"), val.NewBuiltinFuncVal("main_thread", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		inst := val.NewInstanceOfType(threadType)
		st := &threadState{
			name:   "MainThread",
			ident:  1,
			daemon: false,
		}
		threadStateMap.Store(inst.AsInstance(), st)
		return inst
	}))

	mod.Dict.Set(val.InternString("local"), val.TypeVal(localType))

	defaultExcepthook := val.NewBuiltinFuncVal("excepthook", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	})
	mod.Dict.Set(val.InternString("excepthook"), defaultExcepthook)

	exceptHookArgsType := val.MustNewType("ExceptHookArgs", []*val.PyType{val.ObjectType}, nil)
	exceptHookArgsType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			return val.NoneVal()
		}
		self := args[0]
		if self.IsInstance() {
			inst := self.AsInstance()
			fieldNames := []string{"exc_type", "exc_value", "exc_traceback", "thread"}
			posArgs := args[1:]
			if len(kwnames) > 0 {
				posArgs = args[1 : len(args)-len(kwnames)]
				kwStart := len(args) - len(kwnames)
				for i, kn := range kwnames {
					inst.SetAttr(kn, args[kwStart+i])
				}
			}
			for i, arg := range posArgs {
				if i < len(fieldNames) {
					inst.SetAttr(val.InternString(fieldNames[i]), arg)
				}
			}
		}
		return val.NoneVal()
	}))
	exceptHookArgsType.SyncDunderSlots()
	mod.Dict.Set(val.InternString("ExceptHookArgs"), val.TypeVal(exceptHookArgsType))

	return modVal
}
