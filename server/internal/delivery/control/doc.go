// Package control is the delivery daemon's user-private local transport. It implements
// the delivery package's Control port.
package control

import (
	"errors"

	"github.com/leonidas1712/aboard/server/internal/delivery"
)

// ErrUnsafe means the endpoint's directory could not be verified as private.
var ErrUnsafe = errors.New("socket directory is not private")

// ErrPeerRefused means the other endpoint's user differs or could not be verified.
var ErrPeerRefused = errors.New("control connection refused")

var _ delivery.Control = (*Listener)(nil)
