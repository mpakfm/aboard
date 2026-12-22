package main

import (
	"os"

	"github.com/leonidas1712/aboard/server/internal/launcher/winlaunch"
)

// A keeper holds the session's job handle across separate CLI invocations.
func runPlatformHelper() {
	if len(os.Args) > 1 && os.Args[1] == winlaunch.KeeperArg {
		os.Exit(winlaunch.RunKeeper(os.Args[2:]))
	}
}
