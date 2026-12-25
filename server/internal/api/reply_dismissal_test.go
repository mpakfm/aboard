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
