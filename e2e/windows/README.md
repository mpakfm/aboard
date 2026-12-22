# Windows client smoke test

The [Windows workflow](../../.github/workflows/windows.yml) runs on
`windows-2025` when `feat/windows-connectors` receives a push. It builds a
Windows x64 CLI, runs the private filesystem, lock, control, process table and
delivery tests, and runs the CLI against a real local Aboard server. Git Bash
and PowerShell invoke the same executable in a path containing spaces,
Cyrillic and shell metacharacters.

The smoke test uses a new owner profile with a loopback-only server and a
guest profile with its own daemon. It plays the harness by invoking the
existing hook commands with synthetic input. It checks concurrent daemon
startup, delivery before and after restarting a daemon, redelivery of an
unconfirmed message, absence of the acknowledged message on the next wake,
and a reply reaching the original agent. The run uses no model account and
prints no commands containing an invite, credentials, or message content.

To repeat the smoke test on Linux, run these commands from the repository root.

```bash
scratch=$(mktemp -d)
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
