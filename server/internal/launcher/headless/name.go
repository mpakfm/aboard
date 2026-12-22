// Package headless is the built-in headless launcher: it starts a session's command as
// a background process with no terminal, in a process group of its own, its output in a
// log file. aboard swarm up gives it the headless runner (aboard swarm runner), which
// waits on the agent's inbox and runs one non-interactive turn of the harness per batch
// of messages.
package headless

// Name is the launcher's name in the board file.
const Name = "headless"
