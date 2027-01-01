package migrate

import (
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"testing/fstest"

	"pgregory.net/rapid"
)

// TestRapidMigrationResumesAfterRollback verifies a failing migration rolls back cleanly and subsequent Migrate runs
// apply remaining versions idempotently once fixed.
func TestRapidMigrationResumesAfterRollback(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		versions := rapid.SliceOfNDistinct(rapid.IntRange(1, 120), 2, 7, rapid.ID[int]).Draw(t, "versions")
		slices.Sort(versions)
		failed := rapid.IntRange(0, len(versions)-1).Draw(t, "failed step")
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if _, err := db.Exec("CREATE TABLE history (version INTEGER)"); err != nil {
			t.Fatal(err)
		}
		m, err := New(db, "migrations")
		if err != nil {
			t.Fatal(err)
		}
		files := fstest.MapFS{}
		var broken *fstest.MapFile
		for i, v := range versions {
			file := &fstest.MapFile{Data: []byte(fmt.Sprintf("INSERT INTO history VALUES (%d);", v))}
			files[fmt.Sprintf("migrations/%d_change.sql", v)] = file
			if i == failed {
				broken = file
			}
		}
		// The failed migration has already written a row when its next statement fails.
		valid := broken.Data
		broken.Data = append(broken.Data, " INSERT INTO missing_table VALUES (1)"...)
		if err := m.Migrate(files, "test"); err == nil {
			t.Fatal("invalid migration succeeded")
		}
		checkHistory(t, db, versions[:failed])
		broken.Data = valid
		for range 2 {
			if err := m.Migrate(files, "test"); err != nil {
				t.Fatal(err)
			}
			checkHistory(t, db, versions)
		}
	})
}

// checkHistory asserts the history table contains exactly the expected applied versions in insertion order.
func checkHistory(t *rapid.T, db *sql.DB, want []int) {
	rows, err := db.Query("SELECT version FROM history ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []int
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			t.Fatal(err)
		}
		got = append(got, version)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("applied versions %v, want %v", got, want)
	}
}
