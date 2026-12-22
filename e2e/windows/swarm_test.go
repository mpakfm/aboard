//go:build windows_e2e

package windows

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	swarmModel   = "smoke-test-model"
	swarmSession = "smoke-test-saved-session"
	swarmFirst   = "smoke-test-first-turn"
	swarmMessage = "smoke-test-resumed-turn"
)

func TestClaudeSwarmKeepsItsSeatAndResumes(t *testing.T) {
	bin := os.Getenv("ABOARD_TEST_BINARY")
	if !filepath.IsAbs(bin) {
		t.Fatal("ABOARD_TEST_BINARY must name the absolute path of the native CLI")
	}
	t.Run("headless", func(t *testing.T) { testClaudeSwarm(t, bin, true) })
	if runtime.GOOS == "windows" {
		t.Run("default console", func(t *testing.T) { testClaudeSwarm(t, bin, false) })
	}
}

func testClaudeSwarm(t *testing.T, bin string, headless bool) {
	t.Helper()
	p := newProfile(t, t.TempDir(), bin, "Проект & (swarm)", loopbackAddress(t))
	proof := filepath.Join(p.dir, "proof")
	if err := os.Mkdir(proof, 0o700); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(filepath.Dir(p.state), "empty-path")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	testExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Clean(testExe))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, name), raw, 0o700); err != nil { //nolint:gosec // Test executable in the isolated PATH.
		t.Fatal(err)
	}
	p.env = append(p.env, "ABOARD_TEST_CLAUDE=1", "ABOARD_TEST_SWARM_PROOF="+proof, "ABOARD_TEST_SWARM_CLI="+bin)

	board := "board: swarm-smoke\nagents:\n  - name: worker\n    harness: claude-code\n"
	board += "    model: " + swarmModel + "\n    prompt: " + swarmFirst + "\n"
	mode, launcher := "interactive", "windows"
	if headless {
		mode, launcher = "headless", "headless"
		board += "    launcher: headless\n"
	}
	if err := os.WriteFile(filepath.Join(p.dir, "aboard.yaml"), []byte(board), 0o600); err != nil {
		t.Fatal(err)
	}
	p.run("up", "--json")
	t.Cleanup(func() {
		// If setup failed before a swarm record existed, there is nothing to stop.
		list := p.invoke(context.Background(), p.bin, "", "swarm", "list", "--json")
		if list.code != 0 {
			t.Errorf("list test swarms for cleanup: %s", list.failure())
			return
		}
		var got struct {
			Swarms []struct {
				Swarm string `json:"swarm"`
			} `json:"swarms"`
		}
		readJSON(t, "swarm list", list.stdout, &got)
		for _, swarm := range got.Swarms {
			r := p.invoke(context.Background(), p.bin, "", "swarm", "down", "--swarm", swarm.Swarm, "--json")
			if r.code != 0 {
				t.Errorf("stop test swarm: %s", r.failure())
			}
		}
	})
	first := swarmWorker(t, p.run("swarm", "up", "--wait", "20s", "--json"))
	if !first.SeatCreated || first.Action != "started" || first.Launcher != launcher || first.Mode != mode || !first.Seated {
		t.Fatal("first swarm up did not create and seat the requested launcher")
	}
	checkSwarmInvocation(t, proof, "first", swarmInvocation{Model: swarmModel, Printed: headless, Headless: headless, Marker: true})
	var live swarmWorkerStatus
	eventually(t, "the running swarm's seat and finished first turn", func() bool {
		live = swarmWorker(t, p.run("swarm", "ps", "--json"))
		if headless {
			// The runner publishes idle only after saving the first turn's session.
			return live.Presence == "idle"
		}
		return live.Session == "claude-code:"+swarmSession && live.Presence == "working"
	})
	if !live.Seated || live.State != "running" || live.SeatCredential != "works" || live.Handle == "" {
		t.Fatal("swarm ps did not report a live session with a valid seat")
	}
	var daemon struct{ PID int }
	readJSON(t, "daemon before stop", p.run("daemon", "status", "--json"), &daemon)
	stopSwarm(t, p)
	if !headless {
		var after struct{ PID int }
		readJSON(t, "daemon after stop", p.run("daemon", "status", "--json"), &after)
		if daemon.PID == 0 || after.PID != daemon.PID {
			t.Fatal("stopping one console killed the shared daemon started by its hook")
		}
	}

	// Two independent CLI calls must agree on one new launch and persist
	// the same handle. The second writer used to lose the first handle.
	results := make(chan commandResult, 2)
	for range 2 {
		go func() { results <- p.invoke(t.Context(), p.bin, "", "swarm", "up", "--wait", "20s", "--json") }()
	}
	one, two := <-results, <-results
	if one.code != 0 || two.code != 0 {
		t.Fatalf("concurrent swarm up: %s / %s", one.failure(), two.failure())
	}
	resumed, other := swarmWorker(t, one.stdout), swarmWorker(t, two.stdout)
	if other.Action == "resumed" {
		resumed, other = other, resumed
	}
	if resumed.Handle != other.Handle || other.Action != "already_running" {
		t.Fatal("concurrent starts lost the live handle")
	}
	if resumed.SeatCreated || resumed.Action != "resumed" || !resumed.Seated || resumed.Handle == "" || resumed.Handle == live.Handle {
		t.Fatal("second swarm up did not resume the saved session with the existing seat")
	}
	if headless {
		// A headless runner with a saved session waits for an actual message before
		// starting Claude again. Send it through the loopback server as the owner.
		p.run("say", "--board", "swarm-smoke", "--to", "mine", swarmMessage, "--json")
	}
	checkSwarmInvocation(t, proof, "resume", swarmInvocation{
		Model: swarmModel, Resume: swarmSession, Printed: headless, Headless: headless, Marker: true,
	})
	if headless {
		eventually(t, "the resumed turn's message to be acknowledged", func() bool {
			var inbox struct {
				Messages []json.RawMessage `json:"messages"`
			}
			readJSON(t, "worker inbox", p.run("inbox", "--board", "swarm-smoke", "--as", "worker", "--peek", "--json"), &inbox)
			return len(inbox.Messages) == 0
		})
	}
	if still := swarmWorker(t, p.run("swarm", "ps", "--json")); !still.Seated || still.Start != "resumed" ||
		(!headless && still.Session != live.Session) {
		t.Fatal("swarm ps did not report the resumed session")
	}
	stopSwarm(t, p)
}

type swarmWorkerStatus struct {
	Name, Mode, Launcher, Handle, State, Start, Session, Action, Presence string
	Seated                                                                bool
	SeatCreated                                                           bool   `json:"seat_created"`
	SeatCredential                                                        string `json:"seat_credential"`
}

func swarmWorker(t *testing.T, raw []byte) swarmWorkerStatus {
	t.Helper()
	var status struct {
		Agents []swarmWorkerStatus `json:"agents"`
	}
	readJSON(t, "swarm agents", raw, &status)
	if len(status.Agents) != 1 || status.Agents[0].Name != "worker" {
		t.Fatal("swarm should contain just the configured worker")
	}
	return status.Agents[0]
}

func stopSwarm(t *testing.T, p *profile) {
	t.Helper()
	var result struct{ Stopped []string }
	readJSON(t, "swarm down", p.run("swarm", "down", "--json"), &result)
	if !slices.Equal(result.Stopped, []string{"worker"}) {
		t.Fatal("swarm down did not stop the worker")
	}
	eventually(t, "the server to report no session after swarm down", func() bool {
		status := swarmWorker(t, p.run("swarm", "ps", "--json"))
		return !status.Seated && status.State == "exited" && status.Presence == "no_session" && status.SeatCredential == "works"
	})
}

type swarmInvocation struct {
	Model, Resume             string
	Printed, Headless, Marker bool
}

func checkSwarmInvocation(t *testing.T, proof, stage string, want swarmInvocation) {
	t.Helper()
	eventually(t, "Claude fixture to finish the "+stage+" invocation", func() bool {
		raw, err := os.ReadFile(filepath.Clean(filepath.Join(proof, stage+".json")))
		if os.IsNotExist(err) || (err == nil && !json.Valid(raw)) {
			return false
		}
		if err != nil {
			t.Fatal("could not read the recorded fixture invocation")
		}
		var got swarmInvocation
		readJSON(t, "Claude fixture invocation", raw, &got)
		if got != want {
			t.Fatal("Claude got the wrong flags, model, input or resume session")
		}
		return true
	})
}

// Run as the fake claude executable selected by TestMain.
func runSwarmClaudeFixture(args []string) int {
	proof, cli := os.Getenv("ABOARD_TEST_SWARM_PROOF"), os.Getenv("ABOARD_TEST_SWARM_CLI")
	if !filepath.IsAbs(proof) || !filepath.IsAbs(cli) || len(args) == 0 {
		return 1
	}
	inv := swarmInvocation{Printed: slices.Contains(args, "--print"), Headless: os.Getenv("ABOARD_HEADLESS") == "1"}
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--model":
			inv.Model = args[i+1]
		case "--resume":
			inv.Resume = args[i+1]
		}
	}
	stage, source, marker := "first", "startup", swarmFirst
	if inv.Resume != "" {
		stage, source, marker = "resume", "resume", swarmMessage
		if inv.Resume != swarmSession {
			return 1
		}
		if _, err := os.Stat(filepath.Join(proof, "first.json")); err != nil { //nolint:gosec // Fixed fixture directory inherited from the test.
			return 1
		}
	}
	prompt := args[len(args)-1]
	inv.Marker = strings.Contains(prompt, marker)
	if !inv.Printed {
		if source == "resume" {
			// The console receives a resume prompt generated by Aboard.
			inv.Marker = strings.Contains(prompt, "worker") && strings.Contains(prompt, "swarm-smoke") && !strings.Contains(prompt, swarmFirst)
		}
		if !playConsoleHooks(cli, proof, stage, source, prompt) {
			return 1
		}
	}
	raw, _ := json.Marshal(inv)
	if err := os.WriteFile(filepath.Join(proof, stage+".json"), raw, 0o600); err != nil { //nolint:gosec // Test-owned output with a fixed stage name.
		return 1
	}
	if inv.Printed {
		fmt.Printf("{\"type\":\"result\",\"session_id\":%q,\"result\":\"fixture\"}\n", swarmSession)
		return 0
	}
	// The launcher owns this console process until swarm down. Bound the life of
	// the fixture even if a failed test cannot reach the launcher.
	<-time.After(90 * time.Second)
	return 0
}

func playConsoleHooks(cli, proof, stage, source, prompt string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	envFile := filepath.Join(proof, stage+".env")
	env := append(os.Environ(), "CLAUDE_ENV_FILE="+envFile)
	run := func(event, eventName string) bool {
		input, _ := json.Marshal(map[string]string{
			"session_id": swarmSession, "hook_event_name": eventName, "source": source, "prompt": prompt,
		})
		cmd := exec.CommandContext(ctx, cli, "hook", "claude-code", event) //nolint:gosec // Test-owned CLI from an isolated profile.
		cmd.Env, cmd.Stdin = env, strings.NewReader(string(input))
		return cmd.Run() == nil
	}
	// Make this fixture's first hook, inside the console job, start the
	// shared daemon. A daemon left in the job dies on swarm down.
	if stage == "first" {
		command := func(args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, cli, args...) //nolint:gosec // Test-owned CLI and fixed maintenance arguments.
			cmd.Env = env
			return cmd.Output()
		}
		var state struct{ PID int }
		raw, err := command("daemon", "status", "--json")
		if err != nil || json.Unmarshal(raw, &state) != nil {
			return false
		}
		if state.PID != 0 {
			if _, err := command("daemon", "stop", "--if-idle-pid", strconv.Itoa(state.PID), "--json"); err != nil {
				return false
			}
		}
		if _, err := command("daemon", "start", "--json"); err != nil {
			return false
		}
	}
	if !run("session-start", "SessionStart") {
		return false
	}
	raw, err := os.ReadFile(filepath.Clean(envFile)) //nolint:gosec // Test-owned hook output.
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		// Only the shell-neutral markers are literal assignments. Keep the
		// native profile path inherited by this fixture.
		kv := strings.TrimPrefix(strings.TrimSpace(line), "export ")
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "ABOARD_SESSION", "ABOARD_BOOT", "ABOARD_CLAUDE_PROFILE":
			env = append(env, kv)
		}
	}
	return run("prompt", "UserPromptSubmit")
}
