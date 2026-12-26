package vm

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"hash/crc32"
	"io"
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	zlibOnce           sync.Once
	zlibErrorType      *val.PyType
	zlibCompressType   *val.PyType
	zlibDecompressType *val.PyType

	// Per-level writer pools indexed by level+1 (levels -1..9 -> 0..10).
	zlibWriterPools  [11]sync.Pool
	flateWriterPools [11]sync.Pool
	gzipWriterPools  [11]sync.Pool

	// Reader pools for decompression reuse.
	zlibReaderPool  sync.Pool
	flateReaderPool sync.Pool
	gzipReaderPool  sync.Pool

	// Static valid empty streams used to detach caller input slices before
	// returning pooled zlib/gzip readers without triggering header parse errors.
	emptyZlibStream = []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01}
	emptyGzipStream = []byte{
		0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0xff, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00,
	}
)

func zlibCompressPooled(b []byte, lvl, wbits int) ([]byte, error) {
	est := min(max(len(b)/2+64, 64), 65536)
	var buf bytes.Buffer
	buf.Grow(est)
	bucket := lvl + 1
	switch {
	case wbits < 0:
		var fw *flate.Writer
		if pooled := flateWriterPools[bucket].Get(); pooled != nil {
			fw = pooled.(*flate.Writer)
			fw.Reset(&buf)
		} else {
			var err error
			fw, err = flate.NewWriter(&buf, lvl)
			if err != nil {
				return nil, err
			}
		}
		if _, err := fw.Write(b); err != nil {
			fw.Reset(io.Discard)
			flateWriterPools[bucket].Put(fw)
			return nil, err
		}
		if err := fw.Close(); err != nil {
			fw.Reset(io.Discard)
			flateWriterPools[bucket].Put(fw)
			return nil, err
		}
		fw.Reset(io.Discard)
		flateWriterPools[bucket].Put(fw)
	case wbits > 15:
		var gw *gzip.Writer
		if pooled := gzipWriterPools[bucket].Get(); pooled != nil {
			gw = pooled.(*gzip.Writer)
			gw.Reset(&buf)
		} else {
			var err error
			gw, err = gzip.NewWriterLevel(&buf, lvl)
			if err != nil {
				return nil, err
			}
		}
		if _, err := gw.Write(b); err != nil {
			gw.Reset(io.Discard)
			gzipWriterPools[bucket].Put(gw)
			return nil, err
		}
		if err := gw.Close(); err != nil {
			gw.Reset(io.Discard)
			gzipWriterPools[bucket].Put(gw)
			return nil, err
		}
		gw.Reset(io.Discard)
		gzipWriterPools[bucket].Put(gw)
	default:
		var zw *zlib.Writer
		if pooled := zlibWriterPools[bucket].Get(); pooled != nil {
			zw = pooled.(*zlib.Writer)
			zw.Reset(&buf)
		} else {
			var err error
			zw, err = zlib.NewWriterLevel(&buf, lvl)
			if err != nil {
				return nil, err
			}
		}
		if _, err := zw.Write(b); err != nil {
			zw.Reset(io.Discard)
			zlibWriterPools[bucket].Put(zw)
			return nil, err
		}
		if err := zw.Close(); err != nil {
			zw.Reset(io.Discard)
			zlibWriterPools[bucket].Put(zw)
			return nil, err
		}
		zw.Reset(io.Discard)
		zlibWriterPools[bucket].Put(zw)
	}
	return buf.Bytes(), nil
}

func zlibDecompressPooled(b []byte, wbits int) ([]byte, error) {
	br := bytes.NewReader(b)
	est := min(max(len(b)*4, 512), 1<<20)
	var out bytes.Buffer
	out.Grow(est)

	mode := 0 // 0=zlib, 1=flate, 2=gzip
	switch {
	case wbits < 0:
		mode = 1
	case wbits > 15 && wbits <= 31:
		mode = 2
	case wbits > 31:
		switch {
		case len(b) >= 2 && b[0] == 0x1f && b[1] == 0x8b:
			mode = 2
		case len(b) >= 1 && (b[0] == 0x78 || b[0] == 0x58):
			mode = 0
		default:
			mode = 1
		}
	}

	switch mode {
	case 1:
		var fr io.ReadCloser
		if pooled := flateReaderPool.Get(); pooled != nil {
			fr = pooled.(io.ReadCloser)
			if err := fr.(flate.Resetter).Reset(br, nil); err != nil {
				fr = flate.NewReader(br)
			}
		} else {
			fr = flate.NewReader(br)
		}
		_, err := out.ReadFrom(fr)
		closeErr := fr.Close()
		if resetter, ok := fr.(flate.Resetter); ok && resetter.Reset(bytes.NewReader(nil), nil) == nil {
			flateReaderPool.Put(fr)
		}
		if err != nil && err != io.EOF {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		return out.Bytes(), nil
	case 2:
		var gzr *gzip.Reader
		var err error
		if pooled := gzipReaderPool.Get(); pooled != nil {
			gzr = pooled.(*gzip.Reader)
			err = gzr.Reset(br)
		} else {
			gzr, err = gzip.NewReader(br)
		}
		if err != nil {
			if gzr != nil && gzr.Reset(bytes.NewReader(emptyGzipStream)) == nil {
				gzipReaderPool.Put(gzr)
			}
			return nil, err
		}
		_, err = out.ReadFrom(gzr)
		closeErr := gzr.Close()
		if gzr.Reset(bytes.NewReader(emptyGzipStream)) == nil {
			gzipReaderPool.Put(gzr)
		}
		if err != nil && err != io.EOF {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		return out.Bytes(), nil
	default:
		var zr io.ReadCloser
		var err error
		if pooled := zlibReaderPool.Get(); pooled != nil {
			zr = pooled.(io.ReadCloser)
			err = zr.(zlib.Resetter).Reset(br, nil)
		} else {
			zr, err = zlib.NewReader(br)
		}
		if err != nil {
			if zr != nil {
				if resetter, ok := zr.(zlib.Resetter); ok && resetter.Reset(bytes.NewReader(emptyZlibStream), nil) == nil {
					zlibReaderPool.Put(zr)
				}
			}
			return nil, err
		}
		_, err = out.ReadFrom(zr)
		closeErr := zr.Close()
		if resetter, ok := zr.(zlib.Resetter); ok && resetter.Reset(bytes.NewReader(emptyZlibStream), nil) == nil {
			zlibReaderPool.Put(zr)
		}
		if err != nil && err != io.EOF {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		return out.Bytes(), nil
	}
}

type pyZlibCompress struct {
	inst  val.PyInstance
	level int
	wbits int
	buf   bytes.Buffer
	fw    *flate.Writer
	zw    *zlib.Writer
	gw    *gzip.Writer
}

type pyZlibDecompress struct {
	inst              val.PyInstance
	wbits             int
	inBuf             []byte
	outPending        []byte
	unusedData        []byte
	unconsumedTail    []byte
	savedUnusedData   []byte
	streamFinished    bool
	totalDecodedSoFar int
	eof               bool
	needsInput        bool
}

func computeAdler32(data []byte, initial uint32) uint32 {
	if len(data) == 0 {
		return initial
	}
	s1 := initial & 0xffff
	s2 := (initial >> 16) & 0xffff
	for _, b := range data {
		s1 = (s1 + uint32(b)) % 65521
		s2 = (s2 + s1) % 65521
	}
	return (s2 << 16) | s1
}

func getBytesFromVal(ctx *val.ExecContext, v val.Value) ([]byte, bool) {
	if v.IsBytes() {
		return v.AsBytes().Data, true
	}
	if v.IsByteArray() {
		return v.AsByteArray().Data, true
	}
	if v.IsMemoryView() {
		data, err := v.AsMemoryView().ContiguousBytes(false)
		if err != nil {
			ctx.Raise(val.NewException(val.BufferErrorType, err.Error()))
			return nil, false
		}
		return data, true
	}
	if v.IsAnyString() {
		return []byte(v.AsString()), true
	}
	ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
	return nil, false
}

func initZlibTypes() {
	zlibOnce.Do(func() {
		zlibErrorType = val.MustNewType("error", []*val.PyType{val.ExceptionType}, nil)
		zlibErrorType.Dict.Set(val.InternString("__module__"), val.InternString("zlib"))

		// Compress object
		zlibCompressType = val.MustNewType("Compress", []*val.PyType{val.ObjectType}, nil)
		zlibCompressType.Dict.Set(val.InternString("__module__"), val.InternString("zlib"))

		zlibCompressType.Dict.Set(val.InternString("compress"), val.NewBuiltinFuncVal("compress", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "compress() requires data argument"))
				return val.NoneVal()
			}
			c := (*pyZlibCompress)(val.AsPointer(args[0]))
			data, ok := getBytesFromVal(ctx, args[1])
			if !ok {
				return val.NoneVal()
			}
			out, err := c.compress(data)
			if err != nil {
				ctx.Raise(val.NewException(zlibErrorType, err.Error()))
				return val.NoneVal()
			}
			return val.NewBytesVal(out)
		}))

		zlibCompressType.Dict.Set(val.InternString("flush"), val.NewBuiltinFuncVal("flush", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "flush() requires self"))
				return val.NoneVal()
			}
			c := (*pyZlibCompress)(val.AsPointer(args[0]))
			mode := 4 // Z_FINISH
			if len(args) > 1 && args[1].IsInt64() {
				mode = int(args[1].AsInt64())
			}
			out, err := c.flush(mode)
			if err != nil {
				ctx.Raise(val.NewException(zlibErrorType, err.Error()))
				return val.NoneVal()
			}
			return val.NewBytesVal(out)
		}))

		zlibCompressType.Dict.Set(val.InternString("copy"), val.NewBuiltinFuncVal("copy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "copy() requires self"))
				return val.NoneVal()
			}
			c := (*pyZlibCompress)(val.AsPointer(args[0]))
			c2 := &pyZlibCompress{
				inst: val.PyInstance{
					Header: val.ObjectHeader{Kind: val.KindInstance, Type: zlibCompressType},
					Shape:  zlibCompressType.RootShape,
				},
				level: c.level,
				wbits: c.wbits,
			}
			c2.buf.Write(c.buf.Bytes())
			return val.ObjectVal(&c2.inst.Header)
		}))

		// Decompress object
		zlibDecompressType = val.MustNewType("Decompress", []*val.PyType{val.ObjectType}, nil)
		zlibDecompressType.Dict.Set(val.InternString("__module__"), val.InternString("zlib"))

		zlibDecompressType.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, name val.Value) val.Value {
			d := (*pyZlibDecompress)(val.AsPointer(obj))
			switch name.AsString() {
			case "unused_data":
				return val.NewBytesVal(d.unusedData)
			case "unconsumed_tail":
				return val.NewBytesVal(d.unconsumedTail)
			case "eof":
				return val.BoolVal(d.eof)
			case "needs_input":
				return val.BoolVal(d.needsInput)
			}
			return val.ObjectGetAttr(ctx, obj, name)
		}

		zlibDecompressType.Dict.Set(val.InternString("decompress"), val.NewBuiltinFuncVal("decompress", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "decompress() requires data argument"))
				return val.NoneVal()
			}
			d := (*pyZlibDecompress)(val.AsPointer(args[0]))
			data, ok := getBytesFromVal(ctx, args[1])
			if !ok {
				return val.NoneVal()
			}
			maxLen := 0
			if len(args) > 2 && args[2].IsInt64() {
				maxLen = int(args[2].AsInt64())
			}
			out, err := d.decompress(data, maxLen)
			if err != nil {
				ctx.Raise(val.NewException(zlibErrorType, err.Error()))
				return val.NoneVal()
			}
			return val.NewBytesVal(out)
		}))

		zlibDecompressType.Dict.Set(val.InternString("flush"), val.NewBuiltinFuncVal("flush", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "flush() requires self"))
				return val.NoneVal()
			}
			d := (*pyZlibDecompress)(val.AsPointer(args[0]))
			maxLen := 0
			if len(args) > 1 && args[1].IsInt64() {
				maxLen = int(args[1].AsInt64())
			}
			out := d.flush(maxLen)
			return val.NewBytesVal(out)
		}))

		zlibDecompressType.Dict.Set(val.InternString("copy"), val.NewBuiltinFuncVal("copy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "copy() requires self"))
				return val.NoneVal()
			}
			d := (*pyZlibDecompress)(val.AsPointer(args[0]))
			d2 := &pyZlibDecompress{
				inst: val.PyInstance{
					Header: val.ObjectHeader{Kind: val.KindInstance, Type: zlibDecompressType},
					Shape:  zlibDecompressType.RootShape,
				},
				wbits:             d.wbits,
				inBuf:             append([]byte(nil), d.inBuf...),
				outPending:        append([]byte(nil), d.outPending...),
				unusedData:        append([]byte(nil), d.unusedData...),
				unconsumedTail:    append([]byte(nil), d.unconsumedTail...),
				totalDecodedSoFar: d.totalDecodedSoFar,
				savedUnusedData:   append([]byte(nil), d.savedUnusedData...),
				streamFinished:    d.streamFinished,
				eof:               d.eof,
				needsInput:        d.needsInput,
			}
			return val.ObjectVal(&d2.inst.Header)
		}))
	})
}

func (c *pyZlibCompress) compress(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return []byte{}, nil
	}
	lvl := c.level
	if lvl < -1 || lvl > 9 {
		lvl = flate.DefaultCompression
	}
	switch {
	case c.wbits < 0:
		if c.fw == nil {
			fw, err := flate.NewWriter(&c.buf, lvl)
			if err != nil {
				return nil, err
			}
			c.fw = fw
		}
		if _, err := c.fw.Write(data); err != nil {
			return nil, err
		}
		if err := c.fw.Flush(); err != nil {
			return nil, err
		}
	case c.wbits > 15:
		if c.gw == nil {
			gw, err := gzip.NewWriterLevel(&c.buf, lvl)
			if err != nil {
				return nil, err
			}
			c.gw = gw
		}
		if _, err := c.gw.Write(data); err != nil {
			return nil, err
		}
		if err := c.gw.Flush(); err != nil {
			return nil, err
		}
	default:
		if c.zw == nil {
			zw, err := zlib.NewWriterLevel(&c.buf, lvl)
			if err != nil {
				return nil, err
			}
			c.zw = zw
		}
		if _, err := c.zw.Write(data); err != nil {
			return nil, err
		}
		if err := c.zw.Flush(); err != nil {
			return nil, err
		}
	}
	out := append([]byte(nil), c.buf.Bytes()...)
	c.buf.Reset()
	return out, nil
}

func (c *pyZlibCompress) flush(mode int) ([]byte, error) {
	if mode == 4 /* Z_FINISH */ {
		if c.fw != nil {
			if err := c.fw.Close(); err != nil {
				return nil, err
			}
			c.fw = nil
		}
		if c.gw != nil {
			if err := c.gw.Close(); err != nil {
				return nil, err
			}
			c.gw = nil
		}
		if c.zw != nil {
			if err := c.zw.Close(); err != nil {
				return nil, err
			}
			c.zw = nil
		}
	} else {
		if c.fw != nil {
			if err := c.fw.Flush(); err != nil {
				return nil, err
			}
		}
		if c.gw != nil {
			if err := c.gw.Flush(); err != nil {
				return nil, err
			}
		}
		if c.zw != nil {
			if err := c.zw.Flush(); err != nil {
				return nil, err
			}
		}
	}
	out := append([]byte(nil), c.buf.Bytes()...)
	c.buf.Reset()
	return out, nil
}

func (d *pyZlibDecompress) decompress(data []byte, maxLen int) ([]byte, error) {
	if len(data) > 0 {
		d.inBuf = append(d.inBuf, data...)
	}
	if !d.streamFinished && len(d.inBuf) > 0 {
		br := bytes.NewReader(d.inBuf)
		var r io.Reader
		var closeReader io.Closer
		switch {
		case d.wbits < 0:
			fr := flate.NewReader(br)
			r = fr
			closeReader = fr
		case d.wbits > 15 && d.wbits <= 31:
			gzr, err := gzip.NewReader(br)
			if err != nil {
				return nil, err
			}
			r = gzr
			closeReader = gzr
		case d.wbits > 31:
			switch {
			case len(d.inBuf) >= 2 && d.inBuf[0] == 0x1f && d.inBuf[1] == 0x8b:
				gzr, err := gzip.NewReader(br)
				if err != nil {
					return nil, err
				}
				r = gzr
				closeReader = gzr
			case len(d.inBuf) >= 1 && (d.inBuf[0] == 0x78 || d.inBuf[0] == 0x58):
				zr, err := zlib.NewReader(br)
				if err != nil {
					return nil, err
				}
				r = zr
				closeReader = zr
			default:
				fr := flate.NewReader(br)
				r = fr
				closeReader = fr
			}
		default:
			zr, err := zlib.NewReader(br)
			if err != nil {
				return nil, err
			}
			r = zr
			closeReader = zr
		}

		decoded, err := io.ReadAll(r)
		if closeReader != nil {
			_ = closeReader.Close()
		}

		switch err {
		case nil, io.EOF:
			d.streamFinished = true
			unread := br.Len()
			d.savedUnusedData = append([]byte(nil), d.inBuf[len(d.inBuf)-unread:]...)
			d.inBuf = nil
			if len(decoded) > d.totalDecodedSoFar {
				d.outPending = append(d.outPending, decoded[d.totalDecodedSoFar:]...)
				d.totalDecodedSoFar = len(decoded)
			}
		case io.ErrUnexpectedEOF:
			d.streamFinished = false
			if len(decoded) > d.totalDecodedSoFar {
				d.outPending = append(d.outPending, decoded[d.totalDecodedSoFar:]...)
				d.totalDecodedSoFar = len(decoded)
			}
		default:
			return nil, err
		}
	}

	var res []byte
	if maxLen > 0 && maxLen < len(d.outPending) {
		res = append([]byte(nil), d.outPending[:maxLen]...)
		d.outPending = d.outPending[maxLen:]
		d.unconsumedTail = append([]byte(nil), d.inBuf...)
		d.eof = false
		d.needsInput = false
		d.unusedData = []byte{}
	} else {
		res = d.outPending
		d.outPending = nil
		d.unconsumedTail = nil
		if d.streamFinished {
			d.eof = true
			d.needsInput = false
			d.unusedData = d.savedUnusedData
		} else {
			d.eof = false
			d.needsInput = true
			d.unusedData = []byte{}
		}
	}
	if res == nil {
		res = []byte{}
	}
	return res, nil
}

func (d *pyZlibDecompress) flush(length int) []byte {
	var res []byte
	if length > 0 && length < len(d.outPending) {
		res = append([]byte(nil), d.outPending[:length]...)
		d.outPending = d.outPending[length:]
		d.eof = false
		d.needsInput = false
	} else {
		res = d.outPending
		d.outPending = nil
		if d.streamFinished {
			d.eof = true
			d.needsInput = false
			d.unusedData = d.savedUnusedData
		}
	}
	if res == nil {
		res = []byte{}
	}
	return res
}

func makeDecompressObj(args []val.Value, kwnames []val.Value) val.Value {
	initZlibTypes()
	wbits := 15
	pa := posArgs(args, kwnames)
	kw := extractKwArgs(args, kwnames)
	if len(pa) > 0 && pa[0].IsInt64() {
		wbits = int(pa[0].AsInt64())
	} else if v, ok := kw["wbits"]; ok && v.IsInt64() {
		wbits = int(v.AsInt64())
	}
	d := &pyZlibDecompress{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: zlibDecompressType},
			Shape:  zlibDecompressType.RootShape,
		},
		wbits:      wbits,
		unusedData: []byte{},
		needsInput: true,
	}
	return val.ObjectVal(&d.inst.Header)
}

func makeCompressObj(args []val.Value, kwnames []val.Value) val.Value {
	initZlibTypes()
	level := -1
	wbits := 15
	pa := posArgs(args, kwnames)
	kw := extractKwArgs(args, kwnames)
	if len(pa) > 0 && pa[0].IsInt64() {
		level = int(pa[0].AsInt64())
	} else if v, ok := kw["level"]; ok && v.IsInt64() {
		level = int(v.AsInt64())
	}
	if len(pa) > 2 && pa[2].IsInt64() {
		wbits = int(pa[2].AsInt64())
	} else if v, ok := kw["wbits"]; ok && v.IsInt64() {
		wbits = int(v.AsInt64())
	}
	c := &pyZlibCompress{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: zlibCompressType},
			Shape:  zlibCompressType.RootShape,
		},
		level: level,
		wbits: wbits,
	}
	return val.ObjectVal(&c.inst.Header)
}

func (e *Engine) createZlibModule() val.Value {
	initZlibTypes()
	modVal := val.NewModuleVal("zlib", "zlib compression accelerator")
	d := modVal.AsModule().Dict

	set := func(name string, v val.Value) {
		d.Set(val.InternString(name), v)
	}

	set("__name__", val.NewStringVal("zlib"))
	set("__doc__", val.NewStringVal("zlib compression accelerator"))
	set("error", val.TypeVal(zlibErrorType))

	// Constants
	set("DEFLATED", val.Int64Val(8))
	set("DEF_MEM_LEVEL", val.Int64Val(8))
	set("MAX_WBITS", val.Int64Val(15))
	set("DEF_BUF_SIZE", val.Int64Val(16384))
	set("Z_NO_COMPRESSION", val.Int64Val(0))
	set("Z_BEST_SPEED", val.Int64Val(1))
	set("Z_BEST_COMPRESSION", val.Int64Val(9))
	set("Z_DEFAULT_COMPRESSION", val.Int64Val(-1))
	set("Z_FILTERED", val.Int64Val(1))
	set("Z_HUFFMAN_ONLY", val.Int64Val(2))
	set("Z_RLE", val.Int64Val(3))
	set("Z_FIXED", val.Int64Val(4))
	set("Z_DEFAULT_STRATEGY", val.Int64Val(0))
	set("Z_NO_FLUSH", val.Int64Val(0))
	set("Z_PARTIAL_FLUSH", val.Int64Val(1))
	set("Z_SYNC_FLUSH", val.Int64Val(2))
	set("Z_FULL_FLUSH", val.Int64Val(3))
	set("Z_FINISH", val.Int64Val(4))
	set("Z_BLOCK", val.Int64Val(5))
	set("Z_TREES", val.Int64Val(6))

	// crc32(data, [value=0])
	set("crc32", val.NewBuiltinFuncVal("crc32", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "crc32() requires data argument"))
			return val.NoneVal()
		}
		data, ok := getBytesFromVal(ctx, pa[0])
		if !ok {
			return val.NoneVal()
		}
		initial := uint32(0)
		if len(pa) > 1 && pa[1].IsInt64() {
			initial = uint32(pa[1].AsInt64())
		}
		res := crc32.Update(initial, crc32.IEEETable, data)
		return val.Int64Val(int64(res))
	}))

	// adler32(data, [value=1])
	set("adler32", val.NewBuiltinFuncVal("adler32", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "adler32() requires data argument"))
			return val.NoneVal()
		}
		data, ok := getBytesFromVal(ctx, pa[0])
		if !ok {
			return val.NoneVal()
		}
		initial := uint32(1)
		if len(pa) > 1 && pa[1].IsInt64() {
			initial = uint32(pa[1].AsInt64())
		}
		res := computeAdler32(data, initial)
		return val.Int64Val(int64(res))
	}))

	// compress(data, level=Z_DEFAULT_COMPRESSION, wbits=MAX_WBITS)
	set("compress", val.NewBuiltinFuncVal("compress", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "compress() requires data argument"))
			return val.NoneVal()
		}
		b, ok := getBytesFromVal(ctx, pa[0])
		if !ok {
			return val.NoneVal()
		}
		level := -1
		if len(pa) > 1 && pa[1].IsInt64() {
			level = int(pa[1].AsInt64())
		} else if len(kwnames) > 0 {
			if v, ok := kwArg(args, kwnames, "level"); ok && v.IsInt64() {
				level = int(v.AsInt64())
			}
		}
		wbits := 15
		if len(pa) > 2 && pa[2].IsInt64() {
			wbits = int(pa[2].AsInt64())
		} else if len(kwnames) > 0 {
			if v, ok := kwArg(args, kwnames, "wbits"); ok && v.IsInt64() {
				wbits = int(v.AsInt64())
			}
		}

		lvl := level
		if lvl < -1 || lvl > 9 {
			lvl = flate.DefaultCompression
		}
		out, err := zlibCompressPooled(b, lvl, wbits)
		if err != nil {
			ctx.Raise(val.NewException(zlibErrorType, err.Error()))
			return val.NoneVal()
		}
		return val.NewBytesVal(out)
	}))

	// decompress(data, wbits=MAX_WBITS, bufsize=DEF_BUF_SIZE)
	set("decompress", val.NewBuiltinFuncVal("decompress", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "decompress() requires data argument"))
			return val.NoneVal()
		}
		b, ok := getBytesFromVal(ctx, pa[0])
		if !ok {
			return val.NoneVal()
		}
		wbits := 15
		if len(pa) > 1 && pa[1].IsInt64() {
			wbits = int(pa[1].AsInt64())
		} else if len(kwnames) > 0 {
			if v, ok := kwArg(args, kwnames, "wbits"); ok && v.IsInt64() {
				wbits = int(v.AsInt64())
			}
		}

		out, err := zlibDecompressPooled(b, wbits)
		if err != nil {
			ctx.Raise(val.NewException(zlibErrorType, err.Error()))
			return val.NoneVal()
		}
		return val.NewBytesVal(out)
	}))

	// compressobj
	set("compressobj", val.NewBuiltinFuncVal("compressobj", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return makeCompressObj(args, kwnames)
	}))

	// decompressobj
	set("decompressobj", val.NewBuiltinFuncVal("decompressobj", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return makeDecompressObj(args, kwnames)
	}))

	// _ZlibDecompressor
	set("_ZlibDecompressor", val.NewBuiltinFuncVal("_ZlibDecompressor", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return makeDecompressObj(args, kwnames)
	}))

	return modVal
}
