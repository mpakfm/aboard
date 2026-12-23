package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/board"
	"github.com/leonidas1712/aboard/server/internal/clock"
)

func TestMessageReadsUpgradeAndReopen(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "aboard.db")
	old := databaseAt(t, file, 39)
	for _, statement := range []string{
		`INSERT INTO humans(id,name,role,created_at) VALUES ('hum_a','alex','admin','x')`,
		`INSERT INTO boards(id,name,charter,roles_json,policy_json,head_seq,head_hash,created_at,created_by) VALUES ('brd_a','docs','','{}','{}',9,'h','x','mem_person')`,
		`INSERT INTO members(id,board_id,name,kind,human_id,status,joined_at,cursor) VALUES ('mem_person','brd_a','alex','human','hum_a','active','x',1)`,
	} {
		if _, err := old.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	open := func() *Store {
		t.Helper()
		db, err := Open(ctx, file, clock.Real{})
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	st := open()
	backups, _ := filepath.Glob(filepath.Join(filepath.Dir(file), "backups", "*.db"))
	if len(backups) != 1 || schemaVersion(t, backups[0]) != 39 {
		t.Fatal("missing pre-upgrade backup")
	}
	const id = "mem_person"
	if err := st.Write(ctx, func(tx board.Tx) error {
		for _, want := range []bool{true, false} {
			added, err := tx.MarkMessageRead(id, 9)
			if err != nil {
				return err
			}
			if added != want {
				t.Errorf("inserted %t, want %t", added, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	defer func() { _ = st.Close() }()
	if err := st.Write(ctx, func(tx board.Tx) error {
		person, err := tx.MemberByID(id)
		if err != nil {
			return err
		}
		present, err := tx.HasMessageRead(id, 9)
		if err != nil {
			return err
		}
		if !present || person.Cursor != 1 {
			t.Error("individual read did not survive reopen")
		}
		if err := tx.SetCursor(id, 9); err != nil {
			return err
		}
		person.Cursor = 9
		if _, err := tx.MergeMessageReads(person); err != nil {
			return err
		}
		present, err = tx.HasMessageRead(id, 9)
		if present {
			t.Error("redundant individual read retained after cursor reached it")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
