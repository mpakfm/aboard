package api_test

import (
	"strings"
	"testing"
	"time"
)

func (s *testServer) listedAgent(key, room, id string) map[string]any {
	s.t.Helper()
	resp := s.call("GET", "/v1/boards/"+room+"/members?removed=true", key, nil, "")
	s.want(resp, 200, "")
	members, _ := resp.body["members"].([]any)
	for _, v := range members {
		m, _ := v.(map[string]any)
		if m["id"] == id {
			return m
		}
	}
	s.t.Fatal("agent not listed")
	return nil
}

func TestAgentRestore(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	tb := s.teamBoard()
	a := tb.samAg
	path := "/v1/boards/" + tb.board + "/members/" + a.id + "/restore"
	join := map[string]any{"board": tb.board, "name": a.name, "role": "member"}
	old := s.listedAgent(tb.sam, tb.board, a.id)
	s.want(s.removeAgent(tb.sam, tb.board, a.id, ""), 200, "")
	m := s.listedAgent(tb.sam, tb.board, a.id)
	if m["can_restore"] != true || m["restore_until"] != nil {
		t.Fatal("owner cannot authorize reconnect")
	}
	body := map[string]any{"removed_at": m["removed_at"]}
	refused := s.call("POST", "/v1/join", tb.sam, join, "")
	s.want(refused, 409, "name_taken")
	if !strings.Contains(refused.str("error", "hint"), "Show removed") {
		t.Fatal("name conflict did not explain owner recovery")
	}
	for _, token := range []string{s.owner, tb.maya} {
		s.want(s.call("POST", path, token, body, ""), 403, "agent_owner_required")
	}
	s.want(s.call("POST", path, tb.mayaAgent.token, body, ""), 403, "human_token_required")
	s.want(s.call("POST", path, s.delegate(tb.sam), body, ""), 403, "forbidden")
	b := s.cookieBrowser(tb.sam)
	got := b.do("POST", path, body)
	if got.status != 200 {
		t.Fatalf("browser restore: %d %s", got.status, got.raw)
	}
	until := s.listedAgent(tb.sam, tb.board, a.id)["restore_until"]
	if until == nil {
		t.Fatal("no approval deadline")
	}
	for _, other := range []string{s.owner, tb.maya, tb.mayaAgent.token} {
		row := s.listedAgent(other, tb.board, a.id)
		if row["can_restore"] != nil || row["restore_until"] != nil {
			t.Fatal("another user sees authorization")
		}
	}
	s.want(s.call("GET", "/v1/me", a.token, nil, ""), 403, "agent_removed")
	s.want(s.call("POST", "/v1/join", tb.maya, join, ""), 409, "name_taken")
	s.clock.Advance(time.Minute)
	again := s.call("POST", path, tb.sam, body, "again")
	s.want(again, 200, "")
	if again.body["restore_until"] != until || again.body["token"] != nil {
		t.Fatal("retry extended grant or exposed token")
	}
	result := s.call("POST", "/v1/join", tb.sam, join, "restored")
	s.want(result, 201, "")
	fresh := result.str("token")
	if fresh == "" || fresh == a.token {
		t.Fatal("token was not rotated")
	}
	after := s.listedAgent(tb.sam, tb.board, a.id)
	if after["name"] != a.name || after["joined_at"] != old["joined_at"] || after["status"] != "active" || after["removed_at"] != nil {
		t.Fatal("agent identity changed or stayed removed")
	}
	s.want(s.call("GET", "/v1/me", a.token, nil, ""), 401, "unauthorized")
	s.want(s.call("GET", "/v1/me", fresh, nil, ""), 200, "")
	s.want(s.call("POST", "/v1/join", tb.sam, join, ""), 409, "name_taken")
	ev := s.eventsAfter(tb.sam, tb.board, 0)
	last := ev[len(ev)-1]
	if last["type"] != "agent.restored" || jsonAt(last, "data", "member_id") != a.id || jsonAt(last, "actor", "name") != "sam" {
		t.Fatal("no restore in audit trail")
	}
	s.want(s.removeAgent(tb.sam, tb.board, a.id, ""), 200, "")
	s.want(s.call("POST", path, tb.sam, body, ""), 409, "agent_removal_changed")
	s.want(s.call("POST", "/v1/join", tb.sam, join, ""), 409, "name_taken")
}

func TestAgentRestoreBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"moderated", "expired", "cancelled", "archived", "left", "revoked"} {
		t.Run(tc, func(t *testing.T) {
			t.Parallel()
			s := newTestServer(t)
			tb := s.teamBoard()
			base := "/v1/boards/" + tb.board
			path := base + "/members/" + tb.samAg.id + "/restore"
			remover := tb.sam
			if tc == "moderated" {
				remover = s.owner
			}
			s.want(s.removeAgent(remover, tb.board, tb.samAg.id, ""), 200, "")
			row := s.listedAgent(tb.sam, tb.board, tb.samAg.id)
			body := map[string]any{"removed_at": row["removed_at"]}
			if tc == "moderated" {
				if row["can_restore"] != nil {
					t.Fatal("moderation bypass")
				}
				s.want(s.call("POST", path, tb.sam, body, ""), 409, "agent_removal_changed")
				return
			}
			id, key := s.newKey(tb.sam, "approver")
			s.want(s.call("POST", path, key, body, "grant"), 200, "")
			replay := s.call("POST", path, key, body, "grant")
			s.want(replay, 200, "")
			if replay.header.Get("Idempotent-Replayed") != "true" {
				t.Fatal("grant not replayed")
			}
			switch tc {
			case "expired":
				dlg := s.delegate(tb.sam)
				other := s.joinSession(dlg, tb.board, "codex:occupied", map[string]any{"name": "other"})
				s.want(other, 201, "")
				s.clock.Advance(10 * time.Minute)
				s.want(s.joinSession(dlg, tb.board, "codex:occupied", map[string]any{"name": tb.samAg.name}), 409, "restore_session_conflict")
				s.want(s.call("GET", "/v1/me", other.str("token"), nil, ""), 200, "")
			case "cancelled":
				s.want(s.call("POST", path, tb.sam, map[string]any{"removed_at": row["removed_at"], "cancel": true}, ""), 200, "")
				s.want(s.call("POST", path, key, body, "grant"), 409, "agent_removal_changed")
			case "archived":
				s.want(s.call("POST", base+"/archive", s.owner, nil, ""), 200, "")
				s.want(s.call("POST", path, key, body, "grant"), 409, "board_archived")
				s.want(s.call("POST", base+"/restore", s.owner, nil, ""), 200, "")
			case "left":
				s.want(s.call("POST", base+"/leave", tb.sam, nil, ""), 200, "")
				s.want(s.call("POST", base+"/people", s.owner, map[string]any{"handle": "sam"}, ""), 201, "")
			case "revoked":
				s.revokeKey(tb.sam, id)
			}
			if s.listedAgent(tb.sam, tb.board, tb.samAg.id)["restore_until"] != nil {
				t.Fatal("stale authorization")
			}
			s.want(s.call("POST", "/v1/join", tb.sam, map[string]any{"board": tb.board, "name": tb.samAg.name, "role": "member"}, ""), 409, "name_taken")
		})
	}
}

func TestAgentRestoreDelegated(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	tb := s.teamBoard()
	dlg := s.delegate(tb.sam)
	join := func(session, name string) answer {
		return s.joinSession(dlg, tb.board, "codex:"+session, map[string]any{"name": name})
	}
	other := join("other", "neighbor")
	s.want(other, 201, "")
	first := join("first", "writer")
	s.want(first, 201, "")
	id := first.str("agent", "id")
	s.want(s.renameAgent(tb.sam, tb.board, id, "writer", "blue", ""), 200, "")
	msg := say(s, tb.sam, tb.board, []string{"@writer"}, "before removal")
	mustStatus(t, msg, nil, 201)
	s.want(s.call("POST", "/v1/me/leave", first.str("token"), nil, ""), 200, "")
	s.want(join("first", "blue"), 403, "agent_removed")
	s.clock.Advance(2 * time.Minute) // Start a new per-client join rate window.
	// A stale command must not fall through to reuse and rotate a sibling's token.
	s.want(join("other", "blue"), 409, "restore_session_conflict")
	s.want(s.call("GET", "/v1/me", other.str("token"), nil, ""), 200, "")
	row := s.listedAgent(tb.sam, tb.board, id)
	path := "/v1/boards/" + tb.board + "/members/" + id + "/restore"
	body := map[string]any{"removed_at": row["removed_at"]}
	s.want(s.call("POST", path, tb.sam, body, ""), 200, "")
	s.want(join("other", "blue"), 409, "restore_session_conflict")
	s.want(s.call("GET", "/v1/me", other.str("token"), nil, ""), 200, "")
	s.want(join("new", "writer"), 409, "name_taken")
	r := join("first", "blue")
	s.want(r, 200, "")
	if r.str("agent", "id") != id || r.body["reused"] != true {
		t.Fatal("new seat instead of recovery")
	}
	s.want(s.call("GET", "/v1/me", first.str("token"), nil, ""), 401, "unauthorized")
	after := say(s, tb.sam, tb.board, []string{"@writer"}, "after recovery")
	mustStatus(t, after, nil, 201)
	in, err := s.client(r.str("token")).GetInboxWithResponse(t.Context(), nil)
	mustStatus(t, in, err, 200)
	if len(in.JSON200.Messages) != 2 || in.JSON200.Messages[0].Id != msg.JSON201.Id || in.JSON200.Messages[1].Id != after.JSON201.Id {
		t.Fatal("old inbox or alias did not survive")
	}
}

func TestAgentRestoreDoesNotReopenInvitations(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	room, token, _ := s.pair("starter")
	me, err := s.client(token).GetMeWithResponse(t.Context())
	mustStatus(t, me, err, 200)
	a := me.JSON200
	invite := heldInvite(t, s, token)
	pending := heldInvite(t, s, token)
	approved := s.cookieBrowser(s.owner).do("POST", invite+"/allow", map[string]any{})
	secret, _ := jsonAt(approved.body, "invite", "invite").(string)
	if approved.status != 200 || secret == "" {
		t.Fatal("missing invitation")
	}
	s.want(s.removeAgent(s.owner, room, a.Id, ""), 200, "")
	row := s.listedAgent(s.owner, room, a.Id)
	path := "/v1/boards/" + room + "/members/" + a.Id + "/restore"
	s.want(s.call("POST", path, s.owner, map[string]any{"removed_at": row["removed_at"]}, ""), 200, "")
	s.restart()
	r := s.joinSession(s.delegate(s.owner), room, "codex:back", map[string]any{"name": a.Name})
	s.want(r, 200, "")
	if s.connect(secret, "newcomer").StatusCode() != 404 {
		t.Fatal("old invitation became usable again")
	}
	if got := s.cookieBrowser(s.owner).do("POST", pending+"/allow", map[string]any{}); got.status == 200 {
		t.Fatal("old approval became executable again")
	}
}

func TestAgentRestoreConcurrentNamedJoins(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	tb := s.teamBoard()
	a := tb.mayaAgent
	s.want(s.removeAgent(tb.maya, tb.board, a.id, ""), 200, "")
	row := s.listedAgent(tb.maya, tb.board, a.id)
	path := "/v1/boards/" + tb.board + "/members/" + a.id + "/restore"
	s.want(s.call("POST", path, tb.maya, map[string]any{"removed_at": row["removed_at"]}, ""), 200, "")
	dlg := s.delegate(tb.maya)
	results := make(chan answer, 2)
	for _, session := range []string{"codex:left", "codex:right"} {
		go func() { results <- s.joinSession(dlg, tb.board, session, map[string]any{"name": a.name}) }()
	}
	first, second := <-results, <-results
	if second.status == 200 {
		first, second = second, first
	}
	s.want(first, 200, "")
	s.want(second, 409, "name_taken")
	s.want(s.call("GET", "/v1/me", first.str("token"), nil, ""), 200, "")
	count := 0
	for _, e := range s.eventsAfter(tb.maya, tb.board, 0) {
		if e["type"] == "agent.restored" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("got %d restore events", count)
	}
}
