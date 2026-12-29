package api_test

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/api"
)

func TestDismissReplyIsPrivateAndDoesNotAnswerOrAcknowledge(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	ctx := context.Background()
	name, writer, reviewer := s.pair("starter")
	maya := s.addHuman("maya")
	added, err := s.client(s.owner).AddPersonWithResponse(ctx, name, nil, api.AddPersonRequest{Handle: "maya"})
	mustStatus(t, added, err, 201)
	to := []string{"@alex", "@maya", "@reviewer"}
	q, err := s.client(writer).PostMessageWithResponse(ctx, name, nil, api.PostMessageRequest{Body: "Can someone check?", To: &to, ExpectsReply: ptrTrue()})
	mustStatus(t, q, err, 201)
	msg := q.JSON201
	r, err := s.client(reviewer).PostMessageWithResponse(ctx, name, nil, api.PostMessageRequest{Body: "Checked.", ReplyTo: &msg.Id})
	mustStatus(t, r, err, 201)
	start, unread := s.position(s.owner, name)
	check := func(token string, want int) {
		t.Helper()
		n := s.needsReply(token, name)
		if n == nil || *n != want || s.waitingReplies(token, nil).Count != int64(want) {
			t.Fatalf("expected %d in board and inbox", want)
		}
	}
	check(s.owner, 1)
	check(maya, 1)
	before, err := s.client(s.owner).GetBoardWithResponse(ctx, name)
	mustStatus(t, before, err, 200)
	browser := s.cookieBrowser(s.owner)
	path := "/v1/messages/" + msg.Id + "/reply-dismissal"
	noCSRF := s.send(http.MethodPut, path, nil, func(r *http.Request) { r.AddCookie(browser.cookie); s.fromPage(r) })
	if noCSRF.status != 403 {
		t.Fatalf("no CSRF: %d", noCSRF.status)
	}
	tab := s.openStream(s.owner)
	_ = tab.unread()
	if res := browser.do(http.MethodPut, path, nil); res.status != 200 {
		t.Fatalf("browser dismissal: %d", res.status)
	}
	if u := tab.unread(); u.ReadUpTo != start || u.Unread != unread || u.ReplyRevision != 1 {
		t.Fatalf("private stream update: %+v", u)
	}
	for range 2 {
		d := s.call("PUT", path, s.owner, nil, "repeat-dismiss")
		s.want(d, 200, "")
		if d.body["dismissed"] != true {
			t.Fatal(d.raw)
		}
	}
	check(s.owner, 0)
	check(maya, 1)
	if pos, n := s.position(s.owner, name); pos != start || n != unread {
		t.Fatal("cursor or unread changed")
	}
	if _, got := s.receipts(writer, name, msg.Seq); got["alex"] != "pending" {
		t.Fatal("dismissal counted as read", got)
	}
	after, err := s.client(s.owner).GetBoardWithResponse(ctx, name)
	mustStatus(t, after, err, 200)
	if before.JSON200.HeadSeq != after.JSON200.HeadSeq {
		t.Fatal("a dismissal added a board event")
	}
	for _, tc := range []struct {
		token string
		want  *bool
	}{{s.owner, new(true)}, {maya, new(false)}, {writer, nil}} {
		list, err := s.client(tc.token).ListMessagesWithResponse(ctx, name, nil)
		mustStatus(t, list, err, 200)
		if len(list.JSON200.Messages) != 2 || !reflect.DeepEqual(list.JSON200.Messages[0].ReplyDismissed, tc.want) {
			t.Fatal("wrong personal projection")
		}
	}
	next := s.expectReply(writer, name, "One more question", &msg.Id)
	check(s.owner, 1)
	if s.waitingReplies(s.owner, nil).Messages[0].Id != next.Id {
		t.Fatal("hid a new request")
	}
	// A real answer after dismissal remains possible.
	sent, err := s.client(s.owner).PostMessageWithResponse(ctx, name, nil, api.PostMessageRequest{Body: "My answer.", ReplyTo: &msg.Id})
	mustStatus(t, sent, err, 201)
}

func TestDismissReplyRequiresAnOrdinaryRequestToTheCurrentPerson(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, writer, _ := s.pair("starter")
	outsider := s.addHuman("outsider")
	req := s.expectReply(writer, name, "Check this", nil)
	dismiss := func(token, id string, status int) {
		t.Helper()
		s.want(s.call("PUT", "/v1/messages/"+id+"/reply-dismissal", token, nil, ""), status, map[int]string{403: "human_token_required", 404: "message_not_found"}[status])
	}
	dismiss(writer, req.Id, 403)
	s.want(s.call("PUT", "/v1/messages/"+req.Id+"/reply-dismissal", s.delegate(s.owner), nil, ""), 403, "forbidden")
	dismiss(outsider, req.Id, 404)
	for _, payload := range []map[string]any{
		{"body": "Anyone?", "to": []string{"all"}, "expects_reply": true},
		{"body": "FYI", "to": []string{"@alex"}},
		{"body": "Agent only", "to": []string{"@reviewer"}, "expects_reply": true},
		{"body": "Choose", "to": []string{"@alex"}, "ask": map[string]any{"options": []string{"Yes", "No"}}},
	} {
		m := s.call("POST", "/v1/boards/"+name+"/messages", writer, payload, "")
		s.want(m, 201, "")
		dismiss(s.owner, m.str("id"), 404)
	}
	later := s.expectReply(writer, name, "Newer request", &req.Id)
	dismiss(s.owner, later.Id, 200)
	if s.waitingReplies(s.owner, nil).Count != 0 {
		t.Fatal("older request resurfaced in inbox")
	}
	if n := s.needsReply(s.owner, name); n == nil || *n != 2 {
		t.Fatal("another request or structured ask was cleared")
	}
}

func TestDismissReplyReplayRechecksDeletedRequest(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, _, _ := s.pair("starter")
	maya := s.addHuman("maya")
	added, err := s.client(s.owner).AddPersonWithResponse(t.Context(), name, nil, api.AddPersonRequest{Handle: "maya"})
	mustStatus(t, added, err, 201)
	q := s.expectReply(maya, name, "Could you review?", nil)
	path := "/v1/messages/" + q.Id
	dismiss := func() answer { return s.call("PUT", path+"/reply-dismissal", s.owner, nil, "dismiss") }
	s.want(dismiss(), 200, "")
	s.want(s.call("DELETE", path, maya, nil, ""), 200, "")
	s.want(dismiss(), 404, "message_not_found")
}

func TestReplyRevisionIsPersonalOnListBoardAndFirstStreamEvent(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	ctx := t.Context()
	name, writer, _ := s.pair("starter")
	maya := s.addHuman("maya")
	added, err := s.client(s.owner).AddPersonWithResponse(ctx, name, nil, api.AddPersonRequest{Handle: "maya"})
	mustStatus(t, added, err, 201)
	q, err := s.client(writer).PostMessageWithResponse(ctx, name, nil, api.PostMessageRequest{
		Body: "Review?", To: &[]api.Target{"@alex", "@maya"}, ExpectsReply: ptrTrue(),
	})
	mustStatus(t, q, err, 201)
	check := func(token string, revision int64, count int) {
		t.Helper()
		detail, err := s.client(token).GetBoardWithResponse(ctx, name)
		mustStatus(t, detail, err, 200)
		list, err := s.client(token).ListBoardsWithResponse(ctx, nil)
		mustStatus(t, list, err, 200)
		if len(list.JSON200.Boards) != 1 {
			t.Fatal("missing board")
		}
		for _, b := range []api.Board{*detail.JSON200, list.JSON200.Boards[0]} {
			if b.ReplyRevision == nil || *b.ReplyRevision != revision || b.NeedsReply == nil || *b.NeedsReply != count || b.SupportsReadReplyTo == nil || !*b.SupportsReadReplyTo {
				t.Fatalf("want revision %d with %d reminders and reply support, got %+v", revision, count, b)
			}
		}
	}
	check(s.owner, 0, 1)
	tab := s.openStream(s.owner)
	initial := tab.unread()
	s.want(s.call("PUT", "/v1/messages/"+q.JSON201.Id+"/reply-dismissal", s.owner, nil, ""), 200, "")
	updated := tab.unread()
	if initial.ReplyRevision != 0 || updated.ReplyRevision != 1 || initial.Unread != updated.Unread || initial.ReadUpTo != updated.ReadUpTo || s.openStream(s.owner).unread() != updated {
		t.Fatalf("stream revisions before and after dismissal: %+v / %+v", initial, updated)
	}
	check(s.owner, 1, 0)
	check(maya, 0, 1)
	if got := s.openStream(maya).unread().ReplyRevision; got != 0 {
		t.Fatalf("another person's revision in stream: %d", got)
	}
	for _, token := range []string{writer, s.delegate(s.owner)} {
		list, err := s.client(token).ListBoardsWithResponse(ctx, nil)
		mustStatus(t, list, err, 200)
		if len(list.JSON200.Boards) != 1 || list.JSON200.Boards[0].ReplyRevision != nil || list.JSON200.Boards[0].SupportsReadReplyTo != nil {
			t.Fatal("an agent or delegation received a person's fields")
		}
	}
	removed, err := s.client(s.owner).RemovePersonWithResponse(ctx, name, "maya", nil)
	mustStatus(t, removed, err, 200)
	outside, err := s.client(maya).GetBoardWithResponse(ctx, name)
	mustStatus(t, outside, err, 200)
	if outside.JSON200.OnBoard || outside.JSON200.ReplyRevision != nil || outside.JSON200.SupportsReadReplyTo != nil {
		t.Fatal("an open board card retained personal fields after removal")
	}
}

func TestDismissReplyExcludesStructuredDecisions(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	ctx := t.Context()
	name, _, reviewer := s.pair("starter")
	q, err := s.client(s.owner).PostMessageWithResponse(ctx, name, nil, api.PostMessageRequest{
		Body: "Approve?", To: &[]api.Target{"@reviewer"}, Ask: &api.AskRequest{Options: &[]string{"Yes", "No"}},
	})
	mustStatus(t, q, err, 201)
	decision := func(body string) api.Message {
		t.Helper()
		r, err := s.client(reviewer).PostMessageWithResponse(ctx, name, nil, api.PostMessageRequest{
			Body: body, ReplyTo: &q.JSON201.Id, To: &[]api.Target{"@alex"},
			Answer: &api.AnswerRequest{Option: ptr(1)}, ExpectsReply: ptrTrue(),
		})
		mustStatus(t, r, err, 201)
		list, err := s.client(s.owner).ListMessagesWithResponse(ctx, name, nil)
		mustStatus(t, list, err, 200)
		messages := list.JSON200.Messages
		if len(messages) == 0 {
			t.Fatal("the recorded decision was missing")
		}
		m := messages[len(messages)-1]
		if m.Id != r.JSON201.Id || m.Answer == nil || !m.ExpectsReply {
			t.Fatal("the recorded decision or its original flag was lost")
		}
		if m.ReplyDismissed != nil {
			t.Error("a decision offered personal dismissal")
		}
		return m
	}
	first := decision("Approved")
	if n := s.needsReply(s.owner, name); n == nil || *n != 0 {
		t.Error("the board counted a decision as a reminder")
	}
	if got := s.waitingReplies(s.owner, nil); got.Count != 0 || len(got.Messages) != 0 {
		t.Error("a decision entered the inbox")
	}

	// A later decision by the same seat must not replace a real request
	// in the same thread.
	request := s.expectReply(reviewer, name, "Could you check?", &first.Id)
	decision("Still approved")
	if n := s.needsReply(s.owner, name); n == nil || *n != 1 {
		t.Error("the board should count only the ordinary request")
	}
	if got := s.waitingReplies(s.owner, nil); got.Count != 1 || len(got.Messages) != 1 || got.Messages[0].Id != request.Id {
		t.Error("the ordinary request was superseded by a decision")
	}
	s.want(s.call("PUT", "/v1/messages/"+first.Id+"/reply-dismissal", s.owner, nil, "decision"), 404, "message_not_found")
	b, err := s.client(s.owner).GetBoardWithResponse(ctx, name)
	mustStatus(t, b, err, 200)
	if b.JSON200.ReplyRevision == nil || *b.JSON200.ReplyRevision != 0 {
		t.Fatal("a rejected dismissal changed the reminder revision")
	}
}

func TestDismissReplyExcludesPrivateAskFollowups(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	ctx := t.Context()
	name, writer, _ := s.pair("starter")
	q, err := s.client(writer).PostMessageWithResponse(ctx, name, nil, api.PostMessageRequest{
		Body: "Proceed?", Ask: &api.AskRequest{},
	})
	mustStatus(t, q, err, 201)
	a, err := s.client(s.owner).PostMessageWithResponse(ctx, name, nil, api.PostMessageRequest{Body: "Yes", ReplyTo: &q.JSON201.Id})
	mustStatus(t, a, err, 201)
	nested := s.expectReply(writer, name, "Noted", &a.JSON201.Id)
	s.want(s.call("PUT", "/v1/messages/"+nested.Id+"/reply-dismissal", s.owner, nil, ""), 404, "message_not_found")
	if n := s.needsReply(s.owner, name); n == nil || *n != 0 {
		t.Error("the board counted a private follow-up as a reminder")
	}
	if got := s.waitingReplies(s.owner, nil); got.Count != 0 || len(got.Messages) != 0 {
		t.Error("a private follow-up entered ordinary reminders")
	}
}
