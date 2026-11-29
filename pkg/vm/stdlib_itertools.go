package vm

import (
	"math"
	"sync"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// itertoolsIndex extracts an integer argument via exact int, bool, bigint, or __index__.
// On failure, it raises TypeError or OverflowError on ctx and returns (0, false).
func itertoolsIndex(ctx *val.ExecContext, v val.Value) (int64, bool) {
	if v.IsInt64() {
		return v.AsInt64(), true
	}
	if v.IsBool() {
		if v.AsBool() {
			return 1, true
		}
		return 0, true
	}
	if v.IsBigInt() {
		bi := &v.AsBigInt().Val
		if !bi.IsInt64() {
			ctx.Raise(val.NewException(val.OverflowErrorType, "Python int too large to convert to C ssize_t"))
			return 0, false
		}
		return bi.Int64(), true
	}
	if tp := v.Type(); tp != nil && !v.IsAnyString() {
		if idxFn, _, ok := tp.LookupMRO(nameIndex); ok {
			res := ctx.Invoke1(idxFn, v)
			if ctx != nil && ctx.HasException() {
				return 0, false
			}
			if res.IsInt64() {
				return res.AsInt64(), true
			}
			if res.IsBool() {
				if res.AsBool() {
					return 1, true
				}
				return 0, true
			}
			if res.IsBigInt() {
				bi := &res.AsBigInt().Val
				if !bi.IsInt64() {
					ctx.Raise(val.NewException(val.OverflowErrorType, "Python int too large to convert to C ssize_t"))
					return 0, false
				}
				return bi.Int64(), true
			}
			ctx.Raise(val.NewException(val.TypeErrorType, "__index__ returned non-int (type "+typeNameOf(res)+")"))
			return 0, false
		}
	}
	ctx.Raise(val.NewException(val.TypeErrorType, "'"+typeNameOf(v)+"' object cannot be interpreted as an integer"))
	return 0, false
}

// isliceBound validates a start/stop/step argument for islice().
// CPython raises ValueError for non-integer, negative, or > sys.maxsize values.
func isliceBound(ctx *val.ExecContext, v val.Value, errMsg string, requirePositive bool) (int64, bool) {
	if v.IsInt64() {
		n := v.AsInt64()
		if (requirePositive && n <= 0) || (!requirePositive && n < 0) {
			ctx.Raise(val.NewException(val.ValueErrorType, errMsg))
			return 0, false
		}
		return n, true
	}
	if v.IsBool() {
		n := int64(0)
		if v.AsBool() {
			n = 1
		}
		if requirePositive && n <= 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, errMsg))
			return 0, false
		}
		return n, true
	}
	if v.IsBigInt() {
		bi := &v.AsBigInt().Val
		if !bi.IsInt64() {
			ctx.Raise(val.NewException(val.ValueErrorType, errMsg))
			return 0, false
		}
		n := bi.Int64()
		if (requirePositive && n <= 0) || (!requirePositive && n < 0) {
			ctx.Raise(val.NewException(val.ValueErrorType, errMsg))
			return 0, false
		}
		return n, true
	}
	if tp := v.Type(); tp != nil && !v.IsAnyString() && !v.IsFloat64() {
		if idxFn, _, ok := tp.LookupMRO(nameIndex); ok {
			res := ctx.Invoke1(idxFn, v)
			if ctx != nil && ctx.HasException() {
				return 0, false
			}
			if res.IsInt64() {
				n := res.AsInt64()
				if (requirePositive && n <= 0) || (!requirePositive && n < 0) {
					ctx.Raise(val.NewException(val.ValueErrorType, errMsg))
					return 0, false
				}
				return n, true
			}
			if res.IsBool() {
				n := int64(0)
				if res.AsBool() {
					n = 1
				}
				if requirePositive && n <= 0 {
					ctx.Raise(val.NewException(val.ValueErrorType, errMsg))
					return 0, false
				}
				return n, true
			}
			if res.IsBigInt() {
				bi := &res.AsBigInt().Val
				if !bi.IsInt64() {
					ctx.Raise(val.NewException(val.ValueErrorType, errMsg))
					return 0, false
				}
				n := bi.Int64()
				if (requirePositive && n <= 0) || (!requirePositive && n < 0) {
					ctx.Raise(val.NewException(val.ValueErrorType, errMsg))
					return 0, false
				}
				return n, true
			}
		}
	}
	ctx.Raise(val.NewException(val.ValueErrorType, errMsg))
	return 0, false
}

// isCountNumber checks whether v is accepted as start/step in itertools.count().
// Booleans are coerced to plain int64.
func normalizeCountArg(ctx *val.ExecContext, v val.Value) (val.Value, bool) {
	switch {
	case v.IsInt64():
		return v, true
	case v.IsBool():
		if v.AsBool() {
			return val.Int64Val(1), true
		}
		return val.Int64Val(0), true
	case v.IsFloat64(), v.IsBigInt(), v.IsComplex():
		return v, true
	}
	if tp := v.Type(); tp != nil && !v.IsAnyString() && !v.IsBytes() && !v.IsByteArray() && !v.IsList() && !v.IsTuple() && !v.IsNone() {
		if _, _, ok := tp.LookupMRO(val.InternString("__add__")); ok {
			return v, true
		}
	}
	ctx.Raise(val.NewException(val.TypeErrorType, "a number is required"))
	return val.NoneVal(), false
}

type teeShared struct {
	mu        sync.Mutex
	cond      *sync.Cond
	it        *val.PyIter
	buffer    []val.Value
	exhausted bool
	fetching  bool
	fetchCtx  *val.ExecContext
}

type pyTeeIter struct {
	Header     val.ObjectHeader
	shared     *teeShared
	creatorCtx *val.ExecContext
	myIdx      int
}

var (
	teeTypeOnce sync.Once
	teeIterType *val.PyType

	itertoolsTypesOnce   sync.Once
	itertoolsCountType   *val.PyType
	itertoolsCycleType   *val.PyType
	itertoolsRepeatType  *val.PyType
	itertoolsGroupbyType *val.PyType
	itertoolsGrouperType *val.PyType
)

func initItertoolsTypes() {
	itertoolsTypesOnce.Do(func() {
		mk := func(name, doc string) *val.PyType {
			t := val.MustNewType(name, []*val.PyType{val.ObjectType}, nil)
			t.Dict.Set(val.InternString("__module__"), val.InternString("itertools"))
			if doc != "" {
				t.Dict.Set(val.InternString("__doc__"), val.NewStringVal(doc))
			}
			if val.IterType != nil {
				t.Slots.TpIter = val.IterType.Slots.TpIter
				t.Slots.TpIterNext = val.IterType.Slots.TpIterNext
				if v, ok := val.IterType.Dict.Get(val.InternString("__iter__")); ok {
					t.Dict.Set(val.InternString("__iter__"), v)
				}
				if v, ok := val.IterType.Dict.Get(val.InternString("__next__")); ok {
					t.Dict.Set(val.InternString("__next__"), v)
				}
			}
			return t
		}
		itertoolsCountType = mk("count", "Return a count object whose .__next__() method returns consecutive values.\n\nEquivalent to:\n    def count(firstval=0, step=1):\n        x = firstval\n        while 1:\n            yield x\n            x += step")
		itertoolsCycleType = mk("cycle", "Return elements from the iterable until it is exhausted. Then repeat the sequence indefinitely.")
		itertoolsRepeatType = mk("repeat", "repeat(object [,times]) -> create an iterator which returns the object\nfor the specified number of times.  If not specified, returns the object\nendlessly.")
		itertoolsGroupbyType = mk("groupby", "make an iterator that returns consecutive keys and groups from the iterable\n\n  iterable\n    Elements to divide into groups according to the key function.\n  key\n    A function for computing the group category for each element.\n    If the key function is not specified or is None, the element itself\n    is used for grouping.")
		itertoolsGrouperType = mk("_grouper", "iterator over the items of a groupby group")
	})
}

func retargetIter(v val.Value, t *val.PyType) val.Value {
	if hdr := v.HeaderPtr(); hdr != nil {
		hdr.Type = t
	}
	return v
}

func initTeeType() {
	teeTypeOnce.Do(func() {
		teeIterType = val.MustNewType("_tee", []*val.PyType{val.ObjectType}, nil)
		teeIterType.Dict.Set(val.InternString("__module__"), val.InternString("itertools"))
		step := func(ctx *val.ExecContext, o val.Value) (val.Value, val.IterStatus) {
			t := (*pyTeeIter)(unsafe.Pointer(o.HeaderPtr()))
			if ctx == nil {
				ctx = t.creatorCtx
			}
			sh := t.shared
			sh.mu.Lock()
			for t.myIdx >= len(sh.buffer) && !sh.exhausted && sh.fetching {
				if sh.fetchCtx == ctx {
					sh.mu.Unlock()
					ctx.Raise(val.NewException(val.RuntimeErrorType, "reentrant call inside __next__"))
					return val.NoneVal(), val.IterError
				}
				sh.cond.Wait()
			}
			if t.myIdx < len(sh.buffer) {
				v := sh.buffer[t.myIdx]
				t.myIdx++
				sh.mu.Unlock()
				return v, val.IterYielded
			}
			if sh.exhausted {
				sh.mu.Unlock()
				return val.NoneVal(), val.IterExhausted
			}
			sh.fetching = true
			sh.fetchCtx = ctx
			sh.mu.Unlock()

			v, ok := sh.it.NextCtx(ctx)
			hasExc := ctx != nil && ctx.HasException()

			sh.mu.Lock()
			sh.fetching = false
			sh.fetchCtx = nil
			if hasExc {
				sh.cond.Broadcast()
				sh.mu.Unlock()
				return val.NoneVal(), val.IterError
			}
			if !ok {
				sh.exhausted = true
				sh.cond.Broadcast()
				sh.mu.Unlock()
				return val.NoneVal(), val.IterExhausted
			}
			sh.buffer = append(sh.buffer, v)
			t.myIdx++
			sh.cond.Broadcast()
			sh.mu.Unlock()
			return v, val.IterYielded
		}
		teeIterType.Slots.TpIter = func(ctx *val.ExecContext, o val.Value) val.Value {
			return val.NewIterValWithNext(func() (val.Value, bool) {
				v, status := step(ctx, o)
				return v, status == val.IterYielded
			})
		}
		teeIterType.Slots.TpIterNext = step
		teeIterType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return args[0]
		}))
		teeIterType.Dict.Set(val.InternString("__next__"), val.NewBuiltinFuncVal("__next__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			v, status := step(ctx, args[0])
			if status == val.IterExhausted {
				ctx.Raise(val.NewException(val.StopIterationType, ""))
				return val.NoneVal()
			}
			return v
		}))
	})
}

func (e *Engine) createItertoolsModule() val.Value {
	initTeeType()
	initItertoolsTypes()
	modVal := val.NewModuleVal("itertools", "")
	mod := modVal.AsModule()

	// 1. count(start=0, step=1)
	mod.Dict.Set(val.InternString("count"), val.NewBuiltinFuncVal("count", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		b, ok := bindArgs(ctx, "count", args, kwnames, "start", "step")
		if !ok {
			return val.NoneVal()
		}
		startVal := val.Int64Val(0)
		stepVal := val.Int64Val(1)
		if !b[0].IsUnbound() {
			startVal, ok = normalizeCountArg(ctx, b[0])
			if !ok {
				return val.NoneVal()
			}
		}
		if !b[1].IsUnbound() {
			stepVal, ok = normalizeCountArg(ctx, b[1])
			if !ok {
				return val.NoneVal()
			}
		}
		fastInt := startVal.IsInt64() && stepVal.IsInt64()
		var currInt, stepInt int64
		if fastInt {
			currInt = startVal.AsInt64()
			stepInt = stepVal.AsInt64()
		}
		currVal := startVal
		return retargetIter(val.NewIterValWithNext(func() (val.Value, bool) {
			if fastInt {
				v := currInt
				if (stepInt > 0 && currInt > math.MaxInt64-stepInt) || (stepInt < 0 && currInt < math.MinInt64-stepInt) {
					fastInt = false
					currVal = val.AddCtx(ctx, val.Int64Val(currInt), val.Int64Val(stepInt))
				} else {
					currInt += stepInt
				}
				return val.Int64Val(v), true
			}
			v := currVal
			currVal = val.AddCtx(ctx, currVal, stepVal)
			if ctx != nil && ctx.HasException() {
				return val.NoneVal(), false
			}
			return v, true
		}), itertoolsCountType)
	}))

	// 2. repeat(object[, times])
	mod.Dict.Set(val.InternString("repeat"), val.NewBuiltinFuncVal("repeat", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		b, ok := bindArgs(ctx, "repeat", args, kwnames, "object", "times")
		if !ok {
			return val.NoneVal()
		}
		obj, ok := required(ctx, "repeat", b[0], "object")
		if !ok {
			return val.NoneVal()
		}
		times := int64(-1)
		if !b[1].IsUnbound() {
			t, ok := itertoolsIndex(ctx, b[1])
			if !ok {
				return val.NoneVal()
			}
			times = max(t, 0)
		}
		return retargetIter(val.NewRepeatIterVal(obj, times), itertoolsRepeatType)
	}))

	// 3. cycle(iterable)
	mod.Dict.Set(val.InternString("cycle"), val.NewBuiltinFuncVal("cycle", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "cycle() takes exactly one argument"))
			return val.NoneVal()
		}
		it := iterFor(ctx, args[0])
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		var saved []val.Value
		exhausted := false
		savedIdx := 0

		return retargetIter(val.NewIterValWithNext(func() (val.Value, bool) {
			if !exhausted {
				v, ok := it.NextCtx(ctx)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal(), false
				}
				if ok {
					saved = append(saved, v)
					return v, true
				}
				exhausted = true
				if len(saved) == 0 {
					return val.NoneVal(), false
				}
			}
			v := saved[savedIdx]
			savedIdx = (savedIdx + 1) % len(saved)
			return v, true
		}), itertoolsCycleType)
	}))

	// 4. chain(*iterables) & chain.from_iterable(iterable)
	chainType := val.MustNewType("chain", []*val.PyType{val.ObjectType}, nil)
	chainType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		iterables := make([]val.Value, len(args))
		copy(iterables, args)
		return val.NewChainIterVal(iterables)
	}
	chainType.Dict.Set(val.InternString("from_iterable"), val.NewBuiltinFuncVal("from_iterable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "from_iterable() takes exactly one argument"))
			return val.NoneVal()
		}
		var outer val.Value
		if args[0].IsGenerator() {
			outer = args[0]
		} else {
			it := iterFor(ctx, args[0])
			if ctx.HasException() || it == nil {
				return val.NoneVal()
			}
			outer = val.ObjectVal(&it.Header)
		}
		return val.NewChainFromIterableVal(outer)
	}))
	mod.Dict.Set(val.InternString("chain"), val.TypeVal(chainType))

	// 5. islice(iterable, [start,] stop [, step])
	mod.Dict.Set(val.InternString("islice"), val.NewBuiltinFuncVal("islice", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) > 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "islice() takes no keyword arguments"))
			return val.NoneVal()
		}
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "islice expected at least 2 arguments"))
			return val.NoneVal()
		}
		if len(args) > 4 {
			ctx.Raise(val.NewException(val.TypeErrorType, "islice expected at most 4 arguments"))
			return val.NoneVal()
		}
		var iterObj val.Value
		if args[0].IsGenerator() {
			iterObj = args[0]
		} else {
			it := iterFor(ctx, args[0])
			if ctx.HasException() || it == nil {
				return val.NoneVal()
			}
			iterObj = val.ObjectVal(&it.Header)
		}
		start := int64(0)
		stop := int64(-1) // -1 means until end / infinite
		step := int64(1)

		const (
			errStart = "Indices for islice() must be None or an integer: 0 <= x <= sys.maxsize."
			errStop  = "Stop argument for islice() must be None or an integer: 0 <= x <= sys.maxsize."
			errStep  = "Step for islice() must be a positive integer or None."
		)
		var ok bool
		if len(args) == 2 {
			if !args[1].IsNone() {
				stop, ok = isliceBound(ctx, args[1], errStop, false)
				if !ok {
					return val.NoneVal()
				}
			}
		} else {
			if !args[1].IsNone() {
				start, ok = isliceBound(ctx, args[1], errStart, false)
				if !ok {
					return val.NoneVal()
				}
			}
			if !args[2].IsNone() {
				stop, ok = isliceBound(ctx, args[2], errStop, false)
				if !ok {
					return val.NoneVal()
				}
			}
			if len(args) > 3 && !args[3].IsNone() {
				step, ok = isliceBound(ctx, args[3], errStep, true)
				if !ok {
					return val.NoneVal()
				}
			}
		}
		return val.NewISliceIterVal(iterObj, start, stop, step)
	}))

	// 6. product(*iterables, repeat=1)
	mod.Dict.Set(val.InternString("product"), val.NewBuiltinFuncVal("product", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		repeat := int64(1)
		if len(kwnames) > 0 {
			kwStart := len(args) - len(kwnames)
			for i, kn := range kwnames {
				kname := kn.AsString()
				if kname != "repeat" {
					ctx.Raise(val.NewException(val.TypeErrorType, "'"+kname+"' is an invalid keyword argument for product()"))
					return val.NoneVal()
				}
				r, ok := itertoolsIndex(ctx, args[kwStart+i])
				if !ok {
					return val.NoneVal()
				}
				repeat = r
			}
			args = args[:kwStart]
		}
		if repeat < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "repeat argument cannot be negative"))
			return val.NoneVal()
		}
		basePools := make([][]val.Value, 0, len(args))
		hasEmpty := false
		for _, arg := range args {
			it := iterFor(ctx, arg)
			if ctx.HasException() || it == nil {
				return val.NoneVal()
			}
			var pool []val.Value
			for {
				v, ok := it.NextCtx(ctx)
				if ctx.HasException() {
					return val.NoneVal()
				}
				if !ok {
					break
				}
				pool = append(pool, v)
			}
			if len(pool) == 0 {
				hasEmpty = true
			}
			basePools = append(basePools, pool)
		}
		if hasEmpty && repeat > 0 {
			return val.NewIterValWithNext(func() (val.Value, bool) { return val.NoneVal(), false })
		}
		totalPools := len(basePools) * int(repeat)
		pools := make([][]val.Value, 0, totalPools)
		for range repeat {
			pools = append(pools, basePools...)
		}
		if len(pools) == 0 {
			once := false
			return val.NewIterValWithNext(func() (val.Value, bool) {
				if !once {
					once = true
					return val.NewTupleVal(), true
				}
				return val.NoneVal(), false
			})
		}

		indices := make([]int, len(pools))
		done := false

		return val.NewIterValWithNext(func() (val.Value, bool) {
			if done {
				return val.NoneVal(), false
			}
			res := make([]val.Value, len(pools))
			for i, p := range pools {
				res[i] = p[indices[i]]
			}
			// Advance indices from right
			for i := len(pools) - 1; i >= 0; i-- {
				indices[i]++
				if indices[i] == len(pools[i]) {
					indices[i] = 0
					if i == 0 {
						done = true
					}
				} else {
					break
				}
			}
			return val.NewTupleVal(res...), true
		})
	}))

	// 7. permutations(iterable, r=None)
	mod.Dict.Set(val.InternString("permutations"), val.NewBuiltinFuncVal("permutations", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		b, ok := bindArgs(ctx, "permutations", args, kwnames, "iterable", "r")
		if !ok {
			return val.NoneVal()
		}
		iterArg, ok := required(ctx, "permutations", b[0], "iterable")
		if !ok {
			return val.NoneVal()
		}
		it := iterFor(ctx, iterArg)
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		var pool []val.Value
		for {
			v, ok := it.NextCtx(ctx)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if !ok {
				break
			}
			pool = append(pool, v)
		}
		n := len(pool)
		r := n
		if !b[1].IsUnbound() && !b[1].IsNone() {
			r64, ok := itertoolsIndex(ctx, b[1])
			if !ok {
				return val.NoneVal()
			}
			if r64 < 0 {
				ctx.Raise(val.NewException(val.ValueErrorType, "r must be non-negative"))
				return val.NoneVal()
			}
			r = int(r64)
		}
		if r > n {
			return val.NewIterValWithNext(func() (val.Value, bool) { return val.NoneVal(), false })
		}

		indices := make([]int, n)
		for i := range indices {
			indices[i] = i
		}
		cycles := make([]int, r)
		for i := range cycles {
			cycles[i] = n - i
		}
		first := true

		return val.NewIterValWithNext(func() (val.Value, bool) {
			if first {
				first = false
				res := make([]val.Value, r)
				for i := range r {
					res[i] = pool[indices[i]]
				}
				return val.NewTupleVal(res...), true
			}
			for i := r - 1; i >= 0; i-- {
				cycles[i]--
				if cycles[i] == 0 {
					// Rotate indices[i:] left by 1
					tmp := indices[i]
					copy(indices[i:n-1], indices[i+1:n])
					indices[n-1] = tmp
					cycles[i] = n - i
				} else {
					j := cycles[i]
					indices[i], indices[n-j] = indices[n-j], indices[i]
					res := make([]val.Value, r)
					for k := range r {
						res[k] = pool[indices[k]]
					}
					return val.NewTupleVal(res...), true
				}
			}
			return val.NoneVal(), false
		})
	}))

	// 8. combinations(iterable, r)
	mod.Dict.Set(val.InternString("combinations"), val.NewBuiltinFuncVal("combinations", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		b, ok := bindArgs(ctx, "combinations", args, kwnames, "iterable", "r")
		if !ok {
			return val.NoneVal()
		}
		iterArg, ok := required(ctx, "combinations", b[0], "iterable")
		if !ok {
			return val.NoneVal()
		}
		rArg, ok := required(ctx, "combinations", b[1], "r")
		if !ok {
			return val.NoneVal()
		}
		r64, ok := itertoolsIndex(ctx, rArg)
		if !ok {
			return val.NoneVal()
		}
		if r64 < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "r must be non-negative"))
			return val.NoneVal()
		}
		it := iterFor(ctx, iterArg)
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		var pool []val.Value
		for {
			v, ok := it.NextCtx(ctx)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if !ok {
				break
			}
			pool = append(pool, v)
		}
		n := len(pool)
		r := int(r64)
		if r > n {
			return val.NewIterValWithNext(func() (val.Value, bool) { return val.NoneVal(), false })
		}

		indices := make([]int, r)
		for i := range indices {
			indices[i] = i
		}
		first := true

		return val.NewIterValWithNext(func() (val.Value, bool) {
			if first {
				first = false
				res := make([]val.Value, r)
				for i := range r {
					res[i] = pool[indices[i]]
				}
				return val.NewTupleVal(res...), true
			}
			i := r - 1
			for ; i >= 0; i-- {
				if indices[i] != i+n-r {
					break
				}
			}
			if i < 0 {
				return val.NoneVal(), false
			}
			indices[i]++
			for j := i + 1; j < r; j++ {
				indices[j] = indices[j-1] + 1
			}
			res := make([]val.Value, r)
			for k := range r {
				res[k] = pool[indices[k]]
			}
			return val.NewTupleVal(res...), true
		})
	}))

	// 8b. combinations_with_replacement(iterable, r)
	mod.Dict.Set(val.InternString("combinations_with_replacement"), val.NewBuiltinFuncVal("combinations_with_replacement", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		b, ok := bindArgs(ctx, "combinations_with_replacement", args, kwnames, "iterable", "r")
		if !ok {
			return val.NoneVal()
		}
		iterArg, ok := required(ctx, "combinations_with_replacement", b[0], "iterable")
		if !ok {
			return val.NoneVal()
		}
		rArg, ok := required(ctx, "combinations_with_replacement", b[1], "r")
		if !ok {
			return val.NoneVal()
		}
		r64, ok := itertoolsIndex(ctx, rArg)
		if !ok {
			return val.NoneVal()
		}
		if r64 < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "r cannot be negative"))
			return val.NoneVal()
		}
		it := iterFor(ctx, iterArg)
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		var pool []val.Value
		for {
			v, ok := it.NextCtx(ctx)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if !ok {
				break
			}
			pool = append(pool, v)
		}
		n := len(pool)
		r := int(r64)
		if r == 0 {
			once := false
			return val.NewIterValWithNext(func() (val.Value, bool) {
				if !once {
					once = true
					return val.NewTupleVal(), true
				}
				return val.NoneVal(), false
			})
		}
		if n == 0 {
			return val.NewIterValWithNext(func() (val.Value, bool) { return val.NoneVal(), false })
		}

		indices := make([]int, r)
		first := true

		return val.NewIterValWithNext(func() (val.Value, bool) {
			if first {
				first = false
				res := make([]val.Value, r)
				for i := range r {
					res[i] = pool[0]
				}
				return val.NewTupleVal(res...), true
			}
			i := r - 1
			for ; i >= 0; i-- {
				if indices[i] != n-1 {
					break
				}
			}
			if i < 0 {
				return val.NoneVal(), false
			}
			nextIdx := indices[i] + 1
			for j := i; j < r; j++ {
				indices[j] = nextIdx
			}
			res := make([]val.Value, r)
			for k := range r {
				res[k] = pool[indices[k]]
			}
			return val.NewTupleVal(res...), true
		})
	}))

	// 9. groupby(iterable, key=None)
	mod.Dict.Set(val.InternString("groupby"), val.NewBuiltinFuncVal("groupby", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		b, ok := bindArgs(ctx, "groupby", args, kwnames, "iterable", "key")
		if !ok {
			return val.NoneVal()
		}
		iterArg, ok := required(ctx, "groupby", b[0], "iterable")
		if !ok {
			return val.NoneVal()
		}
		it := iterFor(ctx, iterArg)
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		keyFn := val.NoneVal()
		if !b[1].IsUnbound() && !b[1].IsNone() {
			keyFn = b[1]
		}
		var currItem val.Value
		var currKey val.Value
		hasItem := false
		done := false
		started := false

		fetchFirst := func() bool {
			if v, ok := it.NextCtx(ctx); ok {
				currItem = v
				hasItem = true
				if !keyFn.IsNone() {
					currKey = ctx.Invoke1(keyFn, currItem)
					if ctx.HasException() {
						return false
					}
				} else {
					currKey = currItem
				}
				return true
			}
			if ctx.HasException() {
				return false
			}
			done = true
			return true
		}

		return retargetIter(val.NewIterValWithNext(func() (val.Value, bool) {
			if !started {
				started = true
				if !fetchFirst() {
					return val.NoneVal(), false
				}
			}
			if done || !hasItem {
				return val.NoneVal(), false
			}
			targetKey := currKey
			var groupItems []val.Value
			groupItems = append(groupItems, currItem)

			for {
				v, ok := it.NextCtx(ctx)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal(), false
				}
				if !ok {
					done = true
					hasItem = false
					break
				}
				var k val.Value
				if !keyFn.IsNone() {
					k = ctx.Invoke1(keyFn, v)
					if ctx != nil && ctx.HasException() {
						return val.NoneVal(), false
					}
				} else {
					k = v
				}
				eq := val.RichCompare(ctx, k, targetKey, val.CmpEQ)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal(), false
				}
				if eq.IsTruthy() {
					groupItems = append(groupItems, v)
				} else {
					currItem = v
					currKey = k
					hasItem = true
					break
				}
			}
			return val.NewTupleVal(targetKey, retargetIter(val.NewIterVal(val.NewListVal(groupItems...)), itertoolsGrouperType)), true
		}), itertoolsGroupbyType)
	}))

	// 10. accumulate(iterable, func=None, *, initial=None)
	mod.Dict.Set(val.InternString("accumulate"), val.NewBuiltinFuncVal("accumulate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		b, ok := bindArgs(ctx, "accumulate", args, kwnames, "iterable", "func", "initial")
		if !ok {
			return val.NoneVal()
		}
		iterArg, ok := required(ctx, "accumulate", b[0], "iterable")
		if !ok {
			return val.NoneVal()
		}
		it := iterFor(ctx, iterArg)
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		fn := val.NoneVal()
		if !b[1].IsUnbound() && !b[1].IsNone() {
			fn = b[1]
		}
		hasInitial := !b[2].IsUnbound() && !b[2].IsNone()
		initialVal := b[2]

		var total val.Value
		first := true
		return val.NewIterValWithNext(func() (val.Value, bool) {
			if first && hasInitial {
				first = false
				total = initialVal
				return total, true
			}
			v, ok := it.NextCtx(ctx)
			if ctx != nil && ctx.HasException() {
				return val.NoneVal(), false
			}
			if !ok {
				return val.NoneVal(), false
			}
			if first {
				first = false
				total = v
				return total, true
			}
			if fn.IsNone() {
				total = val.AddCtx(ctx, total, v)
			} else {
				total = ctx.Invoke2(fn, total, v)
			}
			if ctx != nil && ctx.HasException() {
				return val.NoneVal(), false
			}
			return total, true
		})
	}))

	mod.Dict.Set(val.InternString("compress"), val.NewBuiltinFuncVal("compress", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		b, ok := bindArgs(ctx, "compress", args, kwnames, "data", "selectors")
		if !ok {
			return val.NoneVal()
		}
		dataArg, ok := required(ctx, "compress", b[0], "data")
		if !ok {
			return val.NoneVal()
		}
		selArg, ok := required(ctx, "compress", b[1], "selectors")
		if !ok {
			return val.NoneVal()
		}
		dataIt := iterFor(ctx, dataArg)
		if ctx.HasException() || dataIt == nil {
			return val.NoneVal()
		}
		selIt := iterFor(ctx, selArg)
		if ctx.HasException() || selIt == nil {
			return val.NoneVal()
		}
		return val.NewIterValWithNext(func() (val.Value, bool) {
			for {
				d, okD := dataIt.NextCtx(ctx)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal(), false
				}
				if !okD {
					return val.NoneVal(), false
				}
				s, okS := selIt.NextCtx(ctx)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal(), false
				}
				if !okS {
					return val.NoneVal(), false
				}
				if s.IsTruthy() {
					return d, true
				}
			}
		})
	}))

	mod.Dict.Set(val.InternString("dropwhile"), val.NewBuiltinFuncVal("dropwhile", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "dropwhile() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		pred := args[0]
		it := iterFor(ctx, args[1])
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		dropping := true
		return val.NewIterValWithNext(func() (val.Value, bool) {
			for {
				v, ok := it.NextCtx(ctx)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal(), false
				}
				if !ok {
					return val.NoneVal(), false
				}
				if dropping {
					res := ctx.Invoke1(pred, v)
					if ctx != nil && ctx.HasException() {
						return val.NoneVal(), false
					}
					if res.IsTruthy() {
						continue
					}
					dropping = false
					return v, true
				}
				return v, true
			}
		})
	}))

	mod.Dict.Set(val.InternString("takewhile"), val.NewBuiltinFuncVal("takewhile", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "takewhile() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		pred := args[0]
		it := iterFor(ctx, args[1])
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		done := false
		return val.NewIterValWithNext(func() (val.Value, bool) {
			if done {
				return val.NoneVal(), false
			}
			v, ok := it.NextCtx(ctx)
			if ctx != nil && ctx.HasException() {
				return val.NoneVal(), false
			}
			if !ok {
				return val.NoneVal(), false
			}
			res := ctx.Invoke1(pred, v)
			if ctx != nil && ctx.HasException() {
				return val.NoneVal(), false
			}
			if !res.IsTruthy() {
				done = true
				return val.NoneVal(), false
			}
			return v, true
		})
	}))

	mod.Dict.Set(val.InternString("filterfalse"), val.NewBuiltinFuncVal("filterfalse", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "filterfalse() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		pred := args[0]
		it := iterFor(ctx, args[1])
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		return val.NewIterValWithNext(func() (val.Value, bool) {
			for {
				v, ok := it.NextCtx(ctx)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal(), false
				}
				if !ok {
					return val.NoneVal(), false
				}
				if pred.IsNone() {
					if !v.IsTruthy() {
						return v, true
					}
				} else {
					res := ctx.Invoke1(pred, v)
					if ctx != nil && ctx.HasException() {
						return val.NoneVal(), false
					}
					if !res.IsTruthy() {
						return v, true
					}
				}
			}
		})
	}))

	mod.Dict.Set(val.InternString("starmap"), val.NewBuiltinFuncVal("starmap", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "starmap() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		fn := args[0]
		it := iterFor(ctx, args[1])
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		return val.NewIterValWithNext(func() (val.Value, bool) {
			v, ok := it.NextCtx(ctx)
			if ctx != nil && ctx.HasException() {
				return val.NoneVal(), false
			}
			if !ok {
				return val.NoneVal(), false
			}
			var subArgs []val.Value
			switch {
			case v.IsTuple():
				subArgs = v.AsTuple().Items
			case v.IsList():
				subArgs = v.AsList().Items
			default:
				subIt := iterFor(ctx, v)
				if (ctx != nil && ctx.HasException()) || subIt == nil {
					return val.NoneVal(), false
				}
				for {
					item, okItem := subIt.NextCtx(ctx)
					if ctx != nil && ctx.HasException() {
						return val.NoneVal(), false
					}
					if !okItem {
						break
					}
					subArgs = append(subArgs, item)
				}
			}
			res := ctx.Call(fn, subArgs, nil)
			if ctx != nil && ctx.HasException() {
				return val.NoneVal(), false
			}
			return res, true
		})
	}))

	mod.Dict.Set(val.InternString("pairwise"), val.NewBuiltinFuncVal("pairwise", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "pairwise() takes exactly 1 argument"))
			return val.NoneVal()
		}
		it := iterFor(ctx, args[0])
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		prev, ok := it.NextCtx(ctx)
		if ctx.HasException() {
			return val.NoneVal()
		}
		if !ok {
			return val.NewIterValWithNext(func() (val.Value, bool) { return val.NoneVal(), false })
		}
		return val.NewIterValWithNext(func() (val.Value, bool) {
			curr, ok := it.NextCtx(ctx)
			if ctx != nil && ctx.HasException() {
				return val.NoneVal(), false
			}
			if !ok {
				return val.NoneVal(), false
			}
			p := prev
			prev = curr
			return val.NewTupleVal(p, curr), true
		})
	}))

	// batched(iterable, n, *, strict=False)
	mod.Dict.Set(val.InternString("batched"), val.NewBuiltinFuncVal("batched", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		b, ok := bindArgs(ctx, "batched", args, kwnames, "iterable", "n", "strict")
		if !ok {
			return val.NoneVal()
		}
		iterArg, ok := required(ctx, "batched", b[0], "iterable")
		if !ok {
			return val.NoneVal()
		}
		nArg, ok := required(ctx, "batched", b[1], "n")
		if !ok {
			return val.NoneVal()
		}
		n64, ok := itertoolsIndex(ctx, nArg)
		if !ok {
			return val.NoneVal()
		}
		if n64 < 1 {
			ctx.Raise(val.NewException(val.ValueErrorType, "n must be at least one"))
			return val.NoneVal()
		}
		n := int(n64)
		strict := false
		if !b[2].IsUnbound() {
			strict = b[2].IsTruthy()
		}
		it := iterFor(ctx, iterArg)
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		return val.NewIterValWithNext(func() (val.Value, bool) {
			batch := make([]val.Value, 0, min(n, 64))
			for range n {
				item, ok := it.NextCtx(ctx)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal(), false
				}
				if !ok {
					break
				}
				batch = append(batch, item)
			}
			if len(batch) == 0 {
				return val.NoneVal(), false
			}
			if strict && len(batch) < n {
				ctx.Raise(val.NewException(val.ValueErrorType, "batched(): incomplete batch"))
				return val.NoneVal(), false
			}
			return val.NewTupleVal(batch...), true
		})
	}))

	// zip_longest(*iterables, fillvalue=None)
	mod.Dict.Set(val.InternString("zip_longest"), val.NewBuiltinFuncVal("zip_longest", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		fillvalue := val.NoneVal()
		if len(kwnames) > 0 {
			kwStart := len(args) - len(kwnames)
			for i, kn := range kwnames {
				kname := kn.AsString()
				if kname != "fillvalue" {
					ctx.Raise(val.NewException(val.TypeErrorType, "'"+kname+"' is an invalid keyword argument for zip_longest()"))
					return val.NoneVal()
				}
				fillvalue = args[kwStart+i]
			}
			args = args[:kwStart]
		}
		if len(args) == 0 {
			return val.NewIterValWithNext(func() (val.Value, bool) { return val.NoneVal(), false })
		}
		iters := make([]*val.PyIter, len(args))
		for i, a := range args {
			it := iterFor(ctx, a)
			if ctx.HasException() || it == nil {
				return val.NoneVal()
			}
			iters[i] = it
		}
		exhausted := make([]bool, len(args))
		activeCount := len(args)

		return val.NewIterValWithNext(func() (val.Value, bool) {
			if activeCount == 0 {
				return val.NoneVal(), false
			}
			res := make([]val.Value, len(iters))
			produced := false
			for i, it := range iters {
				if exhausted[i] {
					res[i] = fillvalue
				} else {
					v, ok := it.NextCtx(ctx)
					if ctx != nil && ctx.HasException() {
						return val.NoneVal(), false
					}
					if ok {
						res[i] = v
						produced = true
					} else {
						exhausted[i] = true
						activeCount--
						res[i] = fillvalue
					}
				}
			}
			if !produced {
				return val.NoneVal(), false
			}
			return val.NewTupleVal(res...), true
		})
	}))

	// tee(iterable, n=2)
	mod.Dict.Set(val.InternString("tee"), val.NewBuiltinFuncVal("tee", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) > 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "tee() takes no keyword arguments"))
			return val.NoneVal()
		}
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "tee() takes at least 1 argument"))
			return val.NoneVal()
		}
		if len(args) > 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "tee() takes at most 2 arguments"))
			return val.NoneVal()
		}
		n := int64(2)
		if len(args) > 1 {
			var ok bool
			n, ok = itertoolsIndex(ctx, args[1])
			if !ok {
				return val.NoneVal()
			}
			if n < 0 {
				ctx.Raise(val.NewException(val.ValueErrorType, "n must be >= 0"))
				return val.NoneVal()
			}
		}
		it := iterFor(ctx, args[0])
		if ctx.HasException() || it == nil {
			return val.NoneVal()
		}
		if n == 0 {
			return val.NewTupleVal()
		}
		shared := &teeShared{it: it}
		shared.cond = sync.NewCond(&shared.mu)

		branches := make([]val.Value, n)
		for b := range n {
			t := &pyTeeIter{
				Header:     val.ObjectHeader{Kind: val.KindNative, Type: teeIterType},
				shared:     shared,
				creatorCtx: ctx,
				myIdx:      0,
			}
			branches[b] = val.ObjectVal(&t.Header)
		}
		return val.NewTupleVal(branches...)
	}))

	return modVal
}
