package sqlite

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/board"
	"github.com/leonidas1712/aboard/server/internal/clock"
)

func TestDeleteMessageUpgradeAndRollback(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "messages.db")
	open := func() *Store {
		t.Helper()
		db, err := Open(ctx, file, clock.Real{})
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	st := open()
	for _, stmt := range []string{
		"DROP TABLE message_deletions", "PRAGMA user_version = 38",
		`INSERT INTO humans(id,name,role,created_at) VALUES ('hum_a','alex','admin','x')`,
		`INSERT INTO boards(id,name,charter,roles_json,policy_json,head_seq,head_hash,created_at,created_by) VALUES ('brd_a','docs','','{}','{}',1,'h','x','mem_person')`,
		`INSERT INTO members(id,board_id,name,kind,human_id,status,joined_at,cursor) VALUES ('mem_person','brd_a','alex','human','hum_a','active','x',1)`,
		`INSERT INTO messages(id,board_id,seq,at,sender_id,to_json,body,urgent,expects_reply,redactions_json) VALUES ('m1','brd_a',1,'x','mem_person','["all"]','first',1,1,'[]')`,
	} {
		if _, err := st.db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	check := func(body string, deleted bool) {
		t.Helper()
		if err := st.Read(ctx, func(tx board.ReadTx) error {
			m, err := tx.MessageByID("m1")
			if err == nil && (m.Body != body || m.Deleted != deleted || m.Seq != 1 || m.Urgent == deleted || m.ExpectsReply == deleted) {
				t.Errorf("unexpected projection after upgrade: %+v", m)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	change := func(stop error) error {
		return st.Write(ctx, func(tx board.Tx) error {
			if err := tx.DeleteMessageText("m1", "deleted"); err != nil {
				return err
			}
			return stop
		})
	}
	check("first", false)
	stop := errors.New("stop")
	if err := change(stop); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	check("first", false)
	if err := change(nil); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	defer func() { _ = st.Close() }()
	check("deleted", true)
}
