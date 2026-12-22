// Package tmux is the built-in tmux launcher: each swarm gets a tmux server of its own,
// on a socket named after the swarm, so it never touches the person's own tmux server,
// and each agent a window in it, named after the agent. A person watches with
// "tmux -L <swarm> attach".
package tmux

// Name is the launcher's name in the board file.
const Name = "tmux"
