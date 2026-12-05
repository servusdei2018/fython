package vm

import (
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

// Native concurrent.interpreters surface (CPython 3.15 API without subinterpreter
// isolation): exposes the standard exception hierarchy and types so callers that
// import concurrent.interpreters at module load time succeed, while create() and
// create_queue() raise InterpreterError indicating subinterpreters are unsupported.

var (
	concurrentInterpretersOnce sync.Once
	interpreterErrorType       *val.PyType
	interpreterNotFoundType    *val.PyType
	executionFailedType        *val.PyType
	notShareableErrorType      *val.PyType
	interpreterType            *val.PyType
	interpreterQueueType       *val.PyType
	interpreterQueueEmpty      *val.PyType
	interpreterQueueFull       *val.PyType
)

func initConcurrentInterpretersTypes() {
	concurrentInterpretersOnce.Do(func() {
		modName := val.InternString("concurrent.interpreters")

		interpreterErrorType = val.MustNewType("InterpreterError", []*val.PyType{val.ExceptionType}, nil)
		interpreterErrorType.Dict.Set(val.InternString("__module__"), modName)
		interpreterErrorType.InvalidateVersion()

		interpreterNotFoundType = val.MustNewType("InterpreterNotFoundError", []*val.PyType{interpreterErrorType}, nil)
		interpreterNotFoundType.Dict.Set(val.InternString("__module__"), modName)
		interpreterNotFoundType.InvalidateVersion()

		executionFailedType = val.MustNewType("ExecutionFailed", []*val.PyType{interpreterErrorType}, nil)
		executionFailedType.Dict.Set(val.InternString("__module__"), modName)
		executionFailedType.InvalidateVersion()

		notShareableErrorType = val.MustNewType("NotShareableError", []*val.PyType{val.TypeErrorType}, nil)
		notShareableErrorType.Dict.Set(val.InternString("__module__"), modName)
		notShareableErrorType.InvalidateVersion()

		interpreterQueueEmpty = val.MustNewType("QueueEmpty", []*val.PyType{val.ExceptionType}, nil)
		interpreterQueueEmpty.Dict.Set(val.InternString("__module__"), modName)
		interpreterQueueEmpty.InvalidateVersion()

		interpreterQueueFull = val.MustNewType("QueueFull", []*val.PyType{val.ExceptionType}, nil)
		interpreterQueueFull.Dict.Set(val.InternString("__module__"), modName)
		interpreterQueueFull.InvalidateVersion()

		interpreterType = val.MustNewType("Interpreter", []*val.PyType{val.ObjectType}, nil)
		interpreterType.Dict.Set(val.InternString("__module__"), modName)
		interpreterType.Dict.Set(val.InternString("id"), val.NewPropertyVal(val.NewBuiltinFuncVal("Interpreter.id", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 && args[0].IsInstance() {
				if v, ok := args[0].AsInstance().GetAttr(val.InternString("_id")); ok {
					return v
				}
			}
			return val.Int64Val(0)
		}), val.Value{}, val.Value{}))
		interpreterType.Dict.Set(val.InternString("is_running"), val.NewBuiltinFuncVal("Interpreter.is_running", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.BoolVal(true)
		}))
		interpreterType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("Interpreter.close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			ctx.Raise(val.NewException(interpreterErrorType, "cannot destroy the main interpreter"))
			return val.NoneVal()
		}))
		interpreterType.InvalidateVersion()

		interpreterQueueType = val.MustNewType("Queue", []*val.PyType{val.ObjectType}, nil)
		interpreterQueueType.Dict.Set(val.InternString("__module__"), modName)
		interpreterQueueType.InvalidateVersion()
	})
}

func mainInterpreterVal() val.Value {
	inst := val.NewInstanceOfType(interpreterType)
	inst.AsInstance().SetAttr(val.InternString("_id"), val.Int64Val(0))
	return inst
}

func (e *Engine) createConcurrentInterpretersModule() val.Value {
	initConcurrentInterpretersTypes()
	modVal := val.NewModuleVal("concurrent.interpreters", "")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("InterpreterError"), val.TypeVal(interpreterErrorType))
	mod.Dict.Set(val.InternString("InterpreterNotFoundError"), val.TypeVal(interpreterNotFoundType))
	mod.Dict.Set(val.InternString("ExecutionFailed"), val.TypeVal(executionFailedType))
	mod.Dict.Set(val.InternString("NotShareableError"), val.TypeVal(notShareableErrorType))
	mod.Dict.Set(val.InternString("Interpreter"), val.TypeVal(interpreterType))
	mod.Dict.Set(val.InternString("Queue"), val.TypeVal(interpreterQueueType))
	mod.Dict.Set(val.InternString("QueueEmpty"), val.TypeVal(interpreterQueueEmpty))
	mod.Dict.Set(val.InternString("QueueFull"), val.TypeVal(interpreterQueueFull))

	mod.Dict.Set(val.InternString("create"), val.NewBuiltinFuncVal("create", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		ctx.Raise(val.NewException(interpreterErrorType, "subinterpreters are not supported"))
		return val.NoneVal()
	}))
	mod.Dict.Set(val.InternString("create_queue"), val.NewBuiltinFuncVal("create_queue", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		ctx.Raise(val.NewException(interpreterErrorType, "subinterpreters are not supported"))
		return val.NoneVal()
	}))
	mod.Dict.Set(val.InternString("get_main"), val.NewBuiltinFuncVal("get_main", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return mainInterpreterVal()
	}))
	mod.Dict.Set(val.InternString("get_current"), val.NewBuiltinFuncVal("get_current", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return mainInterpreterVal()
	}))
	mod.Dict.Set(val.InternString("list_all"), val.NewBuiltinFuncVal("list_all", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewListVal(mainInterpreterVal())
	}))
	mod.Dict.Set(val.InternString("is_shareable"), val.NewBuiltinFuncVal("is_shareable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		v := args[0]
		return val.BoolVal(v.IsNone() || v.IsBool() || v.IsInt64() || v.IsBigInt() || v.IsFloat64() || v.IsAnyString() || v.IsBytes())
	}))

	return modVal
}
