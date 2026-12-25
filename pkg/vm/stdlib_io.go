package vm

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unicode/utf8"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	BytesIOType                *val.PyType
	StringIOType               *val.PyType
	FileType                   *val.PyType
	ioUnsupportedOperationType *val.PyType
	ioInitOnce                 sync.Once
)

// Compile-time layout assertions: Header must be at offset 0 so that the
// val.Value -> *PyInstance downcast is valid for these native objects.
var (
	_ [0 - unsafe.Offsetof(pyBytesIO{}.inst)]byte
	_ [0 - unsafe.Offsetof(pyStringIO{}.inst)]byte
	_ [0 - unsafe.Offsetof(pyFile{}.inst)]byte
)

type pyBytesIO struct {
	inst     val.PyInstance // must be first: Header lives at offset 0
	buf      []byte
	pos      int
	isClosed bool
	exports  atomic.Int32
	mu       sync.RWMutex
}

const (
	sioNewlineLF    uint8 = 0 // default "\n": no translation
	sioNewlineEmpty uint8 = 1 // "": no translation
	sioNewlineNone  uint8 = 2 // None: universal newlines (\r\n, \r -> \n)
	sioNewlineCR    uint8 = 3 // "\r": translate \n -> \r
	sioNewlineCRLF  uint8 = 4 // "\r\n": translate \n -> \r\n
)

type strIOBufBox struct {
	b []byte
}

type pyStringIO struct {
	inst        val.PyInstance // must be first: Header lives at offset 0
	buf         []byte
	pos         int // Unicode code-point offset (== bytePos when asciiOnly)
	bytePos     int // cached byte offset into buf (-1 if unresolved)
	runeLen     int // exact Unicode code-point length of buf (== len(buf) when asciiOnly)
	asciiOnly   bool
	newlineMode uint8
	isClosed    bool
	mu          sync.RWMutex
	box         *strIOBufBox
	cleanup     runtime.Cleanup
}

func isASCIIBytes(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}

func isASCIIString(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func translateSIONewlines(b []byte, mode uint8) []byte {
	switch mode {
	case sioNewlineLF, sioNewlineEmpty:
		return b
	case sioNewlineNone:
		return normalizeUniversalNewlines(b)
	case sioNewlineCR:
		if bytes.IndexByte(b, '\n') < 0 {
			return b
		}
		out := make([]byte, len(b))
		for i, c := range b {
			if c == '\n' {
				out[i] = '\r'
			} else {
				out[i] = c
			}
		}
		return out
	case sioNewlineCRLF:
		if bytes.IndexByte(b, '\n') < 0 {
			return b
		}
		out := make([]byte, 0, len(b)+8)
		for _, c := range b {
			if c == '\n' {
				out = append(out, '\r', '\n')
			} else {
				out = append(out, c)
			}
		}
		return out
	}
	return b
}

func runeIndexToByteOffset(b []byte, runeIdx int) int {
	if runeIdx <= 0 {
		return 0
	}
	off := 0
	for r := 0; r < runeIdx && off < len(b); r++ {
		if b[off] < 0x80 {
			off++
		} else {
			_, size := utf8.DecodeRune(b[off:])
			off += size
		}
	}
	return off
}

func (sio *pyStringIO) runeLenLocked() int {
	if sio.asciiOnly {
		return len(sio.buf)
	}
	return sio.runeLen
}

func (sio *pyStringIO) resolveBytePosLocked() int {
	if sio.asciiOnly {
		if sio.pos > len(sio.buf) {
			return len(sio.buf)
		}
		sio.bytePos = sio.pos
		return sio.pos
	}
	if sio.bytePos >= 0 && sio.bytePos <= len(sio.buf) {
		return sio.bytePos
	}
	bOff := runeIndexToByteOffset(sio.buf, sio.pos)
	sio.bytePos = bOff
	return bOff
}

var stringIOBufPool = sync.Pool{
	New: func() any {
		return &strIOBufBox{b: make([]byte, 0, 131072)}
	},
}

func releaseStrIOBox(box *strIOBufBox) {
	if box == nil || box.b == nil {
		return
	}
	if cap(box.b) >= 131072 && cap(box.b) <= 4<<20 {
		box.b = box.b[:0]
		stringIOBufPool.Put(box)
		return
	}
	box.b = nil
}

func newStringIO(cls *val.PyType) *pyStringIO {
	box := stringIOBufPool.Get().(*strIOBufBox)
	sio := &pyStringIO{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: cls},
			Shape:  cls.RootShape,
		},
		buf:         box.b[:0],
		asciiOnly:   true,
		newlineMode: sioNewlineLF,
		box:         box,
	}
	sio.cleanup = runtime.AddCleanup(sio, releaseStrIOBox, box)
	return sio
}

func appendStringIOWrite(sio *pyStringIO, arg val.Value) int {
	oldLen := len(sio.buf)
	var ok bool
	sio.buf, ok = val.AppendValueBytes(sio.buf, arg)
	if !ok {
		s := arg.AsString()
		view := unsafe.Slice(unsafe.StringData(s), len(s))
		sio.buf = append(sio.buf, view...)
	}
	if sio.box != nil && cap(sio.buf) != cap(sio.box.b) {
		sio.box.b = sio.buf[:0]
	}
	added := sio.buf[oldLen:]
	if isASCIIBytes(added) {
		if sio.asciiOnly {
			sio.runeLen = len(sio.buf)
			sio.pos = len(sio.buf)
		} else {
			sio.runeLen += len(added)
			sio.pos = sio.runeLen
		}
		sio.bytePos = len(sio.buf)
		return len(added)
	}
	if sio.asciiOnly {
		sio.runeLen = oldLen
		sio.asciiOnly = false
	}
	runes := utf8.RuneCount(added)
	sio.runeLen += runes
	sio.pos = sio.runeLen
	sio.bytePos = len(sio.buf)
	return runes
}

func releaseStringIOBuf(sio *pyStringIO) {
	sio.cleanup.Stop()
	if sio.box != nil {
		box := sio.box
		sio.box = nil
		if sio.buf != nil && cap(sio.buf) > cap(box.b) {
			box.b = sio.buf[:0]
		} else {
			box.b = box.b[:0]
		}
		releaseStrIOBox(box)
	}
	sio.buf = nil
	sio.runeLen = 0
	sio.pos = 0
	sio.bytePos = 0
	sio.isClosed = true
}

type pyFile struct {
	inst     val.PyInstance // must be first: Header lives at offset 0
	f        *os.File
	reader   *bufio.Reader
	writeBuf []byte
	binary   bool
	isClosed bool
	// unbuffered files (sys.stdout, sys.stderr) flush after every write.
	unbuffered bool
	name       string
	mu         sync.Mutex
	pooledBuf  *[]byte
	// newline translation for text-mode writes: 0 = none, '\n' = LF pass-through,
	// '\r' = \n -> \r, "\r\n" = \n -> \r\n. Validated at open time.
	newlineMode uint8
	// synthFD is the synthetic fdMap key when this file wraps a synthetic fd (0 = none).
	synthFD int
	// keepFD is true for os.fdopen(..., closefd=False): closing this file
	// leaves the underlying descriptor open.
	keepFD bool
	// encName/errsName mirror the text-mode encoding/errors attributes for
	// the Go write/read paths (shape-slot GetAttr is not reliable here).
	encName  string
	errsName string
}

const (
	fileNewlineNone uint8 = iota
	fileNewlineLF
	fileNewlineCRLF
	fileNewlineCR
)

func parseNewlineMode(v val.Value, has bool) (uint8, bool) {
	if !has || v.IsNone() {
		return fileNewlineNone, true
	}
	if !v.IsAnyString() {
		return 0, false
	}
	switch v.AsString() {
	case "\n", "":
		return fileNewlineLF, true
	case "\r\n":
		return fileNewlineCRLF, true
	case "\r":
		return fileNewlineCR, true
	default:
		return 0, false
	}
}

func translateFileNewlines(data []byte, mode uint8) []byte {
	switch mode {
	case fileNewlineCRLF:
		if bytes.IndexByte(data, '\n') < 0 {
			return data
		}
		out := make([]byte, 0, len(data)+8)
		for _, c := range data {
			if c == '\n' {
				out = append(out, '\r', '\n')
			} else {
				out = append(out, c)
			}
		}
		return out
	case fileNewlineCR:
		if bytes.IndexByte(data, '\n') < 0 {
			return data
		}
		out := make([]byte, len(data))
		for i, c := range data {
			if c == '\n' {
				out[i] = '\r'
			} else {
				out[i] = c
			}
		}
		return out
	default:
		return data
	}
}

func countRunes(s string) int64 {
	for i := range s {
		if s[i] >= 0x80 {
			return int64(utf8.RuneCountInString(s))
		}
	}
	return int64(len(s))
}

var fileBufferPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32768)
		return &b
	},
}

// parseReadSize parses an optional size argument: missing/None/negative -> -1.
func parseReadSize(args []val.Value, idx int) int {
	if len(args) <= idx || args[idx].IsNone() {
		return -1
	}
	if args[idx].IsInt64() {
		return int(args[idx].AsInt64())
	}
	return -1
}

// writableBufferSlice returns the writable byte slice for readinto targets.
// ok==false means target is not a writable bytes-like object.
func writableBufferSlice(target val.Value) (dst []byte, typeName string, ok bool) {
	switch {
	case target.IsByteArray():
		return target.AsByteArray().Data, "bytearray", true
	case target.IsMemoryView():
		mv := target.AsMemoryView()
		if mv.ReadOnly {
			return nil, "memoryview", false
		}
		if mv.ItemSize != 0 && mv.ItemSize != 1 {
			return nil, "memoryview", false
		}
		shape := mv.Shape
		if len(shape) == 0 {
			if mv.NDim > 1 {
				return nil, "memoryview", false
			}
			// 1-D fast path: Stride0 of 0 means default contiguous.
			if mv.Stride0 != 0 && mv.Stride0 != max(mv.ItemSize, 1) {
				return nil, "memoryview", false
			}
			return mv.Buf, "memoryview", true
		}
		strides := mv.Strides
		if len(strides) == 0 {
			strides = val.CContiguousStrides(shape, max(mv.ItemSize, 1))
			_ = strides
			return mv.Buf, "memoryview", true
		}
		if !val.IsCContiguous(shape, strides, max(mv.ItemSize, 1)) {
			return nil, "memoryview", false
		}
		return mv.Buf, "memoryview", true
	default:
		name := "object"
		if target.HeaderPtr() != nil && target.Type() != nil {
			name = target.Type().Name
		}
		return nil, name, false
	}
}

func readintoTypeName(target val.Value) string {
	if target.HeaderPtr() != nil && target.Type() != nil {
		return target.Type().Name
	}
	return "object"
}

// bufferedPeekBufName is the private instance attribute holding BufferedReader
// lookahead bytes. It is never part of the public API.
func bufferedPeekKey() val.Value { return val.InternString("_fython_peekbuf") }

func bufferedGetPeek(self val.Value) []byte {
	if !self.IsInstance() {
		return nil
	}
	if v, ok := self.AsInstance().GetAttr(bufferedPeekKey()); ok && v.IsBytes() {
		b := v.AsBytes().Data
		if len(b) == 0 {
			return nil
		}
		return b
	}
	return nil
}

func bufferedSetPeek(self val.Value, buf []byte) {
	if !self.IsInstance() {
		return
	}
	if len(buf) == 0 {
		self.AsInstance().SetAttr(bufferedPeekKey(), val.NewBytesVal(nil))
		return
	}
	cp := make([]byte, len(buf))
	copy(cp, buf)
	self.AsInstance().SetAttr(bufferedPeekKey(), val.NewBytesVal(cp))
}

func bufferedClearPeek(self val.Value) {
	if !self.IsInstance() {
		return
	}
	self.AsInstance().SetAttr(bufferedPeekKey(), val.NewBytesVal(nil))
}

// ioLookupRaw resolves a raw-stream method on either a native Go-host
// instance (unbound method in type dict; needsSelf=true) or a bridge mirror
// (TpGetAttr delegates to the CVM source and returns a bound callable).
func ioLookupRaw(ctx *val.ExecContext, obj, name val.Value) (val.Value, bool) {
	if fn, _, ok := obj.Type().LookupMRO(name); ok {
		return fn, true
	}
	if obj.HeaderPtr() != nil {
		fn := val.GetAttrCtx(ctx, obj, name)
		if ctx != nil && ctx.HasException() {
			ctx.ClearException()
			return val.Value{}, false
		}
		if fn.HeaderPtr() != nil && !fn.IsNone() {
			return fn, false
		}
	}
	return val.Value{}, false
}

func ioInvokeRaw(ctx *val.ExecContext, obj, fn val.Value, needsSelf bool, args ...val.Value) val.Value {
	if needsSelf {
		args = append([]val.Value{obj}, args...)
	}
	switch len(args) {
	case 0:
		return ctx.Invoke0(fn)
	case 1:
		return ctx.Invoke1(fn, args[0])
	case 2:
		return ctx.Invoke2(fn, args[0], args[1])
	default:
		return ctx.Call(fn, args, nil)
	}
}

// bufferedReadFromRaw reads up to size bytes from raw (size<0 means all).
// It prefers readinto when available to match CPython fast paths.
func bufferedReadFromRaw(ctx *val.ExecContext, rawVal val.Value, size int) val.Value {
	if readintoFn, needsSelf := ioLookupRaw(ctx, rawVal, nameReadinto); readintoFn.HeaderPtr() != nil {
		if size >= 0 {
			if size == 0 {
				return val.NewBytesVal(nil)
			}
			buf := val.NewByteArrayVal(make([]byte, size))
			nVal := ioInvokeRaw(ctx, rawVal, readintoFn, needsSelf, buf)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if nVal.IsNone() {
				return val.NewBytesVal(nil)
			}
			n := int(nVal.AsInt64())
			if n <= 0 {
				return val.NewBytesVal(nil)
			}
			return val.NewBytesVal(buf.AsByteArray().Data[:n])
		}
		var out []byte
		for {
			chunk := val.NewByteArrayVal(make([]byte, 8192))
			nVal := ioInvokeRaw(ctx, rawVal, readintoFn, needsSelf, chunk)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if nVal.IsNone() || nVal.AsInt64() == 0 {
				break
			}
			n := int(nVal.AsInt64())
			out = append(out, chunk.AsByteArray().Data[:n]...)
			if n < 8192 {
				break
			}
		}
		return val.NewBytesVal(out)
	}
	if readFn, needsSelf := ioLookupRaw(ctx, rawVal, nameRead); readFn.HeaderPtr() != nil {
		if size >= 0 {
			res := ioInvokeRaw(ctx, rawVal, readFn, needsSelf, val.Int64Val(int64(size)))
			if res.IsBytes() {
				return res
			}
			return res
		}
		return ioInvokeRaw(ctx, rawVal, readFn, needsSelf)
	}
	ctx.Raise(val.NewException(val.AttributeErrorType, "raw object has no read or readinto"))
	return val.NoneVal()
}

// ioBaseReadline implements IOBase/BufferedIOBase readline via peek+read.
// It works for any object exposing read/peek (bytes-returning).
func ioBaseReadline(ctx *val.ExecContext, self val.Value, limit int) val.Value {
	if limit == 0 {
		return val.NewBytesVal(nil)
	}
	// Fast path: use peek to grab a chunk when available.
	if peekFn, _, hasPeek := self.Type().LookupMRO(val.InternString("peek")); hasPeek {
		// Avoid infinite recursion when self.peek is this same function:
		// only use peek if it resolves to a different function object.
		if curFn, _, hasCur := self.Type().LookupMRO(nameReadline); !hasCur || curFn.HeaderPtr() == nil || peekFn.HeaderPtr() == nil || curFn.HeaderPtr() != peekFn.HeaderPtr() {
			peeked := ctx.Invoke1(peekFn, self)
			if !ctx.HasException() && peeked.IsBytes() {
				data := peeked.AsBytes().Data
				if len(data) > 0 {
					nl := bytes.IndexByte(data, '\n')
					end := len(data)
					if nl >= 0 {
						end = nl + 1
					}
					if limit >= 0 && end > limit {
						end = limit
					}
					if readFn, _, hasRead := self.Type().LookupMRO(val.InternString("read")); hasRead {
						got := ctx.Invoke2(readFn, self, val.Int64Val(int64(end)))
						if !ctx.HasException() {
							return got
						}
						ctx.ClearException()
					}
				} else if len(data) == 0 {
					return val.NewBytesVal(nil)
				}
			} else if ctx.HasException() {
				ctx.ClearException()
			}
		}
	}
	// Byte-at-a-time fallback via read(1)/readinto(1).
	var line []byte
	readFn, _, hasRead := self.Type().LookupMRO(val.InternString("read"))
	readintoFn, _, hasReadinto := self.Type().LookupMRO(nameReadinto)
	for limit < 0 || len(line) < limit {
		var b byte
		var got bool
		switch {
		case hasReadinto:
			one := val.NewByteArrayVal(make([]byte, 1))
			nVal := ctx.Invoke2(readintoFn, self, one)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if nVal.IsNone() || nVal.AsInt64() == 0 {
				got = false
				break
			}
			b = one.AsByteArray().Data[0]
			got = true
		case hasRead:
			res := ctx.Invoke2(readFn, self, val.Int64Val(1))
			if ctx.HasException() {
				return val.NoneVal()
			}
			if !res.IsBytes() || len(res.AsBytes().Data) == 0 {
				got = false
				break
			}
			b = res.AsBytes().Data[0]
			got = true
		default:
			ctx.Raise(val.NewException(val.AttributeErrorType, "object has no read or readinto"))
			return val.NoneVal()
		}
		if !got {
			break
		}
		line = append(line, b)
		if b == '\n' {
			break
		}
	}
	return val.NewBytesVal(line)
}

func (pf *pyFile) flushLocked() error {
	if len(pf.writeBuf) > 0 && pf.f != nil {
		_, err := pf.f.Write(pf.writeBuf)
		pf.writeBuf = pf.writeBuf[:0]
		if err != nil {
			return err
		}
	}
	return nil
}

func (pf *pyFile) ensureReader() *bufio.Reader {
	if pf.reader == nil && pf.f != nil {
		pf.reader = bufio.NewReader(pf.f)
	}
	return pf.reader
}

func normalizeUniversalNewlinesText(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' {
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			sb.WriteByte('\n')
		} else {
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

func normalizeUniversalNewlines(b []byte) []byte {
	if bytes.IndexByte(b, '\r') < 0 {
		return b
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '\r' {
			if i+1 < len(b) && b[i+1] == '\n' {
				i++
			}
			out = append(out, '\n')
		} else {
			out = append(out, b[i])
		}
	}
	return out
}

func (pf *pyFile) readResultVal(data []byte) val.Value {
	if pf.binary {
		if len(data) == 0 {
			return val.NewBytesVal(nil)
		}
		return val.NewBytesVal(data)
	}
	data = normalizeUniversalNewlines(data)
	if len(data) == 0 {
		return val.NewStringVal("")
	}
	s := unsafe.String(unsafe.SliceData(data), len(data))
	ps := &val.PyString{
		Header: val.ObjectHeader{
			Kind: val.KindString,
			Type: val.StrType,
		},
		Data: s,
	}
	return val.ObjectVal(&ps.Header)
}

//go:noinline
func pyFileEncErrs(pf *pyFile) (string, string) {
	enc := pf.encName
	errs := pf.errsName
	if enc == "" {
		if v, ok := pf.inst.GetAttr(nameEncoding); ok && v.IsAnyString() {
			enc = v.AsString()
		}
	}
	if errs == "" {
		if v, ok := pf.inst.GetAttr(nameErrors); ok && v.IsAnyString() {
			errs = v.AsString()
		}
	}
	if enc == "" {
		enc = "utf-8"
	}
	if errs == "" {
		errs = "strict"
	}
	if enc == "" {
		enc = "utf-8"
	}
	if errs == "" {
		errs = "strict"
	}
	return enc, errs
}

// pyFileEncErrsOf resolves text encoding/errors for a file operation.
// Python-level attributes on self are authoritative when a context is
// available: method binding may hand the Go implementation a pyFile whose
// inst shape slots do not reflect attributes set at open/reconfigure time,
// while ordinary getattr(self, ...) does.
func pyFileEncErrsOf(ctx *val.ExecContext, self val.Value, pf *pyFile) (string, string) {
	enc, errs := pyFileEncErrs(pf)
	if ctx != nil && self.HeaderPtr() != nil {
		if v, ok := getAttrOrNone(ctx, self, nameEncoding); ok && v.IsAnyString() && v.AsString() != "" {
			enc = v.AsString()
		}
		if v, ok := getAttrOrNone(ctx, self, nameErrors); ok && v.IsAnyString() && v.AsString() != "" {
			errs = v.AsString()
		}
	}
	return enc, errs
}

//go:noinline
func decodePyTextBytes(ctx *val.ExecContext, data []byte, enc, errs string) val.Value {
	if enc == "" {
		enc = "utf-8"
	}
	if errs == "" {
		errs = "strict"
	}
	if len(data) == 0 {
		return val.NewStringVal("")
	}
	if kind := wtf8UTF8Kind(enc); kind != 0 {
		s, err := decodeWTF8UTF8(data, kind, errs)
		if err != nil {
			if ctx == nil {
				return val.NoneVal()
			}
			raiseCodecDecodeErr(ctx, err)
			return val.NoneVal()
		}
		return val.NewStringVal(normalizeUniversalNewlinesText(s))
	}
	s, err := val.DecodeBytesWithErrors(data, enc, errs)
	if err != nil {
		if ctx == nil {
			return val.NoneVal()
		}
		if detail, ok := err.(*val.UnicodeDecodeDetail); ok {
			if !isKnownCodecErrsHandler(errs) {
				ctx.Raise(val.NewException(val.LookupErrorType, "unknown error handler name '"+errs+"'"))
				return val.NoneVal()
			}
			return val.RaiseUnicodeDecodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
		}
		if ctx != nil {
			ctx.Raise(val.NewException(val.ValueErrorType, err.Error()))
		}
		return val.NoneVal()
	}
	return val.NewStringVal(normalizeUniversalNewlinesText(s))
}

// ioClosedGetter backs the IOBase/FileType "closed" property: the instance
// slot set by close() implementations, defaulting to False.
func ioClosedGetter(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) (ret val.Value) {
	ret = val.BoolVal(false)
	if len(args) == 0 || args[0].HeaderPtr() == nil {
		return ret
	}
	defer func() {
		if recover() != nil {
			ret = val.BoolVal(false)
		}
	}()
	inst := args[0].AsInstanceChecked()
	if inst == nil {
		inst = args[0].AsInstance()
		if v, ok := inst.GetAttr(nameClosed); ok && v.IsBool() {
			return v
		}
		return ret
	}
	if v, ok := inst.GetAttr(nameClosed); ok {
		return v
	}
	return ret
}

//go:noinline
func applyTextEncErrs(pf *pyFile, encVal val.Value, hasEnc bool, errsVal val.Value, hasErrs bool) {
	if hasEnc && !encVal.IsNone() && encVal.IsAnyString() {
		encName := encVal.AsString()
		if strings.EqualFold(encName, "locale") {
			// CPython resolves encoding="locale" to the locale encoding;
			// fython's locale is UTF-8 (see io.text_encoding handling).
			encName = "utf-8"
		}
		pf.inst.SetAttr(nameEncoding, val.NewStringVal(encName))
		pf.encName = encName
	}
	if hasErrs && !errsVal.IsNone() && errsVal.IsAnyString() {
		pf.inst.SetAttr(nameErrors, val.NewStringVal(errsVal.AsString()))
		pf.errsName = errsVal.AsString()
	}
}

//go:noinline
func (pf *pyFile) readResultValCtx(ctx *val.ExecContext, self val.Value, data []byte) val.Value {
	if pf.binary {
		if len(data) == 0 {
			return val.NewBytesVal(nil)
		}
		return val.NewBytesVal(data)
	}
	if ctx == nil {
		// No context to raise on: decode losslessly when possible,
		// otherwise signal failure with None rather than a lossy string.
		enc, errs := pyFileEncErrsOf(ctx, self, pf)
		s, derr := val.DecodeBytesWithErrors(data, enc, errs)
		if derr != nil {
			return val.NoneVal()
		}
		if len(s) == 0 {
			return val.NewStringVal("")
		}
		return val.NewStringVal(normalizeUniversalNewlinesText(s))
	}
	enc, errs := pyFileEncErrsOf(ctx, self, pf)
	return decodePyTextBytes(ctx, data, enc, errs)
}

//go:noinline
func pyTextEncodingNorm(enc string) string {
	enc = strings.ToLower(enc)
	enc = strings.ReplaceAll(enc, "-", "_")
	enc = strings.ReplaceAll(enc, " ", "_")
	return enc
}

//go:noinline
func pyTextIsLatin1(enc string) bool {
	switch pyTextEncodingNorm(enc) {
	case "latin_1", "latin1", "iso_8859_1", "iso8859_1", "8859", "cp819":
		return true
	}
	return false
}

//go:noinline
func pyTextIsAscii(enc string) bool {
	switch pyTextEncodingNorm(enc) {
	case "ascii", "us_ascii", "646":
		return true
	}
	return false
}

//go:noinline
func pyTextIsUTF8(enc string) bool {
	switch pyTextEncodingNorm(enc) {
	case "", "utf_8", "utf8", "u8", "utf_8_sig", "utf8_sig":
		return true
	}
	return false
}

//go:noinline
func pyFileReadTextSized(ctx *val.ExecContext, rdr *bufio.Reader, n int, enc, errs string) val.Value {
	if n <= 0 {
		return val.NewStringVal("")
	}
	if pyTextIsLatin1(enc) {
		out := make([]byte, 0, n)
		for len(out) < n {
			b, err := rdr.ReadByte()
			if err != nil {
				break
			}
			if b == '\r' {
				if peek, perr := rdr.Peek(1); perr == nil && len(peek) == 1 && peek[0] == '\n' {
					_, _ = rdr.Discard(1)
				}
				out = append(out, '\n')
				continue
			}
			out = append(out, b)
		}
		if len(out) == 0 {
			return val.NewStringVal("")
		}
		s, derr := val.DecodeBytesWithErrors(out, enc, errs)
		if derr != nil {
			if detail, ok := derr.(*val.UnicodeDecodeDetail); ok {
				return val.RaiseUnicodeDecodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
			}
			ctx.Raise(val.NewException(val.ValueErrorType, derr.Error()))
			return val.NoneVal()
		}
		return val.NewStringVal(s)
	}
	if pyTextIsAscii(enc) {
		normErr := strings.ToLower(errs)
		normErr = strings.ReplaceAll(normErr, "-", "")
		normErr = strings.ReplaceAll(normErr, "_", "")
		normErr = strings.ReplaceAll(normErr, " ", "")
		if normErr == "" {
			normErr = "strict"
		}
		out := make([]byte, 0, n)
		for len(out) < n {
			b, err := rdr.ReadByte()
			if err != nil {
				break
			}
			if b == '\r' {
				if peek, perr := rdr.Peek(1); perr == nil && len(peek) == 1 && peek[0] == '\n' {
					_, _ = rdr.Discard(1)
				}
				out = append(out, '\n')
				continue
			}
			if b > 127 {
				if normErr == "strict" {
					raw := []byte{b}
					return val.RaiseUnicodeDecodeError(ctx, enc, raw, 0, 1, "ordinal not in range(128)")
				}
				if normErr == "ignore" {
					continue
				}
				out = append(out, 0xEF, 0xBF, 0xBD)
				continue
			}
			out = append(out, b)
		}
		if len(out) == 0 {
			return val.NewStringVal("")
		}
		return val.NewStringVal(string(out))
	}
	// UTF-8 and fallback: rune-based with strict validation.
	normErr := strings.ToLower(errs)
	normErr = strings.ReplaceAll(normErr, "-", "")
	normErr = strings.ReplaceAll(normErr, "_", "")
	normErr = strings.ReplaceAll(normErr, " ", "")
	if normErr == "" {
		normErr = "strict"
	}
	var out []byte
	for count := 0; count < n; {
		if avail := rdr.Buffered(); avail > 0 && normErr == "strict" && pyTextIsUTF8(enc) {
			need := n - count
			if avail > need {
				avail = need
			}
			peeked, _ := rdr.Peek(avail)
			asciiEnd := 0
			for asciiEnd < len(peeked) {
				c := peeked[asciiEnd]
				if c >= 0x80 || c == '\r' {
					break
				}
				asciiEnd++
			}
			if asciiEnd > 0 {
				if out == nil {
					out = make([]byte, 0, n)
				}
				out = append(out, peeked[:asciiEnd]...)
				_, _ = rdr.Discard(asciiEnd)
				count += asciiEnd
				continue
			}
		}
		r, size, err := rdr.ReadRune()
		if err != nil {
			break
		}
		if r == '\r' {
			if b, perr := rdr.Peek(1); perr == nil && len(b) == 1 && b[0] == '\n' {
				_, _ = rdr.Discard(1)
			}
			out = append(out, '\n')
			count++
			continue
		}
		if r == utf8.RuneError && size == 1 {
			if normErr == "strict" {
				// Report the actual offending byte. The bad byte was just
				// consumed by ReadRune; unread it and re-read it raw. If
				// unread fails, fall back to a placeholder (still raises).
				raw := []byte{0xFF}
				if uerr := rdr.UnreadRune(); uerr == nil {
					if b, rerr := rdr.ReadByte(); rerr == nil {
						raw = []byte{b}
					}
				}
				return val.RaiseUnicodeDecodeError(ctx, enc, raw, 0, 1, "invalid start byte")
			}
			if normErr == "ignore" {
				continue
			}
			out = utf8.AppendRune(out, utf8.RuneError)
			count++
			continue
		}
		out = utf8.AppendRune(out, r)
		count++
	}
	if len(out) == 0 {
		return val.NewStringVal("")
	}
	if !pyTextIsUTF8(enc) {
		s, derr := val.DecodeBytesWithErrors(out, enc, errs)
		if derr != nil {
			if detail, ok := derr.(*val.UnicodeDecodeDetail); ok {
				return val.RaiseUnicodeDecodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
			}
			ctx.Raise(val.NewException(val.ValueErrorType, derr.Error()))
			return val.NoneVal()
		}
		return val.NewStringVal(s)
	}
	s := unsafe.String(unsafe.SliceData(out), len(out))
	ps := &val.PyString{
		Header: val.ObjectHeader{
			Kind: val.KindString,
			Type: val.StrType,
		},
		Data: s,
	}
	return val.ObjectVal(&ps.Header)
}

// isKnownCodecErrsHandler reports whether errs names a built-in codec
// error handler (or one registered via codecs.register_error). CPython
// only consults the handler when an encode/decode error occurs, and an
// unknown name raises LookupError at that point.
func isKnownCodecErrsHandler(errs string) bool {
	norm := strings.ToLower(errs)
	norm = strings.NewReplacer("-", "", "_", "", " ", "").Replace(norm)
	switch norm {
	case "strict", "ignore", "replace", "surrogateescape",
		"xmlcharrefreplace", "backslashreplace", "namereplace", "surrogatepass":
		return true
	}
	return false
}

//go:noinline
func encodePyTextBytes(ctx *val.ExecContext, s, enc, errs string) ([]byte, bool) {
	if enc == "" {
		enc = "utf-8"
	}
	if errs == "" {
		errs = "strict"
	}
	if kind := wtf8UTF8Kind(enc); kind != 0 {
		b, err := encodeWTF8UTF8(s, kind, errs)
		if err != nil {
			if ctx == nil {
				return nil, false
			}
			raiseCodecError(ctx, err, true)
			return nil, false
		}
		return b, true
	}
	b, err := val.EncodeStringToBytes(s, enc, errs)
	if err != nil {
		if detail, ok := err.(*val.UnicodeEncodeDetail); ok {
			if !isKnownCodecErrsHandler(errs) {
				ctx.Raise(val.NewException(val.LookupErrorType, "unknown error handler name '"+errs+"'"))
				return nil, false
			}
			val.RaiseUnicodeEncodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
			return nil, false
		}
		ctx.Raise(val.NewException(val.ValueErrorType, err.Error()))
		return nil, false
	}
	return b, true
}

func (pf *pyFile) readAllBytes(isMT bool) (data []byte, closed bool, err error) {
	if isMT {
		pf.mu.Lock()
		defer pf.mu.Unlock()
	}
	if pf.isClosed {
		return nil, true, nil
	}
	if err := pf.flushLocked(); err != nil {
		return nil, false, err
	}
	if pf.f == nil {
		return nil, false, nil
	}
	if pf.reader != nil && pf.reader.Buffered() > 0 {
		data, err = io.ReadAll(pf.reader)
		return data, false, err
	}
	if stat, statErr := pf.f.Stat(); statErr == nil && stat.Mode().IsRegular() {
		if curPos, seekErr := pf.f.Seek(0, io.SeekCurrent); seekErr == nil {
			rem := max(stat.Size()-curPos, 0)
			initCap := max(int(rem)+1, 512)
			buf := make([]byte, 0, initCap)
			for {
				if len(buf) == cap(buf) {
					newCap := max(cap(buf)*2, 512)
					grown := make([]byte, len(buf), newCap)
					copy(grown, buf)
					buf = grown
				}
				n, rerr := pf.f.Read(buf[len(buf):cap(buf)])
				buf = buf[:len(buf)+n]
				if rerr != nil {
					if rerr == io.EOF {
						return buf, false, nil
					}
					return buf, false, rerr
				}
			}
		}
	}
	data, err = io.ReadAll(pf.ensureReader())
	return data, false, err
}

// pyFileSeekable reports whether pf wraps a seekable descriptor without
// disturbing its logical position.
func pyFileSeekable(pf *pyFile) bool {
	if pf == nil || pf.f == nil {
		return false
	}
	_, err := pf.f.Seek(0, io.SeekCurrent)
	return err == nil
}

// newIOFileTextAttrGetter builds the data descriptor for text-mode file
// attributes (encoding/errors). Binary streams must reject attribute access,
// matching CPython's FileIO/Buffered*/TextIOWrapper split.
func newIOFileTextAttrGetter(attrName string, name val.Value, isEnc bool, def string) val.Value {
	return val.NewBuiltinFuncVal(attrName, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 || args[0].HeaderPtr() == nil {
			if ctx != nil {
				val.RaiseAttributeErrorMsg(ctx, "'_io.TextIOWrapper' object has no attribute '"+attrName+"'")
			}
			return val.NoneVal()
		}
		if args[0].Type() == FileType && args[0].Kind() == val.KindInstance {
			pf := (*pyFile)(val.AsPointer(args[0]))
			if pf.binary {
				if ctx != nil {
					val.RaiseAttributeErrorMsg(ctx, "'_io.TextIOWrapper' object has no attribute '"+attrName+"'")
				}
				return val.NoneVal()
			}
			if v, ok := pf.inst.GetAttr(name); ok && v.IsAnyString() {
				return v
			}
			if isEnc {
				if pf.encName != "" {
					return val.NewStringVal(pf.encName)
				}
			} else if pf.errsName != "" {
				return val.NewStringVal(pf.errsName)
			}
			return val.NewStringVal(def)
		}
		if inst := args[0].AsInstanceChecked(); inst != nil {
			if v, ok := inst.GetAttr(name); ok && v.IsAnyString() {
				return v
			}
		}
		return val.NewStringVal(def)
	})
}

// FileIsBinary reports whether v is an open text/binary file wrapper and
// whether its underlying raw stream is in binary mode.
func FileIsBinary(v val.Value) bool {
	initIOTypes()
	if FileType == nil || v.Kind() != val.KindInstance || v.Type() != FileType {
		return false
	}
	pf := (*pyFile)(val.AsPointer(v))
	return pf.binary
}

// EnsureIOTypes initializes BytesIOType, StringIOType, and FileType.
func EnsureIOTypes() {
	initIOTypes()
}

func initIOTypes() {
	ioInitOnce.Do(func() {
		ioUnsupportedOperationType = val.MustNewType("UnsupportedOperation", []*val.PyType{val.OSErrorType, val.ValueErrorType}, nil)
		ioUnsupportedOperationType.Dict.Set(val.InternString("__module__"), val.InternString("io"))
		// BytesIO
		BytesIOType = val.MustNewType("BytesIO", []*val.PyType{val.ObjectType}, nil)
		BytesIOType.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "read() takes at least 0 arguments"))
				return val.NoneVal()
			}
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			isMT := val.IsMultiThreaded()
			if isMT {
				bio.mu.Lock()
				defer bio.mu.Unlock()
			}
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			n := -1
			if len(args) >= 2 && args[1].IsInt64() {
				n = int(args[1].AsInt64())
			}
			if bio.pos >= len(bio.buf) {
				return val.NewBytesVal(nil)
			}
			if n < 0 || bio.pos+n > len(bio.buf) {
				n = len(bio.buf) - bio.pos
			}
			if n <= 0 {
				return val.NewBytesVal(nil)
			}
			res := make([]byte, n)
			copy(res, bio.buf[bio.pos:bio.pos+n])
			bio.pos += n
			return val.NewBytesVal(res)
		}))

		BytesIOType.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "write() takes exactly one argument"))
				return val.NoneVal()
			}
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			isMT := val.IsMultiThreaded()
			if isMT {
				bio.mu.Lock()
				defer bio.mu.Unlock()
			}
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			var data []byte
			switch {
			case args[1].IsBytes():
				data = args[1].AsBytes().Data
			case args[1].IsByteArray():
				data = args[1].AsByteArray().Data
			case args[1].IsMemoryView():
				data = args[1].AsMemoryView().Buf
			default:
				ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
				return val.NoneVal()
			}
			if bio.exports.Load() > 0 {
				ctx.Raise(val.NewException(val.BufferErrorType, "Existing exports of data: object cannot be re-sized"))
				return val.NoneVal()
			}
			n := len(data)
			if n == 0 {
				return val.Int64Val(0)
			}
			end := bio.pos + n
			switch {
			case bio.pos == len(bio.buf):
				bio.buf = append(bio.buf, data...)
			case end <= len(bio.buf):
				copy(bio.buf[bio.pos:], data)
			default:
				oldLen := len(bio.buf)
				if end > cap(bio.buf) {
					newCap := max(cap(bio.buf)*2, end, 64)
					newBuf := make([]byte, end, newCap)
					copy(newBuf, bio.buf)
					bio.buf = newBuf
				} else {
					bio.buf = bio.buf[:end]
					if bio.pos > oldLen {
						clear(bio.buf[oldLen:bio.pos])
					}
				}
				copy(bio.buf[bio.pos:], data)
			}
			bio.pos = end
			return val.Int64Val(int64(n))
		}))

		BytesIOType.Dict.Set(val.InternString("getvalue"), val.NewBuiltinFuncVal("getvalue", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			isMT := val.IsMultiThreaded()
			if isMT {
				bio.mu.RLock()
				defer bio.mu.RUnlock()
			}
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			if len(bio.buf) == 0 {
				return val.NewBytesVal(nil)
			}
			res := make([]byte, len(bio.buf))
			copy(res, bio.buf)
			return val.NewBytesVal(res)
		}))

		BytesIOType.Dict.Set(val.InternString("getbuffer"), val.NewBuiltinFuncVal("getbuffer", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			isMT := val.IsMultiThreaded()
			if isMT {
				bio.mu.RLock()
				defer bio.mu.RUnlock()
			}
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			bio.exports.Add(1)
			var released atomic.Bool
			return val.NewOwnedMemoryViewVal(args[0], bio.buf, false, func() {
				if released.CompareAndSwap(false, true) {
					bio.exports.Add(-1)
				}
			})
		}))

		BytesIOType.Dict.Set(val.InternString("seek"), val.NewBuiltinFuncVal("seek", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "seek() takes at least 1 argument"))
				return val.NoneVal()
			}
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			bio.mu.Lock()
			defer bio.mu.Unlock()
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			offset := int(args[1].AsInt64())
			whence := 0
			if len(args) >= 3 && args[2].IsInt64() {
				whence = int(args[2].AsInt64())
			}
			switch whence {
			case 0:
				bio.pos = offset
			case 1:
				bio.pos += offset
			case 2:
				bio.pos = len(bio.buf) + offset
			}
			if bio.pos < 0 {
				bio.pos = 0
			}
			return val.Int64Val(int64(bio.pos))
		}))

		BytesIOType.Dict.Set(val.InternString("tell"), val.NewBuiltinFuncVal("tell", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			bio.mu.RLock()
			defer bio.mu.RUnlock()
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			return val.Int64Val(int64(bio.pos))
		}))

		BytesIOType.Dict.Set(val.InternString("fileno"), val.NewBuiltinFuncVal("fileno", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			ctx.Raise(val.NewException(ioUnsupportedOperationType, "fileno"))
			return val.NoneVal()
		}))
		BytesIOType.Dict.Set(val.InternString("closed"), val.NewPropertyVal(
			val.NewBuiltinFuncVal("closed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 1 {
					return val.BoolVal(false)
				}
				bio := (*pyBytesIO)(val.AsPointer(args[0]))
				bio.mu.RLock()
				c := bio.isClosed
				bio.mu.RUnlock()
				return val.BoolVal(c)
			}),
			val.NoneVal(),
			val.NoneVal(),
		))
		BytesIOType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			bio.mu.Lock()
			if bio.exports.Load() > 0 {
				bio.mu.Unlock()
				ctx.Raise(val.NewException(val.BufferErrorType, "Existing exports of data: object cannot be re-sized"))
				return val.NoneVal()
			}
			bio.buf = nil
			bio.pos = 0
			bio.isClosed = true
			bio.mu.Unlock()
			return val.NoneVal()
		}))

		BytesIOType.Dict.Set(val.InternString("readline"), val.NewBuiltinFuncVal("readline", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			bio.mu.Lock()
			defer bio.mu.Unlock()
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			size := parseReadSize(args, 1)
			if size == 0 {
				return val.NewBytesVal(nil)
			}
			if bio.pos >= len(bio.buf) {
				return val.NewBytesVal(nil)
			}
			start := bio.pos
			nl := bytes.IndexByte(bio.buf[start:], '\n')
			var end int
			if nl >= 0 {
				end = start + nl + 1
			} else {
				end = len(bio.buf)
			}
			if size >= 0 && start+size < end {
				end = start + size
			}
			bio.pos = end
			res := make([]byte, end-start)
			copy(res, bio.buf[start:end])
			return val.NewBytesVal(res)
		}))

		BytesIOType.Dict.Set(val.InternString("readinto"), val.NewBuiltinFuncVal("readinto", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "readinto() takes exactly one argument"))
				return val.NoneVal()
			}
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			bio.mu.Lock()
			defer bio.mu.Unlock()
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			dst, _, ok := writableBufferSlice(args[1])
			if !ok {
				ctx.Raise(val.NewException(val.TypeErrorType, "readinto() argument must be read-write bytes-like object, not "+readintoTypeName(args[1])))
				return val.NoneVal()
			}
			if len(dst) == 0 || bio.pos >= len(bio.buf) {
				return val.Int64Val(0)
			}
			n := copy(dst, bio.buf[bio.pos:])
			bio.pos += n
			return val.Int64Val(int64(n))
		}))
		// readinto1 is a single-call alias of readinto for BytesIO.
		readintoFn, _ := BytesIOType.Dict.Get(val.InternString("readinto"))
		BytesIOType.Dict.Set(val.InternString("readinto1"), readintoFn)

		BytesIOType.Dict.Set(val.InternString("read1"), val.NewBuiltinFuncVal("read1", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "read1() takes at least 0 arguments"))
				return val.NoneVal()
			}
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			isMT := val.IsMultiThreaded()
			if isMT {
				bio.mu.Lock()
				defer bio.mu.Unlock()
			}
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			n := parseReadSize(args, 1)
			if bio.pos >= len(bio.buf) {
				return val.NewBytesVal(nil)
			}
			if n < 0 || bio.pos+n > len(bio.buf) {
				n = len(bio.buf) - bio.pos
			}
			if n <= 0 {
				return val.NewBytesVal(nil)
			}
			res := make([]byte, n)
			copy(res, bio.buf[bio.pos:bio.pos+n])
			bio.pos += n
			return val.NewBytesVal(res)
		}))

		BytesIOType.Dict.Set(val.InternString("readlines"), val.NewBuiltinFuncVal("readlines", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			bio.mu.Lock()
			defer bio.mu.Unlock()
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			hint := parseReadSize(args, 1)
			var lines []val.Value
			var total int
			for bio.pos < len(bio.buf) {
				start := bio.pos
				nl := bytes.IndexByte(bio.buf[start:], '\n')
				var end int
				if nl >= 0 {
					end = start + nl + 1
				} else {
					end = len(bio.buf)
				}
				bio.pos = end
				res := make([]byte, end-start)
				copy(res, bio.buf[start:end])
				lines = append(lines, val.NewBytesVal(res))
				total += end - start
				if hint > 0 && total >= hint {
					break
				}
			}
			return val.NewListVal(lines...)
		}))

		BytesIOType.Slots.TpIter = func(ctx *val.ExecContext, o val.Value) val.Value {
			return val.NewIterValWithNext(func() (val.Value, bool) {
				bio := (*pyBytesIO)(val.AsPointer(o))
				bio.mu.Lock()
				defer bio.mu.Unlock()
				if bio.isClosed || bio.pos >= len(bio.buf) {
					return val.NoneVal(), false
				}
				start := bio.pos
				nl := bytes.IndexByte(bio.buf[start:], '\n')
				var end int
				if nl >= 0 {
					end = start + nl + 1
				} else {
					end = len(bio.buf)
				}
				bio.pos = end
				res := make([]byte, end-start)
				copy(res, bio.buf[start:end])
				return val.NewBytesVal(res), true
			})
		}
		BytesIOType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__iter__() missing self"))
				return val.NoneVal()
			}
			return BytesIOType.Slots.TpIter(ctx, args[0])
		}))
		BytesIOType.Dict.Set(val.InternString("__next__"), val.NewBuiltinFuncVal("__next__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__next__() missing self"))
				return val.NoneVal()
			}
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			bio.mu.Lock()
			defer bio.mu.Unlock()
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			if bio.pos >= len(bio.buf) {
				ctx.Raise(val.NewException(val.StopIterationType, ""))
				return val.NoneVal()
			}
			start := bio.pos
			nl := bytes.IndexByte(bio.buf[start:], '\n')
			var end int
			if nl >= 0 {
				end = start + nl + 1
			} else {
				end = len(bio.buf)
			}
			bio.pos = end
			res := make([]byte, end-start)
			copy(res, bio.buf[start:end])
			return val.NewBytesVal(res)
		}))

		BytesIOType.Dict.Set(val.InternString("truncate"), val.NewBuiltinFuncVal("truncate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			bio.mu.Lock()
			defer bio.mu.Unlock()
			if bio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			size := bio.pos
			if len(args) > 1 && !args[1].IsNone() && args[1].IsInt64() {
				size = int(args[1].AsInt64())
			}
			if size < 0 {
				ctx.Raise(val.NewException(val.ValueErrorType, "Negative size not allowed"))
				return val.NoneVal()
			}
			if bio.exports.Load() > 0 {
				ctx.Raise(val.NewException(val.BufferErrorType, "Existing exports of data: object cannot be re-sized"))
				return val.NoneVal()
			}
			// CPython semantics: truncate does not move pos, and size > len(buf)
			// leaves the buffer unchanged while returning size.
			if size < len(bio.buf) {
				bio.buf = bio.buf[:size]
			}
			return val.Int64Val(int64(size))
		}))

		BytesIOType.Dict.Set(val.DunderNew, val.NewBuiltinFuncVal("__new__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			cls := BytesIOType
			if len(args) > 0 && args[0].IsType() {
				cls = args[0].AsType()
			}
			bio := &pyBytesIO{
				inst: val.PyInstance{
					Header: val.ObjectHeader{Kind: val.KindInstance, Type: cls},
					Shape:  cls.RootShape,
				},
				buf: nil,
			}
			return val.ObjectVal(&bio.inst.Header)
		}))
		BytesIOType.Dict.Set(val.DunderInit, val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			bio := (*pyBytesIO)(val.AsPointer(args[0]))
			bio.mu.Lock()
			defer bio.mu.Unlock()
			pa := posArgs(args[1:], kwnames)
			var initBytes []byte
			var src val.Value
			if len(pa) > 0 {
				src = pa[0]
			} else if v, ok := kwArg(args[1:], kwnames, "initial_bytes"); ok {
				src = v
			}
			if !src.IsNone() && src.HeaderPtr() != nil {
				switch {
				case src.IsBytes():
					initBytes = append([]byte(nil), src.AsBytes().Data...)
				case src.IsByteArray():
					initBytes = append([]byte(nil), src.AsByteArray().Data...)
				case src.IsMemoryView():
					initBytes = append([]byte(nil), src.AsMemoryView().Buf...)
				}
			}
			bio.buf = initBytes
			bio.pos = 0
			return val.NoneVal()
		}))
		BytesIOType.InvalidateVersion()

		// StringIO
		StringIOType = val.MustNewType("StringIO", []*val.PyType{val.ObjectType}, nil)
		StringIOType.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			sio := (*pyStringIO)(val.AsPointer(args[0]))
			isMT := val.IsMultiThreaded()
			if isMT {
				sio.mu.Lock()
				defer sio.mu.Unlock()
			}
			if sio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			n := -1
			if len(args) >= 2 && args[1].IsInt64() {
				n = int(args[1].AsInt64())
			}
			if sio.asciiOnly {
				if sio.pos >= len(sio.buf) {
					return val.NewStringVal("")
				}
				if n < 0 || sio.pos+n > len(sio.buf) {
					n = len(sio.buf) - sio.pos
				}
				if n <= 0 {
					return val.NewStringVal("")
				}
				res := sio.buf[sio.pos : sio.pos+n]
				sio.pos += n
				sio.bytePos = sio.pos
				return val.NewStringVal(string(res))
			}
			bStart := sio.resolveBytePosLocked()
			if bStart >= len(sio.buf) {
				return val.NewStringVal("")
			}
			if n == 0 {
				return val.NewStringVal("")
			}
			if n < 0 {
				res := sio.buf[bStart:]
				sio.pos += utf8.RuneCount(res)
				sio.bytePos = len(sio.buf)
				return val.NewStringVal(string(res))
			}
			bEnd := bStart
			readRunes := 0
			for readRunes < n && bEnd < len(sio.buf) {
				if sio.buf[bEnd] < 0x80 {
					bEnd++
				} else {
					_, sz := utf8.DecodeRune(sio.buf[bEnd:])
					bEnd += sz
				}
				readRunes++
			}
			sio.pos += readRunes
			sio.bytePos = bEnd
			return val.NewStringVal(string(sio.buf[bStart:bEnd]))
		}))

		StringIOType.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "write() takes exactly one argument"))
				return val.NoneVal()
			}
			sio := (*pyStringIO)(val.AsPointer(args[0]))
			isMT := val.IsMultiThreaded()
			if isMT {
				sio.mu.Lock()
				defer sio.mu.Unlock()
			}
			if sio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			v := args[1]
			if !v.IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "string argument expected, got '"+v.Type().Name+"'"))
				return val.NoneVal()
			}
			if sio.newlineMode == sioNewlineLF && sio.pos == sio.runeLenLocked() {
				written := appendStringIOWrite(sio, v)
				return val.Int64Val(int64(written))
			}
			var stackTmp [64]byte
			raw, ok := val.AppendValueBytes(stackTmp[:0], v)
			if !ok {
				s := v.AsString()
				view := unsafe.Slice(unsafe.StringData(s), len(s))
				raw = append(stackTmp[:0], view...)
			}
			data := translateSIONewlines(raw, sio.newlineMode)
			origRunes := len(raw)
			if !isASCIIBytes(raw) {
				if sio.asciiOnly {
					sio.runeLen = len(sio.buf)
					sio.asciiOnly = false
				}
				origRunes = utf8.RuneCount(raw)
			}
			dataRunes := len(data)
			if !isASCIIBytes(data) {
				if sio.asciiOnly {
					sio.runeLen = len(sio.buf)
					sio.asciiOnly = false
				}
				dataRunes = utf8.RuneCount(data)
			}
			bufRunes := sio.runeLenLocked()
			switch {
			case sio.pos == bufRunes:
				sio.buf = append(sio.buf, data...)
				sio.runeLen = bufRunes + dataRunes
				sio.pos += dataRunes
				sio.bytePos = len(sio.buf)
			case sio.pos > bufRunes:
				pad := sio.pos - bufRunes
				need := len(sio.buf) + pad + len(data)
				if need > cap(sio.buf) {
					newCap := max(cap(sio.buf)*2, need)
					newBuf := make([]byte, len(sio.buf)+pad, newCap)
					copy(newBuf, sio.buf)
					newBuf = append(newBuf, data...)
					sio.buf = newBuf
				} else {
					oldLen := len(sio.buf)
					sio.buf = sio.buf[:oldLen+pad]
					clear(sio.buf[oldLen:])
					sio.buf = append(sio.buf, data...)
				}
				sio.runeLen = bufRunes + pad + dataRunes
				sio.pos += dataRunes
				sio.bytePos = len(sio.buf)
			default:
				bStart := sio.resolveBytePosLocked()
				if sio.asciiOnly {
					end := bStart + len(data)
					if end <= len(sio.buf) {
						copy(sio.buf[bStart:], data)
					} else {
						sio.buf = append(sio.buf[:bStart], data...)
					}
					sio.runeLen = len(sio.buf)
					sio.pos = end
					sio.bytePos = end
				} else {
					bEnd := bStart
					overwritten := 0
					for overwritten < dataRunes && bEnd < len(sio.buf) {
						if sio.buf[bEnd] < 0x80 {
							bEnd++
						} else {
							_, sz := utf8.DecodeRune(sio.buf[bEnd:])
							bEnd += sz
						}
						overwritten++
					}
					oldSpan := bEnd - bStart
					newSpan := len(data)
					if oldSpan == newSpan {
						copy(sio.buf[bStart:bEnd], data)
					} else {
						tailLen := len(sio.buf) - bEnd
						newLen := bStart + newSpan + tailLen
						if newLen > cap(sio.buf) {
							newCap := max(cap(sio.buf)*2, newLen)
							newBuf := make([]byte, newLen, newCap)
							copy(newBuf, sio.buf[:bStart])
							copy(newBuf[bStart:], data)
							copy(newBuf[bStart+newSpan:], sio.buf[bEnd:])
							sio.buf = newBuf
						} else {
							sio.buf = sio.buf[:newLen]
							copy(sio.buf[bStart+newSpan:], sio.buf[bEnd:bEnd+tailLen])
							copy(sio.buf[bStart:], data)
						}
					}
					sio.runeLen = bufRunes - overwritten + dataRunes
					sio.pos += dataRunes
					sio.bytePos = bStart + newSpan
				}
			}
			if sio.box != nil && cap(sio.buf) != cap(sio.box.b) {
				sio.box.b = sio.buf[:0]
			}
			return val.Int64Val(int64(origRunes))
		}))

		StringIOType.Dict.Set(val.InternString("getvalue"), val.NewBuiltinFuncVal("getvalue", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			sio := (*pyStringIO)(val.AsPointer(args[0]))
			isMT := val.IsMultiThreaded()
			if isMT {
				sio.mu.RLock()
				defer sio.mu.RUnlock()
			}
			if sio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			n := len(sio.buf)
			if n == 0 {
				return val.NewStringVal("")
			}
			if n <= 7 {
				return val.SmallStringFromBytes(sio.buf)
			}
			// Copy the buffer: the returned string must not alias the live
			// StringIO buffer, or a later write would mutate it in place.
			copied := string(sio.buf)
			ps := &val.PyString{
				Header: val.ObjectHeader{
					Kind: val.KindString,
					Type: val.StrType,
				},
				Data: copied,
			}
			return val.ObjectVal(&ps.Header)
		}))

		StringIOType.Dict.Set(val.InternString("seek"), val.NewBuiltinFuncVal("seek", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "seek() takes at least 1 argument"))
				return val.NoneVal()
			}
			sio := (*pyStringIO)(val.AsPointer(args[0]))
			sio.mu.Lock()
			defer sio.mu.Unlock()
			if sio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			offset := int(args[1].AsInt64())
			whence := 0
			if len(args) >= 3 && args[2].IsInt64() {
				whence = int(args[2].AsInt64())
			}
			switch whence {
			case 0:
				sio.pos = offset
			case 1:
				sio.pos += offset
			case 2:
				sio.pos = sio.runeLenLocked() + offset
			}
			if sio.pos < 0 {
				sio.pos = 0
			}
			switch {
			case sio.asciiOnly:
				sio.bytePos = sio.pos
			case sio.pos == 0:
				sio.bytePos = 0
			default:
				sio.bytePos = -1
			}
			return val.Int64Val(int64(sio.pos))
		}))

		StringIOType.Dict.Set(val.InternString("tell"), val.NewBuiltinFuncVal("tell", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			sio := (*pyStringIO)(val.AsPointer(args[0]))
			sio.mu.RLock()
			defer sio.mu.RUnlock()
			if sio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			return val.Int64Val(int64(sio.pos))
		}))

		for _, t := range []*val.PyType{StringIOType, BytesIOType} {
			noop := val.NewBuiltinFuncVal("flush", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return val.NoneVal()
			})
			no := val.NewBuiltinFuncVal("isatty", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return val.BoolVal(false)
			})
			yes := val.NewBuiltinFuncVal("seekable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return val.BoolVal(true)
			})
			enter := val.NewBuiltinFuncVal("__enter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 1 {
					ctx.Raise(val.NewException(val.TypeErrorType, "__enter__() missing self"))
					return val.NoneVal()
				}
				return args[0]
			})
			exit := val.NewBuiltinFuncVal("__exit__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if t == StringIOType && len(args) > 0 && args[0].IsInstance() {
					sio := (*pyStringIO)(val.AsPointer(args[0]))
					sio.mu.Lock()
					releaseStringIOBuf(sio)
					sio.mu.Unlock()
				}
				return val.NoneVal()
			})
			t.Dict.Set(val.InternString("flush"), noop)
			t.Dict.Set(val.InternString("isatty"), no)
			t.Dict.Set(val.InternString("readable"), yes)
			t.Dict.Set(val.InternString("writable"), yes)
			t.Dict.Set(val.InternString("seekable"), yes)
			t.Dict.Set(val.InternString("__enter__"), enter)
			t.Dict.Set(val.InternString("__exit__"), exit)
			t.InvalidateVersion()
		}
		StringIOType.Dict.Set(val.InternString("encoding"), val.NoneVal())
		StringIOType.Dict.Set(val.InternString("errors"), val.NoneVal())
		StringIOType.Dict.Set(val.InternString("readline"), val.NewBuiltinFuncVal("readline", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			sio := (*pyStringIO)(val.AsPointer(args[0]))
			sio.mu.Lock()
			defer sio.mu.Unlock()
			if sio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			bStart := sio.resolveBytePosLocked()
			if bStart >= len(sio.buf) {
				return val.NewStringVal("")
			}
			delim := byte('\n')
			if sio.newlineMode == sioNewlineCR {
				delim = '\r'
			}
			nl := bytes.IndexByte(sio.buf[bStart:], delim)
			var bEnd int
			if nl >= 0 {
				bEnd = bStart + nl + 1
			} else {
				bEnd = len(sio.buf)
			}
			line := sio.buf[bStart:bEnd]
			if sio.asciiOnly {
				sio.pos = bEnd
			} else {
				sio.pos += utf8.RuneCount(line)
			}
			sio.bytePos = bEnd
			return val.NewStringVal(string(line))
		}))

		StringIOType.Dict.Set(val.InternString("readlines"), val.NewBuiltinFuncVal("readlines", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			sio := (*pyStringIO)(val.AsPointer(args[0]))
			sio.mu.Lock()
			defer sio.mu.Unlock()
			if sio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			delim := byte('\n')
			if sio.newlineMode == sioNewlineCR {
				delim = '\r'
			}
			var lines []val.Value
			bStart := sio.resolveBytePosLocked()
			for bStart < len(sio.buf) {
				nl := bytes.IndexByte(sio.buf[bStart:], delim)
				var bEnd int
				if nl >= 0 {
					bEnd = bStart + nl + 1
				} else {
					bEnd = len(sio.buf)
				}
				line := sio.buf[bStart:bEnd]
				if sio.asciiOnly {
					sio.pos = bEnd
				} else {
					sio.pos += utf8.RuneCount(line)
				}
				sio.bytePos = bEnd
				lines = append(lines, val.NewStringVal(string(line)))
				bStart = bEnd
			}
			return val.NewListVal(lines...)
		}))

		StringIOType.Dict.Set(val.InternString("truncate"), val.NewBuiltinFuncVal("truncate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			sio := (*pyStringIO)(val.AsPointer(args[0]))
			sio.mu.Lock()
			defer sio.mu.Unlock()
			if sio.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			size := sio.pos
			if len(args) > 1 && !args[1].IsNone() && args[1].IsInt64() {
				size = int(args[1].AsInt64())
			}
			if size < 0 {
				ctx.Raise(val.NewException(val.ValueErrorType, "Negative size not allowed"))
				return val.NoneVal()
			}
			// CPython semantics: truncate does not move pos, and size > len
			// leaves the buffer unchanged while returning size.
			if sio.asciiOnly {
				if size < len(sio.buf) {
					sio.buf = sio.buf[:size]
					sio.runeLen = size
				}
			} else {
				bCut := runeIndexToByteOffset(sio.buf, size)
				if bCut < len(sio.buf) {
					sio.buf = sio.buf[:bCut]
					sio.runeLen = size
					if sio.bytePos > bCut {
						sio.bytePos = -1
					}
				}
			}
			return val.Int64Val(int64(size))
		}))

		StringIOType.Slots.TpIter = func(ctx *val.ExecContext, o val.Value) val.Value {
			return val.NewIterValWithNext(func() (val.Value, bool) {
				sio := (*pyStringIO)(val.AsPointer(o))
				isMT := val.IsMultiThreaded()
				if isMT {
					sio.mu.Lock()
					defer sio.mu.Unlock()
				}
				if sio.isClosed {
					return val.NoneVal(), false
				}
				bStart := sio.resolveBytePosLocked()
				if bStart >= len(sio.buf) {
					return val.NoneVal(), false
				}
				delim := byte('\n')
				if sio.newlineMode == sioNewlineCR {
					delim = '\r'
				}
				nl := bytes.IndexByte(sio.buf[bStart:], delim)
				var bEnd int
				if nl >= 0 {
					bEnd = bStart + nl + 1
				} else {
					bEnd = len(sio.buf)
				}
				line := sio.buf[bStart:bEnd]
				if sio.asciiOnly {
					sio.pos = bEnd
				} else {
					sio.pos += utf8.RuneCount(line)
				}
				sio.bytePos = bEnd
				return val.NewStringVal(string(line)), true
			})
		}
		StringIOType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__iter__() missing self"))
				return val.NoneVal()
			}
			return StringIOType.Slots.TpIter(ctx, args[0])
		}))

		StringIOType.Dict.Set(val.InternString("fileno"), val.NewBuiltinFuncVal("fileno", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			ctx.Raise(val.NewException(ioUnsupportedOperationType, "fileno"))
			return val.NoneVal()
		}))
		StringIOType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			sio := (*pyStringIO)(val.AsPointer(args[0]))
			sio.mu.Lock()
			releaseStringIOBuf(sio)
			sio.mu.Unlock()
			return val.NoneVal()
		}))

		StringIOType.Dict.Set(val.DunderNew, val.NewBuiltinFuncVal("__new__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			cls := StringIOType
			if len(args) > 0 && args[0].IsType() {
				cls = args[0].AsType()
			}
			sio := newStringIO(cls)
			return val.ObjectVal(&sio.inst.Header)
		}))
		StringIOType.Dict.Set(val.DunderInit, val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			sio := (*pyStringIO)(val.AsPointer(args[0]))
			sio.mu.Lock()
			defer sio.mu.Unlock()
			pa := posArgs(args[1:], kwnames)
			var src val.Value
			if len(pa) > 0 {
				src = pa[0]
			} else if v, ok := kwArg(args[1:], kwnames, "initial_value"); ok {
				src = v
			}
			nlMode := sioNewlineLF
			var nlVal val.Value
			hasNL := false
			if len(pa) > 1 {
				nlVal = pa[1]
				hasNL = true
			} else if v, ok := kwArg(args[1:], kwnames, "newline"); ok {
				nlVal = v
				hasNL = true
			}
			if hasNL {
				if nlVal.IsNone() {
					nlMode = sioNewlineNone
				} else if nlVal.IsAnyString() {
					switch nlVal.AsString() {
					case "\n":
						nlMode = sioNewlineLF
					case "":
						nlMode = sioNewlineEmpty
					case "\r":
						nlMode = sioNewlineCR
					case "\r\n":
						nlMode = sioNewlineCRLF
					default:
						ctx.Raise(val.NewException(val.ValueErrorType, "illegal newline value: "+nlVal.AsString()))
						return val.NoneVal()
					}
				}
			}
			sio.newlineMode = nlMode
			var initBytes []byte
			if !src.IsNone() && src.IsAnyString() {
				initBytes, _ = val.AppendValueBytes(sio.buf[:0], src)
				if nlMode != sioNewlineLF && nlMode != sioNewlineEmpty {
					initBytes = translateSIONewlines(initBytes, nlMode)
				}
			} else {
				if sio.buf == nil {
					initBytes = make([]byte, 0, 131072)
				} else {
					initBytes = sio.buf[:0]
				}
			}
			sio.buf = initBytes
			sio.asciiOnly = isASCIIBytes(initBytes)
			if sio.asciiOnly {
				sio.runeLen = len(initBytes)
			} else {
				sio.runeLen = utf8.RuneCount(initBytes)
			}
			sio.pos = 0
			sio.bytePos = 0
			sio.isClosed = false
			return val.NoneVal()
		}))
		StringIOType.InvalidateVersion()

		// FileType
		FileType = val.MustNewType("_io.TextIOWrapper", []*val.PyType{val.ObjectType}, nil)

		// Context Manager protocol: __enter__, __exit__
		FileType.Dict.Set(val.InternString("__enter__"), val.NewBuiltinFuncVal("__enter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__enter__() takes 0 arguments"))
				return val.NoneVal()
			}
			return args[0]
		}))

		FileType.Dict.Set(val.InternString("__exit__"), val.NewBuiltinFuncVal("__exit__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__exit__() takes arguments"))
				return val.NoneVal()
			}
			pf := (*pyFile)(val.AsPointer(args[0]))
			pf.mu.Lock()
			var flushErr error
			if !pf.isClosed && pf.f != nil {
				flushErr = pf.flushLocked()
				if pf.pooledBuf != nil {
					fileBufferPool.Put(pf.pooledBuf)
					pf.pooledBuf = nil
					pf.writeBuf = nil
				}
				if pf.f != os.Stdin && pf.f != os.Stdout && pf.f != os.Stderr {
					if !pf.keepFD && pf.synthFD > 0 {
						fdMutex.Lock()
						if fdMap[pf.synthFD] == pf.f {
							delete(fdMap, pf.synthFD)
						}
						fdMutex.Unlock()
					}
					if !pf.keepFD {
						_ = pf.f.Close()
					}
					pf.isClosed = true
					pf.inst.SetAttr(nameClosed, val.BoolVal(true))
				}
			}
			pf.mu.Unlock()
			if flushErr != nil {
				ctx.Raise(val.NewException(val.OSErrorType, flushErr.Error()))
				return val.NoneVal()
			}
			return val.NoneVal()
		}))

		FileType.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pf := (*pyFile)(val.AsPointer(args[0]))
			isMT := val.IsMultiThreaded()
			n := -1
			if len(args) >= 2 && args[1].IsInt64() {
				n = int(args[1].AsInt64())
			}
			if n < 0 {
				content, closed, err := pf.readAllBytes(isMT)
				if closed {
					ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
					return val.NoneVal()
				}
				if err != nil && len(content) == 0 {
					if pf.binary {
						return val.NewBytesVal(nil)
					}
					return val.NewStringVal("")
				}
				return pf.readResultValCtx(ctx, args[0], content)
			}
			if isMT {
				pf.mu.Lock()
			}
			if pf.isClosed {
				if isMT {
					pf.mu.Unlock()
				}
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			if n == 0 {
				if isMT {
					pf.mu.Unlock()
				}
				if pf.binary {
					return val.NewBytesVal(nil)
				}
				return val.NewStringVal("")
			}
			if err := pf.flushLocked(); err != nil {
				if isMT {
					pf.mu.Unlock()
				}
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			if pf.binary {
				buf := make([]byte, n)
				readN, _ := io.ReadFull(pf.ensureReader(), buf)
				if isMT {
					pf.mu.Unlock()
				}
				if readN <= 0 {
					return val.NewBytesVal(nil)
				}
				return val.NewBytesVal(buf[:readN])
			}
			enc, errs := pyFileEncErrsOf(ctx, args[0], pf)
			rdr := pf.ensureReader()
			if isMT {
				// Copy needed state under lock, invoke outside? Decoding does
				// not call back into Python, so holding the lock is safe.
				// Keep lock held across the read to preserve position.
				res := pyFileReadTextSized(ctx, rdr, n, enc, errs)
				pf.mu.Unlock()
				return res
			}
			return pyFileReadTextSized(ctx, rdr, n, enc, errs)
		}))

		FileType.Dict.Set(val.InternString("readline"), val.NewBuiltinFuncVal("readline", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pf := (*pyFile)(val.AsPointer(args[0]))
			pf.mu.Lock()
			defer pf.mu.Unlock()
			if pf.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			if err := pf.flushLocked(); err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			line, err := pf.ensureReader().ReadBytes('\n')
			if err != nil && len(line) == 0 {
				if pf.binary {
					return val.NewBytesVal(nil)
				}
				return val.NewStringVal("")
			}
			return pf.readResultValCtx(ctx, args[0], line)
		}))

		FileType.Dict.Set(val.InternString("readlines"), val.NewBuiltinFuncVal("readlines", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pf := (*pyFile)(val.AsPointer(args[0]))
			pf.mu.Lock()
			defer pf.mu.Unlock()
			if pf.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			if err := pf.flushLocked(); err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			rdr := pf.ensureReader()
			var lines []val.Value
			for {
				line, err := rdr.ReadBytes('\n')
				if len(line) > 0 {
					v := pf.readResultValCtx(ctx, args[0], line)
					if ctx.HasException() {
						return val.NoneVal()
					}
					lines = append(lines, v)
				}
				if err != nil {
					break
				}
			}
			return val.NewListVal(lines...)
		}))

		FileType.Dict.Set(val.InternString("seek"), val.NewBuiltinFuncVal("seek", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "seek() takes at least 1 argument"))
				return val.NoneVal()
			}
			pf := (*pyFile)(val.AsPointer(args[0]))
			pf.mu.Lock()
			defer pf.mu.Unlock()
			if pf.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			if !pyFileSeekable(pf) {
				msg := "File or stream is not seekable."
				if !pf.binary {
					msg = "underlying stream is not seekable"
				}
				ctx.Raise(val.NewException(ioUnsupportedOperationType, msg))
				return val.NoneVal()
			}
			if err := pf.flushLocked(); err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			offset := args[1].AsInt64()
			whence := io.SeekStart
			if len(args) >= 3 && args[2].IsInt64() {
				whence = int(args[2].AsInt64())
			}
			if whence == io.SeekCurrent && pf.reader != nil && pf.reader.Buffered() > 0 {
				offset -= int64(pf.reader.Buffered())
			}
			pos, err := pf.f.Seek(offset, whence)
			if err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			if pf.reader != nil {
				pf.reader.Reset(pf.f)
			}
			return val.Int64Val(pos)
		}))

		FileType.Dict.Set(val.InternString("tell"), val.NewBuiltinFuncVal("tell", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pf := (*pyFile)(val.AsPointer(args[0]))
			pf.mu.Lock()
			defer pf.mu.Unlock()
			if pf.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			if err := pf.flushLocked(); err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			pos, err := pf.f.Seek(0, io.SeekCurrent)
			if err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			if pf.reader != nil && pf.reader.Buffered() > 0 {
				pos -= int64(pf.reader.Buffered())
			}
			return val.Int64Val(pos)
		}))

		FileType.Dict.Set(val.InternString("truncate"), val.NewBuiltinFuncVal("truncate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "truncate() missing self"))
				return val.NoneVal()
			}
			pf := (*pyFile)(val.AsPointer(args[0]))
			pf.mu.Lock()
			defer pf.mu.Unlock()
			if pf.isClosed {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			if err := pf.flushLocked(); err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			if pf.f == nil {
				ctx.Raise(val.NewException(val.OSErrorType, "file has no descriptor"))
				return val.NoneVal()
			}
			var size int64
			if len(args) > 1 && !args[1].IsNone() {
				if !args[1].IsInt64() {
					ctx.Raise(val.NewException(val.TypeErrorType, "truncate() argument must be an integer"))
					return val.NoneVal()
				}
				size = args[1].AsInt64()
			} else {
				pos, err := pf.f.Seek(0, io.SeekCurrent)
				if err != nil {
					ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
					return val.NoneVal()
				}
				if pf.reader != nil && pf.reader.Buffered() > 0 {
					pos -= int64(pf.reader.Buffered())
				}
				size = pos
			}
			if err := pf.f.Truncate(size); err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			if pf.reader != nil {
				pf.reader.Reset(pf.f)
			}
			return val.Int64Val(size)
		}))
		FileType.Dict.Set(val.InternString("seekable"), val.NewBuiltinFuncVal("seekable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) == 0 || args[0].HeaderPtr() == nil {
				return val.BoolVal(false)
			}
			pf := (*pyFile)(val.AsPointer(args[0]))
			return val.BoolVal(pyFileSeekable(pf))
		}))
		FileType.Dict.Set(val.InternString("readable"), val.NewBuiltinFuncVal("readable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.BoolVal(true)
		}))
		FileType.Dict.Set(val.InternString("writable"), val.NewBuiltinFuncVal("writable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.BoolVal(true)
		}))

		FileType.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "write() takes exactly one argument"))
				return val.NoneVal()
			}
			pf := (*pyFile)(val.AsPointer(args[0]))
			isMT := val.IsMultiThreaded()
			if isMT {
				pf.mu.Lock()
			}
			if pf.isClosed {
				if isMT {
					pf.mu.Unlock()
				}
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			oldLen := len(pf.writeBuf)
			if pf.binary {
				switch {
				case args[1].IsBytes():
					pf.writeBuf = append(pf.writeBuf, args[1].AsBytes().Data...)
				case args[1].IsByteArray():
					pf.writeBuf = append(pf.writeBuf, args[1].AsByteArray().Data...)
				case args[1].IsMemoryView():
					pf.writeBuf = append(pf.writeBuf, args[1].AsMemoryView().Buf...)
				default:
					if isMT {
						pf.mu.Unlock()
					}
					ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required, not 'str'"))
					return val.NoneVal()
				}
			} else {
				v := args[1]
				if !v.IsAnyString() {
					if isMT {
						pf.mu.Unlock()
					}
					ctx.Raise(val.NewException(val.TypeErrorType, "write() argument must be str, not"+v.Type().Name))
					return val.NoneVal()
				}
				s := v.AsString()
				nrunes := countRunes(s)
				enc, errs := pyFileEncErrsOf(ctx, args[0], pf)
				payload, ok := encodePyTextBytes(ctx, s, enc, errs)
				if !ok {
					if isMT {
						pf.mu.Unlock()
					}
					return val.NoneVal()
				}
				if pf.newlineMode == fileNewlineNone || pf.newlineMode == fileNewlineLF {
					pf.writeBuf = append(pf.writeBuf, payload...)
				} else {
					pf.writeBuf = append(pf.writeBuf, translateFileNewlines(payload, pf.newlineMode)...)
				}
				var flushErr error
				if pf.unbuffered || len(pf.writeBuf) >= 32768 {
					flushErr = pf.flushLocked()
				}
				if isMT {
					pf.mu.Unlock()
				}
				if flushErr != nil {
					ctx.Raise(val.NewException(val.OSErrorType, flushErr.Error()))
					return val.NoneVal()
				}
				return val.Int64Val(nrunes)
			}
			written := len(pf.writeBuf) - oldLen
			var flushErr error
			if pf.unbuffered || len(pf.writeBuf) >= 32768 {
				flushErr = pf.flushLocked()
			}
			if isMT {
				pf.mu.Unlock()
			}
			if flushErr != nil {
				ctx.Raise(val.NewException(val.OSErrorType, flushErr.Error()))
				return val.NoneVal()
			}
			return val.Int64Val(int64(written))
		}))

		FileType.Dict.Set(val.InternString("flush"), val.NewBuiltinFuncVal("flush", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pf := (*pyFile)(val.AsPointer(args[0]))
			pf.mu.Lock()
			if pf.isClosed {
				pf.mu.Unlock()
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
			var flushErr error
			if pf.f != nil {
				flushErr = pf.flushLocked()
			}
			pf.mu.Unlock()
			if flushErr != nil {
				ctx.Raise(val.NewException(val.OSErrorType, flushErr.Error()))
				return val.NoneVal()
			}
			return val.NoneVal()
		}))

		FileType.Dict.Set(val.InternString("encoding"), val.NewPropertyVal(
			newIOFileTextAttrGetter("encoding", nameEncoding, true, "utf-8"),
			val.NoneVal(),
			val.NoneVal(),
		))
		FileType.Dict.Set(val.InternString("errors"), val.NewPropertyVal(
			newIOFileTextAttrGetter("errors", nameErrors, false, "strict"),
			val.NoneVal(),
			val.NoneVal(),
		))
		FileType.Dict.Set(val.InternString("closed"), val.NewPropertyVal(
			val.NewBuiltinFuncVal("closed", ioClosedGetter),
			val.NoneVal(),
			val.NoneVal(),
		))
		FileType.Dict.Set(val.InternString("mode"), val.NewStringVal("r"))
		FileType.Dict.Set(val.InternString("name"), val.NewStringVal(""))
		FileType.Dict.Set(val.InternString("reconfigure"), val.NewBuiltinFuncVal("reconfigure", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "reconfigure() missing self"))
				return val.NoneVal()
			}
			inst := args[0].AsInstance()
			pf := (*pyFile)(val.AsPointer(args[0]))
			if v, ok := kwArg(args, kwnames, "encoding"); ok && !v.IsNone() {
				inst.SetAttr(nameEncoding, v)
				if v.IsAnyString() {
					pf.encName = v.AsString()
					if strings.EqualFold(pf.encName, "locale") {
						pf.encName = "utf-8"
					}
				}
			}
			if v, ok := kwArg(args, kwnames, "errors"); ok && !v.IsNone() {
				inst.SetAttr(nameErrors, v)
				if v.IsAnyString() {
					pf.errsName = v.AsString()
				}
			}
			return val.NoneVal()
		}))

		FileType.Dict.Set(val.InternString("isatty"), val.NewBuiltinFuncVal("isatty", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pf := (*pyFile)(val.AsPointer(args[0]))
			if pf.f == nil {
				return val.BoolVal(false)
			}
			info, err := pf.f.Stat()
			return val.BoolVal(err == nil && info.Mode()&os.ModeCharDevice != 0)
		}))
		FileType.Dict.Set(val.InternString("fileno"), val.NewBuiltinFuncVal("fileno", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pf := (*pyFile)(val.AsPointer(args[0]))
			if pf.f == nil {
				ctx.Raise(val.NewException(val.OSErrorType, "file has no descriptor"))
				return val.NoneVal()
			}
			if pf.synthFD > 0 {
				return val.Int64Val(int64(pf.synthFD))
			}
			return val.Int64Val(int64(pf.f.Fd()))
		}))
		FileType.Slots.TpIter = func(ctx *val.ExecContext, o val.Value) val.Value {
			return val.NewIterValWithNext(func() (val.Value, bool) {
				pf := (*pyFile)(val.AsPointer(o))
				pf.mu.Lock()
				defer pf.mu.Unlock()
				if pf.isClosed {
					return val.NoneVal(), false
				}
				line, err := pf.ensureReader().ReadBytes('\n')
				if err != nil && len(line) == 0 {
					return val.NoneVal(), false
				}
				if pf.binary {
					return val.NewBytesVal(line), true
				}
				v := pf.readResultValCtx(ctx, o, line)
				if ctx.HasException() {
					return val.NoneVal(), false
				}
				return v, true
			})
		}
		FileType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "__iter__() missing self"))
				return val.NoneVal()
			}
			return FileType.Slots.TpIter(ctx, args[0])
		}))
		FileType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pf := (*pyFile)(val.AsPointer(args[0]))
			pf.mu.Lock()
			var flushErr error
			if !pf.isClosed && pf.f != nil {
				flushErr = pf.flushLocked()
				if pf.pooledBuf != nil {
					fileBufferPool.Put(pf.pooledBuf)
					pf.pooledBuf = nil
					pf.writeBuf = nil
				}
				if pf.f != os.Stdin && pf.f != os.Stdout && pf.f != os.Stderr {
					if !pf.keepFD && pf.synthFD > 0 {
						fdMutex.Lock()
						if fdMap[pf.synthFD] == pf.f {
							delete(fdMap, pf.synthFD)
						}
						fdMutex.Unlock()
					}
					if !pf.keepFD {
						_ = pf.f.Close()
					}
					pf.isClosed = true
					pf.inst.SetAttr(nameClosed, val.BoolVal(true))
				}
			}
			pf.mu.Unlock()
			if flushErr != nil {
				ctx.Raise(val.NewException(val.OSErrorType, flushErr.Error()))
				return val.NoneVal()
			}
			return val.NoneVal()
		}))

		FileType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) == 0 {
				ctx.Raise(val.NewException(val.TypeErrorType, "TextIOWrapper() missing required argument 'buffer'"))
				return val.NoneVal()
			}
			bufVal := args[0]
			if bufVal.Type() == FileType {
				pf := (*pyFile)(val.AsPointer(bufVal))
				pf.binary = false
				pa := posArgs(args, kwnames)
				var encVal, errsVal val.Value
				var hasEnc, hasErrs bool
				if len(pa) > 1 {
					encVal, hasEnc = pa[1], true
				} else if v, ok := kwArg(args, kwnames, "encoding"); ok {
					encVal, hasEnc = v, true
				}
				if len(pa) > 2 {
					errsVal, hasErrs = pa[2], true
				} else if v, ok := kwArg(args, kwnames, "errors"); ok {
					errsVal, hasErrs = v, true
				}
				applyTextEncErrs(pf, encVal, hasEnc, errsVal, hasErrs)
				return bufVal
			}
			return bufVal
		}
	})
}

func getAttrOrNone(ctx *val.ExecContext, obj, name val.Value) (v val.Value, ok bool) {
	if obj.HeaderPtr() == nil {
		return val.NoneVal(), false
	}
	defer func() {
		if r := recover(); r != nil {
			v = val.NoneVal()
			ok = false
		}
	}()
	v = val.GetAttrCtx(ctx, obj, name)
	return v, true
}

// openFileBuiltinCtx opens a file and returns a Python File Value.
func openFileBuiltinCtx(ctx *val.ExecContext, file string, mode string) val.Value {
	return openFileBuiltinValCtx(ctx, val.NewStringVal(file), mode)
}

func openFileBuiltinValCtx(ctx *val.ExecContext, fileVal val.Value, mode string) val.Value {
	return openFileBuiltinValCtxEx(ctx, fileVal, mode, val.NoneVal(), false, val.NoneVal(), val.NoneVal(), false, val.NoneVal(), false, false)
}

func openFileBuiltinValCtxEx(ctx *val.ExecContext, fileVal val.Value, mode string, newlineVal val.Value, hasNewline bool, openerVal val.Value, encVal val.Value, hasEnc bool, errsVal val.Value, hasErrs bool, keepFD bool) val.Value {
	initIOTypes()
	if mode == "" {
		mode = "r"
	}
	var flag int
	binary := strings.Contains(mode, "b")
	if binary {
		if hasEnc && !encVal.IsNone() {
			ctx.Raise(val.NewException(val.ValueErrorType, "binary mode doesn't take an encoding argument"))
			return val.NoneVal()
		}
		if hasErrs && !errsVal.IsNone() {
			ctx.Raise(val.NewException(val.ValueErrorType, "binary mode doesn't take an errors argument"))
			return val.NoneVal()
		}
	}

	var f *os.File
	var err error
	synthFD := 0
	if fileVal.IsInt64() {
		fd := int(fileVal.AsInt64())
		fdMutex.Lock()
		existing, ok := fdMap[fd]
		fdMutex.Unlock()
		if ok {
			f = existing
			synthFD = fd
		} else {
			f, err = wrapUnownedFD(fd, fmt.Sprintf("<fdopen %d>", fd))
			if err != nil {
				return raiseOSError(ctx, err, "")
			}
		}
	} else {
		// The mode is parsed the way CPython parses it: the first letter
		// selects the access, and a '+' anywhere turns the file into one
		// that can be read and written.
		switch {
		case strings.Contains(mode, "w"):
			flag = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		case strings.Contains(mode, "a"):
			flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
		case strings.Contains(mode, "x"):
			flag = os.O_CREATE | os.O_EXCL | os.O_WRONLY
		default:
			flag = os.O_RDONLY
		}
		if strings.Contains(mode, "+") {
			flag &^= os.O_WRONLY | os.O_RDONLY
			flag |= os.O_RDWR
		}
		pathStr := fileVal.AsString()
		if !openerVal.IsNone() && openerVal.HeaderPtr() != nil {
			fdVal := ctx.Call(openerVal, []val.Value{val.NewStringVal(pathStr), val.Int64Val(int64(flag))}, nil)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if !fdVal.IsInt64() {
				ctx.Raise(val.NewTypeError("opener must return an integer file descriptor"))
				return val.NoneVal()
			}
			fd := int(fdVal.AsInt64())
			if fd < 0 {
				ctx.Raise(val.NewValueError("opener returned negative file descriptor"))
				return val.NoneVal()
			}
			fdMutex.Lock()
			existing, ok := fdMap[fd]
			fdMutex.Unlock()
			if ok {
				f = existing
				synthFD = fd
			} else {
				f = os.NewFile(uintptr(fd), pathStr)
			}
		} else {
			f, err = os.OpenFile(pathStr, flag, 0666)
			if err != nil {
				return raiseOSError(ctx, err, pathStr)
			}
			if fi, statErr := f.Stat(); statErr == nil && fi.IsDir() {
				_ = f.Close()
				return raiseOSError(ctx, syscall.EISDIR, pathStr)
			}
		}
	}

	var writeBuf []byte
	var pooledBuf *[]byte
	if strings.Contains(mode, "w") || strings.Contains(mode, "a") || strings.Contains(mode, "+") {
		pooledBuf = fileBufferPool.Get().(*[]byte)
		writeBuf = (*pooledBuf)[:0]
	}

	nlMode := fileNewlineNone
	if !binary {
		var ok bool
		nlMode, ok = parseNewlineMode(newlineVal, hasNewline)
		if !ok {
			nlText := ""
			if hasNewline && !newlineVal.IsNone() {
				nlText = newlineVal.AsString()
			}
			ctx.Raise(val.NewException(val.ValueErrorType, "illegal newline value: "+nlText))
			return val.NoneVal()
		}
	}

	pf := &pyFile{
		inst:        val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: FileType}, Shape: FileType.RootShape},
		f:           f,
		writeBuf:    writeBuf,
		binary:      binary,
		pooledBuf:   pooledBuf,
		newlineMode: nlMode,
		synthFD:     synthFD,
		keepFD:      keepFD,
	}
	pf.inst.SetAttr(nameMode, val.NewStringVal(mode))
	if fileVal.IsAnyString() {
		pf.inst.SetAttr(nameAttrName, fileVal)
	}
	if !binary && f != nil {
		bufPf := &pyFile{
			inst:     val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: FileType}, Shape: FileType.RootShape},
			f:        f,
			reader:   pf.reader,
			writeBuf: writeBuf,
			binary:   true,
			synthFD:  synthFD,
			keepFD:   keepFD,
		}
		bufPf.inst.SetAttr(nameMode, val.NewStringVal(mode+"b"))
		pf.inst.SetAttr(nameBuffer, val.ObjectVal(&bufPf.inst.Header))
		pf.inst.SetAttr(nameEncoding, val.NewStringVal("utf-8"))
		pf.inst.SetAttr(nameErrors, val.NewStringVal("strict"))
		applyTextEncErrs(pf, encVal, hasEnc, errsVal, hasErrs)
		if hasEnc && !encVal.IsNone() && encVal.IsAnyString() {
			encName := encVal.AsString()
			if strings.EqualFold(encName, "locale") {
				encName = "utf-8"
			}
			if _, derr := val.DecodeBytesWithErrors(nil, encName, "strict"); derr != nil && strings.HasPrefix(derr.Error(), "LookupError: ") {
				if synthFD > 0 {
					fdMutex.Lock()
					if fdMap[synthFD] == f {
						delete(fdMap, synthFD)
					}
					fdMutex.Unlock()
				}
				if f != nil && !keepFD {
					_ = f.Close()
				}
				ctx.Raise(val.NewException(val.LookupErrorType, strings.TrimPrefix(derr.Error(), "LookupError: ")))
				return val.NoneVal()
			}
		}
	}

	return val.ObjectVal(&pf.inst.Header)
}

// newStdStream wraps one of the process's standard streams as a text file.
func newStdStream(f *os.File, name string, writable bool) val.Value {
	initIOTypes()
	bufMode := "rb"
	mode := "r"
	if writable {
		bufMode = "wb"
		mode = "w"
	}
	bufPf := &pyFile{
		inst:       val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: FileType}, Shape: FileType.RootShape},
		f:          f,
		binary:     true,
		unbuffered: writable,
		name:       name,
	}
	bufVal := val.ObjectVal(&bufPf.inst.Header)
	bufPf.inst.SetAttr(nameAttrName, val.NewStringVal(name))
	bufPf.inst.SetAttr(nameMode, val.NewStringVal(bufMode))
	bufPf.inst.SetAttr(nameRaw, bufVal)

	pf := &pyFile{
		inst:       val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: FileType}, Shape: FileType.RootShape},
		f:          f,
		unbuffered: writable,
		name:       name,
		encName:    "utf-8",
		errsName:   "surrogateescape",
	}
	pf.inst.SetAttr(nameAttrName, val.NewStringVal(name))
	pf.inst.SetAttr(nameMode, val.NewStringVal(mode))
	pf.inst.SetAttr(nameEncoding, val.NewStringVal("utf-8"))
	pf.inst.SetAttr(nameErrors, val.NewStringVal("surrogateescape"))
	pf.inst.SetAttr(nameBuffer, bufVal)
	return val.ObjectVal(&pf.inst.Header)
}

func (e *Engine) createIOModule() val.Value {
	initIOTypes()
	ioModVal := val.NewModuleVal("io", "")
	ioMod := ioModVal.AsModule()

	ioMod.Dict.Set(val.InternString("BytesIO"), val.TypeVal(BytesIOType))
	ioMod.Dict.Set(val.InternString("StringIO"), val.TypeVal(StringIOType))

	initIOTypes()
	ioMod.Dict.Set(val.InternString("TextIOWrapper"), val.TypeVal(FileType))
	ioMod.Dict.Set(val.InternString("BufferedReader"), val.TypeVal(FileType))
	ioMod.Dict.Set(val.InternString("BufferedWriter"), val.TypeVal(FileType))
	ioMod.Dict.Set(val.InternString("BufferedRandom"), val.TypeVal(FileType))
	ioMod.Dict.Set(val.InternString("FileIO"), val.TypeVal(FileType))
	ioBaseType := val.MustNewType("IOBase", []*val.PyType{val.ObjectType}, nil)
	ioBaseType.Dict.Set(val.InternString("closed"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("closed", ioClosedGetter),
		val.NoneVal(),
		val.NoneVal(),
	))
	ioBaseType.Dict.Set(val.InternString("__enter__"), val.NewBuiltinFuncVal("__enter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			return args[0]
		}
		return val.NoneVal()
	}))
	ioBaseType.Dict.Set(val.InternString("__exit__"), val.NewBuiltinFuncVal("__exit__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if closeFn, _, ok := args[0].Type().LookupMRO(nameClose); ok {
				return ctx.Invoke1(closeFn, args[0])
			}
		}
		return val.NoneVal()
	}))
	ioBaseType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 && args[0].IsInstance() {
			args[0].AsInstance().SetAttr(nameClosed, val.BoolVal(true))
		}
		return val.NoneVal()
	}))

	ioBaseType.Dict.Set(val.InternString("flush"), val.NewBuiltinFuncVal("flush", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	ioBaseType.Dict.Set(val.InternString("seek"), val.NewBuiltinFuncVal("seek", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		ctx.Raise(val.NewException(ioUnsupportedOperationType, "seek"))
		return val.NoneVal()
	}))
	ioBaseType.Dict.Set(val.InternString("tell"), val.NewBuiltinFuncVal("tell", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor 'tell' of 'IOBase' object needs an argument"))
			return val.NoneVal()
		}
		if seekFn, _, ok := args[0].Type().LookupMRO(nameSeek); ok {
			return ctx.Invoke3(seekFn, args[0], val.Int64Val(0), val.Int64Val(1))
		}
		ctx.Raise(val.NewException(ioUnsupportedOperationType, "seek"))
		return val.NoneVal()
	}))
	ioBaseType.Dict.Set(val.InternString("seekable"), val.NewBuiltinFuncVal("seekable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(false)
	}))
	ioBaseType.Dict.Set(val.InternString("readable"), val.NewBuiltinFuncVal("readable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(false)
	}))
	ioBaseType.Dict.Set(val.InternString("writable"), val.NewBuiltinFuncVal("writable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(false)
	}))
	ioBaseType.Dict.Set(val.InternString("_checkClosed"), val.NewBuiltinFuncVal("_checkClosed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			clVal := val.GetAttrCtx(ctx, args[0], nameClosed)
			if clVal.IsTruthy() {
				ctx.Raise(val.NewException(val.ValueErrorType, "I/O operation on closed file."))
				return val.NoneVal()
			}
		}
		return val.NoneVal()
	}))
	ioBaseType.Dict.Set(val.InternString("_checkReadable"), val.NewBuiltinFuncVal("_checkReadable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if fn, _, ok := args[0].Type().LookupMRO(nameReadable); ok {
				res := ctx.Invoke1(fn, args[0])
				if !res.IsTruthy() {
					ctx.Raise(val.NewException(val.OSErrorType, "File or stream is not readable."))
					return val.NoneVal()
				}
			}
		}
		return val.NoneVal()
	}))
	ioBaseType.Dict.Set(val.InternString("_checkWritable"), val.NewBuiltinFuncVal("_checkWritable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if fn, _, ok := args[0].Type().LookupMRO(nameWritable); ok {
				res := ctx.Invoke1(fn, args[0])
				if !res.IsTruthy() {
					ctx.Raise(val.NewException(val.OSErrorType, "File or stream is not writable."))
					return val.NoneVal()
				}
			}
		}
		return val.NoneVal()
	}))
	ioBaseType.Dict.Set(val.InternString("_checkSeekable"), val.NewBuiltinFuncVal("_checkSeekable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if fn, _, ok := args[0].Type().LookupMRO(nameSeekable); ok {
				res := ctx.Invoke1(fn, args[0])
				if !res.IsTruthy() {
					ctx.Raise(val.NewException(val.OSErrorType, "File or stream is not seekable."))
					return val.NoneVal()
				}
			}
		}
		return val.NoneVal()
	}))
	ioBaseReadlineFn := val.NewBuiltinFuncVal("readline", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "readline() missing self"))
			return val.NoneVal()
		}
		return ioBaseReadline(ctx, args[0], parseReadSize(args, 1))
	})
	ioBaseType.Dict.Set(val.InternString("readline"), ioBaseReadlineFn)
	ioBaseType.Dict.Set(val.InternString("readlines"), val.NewBuiltinFuncVal("readlines", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "readlines() missing self"))
			return val.NoneVal()
		}
		hint := parseReadSize(args, 1)
		var lines []val.Value
		var total int
		readlineFn, _, hasReadline := args[0].Type().LookupMRO(nameReadline)
		for {
			var line val.Value
			if hasReadline {
				line = ctx.Invoke1(readlineFn, args[0])
			} else {
				line = ioBaseReadline(ctx, args[0], -1)
			}
			if ctx.HasException() {
				return val.NoneVal()
			}
			if line.IsBytes() && len(line.AsBytes().Data) == 0 {
				break
			}
			if line.IsAnyString() && len(line.AsString()) == 0 {
				break
			}
			if line.IsNone() {
				break
			}
			lines = append(lines, line)
			if line.IsBytes() {
				total += len(line.AsBytes().Data)
			} else if line.IsAnyString() {
				total += len(line.AsString())
			}
			if hint > 0 && total >= hint {
				break
			}
		}
		return val.NewListVal(lines...)
	}))
	ioBaseIterNext := func(ctx *val.ExecContext, self val.Value) (val.Value, bool) {
		readlineFn, _, hasReadline := self.Type().LookupMRO(nameReadline)
		var line val.Value
		if hasReadline {
			line = ctx.Invoke1(readlineFn, self)
		} else {
			line = ioBaseReadline(ctx, self, -1)
		}
		if ctx.HasException() {
			return val.NoneVal(), false
		}
		if line.IsBytes() && len(line.AsBytes().Data) == 0 {
			return val.NoneVal(), false
		}
		if line.IsAnyString() && len(line.AsString()) == 0 {
			return val.NoneVal(), false
		}
		if line.IsNone() {
			return val.NoneVal(), false
		}
		return line, true
	}
	ioBaseType.Slots.TpIter = func(ctx *val.ExecContext, o val.Value) val.Value {
		return o
	}
	ioBaseType.Slots.TpIterNext = func(ctx *val.ExecContext, o val.Value) (val.Value, val.IterStatus) {
		v, ok := ioBaseIterNext(ctx, o)
		if !ok {
			if ctx.HasException() {
				return val.NoneVal(), val.IterError
			}
			return val.NoneVal(), val.IterExhausted
		}
		return v, val.IterYielded
	}
	ioBaseType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "__iter__() missing self"))
			return val.NoneVal()
		}
		return args[0]
	}))
	ioBaseType.Dict.Set(val.InternString("__next__"), val.NewBuiltinFuncVal("__next__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "__next__() missing self"))
			return val.NoneVal()
		}
		v, ok := ioBaseIterNext(ctx, args[0])
		if !ok {
			if !ctx.HasException() {
				ctx.Raise(val.NewException(val.StopIterationType, ""))
			}
			return val.NoneVal()
		}
		return v
	}))

	invokeIOSeek := func(ctx *val.ExecContext, rawVal val.Value, args []val.Value) val.Value {
		seekFn, needsSelf := ioLookupRaw(ctx, rawVal, nameSeek)
		if seekFn.HeaderPtr() == nil {
			ctx.Raise(val.NewException(ioUnsupportedOperationType, "seek"))
			return val.NoneVal()
		}
		var callArgs []val.Value
		if len(args) > 1 {
			callArgs = args[1:]
		}
		if needsSelf {
			if descrGet := seekFn.Type().Slots.TpDescrGet; descrGet != nil {
				bound := descrGet(ctx, seekFn, rawVal, rawVal.Type())
				return ioInvokeRaw(ctx, rawVal, bound, false, callArgs...)
			}
			return ioInvokeRaw(ctx, rawVal, seekFn, true, callArgs...)
		}
		return ioInvokeRaw(ctx, rawVal, seekFn, false, callArgs...)
	}

	invokeIOTell := func(ctx *val.ExecContext, rawVal val.Value) val.Value {
		tellFn, needsSelf := ioLookupRaw(ctx, rawVal, nameTell)
		if tellFn.HeaderPtr() == nil {
			ctx.Raise(val.NewException(ioUnsupportedOperationType, "tell"))
			return val.NoneVal()
		}
		if needsSelf {
			if descrGet := tellFn.Type().Slots.TpDescrGet; descrGet != nil {
				bound := descrGet(ctx, tellFn, rawVal, rawVal.Type())
				return ioInvokeRaw(ctx, rawVal, bound, false)
			}
			return ioInvokeRaw(ctx, rawVal, tellFn, true)
		}
		return ioInvokeRaw(ctx, rawVal, tellFn, false)
	}

	rawIOBaseType := val.MustNewType("RawIOBase", []*val.PyType{ioBaseType}, nil)
	bufferedIOBaseType := val.MustNewType("BufferedIOBase", []*val.PyType{ioBaseType}, nil)
	textIOBaseType := val.MustNewType("TextIOBase", []*val.PyType{ioBaseType}, nil)
	// RawIOBase, BufferedIOBase, and TextIOBase inherit readline, readlines,
	// __iter__, and __next__ from ioBaseType so subclass readline() overrides
	// (such as TextIOWrapper.readline) are honored via MRO dispatch.
	for _, baseTp := range []*val.PyType{rawIOBaseType, bufferedIOBaseType, textIOBaseType} {
		baseTp.Slots.TpIter = ioBaseType.Slots.TpIter
		baseTp.Slots.TpIterNext = ioBaseType.Slots.TpIterNext
	}
	rawIOBaseType.Dict.Set(val.InternString("readall"), val.NewBuiltinFuncVal("readall", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "readall() missing self"))
			return val.NoneVal()
		}
		self := args[0]
		readFn, _, ok := self.Type().LookupMRO(val.InternString("read"))
		if !ok {
			ctx.Raise(val.NewException(val.AttributeErrorType, "object has no read"))
			return val.NoneVal()
		}
		var out []byte
		for {
			chunk := ctx.Invoke2(readFn, self, val.Int64Val(8192))
			if ctx.HasException() {
				return val.NoneVal()
			}
			if chunk.IsNone() {
				if len(out) == 0 {
					return val.NoneVal()
				}
				break
			}
			var b []byte
			if chunk.IsBytes() {
				b = chunk.AsBytes().Data
			} else if chunk.Kind() == val.KindByteArray {
				b = chunk.AsByteArray().Data
			}
			if len(b) == 0 {
				break
			}
			out = append(out, b...)
		}
		return val.NewBytesVal(out)
	}))
	rawIOBaseType.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "read() missing self"))
			return val.NoneVal()
		}
		self := args[0]
		size := parseReadSize(args, 1)
		if size < 0 {
			if fn, _, ok := self.Type().LookupMRO(val.InternString("readall")); ok {
				return ctx.Invoke1(fn, self)
			}
			return val.NewBytesVal(nil)
		}
		if size == 0 {
			return val.NewBytesVal(nil)
		}
		ba := val.NewByteArrayVal(make([]byte, size))
		if fn, _, ok := self.Type().LookupMRO(val.InternString("readinto")); ok {
			nVal := ctx.Invoke2(fn, self, ba)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if nVal.IsNone() {
				return val.NoneVal()
			}
			n := int(nVal.AsInt64())
			if n <= 0 {
				return val.NewBytesVal(nil)
			}
			data := ba.AsByteArray().Data
			if n > len(data) {
				n = len(data)
			}
			res := make([]byte, n)
			copy(res, data[:n])
			return val.NewBytesVal(res)
		}
		ctx.Raise(val.NewException(val.NotImplementedErrorType, "readinto"))
		return val.NoneVal()
	}))
	bufferedIOBaseType.Dict.Set(val.InternString("read1"), val.NewBuiltinFuncVal("read1", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "read1() missing self"))
			return val.NoneVal()
		}
		size := parseReadSize(args, 1)
		if readFn, _, ok := args[0].Type().LookupMRO(val.InternString("read")); ok {
			if size >= 0 {
				return ctx.Invoke2(readFn, args[0], val.Int64Val(int64(size)))
			}
			return ctx.Invoke1(readFn, args[0])
		}
		ctx.Raise(val.NewException(val.AttributeErrorType, "object has no read"))
		return val.NoneVal()
	}))
	bufferedIOBaseType.Dict.Set(val.InternString("peek"), val.NewBuiltinFuncVal("peek", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "peek() missing self"))
			return val.NoneVal()
		}
		size := parseReadSize(args, 1)
		if readFn, _, ok := args[0].Type().LookupMRO(val.InternString("read")); ok {
			var n int64 = 8192
			if size >= 0 {
				n = int64(size)
				if n == 0 {
					return val.NewBytesVal(nil)
				}
			}
			return ctx.Invoke2(readFn, args[0], val.Int64Val(n))
		}
		return val.NewBytesVal(nil)
	}))

	// BufferedReader
	bufferedReaderType := val.MustNewType("BufferedReader", []*val.PyType{bufferedIOBaseType}, nil)
	bufferedReaderType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "BufferedReader() missing required argument 'raw'"))
			return val.NoneVal()
		}
		inst := val.NewInstanceOfType(bufferedReaderType)
		inst.AsInstance().SetAttr(nameRaw, args[0])
		inst.AsInstance().SetAttr(bufferedPeekKey(), val.NewBytesVal(nil))
		return inst
	}
	bufferedReaderType.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "read() missing self"))
			return val.NoneVal()
		}
		self := args[0]
		rawVal, _ := self.AsInstance().GetAttr(nameRaw)
		size := parseReadSize(args, 1)
		peeked := bufferedGetPeek(self)
		if size == 0 {
			return val.NewBytesVal(nil)
		}
		if size < 0 {
			// All: peeked + rest of raw.
			rest := bufferedReadFromRaw(ctx, rawVal, -1)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if len(peeked) == 0 {
				return rest
			}
			if !rest.IsBytes() {
				return rest
			}
			out := make([]byte, 0, len(peeked)+len(rest.AsBytes().Data))
			out = append(out, peeked...)
			out = append(out, rest.AsBytes().Data...)
			bufferedClearPeek(self)
			return val.NewBytesVal(out)
		}
		// Sized: drain peeked first.
		if len(peeked) >= size {
			out := make([]byte, size)
			copy(out, peeked[:size])
			bufferedSetPeek(self, peeked[size:])
			return val.NewBytesVal(out)
		}
		need := size - len(peeked)
		chunk := bufferedReadFromRaw(ctx, rawVal, need)
		if ctx.HasException() {
			return val.NoneVal()
		}
		var chunkBytes []byte
		if chunk.IsBytes() {
			chunkBytes = chunk.AsBytes().Data
		}
		out := make([]byte, 0, len(peeked)+len(chunkBytes))
		out = append(out, peeked...)
		out = append(out, chunkBytes...)
		bufferedClearPeek(self)
		return val.NewBytesVal(out)
	}))
	bufferedReaderType.Dict.Set(val.InternString("readline"), val.NewBuiltinFuncVal("readline", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "readline() missing self"))
			return val.NoneVal()
		}
		self := args[0]
		rawVal, _ := self.AsInstance().GetAttr(nameRaw)
		limit := parseReadSize(args, 1)
		if limit == 0 {
			return val.NewBytesVal(nil)
		}
		peeked := bufferedGetPeek(self)
		if nl := bytes.IndexByte(peeked, '\n'); nl >= 0 {
			end := nl + 1
			if limit >= 0 && end > limit {
				end = limit
			}
			out := make([]byte, end)
			copy(out, peeked[:end])
			bufferedSetPeek(self, peeked[end:])
			return val.NewBytesVal(out)
		}
		if limit >= 0 && len(peeked) >= limit {
			out := make([]byte, limit)
			copy(out, peeked[:limit])
			bufferedSetPeek(self, peeked[limit:])
			return val.NewBytesVal(out)
		}
		var line []byte
		line = append(line, peeked...)
		bufferedClearPeek(self)
		// Prefer raw.readline when available (handles BytesIO efficiently).
		if readlineFn, needsSelf := ioLookupRaw(ctx, rawVal, nameReadline); readlineFn.HeaderPtr() != nil {
			// Drain remaining limit via raw.readline in chunks.
			for {
				want := -1
				if limit >= 0 {
					want = limit - len(line)
					if want <= 0 {
						break
					}
				}
				var res val.Value
				if want >= 0 {
					res = ioInvokeRaw(ctx, rawVal, readlineFn, needsSelf, val.Int64Val(int64(want)))
				} else {
					res = ioInvokeRaw(ctx, rawVal, readlineFn, needsSelf)
				}
				if ctx.HasException() {
					return val.NoneVal()
				}
				if !res.IsBytes() || len(res.AsBytes().Data) == 0 {
					break
				}
				line = append(line, res.AsBytes().Data...)
				if bytes.IndexByte(res.AsBytes().Data, '\n') >= 0 {
					break
				}
				if limit >= 0 && len(line) >= limit {
					break
				}
				// If raw returned without newline but no more data, stop.
				if len(res.AsBytes().Data) == 0 {
					break
				}
			}
			return val.NewBytesVal(line)
		}
		// Fallback: readinto(1) or read(1) loop.
		readintoFn, readintoSelf := ioLookupRaw(ctx, rawVal, nameReadinto)
		readFn, readSelf := ioLookupRaw(ctx, rawVal, val.InternString("read"))
		hasReadinto := readintoFn.HeaderPtr() != nil
		hasRead := readFn.HeaderPtr() != nil
		for limit < 0 || len(line) < limit {
			var b byte
			var ok bool
			switch {
			case hasReadinto:
				one := val.NewByteArrayVal(make([]byte, 1))
				nVal := ioInvokeRaw(ctx, rawVal, readintoFn, readintoSelf, one)
				if ctx.HasException() {
					return val.NoneVal()
				}
				if nVal.IsNone() || nVal.AsInt64() == 0 {
					ok = false
					break
				}
				b = one.AsByteArray().Data[0]
				ok = true
			case hasRead:
				res := ioInvokeRaw(ctx, rawVal, readFn, readSelf, val.Int64Val(1))
				if ctx.HasException() {
					return val.NoneVal()
				}
				if !res.IsBytes() || len(res.AsBytes().Data) == 0 {
					ok = false
					break
				}
				b = res.AsBytes().Data[0]
				ok = true
			default:
				ctx.Raise(val.NewException(val.AttributeErrorType, "raw object has no read or readinto"))
				return val.NoneVal()
			}
			if !ok {
				break
			}
			line = append(line, b)
			if b == '\n' {
				break
			}
		}
		return val.NewBytesVal(line)
	}))
	bufferedReaderType.Dict.Set(val.InternString("readinto"), val.NewBuiltinFuncVal("readinto", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "readinto() takes 1 argument"))
			return val.NoneVal()
		}
		self := args[0]
		rawVal, _ := self.AsInstance().GetAttr(nameRaw)
		dst, _, ok := writableBufferSlice(args[1])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "readinto() argument must be read-write bytes-like object, not "+readintoTypeName(args[1])))
			return val.NoneVal()
		}
		if len(dst) == 0 {
			return val.Int64Val(0)
		}
		peeked := bufferedGetPeek(self)
		n := copy(dst, peeked)
		if n < len(dst) {
			// Read remainder directly into dst[n:].
			if readintoFn, needsSelf := ioLookupRaw(ctx, rawVal, nameReadinto); readintoFn.HeaderPtr() != nil {
				// Invoke raw readinto on a temporary then copy (avoid aliasing).
				tmp := val.NewByteArrayVal(make([]byte, len(dst)-n))
				nVal := ioInvokeRaw(ctx, rawVal, readintoFn, needsSelf, tmp)
				if ctx.HasException() {
					// Preserve peeked consumption.
					bufferedSetPeek(self, peeked[n:])
					return val.NoneVal()
				}
				var m int
				if !nVal.IsNone() {
					m = int(nVal.AsInt64())
					if m > 0 {
						copy(dst[n:], tmp.AsByteArray().Data[:m])
					}
				}
				n += max(m, 0)
			} else if readFn, needsSelf := ioLookupRaw(ctx, rawVal, val.InternString("read")); readFn.HeaderPtr() != nil {
				res := ioInvokeRaw(ctx, rawVal, readFn, needsSelf, val.Int64Val(int64(len(dst)-n)))
				if ctx.HasException() {
					bufferedSetPeek(self, peeked[n:])
					return val.NoneVal()
				}
				if res.IsBytes() && len(res.AsBytes().Data) > 0 {
					m := copy(dst[n:], res.AsBytes().Data)
					n += m
				}
			} else {
				ctx.Raise(val.NewException(val.AttributeErrorType, "raw object has no readinto"))
				return val.NoneVal()
			}
		}
		if n >= len(peeked) {
			bufferedClearPeek(self)
		} else {
			bufferedSetPeek(self, peeked[n:])
		}
		return val.Int64Val(int64(n))
	}))
	bufferedReaderType.Dict.Set(val.InternString("read1"), val.NewBuiltinFuncVal("read1", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "read1() missing self"))
			return val.NoneVal()
		}
		self := args[0]
		rawVal, _ := self.AsInstance().GetAttr(nameRaw)
		size := parseReadSize(args, 1)
		peeked := bufferedGetPeek(self)
		if size == 0 {
			return val.NewBytesVal(nil)
		}
		if len(peeked) > 0 {
			if size < 0 || len(peeked) <= size {
				bufferedClearPeek(self)
				out := make([]byte, len(peeked))
				copy(out, peeked)
				return val.NewBytesVal(out)
			}
			out := make([]byte, size)
			copy(out, peeked[:size])
			bufferedSetPeek(self, peeked[size:])
			return val.NewBytesVal(out)
		}
		// Single underlying call.
		if readintoFn, needsSelf := ioLookupRaw(ctx, rawVal, nameReadinto); readintoFn.HeaderPtr() != nil {
			want := size
			if want < 0 {
				want = 8192
			}
			if want == 0 {
				return val.NewBytesVal(nil)
			}
			buf := val.NewByteArrayVal(make([]byte, want))
			nVal := ioInvokeRaw(ctx, rawVal, readintoFn, needsSelf, buf)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if nVal.IsNone() {
				return val.NewBytesVal(nil)
			}
			n := int(nVal.AsInt64())
			if n <= 0 {
				return val.NewBytesVal(nil)
			}
			return val.NewBytesVal(buf.AsByteArray().Data[:n])
		}
		if readFn, needsSelf := ioLookupRaw(ctx, rawVal, val.InternString("read")); readFn.HeaderPtr() != nil {
			if size >= 0 {
				return ioInvokeRaw(ctx, rawVal, readFn, needsSelf, val.Int64Val(int64(size)))
			}
			return ioInvokeRaw(ctx, rawVal, readFn, needsSelf)
		}
		ctx.Raise(val.NewException(val.AttributeErrorType, "raw object has no read or readinto"))
		return val.NoneVal()
	}))
	bufferedReaderType.Dict.Set(val.InternString("peek"), val.NewBuiltinFuncVal("peek", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "peek() missing self"))
			return val.NoneVal()
		}
		self := args[0]
		rawVal, _ := self.AsInstance().GetAttr(nameRaw)
		size := parseReadSize(args, 1)
		peeked := bufferedGetPeek(self)
		if len(peeked) > 0 {
			out := make([]byte, len(peeked))
			copy(out, peeked)
			return val.NewBytesVal(out)
		}
		if size == 0 {
			return val.NewBytesVal(nil)
		}
		want := max(8192, size)
		chunk := bufferedReadFromRaw(ctx, rawVal, want)
		if ctx.HasException() {
			return val.NoneVal()
		}
		if !chunk.IsBytes() || len(chunk.AsBytes().Data) == 0 {
			return val.NewBytesVal(nil)
		}
		bufferedSetPeek(self, chunk.AsBytes().Data)
		out := make([]byte, len(chunk.AsBytes().Data))
		copy(out, chunk.AsBytes().Data)
		return val.NewBytesVal(out)
	}))
	bufferedReaderType.Dict.Set(val.InternString("readlines"), val.NewBuiltinFuncVal("readlines", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "readlines() missing self"))
			return val.NoneVal()
		}
		hint := parseReadSize(args, 1)
		readlineFn, _, _ := args[0].Type().LookupMRO(nameReadline)
		var lines []val.Value
		var total int
		for {
			line := ctx.Invoke1(readlineFn, args[0])
			if ctx.HasException() {
				return val.NoneVal()
			}
			if !line.IsBytes() || len(line.AsBytes().Data) == 0 {
				break
			}
			total += len(line.AsBytes().Data)
			lines = append(lines, line)
			if hint > 0 && total >= hint {
				break
			}
		}
		return val.NewListVal(lines...)
	}))
	bufferedReaderType.Slots.TpIter = func(ctx *val.ExecContext, o val.Value) val.Value {
		return val.NewIterValWithNext(func() (val.Value, bool) {
			readlineFn, _, hasReadline := o.Type().LookupMRO(nameReadline)
			if !hasReadline {
				return val.NoneVal(), false
			}
			line := ctx.Invoke1(readlineFn, o)
			if ctx.HasException() {
				return val.NoneVal(), false
			}
			if !line.IsBytes() || len(line.AsBytes().Data) == 0 {
				return val.NoneVal(), false
			}
			return line, true
		})
	}
	bufferedReaderType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "__iter__() missing self"))
			return val.NoneVal()
		}
		return bufferedReaderType.Slots.TpIter(ctx, args[0])
	}))
	bufferedReaderType.Dict.Set(val.InternString("__next__"), val.NewBuiltinFuncVal("__next__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "__next__() missing self"))
			return val.NoneVal()
		}
		readlineFn, _, hasReadline := args[0].Type().LookupMRO(nameReadline)
		if !hasReadline {
			ctx.Raise(val.NewException(val.TypeErrorType, "object is not iterable"))
			return val.NoneVal()
		}
		line := ctx.Invoke1(readlineFn, args[0])
		if ctx.HasException() {
			return val.NoneVal()
		}
		if !line.IsBytes() || len(line.AsBytes().Data) == 0 {
			ctx.Raise(val.NewException(val.StopIterationType, ""))
			return val.NoneVal()
		}
		return line
	}))
	bufferedReaderType.Dict.Set(val.InternString("flush"), val.NewBuiltinFuncVal("flush", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if rawVal, ok := args[0].AsInstance().GetAttr(nameRaw); ok {
				if fn, needsSelf := ioLookupRaw(ctx, rawVal, nameFlush); fn.HeaderPtr() != nil {
					return ioInvokeRaw(ctx, rawVal, fn, needsSelf)
				}
			}
		}
		return val.NoneVal()
	}))
	bufferedReaderType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if rawVal, ok := args[0].AsInstance().GetAttr(nameRaw); ok {
				if fn, needsSelf := ioLookupRaw(ctx, rawVal, nameClose); fn.HeaderPtr() != nil {
					return ioInvokeRaw(ctx, rawVal, fn, needsSelf)
				}
			}
		}
		return val.NoneVal()
	}))
	bufferedReaderType.Dict.Set(val.InternString("fileno"), val.NewBuiltinFuncVal("fileno", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if rawVal, ok := args[0].AsInstance().GetAttr(nameRaw); ok {
				if fn, needsSelf := ioLookupRaw(ctx, rawVal, nameFileno); fn.HeaderPtr() != nil {
					return ioInvokeRaw(ctx, rawVal, fn, needsSelf)
				}
			}
		}
		ctx.Raise(val.NewException(ioUnsupportedOperationType, "fileno"))
		return val.NoneVal()
	}))
	bufferedReaderType.Dict.Set(val.InternString("readable"), val.NewBuiltinFuncVal("readable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(true)
	}))
	bufferedReaderType.Dict.Set(val.InternString("writable"), val.NewBuiltinFuncVal("writable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(false)
	}))
	bufferedReaderType.Dict.Set(val.InternString("seekable"), val.NewBuiltinFuncVal("seekable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			return val.BoolVal(false)
		}
		if rawVal, ok := args[0].AsInstance().GetAttr(nameRaw); ok && rawVal.HeaderPtr() != nil {
			if fn, needsSelf := ioLookupRaw(ctx, rawVal, nameSeekable); fn.HeaderPtr() != nil {
				res := ioInvokeRaw(ctx, rawVal, fn, needsSelf)
				if ctx.HasException() {
					ctx.ClearException()
					return val.BoolVal(false)
				}
				return val.BoolVal(res.IsTruthy())
			}
		}
		return val.BoolVal(false)
	}))
	bufferedReaderType.Dict.Set(val.InternString("closed"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("closed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 0 {
				if rawVal, ok := args[0].AsInstance().GetAttr(nameRaw); ok {
					return val.GetAttrCtx(ctx, rawVal, nameClosed)
				}
			}
			return val.BoolVal(false)
		}),
		val.NoneVal(),
		val.NoneVal(),
	))
	bufferedReaderType.Dict.Set(val.InternString("seek"), val.NewBuiltinFuncVal("seek", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "seek() missing self"))
			return val.NoneVal()
		}
		rawVal, _ := args[0].AsInstance().GetAttr(nameRaw)
		res := invokeIOSeek(ctx, rawVal, args)
		if !ctx.HasException() {
			bufferedClearPeek(args[0])
		}
		return res
	}))
	bufferedReaderType.Dict.Set(val.InternString("tell"), val.NewBuiltinFuncVal("tell", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "tell() missing self"))
			return val.NoneVal()
		}
		rawVal, _ := args[0].AsInstance().GetAttr(nameRaw)
		res := invokeIOTell(ctx, rawVal)
		if ctx.HasException() {
			return val.NoneVal()
		}
		if res.IsInt64() {
			if peeked := bufferedGetPeek(args[0]); len(peeked) > 0 {
				return val.Int64Val(res.AsInt64() - int64(len(peeked)))
			}
		}
		return res
	}))

	// BufferedWriter
	bufferedWriterType := val.MustNewType("BufferedWriter", []*val.PyType{bufferedIOBaseType}, nil)
	bufferedWriterType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "BufferedWriter() missing required argument 'raw'"))
			return val.NoneVal()
		}
		inst := val.NewInstanceOfType(bufferedWriterType)
		inst.AsInstance().SetAttr(nameRaw, args[0])
		return inst
	}
	bufferedWriterType.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "write() takes 1 argument"))
			return val.NoneVal()
		}
		rawVal, _ := args[0].AsInstance().GetAttr(nameRaw)
		if fn, needsSelf := ioLookupRaw(ctx, rawVal, nameWrite); fn.HeaderPtr() != nil {
			return ioInvokeRaw(ctx, rawVal, fn, needsSelf, args[1])
		}
		ctx.Raise(val.NewException(val.AttributeErrorType, "raw object has no write"))
		return val.NoneVal()
	}))
	bufferedWriterType.Dict.Set(val.InternString("flush"), val.NewBuiltinFuncVal("flush", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if rawVal, ok := args[0].AsInstance().GetAttr(nameRaw); ok {
				if fn, needsSelf := ioLookupRaw(ctx, rawVal, nameFlush); fn.HeaderPtr() != nil {
					return ioInvokeRaw(ctx, rawVal, fn, needsSelf)
				}
			}
		}
		return val.NoneVal()
	}))
	bufferedWriterType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if rawVal, ok := args[0].AsInstance().GetAttr(nameRaw); ok {
				if fn, needsSelf := ioLookupRaw(ctx, rawVal, nameClose); fn.HeaderPtr() != nil {
					return ioInvokeRaw(ctx, rawVal, fn, needsSelf)
				}
			}
		}
		return val.NoneVal()
	}))
	bufferedWriterType.Dict.Set(val.InternString("fileno"), val.NewBuiltinFuncVal("fileno", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if rawVal, ok := args[0].AsInstance().GetAttr(nameRaw); ok {
				if fn, needsSelf := ioLookupRaw(ctx, rawVal, nameFileno); fn.HeaderPtr() != nil {
					return ioInvokeRaw(ctx, rawVal, fn, needsSelf)
				}
			}
		}
		ctx.Raise(val.NewException(ioUnsupportedOperationType, "fileno"))
		return val.NoneVal()
	}))
	bufferedWriterType.Dict.Set(val.InternString("readable"), val.NewBuiltinFuncVal("readable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(false)
	}))
	bufferedWriterType.Dict.Set(val.InternString("writable"), val.NewBuiltinFuncVal("writable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(true)
	}))
	bufferedWriterType.Dict.Set(val.InternString("seekable"), val.NewBuiltinFuncVal("seekable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			return val.BoolVal(false)
		}
		if rawVal, ok := args[0].AsInstance().GetAttr(nameRaw); ok && rawVal.HeaderPtr() != nil {
			if fn, needsSelf := ioLookupRaw(ctx, rawVal, nameSeekable); fn.HeaderPtr() != nil {
				res := ioInvokeRaw(ctx, rawVal, fn, needsSelf)
				if ctx.HasException() {
					ctx.ClearException()
					return val.BoolVal(false)
				}
				return val.BoolVal(res.IsTruthy())
			}
		}
		return val.BoolVal(false)
	}))
	bufferedWriterType.Dict.Set(val.InternString("closed"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("closed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 0 {
				if rawVal, ok := args[0].AsInstance().GetAttr(nameRaw); ok {
					return val.GetAttrCtx(ctx, rawVal, nameClosed)
				}
			}
			return val.BoolVal(false)
		}),
		val.NoneVal(),
		val.NoneVal(),
	))
	bufferedWriterType.Dict.Set(val.InternString("seek"), val.NewBuiltinFuncVal("seek", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "seek() missing self"))
			return val.NoneVal()
		}
		rawVal, _ := args[0].AsInstance().GetAttr(nameRaw)
		return invokeIOSeek(ctx, rawVal, args)
	}))
	bufferedWriterType.Dict.Set(val.InternString("tell"), val.NewBuiltinFuncVal("tell", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "tell() missing self"))
			return val.NoneVal()
		}
		rawVal, _ := args[0].AsInstance().GetAttr(nameRaw)
		return invokeIOTell(ctx, rawVal)
	}))

	// BufferedRWPair
	bufferedRWPairType := val.MustNewType("BufferedRWPair", []*val.PyType{bufferedIOBaseType}, nil)
	bufferedRWPairType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "BufferedRWPair() takes at least 2 arguments"))
			return val.NoneVal()
		}
		inst := val.NewInstanceOfType(bufferedRWPairType)
		inst.AsInstance().SetAttr(nameReader, args[0])
		inst.AsInstance().SetAttr(nameWriter, args[1])
		return inst
	}
	bufferedRWPairType.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		rVal, _ := args[0].AsInstance().GetAttr(nameReader)
		if fn, _, ok := rVal.Type().LookupMRO(nameRead); ok {
			if len(args) > 1 {
				return ctx.Invoke2(fn, rVal, args[1])
			}
			return ctx.Invoke1(fn, rVal)
		}
		ctx.Raise(val.NewException(val.AttributeErrorType, "reader has no read"))
		return val.NoneVal()
	}))
	bufferedRWPairType.Dict.Set(val.InternString("readline"), val.NewBuiltinFuncVal("readline", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		rVal, _ := args[0].AsInstance().GetAttr(nameReader)
		if fn, _, ok := rVal.Type().LookupMRO(nameReadline); ok {
			if len(args) > 1 {
				return ctx.Invoke2(fn, rVal, args[1])
			}
			return ctx.Invoke1(fn, rVal)
		}
		ctx.Raise(val.NewException(val.AttributeErrorType, "reader has no readline"))
		return val.NoneVal()
	}))
	bufferedRWPairType.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		wVal, _ := args[0].AsInstance().GetAttr(nameWriter)
		if fn, _, ok := wVal.Type().LookupMRO(nameWrite); ok {
			return ctx.Invoke2(fn, wVal, args[1])
		}
		ctx.Raise(val.NewException(val.AttributeErrorType, "writer has no write"))
		return val.NoneVal()
	}))
	bufferedRWPairType.Dict.Set(val.InternString("flush"), val.NewBuiltinFuncVal("flush", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		wVal, _ := args[0].AsInstance().GetAttr(nameWriter)
		if fn, _, ok := wVal.Type().LookupMRO(nameFlush); ok {
			return ctx.Invoke1(fn, wVal)
		}
		return val.NoneVal()
	}))
	bufferedRWPairType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		rVal, _ := args[0].AsInstance().GetAttr(nameReader)
		wVal, _ := args[0].AsInstance().GetAttr(nameWriter)
		if fn, _, ok := rVal.Type().LookupMRO(nameClose); ok {
			ctx.Invoke1(fn, rVal)
		}
		if fn, _, ok := wVal.Type().LookupMRO(nameClose); ok {
			ctx.Invoke1(fn, wVal)
		}
		return val.NoneVal()
	}))
	bufferedRWPairType.Dict.Set(val.InternString("fileno"), val.NewBuiltinFuncVal("fileno", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		wVal, _ := args[0].AsInstance().GetAttr(nameWriter)
		if fn, _, ok := wVal.Type().LookupMRO(nameFileno); ok {
			return ctx.Invoke1(fn, wVal)
		}
		ctx.Raise(val.NewException(ioUnsupportedOperationType, "fileno"))
		return val.NoneVal()
	}))
	bufferedRWPairType.Dict.Set(val.InternString("readable"), val.NewBuiltinFuncVal("readable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(true)
	}))
	bufferedRWPairType.Dict.Set(val.InternString("writable"), val.NewBuiltinFuncVal("writable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(true)
	}))
	bufferedRWPairType.Dict.Set(val.InternString("closed"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("closed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 0 {
				if wVal, ok := args[0].AsInstance().GetAttr(nameWriter); ok {
					return val.GetAttrCtx(ctx, wVal, nameClosed)
				}
			}
			return val.BoolVal(false)
		}),
		val.NoneVal(),
		val.NoneVal(),
	))

	// TextIOWrapper
	textIOWrapperType := val.MustNewType("TextIOWrapper", []*val.PyType{textIOBaseType}, nil)
	textIOWrapperType.Slots.TpIter = ioBaseType.Slots.TpIter
	textIOWrapperType.Slots.TpIterNext = ioBaseType.Slots.TpIterNext
	textIOWrapperType.Dict.Set(val.DunderNew, val.NewBuiltinFuncVal("__new__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		cls := textIOWrapperType
		if len(args) > 0 && args[0].IsType() {
			cls = args[0].AsType()
		}
		if cls == textIOWrapperType && len(args) > 1 && args[1].Type() == FileType {
			pf := (*pyFile)(val.AsPointer(args[1]))
			pf.binary = false
			pa := posArgs(args, kwnames)
			var encVal, errsVal val.Value
			var hasEnc, hasErrs bool
			if len(pa) > 2 {
				encVal, hasEnc = pa[2], true
			} else if v, ok := kwArg(args, kwnames, "encoding"); ok {
				encVal, hasEnc = v, true
			}
			if len(pa) > 3 {
				errsVal, hasErrs = pa[3], true
			} else if v, ok := kwArg(args, kwnames, "errors"); ok {
				errsVal, hasErrs = v, true
			}
			applyTextEncErrs(pf, encVal, hasEnc, errsVal, hasErrs)
			return args[1]
		}
		return val.NewInstanceOfType(cls)
	}))
	textIOWrapperType.Dict.Set(val.DunderInit, val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 2 {
			if len(pa) == 1 {
				if bv, ok := kwArg(args, kwnames, "buffer"); ok {
					pa = []val.Value{pa[0], bv}
				}
			}
			if len(pa) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "TextIOWrapper.__init__() missing required argument 'buffer'"))
				return val.NoneVal()
			}
		}
		self := pa[0].AsInstance()
		bufVal := pa[1]
		self.SetAttr(nameBuffer, bufVal)
		enc := "utf-8"
		if v, ok := kwArg(args, kwnames, "encoding"); ok && !v.IsNone() {
			enc = v.AsString()
		} else if len(pa) > 2 && !pa[2].IsNone() {
			enc = pa[2].AsString()
		}
		self.SetAttr(nameEncoding, val.NewStringVal(enc))
		errs := "strict"
		if v, ok := kwArg(args, kwnames, "errors"); ok && !v.IsNone() {
			errs = v.AsString()
		} else if len(pa) > 3 && !pa[3].IsNone() {
			errs = pa[3].AsString()
		}
		self.SetAttr(nameErrors, val.NewStringVal(errs))
		var nlVal = val.NoneVal()
		hasNl := false
		if v, ok := kwArg(args, kwnames, "newline"); ok {
			nlVal, hasNl = v, true
		} else if len(pa) > 4 {
			nlVal, hasNl = pa[4], true
		}
		if hasNl {
			if _, ok := parseNewlineMode(nlVal, true); !ok {
				nlText := ""
				if !nlVal.IsNone() {
					nlText = nlVal.AsString()
				}
				ctx.Raise(val.NewException(val.ValueErrorType, "illegal newline value: "+nlText))
				return val.NoneVal()
			}
			self.SetAttr(nameNewline, nlVal)
		} else {
			self.SetAttr(nameNewline, val.NoneVal())
		}
		writeThrough := false
		if v, ok := kwArg(args, kwnames, "write_through"); ok && v.IsTruthy() {
			writeThrough = true
		}
		lineBuffering := false
		if v, ok := kwArg(args, kwnames, "line_buffering"); ok && v.IsTruthy() {
			lineBuffering = true
		}
		self.SetAttr(val.InternString("write_through"), val.BoolVal(writeThrough))
		self.SetAttr(val.InternString("line_buffering"), val.BoolVal(lineBuffering))
		return val.NoneVal()
	}))
	textIOWrapperType.Dict.Set(val.InternString("encoding"), val.NewStringVal("utf-8"))
	textIOWrapperType.Dict.Set(val.InternString("errors"), val.NewStringVal("strict"))
	// name/mode forward to the underlying buffer (CPython getset behavior),
	// falling back to the historical defaults when the buffer lacks them.
	// Setters forward best-effort (tokenize.open assigns text.mode = 'r').
	forwardSetter := func(attrName string) val.Value {
		return val.NewBuiltinFuncVal(attrName, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 1 {
				if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
					val.SetAttrCtx(ctx, bufVal, val.InternString(attrName), args[1])
					if ctx.HasException() {
						ctx.ClearException()
					}
				}
			}
			return val.NoneVal()
		})
	}
	textIOWrapperType.Dict.Set(val.InternString("name"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("name", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 0 {
				if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
					if nv, ok := getAttrOrNone(ctx, bufVal, val.InternString("name")); ok && !nv.IsNone() {
						return nv
					}
				}
			}
			return val.NewStringVal("")
		}),
		forwardSetter("name"),
		val.NoneVal(),
	))
	textIOWrapperType.Dict.Set(val.InternString("mode"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("mode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 0 {
				if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
					if mv, ok := getAttrOrNone(ctx, bufVal, val.InternString("mode")); ok && !mv.IsNone() {
						return mv
					}
				}
			}
			return val.NewStringVal("r")
		}),
		forwardSetter("mode"),
		val.NoneVal(),
	))
	textIOWrapperType.Dict.Set(val.InternString("isatty"), val.NewBuiltinFuncVal("isatty", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
				if meth, ok := getAttrOrNone(ctx, bufVal, nameIsatty); ok {
					return ctx.Invoke0(meth)
				}
			}
		}
		return val.BoolVal(false)
	}))
	textIOWrapperType.Dict.Set(val.InternString("reconfigure"), val.NewBuiltinFuncVal("reconfigure", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "reconfigure() missing self"))
			return val.NoneVal()
		}
		inst := args[0].AsInstance()
		if v, ok := kwArg(args, kwnames, "encoding"); ok && !v.IsNone() {
			inst.SetAttr(nameEncoding, v)
		}
		if v, ok := kwArg(args, kwnames, "errors"); ok && !v.IsNone() {
			inst.SetAttr(nameErrors, v)
		}
		return val.NoneVal()
	}))
	textIOWrapperType.InvalidateVersion()
	textIOWrapperType.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "read() missing self"))
			return val.NoneVal()
		}
		selfVal := args[0]
		var sizeArg val.Value
		hasSize := len(args) > 1
		if hasSize {
			sizeArg = args[1]
		}
		bufVal, ok := getAttrOrNone(ctx, selfVal, nameBuffer)
		var res val.Value
		if ok && !bufVal.IsNone() {
			if meth, ok := getAttrOrNone(ctx, bufVal, nameRead); ok {
				if hasSize {
					res = ctx.Invoke1(meth, sizeArg)
				} else {
					res = ctx.Invoke0(meth)
				}
			}
		}
		if res.IsBytes() {
			enc := "utf-8"
			errs := "strict"
			if ev, ok := getAttrOrNone(ctx, selfVal, nameEncoding); ok && ev.IsAnyString() {
				enc = ev.AsString()
			}
			if ev, ok := getAttrOrNone(ctx, selfVal, nameErrors); ok && ev.IsAnyString() {
				errs = ev.AsString()
			}
			return decodePyTextBytes(ctx, res.AsBytes().Data, enc, errs)
		}
		return res
	}))
	textIOWrapperType.Dict.Set(val.InternString("readline"), val.NewBuiltinFuncVal("readline", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "readline() missing self"))
			return val.NoneVal()
		}
		selfVal := args[0]
		var sizeArg val.Value
		hasSize := len(args) > 1
		if hasSize {
			sizeArg = args[1]
		}
		bufVal, ok := getAttrOrNone(ctx, selfVal, nameBuffer)
		var res val.Value
		if ok && !bufVal.IsNone() {
			if meth, ok := getAttrOrNone(ctx, bufVal, nameReadline); ok {
				if hasSize {
					res = ctx.Invoke1(meth, sizeArg)
				} else {
					res = ctx.Invoke0(meth)
				}
			}
		}
		if res.IsBytes() {
			enc := "utf-8"
			errs := "strict"
			if ev, ok := getAttrOrNone(ctx, selfVal, nameEncoding); ok && ev.IsAnyString() {
				enc = ev.AsString()
			}
			if ev, ok := getAttrOrNone(ctx, selfVal, nameErrors); ok && ev.IsAnyString() {
				errs = ev.AsString()
			}
			return decodePyTextBytes(ctx, res.AsBytes().Data, enc, errs)
		}
		return res
	}))
	textIOWrapperType.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "write() takes 1 argument"))
			return val.NoneVal()
		}
		selfVal := args[0]
		textArg := args[1]
		if !textArg.IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "write() argument must be str, not"+textArg.Type().Name))
			return val.NoneVal()
		}
		bufVal, ok := getAttrOrNone(ctx, selfVal, nameBuffer)
		strData := textArg.AsString()
		nrunes := countRunes(strData)
		enc := "utf-8"
		errs := "strict"
		if ev, ok := getAttrOrNone(ctx, selfVal, nameEncoding); ok && ev.IsAnyString() {
			enc = ev.AsString()
		}
		if ev, ok := getAttrOrNone(ctx, selfVal, nameErrors); ok && ev.IsAnyString() {
			errs = ev.AsString()
		}
		payload, okEnc := encodePyTextBytes(ctx, strData, enc, errs)
		if !okEnc {
			return val.NoneVal()
		}
		mode := fileNewlineNone
		if nlVal, ok := getAttrOrNone(ctx, selfVal, nameNewline); ok && !nlVal.IsNone() {
			if m, valid := parseNewlineMode(nlVal, true); valid {
				mode = m
			}
		}
		if mode != fileNewlineNone && mode != fileNewlineLF {
			payload = translateFileNewlines(payload, mode)
		}
		bytesVal := val.NewBytesVal(payload)
		if ok && !bufVal.IsNone() {
			if meth, ok := getAttrOrNone(ctx, bufVal, nameWrite); ok && meth.HeaderPtr() != nil && !meth.IsNone() {
				ctx.Invoke1(meth, bytesVal)
				writeThrough := false
				if wv, wok := getAttrOrNone(ctx, selfVal, val.InternString("write_through")); wok && wv.IsTruthy() {
					writeThrough = true
				}
				lineBuffering := false
				if lv, lok := getAttrOrNone(ctx, selfVal, val.InternString("line_buffering")); lok && lv.IsTruthy() {
					lineBuffering = true
				}
				if writeThrough || (lineBuffering && strings.ContainsRune(strData, '\n')) {
					if fm, fok := getAttrOrNone(ctx, bufVal, nameFlush); fok && fm.HeaderPtr() != nil && !fm.IsNone() {
						ctx.Invoke0(fm)
					}
				}
			}
		}
		return val.Int64Val(nrunes)
	}))
	textIOWrapperType.Dict.Set(val.InternString("flush"), val.NewBuiltinFuncVal("flush", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
				if meth, ok := getAttrOrNone(ctx, bufVal, nameFlush); ok {
					return ctx.Invoke0(meth)
				}
			}
		}
		return val.NoneVal()
	}))
	textIOWrapperType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
				if meth, ok := getAttrOrNone(ctx, bufVal, nameClose); ok {
					return ctx.Invoke0(meth)
				}
			}
		}
		return val.NoneVal()
	}))
	textIOWrapperType.Dict.Set(val.InternString("fileno"), val.NewBuiltinFuncVal("fileno", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
				if meth, ok := getAttrOrNone(ctx, bufVal, nameFileno); ok && meth.HeaderPtr() != nil && !meth.IsNone() {
					return ctx.Invoke0(meth)
				}
			}
		}
		ctx.Raise(val.NewException(ioUnsupportedOperationType, "fileno"))
		return val.NoneVal()
	}))
	textIOWrapperType.Dict.Set(val.InternString("seekable"), val.NewBuiltinFuncVal("seekable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
				if fn, needsSelf := ioLookupRaw(ctx, bufVal, nameSeekable); fn.HeaderPtr() != nil {
					res := ioInvokeRaw(ctx, bufVal, fn, needsSelf)
					if ctx.HasException() {
						ctx.ClearException()
						return val.BoolVal(false)
					}
					return val.BoolVal(res.IsTruthy())
				}
			}
		}
		return val.BoolVal(false)
	}))
	textIOWrapperType.Dict.Set(val.InternString("seek"), val.NewBuiltinFuncVal("seek", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "seek() missing self"))
			return val.NoneVal()
		}
		if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
			if fn, needsSelf := ioLookupRaw(ctx, bufVal, nameSeek); fn.HeaderPtr() != nil {
				return ioInvokeRaw(ctx, bufVal, fn, needsSelf, args[1:]...)
			}
		}
		ctx.Raise(val.NewException(ioUnsupportedOperationType, "underlying stream is not seekable"))
		return val.NoneVal()
	}))
	textIOWrapperType.Dict.Set(val.InternString("tell"), val.NewBuiltinFuncVal("tell", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "tell() missing self"))
			return val.NoneVal()
		}
		if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
			if fn, needsSelf := ioLookupRaw(ctx, bufVal, nameTell); fn.HeaderPtr() != nil {
				return ioInvokeRaw(ctx, bufVal, fn, needsSelf)
			}
		}
		ctx.Raise(val.NewException(ioUnsupportedOperationType, "tell"))
		return val.NoneVal()
	}))
	textIOWrapperType.Dict.Set(val.InternString("truncate"), val.NewBuiltinFuncVal("truncate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "truncate() missing self"))
			return val.NoneVal()
		}
		if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
			if fn, needsSelf := ioLookupRaw(ctx, bufVal, val.InternString("truncate")); fn.HeaderPtr() != nil {
				return ioInvokeRaw(ctx, bufVal, fn, needsSelf, args[1:]...)
			}
		}
		ctx.Raise(val.NewException(ioUnsupportedOperationType, "truncate"))
		return val.NoneVal()
	}))
	textIOWrapperType.Dict.Set(val.InternString("closed"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("closed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 0 {
				if bufVal, ok := getAttrOrNone(ctx, args[0], nameBuffer); ok && !bufVal.IsNone() {
					if c, ok := getAttrOrNone(ctx, bufVal, nameClosed); ok {
						return c
					}
				}
			}
			return val.BoolVal(false)
		}),
		val.NoneVal(),
		val.NoneVal(),
	))

	if StringIOType != nil && len(StringIOType.Bases) == 1 && StringIOType.Bases[0] == val.ObjectType {
		StringIOType.Bases = []*val.PyType{textIOBaseType}
		StringIOType.MRO = []*val.PyType{StringIOType, textIOBaseType, ioBaseType, val.ObjectType}
	}
	ioMod.Dict.Set(val.InternString("IOBase"), val.TypeVal(ioBaseType))
	ioMod.Dict.Set(val.InternString("_IOBase"), val.TypeVal(ioBaseType))
	ioMod.Dict.Set(val.InternString("RawIOBase"), val.TypeVal(rawIOBaseType))
	ioMod.Dict.Set(val.InternString("_RawIOBase"), val.TypeVal(rawIOBaseType))
	ioMod.Dict.Set(val.InternString("BufferedIOBase"), val.TypeVal(bufferedIOBaseType))
	ioMod.Dict.Set(val.InternString("_BufferedIOBase"), val.TypeVal(bufferedIOBaseType))
	ioMod.Dict.Set(val.InternString("TextIOBase"), val.TypeVal(textIOBaseType))
	ioMod.Dict.Set(val.InternString("_TextIOBase"), val.TypeVal(textIOBaseType))
	ioMod.Dict.Set(val.InternString("BufferedReader"), val.TypeVal(bufferedReaderType))
	ioMod.Dict.Set(val.InternString("BufferedWriter"), val.TypeVal(bufferedWriterType))
	ioMod.Dict.Set(val.InternString("BufferedRWPair"), val.TypeVal(bufferedRWPairType))
	ioMod.Dict.Set(val.InternString("TextIOWrapper"), val.TypeVal(textIOWrapperType))
	ioMod.Dict.Set(val.InternString("UnsupportedOperation"), val.TypeVal(ioUnsupportedOperationType))

	// open
	openFn := val.NewBuiltinFuncVal("open", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			if v, ok := kwArg(args, kwnames, "file"); ok {
				pa = []val.Value{v}
			} else {
				ctx.Raise(val.NewException(val.TypeErrorType, "open() missing required argument 'file' (pos 1)"))
				return val.NoneVal()
			}
		}
		var targetVal val.Value
		if pa[0].IsInt64() {
			targetVal = pa[0]
		} else {
			targetVal = val.NewStringVal(pathArg(ctx, pa[0]))
		}
		mode := "r"
		if len(pa) >= 2 && pa[1].IsAnyString() {
			mode = pa[1].AsString()
		} else if v, ok := kwArg(args, kwnames, "mode"); ok && v.IsAnyString() {
			mode = v.AsString()
		}
		var newlineVal = val.NoneVal()
		hasNewline := false
		if len(pa) >= 6 {
			newlineVal, hasNewline = pa[5], true
		} else if v, ok := kwArg(args, kwnames, "newline"); ok {
			newlineVal, hasNewline = v, true
		}
		openerVal := val.NoneVal()
		if len(pa) >= 8 {
			openerVal = pa[7]
		} else if v, ok := kwArg(args, kwnames, "opener"); ok {
			openerVal = v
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
		keepFD := false
		if len(pa) >= 7 {
			keepFD = !pa[6].IsTruthy()
		} else if v, ok := kwArg(args, kwnames, "closefd"); ok {
			keepFD = !v.IsTruthy()
		}
		return openFileBuiltinValCtxEx(ctx, targetVal, mode, newlineVal, hasNewline, openerVal, encVal, hasEnc, errsVal, hasErrs, keepFD)
	})

	ioMod.Dict.Set(val.InternString("open"), openFn)
	ioMod.Dict.Set(val.InternString("open_code"), val.NewBuiltinFuncVal("open_code", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "open_code() missing required argument 'path'"))
			return val.NoneVal()
		}
		return openFileBuiltinValCtx(ctx, val.NewStringVal(pathArg(ctx, args[0])), "rb")
	}))
	ioMod.Dict.Set(val.InternString("DEFAULT_BUFFER_SIZE"), val.Int64Val(8192))
	ioMod.Dict.Set(val.InternString("SEEK_SET"), val.Int64Val(0))
	ioMod.Dict.Set(val.InternString("SEEK_CUR"), val.Int64Val(1))
	ioMod.Dict.Set(val.InternString("SEEK_END"), val.Int64Val(2))
	ioMod.Dict.Set(val.InternString("text_encoding"), val.NewBuiltinFuncVal("text_encoding", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) >= 1 && !args[0].IsNone() {
			return args[0]
		}
		return val.NewStringVal("locale")
	}))

	return ioModVal
}
