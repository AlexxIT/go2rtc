package tapo

import (
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

type readSignalConn struct {
	net.Conn
	reading chan struct{}
	once    sync.Once
}

func (c *readSignalConn) Read(p []byte) (int, error) {
	c.once.Do(func() { close(c.reading) })
	return c.Conn.Read(p)
}

// https://github.com/AlexxIT/go2rtc/issues/2690
func TestGetTrackAfterStart(t *testing.T) {
	conn, camera := net.Pipe()
	wire := &readSignalConn{Conn: conn, reading: make(chan struct{})}
	cameraDone := make(chan struct{})
	go func() {
		defer close(cameraDone)
		_, _ = io.Copy(io.Discard, camera) // reads requests, never answers
	}()

	// Producer started for the backchannel only: Handle owns conn1, session1 is empty.
	client := &Client{conn1: wire}
	startDone := make(chan struct{})
	go func() {
		defer close(startDone)
		_ = client.Start()
	}()
	t.Cleanup(func() {
		_ = conn.Close()
		_ = camera.Close()
		select {
		case <-startDone:
		case <-time.After(time.Second):
			t.Error("Start did not exit after closing the connection")
		}
		<-cameraDone
	})

	select {
	case <-wire.reading:
	case <-time.After(time.Second):
		t.Fatal("Handle did not start reading")
	}

	media := client.GetMedias()[0]
	done := make(chan error, 1)
	go func() {
		_, err := client.GetTrack(media, media.Codecs[0])
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("GetTrack succeeded after Start")
		}
	case <-time.After(time.Second):
		t.Fatal("GetTrack blocked on conn1 while Handle is reading it")
	}
}
