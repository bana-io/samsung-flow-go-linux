package sqlite

/*
#cgo pkg-config: sqlite3
#include <sqlite3.h>
#include <stdlib.h>

static int bind_text_transient(sqlite3_stmt *stmt, int idx, const char *val, int len) {
	return sqlite3_bind_text(stmt, idx, val, len, SQLITE_TRANSIENT);
}

static int bind_blob_transient(sqlite3_stmt *stmt, int idx, const void *val, int len) {
	if (val == NULL && len == 0) {
		return sqlite3_bind_zeroblob(stmt, idx, 0);
	}
	return sqlite3_bind_blob(stmt, idx, val, len, SQLITE_TRANSIENT);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"
)

// DB is a thread-safe SQLite3 handle backed by system libsqlite3 with WAL mode enabled,
// matching Samsung.Data.SQLite.SQLiteAsyncManager's serialized queue semantics.
type DB struct {
	mu     sync.Mutex
	handle *C.sqlite3
	closed bool
}

// Row provides typed column accessors during a Query scan callback.
type Row struct {
	stmt *C.sqlite3_stmt
}

// Open opens (or creates) the SQLite database at path and configures WAL journaling and busy timeout.
func Open(path string) (*DB, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("sqlite: mkdir %s: %w", filepath.Dir(path), err)
		}
	}
	cPath := C.CString(path)
	defer C.free(unsafe.Pointer(cPath))

	var h *C.sqlite3
	flags := C.int(C.SQLITE_OPEN_READWRITE | C.SQLITE_OPEN_CREATE | C.SQLITE_OPEN_FULLMUTEX)
	rc := C.sqlite3_open_v2(cPath, &h, flags, nil)
	if rc != C.SQLITE_OK {
		msg := "open failed"
		if h != nil {
			msg = C.GoString(C.sqlite3_errmsg(h))
			C.sqlite3_close(h)
		}
		return nil, fmt.Errorf("sqlite: open %s: %s (rc=%d)", path, msg, int(rc))
	}

	db := &DB{handle: h}
	for _, pragma := range []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
	} {
		if err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return db, nil
}

// Close closes the underlying SQLite connection.
func (db *DB) Close() error {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed || db.handle == nil {
		return nil
	}
	rc := C.sqlite3_close_v2(db.handle)
	db.handle = nil
	db.closed = true
	if rc != C.SQLITE_OK {
		return fmt.Errorf("sqlite: close rc=%d", int(rc))
	}
	return nil
}

// Exec executes one or more SQL statements (when len(args)==0) or a parameterized statement.
func (db *DB) Exec(sqlText string, args ...any) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return db.execLocked(sqlText, args...)
}

// Tx runs fn inside an atomic BEGIN IMMEDIATE ... COMMIT / ROLLBACK transaction.
func (db *DB) Tx(fn func(exec func(sqlText string, args ...any) error) error) error {
	db.mu.Lock()
	defer db.mu.Unlock()

	if err := db.execLocked("BEGIN IMMEDIATE;"); err != nil {
		return err
	}
	err := fn(db.execLocked)
	if err != nil {
		_ = db.execLocked("ROLLBACK;")
		return err
	}
	return db.execLocked("COMMIT;")
}

func (db *DB) execLocked(sqlText string, args ...any) error {
	if db.closed || db.handle == nil {
		return errors.New("sqlite: database is closed")
	}
	if len(args) == 0 {
		cSQL := C.CString(sqlText)
		defer C.free(unsafe.Pointer(cSQL))
		var errMsg *C.char
		rc := C.sqlite3_exec(db.handle, cSQL, nil, nil, &errMsg)
		if rc != C.SQLITE_OK {
			msg := ""
			if errMsg != nil {
				msg = C.GoString(errMsg)
				C.sqlite3_free(unsafe.Pointer(errMsg))
			}
			return fmt.Errorf("sqlite: exec: %s (rc=%d)", msg, int(rc))
		}
		return nil
	}

	stmt, err := db.prepareLocked(sqlText, args...)
	if err != nil {
		return err
	}
	defer C.sqlite3_finalize(stmt)

	rc := C.sqlite3_step(stmt)
	if rc != C.SQLITE_DONE && rc != C.SQLITE_ROW {
		return fmt.Errorf("sqlite: step: %s (rc=%d)", C.GoString(C.sqlite3_errmsg(db.handle)), int(rc))
	}
	return nil
}

// Query executes a parameterized SELECT query and invokes scanFn for each result row.
func (db *DB) Query(sqlText string, args []any, scanFn func(*Row) error) error {
	db.mu.Lock()
	defer db.mu.Unlock()

	if db.closed || db.handle == nil {
		return errors.New("sqlite: database is closed")
	}
	stmt, err := db.prepareLocked(sqlText, args...)
	if err != nil {
		return err
	}
	defer C.sqlite3_finalize(stmt)

	row := &Row{stmt: stmt}
	for {
		rc := C.sqlite3_step(stmt)
		if rc == C.SQLITE_DONE {
			return nil
		}
		if rc != C.SQLITE_ROW {
			return fmt.Errorf("sqlite: query step: %s (rc=%d)", C.GoString(C.sqlite3_errmsg(db.handle)), int(rc))
		}
		if scanFn != nil {
			if err := scanFn(row); err != nil {
				return err
			}
		}
	}
}

func (db *DB) prepareLocked(sqlText string, args ...any) (*C.sqlite3_stmt, error) {
	cSQL := C.CString(sqlText)
	defer C.free(unsafe.Pointer(cSQL))

	var stmt *C.sqlite3_stmt
	rc := C.sqlite3_prepare_v2(db.handle, cSQL, C.int(len(sqlText)), &stmt, nil)
	if rc != C.SQLITE_OK {
		return nil, fmt.Errorf("sqlite: prepare: %s (rc=%d)", C.GoString(C.sqlite3_errmsg(db.handle)), int(rc))
	}
	for i, arg := range args {
		idx := C.int(i + 1)
		if bErr := bindArg(db.handle, stmt, idx, arg); bErr != nil {
			C.sqlite3_finalize(stmt)
			return nil, bErr
		}
	}
	return stmt, nil
}

func bindArg(h *C.sqlite3, stmt *C.sqlite3_stmt, idx C.int, arg any) error {
	var rc C.int
	switch v := arg.(type) {
	case nil:
		rc = C.sqlite3_bind_null(stmt, idx)
	case bool:
		iv := C.sqlite3_int64(0)
		if v {
			iv = 1
		}
		rc = C.sqlite3_bind_int64(stmt, idx, iv)
	case int:
		rc = C.sqlite3_bind_int64(stmt, idx, C.sqlite3_int64(v))
	case int32:
		rc = C.sqlite3_bind_int64(stmt, idx, C.sqlite3_int64(v))
	case int64:
		rc = C.sqlite3_bind_int64(stmt, idx, C.sqlite3_int64(v))
	case float64:
		rc = C.sqlite3_bind_double(stmt, idx, C.double(v))
	case string:
		cStr := C.CString(v)
		rc = C.bind_text_transient(stmt, idx, cStr, C.int(len(v)))
		C.free(unsafe.Pointer(cStr))
	case []byte:
		if len(v) == 0 {
			rc = C.bind_blob_transient(stmt, idx, nil, 0)
		} else {
			rc = C.bind_blob_transient(stmt, idx, unsafe.Pointer(&v[0]), C.int(len(v)))
		}
	default:
		s := fmt.Sprint(v)
		cStr := C.CString(s)
		rc = C.bind_text_transient(stmt, idx, cStr, C.int(len(s)))
		C.free(unsafe.Pointer(cStr))
	}
	if rc != C.SQLITE_OK {
		return fmt.Errorf("sqlite: bind param %d: %s (rc=%d)", int(idx), C.GoString(C.sqlite3_errmsg(h)), int(rc))
	}
	return nil
}

// String reads column col (0-indexed) as a UTF-8 string (empty if NULL).
func (r *Row) String(col int) string {
	ptr := C.sqlite3_column_text(r.stmt, C.int(col))
	if ptr == nil {
		return ""
	}
	n := C.sqlite3_column_bytes(r.stmt, C.int(col))
	return C.GoStringN((*C.char)(unsafe.Pointer(ptr)), n)
}

// Int64 reads column col (0-indexed) as int64.
func (r *Row) Int64(col int) int64 {
	return int64(C.sqlite3_column_int64(r.stmt, C.int(col)))
}

// Int reads column col (0-indexed) as int.
func (r *Row) Int(col int) int {
	return int(C.sqlite3_column_int64(r.stmt, C.int(col)))
}

// Bool reads column col (0-indexed) as bool (non-zero integer).
func (r *Row) Bool(col int) bool {
	return C.sqlite3_column_int64(r.stmt, C.int(col)) != 0
}

// Bytes reads column col (0-indexed) as a copied []byte slice.
func (r *Row) Bytes(col int) []byte {
	ptr := C.sqlite3_column_blob(r.stmt, C.int(col))
	n := C.sqlite3_column_bytes(r.stmt, C.int(col))
	if ptr == nil || n <= 0 {
		return nil
	}
	return C.GoBytes(ptr, n)
}
