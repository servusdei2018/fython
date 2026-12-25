package sqlite

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
)

// Value represents a dynamic SQLite value: nil, int64, float64, string, []byte, bool.
type Value = any

// Column represents a column metadata in a table.
type Column struct {
	Name       string
	Type       string
	PrimaryKey bool
	AutoInc    bool
	Unique     bool
}

// Table holds in-memory rows and schema for a relational table.
type Table struct {
	Name          string
	Columns       []Column
	ColIndex      map[string]int
	Rows          [][]Value
	NextAutoInc   int64
	PKCol         int
	PKIndex       map[Value]int
	UniqueIndices map[int]map[Value]int
}

// savepoint holds a named nested-transaction snapshot.
type savepoint struct {
	name         string
	tables       map[string]*Table
	lastInsertID int64
	rowsAffected int64
}

// DB represents an embedded SQLite database instance (in-memory or file-backed).
type DB struct {
	mu               sync.RWMutex
	path             string
	tables           map[string]*Table
	snapshot         map[string]*Table // for transaction rollback
	snapLastInsertID int64
	snapRowsAffected int64
	inTx             bool
	txExplicit       bool // transaction started by explicit BEGIN
	txSaveRoot       bool // transaction started by a SAVEPOINT
	autoCommit       bool
	lastInsertID     int64
	rowsAffected     int64
	totalChanges     int64
	savepoints       []savepoint
	// isolationLevel is "" (legacy deferred), "DEFERRED", "IMMEDIATE",
	// "EXCLUSIVE", or none when isolationNone is true (autocommit).
	isolationLevel string
	isolationNone  bool
	// scriptMode suppresses implicit transactions inside executescript.
	scriptMode bool
	// autocommit mirrors sqlite3 autocommit: -1 legacy (default), 0 off, 1 on.
	autocommit int
	// stmtCache is a bounded cache of parsed statement plans keyed by the
	// trimmed single-statement SQL text. Capped to stmtCacheCap entries with
	// FIFO eviction so repeated parameterized statements skip re-tokenizing.
	stmtCache map[string]*stmtPlan
	stmtOrder []string
	// udfs stores connection-registered scalar user-defined functions keyed by
	// lower-cased SQL name and arity (exact narg >= 0 or variadic -1).
	udfs map[udfKey]udfEntry
}

// ScalarFunc is a pure-Go scalar SQL user-defined function callback.
type ScalarFunc func(args []Value) (Value, error)

type udfKey struct {
	name string
	narg int
}

type udfEntry struct {
	fn            ScalarFunc
	deterministic bool
}

// CreateFunction registers, overwrites, or removes (fn == nil) a scalar SQL UDF.
// Name matching is ASCII case-insensitive. narg must be in [-1, 127], where -1
// denotes a variadic function matching any arity when no exact entry exists.
func (db *DB) CreateFunction(name string, narg int, fn ScalarFunc, deterministic bool) error {
	if narg < -1 || narg > 127 {
		return errors.New("NotSupportedError: number of arguments must be between -1 and 127")
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	key := udfKey{name: strings.ToLower(name), narg: narg}
	if fn == nil {
		delete(db.udfs, key)
		return nil
	}
	if db.udfs == nil {
		db.udfs = make(map[udfKey]udfEntry)
	}
	db.udfs[key] = udfEntry{fn: fn, deterministic: deterministic}
	return nil
}

func (db *DB) lookupUDF(name string, argc int) (udfEntry, bool) {
	if len(db.udfs) == 0 {
		return udfEntry{}, false
	}
	lower := strings.ToLower(name)
	if entry, ok := db.udfs[udfKey{name: lower, narg: argc}]; ok {
		return entry, true
	}
	if entry, ok := db.udfs[udfKey{name: lower, narg: -1}]; ok {
		return entry, true
	}
	return udfEntry{}, false
}

// Result represents the outcome of an executed SQL query or command.
type Result struct {
	Columns      []string
	Rows         [][]Value
	LastInsertID int64
	RowsAffected int64
	IsSelect     bool
	IsInsert     bool
	IsDML        bool
}

// Open creates or opens a database at path (":memory:" for transient in-memory).
func Open(path string) (*DB, error) {
	db := &DB{
		path:       path,
		tables:     make(map[string]*Table),
		autoCommit: true,
		autocommit: -1,
		stmtCache:  make(map[string]*stmtPlan),
	}

	if path != "" && path != ":memory:" {
		if err := db.loadFile(); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}

	return db, nil
}

// Close flushes data to disk if file-backed and closes the database.
func (db *DB) Close() error {
	db.mu.Lock()
	defer db.mu.Unlock()

	if db.path != "" && db.path != ":memory:" {
		return db.saveFile()
	}
	return nil
}

type fileStorage struct {
	Tables map[string]*TableData `json:"tables"`
}

type TableData struct {
	Name        string    `json:"name"`
	Columns     []Column  `json:"columns"`
	Rows        [][]Value `json:"rows"`
	NextAutoInc int64     `json:"next_auto_inc"`
}

func (db *DB) loadFile() error {
	data, err := os.ReadFile(db.path)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	var storage fileStorage
	if err := json.Unmarshal(data, &storage); err != nil {
		return err
	}
	for name, td := range storage.Tables {
		tbl := &Table{
			Name:        td.Name,
			Columns:     td.Columns,
			ColIndex:    make(map[string]int),
			Rows:        td.Rows,
			NextAutoInc: td.NextAutoInc,
			PKCol:       -1,
		}
		for i, c := range td.Columns {
			tbl.ColIndex[strings.ToLower(c.Name)] = i
		}
		tbl.initIndices()
		tbl.rebuildIndices()
		db.tables[strings.ToLower(name)] = tbl
	}
	return nil
}

func (db *DB) saveFile() error {
	storage := fileStorage{Tables: make(map[string]*TableData)}
	for name, tbl := range db.tables {
		storage.Tables[name] = &TableData{
			Name:        tbl.Name,
			Columns:     tbl.Columns,
			Rows:        tbl.Rows,
			NextAutoInc: tbl.NextAutoInc,
		}
	}
	data, err := json.MarshalIndent(storage, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(db.path, data, 0644)
}

func (db *DB) cloneTables() map[string]*Table {
	clone := make(map[string]*Table, len(db.tables))
	for name, tbl := range db.tables {
		newTbl := &Table{
			Name:        tbl.Name,
			Columns:     append([]Column(nil), tbl.Columns...),
			ColIndex:    make(map[string]int, len(tbl.ColIndex)),
			Rows:        make([][]Value, len(tbl.Rows)),
			NextAutoInc: tbl.NextAutoInc,
			PKCol:       tbl.PKCol,
		}
		maps.Copy(newTbl.ColIndex, tbl.ColIndex)
		for i, r := range tbl.Rows {
			newTbl.Rows[i] = append([]Value(nil), r...)
		}
		if tbl.PKIndex != nil {
			newTbl.PKIndex = make(map[Value]int, len(tbl.PKIndex))
			maps.Copy(newTbl.PKIndex, tbl.PKIndex)
		}
		if tbl.UniqueIndices != nil {
			newTbl.UniqueIndices = make(map[int]map[Value]int, len(tbl.UniqueIndices))
			for col, m := range tbl.UniqueIndices {
				nm := make(map[Value]int, len(m))
				maps.Copy(nm, m)
				newTbl.UniqueIndices[col] = nm
			}
		}
		clone[name] = newTbl
	}
	return clone
}

// Begin starts an explicit transaction.
func (db *DB) Begin() error {
	db.mu.Lock()
	defer db.mu.Unlock()

	if db.inTx {
		return errors.New("OperationalError: cannot start a transaction within a transaction")
	}
	db.snapshot = db.cloneTables()
	db.snapLastInsertID = db.lastInsertID
	db.snapRowsAffected = db.rowsAffected
	db.inTx = true
	db.txExplicit = true
	db.txSaveRoot = false
	return nil
}

// Commit commits the active transaction.
func (db *DB) Commit() error {
	db.mu.Lock()
	defer db.mu.Unlock()

	if !db.inTx {
		return nil
	}
	db.snapshot = nil
	db.savepoints = nil
	db.inTx = false
	db.txExplicit = false
	db.txSaveRoot = false
	if db.path != "" && db.path != ":memory:" {
		return db.saveFile()
	}
	return nil
}

// Rollback rolls back changes made since the transaction started.
func (db *DB) Rollback() error {
	db.mu.Lock()
	defer db.mu.Unlock()

	if !db.inTx {
		return nil
	}
	if db.snapshot != nil {
		db.tables = db.snapshot
		db.snapshot = nil
	}
	db.savepoints = nil
	db.inTx = false
	db.txExplicit = false
	db.txSaveRoot = false
	db.lastInsertID = db.snapLastInsertID
	db.rowsAffected = db.snapRowsAffected
	db.clearStmtCache()
	// totalChanges is intentionally cumulative: rolled-back changes still count.
	return nil
}

// InTransaction reports whether a transaction is active.
func (db *DB) InTransaction() bool {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.inTx
}

// LastInsertID returns the ROWID of the most recently inserted row.
func (db *DB) LastInsertID() int64 {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.lastInsertID
}

// RowsAffected returns the number of rows modified by the most recent statement.
func (db *DB) RowsAffected() int64 {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.rowsAffected
}

// TotalChanges reports the cumulative number of rows modified.
func (db *DB) TotalChanges() int64 {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.totalChanges
}

// SetIsolationLevel sets the transaction isolation level; none selects
// autocommit mode (isolation_level=None).
func (db *DB) SetIsolationLevel(level string, none bool) {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.isolationLevel = level
	db.isolationNone = none
}

// IsolationLevel returns the current isolation level and whether it is None.
func (db *DB) IsolationLevel() (string, bool) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.isolationLevel, db.isolationNone
}

// SetAutocommit sets the autocommit mode: -1 legacy (default), 0 off, 1 on.
func (db *DB) SetAutocommit(v int) {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.autocommit = v
}

// Autocommit returns the current autocommit setting.
func (db *DB) Autocommit() int {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.autocommit
}

// effectiveAutocommit reports whether DML runs without an implicit transaction.
// Callers must hold db.mu.
func (db *DB) effectiveAutocommit() bool {
	return db.isolationNone || db.autocommit == 1
}

// ensureImplicitTx opens a legacy implicit transaction before DML unless in
// autocommit mode, inside executescript, or already inside a transaction.
// Callers must hold db.mu.
func (db *DB) ensureImplicitTx() {
	if db.inTx || db.scriptMode || db.effectiveAutocommit() {
		return
	}
	db.snapshot = db.cloneTables()
	db.snapLastInsertID = db.lastInsertID
	db.snapRowsAffected = db.rowsAffected
	db.inTx = true
	db.txExplicit = false
	db.txSaveRoot = false
}

// Savepoint creates a named nested-transaction snapshot.
// Callers must hold db.mu.
func (db *DB) Savepoint(name string) {
	if !db.inTx {
		db.snapshot = db.cloneTables()
		db.snapLastInsertID = db.lastInsertID
		db.snapRowsAffected = db.rowsAffected
		db.inTx = true
		db.txExplicit = false
		db.txSaveRoot = true
	}
	db.savepoints = append(db.savepoints, savepoint{
		name:         name,
		tables:       db.cloneTables(),
		lastInsertID: db.lastInsertID,
		rowsAffected: db.rowsAffected,
	})
}

// Release destroys a savepoint; releasing the outermost savepoint of a
// savepoint-rooted transaction commits it. Callers must hold db.mu.
func (db *DB) Release(name string) error {
	idx := -1
	for i, sp := range slices.Backward(db.savepoints) {
		if sp.name == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		return errors.New("OperationalError: no such savepoint: " + name)
	}
	db.savepoints = db.savepoints[:idx]
	if len(db.savepoints) == 0 && db.inTx && db.txSaveRoot && !db.txExplicit {
		db.snapshot = nil
		db.inTx = false
		db.txSaveRoot = false
		if db.path != "" && db.path != ":memory:" {
			return db.saveFile()
		}
	}
	return nil
}

// RollbackTo restores the named savepoint, keeping it active.
// Callers must hold db.mu.
func (db *DB) RollbackTo(name string) error {
	idx := -1
	for i, sp := range slices.Backward(db.savepoints) {
		if sp.name == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		return errors.New("OperationalError: no such savepoint: " + name)
	}
	sp := db.savepoints[idx]
	db.tables = sp.tables
	db.lastInsertID = sp.lastInsertID
	db.rowsAffected = sp.rowsAffected
	db.savepoints = db.savepoints[:idx+1]
	db.clearStmtCache()
	return nil
}

// indexableKey reports whether v can be used as a Go map key for PK/UNIQUE
// indices. Only comparable, non-NULL scalars are indexed; BLOB ([]byte) and
// nil fall back to linear scans. SQL UNIQUE allows multiple NULLs so nil is
// never indexed. Integer widths are normalized to int64 and float32 to
// float64 so equivalent bindings hit the same key.
func indexableKey(v Value) (Value, bool) {
	switch k := v.(type) {
	case int64:
		return k, true
	case int:
		return int64(k), true
	case int32:
		return int64(k), true
	case float64:
		return k, true
	case float32:
		return float64(k), true
	case string:
		return k, true
	case bool:
		return k, true
	default:
		return nil, false
	}
}

// initIndices discovers the single-column PRIMARY KEY ordinal and allocates
// index maps. Callers must hold db.mu.
func (t *Table) initIndices() {
	t.PKCol = -1
	for i, c := range t.Columns {
		if c.PrimaryKey {
			t.PKCol = i
			break
		}
	}
	if t.PKCol >= 0 {
		if t.PKIndex == nil {
			t.PKIndex = make(map[Value]int)
		}
	} else {
		t.PKIndex = nil
	}
	t.UniqueIndices = nil
	for i, c := range t.Columns {
		if c.Unique && t.PKCol != i {
			if t.UniqueIndices == nil {
				t.UniqueIndices = make(map[int]map[Value]int)
			}
			if _, ok := t.UniqueIndices[i]; !ok {
				t.UniqueIndices[i] = make(map[Value]int)
			}
		}
	}
}

// rebuildIndices clears and repopulates PK/UNIQUE maps from Rows.
// Callers must hold db.mu.
func (t *Table) rebuildIndices() {
	if t.PKCol >= 0 {
		if t.PKIndex == nil {
			t.PKIndex = make(map[Value]int)
		} else {
			clear(t.PKIndex)
		}
		for ri, r := range t.Rows {
			if t.PKCol < len(r) {
				if k, ok := indexableKey(r[t.PKCol]); ok {
					if _, exists := t.PKIndex[k]; !exists {
						t.PKIndex[k] = ri
					}
				}
			}
		}
	}
	if t.UniqueIndices != nil {
		for col := range t.UniqueIndices {
			clear(t.UniqueIndices[col])
		}
		for ri, r := range t.Rows {
			for col := range t.UniqueIndices {
				if col < len(r) {
					if v := r[col]; v != nil {
						if k, ok := indexableKey(v); ok {
							if _, exists := t.UniqueIndices[col][k]; !exists {
								t.UniqueIndices[col][k] = ri
							}
						}
					}
				}
			}
		}
	}
}

// addRowToIndices inserts row ordinal ri for PK/UNIQUE columns.
// Callers must hold db.mu.
func (t *Table) addRowToIndices(ri int, row []Value) {
	if t.PKCol >= 0 && t.PKCol < len(row) {
		if k, ok := indexableKey(row[t.PKCol]); ok {
			if t.PKIndex == nil {
				t.PKIndex = make(map[Value]int)
			}
			t.PKIndex[k] = ri
		}
	}
	for col := range t.UniqueIndices {
		if col < len(row) {
			if v := row[col]; v != nil {
				if k, ok := indexableKey(v); ok {
					t.UniqueIndices[col][k] = ri
				}
			}
		}
	}
}

// clearStmtCache drops all cached statement plans. Callers must hold db.mu.
func (db *DB) clearStmtCache() {
	if db.stmtCache != nil {
		clear(db.stmtCache)
	}
	db.stmtOrder = db.stmtOrder[:0]
}

// getStmtPlan returns the cached plan for sql, if present.
// Callers must hold db.mu.
func (db *DB) getStmtPlan(sql string) *stmtPlan {
	if db.stmtCache == nil {
		return nil
	}
	return db.stmtCache[sql]
}

// putStmtPlan inserts plan under sql with FIFO eviction at stmtCacheCap.
// Callers must hold db.mu.
func (db *DB) putStmtPlan(sql string, plan *stmtPlan) {
	if db.stmtCache == nil {
		db.stmtCache = make(map[string]*stmtPlan)
	}
	if _, exists := db.stmtCache[sql]; !exists {
		db.stmtOrder = append(db.stmtOrder, sql)
		if len(db.stmtOrder) > stmtCacheCap {
			oldest := db.stmtOrder[0]
			copy(db.stmtOrder, db.stmtOrder[1:])
			db.stmtOrder = db.stmtOrder[:len(db.stmtOrder)-1]
			delete(db.stmtCache, oldest)
		}
	}
	db.stmtCache[sql] = plan
}
