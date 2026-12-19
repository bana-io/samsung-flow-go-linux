package sqlite

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

func TestSQLiteCRUDTransactionsAndConcurrency(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT, flag INTEGER, raw BLOB);`); err != nil {
		t.Fatal(err)
	}

	// Verify rollback on error
	_ = db.Tx(func(exec func(string, ...any) error) error {
		if err := exec(`INSERT INTO items (id, name, flag, raw) VALUES (?, ?, ?, ?);`, 1, "rolled-back", true, []byte{1, 2}); err != nil {
			return err
		}
		return errors.New("abort")
	})

	var count int
	if err := db.Query(`SELECT COUNT(*) FROM items;`, nil, func(r *Row) error {
		count = r.Int(0)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 rows after rollback, got %d", count)
	}

	// Concurrent inserts
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if err := db.Exec(`INSERT INTO items (id, name, flag, raw) VALUES (?, ?, ?, ?);`, idx+1, "item", idx%2 == 0, []byte{byte(idx)}); err != nil {
				t.Errorf("concurrent insert %d: %v", idx, err)
			}
		}(i)
	}
	wg.Wait()

	if err := db.Query(`SELECT COUNT(*) FROM items WHERE flag = ?;`, []any{true}, func(r *Row) error {
		count = r.Int(0)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != 10 {
		t.Fatalf("expected 10 true rows, got %d", count)
	}
}
