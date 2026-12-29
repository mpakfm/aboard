//go:build e2e

package e2e

import "testing"

func TestBoardChannelCLI(t *testing.T) {
	tm := newTeam(t)
	human := tm.admin
	session := human.claudeSession("channel-session")
	const board = "channel-cli"
	agent := session.run("board", "new", board, "--json").json(t)
	change := func(args ...string) map[string]any {
		t.Helper()
		cmd := append([]string{"board", "channel"}, args...)
		out := human.run(append(cmd, "--board", board, "--json")...).json(t)
		matchesCLISpec(t, "BoardChannelOutput", out)
		return out
	}
	state := func() map[string]any {
		t.Helper()
		out := session.run("status", "--board", board, "--json").json(t)
		matchesCLISpec(t, "StatusOutput", out)
		return out
	}
	change("on")
	if state()["channel_read_only"] != true {
		t.Fatal("selected seat did not report read-only")
	}
	for _, args := range [][]string{{"off", "--as", "writer"}, {"on", "@missing"}, {"off", "@writer"}, {"on", "@"}} {
		cmd := append([]string{"board", "channel"}, args...)
		if human.runExit(append(cmd, "--board", board, "--json")...).code == 0 {
			t.Fatalf("accepted %v", args)
		}
	}
	r := session.runExit("board", "channel", "off", "--board", board, "--json")
	if r.code != 1 || errorCode(t, r.json(t)) != "human_command_in_session" {
		t.Fatal("session must not use a person's login")
	}
	if state()["channel_read_only"] != true {
		t.Fatal("failed selection changed channel")
	}
	result := change("on", "@"+field(t, agent, "agent.name").(string))
	if field(t, result, "channel.publisher_id") != field(t, agent, "agent.id") || state()["channel_read_only"] == true {
		t.Fatal("publisher did not keep its rights")
	}
	change("off")
	if state()["channel"] != nil {
		t.Fatal("disabled channel still reported")
	}
}
