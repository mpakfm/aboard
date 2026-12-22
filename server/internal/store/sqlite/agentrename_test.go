package sqlite_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/board"
	"github.com/leonidas1712/aboard/server/internal/clock"
	"github.com/leonidas1712/aboard/server/internal/store/sqlite"
)

// A populated v37 database gains no aliases until the first committed rename.
func TestAgentRenameUpgradeAndRollback(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "aboard.db")
	st, err := sqlite.Open(ctx, path, clock.Real{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, q := range []string{
		"DROP TABLE agent_names", "PRAGMA user_version = 37",
		`INSERT INTO humans(id,name,role,created_at) VALUES ('hum_a','alex','admin','x')`,
		`INSERT INTO boards(id,name,charter,roles_json,policy_json,head_seq,head_hash,created_at,created_by) VALUES ('brd_a','docs','','{}','{}',1,'h','x','mem_person')`,
		`INSERT INTO members(id,board_id,name,kind,human_id,status,joined_at,cursor) VALUES ('mem_writer','brd_a','writer','agent','hum_a','active','x',17)`,
		`INSERT INTO messages(id,board_id,seq,at,sender_id,to_json,body,urgent,expects_reply,redactions_json) VALUES ('m1','brd_a',1,'x','mem_writer','["@writer","@writer-2"]','@writer',0,0,'[]')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	st, err = sqlite.Open(ctx, path, clock.Real{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	abort := errors.New("abort after projection")
	rename := func(stop error) error {
		return st.Write(ctx, func(tx board.Tx) error {
			m, err := tx.MemberByName("brd_a", "writer")
			if err != nil {
				return err
			}
			if err := tx.RenameAgent(m, "blue"); err != nil {
				return err
			}
			return stop
		})
	}
	check := func(name, want string, aliases int) {
		t.Helper()
		var count, cursor int
		var actual, to, body string
		err := db.QueryRowContext(ctx, `SELECT m.name, m.cursor, x.to_json, x.body, (SELECT count(*) FROM agent_names) FROM members m JOIN messages x ON x.sender_id=m.id WHERE m.id='mem_writer'`).Scan(&actual, &cursor, &to, &body, &count)
		if err != nil || cursor != 17 || actual != name || to != want || body != "@writer" || count != aliases {
			t.Fatalf("invalid projection: %s %d %s %s %d %v", actual, cursor, to, body, count, err)
		}
	}
	if err := rename(abort); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	check("writer", `["@writer","@writer-2"]`, 0)
	if err := rename(nil); err != nil {
		t.Fatal(err)
	}
	check("blue", `["@blue","@writer-2"]`, 1)
}
