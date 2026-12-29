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
