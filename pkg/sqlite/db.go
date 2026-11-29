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
	Name        string
	Columns     []Column
	ColIndex    map[string]int
	Rows        [][]Value
	NextAutoInc int64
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
		}
		for i, c := range td.Columns {
			tbl.ColIndex[strings.ToLower(c.Name)] = i
		}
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
		}
		maps.Copy(newTbl.ColIndex, tbl.ColIndex)
		for i, r := range tbl.Rows {
			newTbl.Rows[i] = append([]Value(nil), r...)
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
	return nil
}
