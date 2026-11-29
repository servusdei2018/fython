package vm

import (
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
	mu          sync.Mutex
	conn        val.Value
	connState   *sqliteConnState
	lastRowID   int64
	rowCount    int64
	description val.Value
	rows        []val.Value
	fetchIdx    int
	arraySize   int
	closed      bool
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
		st.rows = nil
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

	// Module functions
	mod.Dict.Set(val.InternString("connect"), val.NewModuleFuncVal("connect", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "connect() missing required argument 'database'"))
			return val.NoneVal()
		}
		path := args[0].AsString()
		db, err := sqlite.Open(path)
		if err != nil {
			ctx.Raise(val.NewException(sqliteOperationalErrorType, err.Error()))
			return val.NoneVal()
		}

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
		if !st.db.InTransaction() {
			_ = st.db.Begin()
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
				return val.Int64Val(st.db.RowsAffected())
			}
			return val.Int64Val(0)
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

		sqlStr := args[1].AsString()
		var params []sqlite.Value
		var named map[string]sqlite.Value

		if len(args) >= 3 && !args[2].IsNone() {
			pArg := args[2]
			switch {
			case pArg.IsTuple():
				for _, it := range pArg.AsTuple().Items {
					params = append(params, pyToSqlValue(it))
				}
			case pArg.IsList():
				for _, it := range pArg.AsList().Items {
					params = append(params, pyToSqlValue(it))
				}
			case pArg.IsDict():
				named = make(map[string]sqlite.Value)
				pArg.AsDict().EnsureCombined()
				for _, entry := range pArg.AsDict().Entries {
					if entry.Active {
						kStr := entry.Key.AsString()
						named[kStr] = pyToSqlValue(entry.Value)
					}
				}
			}
		}

		res, err := cst.connState.db.Execute(sqlStr, params, named)
		if err != nil {
			raiseSqliteError(ctx, err)
			return val.NoneVal()
		}

		cst.lastRowID = res.LastInsertID
		cst.rowCount = res.RowsAffected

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

			var pyRows []val.Value
			for _, r := range res.Rows {
				rowVals := make([]val.Value, len(r))
				for i, v := range r {
					rowVals[i] = sqlToPyValue(v)
				}
				pyRows = append(pyRows, formatRow(ctx, self, cst, res.Columns, rowVals))
			}
			cst.rows = pyRows
			cst.fetchIdx = 0
		} else {
			cst.description = val.NoneVal()
			cst.rows = nil
			cst.fetchIdx = 0
		}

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
		if !ok || cst.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed cursor."))
			return val.NoneVal()
		}
		if cst.fetchIdx >= len(cst.rows) {
			return val.NoneVal()
		}
		r := cst.rows[cst.fetchIdx]
		cst.fetchIdx++
		return r
	})
	sqliteCursorType.Dict.Set(val.InternString("fetchone"), cursorFetchOneFn)

	sqliteCursorType.Dict.Set(val.InternString("fetchall"), val.NewBuiltinFuncVal("fetchall", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		cst, ok := getCursorState(self)
		if !ok || cst.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed cursor."))
			return val.NoneVal()
		}
		if cst.fetchIdx >= len(cst.rows) {
			return val.NewListVal()
		}
		remaining := cst.rows[cst.fetchIdx:]
		cst.fetchIdx = len(cst.rows)
		return val.NewListVal(remaining...)
	}))

	sqliteCursorType.Dict.Set(val.InternString("fetchmany"), val.NewBuiltinFuncVal("fetchmany", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		cst, ok := getCursorState(self)
		if !ok || cst.isClosed() {
			ctx.Raise(val.NewException(sqliteProgrammingErrorType, "Cannot operate on a closed cursor."))
			return val.NoneVal()
		}
		size := cst.arraySize
		if len(args) > 1 && args[1].IsInt64() {
			size = int(args[1].AsInt64())
		}
		if size <= 0 || cst.fetchIdx >= len(cst.rows) {
			return val.NewListVal()
		}
		end := min(cst.fetchIdx+size, len(cst.rows))
		res := cst.rows[cst.fetchIdx:end]
		cst.fetchIdx = end
		return val.NewListVal(res...)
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
	sqliteCursorType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return args[0]
	}))
	sqliteCursorType.Dict.Set(val.InternString("__next__"), val.NewBuiltinFuncVal("__next__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		res := cursorFetchOneFn.AsBuiltinFunc().Fn(ctx, cursorFetchOneFn, args, nil)
		if res.IsNone() {
			ctx.Raise(val.NewStopIteration(val.NoneVal()))
		}
		return res
	}))

	sqliteCursorType.Dict.Set(val.InternString("description"), val.NewPropertyVal(
		val.NewBuiltinFuncVal("description_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if cst, ok := getCursorState(args[0]); ok {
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
				return val.Int64Val(cst.rowCount)
			}
			return val.Int64Val(-1)
		}),
		val.NoneVal(),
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
	sqliteRowType.Slots.SqLen = func(ctx *val.ExecContext, o val.Value) int64 {
		if rst, ok := getRowState(o); ok {
			return int64(len(rst.values))
		}
		return 0
	}
	sqliteRowType.Slots.MpSubscript = func(ctx *val.ExecContext, o, key val.Value) val.Value {
		rst, ok := getRowState(o)
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'Row' object"))
			return val.NoneVal()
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

	sqliteRowType.Slots.TpIter = func(ctx *val.ExecContext, o val.Value) val.Value {
		rst, ok := getRowState(o)
		if !ok {
			return val.NewIterVal(val.NewTupleVal())
		}
		return val.NewIterVal(val.NewTupleVal(rst.values...))
	}
	sqliteRowType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return sqliteRowType.Slots.TpIter(ctx, args[0])
	}))

	sqliteRowType.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal("__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "__getitem__() takes exactly 1 argument"))
			return val.NoneVal()
		}
		return sqliteRowType.Slots.MpSubscript(ctx, args[0], args[1])
	}))

	sqliteRowType.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal("__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(sqliteRowType.Slots.SqLen(ctx, args[0]))
	}))

	sqliteRowType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewStringVal("<sqlite3.Row object>")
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

func formatRow(ctx *val.ExecContext, curVal val.Value, cst *sqliteCursorState, colNames []string, rowVals []val.Value) val.Value {
	tup := val.NewTupleVal(rowVals...)
	cst.connState.mu.Lock()
	rf := cst.connState.rowFactory
	cst.connState.mu.Unlock()
	if rf.IsNone() || rf.HeaderPtr() == nil {
		return tup
	}
	if rf.IsType() && rf.AsType() == sqliteRowType {
		return newSqliteRowInst(colNames, rowVals)
	}
	// Custom row factory: call rf(cursor, tuple)
	if ctx != nil {
		if tpCall := rf.Type().Slots.TpCall; tpCall != nil {
			return tpCall(ctx, rf, []val.Value{curVal, tup}, nil)
		}
	}
	return tup
}

func pyToSqlValue(v val.Value) sqlite.Value {
	if v.IsNone() || v.HeaderPtr() == nil {
		return nil
	}
	if v.IsInt64() {
		return v.AsInt64()
	}
	if v.IsFloat64() {
		return v.AsFloat64()
	}
	if v.IsBool() {
		return v.AsBool()
	}
	if v.IsAnyString() {
		return v.AsString()
	}
	if v.IsBytes() {
		return v.AsBytes().Data
	}
	if v.IsByteArray() {
		return v.AsByteArray().Data
	}
	return v.String()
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
		return val.NewStringVal(valTyped.(string))
	}
}
