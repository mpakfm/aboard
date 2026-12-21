package privatefs

import (
	"net/url"
	"path/filepath"
)

// SQLiteURI keeps the literal path separate from SQLite's URI parameters.
// Escape percent signs and fragments even in local filenames. Otherwise two
// distinct profiles can open the same database behind different locks.
func SQLiteURI(path string, query url.Values) string {
	name := filepath.ToSlash(path)
	if filepath.IsAbs(path) && len(filepath.VolumeName(path)) == 2 {
		name = "/" + name
	}
	u := url.URL{Path: name}
	return "file:" + u.EscapedPath() + "?" + query.Encode()
}
