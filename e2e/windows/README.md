# Windows client smoke test

The [Windows workflow](../../.github/workflows/windows.yml) runs on
`windows-2025` on pushes to `main`, `release/windows-*`,
`feat/windows-connectors` or `feat/windows-codex`. It builds a
Windows x64 CLI, runs the private filesystem, lock, control, process table and
delivery tests, and runs the CLI against a real local Aboard server. Git Bash
and PowerShell invoke the same executable in a path containing spaces,
Cyrillic and shell metacharacters.

## Codex

[TestNativeCodex](codex_test.go) builds [fakecodex](../fakecodex/main.go)
as a native executable. Only its temporary directory is on the test client's
PATH. The test checks the executable lookup and rejects a directory that
would split PATH into several entries. Two simulated root threads in one project use one real daemon and
loopback server. The test compares queue attempts with admissions, checks
the thread and message order, and rejects a different RPC result id, a
sub-agent and a second profile. Reading status under a different profile
must leave the original queue destination intact. After an explicit SessionEnd, the other
thread keeps receiving messages. The closed thread's message waits for
its next SessionStart. A separate refusal echoes a synthetic message on
stderr to check the daemon log, diagnostics and unread state.

The [adapter suite](../../server/internal/delivery/codex/codex_test.go)
checks executable selection, arguments, command length, a missing fixture and
queue failure. The [fixture tests](../fakecodex/main_test.go) distinguish a
saved thread from a loaded thread in the selected profile. Hook tests cover
version selection, `CODEX_HOME`, Stop continuation and failed output.
These checks use synthetic Codex events. A real Desktop session and
unloading without a hook still need the [two-chat pilot](../../pulsar/windows/codex-desktop.md).

## Claude Code

The smoke test uses a new owner profile with a loopback-only server and a
guest profile with its own daemon. It plays the harness by invoking the
existing hook commands with synthetic input. It checks concurrent daemon
startup, renaming a live seat, delivery to its earlier address before a
restart and its current address afterwards, redelivery of an
unconfirmed message, absence of the acknowledged message on the next wake,
and a reply reaching the original agent. The run uses no model account and
prints no commands containing an invite, credentials, or message content.

On Windows the test executable doubles as a native Claude fixture. The suite
runs the commands written by `init` in Git Bash, checks PowerShell and Bash
tool identity, and tests the project-scoped person invitation with
`setup --continue` as well as a guest join. It starts a console and a headless
runner with `swarm up`, races two resumes, checks the selected model, saved seat
and presence, then verifies shutdown. The local daemon and server are real.

The workflow builds two packages with the same base version and different
suffixes. It uses the first package's executable for the smoke test and
sets `ABOARD_TEST_PACKAGES` to the parent of the `old` and `new` directories.
This enables an upgrade and rollback with an unconfirmed delivery, and a
refusal to replace the executable during a live Stop wait. Separate installer
tests run in Windows PowerShell 5.1 and PowerShell 7. They hold the staged
executable open across the rename. A short lock must allow the update to
finish. A persistent lock must leave the old client and daemon working and
report the failed switch even when cleanup also encounters the lock.

On the fork's Windows release branches, the .8 workflow also verifies the
published .7.2 ZIP against its pinned SHA-256 before running both shells
through the upgrade to .8 and back. The candidate here is the package
called `old` in the same-revision test, without the synthetic `.ci.1` suffix.
To build a package from a clean checkout, use an empty output directory.

```bash
scratch=$(mktemp -d)
bash pulsar/client/build-windows.sh "$scratch/package"
```

To repeat the smoke test on Linux, run these commands from the repository root.

```bash
scratch=$(mktemp -d)
export HOME="$scratch/home" ABOARD_HOME="$scratch/state"
export CODEX_HOME="$scratch/codex" CLAUDE_CONFIG_DIR="$scratch/claude"
mkdir -p "$HOME"
export ABOARD_TEST_BINARY="$scratch/aboard"
export ABOARD_TEST_VERSION=0.1.7+windows-ci
go build -mod=readonly -trimpath -buildvcs=false \
  -ldflags "-X github.com/leonidas1712/aboard/server/internal/cli.version=$ABOARD_TEST_VERSION" \
  -o "$ABOARD_TEST_BINARY" ./server/cmd/aboard
go test -mod=readonly -tags windows_e2e -count=1 -timeout 4m ./e2e/windows
```

For a manual Windows run, provide the full paths of the native executable,
`ABOARD_TEST_BASH` and `ABOARD_TEST_POWERSHELL` and run the same `go test`
command. The test removes its own temporary profiles and executable copy.

The [acceptance matrix](../../pulsar/windows/acceptance.md) separates
transport from real application hooks. A dedicated CI-only test provisions
a temporary standard account on a disposable GitHub-hosted Windows runner
and checks that its SID cannot access the state file or pipe. The test removes
the account on cleanup. Manual runs omit that test. Real Claude Code and
Codex Desktop sessions are separate pilot checks.
