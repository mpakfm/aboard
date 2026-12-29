package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/leonidas1712/aboard/server/internal/clock"
)

func latestMigration(t *testing.T) int {
	t.Helper()
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil || len(names) == 0 {
		t.Fatalf("migration list: %v", err)
	}
	return migrationNumber(names[len(names)-1])
}

// Exercise both recovery paths on actual databases. A failed transactional
// upgrade leaves the input usable. A completed upgrade needs its matching
// pre-upgrade backup before installing an older executable.
func TestTeamUpgradeRecovery(t *testing.T) {
	latest := latestMigration(t)
	for from := 41; from < latest; from++ {
		t.Run(fmt.Sprint(from), func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "aboard.db")
			db := databaseAt(t, path, from)
			if _, err := db.ExecContext(ctx, "CREATE TABLE retained_test_data AS SELECT 'original' AS value"); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			old := fstest.MapFS{}
			for name, file := range withBroken(t) {
				if migrationNumber(name) <= from {
					old[name] = file
				}
			}
			if err := openWith(t, path, withBroken(t)); err == nil || schemaVersion(t, path) != from {
				t.Fatal("an interrupted migration advanced the database")
			}
			if err := openWith(t, path, old); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				// openWith freezes the clock. A real retry has a new backup name.
				st, err := Open(ctx, path, clock.Real{})
				if err != nil {
					t.Fatal(err)
				}
				if err := st.Close(); err != nil || schemaVersion(t, path) != latest {
					t.Fatalf("upgrade and reopen: %v", err)
				}
			}
			if err := openWith(t, path, old); !errors.Is(err, ErrNewerSchema) {
				t.Fatalf("older server accepted latest schema: %v", err)
			}
			backups, err := filepath.Glob(filepath.Join(filepath.Dir(path), "backups", "*.db"))
			if err != nil || len(backups) == 0 {
				t.Fatal("no pre-upgrade copy")
			}
			saved := backups[len(backups)-1]
			if schemaVersion(t, saved) != from {
				t.Fatal("wrong rollback schema")
			}
			root, err := os.OpenRoot(filepath.Dir(path))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			data, err := root.ReadFile(filepath.Join("backups", filepath.Base(saved)))
			if err != nil {
				t.Fatal(err)
			}
			restored := filepath.Join(filepath.Dir(path), "restored.db")
			if err := root.WriteFile("restored.db", data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := openWith(t, restored, old); err != nil {
				t.Fatal(err)
			}
			for _, copyPath := range []string{path, restored} {
				check, err := sql.Open("sqlite", "file:"+copyPath+"?mode=ro")
				if err != nil {
					t.Fatal(err)
				}
				var value string
				err = check.QueryRowContext(ctx, "SELECT value FROM retained_test_data").Scan(&value)
				_ = check.Close()
				if err != nil || value != "original" {
					t.Fatalf("retained data: %q, %v", value, err)
				}
			}
		})
	}
}
