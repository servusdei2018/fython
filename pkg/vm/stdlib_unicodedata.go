package vm

import (
	"strconv"
	"unicode/utf8"

	"github.com/servusdei2018/fython/pkg/unicodedata"
	"github.com/servusdei2018/fython/pkg/val"
)

// unicodedataChar validates a one-character str argument.
func unicodedataChar(ctx *val.ExecContext, fn string, args []val.Value, i int) (rune, bool) {
	if len(args) <= i {
		ctx.Raise(val.NewException(val.TypeErrorType, fn+"() missing required argument 'chr' (pos "+strconv.Itoa(i+1)+")"))
		return 0, false
	}
	a := args[i]
	if !a.IsAnyString() {
		ctx.Raise(val.NewException(val.TypeErrorType, fn+"() argument "+strconv.Itoa(i+1)+" must be a unicode character, not "+a.Type().Name))
		return 0, false
	}
	s := a.AsString()
	// Accept WTF-8/CESU-8 lone surrogates (0xD800..0xDFFF, 3 bytes) as a single codepoint.
	if len(s) == 3 && s[0] == 0xED && s[1] >= 0xA0 && s[1] <= 0xBF && s[2] >= 0x80 && s[2] <= 0xBF {
		r := (rune(s[0]&0x0F) << 12) | (rune(s[1]&0x3F) << 6) | rune(s[2]&0x3F)
		return r, true
	}
	if utf8.RuneCountInString(s) != 1 {
		ctx.Raise(val.NewException(val.TypeErrorType, fn+"() argument "+strconv.Itoa(i+1)+" must be a unicode character, not a string of length "+strconv.Itoa(utf8.RuneCountInString(s))))
		return 0, false
	}
	r, _ := utf8.DecodeRuneInString(s)
	return r, true
}

func (e *Engine) createUnicodedataModule() val.Value {
	modVal := val.NewModuleVal("unicodedata", "")
	mod := modVal.AsModule()
	def := func(name string, fn func(ctx *val.ExecContext, args []val.Value) val.Value) {
		mod.Dict.Set(val.InternString(name), val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return fn(ctx, args)
		}))
	}
	mod.Dict.Set(val.InternString("unidata_version"), val.InternString("16.0.0"))

	def("lookup", func(ctx *val.ExecContext, args []val.Value) val.Value {
		if len(args) != 1 || !args[0].IsAnyString() {
			return val.RaiseTypeError(ctx, "lookup() argument must be str")
		}
		name := args[0].AsString()
		r, ok := unicodedata.Lookup(name)
		if !ok {
			ctx.Raise(val.NewKeyError(val.NewStringVal("undefined character name '" + name + "'")))
			return val.NoneVal()
		}
		return val.InternString(string(r))
	})
	def("name", func(ctx *val.ExecContext, args []val.Value) val.Value {
		r, ok := unicodedataChar(ctx, "name", args, 0)
		if !ok {
			return val.NoneVal()
		}
		if n, ok := unicodedata.Name(r); ok {
			return val.InternString(n)
		}
		if len(args) > 1 {
			return args[1]
		}
		return val.RaiseValueError(ctx, "no such name")
	})
	def("category", func(ctx *val.ExecContext, args []val.Value) val.Value {
		r, ok := unicodedataChar(ctx, "category", args, 0)
		if !ok {
			return val.NoneVal()
		}
		return val.InternString(unicodedata.Category(r))
	})
	def("bidirectional", func(ctx *val.ExecContext, args []val.Value) val.Value {
		r, ok := unicodedataChar(ctx, "bidirectional", args, 0)
		if !ok {
			return val.NoneVal()
		}
		return val.InternString(unicodedata.Bidirectional(r))
	})
	def("combining", func(ctx *val.ExecContext, args []val.Value) val.Value {
		r, ok := unicodedataChar(ctx, "combining", args, 0)
		if !ok {
			return val.NoneVal()
		}
		return val.Int64Val(int64(unicodedata.Combining(r)))
	})
	def("east_asian_width", func(ctx *val.ExecContext, args []val.Value) val.Value {
		r, ok := unicodedataChar(ctx, "east_asian_width", args, 0)
		if !ok {
			return val.NoneVal()
		}
		return val.InternString(unicodedata.EastAsianWidth(r))
	})
	def("mirrored", func(ctx *val.ExecContext, args []val.Value) val.Value {
		r, ok := unicodedataChar(ctx, "mirrored", args, 0)
		if !ok {
			return val.NoneVal()
		}
		return val.Int64Val(int64(unicodedata.Mirrored(r)))
	})
	def("decomposition", func(ctx *val.ExecContext, args []val.Value) val.Value {
		r, ok := unicodedataChar(ctx, "decomposition", args, 0)
		if !ok {
			return val.NoneVal()
		}
		return val.NewStringVal(unicodedata.Decomposition(r))
	})
	numeric := func(fn string) func(ctx *val.ExecContext, args []val.Value) val.Value {
		return func(ctx *val.ExecContext, args []val.Value) val.Value {
			r, ok := unicodedataChar(ctx, fn, args, 0)
			if !ok {
				return val.NoneVal()
			}
			if d, ok := unicodedata.Decimal(r); ok {
				if fn == "numeric" {
					return val.Float64Val(float64(d))
				}
				return val.Int64Val(int64(d))
			}
			if len(args) > 1 {
				return args[1]
			}
			if fn == "numeric" {
				return val.RaiseValueError(ctx, "not a numeric character")
			}
			return val.RaiseValueError(ctx, "not a "+fn+" digit")
		}
	}
	def("decimal", numeric("decimal"))
	def("digit", numeric("digit"))
	def("numeric", numeric("numeric"))
	def("normalize", func(ctx *val.ExecContext, args []val.Value) val.Value {
		if len(args) != 2 || !args[0].IsAnyString() || !args[1].IsAnyString() {
			return val.RaiseTypeError(ctx, "normalize() argument must be str")
		}
		out, ok := unicodedata.Normalize(args[0].AsString(), args[1].AsString())
		if !ok {
			return val.RaiseValueError(ctx, "invalid normalization form")
		}
		return val.InternString(out)
	})
	def("is_normalized", func(ctx *val.ExecContext, args []val.Value) val.Value {
		if len(args) != 2 || !args[0].IsAnyString() || !args[1].IsAnyString() {
			return val.RaiseTypeError(ctx, "is_normalized() argument must be str")
		}
		out, ok := unicodedata.Normalize(args[0].AsString(), args[1].AsString())
		if !ok {
			return val.RaiseValueError(ctx, "invalid normalization form")
		}
		return val.BoolVal(out == args[1].AsString())
	})
	return modVal
}
