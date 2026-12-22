package api_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/leonidas1712/aboard/server/internal/api"
)

func (s *testServer) renameAgent(token, board, member, from, to, key string) answer {
	s.t.Helper()
	return s.call("POST", "/v1/boards/"+board+"/members/"+member+"/rename", token, map[string]any{"expected_name": from, "name": to}, key)
}

func TestAgentRenameOwnershipAndReplay(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	b := s.teamBoard()
	a := b.mayaAgent
	rename := func(token, from, to, key string) answer { return s.renameAgent(token, b.board, a.id, from, to, key) }
	for _, token := range []string{b.sam, b.samAg.token, s.owner, s.agentOf(b.maya, b.board).token} {
		s.want(rename(token, a.name, "reviewer-blue", ""), 403, "agent_owner_required")
	}
	s.want(rename(s.delegate(b.maya), a.name, "reviewer-blue", ""), 403, "forbidden")
	s.want(rename(b.maya, a.name, b.samAg.name, ""), 409, "name_taken")
	s.want(rename(b.maya, a.name, "maya", ""), 409, "name_taken")
	s.want(rename(b.maya, a.name, "bad--name", ""), 400, "invalid_request")
	first := rename(b.maya, a.name, "reviewer-blue", "rename-1")
	s.want(first, 200, "")
	if first.str("member_id") != a.id || first.str("board") != b.board || first.str("before") != a.name || first.str("name") != "reviewer-blue" || first.body["changed"] != true {
		t.Fatalf("wrong receipt: %s", first.raw)
	}
	replay := rename(b.maya, a.name, "reviewer-blue", "rename-1")
	s.want(replay, 200, "")
	if replay.header.Get("Idempotent-Replayed") != "true" || replay.raw != first.raw {
		t.Fatalf("lost receipt: %s", replay.raw)
	}
	s.want(rename(b.maya, a.name, "stale", ""), 409, "agent_name_changed")
	same := rename(b.maya, "reviewer-blue", "reviewer-blue", "")
	s.want(same, 200, "")
	if same.body["changed"] != false {
		t.Fatalf("same-name rename changed: %s", same.raw)
	}
	me, err := s.client(a.token).GetMeWithResponse(context.Background())
	mustStatus(t, me, err, 200)
	if me.JSON200.Id != a.id || me.JSON200.Name != "reviewer-blue" {
		t.Fatal("identity or credential changed")
	}
	changes := 0
	for _, ev := range s.eventsAfter(s.owner, b.board, 0) {
		if ev["type"] != "agent.renamed" {
			continue
		}
		changes++
		data, _ := ev["data"].(map[string]any)
		if data["member_id"] != a.id || data["before"] != a.name || data["after"] != "reviewer-blue" {
			t.Fatalf("bad event: %v", ev)
		}
	}
	if changes != 1 {
		t.Fatalf("rename events: %d", changes)
	}
	s.want(s.renameAgent(b.sam, b.board, b.samAg.id, b.samAg.name, a.name, ""), 409, "name_taken")
	s.want(rename(a.token, "reviewer-blue", a.name, ""), 200, "")
	s.want(s.removeAgent(b.maya, b.board, a.id, ""), 200, "")
	s.want(rename(b.maya, a.name, "reviewer-blue", "rename-1"), 404, "agent_not_found")
	s.want(s.renameAgent(b.sam, b.board, b.samAg.id, b.samAg.name, "reviewer-blue", ""), 409, "name_taken")
}

func TestAgentRenameDelivery(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	ctx := context.Background()
	room, writer, reviewer := s.pair("recommended")
	me, err := s.client(writer).GetMeWithResponse(ctx)
	mustStatus(t, me, err, 200)
	old := "@" + me.JSON200.Name
	before := say(s, s.owner, room, []string{old}, "Waiting for "+old)
	mustStatus(t, before, nil, 201)
	db, err := sql.Open("sqlite", s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	sealed := func() string {
		t.Helper()
		var v string
		if err := db.QueryRowContext(ctx, "SELECT actor_json || data_json || hash FROM events WHERE type='message.posted' AND seq=?", before.JSON201.Seq).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	original := sealed()
	s.want(s.renameAgent(writer, room, me.JSON200.Id, me.JSON200.Name, "blue", ""), 200, "")
	if original != sealed() {
		t.Fatal("sealed message event changed")
	}
	after := say(s, s.owner, room, []string{old, "@blue"}, "Now "+old+" and @blue")
	mustStatus(t, after, nil, 201)
	m := after.JSON201
	if len(m.To) != 1 || m.To[0] != "@blue" || len(m.Mentions) != 1 || m.Mentions[0].Text != old || m.Mentions[0].Id != me.JSON200.Id || !m.Mentions[0].Wakes {
		t.Fatalf("duplicate or misdirected alias: %s", after.Body)
	}
	reply := s.call("POST", "/v1/boards/"+room+"/messages", s.owner, map[string]any{"reply_to": before.JSON201.Id, "body": "Still waiting"}, "")
	s.want(reply, 201, "")
	for _, token := range []string{writer, reviewer} {
		inbox, err := s.client(token).GetInboxWithResponse(ctx, nil)
		mustStatus(t, inbox, err, 200)
		timeline, err := s.client(token).ListMessagesWithResponse(ctx, room, nil)
		mustStatus(t, timeline, err, 200)
		want := 3
		if token == reviewer {
			want = 0
		}
		if len(inbox.JSON200.Messages) != want || len(timeline.JSON200.Messages) != want {
			t.Fatalf("expected %d messages after rename, inbox %s, timeline %s", want, inbox.Body, timeline.Body)
		}
		if want > 0 {
			first := inbox.JSON200.Messages[0]
			if first.Id != before.JSON201.Id || first.Seq != before.JSON201.Seq || first.Body != "Waiting for "+old || first.To[0] != "@blue" {
				t.Fatal("history, target or order lost")
			}
		}
	}
	// The old handle is reserved even for a newly joined agent. Other rooms
	// may use it, and auto-allocation must skip that name on this board.
	role := "writer"
	taken, err := s.client(s.owner).JoinWithResponse(ctx, nil, api.JoinRequest{Board: &room, Role: &role, Name: &me.JSON200.Name})
	mustStatus(t, taken, err, 409)
	fresh, err := s.client(s.owner).JoinWithResponse(ctx, nil, api.JoinRequest{Board: &room, Role: &role})
	mustStatus(t, fresh, err, 201)
	if fresh.JSON201.Agent.Name == me.JSON200.Name {
		t.Fatal("alias recycled")
	}
	s.clock.Advance(2 * time.Minute)
	other, second, _ := s.pair("recommended")
	otherMe, err := s.client(second).GetMeWithResponse(ctx)
	mustStatus(t, otherMe, err, 200)
	if otherMe.JSON200.Name != me.JSON200.Name {
		t.Fatal("renaming affected another board")
	}
	s.want(s.renameAgent(s.owner, other, me.JSON200.Id, "blue", "green", ""), 404, "agent_not_found")
}

func TestAgentRenameConcurrentClaims(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	b := s.teamBoard()
	ch := make(chan answer, 2)
	for _, a := range []seat{b.mayaAgent, b.samAg} {
		go func() { ch <- s.renameAgent(a.token, b.board, a.id, a.name, "one-name", "") }()
	}
	first, second := <-ch, <-ch
	if first.status != 200 {
		first, second = second, first
	}
	s.want(first, 200, "")
	s.want(second, 409, "name_taken")
}

func TestAgentRenamePendingPrivateAsk(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	b := s.teamBoard()
	a := b.mayaAgent
	path := "/v1/boards/" + b.board + "/messages"
	ask := s.call("POST", path, a.token, map[string]any{"to": []string{"@alex"}, "body": "unshared question", "ask": map[string]any{"options": []string{"answer one", "answer two"}}}, "")
	s.want(ask, 201, "")
	s.want(s.renameAgent(b.maya, b.board, a.id, a.name, "helper", ""), 200, "")
	reply := s.call("POST", path, s.owner, map[string]any{"reply_to": ask.str("id"), "body": "unshared comment", "answer": map[string]any{"option": 2}}, "")
	s.want(reply, 201, "")
	for _, token := range []string{a.token, b.maya, b.samAg.token} {
		page := s.call("GET", path, token, nil, "")
		s.want(page, 200, "")
		if strings.Contains(page.raw, "unshared") || strings.Contains(page.raw, "answer one") || strings.Contains(page.raw, "answer two") != (token == a.token) {
			t.Fatalf("privacy after rename: %s", page.raw)
		}
	}
}

func TestAgentRenameArchiveAndPersonReservations(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	b := s.teamBoard()
	a := b.mayaAgent
	s.want(s.renameAgent(b.maya, b.board, a.id, a.name, "helper", "before-archive"), 200, "")
	r, err := s.client(b.maya).RenamePersonWithResponse(t.Context(), "maya", nil, api.PersonRename{Handle: a.name})
	mustStatus(t, r, err, 409)
	r, err = s.client(b.maya).RenamePersonWithResponse(t.Context(), "maya", nil, api.PersonRename{Handle: "may"})
	mustStatus(t, r, err, 200)
	s.want(s.renameAgent(b.maya, b.board, a.id, "helper", "maya", ""), 409, "name_taken")
	s.want(s.removeAgent(b.maya, b.board, a.name, ""), 404, "agent_not_found")
	requireLifecycleCall(t, s.lifecycleCall(s.owner, "POST", "/v1/boards/"+b.board+"/archive", "", nil), 200, "")
	s.want(s.renameAgent(b.maya, b.board, a.id, "helper", "blue", ""), 409, "board_archived")
	s.want(s.renameAgent(b.maya, b.board, a.id, a.name, "helper", "before-archive"), 409, "board_archived")
}
