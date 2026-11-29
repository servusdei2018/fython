package vm

import (
	"runtime"
	"testing"
)

func TestSqliteHandleCleanupInternal(t *testing.T) {
	e := NewEngine()
	_ = e
	for range 200 {
		st := &sqliteConnState{}
		id := sqliteIDs.Add(1)
		sqliteConnByID.Store(id, st)
		sqliteConnByID.Delete(id)
		cst := &sqliteCursorState{}
		cid := sqliteIDs.Add(1)
		sqliteCursorByID.Store(cid, cst)
		sqliteCursorByID.Delete(cid)
	}
	runtime.GC()
	empty := true
	sqliteConnByID.Range(func(_, _ any) bool { empty = false; return false })
	if !empty {
		t.Fatal("conn map not empty")
	}
	sqliteCursorByID.Range(func(_, _ any) bool { empty = false; return false })
	if !empty {
		t.Fatal("cursor map not empty")
	}
}

func TestSocketHandleCleanupInternal(t *testing.T) {
	for range 50 {
		id := socketIDCounter.Add(1)
		st := &socketState{id: id, fd: -1, closed: true}
		socketByID.Store(id, st)
		socketByID.Delete(id)
	}
	runtime.GC()
	empty := true
	socketByID.Range(func(_, _ any) bool { empty = false; return false })
	if !empty {
		t.Fatal("socket map not empty")
	}
}
