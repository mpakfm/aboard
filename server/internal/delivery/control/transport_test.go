package control

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"github.com/leonidas1712/aboard/server/internal/delivery"
	"github.com/leonidas1712/aboard/server/internal/delivery/deliverytest"
)

func listen(t *testing.T) (l *Listener, path string) {
	t.Helper()
	path = Path(filepath.Join(t.TempDir(), "state"))
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l, path
}

func dial(path string) (net.Conn, error) {
	return Dial(context.Background(), path)
}

func TestControlSocketContract(t *testing.T) {
	deliverytest.RunControl(t, deliverytest.ControlFixture{
		New: func(t *testing.T) (delivery.Control, func() (net.Conn, error)) {
			l, path := listen(t)
			return l, func() (net.Conn, error) { return dial(path) }
		},
	})
}
