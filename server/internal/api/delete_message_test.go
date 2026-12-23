package api_test

import (
	"strings"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/api"
)

func TestDeleteMessage(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, agent, _ := s.pair("starter")
	path := "/v1/boards/" + name
	body := map[string]any{"to": []string{"@writer"}, "body": "wrong-room-unique @writer", "expects_reply": true}
	post := func() answer { return s.call("POST", path+"/messages", s.owner, body, "post-wrong-room") }
	original := post()
	s.want(original, 201, "")
	if original.body["can_delete"] != true {
		t.Fatal("author cannot delete own post")
	}
	id := original.str("id")
	target := "/v1/messages/" + id
	del := func(token string) answer { return s.call("DELETE", target, token, nil, "") }
	s.want(del(agent), 403, "message_not_deletable")
	mustStatus(t, s.react(agent, id, api.ReactionEyes), nil, 200)
	for range 2 {
		result := del(s.owner)
		s.want(result, 200, "")
		if result.str("body") != "Сообщение удалено" || result.body["deleted"] != true || result.body["expects_reply"] != false || result.str("id") != id {
			t.Fatal("incorrect deleted message", result.raw)
		}
	}
	s.want(s.call("PUT", target+"/read", s.owner, nil, ""), 404, "message_not_found")
	replay := post()
	s.want(replay, 201, "")
	if replay.body["deleted"] != true || strings.Contains(replay.raw, "wrong-room-unique") {
		t.Fatal("cached post disclosed deleted content")
	}
	for _, token := range []string{s.owner, agent} {
		urls := []string{path + "/messages", path + "/events", path + "/threads", path + "/export?format=md"}
		if token == agent {
			urls = append(urls, "/v1/me/inbox")
		}
		for _, url := range urls {
			r := s.call("GET", url, token, nil, "")
			s.want(r, 200, "")
			if url == path+"/messages" && !strings.Contains(r.raw, "Сообщение удалено") {
				t.Error("missing timeline marker")
			}
			if strings.Contains(r.raw, "wrong-room-unique") {
				t.Errorf("original text in %s", url)
			}
			if url == "/v1/me/inbox" && strings.Contains(r.raw, id) {
				t.Error("deleted message still in inbox")
			}
		}
	}
	evs, _ := s.eventsOf(agent, name)
	n := 0
	for _, e := range evs {
		if e.Type == "message.deleted" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("deletion events = %d", n)
	}
	s.want(s.call("POST", path+"/messages", agent, map[string]any{"body": "reply", "reply_to": id}, ""), 409, "message_deleted")
	mustStatus(t, s.react(agent, id, api.ReactionHeart), nil, 409)
}

func TestDeleteMessageAfterReply(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, agent, _ := s.pair("starter")
	path := "/v1/boards/" + name + "/messages"
	msg := s.call("POST", path, s.owner, map[string]any{"to": []string{"@writer"}, "body": "question"}, "")
	s.want(msg, 201, "")
	reply := s.call("POST", path, agent, map[string]any{"body": "reply", "reply_to": msg.str("id")}, "")
	s.want(reply, 201, "")
	s.want(s.call("DELETE", "/v1/messages/"+msg.str("id"), s.owner, nil, ""), 409, "message_has_replies")
	s.want(s.call("DELETE", "/v1/messages/"+reply.str("id"), agent, nil, ""), 403, "message_not_deletable")
}

func TestDeleteMessageAuthorization(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, agent, _ := s.pair("starter")
	path := "/v1/boards/" + name
	other := s.addHuman("maya")
	s.want(s.call("POST", path+"/people", s.owner, map[string]any{"handle": "maya"}, ""), 201, "")
	post := func(body map[string]any) string {
		r := s.call("POST", path+"/messages", other, body, "")
		s.want(r, 201, "")
		return "/v1/messages/" + r.str("id")
	}
	msg := post(map[string]any{"body": "plain", "to": []string{"@alex"}, "expects_reply": true})
	s.want(s.call("DELETE", msg, s.owner, nil, ""), 403, "message_not_deletable")
	ask := post(map[string]any{"body": "Decide?", "to": []string{"@alex"}, "ask": map[string]any{"options": []string{"yes", "no"}}})
	s.want(s.call("DELETE", ask, other, nil, ""), 403, "message_not_deletable")
	s.want(s.call("DELETE", ask, agent, nil, ""), 404, "message_not_found")
	s.want(s.call("POST", path+"/archive", s.owner, nil, ""), 200, "")
	s.want(s.call("DELETE", msg, other, nil, ""), 409, "board_archived")
}

func TestDeleteMessageReplyRace(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, agent, _ := s.pair("starter")
	path := "/v1/boards/" + name + "/messages"
	for range 4 {
		msg := s.call("POST", path, s.owner, map[string]any{"to": []string{"@writer"}, "body": "question"}, "")
		s.want(msg, 201, "")
		id := msg.str("id")
		ready := make(chan struct{})
		done := make(chan answer, 1)
		go func() {
			defer close(done)
			<-ready
			done <- s.call("DELETE", "/v1/messages/"+id, s.owner, nil, "")
		}()
		close(ready)
		reply := s.call("POST", path, agent, map[string]any{"body": "reply", "reply_to": id}, "")
		deleted := <-done
		if reply.status == 201 {
			s.want(deleted, 409, "message_has_replies")
		} else {
			s.want(reply, 409, "message_deleted")
			s.want(deleted, 200, "")
		}
	}
}

func TestDeleteMessageRestoresRequestAfterAnswerRemoved(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	name, agent, _ := s.pair("starter")
	request := s.expectReply(agent, name, "Which version?", nil)
	path := "/v1/boards/" + name + "/messages"
	answer := s.call("POST", path, s.owner, map[string]any{"body": "not this one", "reply_to": request.Id}, "")
	s.want(answer, 201, "")
	if got := s.waitingReplies(s.owner, nil); got.Count != 0 {
		t.Fatal("reply did not clear request")
	}
	s.want(s.call("DELETE", "/v1/messages/"+answer.str("id"), s.owner, nil, ""), 200, "")
	if got := s.waitingReplies(s.owner, nil); got.Count != 1 || got.Messages[0].Id != request.Id {
		t.Fatal("wrong waiting list after deletion")
	}
}
