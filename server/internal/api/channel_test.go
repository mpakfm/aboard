package api_test

import (
	"context"
	"strings"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/api"
)

func TestBoardChannelRestrictsAgentWrites(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	ctx := context.Background()
	name, writer, reviewer := s.pair("starter")
	room := "/v1/boards/" + name
	maya := s.addHuman("maya")
	s.want(s.call("POST", room+"/people", s.owner, map[string]any{"handle": "maya"}, ""), 201, "")
	post := func(token, body string) answer {
		t.Helper()
		return s.call("POST", room+"/messages", token, map[string]any{"body": body}, "")
	}
	previous := map[string]any{"body": "Before the change"}
	old := s.call("POST", room+"/messages", reviewer, previous, "before-channel")
	s.want(old, 201, "")
	m := "/v1/messages/" + old.str("id")
	s.want(s.call("PUT", m+"/reactions/thumbsup", reviewer, nil, ""), 200, "")
	f, err := s.client(reviewer).PutFileWithBodyWithResponse(ctx, name, &api.PutFileParams{Name: "reader.txt"}, "application/octet-stream", strings.NewReader("existing file"))
	mustStatus(t, f, err, 201)
	file := room + "/files/" + f.JSON201.Id
	newTask := map[string]any{"title": "Check the announcement"}
	task := s.call("POST", room+"/tasks", reviewer, newTask, "")
	s.want(task, 201, "")
	taskPath := room + "/tasks/" + task.str("id")
	ownerAsk := s.call("POST", room+"/messages", s.owner, map[string]any{
		"body": "Ready?", "to": []string{"@reviewer"}, "ask": map[string]any{"options": []string{"Yes"}},
	}, "")
	s.want(ownerAsk, 201, "")
	askID := ownerAsk.str("id")

	me, err := s.client(writer).GetMeWithResponse(ctx)
	mustStatus(t, me, err, 200)
	publisherID := me.JSON200.Id
	setting := map[string]any{"enabled": true, "publisher_id": publisherID}
	s.want(s.call("PUT", room+"/channel", maya, setting, ""), 403, "owner_required")
	s.want(s.call("PUT", room+"/channel", writer, setting, ""), 403, "human_token_required")
	s.want(s.call("PUT", room+"/channel", s.owner, map[string]any{"enabled": true, "publisher_id": "writer"}, ""), 422, "invalid_request")
	set := s.call("PUT", room+"/channel", s.owner, setting, "set-channel")
	s.want(set, 200, "")
	if c, ok := set.body["channel"].(map[string]any); !ok || c["publisher_id"] != publisherID || set.body["can_set_channel"] != true {
		t.Fatal(set.raw)
	}
	for _, caller := range []struct {
		token string
		read  bool
		edit  bool
	}{{reviewer, true, false}, {writer, false, false}, {s.owner, false, true}, {maya, false, false}} {
		view := s.call("GET", room, caller.token, nil, "")
		s.want(view, 200, "")
		if (view.body["channel_read_only"] == true) != caller.read || (view.body["can_set_channel"] == true) != caller.edit {
			t.Fatal(view.raw)
		}
	}
	list, err := s.client(reviewer).ListBoardsWithResponse(ctx, nil)
	mustStatus(t, list, err, 200)
	if boards := list.JSON200.Boards; len(boards) != 1 || boards[0].ChannelReadOnly == nil || !*boards[0].ChannelReadOnly {
		t.Fatal(string(list.Body))
	}
	outsider := s.addHuman("outsider")
	public := s.call("GET", room, outsider, nil, "")
	s.want(public, 200, "")
	if c, ok := public.body["channel"].(map[string]any); !ok || len(c) != 0 || strings.Contains(public.raw, publisherID) {
		t.Fatal(public.raw)
	}
	cfg := map[string]any{"kind": "add_people", "board_id": set.body["id"]}
	other, err := s.client(outsider).GetMeWithResponse(ctx)
	mustStatus(t, other, err, 200)
	cfg["person_id"] = other.JSON200.Id
	s.want(s.call("PUT", "/v1/me/allowance", s.owner, map[string]any{"categories": []string{"add-people"}}, ""), 200, "")
	s.want(s.call("POST", "/v1/me/admin-requests", reviewer, cfg, ""), 403, "channel_read_only")
	_, sibling, _ := s.pair("starter")
	s.want(s.call("POST", "/v1/me/admin-requests", sibling, cfg, ""), 403, "channel_read_only")
	s.want(s.call("POST", room+"/messages", reviewer, previous, "before-channel"), 403, "channel_read_only")

	for _, action := range []struct {
		method, path string
		payload      any
	}{
		{"POST", room + "/messages", map[string]any{"body": "Broadcast"}},
		{"POST", room + "/messages", map[string]any{"body": "Direct", "to": []string{"@alex"}, "urgent": true}},
		{"POST", room + "/messages", map[string]any{"body": "Reply", "reply_to": old.body["id"]}},
		{"POST", room + "/messages", map[string]any{"body": "Ask", "ask": map[string]any{}}},
		{"POST", room + "/messages", map[string]any{"body": "Answer", "reply_to": askID, "answer": map[string]any{"option": 1}}},
		{"DELETE", m, nil},
		{"PUT", m + "/reactions/heart", nil},
		{"DELETE", m + "/reactions/thumbsup", nil},
		{"POST", room + "/tasks", newTask},
		{"POST", taskPath + "/start", nil},
		{"POST", taskPath + "/join", nil},
		{"PATCH", taskPath, map[string]any{"title": "Updated"}},
		{"POST", taskPath + "/done", map[string]any{"note": "Done"}},
		{"POST", taskPath + "/drop", nil},
		{"PATCH", file, map[string]any{"name": "another.txt"}},
		{"DELETE", file, nil},
		{"PATCH", room, map[string]any{"title": "New title"}},
		{"PATCH", room, map[string]any{"task_prefix": "NEWS"}},
		{"POST", room + "/people", map[string]any{"handle": "maya"}},
		{"POST", room + "/join-codes", map[string]any{"role": "writer"}},
		{"POST", room + "/archive", nil},
	} {
		result := s.call(action.method, action.path, reviewer, action.payload, "")
		if result.status != 403 || result.code() != "channel_read_only" {
			t.Errorf("%s %s: %d %s", action.method, action.path, result.status, result.raw)
		}
	}
	upload, err := s.client(reviewer).PutFileWithBodyWithResponse(ctx, name, &api.PutFileParams{Name: "new.txt"}, "application/octet-stream", strings.NewReader("new file"))
	if code := errorCode(t, upload, err, 403); code != "channel_read_only" {
		t.Fatal(code)
	}
	view := s.call("GET", room, s.owner, nil, "")
	s.want(view, 200, "")
	if view.body["head_seq"] != set.body["head_seq"] {
		t.Fatal("a blocked write appended an event")
	}
	ask := s.timeline(reviewer, name)[ownerAsk.str("body")]
	if ask.Id != askID || ask.Ask == nil || ask.Ask.CanAnswer == nil || *ask.Ask.CanAnswer {
		t.Fatal("the read-only recipient must see the question without permission to answer")
	}
	s.want(s.call("GET", taskPath, reviewer, nil, ""), 200, "")
	s.want(s.call("GET", file, reviewer, nil, ""), 200, "")
	s.setPresence(reviewer, api.PresenceIdle)
	s.want(s.call("GET", "/v1/me/inbox", reviewer, nil, ""), 200, "")
	s.want(s.call("POST", "/v1/me/inbox/ack", reviewer, map[string]any{"up_to": ownerAsk.body["seq"]}, ""), 200, "")
	s.want(post(writer, "Publisher announcement"), 201, "")
	s.want(post(maya, "Member announcement"), 201, "")
	s.want(s.call("PUT", room+"/channel", s.owner, map[string]any{"enabled": false}, ""), 200, "")
	s.want(post(reviewer, "Ordinary room again"), 201, "")
	s.want(s.call("PUT", room+"/channel", s.owner, setting, "set-channel"), 200, "")
	s.want(post(reviewer, "The replay did not enable the channel"), 201, "")
}

func TestBoardChannelPrivacyAuditAndReplay(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	maya, sam := s.addHuman("maya"), s.addHuman("sam")
	name := s.privateBoard(maya)
	room := "/v1/boards/" + name
	config := map[string]any{"enabled": true}
	for _, outsider := range []string{s.owner, sam} {
		hidden := s.call("PUT", room+"/channel", outsider, config, "")
		missing := s.call("PUT", "/v1/boards/missing/channel", outsider, config, "")
		s.want(hidden, 404, "board_not_found")
		if strings.ReplaceAll(hidden.raw, name, "missing") != missing.raw {
			t.Fatal("private channel differs from missing board")
		}
	}
	initial := s.call("GET", room, maya, nil, "")
	s.want(initial, 200, "")
	if initial.body["channel"] != nil {
		t.Fatal(initial.raw)
	}
	stream := s.openStream(maya)
	before := stream.head()
	first := s.call("PUT", room+"/channel", maya, config, "one-setting")
	s.want(first, 200, "")
	if head, ok := initial.body["head_seq"].(float64); !ok || first.body["head_seq"] != head+1 {
		t.Fatal(first.raw)
	}
	if after := stream.head(); after.BoardID != before.BoardID || after.Seq != before.Seq+1 {
		t.Fatal(after)
	}
	same := s.call("PUT", room+"/channel", maya, config, "")
	s.want(same, 200, "")
	second := s.call("PUT", room+"/channel", maya, config, "one-setting")
	s.want(second, 200, "")
	if second.body["head_seq"] != first.body["head_seq"] || same.body["head_seq"] != first.body["head_seq"] {
		t.Fatal("unchanged or replayed settings appended another event")
	}
	changed := s.call("PUT", room+"/channel", maya, map[string]any{"enabled": false}, "one-setting")
	s.want(changed, 422, "idempotency_conflict")
	log := s.eventsAfter(maya, name, before.Seq)
	if len(log) != 1 {
		t.Fatal(log)
	}
	e := log[0]
	after, ok := jsonAt(e, "data", "after").(map[string]any)
	if !ok || len(after) != 0 || e["type"] != "board.channel_changed" || jsonAt(e, "actor", "kind") != "human" ||
		jsonAt(e, "data", "before") != nil {
		t.Fatal(e)
	}
	s.want(s.call("POST", room+"/people", maya, map[string]any{"handle": "sam"}, ""), 201, "")
	s.want(s.call("POST", room+"/owners", maya, map[string]any{"handle": "sam"}, ""), 200, "")
	s.want(s.call("POST", room+"/leave", maya, nil, ""), 200, "")
	s.want(s.call("PUT", room+"/channel", maya, config, "one-setting"), 404, "board_not_found")
	s.want(s.call("PUT", room+"/channel", sam, map[string]any{"enabled": false}, ""), 200, "")
}

func TestBoardChannelPublisherFollowsItsSeat(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name := s.openBoard(s.owner)
	room := "/v1/boards/" + name
	sam := s.addHuman("sam")
	s.want(s.call("POST", room+"/people", s.owner, map[string]any{"handle": "sam"}, ""), 201, "")
	dlg := s.delegate(sam)
	pub := s.joinSession(dlg, name, "codex:publisher", map[string]any{"name": "announcer"})
	s.want(pub, 201, "")
	pubID, pubToken := pub.str("agent", "id"), pub.str("token")
	cfg := map[string]any{"enabled": true, "publisher_id": pubID}
	s.want(s.call("PUT", room+"/channel", s.owner, cfg, ""), 200, "")
	s.want(s.call("POST", room+"/members/"+pubID+"/rename", pubToken, map[string]any{"expected_name": "announcer", "name": "publisher"}, ""), 200, "")
	reused := s.joinSession(dlg, name, "codex:publisher", nil)
	s.want(reused, 200, "")
	if reused.str("agent", "id") != pubID || jsonAt(reused.body, "board", "channel_read_only") == true {
		t.Fatal(reused.raw)
	}
	post := map[string]any{"body": "Still the publisher", "to": []string{"@sam"}}
	s.want(s.call("POST", room+"/messages", pubToken, post, ""), 401, "unauthorized")
	s.want(s.call("POST", room+"/messages", reused.str("token"), post, ""), 201, "")
	noPublisher := func() {
		t.Helper()
		view := s.call("GET", room, s.owner, nil, "")
		s.want(view, 200, "")
		if c, ok := view.body["channel"].(map[string]any); !ok || len(c) != 0 {
			t.Fatal(view.raw)
		}
		log := s.eventsAfter(s.owner, name, 0)
		last := log[len(log)-1]
		if last["type"] != "board.channel_changed" || jsonAt(last, "actor", "kind") != "system" ||
			jsonAt(last, "data", "before", "publisher_id") != pubID {
			t.Fatal(last)
		}
	}
	s.want(s.call("DELETE", room+"/members/"+pubID, sam, nil, ""), 200, "")
	noPublisher()
	s.want(s.call("PUT", room+"/channel", s.owner, cfg, ""), 422, "invalid_request")
	row := s.listedAgent(sam, name, pubID)
	s.want(s.call("POST", room+"/members/"+pubID+"/restore", sam, map[string]any{"removed_at": row["removed_at"]}, ""), 200, "")
	restored := s.joinSession(dlg, name, "codex:publisher", map[string]any{"name": "publisher"})
	s.want(restored, 200, "")
	if restored.str("agent", "id") != pubID || jsonAt(restored.body, "board", "channel_read_only") != true {
		t.Fatal(restored.raw)
	}
	s.want(s.call("POST", room+"/messages", restored.str("token"), post, ""), 403, "channel_read_only")
	s.want(s.call("PUT", room+"/channel", s.owner, cfg, ""), 200, "")
	s.want(s.call("POST", room+"/leave", sam, nil, ""), 200, "")
	noPublisher()
}

func TestBoardChannelSerializesPublishingAndFreezesInArchive(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, agent, _ := s.pair("starter")
	base := "/v1/boards/" + name
	setting := map[string]any{"enabled": true}
	for range 4 {
		before := s.call("GET", base, s.owner, nil, "")
		s.want(before, 200, "")
		head, ok := before.body["head_seq"].(float64)
		if !ok {
			t.Fatal("board response has no head sequence")
		}
		after := int(head)
		published := make(chan answer, 1)
		go func() {
			defer close(published)
			published <- s.call("POST", base+"/messages", agent, map[string]any{"body": "Announcement"}, "")
		}()
		s.want(s.call("PUT", base+"/channel", s.owner, setting, ""), 200, "")
		post := <-published
		log := s.eventsAfter(s.owner, name, after)
		switch post.status {
		case 201:
			if len(log) != 2 || log[0]["type"] != "message.posted" || log[1]["type"] != "board.channel_changed" {
				t.Fatal("an agent posted after the channel was enabled")
			}
		case 403:
			s.want(post, 403, "channel_read_only")
			if len(log) != 1 || log[0]["type"] != "board.channel_changed" {
				t.Fatal("refusal wrote an event")
			}
		default:
			t.Fatalf("unexpected post status %d", post.status)
		}
		s.want(s.call("PUT", base+"/channel", s.owner, map[string]any{"enabled": false}, ""), 200, "")
	}
	s.want(s.call("PUT", base+"/channel", s.owner, setting, "archive-channel"), 200, "")
	s.want(s.call("POST", base+"/archive", s.owner, nil, ""), 200, "")
	s.want(s.call("PUT", base+"/channel", s.owner, setting, "archive-channel"), 409, "board_archived")
	s.want(s.call("PUT", base+"/channel", s.owner, map[string]any{"enabled": false}, ""), 409, "board_archived")
	s.want(s.call("POST", base+"/restore", s.owner, nil, ""), 200, "")
	s.want(s.call("POST", base+"/messages", agent, map[string]any{"body": "After archive"}, ""), 403, "channel_read_only")
}
