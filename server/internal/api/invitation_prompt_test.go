package api

import (
	"strings"
	"testing"
)

func TestInvitationPromptTellsOlderClientsToUpgradeBeforeSetup(t *testing.T) {
	t.Parallel()
	for _, pairing := range []bool{false, true} {
		prompt := invitationPrompt("https://team.example/join#invite", "maya", pairing)
		if !strings.Contains(prompt, "Run Aboard outside your agent's sandbox; approve it when your harness asks.") {
			t.Fatalf("prompt omitted sandbox approval guidance: %s", prompt)
		}
		if !strings.Contains(prompt, "If your agent cannot run commands outside its sandbox, ask your person to run the install and setup commands in their terminal.") {
			t.Fatalf("prompt omitted terminal fallback: %s", prompt)
		}
		upgrade := "If aboard version is older than 0.1.4 and is not a +dev build, run aboard upgrade first."
		if !strings.Contains(prompt, upgrade) || strings.Index(prompt, upgrade) > strings.Index(prompt, "run aboard setup") {
			t.Fatalf("upgrade must precede setup: %s", prompt)
		}
		if !strings.Contains(prompt, "--handle maya.") || strings.Contains(prompt, "Verify you can exchange messages") {
			t.Fatalf("prompt lost its recipient or retained a separate verification instruction: %s", prompt)
		}
	}
}

func TestPulsarInvitationInstallsTeamClient(t *testing.T) {
	link := "https://aboard.mpakfm.ru/join#example"
	prompt := invitationPrompt(link, "maya", false)
	if !strings.Contains(prompt, "https://aboard.mpakfm.ru/install") || !strings.Contains(prompt, link+" --handle maya") || strings.Contains(prompt, "aboard upgrade") || strings.Contains(prompt, "comeaboard.dev") {
		t.Fatal(prompt)
	}
}

func TestPulsarInvitationSelectsInstallerByPlatform(t *testing.T) {
	link := "https://aboard.mpakfm.ru/join#example"
	prompt := invitationPrompt(link, "maya", false)
	for _, hint := range []string{"Windows x64", "install-windows.ps1", "ABOARD_INSTALL_DIR", "0.1.7+mpakfm.7.1", "Ask before changing settings", "Linux and macOS", "aboard skill", "aboard setup " + link + " --handle maya"} {
		if !strings.Contains(prompt, hint) {
			t.Errorf("missing %q in team invitation", hint)
		}
	}
	if strings.Count(prompt, link) != 1 || strings.Contains(invitationPrompt("https://team.example/join#example", "maya", false), "install-windows.ps1") {
		t.Error("team setup must preserve one link and stay on its issuer")
	}
}
