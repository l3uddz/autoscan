package processor

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/l3uddz/autoscan"
	"github.com/l3uddz/autoscan/migrate"

	// sqlite3 driver
	_ "modernc.org/sqlite"
)

// datastore persists queued scans, target delivery rows, and target retry state in SQLite.
type datastore struct {
	db *sql.DB
}

// errNoScans means that a target has no scan ready for delivery.
var errNoScans = errors.New("no scans currently available")

// queuedScan pairs a pending scan with its database revision token for conditional deletion.
type queuedScan struct {
	autoscan.Scan
	revision string
}

var (
	// migrations embeds the processor's SQL schema migration files.
	//
	//go:embed migrations
	migrations embed.FS
)

// newDatastore applies processor migrations, normalizes stored scan times to UTC, and returns a datastore.
func newDatastore(db *sql.DB) (*datastore, error) {
	mg, err := migrate.New(db, "migrations")
	if err != nil {
		return nil, fmt.Errorf("initialise migrator: %w", err)
	}
	if err := mg.Migrate(migrations, "processor"); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}

	store := &datastore{db: db}
	if err := store.storeScanTimesInUTC(); err != nil {
		return nil, fmt.Errorf("store scan times in UTC: %w", err)
	}
	return store, nil
}

// The driver stores a time as text, and SQL compares and sorts that text.
// The text follows time order only when every time uses the same offset, so
// the datastore stores and compares scan times in UTC.
const storedUTCSuffix = " +0000 UTC"

// storeScanTimesInUTC rewrites the scan times that earlier releases stored
// with the UTC offset of the local zone.
func (store *datastore) storeScanTimesInUTC() error {
	ctx := context.Background()
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	scans, err := nonUTCScans(ctx, tx)
	if err != nil {
		return err
	}

	for _, scan := range scans {
		if _, err := tx.ExecContext(ctx, `UPDATE scan SET time = ? WHERE folder = ?`, scan.Time.UTC(), scan.Folder); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// nonUTCScans reads all non-UTC scan rows and closes the result set before
// returning, because the SQLite connection pool has only one connection.
func nonUTCScans(ctx context.Context, tx *sql.Tx) ([]autoscan.Scan, error) {
	rows, err := tx.QueryContext(ctx, `SELECT folder, time FROM scan WHERE time NOT LIKE ?`, "%"+storedUTCSuffix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var scans []autoscan.Scan
	for rows.Next() {
		var scan autoscan.Scan
		if err := rows.Scan(&scan.Folder, &scan.Time); err != nil {
			return nil, err
		}
		scans = append(scans, scan)
	}
	return scans, rows.Err()
}

// sqlUpsert inserts a scan or merges a duplicate folder by keeping the maximum priority and time with a new revision.
const sqlUpsert = `
INSERT INTO scan (folder, priority, time, revision)
VALUES (?, ?, ?, hex(randomblob(16)))
ON CONFLICT (folder) DO UPDATE SET
	priority = MAX(excluded.priority, scan.priority),
	time = MAX(excluded.time, scan.time),
	revision = excluded.revision
`

// upsert writes scan and queues pending delivery rows for all configured targets within tx.
func (store *datastore) upsert(ctx context.Context, tx *sql.Tx, scan autoscan.Scan) error {
	if _, err := tx.ExecContext(ctx, sqlUpsert, scan.Folder, scan.Priority, scan.Time.UTC()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO scan_delivery (target, folder)
		SELECT id, ? FROM scan_target
	`, scan.Folder)
	return err
}

// UpsertContext atomically upserts all scans and enqueues their target deliveries within a single transaction.
func (store *datastore) UpsertContext(ctx context.Context, scans []autoscan.Scan) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	for _, scan := range scans {
		if err = store.upsert(ctx, tx, scan); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// sqlGetScansRemaining counts all folders currently queued in the scan table.
const sqlGetScansRemaining = `SELECT COUNT(folder) FROM scan`

// GetScansRemaining returns the total number of queued scan folders.
func (store *datastore) GetScansRemaining(ctx context.Context) (int, error) {
	row := store.db.QueryRowContext(ctx, sqlGetScansRemaining)

	// COUNT always returns one row.
	remaining := 0
	if err := row.Scan(&remaining); err != nil {
		return remaining, fmt.Errorf("get remaining scans: %w", err)
	}

	return remaining, nil
}

// sqlGetAvailableScan selects the highest-priority oldest queued scan eligible for delivery to a target.
const sqlGetAvailableScan = `
SELECT scan.folder, priority, time, revision FROM scan_delivery
JOIN scan ON scan.folder = scan_delivery.folder
WHERE target = ? AND time < ?
ORDER BY priority DESC, time ASC
LIMIT 1
`

// GetAvailableScan returns the next eligible queuedScan for target older than olderThan, or errNoScans if none match.
func (store *datastore) GetAvailableScan(ctx context.Context, target string, olderThan time.Time) (queuedScan, error) {
	row := store.db.QueryRowContext(ctx, sqlGetAvailableScan, target, olderThan.UTC())

	var scan queuedScan
	err := row.Scan(&scan.Folder, &scan.Priority, &scan.Time, &scan.revision)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return scan, errNoScans
	case err != nil:
		return scan, fmt.Errorf("get matching: %w", err)
	}

	return scan, nil
}
