package processor

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/l3uddz/autoscan"
)

// Sentinel errors returned by the fake SQL driver to simulate insert and rollback failures.
var (
	errFakeInsert   = errors.New("insert failed")
	errFakeRollback = errors.New("rollback failed")
)

// txCalls records which transaction methods ran.
type txCalls struct {
	committed  bool
	rolledBack bool
}

// failingConnector opens connections on which every statement fails.
// Rollback returns rollbackErr. Both connections and transactions record
// their calls in calls.
type failingConnector struct {
	rollbackErr error
	calls       *txCalls
}

// Connect returns a failingConn that errors on statement preparation.
func (c failingConnector) Connect(context.Context) (driver.Conn, error) {
	return failingConn(c), nil
}

// Driver returns the failingDriver backing c.
func (c failingConnector) Driver() driver.Driver { return failingDriver(c) }

// failingDriver implements database/sql/driver.Driver for rollback tests.
type failingDriver failingConnector

// Open returns a failingConn for any DSN.
func (d failingDriver) Open(string) (driver.Conn, error) { return failingConn(d), nil }

// failingConn implements driver.Conn and fails every Prepare call with errFakeInsert.
type failingConn failingConnector

// Prepare always fails with errFakeInsert.
func (failingConn) Prepare(string) (driver.Stmt, error) { return nil, errFakeInsert }

// Close is a no-op for the fake connection.
func (failingConn) Close() error { return nil }

// Begin starts a failingTx that records commit and rollback calls.
func (c failingConn) Begin() (driver.Tx, error) { return failingTx(c), nil }

// failingTx implements driver.Tx and records Commit and Rollback invocations.
type failingTx failingConnector

// Commit marks the transaction as committed and returns nil.
func (t failingTx) Commit() error {
	t.calls.committed = true
	return nil
}

// Rollback marks the transaction as rolled back and returns the configured rollbackErr.
func (t failingTx) Rollback() error {
	t.calls.rolledBack = true
	return t.rollbackErr
}

// TestUpsertInsertFailure verifies UpsertContext rolls back and returns the insert error even if rollback fails.
func TestUpsertInsertFailure(t *testing.T) {
	type Test struct {
		Name        string
		RollbackErr error
	}

	var testCases = []Test{
		{
			Name: "Returns the insert error when the rollback succeeds",
		},
		{
			Name:        "Returns the insert error when the rollback fails",
			RollbackErr: errFakeRollback,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			calls := &txCalls{}
			db := sql.OpenDB(failingConnector{rollbackErr: tc.RollbackErr, calls: calls})
			defer db.Close()

			store := &datastore{db: db}
			scans := []autoscan.Scan{{Folder: "/mnt/tv", Time: time.Now()}}

			err := store.UpsertContext(t.Context(), scans)
			if !errors.Is(err, errFakeInsert) {
				t.Errorf("Got error %v, want the insert error", err)
			}

			if calls.committed {
				t.Error("Upsert committed the transaction after the insert failed")
			}

			if !calls.rolledBack {
				t.Error("Upsert did not roll back the transaction after the insert failed")
			}
		})
	}
}
