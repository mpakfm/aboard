package proctable

import (
	"errors"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

func TestWindowsHarnessWalk(t *testing.T) {
	const hookStart = 50
	tree := map[int]info{
		12: {ppid: 11, name: "ABOARD.EXE", start: 45},
		11: {ppid: 10, name: "PwSh.Exe", start: 40},
		10: {ppid: 9, name: `C:\WINDOWS\system32\WindowsPowerShell\v1.0\POWERSHELL.EXE`, start: 35},
		9:  {ppid: 8, name: "cmd.EXE", start: 30},
		8:  {ppid: 7, name: "BASH.exe", start: 25},
		7:  {ppid: 6, name: "Git-Bash.exe", start: 20},
		6:  {ppid: 5, name: "Claude.exe", start: 15},
	}
	read := func(pid int) (info, error) {
		if in, ok := tree[pid]; ok {
			return in, nil
		}
		return info{}, errGone
	}
	if got, ok := findHarness(12, hookStart, read, true); !ok || got != (delivery.Process{PID: 6, Start: 15}) {
		t.Fatalf("harness = %+v, %v; want Claude at PID 6", got, ok)
	}
}

func TestWindowsHarnessWalkRejectsStaleParent(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   info
		err  error
	}{
		{name: "missing", err: errGone},
		{name: "unavailable", err: errors.New("access denied")},
		{name: "exited", in: info{name: "codex.exe", start: 10, exited: true}},
		{name: "reused", in: info{name: "codex.exe", start: 30}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			read := func(pid int) (info, error) {
				if pid == 4 {
					return info{ppid: 3, name: "cmd.exe", start: 20}, nil
				}
				return tt.in, tt.err
			}
			if got, ok := findHarness(4, 40, read, true); ok {
				t.Fatalf("harness = %+v; want no harness", got)
			}
		})
	}
}

func TestWindowsProcessName(t *testing.T) {
	const path = `C:\Users\Пользователь\App Data\Code Tool.ExE`
	if got := baseName(path, true); got != "code tool" {
		t.Fatalf("Windows name = %q; want code tool", got)
	}
	if got := baseName("/bin/Code Tool.ExE", false); got != "Code Tool.ExE" {
		t.Fatalf("Unix name = %q; want Code Tool.ExE", got)
	}
}
