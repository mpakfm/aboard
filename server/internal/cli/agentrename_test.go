package cli

import (
	"testing"

	"github.com/leonidas1712/aboard/server/internal/api"
)

func TestAgentRenameCredentialScope(t *testing.T) {
	t.Parallel()
	base := agentCredential{Board: "room", Server: "https://one.invalid", MemberID: "mem_1", Name: "writer", Token: "keep"}
	creds := credentials{Agents: []agentCredential{base, base, base, base, base}}
	creds.Agents[1].Server = "https://two.invalid"
	creds.Agents[2].Board = "another"
	creds.Agents[3].MemberID = ""
	creds.Agents[4].MemberID = "mem_2"
	dst := target{server: serverRef{URL: base.Server}, board: base.Board}
	list := []api.Member{{Id: "mem_1", Kind: api.MemberKindAgent, Name: "blue"}, {Id: "mem_2", Kind: api.MemberKindHuman, Name: "green"}}
	if !creds.refreshNames(dst, list) || creds.refreshNames(dst, list) {
		t.Fatal("unexpected updates")
	}
	for i, c := range creds.Agents {
		want := "writer"
		if i == 0 {
			want = "blue"
		}
		if c.Name != want || c.Token != base.Token {
			t.Fatalf("incorrect update at %d", i)
		}
	}
}
