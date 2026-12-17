package vm

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	netrcOnce    sync.Once
	netrcType    *val.PyType
	netrcErrType *val.PyType
)

func initNetrcTypes() {
	netrcOnce.Do(func() {
		netrcErrType = val.MustNewType("NetrcParseError", []*val.PyType{val.ExceptionType}, nil)
		netrcErrType.Dict.Set(val.InternString("__module__"), val.InternString("netrc"))
		netrcType = val.MustNewType("netrc", []*val.PyType{val.ObjectType}, nil)
		netrcType.Dict.Set(val.InternString("__module__"), val.InternString("netrc"))

		netrcType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			path := ""
			if len(args) > 0 && args[0].IsAnyString() {
				path = args[0].AsString()
			}
			if path == "" {
				if home, err := os.UserHomeDir(); err == nil {
					path = filepath.Join(home, ".netrc")
				}
			}
			data, err := os.ReadFile(path)
			if err != nil {
				ctx.Raise(val.NewException(val.FileNotFoundErrorType, err.Error()))
				return val.NoneVal()
			}
			entries := make(map[string][3]string)
			var cur string
			var curEntry [3]string
			tokens := make([]string, 0)
			for line := range strings.SplitSeq(string(data), "\n") {
				if i := strings.IndexByte(line, '#'); i >= 0 {
					line = line[:i]
				}
				tokens = append(tokens, strings.Fields(line)...)
			}
			flush := func() {
				if cur != "" {
					entries[cur] = curEntry
				}
				curEntry = [3]string{}
			}
			for i := 0; i < len(tokens); i++ {
				tok := tokens[i]
				switch tok {
				case "machine", "default":
					flush()
					if tok == "default" {
						cur = "default"
					} else if i+1 < len(tokens) {
						i++
						cur = tokens[i]
					}
				case "login":
					if i+1 < len(tokens) {
						i++
						curEntry[0] = tokens[i]
					}
				case "account":
					if i+1 < len(tokens) {
						i++
						curEntry[1] = tokens[i]
					}
				case "password":
					if i+1 < len(tokens) {
						i++
						curEntry[2] = tokens[i]
					}
				case "macdef":
					if i+1 < len(tokens) {
						i++
					}
				}
			}
			flush()
			inst := val.NewInstanceOfType(netrcType)
			d := val.NewDictVal(len(entries) + 1)
			for host, ent := range entries {
				login := ent[0]
				account := ent[1]
				pwd := ent[2]
				d.AsDict().Set(val.NewStringVal(host), val.NewTupleVal(val.NewStringVal(login), val.NewStringVal(account), val.NewStringVal(pwd)))
			}
			inst.AsInstance().SetAttr(val.InternString("_entries"), d)
			return inst
		}

		netrcType.Dict.Set(val.InternString("authenticators"), val.NewBuiltinFuncVal("authenticators", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 || !args[1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "authenticators() requires host argument"))
				return val.NoneVal()
			}
			if !args[0].IsInstance() {
				return val.NoneVal()
			}
			ent, ok := args[0].AsInstance().GetAttr(val.InternString("_entries"))
			if !ok || !ent.IsDict() {
				return val.NoneVal()
			}
			host := args[1].AsString()
			v, ok := ent.AsDict().Get(val.NewStringVal(host))
			if !ok {
				v, ok = ent.AsDict().Get(val.NewStringVal("default"))
			}
			if !ok {
				return val.NoneVal()
			}
			return v
		}))
		netrcType.InvalidateVersion()
	})
}

func (e *Engine) createNetrcModule() val.Value {
	initNetrcTypes()
	modVal := val.NewModuleVal("netrc", "Parse .netrc authentication data.")
	mod := modVal.AsModule()
	mod.Dict.Set(val.InternString("netrc"), val.TypeVal(netrcType))
	mod.Dict.Set(val.InternString("NetrcParseError"), val.TypeVal(netrcErrType))
	return modVal
}
