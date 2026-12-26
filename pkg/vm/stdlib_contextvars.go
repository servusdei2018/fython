package vm

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// Native _contextvars. Context objects wrap *val.PyContext. The active
// context pointer lives on the VM so asyncio can swap it when a task runs.

var (
	contextVarType *val.PyType
	tokenType      *val.PyType
	contextType    *val.PyType
	tokenMissing   val.Value
	contextOnce    sync.Once
)

type pyContextVar struct {
	Header     val.ObjectHeader
	Name       val.Value
	Default    val.Value
	HasDefault bool
	Key        uintptr
}

type pyToken struct {
	Header  val.ObjectHeader
	Var     val.Value
	Old     val.Value
	Ctx     *val.PyContext
	Missing bool
	Used    bool
}

type pyContext struct {
	Header  val.ObjectHeader
	Ctx     *val.PyContext
	entered bool
	prevCtx *val.PyContext
}

func initContextVarTypes() {
	contextOnce.Do(initContextVarTypesBody)
}

func initContextVarTypesBody() {

	missingType := val.MustNewType("_TokenMissing", []*val.PyType{val.ObjectType}, nil)
	missingType.Dict.Set(val.InternString("__module__"), val.InternString("_contextvars"))
	missingType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.InternString("<Token.MISSING>")
	}))
	missingObj := &struct{ Header val.ObjectHeader }{
		Header: val.ObjectHeader{Kind: val.KindNative, Type: missingType},
	}
	tokenMissing = val.ObjectVal(&missingObj.Header)

	contextVarType = val.MustNewType("ContextVar", []*val.PyType{val.ObjectType}, nil)
	contextVarType.Dict.Set(val.InternString("__module__"), val.InternString("_contextvars"))
	contextVarType.Slots.TpGetAttr = contextVarGetAttr
	contextVarType.Dict.Set(val.InternString("get"), val.NewBuiltinFuncVal("get", contextVarGet))
	contextVarType.Dict.Set(val.InternString("set"), val.NewBuiltinFuncVal("set", contextVarSet))
	contextVarType.Dict.Set(val.InternString("reset"), val.NewBuiltinFuncVal("reset", contextVarReset))
	contextVarType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			return val.InternString("ContextVar()")
		}
		cv := asContextVar(args[0])
		return val.NewStringVal(fmt.Sprintf("<ContextVar name=%s at %p>", val.PyRepr(ctx, cv.Name), cv))
	}))
	contextVarType.Slots.TpCall = contextVarTpCall

	tokenType = val.MustNewType("Token", []*val.PyType{val.ObjectType}, nil)
	tokenType.Dict.Set(val.InternString("__module__"), val.InternString("_contextvars"))
	tokenType.Dict.Set(val.InternString("MISSING"), tokenMissing)
	tokenType.Slots.TpGetAttr = tokenGetAttr
	tokenType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			return val.InternString("<Token>")
		}
		tok := (*pyToken)(unsafe.Pointer(args[0].HeaderPtr()))
		return val.NewStringVal(tokenRepr(tok, ctx))
	}))

	contextType = val.MustNewType("Context", []*val.PyType{val.ObjectType}, nil)
	contextType.Dict.Set(val.InternString("__module__"), val.InternString("_contextvars"))
	contextType.Slots.TpCall = contextTpCall
	contextType.Dict.Set(val.InternString("run"), val.NewBuiltinFuncVal("run", contextRun))
	contextType.Dict.Set(val.InternString("copy"), val.NewBuiltinFuncVal("copy", contextCopy))
	contextType.Dict.Set(val.InternString("get"), val.NewBuiltinFuncVal("get", contextGet))
	contextType.Dict.Set(val.InternString("keys"), val.NewBuiltinFuncVal("keys", contextKeys))
	contextType.Dict.Set(val.InternString("values"), val.NewBuiltinFuncVal("values", contextValues))
	contextType.Dict.Set(val.InternString("items"), val.NewBuiltinFuncVal("items", contextItems))
	contextType.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal("__getitem__", contextGetItem))
	contextType.Dict.Set(val.InternString("__contains__"), val.NewBuiltinFuncVal("__contains__", contextContains))
	contextType.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal("__len__", contextLen))
	contextType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", contextIter))
	contextType.InvalidateVersion()

	val.ContextBridgeHooks.CopyCurrent = func(ctx *val.ExecContext) val.Value {
		if ctx == nil || ctx.VM == nil {
			return wrapContext(val.NewPyContext())
		}
		v, ok := ctx.VM.(*VM)
		if !ok || v == nil {
			return wrapContext(val.NewPyContext())
		}
		if v.context == nil {
			v.context = val.NewPyContext()
		}
		return wrapContext(v.context.ShallowCopy())
	}
	val.ContextBridgeHooks.Enter = func(ctx *val.ExecContext, cobj val.Value) error {
		if cobj.Type() != contextType {
			if ctx != nil {
				ctx.Raise(val.NewTypeError("context object expected"))
			}
			return errors.New("context object expected")
		}
		pc := asContext(cobj)
		if pc.entered {
			msg := fmt.Sprintf("cannot enter context: %p is already entered", pc)
			if ctx != nil {
				ctx.Raise(val.NewException(val.RuntimeErrorType, msg))
			}
			return fmt.Errorf("%s", msg)
		}
		if ctx != nil && ctx.VM != nil {
			if v, ok := ctx.VM.(*VM); ok && v != nil {
				if v.context == nil {
					v.context = val.NewPyContext()
				}
				pc.prevCtx = v.context
				v.context = pc.Ctx
			}
		}
		pc.entered = true
		return nil
	}
	val.ContextBridgeHooks.Exit = func(ctx *val.ExecContext, cobj val.Value) error {
		if cobj.Type() != contextType {
			if ctx != nil {
				ctx.Raise(val.NewTypeError("context object expected"))
			}
			return errors.New("context object expected")
		}
		pc := asContext(cobj)
		if !pc.entered {
			msg := fmt.Sprintf("cannot exit context: %p has not been entered", pc)
			if ctx != nil {
				ctx.Raise(val.NewException(val.RuntimeErrorType, msg))
			}
			return fmt.Errorf("%s", msg)
		}
		if ctx != nil && ctx.VM != nil {
			if v, ok := ctx.VM.(*VM); ok && v != nil {
				if v.context != pc.Ctx {
					msg := "cannot exit context: thread state references a different context object"
					ctx.Raise(val.NewException(val.RuntimeErrorType, msg))
					return fmt.Errorf("%s", msg)
				}
				v.context = pc.prevCtx
			}
		}
		pc.prevCtx = nil
		pc.entered = false
		return nil
	}
}

func contextVarReprStr(ctx *val.ExecContext, cv *pyContextVar) string {
	return fmt.Sprintf("<ContextVar name=%s at %p>", val.PyRepr(ctx, cv.Name), cv)
}

func tokenRepr(tok *pyToken, ctx *val.ExecContext) string {
	used := ""
	if tok.Used {
		used = "used "
	}
	varPart := "<ContextVar>"
	if tok.Var.HeaderPtr() != nil && tok.Var.Type() == contextVarType {
		varPart = contextVarReprStr(ctx, asContextVar(tok.Var))
	}
	return fmt.Sprintf("<Token %svar=%s at %p>", used, varPart, tok)
}

func (e *Engine) createContextVarsModule() val.Value {
	initContextVarTypes()
	modVal := val.NewModuleVal("_contextvars", "")
	mod := modVal.AsModule()
	mod.Dict.Set(val.InternString("ContextVar"), val.TypeVal(contextVarType))
	mod.Dict.Set(val.InternString("Token"), val.TypeVal(tokenType))
	mod.Dict.Set(val.InternString("Context"), val.TypeVal(contextType))
	mod.Dict.Set(val.InternString("copy_context"), val.NewBuiltinFuncVal("copy_context", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		vm := ctx.VM.(*VM)
		return wrapContext(vm.ActiveContext().ShallowCopy())
	}))
	return modVal
}

func contextVarTpCall(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 || (len(kwnames) == 0 && len(args) != 1) || (len(kwnames) > 0 && len(args)-len(kwnames) != 1) {
		ctx.Raise(val.NewTypeError("ContextVar() takes exactly 1 positional argument"))
		return val.NoneVal()
	}
	name := args[0]
	if !name.IsAnyString() {
		ctx.Raise(val.NewTypeError("ContextVar() name must be a str"))
		return val.NoneVal()
	}
	hasDefault := false
	def := val.NoneVal()
	for i, kn := range kwnames {
		if kn.AsString() != "default" {
			ctx.Raise(val.NewTypeError("ContextVar() got an unexpected keyword argument"))
			return val.NoneVal()
		}
		def = args[len(args)-len(kwnames)+i]
		hasDefault = true
	}
	cv := &pyContextVar{
		Header:     val.ObjectHeader{Kind: val.KindNative, Type: contextVarType},
		Name:       name,
		Default:    def,
		HasDefault: hasDefault,
	}
	cv.Key = uintptr(unsafe.Pointer(cv))
	return val.ObjectVal(&cv.Header)
}

func asContextVar(v val.Value) *pyContextVar {
	return (*pyContextVar)(unsafe.Pointer(v.HeaderPtr()))
}

func contextVarGetAttr(ctx *val.ExecContext, obj, name val.Value) val.Value {
	if name.AsString() == "name" {
		return asContextVar(obj).Name
	}
	return val.ObjectGetAttr(ctx, obj, name)
}

func vmContext(ctx *val.ExecContext) *val.PyContext {
	return ctx.VM.(*VM).ActiveContext()
}

func contextVarGet(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 {
		ctx.Raise(val.NewTypeError("get() missing self"))
		return val.NoneVal()
	}
	if len(kwnames) > 0 {
		ctx.Raise(val.NewTypeError("ContextVar.get() takes no keyword arguments"))
		return val.NoneVal()
	}
	cv := asContextVar(args[0])
	if v, ok := vmContext(ctx).Get(cv.Key); ok {
		return v
	}
	pos := args
	if len(pos) > 2 {
		ctx.Raise(val.NewTypeError("get() takes at most 2 arguments"))
		return val.NoneVal()
	}
	if len(pos) >= 2 {
		return pos[1]
	}
	if cv.HasDefault {
		return cv.Default
	}
	ctx.Raise(val.NewException(val.LookupErrorType, "ContextVar "+cv.Name.AsString()+" is unset"))
	return val.NoneVal()
}

func contextVarSet(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(kwnames) > 0 || len(args) != 2 {
		ctx.Raise(val.NewTypeError("set() takes exactly 1 positional argument"))
		return val.NoneVal()
	}
	cv := asContextVar(args[0])
	cur := vmContext(ctx)
	prev, had := cur.Set(cv.Key, args[0], args[1])
	tok := &pyToken{
		Header:  val.ObjectHeader{Kind: val.KindNative, Type: tokenType},
		Var:     args[0],
		Ctx:     cur,
		Missing: !had,
	}
	if had {
		tok.Old = prev
	} else {
		tok.Old = tokenMissing
	}
	return val.ObjectVal(&tok.Header)
}

func contextVarReset(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) != 2 {
		ctx.Raise(val.NewTypeError("reset() takes exactly 1 positional argument"))
		return val.NoneVal()
	}
	cv := asContextVar(args[0])
	if args[1].Type() != tokenType {
		ctx.Raise(val.NewTypeError("reset() argument must be a Token"))
		return val.NoneVal()
	}
	tok := (*pyToken)(unsafe.Pointer(args[1].HeaderPtr()))
	if tok.Used {
		ctx.Raise(val.NewException(val.RuntimeErrorType, tokenRepr(tok, ctx)+" has already been used once"))
		return val.NoneVal()
	}
	if tok.Var.HeaderPtr() != args[0].HeaderPtr() || tok.Ctx != vmContext(ctx) {
		ctx.Raise(val.NewException(val.ValueErrorType, tokenRepr(tok, ctx)+" was created in a different Context"))
		return val.NoneVal()
	}
	tok.Used = true
	cur := tok.Ctx
	if tok.Missing {
		cur.Del(cv.Key)
	} else {
		cur.Set(cv.Key, args[0], tok.Old)
	}
	return val.NoneVal()
}

func tokenGetAttr(ctx *val.ExecContext, obj, name val.Value) val.Value {
	tok := (*pyToken)(unsafe.Pointer(obj.HeaderPtr()))
	switch name.AsString() {
	case "var":
		return tok.Var
	case "old_value":
		return tok.Old
	default:
		return val.ObjectGetAttr(ctx, obj, name)
	}
}

func contextTpCall(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) != 0 || len(kwnames) != 0 {
		ctx.Raise(val.NewTypeError("Context() takes no arguments"))
		return val.NoneVal()
	}
	return wrapContext(val.NewPyContext())
}

func wrapContext(c *val.PyContext) val.Value {
	obj := &pyContext{
		Header: val.ObjectHeader{Kind: val.KindNative, Type: contextType},
		Ctx:    c,
	}
	return val.ObjectVal(&obj.Header)
}

func asContext(v val.Value) *pyContext {
	return (*pyContext)(unsafe.Pointer(v.HeaderPtr()))
}

func requireContext(ctx *val.ExecContext, v val.Value) (*pyContext, bool) {
	if v.Type() != contextType {
		ctx.Raise(val.NewTypeError("expected a Context"))
		return nil, false
	}
	return asContext(v), true
}

func requireVar(ctx *val.ExecContext, v val.Value) (*pyContextVar, bool) {
	if v.Type() != contextVarType {
		ctx.Raise(val.NewTypeError("a ContextVar was expected"))
		return nil, false
	}
	return asContextVar(v), true
}

func contextRun(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		ctx.Raise(val.NewTypeError("run() missing required argument: 'callable'"))
		return val.NoneVal()
	}
	self, ok := requireContext(ctx, args[0])
	if !ok {
		return val.NoneVal()
	}
	vm := ctx.VM.(*VM)
	prev := vm.context
	vm.context = self.Ctx
	defer func() { vm.context = prev }()
	return vm.Vectorcall(args[1], args[2:], kwnames)
}

func contextCopy(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) != 1 {
		ctx.Raise(val.NewTypeError("copy() takes no arguments"))
		return val.NoneVal()
	}
	self, ok := requireContext(ctx, args[0])
	if !ok {
		return val.NoneVal()
	}
	return wrapContext(self.Ctx.ShallowCopy())
}

func contextGet(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		ctx.Raise(val.NewTypeError("get() missing required argument"))
		return val.NoneVal()
	}
	self, ok := requireContext(ctx, args[0])
	if !ok {
		return val.NoneVal()
	}
	cv, ok := requireVar(ctx, args[1])
	if !ok {
		return val.NoneVal()
	}
	if v, ok := self.Ctx.Get(cv.Key); ok {
		return v
	}
	if len(args) >= 3 {
		return args[2]
	}
	return val.NoneVal()
}

func contextGetItem(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) != 2 {
		ctx.Raise(val.NewTypeError("__getitem__() takes exactly one argument"))
		return val.NoneVal()
	}
	self, ok := requireContext(ctx, args[0])
	if !ok {
		return val.NoneVal()
	}
	cv, ok := requireVar(ctx, args[1])
	if !ok {
		return val.NoneVal()
	}
	if v, ok := self.Ctx.Get(cv.Key); ok {
		return v
	}
	ctx.Raise(val.NewKeyError(args[1]))
	return val.NoneVal()
}

func contextContains(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) != 2 {
		ctx.Raise(val.NewTypeError("__contains__() takes exactly one argument"))
		return val.NoneVal()
	}
	self, ok := requireContext(ctx, args[0])
	if !ok {
		return val.NoneVal()
	}
	if args[1].Type() != contextVarType {
		return val.BoolVal(false)
	}
	_, ok = self.Ctx.Get(asContextVar(args[1]).Key)
	return val.BoolVal(ok)
}

func contextLen(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) != 1 {
		ctx.Raise(val.NewTypeError("__len__() takes no arguments"))
		return val.NoneVal()
	}
	self, ok := requireContext(ctx, args[0])
	if !ok {
		return val.NoneVal()
	}
	return val.Int64Val(int64(self.Ctx.Len()))
}

func contextIter(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) != 1 {
		ctx.Raise(val.NewTypeError("__iter__() takes no arguments"))
		return val.NoneVal()
	}
	self, ok := requireContext(ctx, args[0])
	if !ok {
		return val.NoneVal()
	}
	vars := self.Ctx.Vars()
	return val.NewIterVal(val.NewTupleVal(vars...))
}

func contextKeys(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) != 1 {
		ctx.Raise(val.NewTypeError("keys() takes no arguments"))
		return val.NoneVal()
	}
	self, ok := requireContext(ctx, args[0])
	if !ok {
		return val.NoneVal()
	}
	return val.NewListVal(self.Ctx.Vars()...)
}

func contextValues(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) != 1 {
		ctx.Raise(val.NewTypeError("values() takes no arguments"))
		return val.NoneVal()
	}
	self, ok := requireContext(ctx, args[0])
	if !ok {
		return val.NoneVal()
	}
	vars := self.Ctx.Vars()
	out := make([]val.Value, 0, len(vars))
	for _, v := range vars {
		cv := asContextVar(v)
		if cur, ok := self.Ctx.Get(cv.Key); ok {
			out = append(out, cur)
		}
	}
	return val.NewListVal(out...)
}

func contextItems(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) != 1 {
		ctx.Raise(val.NewTypeError("items() takes no arguments"))
		return val.NoneVal()
	}
	self, ok := requireContext(ctx, args[0])
	if !ok {
		return val.NoneVal()
	}
	vars := self.Ctx.Vars()
	out := make([]val.Value, 0, len(vars))
	for _, v := range vars {
		cv := asContextVar(v)
		if cur, ok := self.Ctx.Get(cv.Key); ok {
			out = append(out, val.NewTupleVal(v, cur))
		}
	}
	return val.NewListVal(out...)
}
