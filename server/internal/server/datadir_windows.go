package server

import "errors"

// This platform supports connecting to a team server and running the local
// loopback server. A multi-user deployment has separate storage requirements.
func prepareTeamData(string) error {
	return errors.New("team server hosting is not supported on Windows; use the local server or connect to a team server")
}
