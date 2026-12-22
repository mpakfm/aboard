package privatefs

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestSQLiteProfileIdentity(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Профиль A", "Профиль%20A", "Профиль #1 & settings"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(root, name)
			if err := EnsureDir(dir); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "delivery.db")
			db, err := sql.Open("sqlite", SQLiteURI(path, url.Values{"mode": {"rwc"}}))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			if _, err := db.ExecContext(t.Context(), "CREATE TABLE test (name TEXT)"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(t.Context(), "INSERT INTO test VALUES (?)", name); err != nil {
				t.Fatal(err)
			}
			var actual string
			if err := db.QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&actual); err != nil {
				t.Fatal(err)
			}
			want, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.Stat(actual)
			if err != nil || !os.SameFile(want, got) {
				t.Fatalf("database path mismatch: %v", err)
			}
			reader, err := sql.Open("sqlite", SQLiteURI(path, url.Values{"mode": {"ro"}}))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reader.Close() }()
			var value string
			if err := reader.QueryRowContext(t.Context(), "SELECT name FROM test").Scan(&value); err != nil || value != name {
				t.Fatalf("read different profile: %q, %v", value, err)
			}
		})
	}
}
