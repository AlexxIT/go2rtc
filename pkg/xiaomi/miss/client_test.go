package miss

import (
	"errors"
	"net"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

// silentConn accepts commands but never answers them.
type silentConn struct {
	Conn
	pipe net.Conn
}

func (c *silentConn) WriteCommand(uint32, []byte) error {
	return nil
}

func (c *silentConn) ReadCommand() (uint32, []byte, error) {
	_, err := c.pipe.Read(make([]byte, 1))
	return 0, nil, err
}

func (c *silentConn) SetDeadline(t time.Time) error {
	return c.pipe.SetDeadline(t)
}

func TestLoginTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pipe, camera := net.Pipe()
		defer pipe.Close()
		defer camera.Close()

		err := login(&silentConn{pipe: pipe}, "", "")
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("login() error = %v, want %v", err, os.ErrDeadlineExceeded)
		}
	})
}
