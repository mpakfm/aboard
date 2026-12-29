package api_test

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/api"
)

type replyReceipt struct {
	Member   api.MemberRef `json:"member"`
	State    string        `json:"state"`
	ReplySeq int           `json:"reply_seq"`
}

func (s *testServer) replyReceipts(token, board string, seq int) map[string]replyReceipt {
	s.t.Helper()
	got := s.call("GET", "/v1/boards/"+board+"/messages/"+strconv.Itoa(seq)+"/receipts", token, nil, "")
	s.want(got, 200, "")
	var read struct {
		Recipients []replyReceipt `json:"recipients"`
	}
	if err := json.Unmarshal([]byte(got.raw), &read); err != nil {
		s.t.Fatal(err)
	}
	out := make(map[string]replyReceipt, len(read.Recipients))
	for _, row := range read.Recipients {
		out[row.Member.Name] = row
	}
	return out
}

func TestReplyReceiptsTrackEachOriginalRecipient(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	ctx := t.Context()
	name, writer, reviewer := s.pair("recommended")
	maya := s.addHuman("maya")
	add, err := s.client(s.owner).AddPersonWithResponse(ctx, name, nil, api.AddPersonRequest{Handle: "maya"})
	mustStatus(t, add, err, 201)
	original := say(s, writer, name, []string{"@reviewer", "@maya"}, "question").JSON201
	reply := func(token, to, parent string) api.Message {
		t.Helper()
		r, err := s.client(token).PostMessageWithResponse(ctx, name, nil, api.PostMessageRequest{
			Body: "answer", ReplyTo: &parent, To: &[]api.Target{api.Target(to)},
		})
		mustStatus(t, r, err, 201)
		return *r.JSON201
	}
	expect := func(viewer, who, state string, seq int) {
		t.Helper()
		all := s.replyReceipts(viewer, name, original.Seq)
		if len(all) != 2 || all[who].State != state || all[who].ReplySeq != seq {
			t.Fatalf("want %s = %s / reply #%d, got %+v", who, state, seq, all)
		}
	}

	// A top-level post, a reply under an intermediate message, and a direct reply
	// from a non-recipient supply no evidence that the reviewer answered it.
	say(s, reviewer, name, []string{"@writer"}, "independent message")
	peer := reply(s.owner, "@reviewer", original.Id)
	reply(reviewer, "@writer", peer.Id)
	expect(writer, "reviewer", "pending", 0)
	expect(writer, "maya", "pending", 0)

	// Visibility is checked before picking the first answer. Humans on this board
	// can read the hidden reply; the original agent sender cannot.
	hidden := reply(reviewer, "@maya", original.Id)
	expect(writer, "reviewer", "pending", 0)
	direct := reply(reviewer, "@writer", original.Id)
	expect(writer, "reviewer", "pending", direct.Seq)
	expect(s.owner, "reviewer", "pending", hidden.Seq)
	expect(writer, "maya", "pending", 0)
	mustStatus(t, s.ackBoard(reviewer, name, original.Seq), nil, 200)
	expect(writer, "reviewer", "received", direct.Seq)

	one := reply(maya, "@writer", original.Id)
	two := reply(maya, "@writer", original.Id)
	expect(writer, "maya", "pending", one.Seq)
	deleted, err := s.client(maya).DeleteMessageWithResponse(ctx, one.Id, nil)
	mustStatus(t, deleted, err, 200)
	expect(writer, "maya", "pending", two.Seq)
	renamed, err := s.client(maya).RenamePersonWithResponse(ctx, "maya", nil, api.PersonRename{Handle: "sam"})
	mustStatus(t, renamed, err, 200)
	expect(writer, "sam", "pending", two.Seq)
	deleted, err = s.client(maya).DeleteMessageWithResponse(ctx, two.Id, nil)
	mustStatus(t, deleted, err, 200)
	expect(writer, "sam", "pending", 0)
}

func TestReplyReceiptsRespectPrivateOwnerAsk(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	ctx := t.Context()
	tb := s.teamBoard()
	ask, err := s.client(tb.mayaAgent.token).PostMessageWithResponse(ctx, tb.board, nil, api.PostMessageRequest{
		Body: "Private choice?", To: &[]api.Target{"@sam"}, Ask: &api.AskRequest{Options: &[]string{"one", "two"}},
	})
	mustStatus(t, ask, err, 201)
	selected := 1
	reply, err := s.client(tb.sam).PostMessageWithResponse(ctx, tb.board, nil, api.PostMessageRequest{
		Body: "Private note alongside decision", ReplyTo: &ask.JSON201.Id, Answer: &api.AnswerRequest{Option: &selected},
	})
	mustStatus(t, reply, err, 201)
	for _, viewer := range []string{tb.sam, tb.mayaAgent.token} {
		if got := s.replyReceipts(viewer, tb.board, ask.JSON201.Seq)["sam"].ReplySeq; got != reply.JSON201.Seq {
			t.Errorf("authorized reader has reply #%d, want #%d", got, reply.JSON201.Seq)
		}
	}
	for _, outsider := range []string{s.owner, tb.maya} {
		r, err := s.client(outsider).GetReceiptsWithResponse(ctx, tb.board, ask.JSON201.Seq)
		if code := errorCode(t, r, err, 404); code != "message_not_found" {
			t.Errorf("bystander can infer receipt: %s", code)
		}
	}
}
