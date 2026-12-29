package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/board"
	"github.com/leonidas1712/aboard/server/internal/clock"
)

func TestBoardChannelUpgradeAndReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "aboard.db")
	old := databaseAt(t, path, 42)
	_, err := old.ExecContext(ctx, `INSERT INTO boards
		(id,name,charter,roles_json,policy_json,head_seq,head_hash,created_at,created_by)
		VALUES ('brd_a','docs','Announcements','{}','{}',2,'h','x','mem_person')`)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	open := func() *Store {
		t.Helper()
		st, err := Open(ctx, path, clock.Real{})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	assertChannel := func(st *Store, on bool, publisher string) {
		t.Helper()
		if err := st.Read(ctx, func(tx board.ReadTx) error {
			b, err := tx.BoardByName("docs")
			if err != nil {
				return err
			}
			if b.HeadSeq != 2 || b.HeadHash != "h" || b.Charter != "Announcements" || (b.Channel != nil) != on {
				t.Errorf("board changed: %+v", b)
			}
			var id string
			if b.Channel != nil && b.Channel.PublisherID != nil {
				id = *b.Channel.PublisherID
			}
			if id != publisher {
				t.Errorf("publisher %q, want %q", id, publisher)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	st := open()
	t.Cleanup(func() { _ = st.Close() })
	assertChannel(st, false, "")
	backup, err := filepath.Glob(filepath.Join(filepath.Dir(path), "backups", "*.db"))
	if err != nil || len(backup) != 1 || schemaVersion(t, backup[0]) != 42 || schemaVersion(t, path) != latestMigration(t) {
		t.Fatal("expected a schema 42 backup and the latest schema")
	}
	publisher := "mem_agent"
	if err := st.Write(ctx, func(tx board.Tx) error {
		return tx.SetBoardChannel("brd_a", &board.Channel{PublisherID: &publisher})
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	assertChannel(st, true, publisher)
}
