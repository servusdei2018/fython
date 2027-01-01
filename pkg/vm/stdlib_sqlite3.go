package vm

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/sqlite"
	"github.com/servusdei2018/fython/pkg/val"
)

type sqliteConnState struct {
	mu         sync.Mutex
	db         *sqlite.DB
	rowFactory val.Value
	closed     bool
}

type sqliteCursorState struct {
	mu            sync.Mutex
	conn          val.Value
	connState     *sqliteConnState
	lastRowID     int64
	rowCount      int64
	description   val.Value
	colNames      []string
	rawRows       [][]val.Value
	fetchIdx      int
	arraySize     int
	rowFactory    val.Value
	hasRowFactory bool
	closed        bool
}

type sqliteConnNative struct {
	inst val.PyInstance // must be first: Header lives at offset 0
	id   int64
}

type sqliteCursorNative struct {
	inst val.PyInstance // must be first: Header lives at offset 0
	id   int64
}

type sqliteRowNative struct {
	inst     val.PyInstance // must be first: Header lives at offset 0
	colNames []string
	values   []val.Value
}

var (
	_ [0 - unsafe.Offsetof(sqliteConnNative{}.inst)]byte
	_ [0 - unsafe.Offsetof(sqliteCursorNative{}.inst)]byte
	_ [0 - unsafe.Offsetof(sqliteRowNative{}.inst)]byte

	sqliteConnByID   sync.Map // int64 -> *sqliteConnState
	sqliteCursorByID sync.Map // int64 -> *sqliteCursorState
	sqliteIDs        atomic.Int64

	sqliteConnType      *val.PyType
	sqliteCursorType    *val.PyType
	sqliteRowType       *val.PyType
	sqlitePrepProtoType *val.PyType
	sqliteOnce          sync.Once

	sqliteErrorType             *val.PyType
	sqliteWarningType           *val.PyType
	sqliteInterfaceErrorType    *val.PyType
	sqliteDatabaseErrorType     *val.PyType
	sqliteInternalErrorType     *val.PyType
	sqliteOperationalErrorType  *val.PyType
	sqliteProgrammingErrorType  *val.PyType
	sqliteIntegrityErrorType    *val.PyType
	sqliteDataErrorType         *val.PyType
	sqliteNotSupportedErrorType *val.PyType
)

func sqliteConnIDOf(self val.Value) (int64, bool) {
	if !self.IsInstance() {
		return 0, false
	}
	nat := (*sqliteConnNative)(val.AsPointer(self))
	if nat.inst.Header.Type != sqliteConnType || nat.id == 0 {
		return 0, false
	}
	return nat.id, true
}

func sqliteCursorIDOf(self val.Value) (int64, bool) {
	if !self.IsInstance() {
		return 0, false
	}
	nat := (*sqliteCursorNative)(val.AsPointer(self))
	if nat.inst.Header.Type != sqliteCursorType || nat.id == 0 {
		return 0, false
	}
	return nat.id, true
}

func cleanupSqliteConn(id int64) {
	if v, ok := sqliteConnByID.LoadAndDelete(id); ok {
		st := v.(*sqliteConnState)
		st.mu.Lock()
		already := st.closed
		st.closed = true
		db := st.db
		st.mu.Unlock()
		if !already && db != nil {
			_ = db.Close()
		}
	}
}

func cleanupSqliteCursor(id int64) {
	if v, ok := sqliteCursorByID.LoadAndDelete(id); ok {
		st := v.(*sqliteCursorState)
		st.mu.Lock()
		st.closed = true
		st.rawRows = nil
		st.mu.Unlock()
	}
}

func newSqliteConnInst(st *sqliteConnState) val.Value {
	id := sqliteIDs.Add(1)
	nat := &sqliteConnNative{
		inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: sqliteConnType}, Shape: sqliteConnType.RootShape},
		id:   id,
	}
	sqliteConnByID.Store(id, st)
	runtime.AddCleanup(nat, cleanupSqliteConn, id)
	return val.ObjectVal(&nat.inst.Header)
}

func newSqliteCursorInst(st *sqliteCursorState) val.Value {
	id := sqliteIDs.Add(1)
	nat := &sqliteCursorNative{
		inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: sqliteCursorType}, Shape: sqliteCursorType.RootShape},
		id:   id,
	}
	sqliteCursorByID.Store(id, st)
	runtime.AddCleanup(nat, cleanupSqliteCursor, id)
	return val.ObjectVal(&nat.inst.Header)
}

func newSqliteRowInst(colNames []string, values []val.Value) val.Value {
	nat := &sqliteRowNative{
		inst:     val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: sqliteRowType}, Shape: sqliteRowType.RootShape},
		colNames: colNames,
		values:   values,
	}
	return val.ObjectVal(&nat.inst.Header)
}

func (s *sqliteConnState) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *sqliteCursorState) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (e *Engine) createSqlite3Module() val.Value {
	sqliteOnce.Do(func() {
		initSqliteTypes()
	})

	modVal := val.NewModuleVal("_sqlite3", "DB-API 2.0 interface for SQLite")
	mod := modVal.AsModule()

	// Types
	mod.Dict.Set(val.InternString("Connection"), val.TypeVal(sqliteConnType))
	mod.Dict.Set(val.InternString("Cursor"), val.TypeVal(sqliteCursorType))
	mod.Dict.Set(val.InternString("Row"), val.TypeVal(sqliteRowType))
	mod.Dict.Set(val.InternString("PrepareProtocol"), val.TypeVal(sqlitePrepProtoType))

	// Exceptions
	mod.Dict.Set(val.InternString("Error"), val.TypeVal(sqliteErrorType))
	mod.Dict.Set(val.InternString("Warning"), val.TypeVal(sqliteWarningType))
	mod.Dict.Set(val.InternString("InterfaceError"), val.TypeVal(sqliteInterfaceErrorType))
	mod.Dict.Set(val.InternString("DatabaseError"), val.TypeVal(sqliteDatabaseErrorType))
	mod.Dict.Set(val.InternString("InternalError"), val.TypeVal(sqliteInternalErrorType))
	mod.Dict.Set(val.InternString("OperationalError"), val.TypeVal(sqliteOperationalErrorType))
	mod.Dict.Set(val.InternString("ProgrammingError"), val.TypeVal(sqliteProgrammingErrorType))
	mod.Dict.Set(val.InternString("IntegrityError"), val.TypeVal(sqliteIntegrityErrorType))
	mod.Dict.Set(val.InternString("DataError"), val.TypeVal(sqliteDataErrorType))
	mod.Dict.Set(val.InternString("NotSupportedError"), val.TypeVal(sqliteNotSupportedErrorType))

	// Module constants
	mod.Dict.Set(val.InternString("sqlite_version"), val.NewStringVal("3.45.1"))
	mod.Dict.Set(val.InternString("version"), val.NewStringVal("2.6.0"))
	mod.Dict.Set(val.InternString("PARSE_DECLTYPES"), val.Int64Val(1))
	mod.Dict.Set(val.InternString("PARSE_COLNAMES"), val.Int64Val(2))
	mod.Dict.Set(val.InternString("SQLITE_OK"), val.Int64Val(0))
	mod.Dict.Set(val.InternString("SQLITE_DENY"), val.Int64Val(1))
	mod.Dict.Set(val.InternString("SQLITE_IGNORE"), val.Int64Val(2))
	mod.Dict.Set(val.InternString("LEGACY_TRANSACTION_CONTROL"), val.Int64Val(-1))

	// Module functions
	mod.Dict.Set(val.InternString("connect"), val.NewModuleFuncVal("connect", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pos := posArgs(args, kwnames)
		var dbVal val.Value
		hasDB := false
		if len(pos) >= 1 {
			dbVal = pos[0]
			hasDB = true
		} else if v, ok := kwArg(args, kwnames, "database"); ok {
			dbVal = v
			hasDB = true
		}
		if !hasDB {
			ctx.Raise(val.NewException(val.TypeErrorType, "Connection() missing required argument 'database' (pos 1)"))
			return val.NoneVal()
		}
		if len(pos) > 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "connect() takes at most 1 positional arguments ("+itoa(len(pos))+" given)"))
			return val.NoneVal()
		}
		allowedKw := map[string]bool{
			"timeout": true, "detect_types": true, "isolation_level": true,
			"check_same_thread": true, "factory": true,
			"cached_statements": true, "autocommit": true, "database": true,
		}
		for _, kn := range kwnames {
			name := kn.AsString()
			if !allowedKw[name] {
				ctx.Raise(val.NewException(val.TypeErrorType, "Connection() got an unexpected keyword argument '"+name+"'"))
				return val.NoneVal()
			}
		}
		path, ok := sqlitePathOf(ctx, dbVal)
		if !ok {
			return val.NoneVal()
		}
		db, err := sqlite.Open(path)
		if err != nil {
			ctx.Raise(val.NewException(sqliteOperationalErrorType, err.Error()))
			return val.NoneVal()
		}

		isolationLevel := ""
		isolationNone := false
		if v, ok := kwArg(args, kwnames, "isolation_level"); ok {
			switch {
			case v.IsNone():
				isolationNone = true
			case v.IsAnyString():
				isolationLevel = v.AsString()
			default:
				_ = db.Close()
				ctx.Raise(val.NewException(val.TypeErrorType, "isolation_level must be str or None"))
				return val.NoneVal()
			}
		}
		autocommit := -1
		if v, ok := kwArg(args, kwnames, "autocommit"); ok {
			switch {
			case v.IsBool():
				if v.AsBool() {
					autocommit = 1
				} else {
					autocommit = 0
				}
			case v.IsInt64():
				n := v.AsInt64()
				if n != -1 && n != 0 && n != 1 {
					_ = db.Close()
					ctx.Raise(val.NewException(val.ValueErrorType, "autocommit must be True, False, or sqlite3.LEGACY_TRANSACTION_CONTROL"))
					return val.NoneVal()
				}
				autocommit = int(n)
			default:
				_ = db.Close()
				ctx.Raise(val.NewException(val.ValueErrorType, "autocommit must be True, False, or sqlite3.LEGACY_TRANSACTION_CONTROL"))
				return val.NoneVal()
			}
		}
		db.SetIsolationLevel(isolationLevel, isolationNone)
		db.SetAutocommit(autocommit)

		st := &sqliteConnState{
			db:         db,
			rowFactory: val.NoneVal(),
		}
		return newSqliteConnInst(st)
	}))

	mod.Dict.Set(val.InternString("register_adapter"), val.NewModuleFuncVal("register_adapter", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("register_converter"), val.NewModuleFuncVal("register_converter", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("complete_statement"), val.NewModuleFuncVal("complete_statement", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		s := strings.TrimSpace(args[0].AsString())
		return val.BoolVal(strings.HasSuffix(s, ";"))
	}))

	mod.Dict.Set(val.InternString("enable_callback_tracebacks"), val.NewModuleFuncVal("enable_callback_tracebacks", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))

	return modVal
}

// sqlitePathOf converts a str, bytes or os.PathLike database argument.
//
//go:noinline
func sqlitePathOf(ctx *val.ExecContext, v val.Value) (string, bool) {
	switch {
	case v.IsAnyString():
		return v.AsString(), true
	case v.IsBytes():
		return string(v.AsBytes().Data), true
	}
	if r, ok := fspathOf(ctx, v); ok {
		if r.IsAnyString() {
			return r.AsString(), true
		}
		if r.IsBytes() {
			return string(r.AsBytes().Data), true
		}
	}
	if !ctx.HasException() {
		ctx.Raise(val.NewException(val.TypeErrorType, "expected str, bytes or os.PathLike object, not "+typeNameOf(v)))
	}
	return "", false
}

func raiseSqliteError(ctx *val.ExecContext, err error) {
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "IntegrityError: "):
		ctx.Raise(val.NewException(sqliteIntegrityErrorType, strings.TrimPrefix(msg, "IntegrityError: ")))
	case strings.HasPrefix(msg, "ProgrammingError: "):
		ctx.Raise(val.NewException(sqliteProgrammingErrorType, strings.TrimPrefix(msg, "ProgrammingError: ")))
	case strings.HasPrefix(msg, "InterfaceError: "):
		ctx.Raise(val.NewException(sqliteInterfaceErrorType, strings.TrimPrefix(msg, "InterfaceError: ")))
	case strings.HasPrefix(msg, "DataError: "):
		ctx.Raise(val.NewException(sqliteDataErrorType, strings.TrimPrefix(msg, "DataError: ")))
	case strings.HasPrefix(msg, "NotSupportedError: "):
		ctx.Raise(val.NewException(sqliteNotSupportedErrorType, strings.TrimPrefix(msg, "NotSupportedError: ")))
	case strings.HasPrefix(msg, "InternalError: "):
		ctx.Raise(val.NewException(sqliteInternalErrorType, strings.TrimPrefix(msg, "InternalError: ")))
	case strings.HasPrefix(msg, "OperationalError: "):
		ctx.Raise(val.NewException(sqliteOperationalErrorType, strings.TrimPrefix(msg, "OperationalError: ")))
	default:
		ctx.Raise(val.NewException(sqliteOperationalErrorType, msg))
	}
}

func initSqliteTypes() {
	sqliteConnType = val.MustNewType("Connection", []*val.PyType{val.ObjectType}, nil)
	sqliteCursorType = val.MustNewType("Cursor", []*val.PyType{val.ObjectType}, nil)
	sqliteRowType = val.MustNewType("Row", []*val.PyType{val.ObjectType}, nil)
	sqlitePrepProtoType = val.MustNewType("PrepareProtocol", []*val.PyType{val.ObjectType}, nil)
	sqliteConnType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		nat := &sqliteConnNative{
			inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: sqliteConnType}, Shape: sqliteConnType.RootShape},
		}
		return val.ObjectVal(&nat.inst.Header)
	}
	sqliteCursorType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		nat := &sqliteCursorNative{
			inst: val.PyInstance{Header: val.ObjectHeader{Kind: val.KindInstance, Type: sqliteCursorType}, Shape: sqliteCursorType.RootShape},
		}
		return val.ObjectVal(&nat.inst.Header)
	}

	excBase := val.ExceptionType
	if excBase == nil {
		excBase = val.ObjectType
	}
	sqliteErrorType = val.MustNewType("Error", []*val.PyType{excBase}, nil)
	sqliteWarningType = val.MustNewType("Warning", []*val.PyType{excBase}, nil)
	sqliteInterfaceErrorType = val.MustNewType("InterfaceError", []*val.PyType{sqliteErrorType}, nil)
	sqliteDatabaseErrorType = val.MustNewType("DatabaseError", []*val.PyType{sqliteErrorType}, nil)
	sqliteInternalErrorType = val.MustNewType("InternalError", []*val.PyType{sqliteDatabaseErrorType}, nil)
	sqliteOperationalErrorType = val.MustNewType("OperationalError", []*val.PyType{sqliteDatabaseErrorType}, nil)
	sqliteProgrammingErrorType = val.MustNewType("ProgrammingError", []*val.PyType{sqliteDatabaseErrorType}, nil)
	sqliteIntegrityErrorType = val.MustNewType("IntegrityError", []*val.PyType{sqliteDatabaseErrorType}, nil)
	sqliteDataErrorType = val.MustNewType("DataError", []*val.PyType{sqliteDatabaseErrorType}, nil)
	sqliteNotSupportedErrorType = val.MustNewType("NotSupportedError", []*val.PyType{sqliteDatabaseErrorType}, nil)

	var cursorExecFn, cursorExecManyFn, cursorExecScriptFn, cursorFetchOneFn val.Value

	cursorFn := val.NewBuiltinFuncVal("cursor", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "cursor() missing self"))
			return val.NoneVal()
		}
		self := args[0]
		st, ok := getConnState(self)
		if !ok || st.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed database."))
			return val.NoneVal()
		}

		curState := &sqliteCursorState{
			conn:        self,
			connState:   st,
			description: val.NoneVal(),
			arraySize:   1,
			rowCount:    -1,
		}
		st.mu.Lock()
		curState.rowFactory = st.rowFactory
		curState.hasRowFactory = true
		st.mu.Unlock()
		return newSqliteCursorInst(curState)
	})
	sqliteConnType.Dict.Set(val.InternString("cursor"), cursorFn)

	sqliteConnType.Dict.Set(val.InternString("execute"), val.NewBuiltinFuncVal("execute", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "execute() takes at least 1 argument"))
			return val.NoneVal()
		}
		self := args[0]
		curVal := cursorFn.AsBuiltinFunc().Fn(ctx, cursorFn, []val.Value{self}, nil)
		if ctx.HasException() {
			return val.NoneVal()
		}
		curArgs := append([]val.Value{curVal}, args[1:]...)
		return cursorExecFn.AsBuiltinFunc().Fn(ctx, cursorExecFn, curArgs, kwnames)
	}))

	sqliteConnType.Dict.Set(val.InternString("executemany"), val.NewBuiltinFuncVal("executemany", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, "executemany() takes at least 2 arguments"))
			return val.NoneVal()
		}
		self := args[0]
		curVal := cursorFn.AsBuiltinFunc().Fn(ctx, cursorFn, []val.Value{self}, nil)
		if ctx.HasException() {
			return val.NoneVal()
		}
		curArgs := append([]val.Value{curVal}, args[1:]...)
		return cursorExecManyFn.AsBuiltinFunc().Fn(ctx, cursorExecManyFn, curArgs, kwnames)
	}))

	sqliteConnType.Dict.Set(val.InternString("executescript"), val.NewBuiltinFuncVal("executescript", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "executescript() takes at least 1 argument"))
			return val.NoneVal()
		}
		self := args[0]
		curVal := cursorFn.AsBuiltinFunc().Fn(ctx, cursorFn, []val.Value{self}, nil)
		if ctx.HasException() {
			return val.NoneVal()
		}
		curArgs := append([]val.Value{curVal}, args[1:]...)
		return cursorExecScriptFn.AsBuiltinFunc().Fn(ctx, cursorExecScriptFn, curArgs, kwnames)
	}))

	sqliteConnType.Dict.Set(val.InternString("create_function"), val.NewBuiltinFuncVal("create_function", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		st, ok := getConnState(self)
		if !ok || st.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed database."))
			return val.NoneVal()
		}
		posCount := max(len(args)-1-len(kwnames), 0)
		posArgs := args[1 : 1+posCount]
		kwVals := args[1+posCount:]

		var nameVal, nargVal, funcVal val.Value
		hasName, hasNarg, hasFunc := false, false, false
		deterministic := false

		if len(posArgs) > 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("create_function() takes at most 3 positional arguments (%d given)", len(posArgs))))
			return val.NoneVal()
		}
		if len(posArgs) >= 1 {
			nameVal, hasName = posArgs[0], true
		}
		if len(posArgs) >= 2 {
			nargVal, hasNarg = posArgs[1], true
		}
		if len(posArgs) >= 3 {
			funcVal, hasFunc = posArgs[2], true
		}
		for i, kn := range kwnames {
			kname := kn.AsString()
			kv := kwVals[i]
			switch kname {
			case "name":
				if hasName {
					ctx.Raise(val.NewException(val.TypeErrorType, "create_function() got multiple values for argument 'name'"))
					return val.NoneVal()
				}
				nameVal, hasName = kv, true
			case "narg":
				if hasNarg {
					ctx.Raise(val.NewException(val.TypeErrorType, "create_function() got multiple values for argument 'narg'"))
					return val.NoneVal()
				}
				nargVal, hasNarg = kv, true
			case "func":
				if hasFunc {
					ctx.Raise(val.NewException(val.TypeErrorType, "create_function() got multiple values for argument 'func'"))
					return val.NoneVal()
				}
				funcVal, hasFunc = kv, true
			case "deterministic":
				deterministic = kv.IsTruthyCtx(ctx)
			default:
				ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("create_function() got an unexpected keyword argument '%s'", kname)))
				return val.NoneVal()
			}
		}
		if !hasName || !hasNarg || !hasFunc {
			ctx.Raise(val.NewException(val.TypeErrorType, "create_function() missing required arguments: 'name', 'narg', 'func'"))
			return val.NoneVal()
		}
		if !nameVal.IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "create_function() argument 'name' must be str"))
			return val.NoneVal()
		}
		if !nargVal.IsInt64() {
			ctx.Raise(val.NewException(val.TypeErrorType, "create_function() argument 'narg' must be int"))
			return val.NoneVal()
		}
		narg := int(nargVal.AsInt64())

		var cb sqlite.ScalarFunc
		if !funcVal.IsNone() {
			pyFn := funcVal
			callCtx := ctx
			cb = func(sqlArgs []sqlite.Value) (sqlite.Value, error) {
				pyArgs := make([]val.Value, len(sqlArgs))
				for i, a := range sqlArgs {
					pyArgs[i] = sqlToPyValue(a)
				}
				var res val.Value
				var failed bool
				func() {
					defer func() {
						if recover() != nil {
							failed = true
						}
					}()
					res = callCtx.Call(pyFn, pyArgs, nil)
				}()
				if failed || (callCtx != nil && callCtx.HasException()) {
					if callCtx != nil && callCtx.HasException() {
						callCtx.ClearException()
					}
					return nil, errors.New("user-defined function raised exception")
				}
				sv, ok := pyToSqlValue(callCtx, res, 0)
				if !ok || (callCtx != nil && callCtx.HasException()) {
					if callCtx != nil && callCtx.HasException() {
						callCtx.ClearException()
					}
					return nil, errors.New("user-defined function raised exception")
				}
				return sv, nil
			}
		}
		if err := st.db.CreateFunction(nameVal.AsString(), narg, cb, deterministic); err != nil {
			raiseSqliteError(ctx, err)
		}
		return val.NoneVal()
	}))

	sqliteConnType.Dict.Set(val.InternString("commit"), val.NewBuiltinFuncVal("commit", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		st, ok := getConnState(self)
		if !ok || st.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed database."))
			return val.NoneVal()
		}
		if err := st.db.Commit(); err != nil {
			ctx.Raise(val.NewException(sqliteOperationalErrorType, err.Error()))
			return val.NoneVal()
		}
		return val.NoneVal()
	}))

	sqliteConnType.Dict.Set(val.InternString("rollback"), val.NewBuiltinFuncVal("rollback", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		st, ok := getConnState(self)
		if !ok || st.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed database."))
			return val.NoneVal()
		}
		if err := st.db.Rollback(); err != nil {
			ctx.Raise(val.NewException(sqliteOperationalErrorType, err.Error()))
			return val.NoneVal()
		}
		return val.NoneVal()
	}))

	sqliteConnType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		if id, ok := sqliteConnIDOf(self); ok {
			cleanupSqliteConn(id)
		}
		return val.NoneVal()
	}))

	sqliteConnType.Dict.Set(val.InternString("__enter__"), val.NewBuiltinFuncVal("__enter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		st, ok := getConnState(self)
		if !ok || st.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed database."))
			return val.NoneVal()
		}
		return self
	}))

	sqliteConnType.Dict.Set(val.InternString("__exit__"), val.NewBuiltinFuncVal("__exit__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		st, ok := getConnState(self)
		if !ok || st.isClosed() {
			return val.NoneVal()
		}
		if len(args) > 1 && !args[1].IsNone() {
			_ = st.db.Rollback()
		} else {
			_ = st.db.Commit()
		}
		return val.NoneVal()
	}))

	sqliteConnType.Dict.Set(val.InternString("row_factory"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("row_factory_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st, _ := getConnState(args[0])
			if st != nil {
				st.mu.Lock()
				rf := st.rowFactory
				st.mu.Unlock()
				return rf
			}
			return val.NoneVal()
		}),
		val.NewBuiltinFuncVal("row_factory_set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 1 {
				st, _ := getConnState(args[0])
				if st != nil {
					st.mu.Lock()
					st.rowFactory = args[1]
					st.mu.Unlock()
				}
			}
			return val.NoneVal()
		}),
		val.NoneVal(),
	))

	sqliteConnType.Dict.Set(val.InternString("total_changes"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("total_changes_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st, _ := getConnState(args[0])
			if st != nil {
				return val.Int64Val(st.db.TotalChanges())
			}
			return val.Int64Val(0)
		}),
		val.NoneVal(),
		val.NoneVal(),
	))

	sqliteConnType.Dict.Set(val.InternString("isolation_level"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("isolation_level_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st, _ := getConnState(args[0])
			if st != nil {
				if level, none := st.db.IsolationLevel(); !none {
					return val.NewStringVal(level)
				}
			}
			return val.NoneVal()
		}),
		val.NewBuiltinFuncVal("isolation_level_set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 1 {
				switch {
				case args[1].IsNone():
					if st, _ := getConnState(args[0]); st != nil {
						st.db.SetIsolationLevel("", true)
					}
				case args[1].IsAnyString():
					if st, _ := getConnState(args[0]); st != nil {
						st.db.SetIsolationLevel(args[1].AsString(), false)
					}
				default:
					ctx.Raise(val.NewException(val.TypeErrorType, "isolation_level must be str or None"))
				}
			}
			return val.NoneVal()
		}),
		val.NoneVal(),
	))

	sqliteConnType.Dict.Set(val.InternString("autocommit"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("autocommit_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st, _ := getConnState(args[0])
			if st != nil {
				switch st.db.Autocommit() {
				case 1:
					return val.BoolVal(true)
				case 0:
					return val.BoolVal(false)
				}
			}
			return val.Int64Val(-1)
		}),
		val.NewBuiltinFuncVal("autocommit_set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 1 {
				st, _ := getConnState(args[0])
				v := args[1]
				switch {
				case v.IsBool():
					if st != nil {
						if v.AsBool() {
							st.db.SetAutocommit(1)
						} else {
							st.db.SetAutocommit(0)
						}
					}
				case v.IsInt64():
					n := v.AsInt64()
					if n != -1 && n != 0 && n != 1 {
						ctx.Raise(val.NewException(val.ValueErrorType, "autocommit must be True, False, or sqlite3.LEGACY_TRANSACTION_CONTROL"))
						return val.NoneVal()
					}
					if st != nil {
						st.db.SetAutocommit(int(n))
					}
				default:
					ctx.Raise(val.NewException(val.ValueErrorType, "autocommit must be True, False, or sqlite3.LEGACY_TRANSACTION_CONTROL"))
				}
			}
			return val.NoneVal()
		}),
		val.NoneVal(),
	))

	sqliteConnType.Dict.Set(val.InternString("in_transaction"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("in_transaction_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			st, _ := getConnState(args[0])
			if st != nil {
				return val.BoolVal(st.db.InTransaction())
			}
			return val.BoolVal(false)
		}),
		val.NoneVal(),
		val.NoneVal(),
	))

	// Cursor
	cursorExecFn = val.NewBuiltinFuncVal("execute", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "execute() takes at least 1 argument"))
			return val.NoneVal()
		}
		self := args[0]
		cst, ok := getCursorState(self)
		if !ok || cst.isClosed() || cst.connState.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed cursor."))
			return val.NoneVal()
		}

		if !args[1].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "execute() argument 1 must be str, not "+typeNameOf(args[1])))
			return val.NoneVal()
		}
		sqlStr := args[1].AsString()
		var params []sqlite.Value
		var named map[string]sqlite.Value

		if len(args) >= 3 && !args[2].IsNone() {
			var okBuild bool
			params, named, okBuild = buildSqlBindings(ctx, args[2])
			if !okBuild {
				return val.NoneVal()
			}
		}

		res, err := cst.connState.db.Execute(sqlStr, params, named)
		if err != nil {
			raiseSqliteError(ctx, err)
			return val.NoneVal()
		}

		cst.mu.Lock()
		if res.IsInsert {
			cst.lastRowID = res.LastInsertID
		}
		if res.IsSelect || !res.IsDML {
			cst.rowCount = -1
		} else {
			cst.rowCount = res.RowsAffected
		}

		if len(res.Columns) > 0 {
			var descItems []val.Value
			for _, col := range res.Columns {
				colDesc := val.NewTupleVal(
					val.NewStringVal(col),
					val.NoneVal(),
					val.NoneVal(),
					val.NoneVal(),
					val.NoneVal(),
					val.NoneVal(),
					val.NoneVal(),
				)
				descItems = append(descItems, colDesc)
			}
			cst.description = val.NewTupleVal(descItems...)
			cst.colNames = append([]string(nil), res.Columns...)
			var pyRows [][]val.Value
			for _, r := range res.Rows {
				rowVals := make([]val.Value, len(r))
				for i, v := range r {
					rowVals[i] = sqlToPyValue(v)
				}
				pyRows = append(pyRows, rowVals)
			}
			cst.rawRows = pyRows
			cst.fetchIdx = 0
		} else {
			cst.description = val.NoneVal()
			cst.colNames = nil
			cst.rawRows = nil
			cst.fetchIdx = 0
		}
		cst.mu.Unlock()

		return self
	})
	sqliteCursorType.Dict.Set(val.InternString("execute"), cursorExecFn)

	cursorExecManyFn = val.NewBuiltinFuncVal("executemany", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, "executemany() takes at least 2 arguments"))
			return val.NoneVal()
		}
		self := args[0]
		cst, ok := getCursorState(self)
		if !ok || cst.isClosed() || cst.connState.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed cursor."))
			return val.NoneVal()
		}

		sqlStr := args[1].AsString()
		seq := args[2]
		var items []val.Value
		if seq.IsList() {
			items = seq.AsList().Items
		} else if seq.IsTuple() {
			items = seq.AsTuple().Items
		} else if tpIter := seq.Type().Slots.TpIter; tpIter != nil {
			itVal := tpIter(ctx, seq)
			if itNext := itVal.Type().Slots.TpIterNext; itNext != nil {
				for {
					item, status := itNext(ctx, itVal)
					if status == val.IterExhausted {
						break
					}
					items = append(items, item)
				}
			}
		}

		var totalAffected int64
		for _, paramItem := range items {
			_ = cursorExecFn.AsBuiltinFunc().Fn(ctx, cursorExecFn, []val.Value{self, val.NewStringVal(sqlStr), paramItem}, nil)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if cst.rowCount > 0 {
				totalAffected += cst.rowCount
			}
		}
		cst.rowCount = totalAffected
		return self
	})
	sqliteCursorType.Dict.Set(val.InternString("executemany"), cursorExecManyFn)

	cursorExecScriptFn = val.NewBuiltinFuncVal("executescript", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "executescript() takes at least 1 argument"))
			return val.NoneVal()
		}
		self := args[0]
		cst, ok := getCursorState(self)
		if !ok || cst.isClosed() || cst.connState.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed cursor."))
			return val.NoneVal()
		}
		script := args[1].AsString()
		if err := cst.connState.db.ExecuteScript(script); err != nil {
			raiseSqliteError(ctx, err)
			return val.NoneVal()
		}
		return self
	})
	sqliteCursorType.Dict.Set(val.InternString("executescript"), cursorExecScriptFn)

	cursorFetchOneFn = val.NewBuiltinFuncVal("fetchone", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		cst, ok := getCursorState(self)
		if !ok {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed cursor."))
			return val.NoneVal()
		}
		v, okRow := nextCursorRow(ctx, self, cst)
		if !okRow {
			return val.NoneVal()
		}
		return v
	})
	sqliteCursorType.Dict.Set(val.InternString("fetchone"), cursorFetchOneFn)

	sqliteCursorType.Dict.Set(val.InternString("fetchall"), val.NewBuiltinFuncVal("fetchall", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		cst, ok := getCursorState(self)
		if !ok {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed cursor."))
			return val.NoneVal()
		}
		var out []val.Value
		for {
			v, okRow := nextCursorRow(ctx, self, cst)
			if !okRow {
				break
			}
			out = append(out, v)
			if ctx.HasException() {
				return val.NoneVal()
			}
		}
		if ctx.HasException() {
			return val.NoneVal()
		}
		if out == nil {
			return val.NewListVal()
		}
		return val.NewListVal(out...)
	}))

	sqliteCursorType.Dict.Set(val.InternString("fetchmany"), val.NewBuiltinFuncVal("fetchmany", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		cst, ok := getCursorState(self)
		if !ok {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed cursor."))
			return val.NoneVal()
		}
		cst.mu.Lock()
		size := cst.arraySize
		cst.mu.Unlock()
		if len(args) > 1 {
			n, okNum := sqliteArraySize(ctx, args[1])
			if !okNum {
				return val.NoneVal()
			}
			size = n
		}
		if size <= 0 {
			if size < 0 {
				ctx.Raise(val.NewException(val.ValueErrorType, "Cannot convert negative int"))
				return val.NoneVal()
			}
			return val.NewListVal()
		}
		var out []val.Value
		for len(out) < size {
			v, okRow := nextCursorRow(ctx, self, cst)
			if !okRow {
				break
			}
			out = append(out, v)
			if ctx.HasException() {
				return val.NoneVal()
			}
		}
		if ctx.HasException() {
			return val.NoneVal()
		}
		if out == nil {
			return val.NewListVal()
		}
		return val.NewListVal(out...)
	}))

	sqliteCursorType.Dict.Set(val.InternString("close"), val.NewBuiltinFuncVal("close", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		if id, ok := sqliteCursorIDOf(self); ok {
			cleanupSqliteCursor(id)
		}
		return val.NoneVal()
	}))

	sqliteCursorType.Slots.TpIter = func(ctx *val.ExecContext, o val.Value) val.Value {
		return o
	}
	sqliteCursorType.Slots.TpIterNext = func(ctx *val.ExecContext, o val.Value) (val.Value, val.IterStatus) {
		cst, ok := getCursorState(o)
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Cursor' object"))
			return val.NoneVal(), val.IterError
		}
		v, okRow := nextCursorRow(ctx, o, cst)
		if !okRow {
			if ctx.HasException() {
				return val.NoneVal(), val.IterError
			}
			return val.NoneVal(), val.IterExhausted
		}
		if ctx.HasException() {
			return val.NoneVal(), val.IterError
		}
		return v, val.IterYielded
	}
	sqliteCursorType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return args[0]
	}))
	sqliteCursorType.Dict.Set(val.InternString("__next__"), val.NewBuiltinFuncVal("__next__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		res := cursorFetchOneFn.AsBuiltinFunc().Fn(ctx, cursorFetchOneFn, args, nil)
		if ctx.HasException() {
			return val.NoneVal()
		}
		if res.IsNone() {
			ctx.Raise(val.NewStopIteration(val.NoneVal()))
		}
		return res
	}))

	sqliteCursorType.Dict.Set(val.InternString("description"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("description_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if cst, ok := getCursorState(args[0]); ok {
				cst.mu.Lock()
				defer cst.mu.Unlock()
				return cst.description
			}
			return val.NoneVal()
		}),
		val.NoneVal(),
		val.NoneVal(),
	))

	sqliteCursorType.Dict.Set(val.InternString("lastrowid"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("lastrowid_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if cst, ok := getCursorState(args[0]); ok {
				cst.mu.Lock()
				defer cst.mu.Unlock()
				return val.Int64Val(cst.lastRowID)
			}
			return val.NoneVal()
		}),
		val.NoneVal(),
		val.NoneVal(),
	))

	sqliteCursorType.Dict.Set(val.InternString("rowcount"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("rowcount_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if cst, ok := getCursorState(args[0]); ok {
				cst.mu.Lock()
				defer cst.mu.Unlock()
				return val.Int64Val(cst.rowCount)
			}
			return val.Int64Val(-1)
		}),
		val.NoneVal(),
		val.NoneVal(),
	))

	sqliteCursorType.Dict.Set(val.InternString("arraysize"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("arraysize_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if cst, ok := getCursorState(args[0]); ok {
				cst.mu.Lock()
				defer cst.mu.Unlock()
				return val.Int64Val(int64(cst.arraySize))
			}
			return val.Int64Val(1)
		}),
		val.NewBuiltinFuncVal("arraysize_set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 1 {
				n, okNum := sqliteArraySize(ctx, args[1])
				if !okNum {
					return val.NoneVal()
				}
				if cst, ok := getCursorState(args[0]); ok {
					cst.mu.Lock()
					cst.arraySize = n
					cst.mu.Unlock()
				}
			}
			return val.NoneVal()
		}),
		val.NoneVal(),
	))

	sqliteCursorType.Dict.Set(val.InternString("row_factory"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("cursor_row_factory_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if cst, ok := getCursorState(args[0]); ok {
				cst.mu.Lock()
				defer cst.mu.Unlock()
				if cst.hasRowFactory {
					return cst.rowFactory
				}
				cst.connState.mu.Lock()
				rf := cst.connState.rowFactory
				cst.connState.mu.Unlock()
				return rf
			}
			return val.NoneVal()
		}),
		val.NewBuiltinFuncVal("cursor_row_factory_set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 1 {
				if cst, ok := getCursorState(args[0]); ok {
					cst.mu.Lock()
					cst.rowFactory = args[1]
					cst.hasRowFactory = true
					cst.mu.Unlock()
				}
			}
			return val.NoneVal()
		}),
		val.NoneVal(),
	))

	sqliteCursorType.Dict.Set(val.InternString("connection"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("connection_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if cst, ok := getCursorState(args[0]); ok {
				return cst.conn
			}
			return val.NoneVal()
		}),
		val.NoneVal(),
		val.NoneVal(),
	))

	// Row (sqlite3.Row)
	// Native slot implementations shared by TypeSlots and the Dict dunders
	// below. Dict fns must call these directly: after SyncDunderSlots the
	// Slots hold wrappers that redispatch through the Dict, so calling
	// Slots from a Dict fn would recurse forever.
	rowSqLen := func(ctx *val.ExecContext, o val.Value) int64 {
		if rst, ok := getRowState(o); ok {
			return int64(len(rst.values))
		}
		return 0
	}
	rowMpSubscript := func(ctx *val.ExecContext, o, key val.Value) val.Value {
		rst, ok := getRowState(o)
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Row' object"))
			return val.NoneVal()
		}
		if key.IsSlice() {
			sl := key.AsSlice()
			start, _, step, sliceLen, err := val.NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(rst.values))
			if err != nil {
				ctx.Raise(val.NewException(val.TypeErrorType, "slice indices must be integers or None"))
				return val.NoneVal()
			}
			out := make([]val.Value, 0, sliceLen)
			idx := start
			for range sliceLen {
				out = append(out, rst.values[idx])
				idx += step
			}
			return val.NewTupleVal(out...)
		}
		if key.IsInt64() {
			idx := int(key.AsInt64())
			if idx < 0 {
				idx += len(rst.values)
			}
			if idx < 0 || idx >= len(rst.values) {
				ctx.Raise(val.NewException(val.IndexErrorType, "Row index out of range"))
				return val.NoneVal()
			}
			return rst.values[idx]
		}
		if key.IsAnyString() {
			kLower := strings.ToLower(key.AsString())
			for i, c := range rst.colNames {
				if strings.ToLower(c) == kLower {
					return rst.values[i]
				}
			}
			ctx.Raise(val.NewException(val.IndexErrorType, "No item with that key"))
			return val.NoneVal()
		}
		ctx.Raise(val.NewException(val.IndexErrorType, "Row index must be integer or string"))
		return val.NoneVal()
	}
	rowTpIter := func(ctx *val.ExecContext, o val.Value) val.Value {
		rst, ok := getRowState(o)
		if !ok {
			return val.NewIterVal(val.NewTupleVal())
		}
		return val.NewIterVal(val.NewTupleVal(rst.values...))
	}
	sqliteRowType.Slots.SqLen = rowSqLen
	sqliteRowType.Slots.MpSubscript = rowMpSubscript
	sqliteRowType.Slots.TpIter = rowTpIter

	sqliteRowType.Dict.Set(val.InternString("keys"), val.NewBuiltinFuncVal("keys", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		rst, ok := getRowState(args[0])
		if !ok {
			return val.NewListVal()
		}
		var keyVals []val.Value
		for _, k := range rst.colNames {
			keyVals = append(keyVals, val.NewStringVal(k))
		}
		return val.NewListVal(keyVals...)
	}))

	sqliteRowType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return rowTpIter(ctx, args[0])
	}))

	sqliteRowType.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal("__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "__getitem__() takes exactly 1 argument"))
			return val.NoneVal()
		}
		return rowMpSubscript(ctx, args[0], args[1])
	}))

	sqliteRowType.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal("__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(rowSqLen(ctx, args[0]))
	}))

	sqliteRowType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if rst, ok := getRowState(args[0]); ok {
			return val.NewStringVal(fmt.Sprintf("<sqlite3.Row object at %p>", rst))
		}
		return val.NewStringVal("<sqlite3.Row object>")
	}))

	sqliteRowType.Dict.Set(val.InternString("__eq__"), val.NewBuiltinFuncVal("__eq__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return val.NotImplementedVal()
		}
		a, ok := getRowState(args[0])
		if !ok {
			return val.NotImplementedVal()
		}
		b, ok := getRowState(args[1])
		if !ok {
			return val.NotImplementedVal()
		}
		if len(a.values) != len(b.values) {
			return val.BoolVal(false)
		}
		for i := range a.values {
			if !val.RichCompare(ctx, a.values[i], b.values[i], val.CmpEQ).IsTruthy() {
				return val.BoolVal(false)
			}
		}
		return val.BoolVal(true)
	}))

	sqliteRowType.Dict.Set(val.InternString("__ne__"), val.NewBuiltinFuncVal("__ne__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return val.NotImplementedVal()
		}
		a, ok := getRowState(args[0])
		if !ok {
			return val.NotImplementedVal()
		}
		b, ok := getRowState(args[1])
		if !ok {
			return val.NotImplementedVal()
		}
		if len(a.values) != len(b.values) {
			return val.BoolVal(true)
		}
		for i := range a.values {
			if !val.RichCompare(ctx, a.values[i], b.values[i], val.CmpEQ).IsTruthy() {
				return val.BoolVal(true)
			}
		}
		return val.BoolVal(false)
	}))

	sqliteRowType.Dict.Set(val.InternString("__hash__"), val.NewBuiltinFuncVal("__hash__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		rst, ok := getRowState(args[0])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Row' object"))
			return val.NoneVal()
		}
		return sqliteRowHash(ctx, rst)
	}))

	sqliteRowType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "Row() takes at least 2 arguments"))
			return val.NoneVal()
		}
		cur := args[0]
		tup := args[1]
		var colNames []string
		if cst, ok := getCursorState(cur); ok {
			if cst.description.IsTuple() {
				for _, d := range cst.description.AsTuple().Items {
					if d.IsTuple() && len(d.AsTuple().Items) > 0 {
						colNames = append(colNames, d.AsTuple().Items[0].AsString())
					}
				}
			}
		}
		var values []val.Value
		if tup.IsTuple() {
			values = append([]val.Value(nil), tup.AsTuple().Items...)
		} else if tup.IsList() {
			values = append([]val.Value(nil), tup.AsList().Items...)
		}
		return newSqliteRowInst(colNames, values)
	}

	// Publish Dict dunders (__eq__/__ne__/__hash__/__iter__/__next__/
	// __len__/__getitem__) into the cached TypeSlots so operators dispatch
	// to them. Direct fast-path Slots assigned above stay intact for slots
	// without a Dict dunder.
	sqliteConnType.SyncDunderSlots()
	sqliteCursorType.SyncDunderSlots()
	sqliteRowType.SyncDunderSlots()
}

// sqliteRowHash hashes a Row like the tuple of its values.
//
//go:noinline
func sqliteRowHash(ctx *val.ExecContext, rst *sqliteRowNative) val.Value {
	tup := val.NewTupleVal(append([]val.Value(nil), rst.values...)...)
	h, exc, ok := val.TryHashValue(ctx, tup)
	if !ok {
		ctx.Raise(exc)
		return val.NoneVal()
	}
	return val.Int64Val(int64(h))
}

func getConnState(self val.Value) (*sqliteConnState, bool) {
	id, ok := sqliteConnIDOf(self)
	if !ok {
		return nil, false
	}
	if v, ok := sqliteConnByID.Load(id); ok {
		return v.(*sqliteConnState), true
	}
	return nil, false
}

func getCursorState(self val.Value) (*sqliteCursorState, bool) {
	id, ok := sqliteCursorIDOf(self)
	if !ok {
		return nil, false
	}
	if v, ok := sqliteCursorByID.Load(id); ok {
		return v.(*sqliteCursorState), true
	}
	return nil, false
}

func getRowState(self val.Value) (*sqliteRowNative, bool) {
	if !self.IsInstance() {
		return nil, false
	}
	nat := (*sqliteRowNative)(val.AsPointer(self))
	if nat.inst.Header.Type != sqliteRowType {
		return nil, false
	}
	return nat, true
}

// sqliteEffectiveRowFactoryLocked returns the cursor override if set,
// otherwise the connection row_factory. Callers must hold cst.mu; no Python
// code runs while the lock is held.
//
//go:noinline
func sqliteEffectiveRowFactoryLocked(cst *sqliteCursorState) val.Value {
	if cst.hasRowFactory {
		return cst.rowFactory
	}
	cst.connState.mu.Lock()
	rf := cst.connState.rowFactory
	cst.connState.mu.Unlock()
	return rf
}

// buildCursorRow formats a fetched row with the given factory. No mutex is
// held here, so invoking a custom Python row_factory is safe.
//
//go:noinline
func buildCursorRow(ctx *val.ExecContext, curVal val.Value, cst *sqliteCursorState, colNames []string, rowVals []val.Value, factory val.Value) val.Value {
	tup := val.NewTupleVal(rowVals...)
	if factory.IsNone() || factory.HeaderPtr() == nil {
		return tup
	}
	if factory.IsType() && factory.AsType() == sqliteRowType {
		return newSqliteRowInst(colNames, rowVals)
	}
	// Custom row factory: call rf(cursor, tuple)
	if ctx != nil {
		if tpCall := factory.Type().Slots.TpCall; tpCall != nil {
			return tpCall(ctx, factory, []val.Value{curVal, tup}, nil)
		}
	}
	return tup
}

// nextCursorRow pops the next pending row and formats it. All mutexes are
// released before any custom Python row_factory runs, so zero mutexes are
// held across Python callbacks. okRow is false on exhaustion or error;
// check ctx.HasException to distinguish them.
//
//go:noinline
func nextCursorRow(ctx *val.ExecContext, self val.Value, cst *sqliteCursorState) (row val.Value, okRow bool) {
	cst.mu.Lock()
	if cst.closed {
		cst.mu.Unlock()
		ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed cursor."))
		return val.NoneVal(), false
	}
	if cst.fetchIdx >= len(cst.rawRows) {
		cst.mu.Unlock()
		return val.NoneVal(), false
	}
	raw := cst.rawRows[cst.fetchIdx]
	cst.fetchIdx++
	cols := cst.colNames
	factory := sqliteEffectiveRowFactoryLocked(cst)
	cst.mu.Unlock()
	return buildCursorRow(ctx, self, cst, cols, raw, factory), true
}

// sqliteArraySize validates a fetchmany/arraysize size via __index__.
//
//go:noinline
func sqliteArraySize(ctx *val.ExecContext, v val.Value) (int, bool) {
	if v.IsInt64() || v.IsBool() {
		return int(v.AsInt64()), true
	}
	if t := v.Type(); t != nil && !v.IsAnyString() {
		if fn, _, ok := t.LookupMRO(val.InternString("__index__")); ok && ctx != nil {
			r := ctx.Invoke1(fn, v)
			if ctx.HasException() {
				return 0, false
			}
			if r.IsInt64() || r.IsBool() {
				return int(r.AsInt64()), true
			}
		}
	}
	ctx.Raise(val.NewException(val.TypeErrorType, "'"+typeNameOf(v)+"' object cannot be interpreted as an integer"))
	return 0, false
}

// buildSqlBindings converts the execute() parameters argument into sqlite
// values. Sequences supply positional bindings; dicts supply named ones;
// str/bytes iterate like other sequences. Failures raise and return false.
//
//go:noinline
func buildSqlBindings(ctx *val.ExecContext, pArg val.Value) ([]sqlite.Value, map[string]sqlite.Value, bool) {
	switch {
	case pArg.IsTuple():
		var params []sqlite.Value
		for i, it := range pArg.AsTuple().Items {
			v, ok := pyToSqlValue(ctx, it, i+1)
			if !ok {
				return nil, nil, false
			}
			params = append(params, v)
		}
		return params, nil, true
	case pArg.IsList():
		var params []sqlite.Value
		for i, it := range pArg.AsList().Items {
			v, ok := pyToSqlValue(ctx, it, i+1)
			if !ok {
				return nil, nil, false
			}
			params = append(params, v)
		}
		return params, nil, true
	case pArg.IsDict():
		named := make(map[string]sqlite.Value)
		pArg.AsDict().EnsureCombined()
		idx := 1
		for _, entry := range pArg.AsDict().Entries {
			if !entry.Active {
				continue
			}
			v, ok := pyToSqlValue(ctx, entry.Value, idx)
			if !ok {
				return nil, nil, false
			}
			named[entry.Key.AsString()] = v
			idx++
		}
		return nil, named, true
	case pArg.IsAnyString():
		s := pArg.AsString()
		var params []sqlite.Value
		idx := 1
		for _, r := range s {
			v, ok := pyToSqlValue(ctx, val.NewStringVal(string(r)), idx)
			if !ok {
				return nil, nil, false
			}
			params = append(params, v)
			idx++
		}
		return params, nil, true
	case pArg.IsBytes():
		var params []sqlite.Value
		idx := 1
		for _, b := range pArg.AsBytes().Data {
			v, ok := pyToSqlValue(ctx, val.Int64Val(int64(b)), idx)
			if !ok {
				return nil, nil, false
			}
			params = append(params, v)
			idx++
		}
		return params, nil, true
	case pArg.IsByteArray():
		var params []sqlite.Value
		idx := 1
		for _, b := range pArg.AsByteArray().Data {
			v, ok := pyToSqlValue(ctx, val.Int64Val(int64(b)), idx)
			if !ok {
				return nil, nil, false
			}
			params = append(params, v)
			idx++
		}
		return params, nil, true
	default:
		ctx.Raise(val.NewException(sqliteProgrammingErrorType, "parameters are of unsupported type"))
		return nil, nil, false
	}
}

// pyToSqlValue converts one bound parameter, raising ProgrammingError for
// unsupported types. index is the 1-based parameter position for messages.
//
//go:noinline
func pyToSqlValue(ctx *val.ExecContext, v val.Value, index int) (sqlite.Value, bool) {
	if v.IsNone() || v.HeaderPtr() == nil {
		return nil, true
	}
	if v.IsBool() {
		if v.AsBool() {
			return int64(1), true
		}
		return int64(0), true
	}
	if v.IsInt64() {
		return v.AsInt64(), true
	}
	if v.IsFloat64() {
		return v.AsFloat64(), true
	}
	if v.IsAnyString() {
		return v.AsString(), true
	}
	if v.IsBytes() {
		return v.AsBytes().Data, true
	}
	if v.IsByteArray() {
		return v.AsByteArray().Data, true
	}
	if v.Type() == val.BigIntType {
		if bi := val.ToBigInt(v); bi.IsInt64() {
			return bi.Int64(), true
		}
	}
	ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Error binding parameter "+itoa(index)+": type '"+typeNameOf(v)+"' is not supported"))
	return nil, false
}

func sqlToPyValue(v sqlite.Value) val.Value {
	if v == nil {
		return val.NoneVal()
	}
	switch valTyped := v.(type) {
	case int64:
		return val.Int64Val(valTyped)
	case int:
		return val.Int64Val(int64(valTyped))
	case float64:
		return val.Float64Val(valTyped)
	case string:
		return val.NewStringVal(valTyped)
	case []byte:
		return val.NewBytesVal(valTyped)
	case bool:
		return val.BoolVal(valTyped)
	default:
		return val.NewStringVal(fmt.Sprint(valTyped))
	}
}
