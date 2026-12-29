package api_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/api"
	"github.com/leonidas1712/aboard/server/internal/board"
)

func TestReadReplyToPreservesGapsAndSurvivesDeletion(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	ctx := t.Context()
	name, writer, _ := s.pair("starter")
	maya := s.addHuman("maya")
	add, err := s.client(s.owner).AddPersonWithResponse(ctx, name, nil, api.AddPersonRequest{Handle: "maya"})
	mustStatus(t, add, err, 201)
	start, _ := s.position(maya, name)
	a := say(s, writer, name, []string{"@maya"}, "earlier").JSON201
	b := say(s, writer, name, []string{"@maya", "@alex"}, "visible").JSON201
	tabs := []*eventStream{s.openStream(maya), s.openStream(maya)}
	for _, tab := range tabs {
		if u := tab.unread(); u.ReadUpTo != start || u.Unread != 2 {
			t.Fatalf("initial position: %+v", u)
		}
	}
	reply := func(key string) api.Message {
		t.Helper()
		params := &api.PostMessageParams{IdempotencyKey: &key}
		r, err := s.client(maya).PostMessageWithResponse(ctx, name, params, api.PostMessageRequest{
			Body: "answer", ReplyTo: &b.Id, ReadReplyTo: ptrTrue(),
		})
		mustStatus(t, r, err, 201)
		return *r.JSON201
	}
	one := reply("one")
	if replay := reply("one"); replay.Id != one.Id || s.boardHead(s.owner, name).Seq != b.Seq+1 {
		t.Fatal("a saved retry changed the board")
	}
	if pos, unread := s.position(maya, name); pos != start || unread != 1 {
		t.Fatalf("after reply: position %d, unread %d", pos, unread)
	}
	for _, tab := range tabs {
		if u := tab.unread(); u.ReadUpTo != start || u.Unread != 1 {
			t.Fatalf("position after reply: %+v", u)
		}
	}
	if earlier := s.replyReceipts(writer, name, a.Seq)["maya"]; earlier.State != "pending" || earlier.ReplySeq != 0 {
		t.Fatalf("earlier receipt: %+v", earlier)
	}
	expect := func(person string, seq int) {
		t.Helper()
		all := s.replyReceipts(writer, name, b.Seq)
		if len(all) != 2 || all["alex"].State != "pending" || all["alex"].ReplySeq != 0 || all[person].State != "read" || all[person].ReplySeq != seq {
			t.Fatalf("receipts of the parent: %+v", all)
		}
	}
	two := reply("two")
	expect("maya", one.Seq)
	deleted, err := s.client(maya).DeleteMessageWithResponse(ctx, one.Id, nil)
	mustStatus(t, deleted, err, 200)
	renamed, err := s.client(maya).RenamePersonWithResponse(ctx, "maya", nil, api.PersonRename{Handle: "sam"})
	mustStatus(t, renamed, err, 200)
	expect("sam", two.Seq)
	deleted, err = s.client(maya).DeleteMessageWithResponse(ctx, two.Id, nil)
	mustStatus(t, deleted, err, 200)
	expect("sam", 0)
	if ack := s.ackBoard(maya, name, a.Seq); ack.JSON200 == nil || ack.JSON200.ReadUpTo != b.Seq || ack.JSON200.Unread != 0 {
		t.Fatalf("closing the gap: %s", ack.Body)
	}
	third := reply("three")
	expect("sam", third.Seq)
	removed, err := s.client(s.owner).RemovePersonWithResponse(ctx, name, "sam", nil)
	mustStatus(t, removed, err, 200)
	if all := s.replyReceipts(writer, name, b.Seq); len(all) != 1 || all["alex"].State != "pending" {
		t.Fatalf("receipt retained after removal: %+v", all)
	}
	denied, err := s.client(maya).GetReceiptsWithResponse(ctx, name, b.Seq)
	mustStatus(t, denied, err, 403)
	events, _ := s.eventsOf(s.owner, name)
	for _, e := range events {
		if strings.Contains(string(e.Data), "read_reply_to") {
			t.Fatal("a private read was recorded in the log")
		}
	}
}

func TestReadReplyToRejectsInvalidOrInaccessibleParents(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	tb := s.teamBoard()
	path := "/v1/boards/" + tb.board + "/messages"
	own := s.say(tb.sam, tb.board, "mine")
	gone := s.say(tb.maya, tb.board, "gone")
	s.want(s.call("DELETE", "/v1/messages/"+gone.Id, tb.maya, nil, ""), 200, "")
	foreign := s.say(s.owner, s.newBoard(), "another board")
	q, err := s.client(tb.mayaAgent.token).PostMessageWithResponse(t.Context(), tb.board, nil, api.PostMessageRequest{
		Body: "Decision?", To: &[]api.Target{"@sam"}, Ask: &api.AskRequest{Options: &[]string{"yes", "no"}},
	})
	mustStatus(t, q, err, 201)
	ordinary := say(s, tb.maya, tb.board, []string{"@sam"}, "ordinary").JSON201
	start, unread := s.position(tb.sam, tb.board)
	before := s.boardHead(s.owner, tb.board)
	for _, tc := range []struct {
		token  string
		id     string
		status int
		code   string
	}{
		{tb.samAg.token, ordinary.Id, 403, "human_token_required"},
		{s.delegate(tb.sam), ordinary.Id, 403, "forbidden"},
		{tb.sam, "", 422, "invalid_request"},
		{tb.sam, own.Id, 422, "invalid_request"},
		{tb.sam, gone.Id, 409, "message_deleted"},
		{tb.sam, foreign.Id, 404, "message_not_found"},
		{tb.sam, q.JSON201.Id, 422, "invalid_request"},
		{s.owner, q.JSON201.Id, 404, "message_not_found"},
	} {
		in := api.PostMessageRequest{Body: "answer", ReadReplyTo: ptrTrue()}
		if tc.id != "" {
			in.ReplyTo = &tc.id
		}
		s.want(s.call("POST", path, tc.token, in, ""), tc.status, tc.code)
	}
	probe := func(id string) string {
		t.Helper()
		got := s.call("POST", path, s.owner, api.PostMessageRequest{Body: "answer", ReplyTo: &id, ReadReplyTo: ptrTrue()}, "")
		s.want(got, 404, "message_not_found")
		return got.raw
	}
	if probe(q.JSON201.Id) != probe(foreign.Id) {
		t.Fatal("a hidden ask is distinguishable from a missing parent")
	}
	for _, in := range []api.PostMessageRequest{
		{Body: "ask", ReadReplyTo: ptrTrue(), Ask: &api.AskRequest{}, To: &[]api.Target{"@maya"}},
		{Body: "choose", ReadReplyTo: ptrTrue(), ReplyTo: &q.JSON201.Id, Answer: &api.AnswerRequest{Option: ptr(1)}},
	} {
		s.want(s.call("POST", path, tb.sam, in, ""), 422, "invalid_request")
	}
	if pos, n := s.position(tb.sam, tb.board); pos != start || n != unread || s.boardHead(s.owner, tb.board) != before {
		t.Fatal("a rejected action changed the read position or posted a message")
	}
	// Explicit false has the same semantics as omitting the option.
	in := api.PostMessageRequest{Body: "comment", ReplyTo: &ordinary.Id, ReadReplyTo: new(false)}
	s.want(s.call("POST", path, tb.sam, in, ""), 201, "")
	if got := s.replyReceipts(tb.maya, tb.board, ordinary.Seq)["sam"]; got.State != "pending" || got.ReplySeq == 0 {
		t.Fatalf("ordinary reply without acknowledgment: %+v", got)
	}
}

func TestReadReplyToRollbackAndResponseLoss(t *testing.T) {
	t.Parallel()
	var svc *board.Service
	s := newTestServer(t, func(o *api.Options) { svc = o.Service })
	name, writer, _ := s.pair("starter")
	b := s.expectReply(writer, name, "check this", nil)
	db, err := sql.Open("sqlite", s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	post := func() answer {
		return s.call("POST", "/v1/boards/"+name+"/messages", s.owner, api.PostMessageRequest{
			ReplyTo: &b.Id, Body: "done", ReadReplyTo: ptrTrue(),
		}, "reply")
	}
	// Fail as the individual read is merged, after the insert and cursor update.
	exec("CREATE TRIGGER refuse_merge BEFORE DELETE ON message_reads BEGIN SELECT RAISE(FAIL,'merge failed'); END")
	person, err := svc.Authenticate(t.Context(), s.owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostMessage(t.Context(), person, name, board.NewMessage{
		ReplyTo: &b.Id, Body: "done", ReadReplyTo: true,
	}); err == nil || !strings.Contains(err.Error(), "merge failed") {
		t.Fatalf("want injected failure, got %v", err)
	}
	s.want(post(), 500, "internal")
	if head := s.boardHead(s.owner, name); head.Seq != b.Seq {
		t.Fatal("a failed merge left a message in the log")
	}
	if got := s.replyReceipts(writer, name, b.Seq)["alex"]; got.State != "pending" || got.ReplySeq != 0 {
		t.Fatalf("rolled-back receipt: %+v", got)
	}
	exec("DROP TRIGGER refuse_merge")
	// The message transaction can commit before the HTTP response is saved.
	// Recover by reading the thread, without posting another answer.
	exec("CREATE TRIGGER refuse_cache BEFORE INSERT ON idempotency BEGIN SELECT RAISE(FAIL,'cache unavailable'); END")
	s.want(post(), 201, "")
	if pos, n := s.position(s.owner, name); pos != b.Seq || n != 0 {
		t.Fatalf("committed reply: position %d, unread %d", pos, n)
	}
	if got := s.replyReceipts(writer, name, b.Seq)["alex"]; got.State != "read" || got.ReplySeq != b.Seq+1 {
		t.Fatalf("receipt after response loss: %+v", got)
	}
	if parent := s.timeline(s.owner, name)["check this"]; parent.ReplyCount != 1 {
		t.Fatalf("thread has %d replies", parent.ReplyCount)
	}
}
