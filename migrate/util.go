package migrate

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
)

// migration represents a single parsed SQL migration file and its version number.
type migration struct {
	Version  int
	Filename string
	Schema   string
}

// migrationName matches a migration file name, such as 2_scan_revision.sql
// or 4.sql, and captures its version.
var migrationName = regexp.MustCompile(`^(\d+)(?:_.+)?\.sql$`)

// migrationVersion returns the version in a migration file name.
func migrationVersion(name string) (int, error) {
	match := migrationName.FindStringSubmatch(name)
	if match == nil {
		return 0, fmt.Errorf("%q is not a migration file name, such as 1_init.sql", name)
	}

	return strconv.Atoi(match[1])
}

// verify ensures the schema_migration tracking table exists in the database.
func (m *Migrator) verify() error {
	if _, err := m.db.ExecContext(context.Background(), sqlSchema); err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	return nil
}

// versions returns the set of migration version numbers already recorded for component.
func (m *Migrator) versions(component string) (map[int]bool, error) {
	rows, err := m.db.QueryContext(context.Background(), sqlVersions, component)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	defer rows.Close()

	versions := make(map[int]bool, 0)
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}

		versions[version] = true
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}

	return versions, nil
}

// exec runs migration.Schema and records its version for component within a single transaction.
func (m *Migrator) exec(component string, migration *migration) error {
	ctx := context.Background()
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	// exec migration
	if _, err := tx.ExecContext(ctx, migration.Schema); err != nil {
		return fmt.Errorf("exec: %w", err)
	}

	// insert migration version
	if _, err := tx.ExecContext(ctx, sqlInsertVersion, component, migration.Version); err != nil {
		return fmt.Errorf("schema_migration: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	return nil
}

// parse reads SQL files from m.dir in fsys, validates unique versions, and returns them sorted ascending.
func (m *Migrator) parse(fsys fs.FS) ([]*migration, error) {
	// parse migrations from filesystem
	files, err := fs.ReadDir(fsys, m.dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}

	// parse migrations
	migrations := make([]*migration, 0)
	seen := make(map[int]string)
	for _, f := range files {
		// skip dirs
		if f.IsDir() {
			continue
		}

		// parse migration
		version, err := migrationVersion(f.Name())
		if err != nil {
			return nil, fmt.Errorf("parse migration: %w", err)
		}
		if prev, exists := seen[version]; exists {
			return nil, fmt.Errorf("duplicate migration version %d: %s and %s", version, prev, f.Name())
		}
		seen[version] = f.Name()

		b, err := fs.ReadFile(fsys, path.Join(m.dir, f.Name()))
		if err != nil {
			return nil, fmt.Errorf("read migration: %w", err)
		}

		// set migration
		migrations = append(migrations, &migration{
			Version:  version,
			Filename: f.Name(),
			Schema:   string(b),
		})
	}

	// sort migrations
	slices.SortFunc(migrations, func(a, b *migration) int {
		return cmp.Compare(a.Version, b.Version)
	})

	return migrations, nil
}

// SQL statements used to create, query, and update the schema_migration tracking table.
const (
	sqlSchema        = `CREATE TABLE IF NOT EXISTS schema_migration (component VARCHAR(255) NOT NULL, version INTEGER NOT NULL, PRIMARY KEY (component, version))`
	sqlVersions      = `SELECT version FROM schema_migration WHERE component = ?`
	sqlInsertVersion = `INSERT INTO schema_migration (component, version) VALUES (?, ?)`
)
