package sqlite

import (
	"fmt"
	"testing"
)

func TestSortStableDescending(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Execute("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)", nil, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	rows := make([]Value, 0, 200)
	params := make([]Value, 0, 200)
	_ = rows
	_ = params
	for i := range 200 {
		if _, err := db.Execute("INSERT INTO t VALUES (?, ?)", []Value{int64(i), fmt.Sprintf("x%05d", i)}, nil); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	res, err := db.Execute("SELECT * FROM t ORDER BY v DESC", nil, nil)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(res.Rows) != 200 {
		t.Fatalf("rows=%d", len(res.Rows))
	}
	prev := res.Rows[0][1].(string)
	for _, r := range res.Rows[1:] {
		cur := r[1].(string)
		if cur > prev {
			t.Fatalf("not descending: %q > %q", cur, prev)
		}
		prev = cur
	}
	if res.Rows[0][0] != int64(199) {
		t.Fatalf("first id=%v", res.Rows[0][0])
	}
}

func TestCompiledWherePointLookup(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Execute("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)", nil, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	for i := range 100 {
		if _, err := db.Execute("INSERT INTO t VALUES (?, ?)", []Value{int64(i), fmt.Sprintf("v%d", i)}, nil); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	for i := range 100 {
		res, err := db.Execute("SELECT v FROM t WHERE id = ?", []Value{int64(i)}, nil)
		if err != nil {
			t.Fatalf("select %d: %v", i, err)
		}
		if len(res.Rows) != 1 || res.Rows[0][0] != fmt.Sprintf("v%d", i) {
			t.Fatalf("row %d = %v", i, res.Rows)
		}
	}
	// Compound AND uses compiled path.
	res, err := db.Execute("SELECT v FROM t WHERE id >= ? AND id < ?", []Value{int64(10), int64(13)}, nil)
	if err != nil {
		t.Fatalf("range: %v", err)
	}
	if len(res.Rows) != 3 {
		t.Fatalf("range rows=%d", len(res.Rows))
	}
	// Mixed AND/OR falls back but stays correct.
	res, err = db.Execute("SELECT v FROM t WHERE id = ? OR id = ? AND id = ?", []Value{int64(1), int64(2), int64(2)}, nil)
	if err != nil {
		t.Fatalf("mixed: %v", err)
	}
	if len(res.Rows) == 0 {
		t.Fatalf("mixed returned 0 rows")
	}
}

func TestPKIndexRollbackCoherence(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Execute("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)", nil, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := db.Execute("INSERT INTO t VALUES (?, ?)", []Value{int64(1), "a"}, nil); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := db.Commit(); err != nil {
		t.Fatalf("commit1: %v", err)
	}
	if err := db.Begin(); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := db.Execute("INSERT INTO t VALUES (?, ?)", []Value{int64(2), "b"}, nil); err != nil {
		t.Fatalf("insert tx: %v", err)
	}
	if err := db.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	res, err := db.Execute("SELECT v FROM t WHERE id = ?", []Value{int64(2)}, nil)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(res.Rows) != 0 {
		t.Fatalf("rolled-back row visible: %v", res.Rows)
	}
	res, err = db.Execute("SELECT v FROM t WHERE id = ?", []Value{int64(1)}, nil)
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("row 1 missing: %v %v", res, err)
	}
	// Savepoint partial rollback via SQL (keeps locking discipline).
	if err := db.Begin(); err != nil {
		t.Fatalf("begin2: %v", err)
	}
	if _, err := db.Execute("SAVEPOINT sp1", nil, nil); err != nil {
		t.Fatalf("savepoint: %v", err)
	}
	if _, err := db.Execute("INSERT INTO t VALUES (?, ?)", []Value{int64(3), "c"}, nil); err != nil {
		t.Fatalf("insert sp: %v", err)
	}
	if _, err := db.Execute("ROLLBACK TO sp1", nil, nil); err != nil {
		t.Fatalf("rollbackto: %v", err)
	}
	if err := db.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	res, err = db.Execute("SELECT COUNT(*) FROM t", nil, nil)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if res.Rows[0][0] != int64(1) {
		t.Fatalf("count=%v", res.Rows[0][0])
	}
}

func TestUniqueBlobNullEdges(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Execute("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT UNIQUE, b BLOB)", nil, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	// Multiple NULLs allowed in UNIQUE.
	if _, err := db.Execute("INSERT INTO t (id) VALUES (?)", []Value{int64(1)}, nil); err != nil {
		t.Fatalf("null1: %v", err)
	}
	if _, err := db.Execute("INSERT INTO t (id) VALUES (?)", []Value{int64(2)}, nil); err != nil {
		t.Fatalf("null2: %v", err)
	}
	// Duplicate UNIQUE must fail.
	if _, err := db.Execute("INSERT INTO t VALUES (?, ?, ?)", []Value{int64(3), "x", nil}, nil); err != nil {
		t.Fatalf("insert x: %v", err)
	}
	if _, err := db.Execute("INSERT INTO t VALUES (?, ?, ?)", []Value{int64(4), "x", nil}, nil); err == nil {
		t.Fatalf("expected UNIQUE failure")
	}
	// BLOB keys must not panic the index.
	if _, err := db.Execute("INSERT INTO t VALUES (?, ?, ?)", []Value{int64(5), "y", []byte("ab")}, nil); err != nil {
		t.Fatalf("blob: %v", err)
	}
	if _, err := db.Execute("SELECT v FROM t WHERE id = ?", []Value{int64(5)}, nil); err != nil {
		t.Fatalf("select blob row: %v", err)
	}
	// UNIQUE check on BLOB-adjacent update path still exact.
	if _, err := db.Execute("UPDATE t SET v = ? WHERE id = ?", []Value{"x", int64(5)}, nil); err == nil {
		t.Fatalf("expected UNIQUE failure on update")
	}
}

func TestStatementCacheBounded(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Execute("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)", nil, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	for i := range 300 {
		q := fmt.Sprintf("SELECT v FROM t WHERE id = %d", i)
		if _, err := db.Execute(q, nil, nil); err != nil {
			t.Fatalf("q %d: %v", i, err)
		}
	}
	db.mu.RLock()
	n := len(db.stmtCache)
	db.mu.RUnlock()
	if n > stmtCacheCap {
		t.Fatalf("cache unbounded: %d > %d", n, stmtCacheCap)
	}
}
