package sqlite

import (
	"errors"
	"strings"
	"testing"
)

func TestCreateFunctionAndSQLParity(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	if err := db.CreateFunction("double", 1, func(args []Value) (Value, error) {
		if args[0] == nil {
			return nil, nil
		}
		return args[0].(int64) * 2, nil
	}, true); err != nil {
		t.Fatalf("CreateFunction double: %v", err)
	}

	// Variadic fallback plus exact-arity precedence.
	if err := db.CreateFunction("double", -1, func(args []Value) (Value, error) {
		return int64(len(args)), nil
	}, false); err != nil {
		t.Fatalf("CreateFunction double(-1): %v", err)
	}

	// Case-insensitive lookup hits exact narg=1 before narg=-1.
	res, err := db.Execute("SELECT DOUBLE(21)", nil, nil)
	if err != nil {
		t.Fatalf("SELECT DOUBLE(21): %v", err)
	}
	if got := res.Rows[0][0]; got != int64(42) {
		t.Fatalf("DOUBLE(21) = %v, want 42", got)
	}

	// Two args fall back to variadic narg=-1.
	res, err = db.Execute("SELECT double(10, 20)", nil, nil)
	if err != nil {
		t.Fatalf("SELECT double(10, 20): %v", err)
	}
	if got := res.Rows[0][0]; got != int64(2) {
		t.Fatalf("double(10, 20) = %v, want 2", got)
	}

	// Error propagation as OperationalError.
	if err := db.CreateFunction("boom", 0, func(args []Value) (Value, error) {
		return nil, errors.New("kaboom")
	}, false); err != nil {
		t.Fatalf("CreateFunction boom: %v", err)
	}
	if _, err := db.Execute("SELECT boom()", nil, nil); err == nil || !strings.Contains(err.Error(), "user-defined function raised exception") {
		t.Fatalf("SELECT boom() err = %v, want user-defined function raised exception", err)
	}

	// Overwrite and removal (fn == nil).
	if err := db.CreateFunction("double", 1, nil, false); err != nil {
		t.Fatalf("remove double(1): %v", err)
	}
	res, err = db.Execute("SELECT double(21)", nil, nil)
	if err != nil {
		t.Fatalf("SELECT double(21) after remove: %v", err)
	}
	if got := res.Rows[0][0]; got != int64(1) {
		t.Fatalf("double(21) after remove = %v (variadic), want 1", got)
	}

	// Table-level PRIMARY KEY + VARCHAR(n) + INSERT ... RETURNING + qualified SELECT/WHERE.
	if _, err := db.Execute("CREATE TABLE items (id INTEGER NOT NULL, name VARCHAR(50), PRIMARY KEY (id))", nil, nil); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	ins, err := db.Execute("INSERT INTO items (name) VALUES (?) RETURNING id", []Value{"alpha"}, nil)
	if err != nil {
		t.Fatalf("INSERT RETURNING: %v", err)
	}
	if !ins.IsSelect || len(ins.Rows) != 1 || ins.Rows[0][0] != int64(1) {
		t.Fatalf("INSERT RETURNING rows = %v, want [[1]]", ins.Rows)
	}
	sel, err := db.Execute("SELECT items.id, items.name FROM items WHERE items.id = ?", []Value{int64(1)}, nil)
	if err != nil {
		t.Fatalf("qualified SELECT: %v", err)
	}
	if len(sel.Rows) != 1 || sel.Rows[0][0] != int64(1) || sel.Rows[0][1] != "alpha" {
		t.Fatalf("qualified SELECT rows = %v, want [[1 alpha]]", sel.Rows)
	}
}
