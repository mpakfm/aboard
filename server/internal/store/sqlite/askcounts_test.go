package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/board"
	"github.com/leonidas1712/aboard/server/internal/clock"
	"github.com/leonidas1712/aboard/server/internal/ids"
	"github.com/leonidas1712/aboard/server/internal/notify"
)

// Count the actual database reads performed by a board request, including
// queries made inside the store. Only this test's single reader uses the counter.
type countedReader struct {
	driver  driver.Driver
	path    string
	queries int
}

func (r *countedReader) Driver() driver.Driver { return r.driver }

type readConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.QueryerContext
}

func (r *countedReader) Connect(_ context.Context) (driver.Conn, error) {
	c, err := r.driver.Open(r.path)
	if err != nil {
		return nil, err
	}
	rc, ok := c.(readConn)
	if !ok {
		_ = c.Close()
		return nil, errors.New("SQLite reader lacks context support")
	}
	return &countedReadConn{rc, r}, nil
}

type countedReadConn struct {
	readConn
	reader *countedReader
}

func (c *countedReadConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.reader.queries++
	return c.readConn.QueryContext(ctx, query, args)
}

func TestAskCountsKeepBoardReadsConstant(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	path := filepath.Join(t.TempDir(), "asks.db")
	st, err := Open(ctx, path, clk)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	counter := &countedReader{driver: st.db.Driver(), path: path}
	original := st.db
	defer func() { _ = original.Close() }()
	st.db = sql.OpenDB(counter)
	st.db.SetMaxOpenConns(1)
	svc := board.New(st, notify.NewInProcess(), clk, ids.New(rand.Reader), []byte("test digest key"),
		board.Config{ServerID: "srv_TEST", Mode: "local", JoinHost: "localhost"}, slog.New(slog.DiscardHandler))
	token, err := svc.BootstrapOwner(ctx, "alex", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	person, err := svc.Authenticate(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	v, err := svc.CreateBoard(ctx, person, board.NewBoard{Template: "writer-reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	name := v.Board.Name
	seat, err := svc.Join(ctx, person, board.JoinInput{Board: name, Role: "writer"})
	if err != nil {
		t.Fatal(err)
	}
	writer, err := svc.Authenticate(ctx, seat.Token)
	if err != nil {
		t.Fatal(err)
	}
	post := func(p board.Principal, m board.NewMessage) board.Message {
		t.Helper()
		saved, err := svc.PostMessage(ctx, p, name, m)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	ask := func(a board.NewAsk) board.Message {
		t.Helper()
		return post(writer, board.NewMessage{Body: "Question", Ask: &a})
	}
	ask(board.NewAsk{})
	at := clk.Now().Add(time.Minute)
	plan := "keep going"
	ask(board.NewAsk{GoingWith: &plan, GoingAt: &at})
	post(person, board.NewMessage{Body: "For the agent", To: []string{"@writer"}, Ask: &board.NewAsk{}})
	// Full ask projection is the reference for the lightweight counts.
	baseline := 0
	check := func(closed int, going int64) {
		t.Helper()
		list, err := svc.ListAsks(ctx, person, board.AskFilter{Board: name, ToMe: true, State: "open", Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		var reference board.AskCounts
		for _, item := range list.Asks {
			if item.Message.Ask.Blocking {
				reference.Blocking++
			} else {
				reference.GoingWith++
			}
		}
		counter.queries = 0
		detail, err := svc.GetBoard(ctx, person, name)
		if err != nil {
			t.Fatal(err)
		}
		if reference.Blocking != 1 || reference.GoingWith != going || detail.AsksToMe == nil || *detail.AsksToMe != reference || detail.NeedsReply == nil || *detail.NeedsReply != 1+going {
			t.Fatalf("closed=%d: board counts %+v, reference %+v", closed, detail.AsksToMe, reference)
		}
		t.Logf("closed=%d open=%+v board SQL queries=%d", closed, reference, counter.queries)
		if baseline == 0 {
			baseline = counter.queries
		}
		if counter.queries != baseline {
			t.Errorf("%d closed asks increased board reads from %d to %d", closed, baseline, counter.queries)
		}
	}
	closed := 0
	for _, size := range []int{0, 10, 50, 100} {
		for closed < size {
			q := ask(board.NewAsk{})
			if closed%2 == 0 {
				post(person, board.NewMessage{Body: "Proceed", ReplyTo: &q.ID})
			} else {
				post(writer, board.NewMessage{Body: "Withdraw", ReplyTo: &q.ID, Answer: &board.NewAnswer{Withdrawn: true}})
			}
			closed++
		}
		check(closed, 1)
	}
	clk.Advance(time.Minute - time.Millisecond)
	check(closed, 1)
	clk.Advance(time.Millisecond)
	check(closed, 0)
}

func TestAskCountsUseTheAnswerIndex(t *testing.T) {
	st, err := Open(t.Context(), filepath.Join(t.TempDir(), "asks.db"), clock.Real{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	rows, err := st.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+askStatusesQuery, "board", "person")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	indexed := false
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		t.Log(detail)
		if strings.Contains(detail, "SEARCH m") && strings.Contains(detail, "messages_answers") {
			indexed = true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !indexed {
		t.Fatal("the latest decision must not scan the message history for every question")
	}
}
