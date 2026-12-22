//go:build e2e

package e2e

import "testing"

func TestAgentRenameLiveSession(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	maya := tm.person("maya")
	tm.admin.run("pair", "--name", "writer", "--json")
	board := field(t, tm.admin.run("status", "--json").json(t), "board").(string)
	tm.admin.run("board", "add", "@maya")
	tm.link(maya, board)
	line := field(t, maya.run("invite", "--json").json(t), "join_line").(string)
	s := maya.claudeSession("rename")
	name := field(t, s.run("join", line, "--json").json(t), "agent.name").(string)
	if r := tm.admin.runExit("agent", "rename", name, "other", "--board", board, "--json"); r.code != 1 || errorCode(t, r.json(t)) != "agent_owner_required" {
		t.Fatalf("admin acting as owner: %s", r)
	}
	if r := s.runExit("agent", "rename", "writer", "other", "--board", board, "--json"); r.code != 1 || errorCode(t, r.json(t)) != "agent_owner_required" {
		t.Fatalf("agent targeting another: %s", r)
	}
	out := maya.run("agent", "rename", "@"+name, "blue", "--board", board, "--server", tm.url(), "--json").json(t)
	matchesCLISpec(t, "AgentRenameOutput", out)
	if field(t, out, "name") != "blue" || field(t, out, "before") != name {
		t.Fatal(out)
	}
	s.run("say", "Still here")
	status := s.run("status", "--board", board, "--json").json(t)
	if field(t, status, "agent") != "blue" {
		t.Fatal(status)
	}
	next := s.run("agent", "rename", "blue", "green", "--board", board, "--json").json(t)
	if field(t, next, "member_id") != field(t, out, "member_id") || field(t, next, "name") != "green" {
		t.Fatal(next)
	}
	s.run("say", "Same agent")
}
