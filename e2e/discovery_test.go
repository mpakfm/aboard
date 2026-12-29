//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
)

func TestSearchCLI(t *testing.T) {
	tm := newTeam(t)
	human := tm.admin
	session := human.claudeSession("search-session")
	const board = "search-cli"
	session.run("board", "new", board, "--json")
	m := session.run("say", "Пример 100%_совпадение", "--json").json(t)
	seq := fmt.Sprint(field(t, m, "message.seq"))
	session.run("say", "--reply", seq, "--to", "all", "пример в ответе")
	first := human.run("search", "ПРИМЕР", "--limit", "1", "--server", tm.url(), "--json").json(t)
	matchesCLISpec(t, "SearchOutput", first)
	cursor, ok := first["next_cursor"].(string)
	if !ok || cursor == "" || len(first["items"].([]any)) != 1 {
		t.Fatal("wanted a single hit and a cursor")
	}
	next := human.exec(nil, "ПРИМЕР\n", "search", "-", "--limit", "1", "--cursor", cursor, "--server", tm.url(), "--json")
	if next.code != 0 {
		t.Fatalf("stdin search: %s", next)
	}
	page := next.json(t)
	matchesCLISpec(t, "SearchOutput", page)
	if len(page["items"].([]any)) != 1 || page["next_cursor"] != nil {
		t.Fatal("wanted the last item")
	}
	for _, query := range []string{"№" + seq, "#" + seq, "100%_"} {
		r := session.run("search", query, "--board", board)
		if !strings.Contains(r.stdout, board+"#"+seq) || !strings.Contains(r.stdout, "100%_") {
			t.Errorf("missing result for %q", query)
		}
	}
	if bad := human.runExit("search", "test", "--as", "unknown", "--board", board, "--json"); bad.code == 0 {
		t.Fatal("a missing agent must not fall back to a person")
	}
	for _, v := range []string{"0", "51"} {
		if bad := human.runExit("search", "test", "--limit", v, "--json"); bad.code != 2 {
			t.Fatal("accepted out-of-range limit")
		}
	}
}

func TestPinCLI(t *testing.T) {
	tm := newTeam(t)
	human := tm.admin
	session := human.claudeSession("pins-session")
	const board = "pins-cli"
	session.run("board", "new", board, "--json")
	m := session.run("say", "Keep this note", "--json").json(t)
	id := field(t, m, "message.id").(string)
	seq := fmt.Sprint(field(t, m, "message.seq"))
	list := func(want int) {
		t.Helper()
		for _, data := range []map[string]any{
			human.run("pins", "--board", board, "--json").json(t),
			session.run("pins", "--board", board, "--limit", "1", "--json").json(t),
		} {
			matchesCLISpec(t, "PinsOutput", data)
			if len(data["items"].([]any)) != want || data["next_before"] != nil {
				t.Fatalf("want %d pins", want)
			}
		}
	}
	list(0)
	for _, cmd := range []string{"pin", "unpin"} {
		if r := session.runExit(cmd, id, "--board", board, "--json"); r.code != 1 || errorCode(t, r.json(t)) != "human_command_in_session" {
			t.Fatal("agent attempted to manage a pin as a person")
		}
	}
	for _, ref := range []string{"#" + seq, id} {
		result := human.run("pin", ref, "--board", board, "--json").json(t)
		matchesCLISpec(t, "PinOutput", result)
		// The CLI can add issuer selection metadata to the API receipt.
		delete(result, "server_selection")
		if len(result) != 1 || result["ok"] != true {
			t.Fatal("pin response must be a minimal receipt")
		}
	}
	list(1)
	if r := session.run("pins"); !strings.Contains(r.stdout, board+"#"+seq) || !strings.Contains(r.stdout, "Keep this note") {
		t.Fatal("pinned item has no link or text")
	}
	if bad := human.runExit("unpin", "other-room#"+seq, "--board", board, "--json"); bad.code == 0 {
		t.Fatal("ignored mismatched board")
	}
	for _, ref := range []string{id, seq} {
		result := human.run("unpin", ref, "--board", board, "--json").json(t)
		matchesCLISpec(t, "PinOutput", result)
	}
	list(0)
}
