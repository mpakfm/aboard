package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/board"
	"github.com/leonidas1712/aboard/server/internal/clock"
)

func TestReplyDismissalsUpgradeAndReopen(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "aboard.db")
	old := databaseAt(t, file, 41)
	for _, statement := range []string{
		`INSERT INTO humans(id,name,role,created_at) VALUES ('hum_a','alex','admin','x')`,
		`INSERT INTO boards(id,name,charter,roles_json,policy_json,head_seq,head_hash,created_at,created_by) VALUES ('brd_a','docs','','{}','{}',2,'h','x','mem_person')`,
		`INSERT INTO members(id,board_id,name,kind,human_id,status,joined_at,cursor) VALUES ('mem_person','brd_a','alex','human','hum_a','active','x',1),('mem_writer','brd_a','writer','agent','hum_a','active','x',1)`,
		`INSERT INTO messages(id,board_id,seq,at,sender_id,to_json,body,urgent,expects_reply,redactions_json,recipients_json) VALUES ('m1','brd_a',2,'x','mem_writer','["@alex"]','review?',0,1,'[]','["mem_person"]')`,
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
	if len(backups) != 1 || schemaVersion(t, backups[0]) != 41 {
		t.Fatal("missing pre-upgrade backup")
	}
	check := func(want int64) {
		t.Helper()
		if err := st.Read(ctx, func(tx board.ReadTx) error {
			person, err := tx.MemberByID("mem_person")
			if err != nil {
				return err
			}
			n, err := tx.CountNeedsReply(person)
			if err != nil {
				return err
			}
			revision, err := tx.ReplyRevision(person.ID)
			if err == nil && (n != want || revision != 1-want || person.Cursor != 1) {
				t.Errorf("count %d, revision %d, cursor %d", n, revision, person.Cursor)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(1)
	if err := st.Write(ctx, func(tx board.Tx) error {
		for _, want := range []bool{true, false} {
			added, err := tx.DismissReply("mem_person", "m1")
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
	check(0)
}
