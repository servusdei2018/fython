package vm

import (
	"fmt"
	"strings"

	"github.com/servusdei2018/fython/pkg/val"
)

type codecHandlerError struct {
	name string
}

func (e *codecHandlerError) Error() string {
	return "unknown error handler name '" + e.name + "'"
}

func codecFinalArg(args, kwnames []val.Value, posIdx int) bool {
	pa := posArgs(args, kwnames)
	if len(pa) > posIdx && !pa[posIdx].IsUnbound() && !pa[posIdx].IsNone() {
		return pa[posIdx].IsTruthy()
	}
	if v, ok := kwArg(args, kwnames, "final"); ok && !v.IsUnbound() && !v.IsNone() {
		return v.IsTruthy()
	}
	return false
}

func normalizeCodecErrors(errs string) string {
	if errs == "" {
		return "strict"
	}
	return strings.ToLower(errs)
}

func raiseUnicodeDecodeDetail(ctx *val.ExecContext, d *val.UnicodeDecodeDetail) {
	msg := formatUnicodeDecodeDetail(d, d.Encoding)
	exc := val.NewException(val.UnicodeDecodeErrorType, msg)
	inst := exc.AsInstance()
	objCopy := append([]byte(nil), d.Object...)
	args := val.NewTupleVal(
		val.NewStringVal(d.Encoding),
		val.NewBytesVal(objCopy),
		val.Int64Val(int64(d.Start)),
		val.Int64Val(int64(d.End)),
		val.NewStringVal(d.Reason),
	)
	inst.SetAttr(val.InternString("args"), args)
	inst.SetAttr(val.InternString("encoding"), val.NewStringVal(d.Encoding))
	inst.SetAttr(val.InternString("object"), val.NewBytesVal(objCopy))
	inst.SetAttr(val.InternString("start"), val.Int64Val(int64(d.Start)))
	inst.SetAttr(val.InternString("end"), val.Int64Val(int64(d.End)))
	inst.SetAttr(val.InternString("reason"), val.NewStringVal(d.Reason))
	ctx.Raise(exc)
}

func raiseCodecDecodeErr(ctx *val.ExecContext, err error) {
	if d, ok := err.(*val.UnicodeDecodeDetail); ok {
		raiseUnicodeDecodeDetail(ctx, d)
		return
	}
	if h, ok := err.(*codecHandlerError); ok {
		ctx.Raise(val.NewException(val.LookupErrorType, "unknown error handler name '"+h.name+"'"))
		return
	}
	raiseCodecError(ctx, err, false)
}

func appendDecodeErrorEscape(sb *strings.Builder, data []byte, start, end int, errNorm string) error {
	switch errNorm {
	case "ignore":
		return nil
	case "replace":
		sb.WriteRune(0xFFFD)
	case "backslashreplace":
		for k := start; k < end; k++ {
			fmt.Fprintf(sb, "\\x%02x", data[k])
		}
	case "surrogateescape":
		for k := start; k < end; k++ {
			sb.Write(appendWTF8Rune(nil, int64(0xDC00+int(data[k]))))
		}
	case "xmlcharrefreplace":
		for k := start; k < end; k++ {
			fmt.Fprintf(sb, "&#%d;", data[k])
		}
	default:
		return &codecHandlerError{name: errNorm}
	}
	return nil
}

// utf8IncompleteTailStart returns the starting offset of a valid but
// incomplete multi-byte UTF-8 sequence at the end of data, or len(data).
func utf8IncompleteTailStart(data []byte) int {
	n := len(data)
	limit := min(n, 3)
	for back := 1; back <= limit; back++ {
		i := n - back
		b := data[i]
		var need int
		var lo2, hi2 byte = 0x80, 0xBF
		switch {
		case b >= 0xC2 && b <= 0xDF:
			need = 2
		case b == 0xE0:
			need = 3
			lo2 = 0xA0
		case b >= 0xE1 && b <= 0xEC:
			need = 3
		case b == 0xED:
			need = 3
			hi2 = 0x9F
		case b >= 0xEE && b <= 0xEF:
			need = 3
		case b == 0xF0:
			need = 4
			lo2 = 0x90
		case b >= 0xF1 && b <= 0xF3:
			need = 4
		case b == 0xF4:
			need = 4
			hi2 = 0x8F
		default:
			continue
		}
		if need <= back {
			continue
		}
		ok := true
		for k := i + 1; k < n; k++ {
			c := data[k]
			if k == i+1 {
				if c < lo2 || c > hi2 {
					ok = false
					break
				}
			} else if c < 0x80 || c > 0xBF {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return n
}

func decodeUTF8Codec(data []byte, errs string, final bool) (string, int, error) {
	errNorm := normalizeCodecErrors(errs)
	end := len(data)
	if !final {
		end = utf8IncompleteTailStart(data)
	}
	d := data[:end]
	if len(d) == 0 {
		return "", end, nil
	}
	valid := true
	for _, b := range d {
		if b >= 0x80 {
			valid = false
			break
		}
	}
	if valid {
		return string(d), end, nil
	}
	// Fast path for valid UTF-8 (including non-ASCII).
	if utf8ValidBytes(d) {
		return string(d), end, nil
	}

	var sb strings.Builder
	fail := func(start, stop int, reason string) error {
		if errNorm == "strict" || errNorm == "surrogatepass" {
			return &val.UnicodeDecodeDetail{
				Encoding: "utf-8",
				Object:   append([]byte(nil), data...),
				Start:    start,
				End:      stop,
				Reason:   reason,
			}
		}
		return appendDecodeErrorEscape(&sb, data, start, stop, errNorm)
	}

	for i := 0; i < len(d); {
		b := d[i]
		if b < 0x80 {
			sb.WriteByte(b)
			i++
			continue
		}
		if errNorm == "surrogatepass" && b == 0xED && i+2 < len(d) &&
			d[i+1] >= 0xA0 && d[i+1] <= 0xBF && d[i+2] >= 0x80 && d[i+2] <= 0xBF {
			sb.WriteString(string(d[i : i+3]))
			i += 3
			continue
		}
		var need int
		var lo2, hi2 byte = 0x80, 0xBF
		switch {
		case b >= 0xC2 && b <= 0xDF:
			need = 2
		case b == 0xE0:
			need = 3
			lo2 = 0xA0
		case b >= 0xE1 && b <= 0xEC:
			need = 3
		case b == 0xED:
			need = 3
			hi2 = 0x9F
		case b >= 0xEE && b <= 0xEF:
			need = 3
		case b == 0xF0:
			need = 4
			lo2 = 0x90
		case b >= 0xF1 && b <= 0xF3:
			need = 4
		case b == 0xF4:
			need = 4
			hi2 = 0x8F
		default:
			if err := fail(i, i+1, "invalid start byte"); err != nil {
				return "", 0, err
			}
			i++
			continue
		}
		got := 1
		bad := ""
		for k := 1; k < need; k++ {
			if i+k >= len(d) {
				bad = "unexpected end of data"
				break
			}
			c := d[i+k]
			if k == 1 {
				if c < lo2 || c > hi2 {
					bad = "invalid continuation byte"
					break
				}
			} else if c < 0x80 || c > 0xBF {
				bad = "invalid continuation byte"
				break
			}
			got++
		}
		if bad != "" {
			if err := fail(i, i+got, bad); err != nil {
				return "", 0, err
			}
			i += got
			continue
		}
		// All bytes validated; assemble the code point.
		var cp rune
		switch need {
		case 2:
			cp = rune(b&0x1F)<<6 | rune(d[i+1]&0x3F)
		case 3:
			cp = rune(b&0x0F)<<12 | rune(d[i+1]&0x3F)<<6 | rune(d[i+2]&0x3F)
		case 4:
			cp = rune(b&0x07)<<18 | rune(d[i+1]&0x3F)<<12 | rune(d[i+2]&0x3F)<<6 | rune(d[i+3]&0x3F)
		}
		sb.WriteRune(cp)
		i += need
	}
	return sb.String(), end, nil
}

func utf8ValidBytes(b []byte) bool {
	i := 0
	for i < len(b) {
		if b[i] < 0x80 {
			i++
			continue
		}
		var need int
		var lo2, hi2 byte = 0x80, 0xBF
		switch {
		case b[i] >= 0xC2 && b[i] <= 0xDF:
			need = 2
		case b[i] == 0xE0:
			need = 3
			lo2 = 0xA0
		case b[i] >= 0xE1 && b[i] <= 0xEC:
			need = 3
		case b[i] == 0xED:
			need = 3
			hi2 = 0x9F
		case b[i] >= 0xEE && b[i] <= 0xEF:
			need = 3
		case b[i] == 0xF0:
			need = 4
			lo2 = 0x90
		case b[i] >= 0xF1 && b[i] <= 0xF3:
			need = 4
		case b[i] == 0xF4:
			need = 4
			hi2 = 0x8F
		default:
			return false
		}
		if i+need > len(b) {
			return false
		}
		for k := 1; k < need; k++ {
			c := b[i+k]
			if k == 1 {
				if c < lo2 || c > hi2 {
					return false
				}
			} else if c < 0x80 || c > 0xBF {
				return false
			}
		}
		i += need
	}
	return true
}

func handleUTF16DecodeError(sb *strings.Builder, data []byte, start, end int, reason, errs, encName string) error {
	if errs == "strict" {
		return &val.UnicodeDecodeDetail{
			Encoding: encName,
			Object:   append([]byte(nil), data...),
			Start:    start,
			End:      end,
			Reason:   reason,
		}
	}
	switch errs {
	case "ignore":
		return nil
	case "replace":
		sb.WriteRune(0xFFFD)
		return nil
	case "backslashreplace":
		for k := start; k < end; k++ {
			fmt.Fprintf(sb, "\\x%02x", data[k])
		}
		return nil
	case "surrogateescape":
		for k := start; k < end; k++ {
			sb.WriteRune(rune(0xDC00 + int(data[k])))
		}
		return nil
	default:
		return &codecHandlerError{name: errs}
	}
}

func decodeUTF16Codec(data []byte, be bool, errs string, final bool) (string, int, error) {
	errNorm := normalizeCodecErrors(errs)
	encName := "utf-16-le"
	if be {
		encName = "utf-16-be"
	}
	end := len(data)
	if !final {
		if end%2 == 1 {
			end--
		}
		if end >= 2 {
			var last uint16
			if be {
				last = uint16(data[end-2])<<8 | uint16(data[end-1])
			} else {
				last = uint16(data[end-1])<<8 | uint16(data[end-2])
			}
			if last >= 0xD800 && last <= 0xDBFF {
				end -= 2
			}
		}
	}
	d := data[:end]
	var sb strings.Builder
	for i := 0; i < len(d); {
		if i+1 >= len(d) {
			if err := handleUTF16DecodeError(&sb, data, i, i+1, "truncated data", errNorm, encName); err != nil {
				return "", 0, err
			}
			i++
			continue
		}
		var u uint16
		if be {
			u = uint16(d[i])<<8 | uint16(d[i+1])
		} else {
			u = uint16(d[i+1])<<8 | uint16(d[i])
		}
		if u >= 0xD800 && u <= 0xDBFF {
			if i+3 >= len(d) {
				if err := handleUTF16DecodeError(&sb, data, i, i+2, "unexpected end of data", errNorm, encName); err != nil {
					return "", 0, err
				}
				i += 2
				continue
			}
			var u2 uint16
			if be {
				u2 = uint16(d[i+2])<<8 | uint16(d[i+3])
			} else {
				u2 = uint16(d[i+3])<<8 | uint16(d[i+2])
			}
			if u2 >= 0xDC00 && u2 <= 0xDFFF {
				cp := 0x10000 + (int32(u)-0xD800)<<10 + (int32(u2) - 0xDC00)
				sb.WriteRune(cp)
				i += 4
				continue
			}
			if err := handleUTF16DecodeError(&sb, data, i, i+2, "illegal UTF-16 surrogate", errNorm, encName); err != nil {
				return "", 0, err
			}
			i += 2
			continue
		}
		if u >= 0xDC00 && u <= 0xDFFF {
			if err := handleUTF16DecodeError(&sb, data, i, i+2, "illegal encoding", errNorm, encName); err != nil {
				return "", 0, err
			}
			i += 2
			continue
		}
		sb.WriteRune(rune(u))
		i += 2
	}
	if final {
		return sb.String(), len(data), nil
	}
	return sb.String(), end, nil
}

func makeUTFDecodeFunc(codecName string) val.Value {
	return val.NewModuleFuncVal(codecName+"_decode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, codecName+"_decode() takes at least 1 argument"))
			return val.NoneVal()
		}
		b, ok := codecExtractBytes(ctx, pa[0])
		if !ok {
			return val.NoneVal()
		}
		errs := codecErrorsArg(args, kwnames, 1)
		final := codecFinalArg(args, kwnames, 2)
		var (
			s        string
			consumed int
			err      error
		)
		switch codecName {
		case "utf_8":
			s, consumed, err = decodeUTF8Codec(b, errs, final)
		case "utf_16_le":
			s, consumed, err = decodeUTF16Codec(b, false, errs, final)
		case "utf_16_be":
			s, consumed, err = decodeUTF16Codec(b, true, errs, final)
		case "utf_16":
			off := 0
			be := false
			if len(b) >= 2 {
				if b[0] == 0xFF && b[1] == 0xFE {
					off = 2
				} else if b[0] == 0xFE && b[1] == 0xFF {
					off = 2
					be = true
				}
			}
			if len(b)-off < 2 && !final {
				return val.NewTupleVal(val.NewStringVal(""), val.Int64Val(0))
			}
			s, consumed, err = decodeUTF16Codec(b[off:], be, errs, final)
			consumed += off
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "unknown codec"))
			return val.NoneVal()
		}
		if err != nil {
			raiseCodecDecodeErr(ctx, err)
			return val.NoneVal()
		}
		return val.NewTupleVal(val.NewStringVal(s), val.Int64Val(int64(consumed)))
	})
}
