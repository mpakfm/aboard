package cli

import (
	"strings"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/api"
)

func TestPulsarHandoverFromOlderServer(t *testing.T) {
	link := "https://aboard.mpakfm.ru/join#example"
	old := "Install Aboard with curl -fsSL https://comeaboard.dev/install | sh. If aboard version is older than 0.1.4 and is not a +dev build, run aboard upgrade first. Run aboard skill, then run aboard setup " + link + " --handle maya."
	for _, supplied := range []*string{nil, &old} {
		handle := "maya"
		_, prompt := inviteHandover(serverRef{}, api.ServerInvite{Link: &link, Prompt: supplied, SuggestedHandle: &handle})
		if !strings.Contains(prompt, "https://aboard.mpakfm.ru/install") || !strings.Contains(prompt, link+" --handle maya") || strings.Contains(prompt, "aboard upgrade") || strings.Contains(prompt, "comeaboard.dev") {
			t.Fatal(prompt)
		}
	}
}
