package vm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/servusdei2018/fython/pkg/val"
)

// Standard Python marshal type tags
const (
	tagNull      = '0'
	tagNone      = 'N'
	tagFalse     = 'F'
	tagTrue      = 'T'
	tagStopIter  = 'S'
	tagInt       = 'i'
	tagFloat     = 'g'
	tagString    = 's'
	tagBytes     = 'y'
	tagTuple     = '('
	tagList      = '['
	tagDict      = '{'
	tagSet       = '<'
	tagFrozenSet = '>'
	tagEllipsis  = '.'
	tagCode      = 'c'
)

func marshalValue(b *bytes.Buffer, v val.Value) error {
	if v.IsNone() {
		b.WriteByte(tagNone)
		return nil
	}
	if v.IsBool() {
		if v.AsBool() {
			b.WriteByte(tagTrue)
		} else {
			b.WriteByte(tagFalse)
		}
		return nil
	}
	if v.IsInt64() {
		b.WriteByte(tagInt)
		var buf [8]byte
		binary.LittleEndian.PutUint64(buf[:], uint64(v.AsInt64()))
		b.Write(buf[:])
		return nil
	}
	if v.IsFloat64() {
		b.WriteByte(tagFloat)
		var buf [8]byte
		binary.LittleEndian.PutUint64(buf[:], math.Float64bits(v.AsFloat64()))
		b.Write(buf[:])
		return nil
	}
	if v.IsAnyString() {
		b.WriteByte(tagString)
		s := v.AsString()
		var lenBuf [4]byte
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(s)))
		b.Write(lenBuf[:])
		b.WriteString(s)
		return nil
	}
	if v.IsBytes() {
		b.WriteByte(tagBytes)
		data := v.AsBytes().Data
		var lenBuf [4]byte
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(data)))
		b.Write(lenBuf[:])
		b.Write(data)
		return nil
	}
	if v.IsTuple() {
		b.WriteByte(tagTuple)
		t := v.AsTuple()
		items := t.Items
		var lenBuf [4]byte
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(items)))
		b.Write(lenBuf[:])
		for _, item := range items {
			if err := marshalValue(b, item); err != nil {
				return err
			}
		}
		return nil
	}
	if v.IsList() {
		b.WriteByte(tagList)
		l := v.AsList()
		var lenBuf [4]byte
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(l.Items)))
		b.Write(lenBuf[:])
		for _, item := range l.Items {
			if err := marshalValue(b, item); err != nil {
				return err
			}
		}
		return nil
	}
	if v.IsDict() {
		b.WriteByte(tagDict)
		d := v.AsDict()
		d.EnsureCombined()
		for _, kv := range d.Entries {
			if err := marshalValue(b, kv.Key); err != nil {
				return err
			}
			if err := marshalValue(b, kv.Value); err != nil {
				return err
			}
		}
		b.WriteByte(tagNull)
		return nil
	}
	if v.IsSet() {
		s := v.AsSet()
		if v.Type() == val.FrozenSetType {
			b.WriteByte(tagFrozenSet)
		} else {
			b.WriteByte(tagSet)
		}
		items := s.Items()
		var lenBuf [4]byte
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(items)))
		b.Write(lenBuf[:])
		for _, item := range items {
			if err := marshalValue(b, item); err != nil {
				return err
			}
		}
		return nil
	}
	if v == val.EllipsisVal() {
		b.WriteByte(tagEllipsis)
		return nil
	}
	if v.IsCode() {
		co := (*CodeObject)(val.AsPointer(v))
		payload, err := SerializeCodeObject(co, 0, 0, [32]byte{})
		if err != nil {
			return err
		}
		b.WriteByte(tagCode)
		var lenBuf [4]byte
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(payload)))
		b.Write(lenBuf[:])
		b.Write(payload)
		return nil
	}

	return fmt.Errorf("ValueError: unmarshallable object of type %s", v.Type().Name)
}

func unmarshalValue(r *bytes.Reader) (val.Value, error) {
	tag, err := r.ReadByte()
	if err != nil {
		return val.NoneVal(), err
	}
	switch tag {
	case tagNone:
		return val.NoneVal(), nil
	case tagTrue:
		return val.BoolVal(true), nil
	case tagFalse:
		return val.BoolVal(false), nil
	case tagInt:
		var buf [8]byte
		if _, err := r.Read(buf[:]); err != nil {
			return val.NoneVal(), err
		}
		return val.Int64Val(int64(binary.LittleEndian.Uint64(buf[:]))), nil
	case tagFloat:
		var buf [8]byte
		if _, err := r.Read(buf[:]); err != nil {
			return val.NoneVal(), err
		}
		bits := binary.LittleEndian.Uint64(buf[:])
		return val.Float64Val(math.Float64frombits(bits)), nil
	case tagString:
		var lenBuf [4]byte
		if _, err := r.Read(lenBuf[:]); err != nil {
			return val.NoneVal(), err
		}
		length := int(binary.LittleEndian.Uint32(lenBuf[:]))
		strBytes := make([]byte, length)
		if _, err := r.Read(strBytes); err != nil {
			return val.NoneVal(), err
		}
		return val.NewStringVal(string(strBytes)), nil
	case tagBytes:
		var lenBuf [4]byte
		if _, err := r.Read(lenBuf[:]); err != nil {
			return val.NoneVal(), err
		}
		length := int(binary.LittleEndian.Uint32(lenBuf[:]))
		data := make([]byte, length)
		if _, err := r.Read(data); err != nil {
			return val.NoneVal(), err
		}
		return val.NewBytesVal(data), nil
	case tagTuple:
		var lenBuf [4]byte
		if _, err := r.Read(lenBuf[:]); err != nil {
			return val.NoneVal(), err
		}
		length := int(binary.LittleEndian.Uint32(lenBuf[:]))
		items := make([]val.Value, length)
		for i := range length {
			v, err := unmarshalValue(r)
			if err != nil {
				return val.NoneVal(), err
			}
			items[i] = v
		}
		return val.NewTupleVal(items...), nil
	case tagList:
		var lenBuf [4]byte
		if _, err := r.Read(lenBuf[:]); err != nil {
			return val.NoneVal(), err
		}
		length := int(binary.LittleEndian.Uint32(lenBuf[:]))
		items := make([]val.Value, length)
		for i := range length {
			v, err := unmarshalValue(r)
			if err != nil {
				return val.NoneVal(), err
			}
			items[i] = v
		}
		return val.NewListVal(items...), nil
	case tagDict:
		d := val.NewDictVal(4)
		for {
			peek, err := r.ReadByte()
			if err != nil {
				return val.NoneVal(), err
			}
			if peek == tagNull {
				break
			}
			if err := r.UnreadByte(); err != nil {
				return val.NoneVal(), err
			}
			k, err := unmarshalValue(r)
			if err != nil {
				return val.NoneVal(), err
			}
			v, err := unmarshalValue(r)
			if err != nil {
				return val.NoneVal(), err
			}
			d.AsDict().Set(k, v)
		}
		return d, nil
	case tagSet, tagFrozenSet:
		var lenBuf [4]byte
		if _, err := r.Read(lenBuf[:]); err != nil {
			return val.NoneVal(), err
		}
		length := int(binary.LittleEndian.Uint32(lenBuf[:]))
		items := make([]val.Value, length)
		for i := range length {
			v, err := unmarshalValue(r)
			if err != nil {
				return val.NoneVal(), err
			}
			items[i] = v
		}
		if tag == tagFrozenSet {
			return val.NewFrozenSetVal(items...), nil
		}
		return val.NewSetVal(items...), nil
	case tagEllipsis:
		return val.EllipsisVal(), nil
	case tagCode:
		var lenBuf [4]byte
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return val.NoneVal(), err
		}
		payloadLen := int(binary.LittleEndian.Uint32(lenBuf[:]))
		payload := make([]byte, payloadLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return val.NoneVal(), err
		}
		co, _, err := DeserializeCodeObject(payload)
		if err != nil {
			return val.NoneVal(), err
		}
		return NewCodeVal(co), nil
	default:
		return val.NoneVal(), fmt.Errorf("ValueError: bad marshal data (unknown tag %q)", tag)
	}
}

func raiseMarshalError(ctx *val.ExecContext, err error) val.Value {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		ctx.Raise(val.NewException(val.EOFErrorType, "EOF read where object expected"))
		return val.NoneVal()
	}
	msg := strings.TrimPrefix(err.Error(), "ValueError: ")
	ctx.Raise(val.NewException(val.ValueErrorType, msg))
	return val.NoneVal()
}

func (e *Engine) createMarshalModule() val.Value {
	modVal := val.NewModuleVal("marshal", "This module contains functions that can read and write Python values in binary format.")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("version"), val.Int64Val(4))

	mod.Dict.Set(val.InternString("dumps"), val.NewBuiltinFuncVal("dumps", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "dumps() takes at least 1 argument"))
			return val.NoneVal()
		}
		var buf bytes.Buffer
		if err := marshalValue(&buf, args[0]); err != nil {
			return raiseMarshalError(ctx, err)
		}
		return val.NewBytesVal(buf.Bytes())
	}))

	mod.Dict.Set(val.InternString("loads"), val.NewBuiltinFuncVal("loads", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "loads() takes at least 1 argument"))
			return val.NoneVal()
		}
		var b []byte
		switch {
		case args[0].IsBytes():
			b = args[0].AsBytes().Data
		case args[0].IsByteArray():
			b = args[0].AsByteArray().Data
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
			return val.NoneVal()
		}
		r := bytes.NewReader(b)
		v, err := unmarshalValue(r)
		if err != nil {
			return raiseMarshalError(ctx, err)
		}
		return v
	}))

	mod.Dict.Set(val.InternString("dump"), val.NewBuiltinFuncVal("dump", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "dump() takes at least 2 arguments"))
			return val.NoneVal()
		}
		var buf bytes.Buffer
		if err := marshalValue(&buf, args[0]); err != nil {
			return raiseMarshalError(ctx, err)
		}
		bytesVal := val.NewBytesVal(buf.Bytes())
		writeMeth, ok := getAttrOrNone(ctx, args[1], val.InternString("write"))
		if !ok {
			ctx.Raise(val.NewException(val.AttributeErrorType, "file object has no 'write' attribute"))
			return val.NoneVal()
		}
		ctx.Invoke1(writeMeth, bytesVal)
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("load"), val.NewBuiltinFuncVal("load", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "load() takes at least 1 argument"))
			return val.NoneVal()
		}
		readMeth, ok := getAttrOrNone(ctx, args[0], val.InternString("read"))
		if !ok {
			ctx.Raise(val.NewException(val.AttributeErrorType, "file object has no 'read' attribute"))
			return val.NoneVal()
		}
		content := ctx.Invoke0(readMeth)
		if ctx.HasException() {
			return val.NoneVal()
		}
		var b []byte
		switch {
		case content.IsBytes():
			b = content.AsBytes().Data
		case content.IsByteArray():
			b = content.AsByteArray().Data
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
			return val.NoneVal()
		}
		r := bytes.NewReader(b)
		v, err := unmarshalValue(r)
		if err != nil {
			return raiseMarshalError(ctx, err)
		}
		return v
	}))

	return modVal
}
