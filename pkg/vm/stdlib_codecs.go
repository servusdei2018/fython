package vm

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	codecInfoType *val.PyType
	codecInfoOnce sync.Once
)

func initCodecInfoType() {
	codecInfoOnce.Do(func() {
		t := val.MustNewType("CodecInfo", []*val.PyType{val.ObjectType}, nil)
		t.Dict.Set(val.InternString("__module__"), val.InternString("codecs"))
		seq := func(self val.Value) []val.Value {
			inst := self.AsInstance()
			encode, _ := inst.GetAttr(val.InternString("encode"))
			decode, _ := inst.GetAttr(val.InternString("decode"))
			sr, _ := inst.GetAttr(val.InternString("streamreader"))
			sw, _ := inst.GetAttr(val.InternString("streamwriter"))
			return []val.Value{encode, decode, sr, sw}
		}
		t.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal("__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			items := seq(args[0])
			i := int(args[1].AsInt64())
			if i < 0 {
				i += len(items)
			}
			if i < 0 || i >= len(items) {
				ctx.Raise(val.NewException(val.IndexErrorType, "tuple index out of range"))
				return val.NoneVal()
			}
			return items[i]
		}))
		t.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal("__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.Int64Val(4)
		}))
		t.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NewIterVal(val.NewTupleVal(seq(args[0])...))
		}))
		t.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			name, _ := args[0].AsInstance().GetAttr(val.InternString("name"))
			return val.NewStringVal("<codecs.CodecInfo object for encoding " + name.AsString() + ">")
		}))
		t.InvalidateVersion()
		codecInfoType = t
	})
}

func raiseCodecError(ctx *val.ExecContext, err error, isEncode bool) {
	if err == nil {
		return
	}
	if detail, ok := err.(*val.UnicodeEncodeDetail); ok {
		val.RaiseUnicodeEncodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
		return
	}
	if detail, ok := err.(*val.UnicodeDecodeDetail); ok {
		val.RaiseUnicodeDecodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
		return
	}
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "LookupError: "):
		ctx.Raise(val.NewException(val.LookupErrorType, strings.TrimPrefix(msg, "LookupError: ")))
	case strings.HasPrefix(msg, "UnicodeDecodeError: "):
		ctx.Raise(val.NewException(val.UnicodeDecodeErrorType, strings.TrimPrefix(msg, "UnicodeDecodeError: ")))
	case strings.HasPrefix(msg, "UnicodeEncodeError: "):
		ctx.Raise(val.NewException(val.UnicodeEncodeErrorType, strings.TrimPrefix(msg, "UnicodeEncodeError: ")))
	case strings.HasPrefix(msg, "UnicodeError: "):
		ctx.Raise(val.NewException(val.UnicodeErrorType, strings.TrimPrefix(msg, "UnicodeError: ")))
	default:
		if isEncode {
			ctx.Raise(val.NewException(val.UnicodeEncodeErrorType, msg))
		} else {
			ctx.Raise(val.NewException(val.UnicodeDecodeErrorType, msg))
		}
	}
}

func codecExtractBytes(ctx *val.ExecContext, v val.Value) ([]byte, bool) {
	switch {
	case v.IsBytes():
		return v.AsBytes().Data, true
	case v.IsByteArray():
		return v.AsByteArray().Data, true
	case v.IsMemoryView():
		var buf val.PyBuffer
		if err := v.AsMemoryView().GetBuffer(ctx, &buf, val.PyBUF_SIMPLE); err != nil {
			ctx.Raise(val.NewException(val.TypeErrorType, err.Error()))
			return nil, false
		}
		out := append([]byte(nil), buf.Buf...)
		v.AsMemoryView().ReleaseBuffer(&buf)
		return out, true
	default:
		ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
		return nil, false
	}
}

func codecErrorsArg(args []val.Value, kwnames []val.Value, posIdx int) string {
	pa := posArgs(args, kwnames)
	if len(pa) > posIdx && pa[posIdx].IsAnyString() {
		return pa[posIdx].AsString()
	}
	if v, ok := kwArg(args, kwnames, "errors"); ok && v.IsAnyString() {
		return v.AsString()
	}
	return "strict"
}

func makeCodecEncodeFunc(codecName string) val.Value {
	return val.NewBuiltinFuncVal(codecName+"_encode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 || !pa[0].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "encode() argument 1 must be str"))
			return val.NoneVal()
		}
		s := pa[0].AsString()
		errs := codecErrorsArg(args, kwnames, 1)
		b, handled, err := encodeWTF8ForCodec(s, codecName, errs)
		if !handled {
			b, err = val.EncodeStringToBytes(s, codecName, errs)
		}
		if err != nil {
			raiseCodecError(ctx, err, true)
			return val.NoneVal()
		}
		return val.NewTupleVal(val.NewBytesVal(b), val.Int64Val(int64(wtf8RuneCount(s))))
	})
}

var (
	registeredCodecErrMu       sync.RWMutex
	registeredCodecErrHandlers = make(map[string]val.Value)
)

func lookupRegisteredCodecErrHandler(name string) (val.Value, bool) {
	registeredCodecErrMu.RLock()
	h, ok := registeredCodecErrHandlers[name]
	registeredCodecErrMu.RUnlock()
	return h, ok
}

func makeCodecDecodeFunc(codecName string) val.Value {
	return val.NewBuiltinFuncVal(codecName+"_decode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "decode() missing required argument"))
			return val.NoneVal()
		}
		b, ok := codecExtractBytes(ctx, pa[0])
		if !ok {
			return val.NoneVal()
		}
		errs := codecErrorsArg(args, kwnames, 1)
		s, handled, err := decodeWTF8ForCodec(b, codecName, errs)
		if !handled {
			s, err = val.DecodeBytesWithErrors(b, codecName, errs)
		}
		if err != nil {
			if errs != "" && errs != "strict" && errs != "ignore" && errs != "replace" && errs != "backslashreplace" && errs != "surrogateescape" && errs != "xmlcharrefreplace" && errs != "surrogatepass" {
				if h, ok := lookupRegisteredCodecErrHandler(errs); ok {
					// Invoke registered error handler on decode failure chunks.
					var out strings.Builder
					pos := 0
					for pos < len(b) {
						sPart, hPart, ePart := decodeWTF8ForCodec(b[pos:], codecName, "strict")
						if !hPart {
							sPart, ePart = val.DecodeBytesWithErrors(b[pos:], codecName, "strict")
						}
						if ePart == nil {
							out.WriteString(sPart)
							break
						}
						det, isDet := ePart.(*val.UnicodeDecodeDetail)
						if !isDet {
							raiseCodecDecodeErr(ctx, ePart)
							return val.NoneVal()
						}
						if det.Start > 0 {
							okPrefix, hp, _ := decodeWTF8ForCodec(b[pos:pos+det.Start], codecName, "strict")
							if !hp {
								okPrefix, _ = val.DecodeBytesWithErrors(b[pos:pos+det.Start], codecName, "strict")
							}
							out.WriteString(okPrefix)
						}
						excVal := val.NewException(val.UnicodeDecodeErrorType, det.Reason)
						if excVal.IsInstance() {
							inst := excVal.AsInstance()
							objCopy := append([]byte(nil), b...)
							startIdx := pos + det.Start
							endIdx := pos + det.End
							inst.SetAttr(val.InternString("args"), val.NewTupleVal(
								val.NewStringVal(det.Encoding),
								val.NewBytesVal(objCopy),
								val.Int64Val(int64(startIdx)),
								val.Int64Val(int64(endIdx)),
								val.NewStringVal(det.Reason),
							))
							inst.SetAttr(val.InternString("encoding"), val.NewStringVal(det.Encoding))
							inst.SetAttr(val.InternString("object"), val.NewBytesVal(objCopy))
							inst.SetAttr(val.InternString("start"), val.Int64Val(int64(startIdx)))
							inst.SetAttr(val.InternString("end"), val.Int64Val(int64(endIdx)))
							inst.SetAttr(val.InternString("reason"), val.NewStringVal(det.Reason))
						}
						res := ctx.Invoke1(h, excVal)
						if ctx.HasException() {
							return val.NoneVal()
						}
						if !res.IsTuple() || len(res.AsTuple().Items) != 2 {
							ctx.Raise(val.NewException(val.TypeErrorType, "decoding error handler must return (str, int) tuple"))
							return val.NoneVal()
						}
						rep, newPosVal := res.AsTuple().Items[0], res.AsTuple().Items[1]
						if !rep.IsAnyString() || !newPosVal.IsInt64() {
							ctx.Raise(val.NewException(val.TypeErrorType, "decoding error handler must return (str, int) tuple"))
							return val.NoneVal()
						}
						out.WriteString(rep.AsString())
						newPos := int(newPosVal.AsInt64())
						if newPos < 0 {
							newPos += len(b)
						}
						if newPos < 0 || newPos > len(b) {
							ctx.Raise(val.NewException(val.IndexErrorType, fmt.Sprintf("position %d from error handler out of bounds", newPos)))
							return val.NoneVal()
						}
						pos = newPos
					}
					return val.NewTupleVal(val.NewStringVal(out.String()), val.Int64Val(int64(len(b))))
				}
			}
			raiseCodecDecodeErr(ctx, err)
			return val.NoneVal()
		}
		return val.NewTupleVal(val.NewStringVal(s), val.Int64Val(int64(len(b))))
	})
}

func makeIncrementalEncoderType(codecName string) *val.PyType {
	t := val.MustNewType("IncrementalEncoder", []*val.PyType{val.ObjectType}, nil)
	t.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsInstance() {
			return val.NoneVal()
		}
		errs := codecErrorsArg(args, kwnames, 1)
		args[0].AsInstance().SetAttr(val.InternString("errors"), val.NewStringVal(errs))
		return val.NoneVal()
	}))
	t.Dict.Set(val.InternString("encode"), val.NewBuiltinFuncVal("encode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 2 || !pa[1].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "encode() argument must be str"))
			return val.NoneVal()
		}
		errs := "strict"
		if pa[0].IsInstance() {
			if ev, ok := pa[0].AsInstance().GetAttr(val.InternString("errors")); ok && ev.IsAnyString() {
				errs = ev.AsString()
			}
		}
		b, handled, err := encodeWTF8ForCodec(pa[1].AsString(), codecName, errs)
		if !handled {
			b, err = val.EncodeStringToBytes(pa[1].AsString(), codecName, errs)
		}
		if err != nil {
			raiseCodecError(ctx, err, true)
			return val.NoneVal()
		}
		return val.NewBytesVal(b)
	}))
	t.Dict.Set(val.InternString("reset"), val.NewBuiltinFuncVal("reset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	t.Dict.Set(val.InternString("getstate"), val.NewBuiltinFuncVal("getstate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(0)
	}))
	t.Dict.Set(val.InternString("setstate"), val.NewBuiltinFuncVal("setstate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	t.InvalidateVersion()
	return t
}

func makeIncrementalDecoderType(codecName string) *val.PyType {
	t := val.MustNewType("IncrementalDecoder", []*val.PyType{val.ObjectType}, nil)
	t.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsInstance() {
			return val.NoneVal()
		}
		errs := codecErrorsArg(args, kwnames, 1)
		inst := args[0].AsInstance()
		inst.SetAttr(val.InternString("errors"), val.NewStringVal(errs))
		inst.SetAttr(val.InternString("_buffer"), val.NewBytesVal(nil))
		return val.NoneVal()
	}))
	t.Dict.Set(val.InternString("decode"), val.NewBuiltinFuncVal("decode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "decode() missing required argument"))
			return val.NoneVal()
		}
		b, ok := codecExtractBytes(ctx, pa[1])
		if !ok {
			return val.NoneVal()
		}
		errs := "strict"
		var buf []byte
		if pa[0].IsInstance() {
			inst := pa[0].AsInstance()
			if ev, ok := inst.GetAttr(val.InternString("errors")); ok && ev.IsAnyString() {
				errs = ev.AsString()
			}
			if bv, ok := inst.GetAttr(val.InternString("_buffer")); ok && bv.IsBytes() {
				buf = bv.AsBytes().Data
			}
		}
		data := b
		if len(buf) > 0 {
			data = make([]byte, len(buf)+len(b))
			copy(data, buf)
			copy(data[len(buf):], b)
		}
		if pa[0].IsInstance() {
			pa[0].AsInstance().SetAttr(val.InternString("_buffer"), val.NewBytesVal(nil))
		}
		s, handled, err := decodeWTF8ForCodec(data, codecName, errs)
		if !handled {
			s, err = val.DecodeBytesWithErrors(data, codecName, errs)
		}
		if err != nil {
			if errs != "" && errs != "strict" && errs != "ignore" && errs != "replace" && errs != "backslashreplace" && errs != "surrogateescape" && errs != "xmlcharrefreplace" && errs != "surrogatepass" {
				if h, ok := lookupRegisteredCodecErrHandler(errs); ok {
					// Invoke registered error handler on decode failure chunks.
					var out strings.Builder
					pos := 0
					for pos < len(b) {
						sPart, hPart, ePart := decodeWTF8ForCodec(b[pos:], codecName, "strict")
						if !hPart {
							sPart, ePart = val.DecodeBytesWithErrors(b[pos:], codecName, "strict")
						}
						if ePart == nil {
							out.WriteString(sPart)
							break
						}
						det, isDet := ePart.(*val.UnicodeDecodeDetail)
						if !isDet {
							raiseCodecDecodeErr(ctx, ePart)
							return val.NoneVal()
						}
						if det.Start > 0 {
							okPrefix, hp, _ := decodeWTF8ForCodec(b[pos:pos+det.Start], codecName, "strict")
							if !hp {
								okPrefix, _ = val.DecodeBytesWithErrors(b[pos:pos+det.Start], codecName, "strict")
							}
							out.WriteString(okPrefix)
						}
						excVal := val.NewException(val.UnicodeDecodeErrorType, det.Reason)
						if excVal.IsInstance() {
							inst := excVal.AsInstance()
							objCopy := append([]byte(nil), b...)
							startIdx := pos + det.Start
							endIdx := pos + det.End
							inst.SetAttr(val.InternString("args"), val.NewTupleVal(
								val.NewStringVal(det.Encoding),
								val.NewBytesVal(objCopy),
								val.Int64Val(int64(startIdx)),
								val.Int64Val(int64(endIdx)),
								val.NewStringVal(det.Reason),
							))
							inst.SetAttr(val.InternString("encoding"), val.NewStringVal(det.Encoding))
							inst.SetAttr(val.InternString("object"), val.NewBytesVal(objCopy))
							inst.SetAttr(val.InternString("start"), val.Int64Val(int64(startIdx)))
							inst.SetAttr(val.InternString("end"), val.Int64Val(int64(endIdx)))
							inst.SetAttr(val.InternString("reason"), val.NewStringVal(det.Reason))
						}
						res := ctx.Invoke1(h, excVal)
						if ctx.HasException() {
							return val.NoneVal()
						}
						if !res.IsTuple() || len(res.AsTuple().Items) != 2 {
							ctx.Raise(val.NewException(val.TypeErrorType, "decoding error handler must return (str, int) tuple"))
							return val.NoneVal()
						}
						rep, newPosVal := res.AsTuple().Items[0], res.AsTuple().Items[1]
						if !rep.IsAnyString() || !newPosVal.IsInt64() {
							ctx.Raise(val.NewException(val.TypeErrorType, "decoding error handler must return (str, int) tuple"))
							return val.NoneVal()
						}
						out.WriteString(rep.AsString())
						newPos := int(newPosVal.AsInt64())
						if newPos < 0 {
							newPos += len(b)
						}
						if newPos < 0 || newPos > len(b) {
							ctx.Raise(val.NewException(val.IndexErrorType, fmt.Sprintf("position %d from error handler out of bounds", newPos)))
							return val.NoneVal()
						}
						pos = newPos
					}
					return val.NewTupleVal(val.NewStringVal(out.String()), val.Int64Val(int64(len(b))))
				}
			}
			raiseCodecDecodeErr(ctx, err)
			return val.NoneVal()
		}
		return val.NewStringVal(s)
	}))
	t.Dict.Set(val.InternString("reset"), val.NewBuiltinFuncVal("reset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) >= 1 && args[0].IsInstance() {
			args[0].AsInstance().SetAttr(val.InternString("_buffer"), val.NewBytesVal(nil))
		}
		return val.NoneVal()
	}))
	t.Dict.Set(val.InternString("getstate"), val.NewBuiltinFuncVal("getstate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) >= 1 && args[0].IsInstance() {
			if bv, ok := args[0].AsInstance().GetAttr(val.InternString("_buffer")); ok && bv.IsBytes() {
				return val.NewTupleVal(bv, val.Int64Val(0))
			}
		}
		return val.NewTupleVal(val.NewBytesVal(nil), val.Int64Val(0))
	}))
	t.Dict.Set(val.InternString("setstate"), val.NewBuiltinFuncVal("setstate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) >= 2 && args[0].IsInstance() && args[1].IsTuple() {
			items := args[1].AsTuple().Items
			if len(items) >= 1 && items[0].IsBytes() {
				args[0].AsInstance().SetAttr(val.InternString("_buffer"), items[0])
			}
		}
		return val.NoneVal()
	}))
	t.InvalidateVersion()
	return t
}

func makeStreamWriterType(modName string) *val.PyType {
	t := val.MustNewType("StreamWriter", []*val.PyType{val.ObjectType}, nil)
	t.Dict.Set(val.DunderInit, val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "StreamWriter.__init__() missing required argument 'stream'"))
			return val.NoneVal()
		}
		self := pa[0].AsInstance()
		self.SetAttr(val.InternString("stream"), pa[1])
		errs := "strict"
		if v, ok := kwArg(args, kwnames, "errors"); ok && v.IsAnyString() {
			errs = v.AsString()
		} else if len(pa) >= 3 && pa[2].IsAnyString() {
			errs = pa[2].AsString()
		}
		self.SetAttr(val.InternString("errors"), val.NewStringVal(errs))
		return val.NoneVal()
	}))
	t.Dict.Set(val.InternString("encode"), makeCodecEncodeFunc(modName))
	t.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "write() missing required argument 'object'"))
			return val.NoneVal()
		}
		self := args[0].AsInstance()
		obj := args[1]
		errs := "strict"
		if ev, ok := self.GetAttr(val.InternString("errors")); ok && ev.IsAnyString() {
			errs = ev.AsString()
		}
		if !obj.IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "encode() argument 1 must be str, not "+obj.Type().Name))
			return val.NoneVal()
		}
		encoded, ok := encodePyTextBytes(ctx, obj.AsString(), modName, errs)
		if !ok {
			return val.NoneVal()
		}
		stream, ok := self.GetAttr(val.InternString("stream"))
		if !ok {
			ctx.Raise(val.NewException(val.AttributeErrorType, "'StreamWriter' object has no attribute 'stream'"))
			return val.NoneVal()
		}
		writeMeth := val.GetAttrCtx(ctx, stream, val.InternString("write"))
		if ctx.HasException() {
			return val.NoneVal()
		}
		ctx.Invoke1(writeMeth, val.NewBytesVal(encoded))
		return val.NoneVal()
	}))
	t.Dict.Set(val.InternString("writelines"), val.NewBuiltinFuncVal("writelines", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "writelines() missing required argument 'list'"))
			return val.NoneVal()
		}
		selfVal := args[0]
		seqVal := args[1]
		var items []val.Value
		if seqVal.IsList() {
			items = seqVal.AsList().Items
		} else if seqVal.IsTuple() {
			items = seqVal.AsTuple().Items
		} else if tpIter := seqVal.Type().Slots.TpIter; tpIter != nil {
			itVal := tpIter(ctx, seqVal)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if itNext := itVal.Type().Slots.TpIterNext; itNext != nil {
				for {
					item, status := itNext(ctx, itVal)
					if status == val.IterError || ctx.HasException() {
						return val.NoneVal()
					}
					if status == val.IterExhausted {
						break
					}
					items = append(items, item)
				}
			}
		} else {
			ctx.Raise(val.NewException(val.TypeErrorType, "'"+seqVal.Type().Name+"' object is not iterable"))
			return val.NoneVal()
		}
		var sb strings.Builder
		for _, item := range items {
			if !item.IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "write() argument must be str, not "+item.Type().Name))
				return val.NoneVal()
			}
			sb.WriteString(item.AsString())
		}
		writeMeth := val.GetAttrCtx(ctx, selfVal, val.InternString("write"))
		if ctx.HasException() {
			return val.NoneVal()
		}
		ctx.Invoke1(writeMeth, val.NewStringVal(sb.String()))
		return val.NoneVal()
	}))
	t.Dict.Set(val.InternString("reset"), val.NewBuiltinFuncVal("reset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	t.Dict.Set(val.InternString("__getattr__"), val.NewBuiltinFuncVal("__getattr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return val.NoneVal()
		}
		stream, ok := args[0].AsInstance().GetAttr(val.InternString("stream"))
		if !ok {
			ctx.Raise(val.NewException(val.AttributeErrorType, "'StreamWriter' object has no attribute '"+args[1].AsString()+"'"))
			return val.NoneVal()
		}
		return val.GetAttrCtx(ctx, stream, val.InternString(args[1].AsString()))
	}))
	t.InvalidateVersion()
	return t
}

func makeStreamReaderType(modName string) *val.PyType {
	t := val.MustNewType("StreamReader", []*val.PyType{val.ObjectType}, nil)
	t.Dict.Set(val.DunderInit, val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "StreamReader.__init__() missing required argument 'stream'"))
			return val.NoneVal()
		}
		self := pa[0].AsInstance()
		self.SetAttr(val.InternString("stream"), pa[1])
		errs := "strict"
		if v, ok := kwArg(args, kwnames, "errors"); ok && v.IsAnyString() {
			errs = v.AsString()
		} else if len(pa) >= 3 && pa[2].IsAnyString() {
			errs = pa[2].AsString()
		}
		self.SetAttr(val.InternString("errors"), val.NewStringVal(errs))
		return val.NoneVal()
	}))
	t.Dict.Set(val.InternString("decode"), makeCodecDecodeFunc(modName))
	t.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.NoneVal()
		}
		self := args[0].AsInstance()
		errs := "strict"
		if ev, ok := self.GetAttr(val.InternString("errors")); ok && ev.IsAnyString() {
			errs = ev.AsString()
		}
		stream, ok := self.GetAttr(val.InternString("stream"))
		if !ok {
			ctx.Raise(val.NewException(val.AttributeErrorType, "'StreamReader' object has no attribute 'stream'"))
			return val.NoneVal()
		}
		readMeth := val.GetAttrCtx(ctx, stream, val.InternString("read"))
		if ctx.HasException() {
			return val.NoneVal()
		}
		var raw val.Value
		if len(args) >= 2 && !args[1].IsNone() {
			raw = ctx.Invoke1(readMeth, args[1])
		} else {
			raw = ctx.Invoke0(readMeth)
		}
		if ctx.HasException() {
			return val.NoneVal()
		}
		if raw.IsBytes() {
			return decodePyTextBytes(ctx, raw.AsBytes().Data, modName, errs)
		}
		return raw
	}))
	t.Dict.Set(val.InternString("reset"), val.NewBuiltinFuncVal("reset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	t.Dict.Set(val.InternString("__getattr__"), val.NewBuiltinFuncVal("__getattr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return val.NoneVal()
		}
		stream, ok := args[0].AsInstance().GetAttr(val.InternString("stream"))
		if !ok {
			ctx.Raise(val.NewException(val.AttributeErrorType, "'StreamReader' object has no attribute '"+args[1].AsString()+"'"))
			return val.NoneVal()
		}
		return val.GetAttrCtx(ctx, stream, val.InternString(args[1].AsString()))
	}))
	t.InvalidateVersion()
	return t
}

func makeCodecInfoForName(modName, codecInfoName string) val.Value {
	initCodecInfoType()
	encFn := makeCodecEncodeFunc(modName)
	decFn := makeCodecDecodeFunc(modName)
	incEnc := makeIncrementalEncoderType(modName)
	incDec := makeIncrementalDecoderType(modName)
	sw := makeStreamWriterType(modName)
	sr := makeStreamReaderType(modName)
	v := val.NewInstanceOfType(codecInfoType)
	inst := v.AsInstance()
	inst.SetAttr(val.InternString("name"), val.NewStringVal(codecInfoName))
	inst.SetAttr(val.InternString("encode"), encFn)
	inst.SetAttr(val.InternString("decode"), decFn)
	inst.SetAttr(val.InternString("streamreader"), val.TypeVal(sr))
	inst.SetAttr(val.InternString("streamwriter"), val.TypeVal(sw))
	inst.SetAttr(val.InternString("incrementalencoder"), val.TypeVal(incEnc))
	inst.SetAttr(val.InternString("incrementaldecoder"), val.TypeVal(incDec))
	return v
}

var (
	codecEncodeCallableOnce sync.Once
	codecEncodeCallableType *val.PyType
)

// makeCodecEncodeCallable exposes _codecs.encode as a callable instance whose
// __module__/__name__/__qualname__ agree with CPython's _codecs.encode.
// Go-native builtin functions report __module__ == "builtins", which made
// pickle protocol 0-2 fail save_bytes's codecs.encode reference lookup.
func makeCodecEncodeCallable() val.Value {
	encodeFn := func(ctx *val.ExecContext, args []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "encode() takes at least 1 argument"))
			return val.NoneVal()
		}
		enc := "utf-8"
		if len(args) > 1 && !args[1].IsNone() {
			enc = args[1].AsString()
		}
		s := args[0].AsString()
		switch strings.ToLower(enc) {
		case "utf-8", "utf8":
			return val.NewBytesVal([]byte(s))
		case "latin-1", "latin1", "iso-8859-1":
			b := make([]byte, 0, len(s))
			for _, r := range s {
				b = append(b, byte(r))
			}
			return val.NewBytesVal(b)
		case "ascii":
			return val.NewBytesVal([]byte(s))
		default:
			return val.NewBytesVal([]byte(s))
		}
	}
	codecEncodeCallableOnce.Do(func() {
		t := val.MustNewType("_codecs.encode", []*val.PyType{val.ObjectType}, nil)
		t.Dict.Set(val.InternString("__module__"), val.NewStringVal("_codecs"))
		t.Dict.Set(val.InternString("__name__"), val.NewStringVal("encode"))
		t.Dict.Set(val.InternString("__qualname__"), val.NewStringVal("encode"))
		t.Dict.Set(val.InternString("__reduce__"), val.NewBuiltinFuncVal("_codecs.encode.__reduce__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NewStringVal("encode")
		}))
		callFn := func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return encodeFn(ctx, args)
		}
		t.Slots.TpCall = callFn
		t.Dict.Set(val.InternString("__call__"), val.NewBuiltinFuncVal("_codecs.encode.__call__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '__call__' of '_codecs.encode' object needs an argument"))
				return val.NoneVal()
			}
			return encodeFn(ctx, args[1:])
		}))
		t.SyncDunderSlots()
		codecEncodeCallableType = t
	})
	return val.NewInstanceOfType(codecEncodeCallableType)
}

func (e *Engine) createCodecsModule() val.Value {
	modVal := val.NewModuleVal("_codecs", "Native codec registry and encoders/decoders")
	mod := modVal.AsModule()

	var searchFuncs []val.Value
	var searchMu sync.RWMutex
	errorHandlers := make(map[string]val.Value)
	var errorMu sync.RWMutex

	normalizeEncoding := func(encoding string) string {
		encoding = strings.ToLower(encoding)
		encoding = strings.ReplaceAll(encoding, "-", "_")
		encoding = strings.ReplaceAll(encoding, " ", "_")
		return encoding
	}

	mod.Dict.Set(val.InternString("register"), val.NewModuleFuncVal("register", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "register() takes 1 argument"))
			return val.NoneVal()
		}
		searchMu.Lock()
		searchFuncs = append(searchFuncs, args[0])
		searchMu.Unlock()
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("unregister"), val.NewModuleFuncVal("unregister", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "unregister() takes 1 argument"))
			return val.NoneVal()
		}
		searchMu.Lock()
		for i := range slices.Backward(searchFuncs) {
			if searchFuncs[i] == args[0] {
				searchFuncs = append(searchFuncs[:i], searchFuncs[i+1:]...)
				break
			}
		}
		searchMu.Unlock()
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("lookup"), val.NewModuleFuncVal("lookup", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "lookup() takes 1 argument"))
			return val.NoneVal()
		}
		enc := args[0].AsString()
		norm := normalizeEncoding(enc)

		if modName, codecInfoName, ok := val.CanonicalCodecName(enc); ok {
			return makeCodecInfoForName(modName, codecInfoName)
		}

		searchMu.RLock()
		funcs := make([]val.Value, len(searchFuncs))
		copy(funcs, searchFuncs)
		searchMu.RUnlock()

		for _, fn := range funcs {
			res := ctx.Invoke1(fn, val.NewStringVal(norm))
			if ctx.HasException() {
				return val.NoneVal()
			}
			if !res.IsNone() {
				return res
			}
		}

		ctx.Raise(val.NewException(val.LookupErrorType, "unknown encoding: "+enc))
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("register_error"), val.NewModuleFuncVal("register_error", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "register_error() takes 2 arguments"))
			return val.NoneVal()
		}
		name := args[0].AsString()
		errorMu.Lock()
		errorHandlers[name] = args[1]
		errorMu.Unlock()
		registeredCodecErrMu.Lock()
		registeredCodecErrHandlers[name] = args[1]
		registeredCodecErrMu.Unlock()
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("lookup_error"), val.NewModuleFuncVal("lookup_error", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "lookup_error() takes 1 argument"))
			return val.NoneVal()
		}
		name := args[0].AsString()
		errorMu.RLock()
		h, ok := errorHandlers[name]
		errorMu.RUnlock()
		if ok {
			return h
		}
		// Return standard error handler
		return val.NewModuleFuncVal(name, func(c *val.ExecContext, call val.Value, a []val.Value, kw []val.Value) val.Value {
			switch name {
			case "ignore":
				return val.NewTupleVal(val.NewStringVal(""), val.Int64Val(1))
			case "replace":
				return val.NewTupleVal(val.NewStringVal("\ufffd"), val.Int64Val(1))
			case "surrogateescape", "backslashreplace", "xmlcharrefreplace":
				return val.NewTupleVal(val.NewStringVal(""), val.Int64Val(1))
			case "strict":
				if len(a) > 0 {
					if val.IsInstance(a[0], val.BaseExceptionType) {
						c.Raise(a[0])
					} else {
						c.Raise(val.NewException(val.TypeErrorType, "codec must pass exception instance"))
					}
					return val.NoneVal()
				}
				c.Raise(val.NewException(val.UnicodeErrorType, "'strict' codec error handler"))
				return val.NoneVal()
			default:
				if len(a) > 0 {
					if val.IsInstance(a[0], val.BaseExceptionType) {
						c.Raise(a[0])
					} else {
						c.Raise(val.NewException(val.TypeErrorType, "codec must pass exception instance"))
					}
					return val.NoneVal()
				}
				c.Raise(val.NewException(val.LookupErrorType, "unknown error handler name '"+name+"'"))
				return val.NoneVal()
			}
		})
	}))

	// UTF-8
	mod.Dict.Set(val.InternString("utf_8_encode"), val.NewModuleFuncVal("utf_8_encode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "utf_8_encode() takes at least 1 argument"))
			return val.NoneVal()
		}
		s := args[0].AsString()
		errs := codecErrorsArg(args, kwnames, 1)
		b, err := encodeWTF8UTF8(s, 1, errs)
		if err != nil {
			raiseCodecError(ctx, err, true)
			return val.NoneVal()
		}
		return val.NewTupleVal(val.NewBytesVal(b), val.Int64Val(int64(wtf8RuneCount(s))))
	}))

	mod.Dict.Set(val.InternString("utf_8_decode"), makeUTFDecodeFunc("utf_8"))
	mod.Dict.Set(val.InternString("utf_16_decode"), makeUTFDecodeFunc("utf_16"))
	mod.Dict.Set(val.InternString("utf_16_le_decode"), makeUTFDecodeFunc("utf_16_le"))
	mod.Dict.Set(val.InternString("utf_16_be_decode"), makeUTFDecodeFunc("utf_16_be"))

	// Latin-1 (ISO-8859-1)
	mod.Dict.Set(val.InternString("latin_1_encode"), val.NewModuleFuncVal("latin_1_encode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "latin_1_encode() takes at least 1 argument"))
			return val.NoneVal()
		}
		s := args[0].AsString()
		b := make([]byte, len(s))
		for i, r := range s {
			if r > 0xFF {
				ctx.Raise(val.NewException(val.UnicodeEncodeErrorType, "'latin-1' codec can't encode character"))
				return val.NoneVal()
			}
			b[i] = byte(r)
		}
		return val.NewTupleVal(val.NewBytesVal(b), val.Int64Val(int64(len(s))))
	}))

	mod.Dict.Set(val.InternString("latin_1_decode"), val.NewModuleFuncVal("latin_1_decode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "latin_1_decode() takes at least 1 argument"))
			return val.NoneVal()
		}
		var b []byte
		switch {
		case args[0].IsBytes():
			b = args[0].AsBytes().Data
		case args[0].IsByteArray():
			b = args[0].AsByteArray().Data
		case args[0].IsMemoryView():
			b = args[0].AsMemoryView().Buf
		default:
			b = []byte(args[0].AsString())
		}
		runes := make([]rune, len(b))
		for i, v := range b {
			runes[i] = rune(v)
		}
		return val.NewTupleVal(val.NewStringVal(string(runes)), val.Int64Val(int64(len(b))))
	}))

	// ASCII
	mod.Dict.Set(val.InternString("ascii_encode"), val.NewModuleFuncVal("ascii_encode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "ascii_encode() takes at least 1 argument"))
			return val.NoneVal()
		}
		s := args[0].AsString()
		b := make([]byte, len(s))
		for i, r := range s {
			if r > 0x7F {
				ctx.Raise(val.NewException(val.UnicodeEncodeErrorType, "'ascii' codec can't encode character"))
				return val.NoneVal()
			}
			b[i] = byte(r)
		}
		return val.NewTupleVal(val.NewBytesVal(b), val.Int64Val(int64(len(s))))
	}))

	mod.Dict.Set(val.InternString("ascii_decode"), val.NewModuleFuncVal("ascii_decode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "ascii_decode() takes at least 1 argument"))
			return val.NoneVal()
		}
		var b []byte
		switch {
		case args[0].IsBytes():
			b = args[0].AsBytes().Data
		case args[0].IsByteArray():
			b = args[0].AsByteArray().Data
		case args[0].IsMemoryView():
			b = args[0].AsMemoryView().Buf
		default:
			b = []byte(args[0].AsString())
		}
		return val.NewTupleVal(val.NewStringVal(string(b)), val.Int64Val(int64(len(b))))
	}))

	// Raw unicode escape & unicode escape
	mod.Dict.Set(val.InternString("raw_unicode_escape_encode"), val.NewModuleFuncVal("raw_unicode_escape_encode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "raw_unicode_escape_encode() takes at least 1 argument"))
			return val.NoneVal()
		}
		s := args[0].AsString()
		var b []byte
		for _, r := range s {
			switch {
			case r < 0x100:
				b = append(b, byte(r))
			case r <= 0xFFFF:
				b = append(b, []byte(fmt.Sprintf("\\u%04x", r))...)
			default:
				b = append(b, []byte(fmt.Sprintf("\\U%08x", r))...)
			}
		}
		return val.NewTupleVal(val.NewBytesVal(b), val.Int64Val(int64(len(b))))
	}))

	mod.Dict.Set(val.InternString("raw_unicode_escape_decode"), val.NewModuleFuncVal("raw_unicode_escape_decode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "raw_unicode_escape_decode() takes at least 1 argument"))
			return val.NoneVal()
		}
		var b []byte
		switch {
		case pa[0].IsBytes():
			b = pa[0].AsBytes().Data
		case pa[0].IsByteArray():
			b = pa[0].AsByteArray().Data
		default:
			b = []byte(pa[0].AsString())
		}
		errs := codecErrorsArg(args, kwnames, 1)
		s, err := val.DecodeBytesWithErrors(b, "raw_unicode_escape", errs)
		if err != nil {
			raiseCodecError(ctx, err, false)
			return val.NoneVal()
		}
		return val.NewTupleVal(val.NewStringVal(s), val.Int64Val(int64(len(b))))
	}))

	mod.Dict.Set(val.InternString("encode"), makeCodecEncodeCallable())

	mod.Dict.Set(val.InternString("decode"), val.NewModuleFuncVal("decode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "decode() takes at least 1 argument"))
			return val.NoneVal()
		}
		enc := "utf-8"
		if len(pa) > 1 && !pa[1].IsNone() {
			if !pa[1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "decode() argument 'encoding' must be str"))
				return val.NoneVal()
			}
			enc = pa[1].AsString()
		} else if v, ok := kwArg(args, kwnames, "encoding"); ok && !v.IsNone() {
			if !v.IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "decode() argument 'encoding' must be str"))
				return val.NoneVal()
			}
			enc = v.AsString()
		}
		errs := "strict"
		if len(pa) > 2 && !pa[2].IsNone() {
			if !pa[2].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "decode() argument 'errors' must be str"))
				return val.NoneVal()
			}
			errs = pa[2].AsString()
		} else if v, ok := kwArg(args, kwnames, "errors"); ok && !v.IsNone() {
			if !v.IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "decode() argument 'errors' must be str"))
				return val.NoneVal()
			}
			errs = v.AsString()
		}
		norm := strings.ToLower(enc)
		norm = strings.ReplaceAll(norm, "-", "_")
		norm = strings.ReplaceAll(norm, " ", "_")
		var b []byte
		if pa[0].IsAnyString() {
			if norm != "unicode_escape" && norm != "unicodeescape" &&
				norm != "raw_unicode_escape" && norm != "rawunicodeescape" {
				ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required, not 'str'"))
				return val.NoneVal()
			}
			b = []byte(pa[0].AsString())
		} else {
			var ok bool
			b, ok = codecExtractBytes(ctx, pa[0])
			if !ok {
				return val.NoneVal()
			}
		}
		s, handled, err := decodeWTF8ForCodec(b, norm, errs)
		if !handled {
			s, err = val.DecodeBytesWithErrors(b, enc, errs)
		}
		if err != nil {
			raiseCodecError(ctx, err, false)
			return val.NoneVal()
		}
		return val.NewStringVal(s)
	}))

	return modVal
}
