package baichuan

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"
)

type gatedUIDReader struct {
	*uidConn
	gate     chan struct{}
	stop     chan struct{}
	once     sync.Once
	bytes    int
	writeErr error
	cancel   context.CancelFunc
}

func (r *gatedUIDReader) Read(b []byte) (int, error) {
	select {
	case <-r.gate:
	case <-r.stop:
		return 0, io.EOF
	}
	n, err := r.uidConn.Read(b)
	r.bytes += n
	return n, err
}

func (r *gatedUIDReader) Write(b []byte) (int, error) {
	if r.writeErr != nil {
		if r.cancel != nil {
			r.cancel()
		}
		return 1, r.writeErr
	}
	return r.uidConn.Write(b)
}

func (r *gatedUIDReader) Close() error {
	r.once.Do(func() { close(r.stop) })
	return r.uidConn.Close()
}

func TestClientUIDPeerCloseDrainsBeforeShutdown(t *testing.T) {
	for _, action := range []string{"read", "write", "close", "partial failure", "canceled write"} {
		t.Run(action, func(t *testing.T) {
			conn, camera := newTestUIDConn(t, time.Second)
			cfg, err := NewConfig("camera.local", "", "").normalized()
			requireNoError(t, err)
			cfg.uid = "fixture"
			reader := &gatedUIDReader{uidConn: conn, gate: make(chan struct{}), stop: make(chan struct{})}
			client := newClient(t.Context(), cfg, reader)
			t.Cleanup(func() { _ = client.Close() })
			key, pending, err := client.reserve(request{command: commandPing})
			requireNoError(t, err)
			req := request{command: commandPing, sequence: key.sequence, class: classOffset}
			packet, err := encodeRequest(req, cfg.Limits, cipherState{})
			requireNoError(t, err)
			sendUIDData(t, camera, conn, 0, packet)
			if ack := readUIDPacket(t, camera, time.Second); ack.magic != uidMagicAck || ack.packetID != 0 {
				t.Fatal("missing prefix ACK")
			}
			payload := fmt.Appendf(nil, "<P2P><D2C_DISC><cid>%d</cid><did>%d</did></D2C_DISC></P2P>", conn.clientID, conn.cameraID)
			xorUID(payload, payload, 17)
			disconnect, err := marshalUIDDiscovery(17, payload)
			requireNoError(t, err)
			writeUIDPacket(t, camera, conn, disconnect)
			select {
			case <-conn.done:
			case <-time.After(time.Second):
				t.Fatal("missing peer disconnect")
			}
			if len(conn.readQueue) != 1 {
				t.Fatal("prefix not queued before action")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch action {
			case "write":
				if err = client.sendRequest(ctx, req); !errors.Is(err, errUIDPeerClosed) {
					t.Fatalf("write: %v", err)
				}
			case "close":
				requireNoError(t, client.Close())
			case "partial failure", "canceled write":
				reader.writeErr = io.ErrUnexpectedEOF
				if action == "canceled write" {
					reader.cancel = cancel
				}
				want := reader.writeErr
				if reader.cancel != nil {
					want = context.Canceled
				}
				if err = client.sendRequest(ctx, req); !errors.Is(err, want) {
					t.Fatalf("write: %v, want %v", err, want)
				}
			}
			if action == "read" || action == "write" {
				select {
				case <-client.done:
					t.Fatal("write shut down client before reader completion")
				default:
				}
				close(reader.gate)
			}
			select {
			case <-client.done:
			case <-time.After(time.Second):
				t.Fatal("shutdown did not complete")
			}
			requireNoError(t, client.Close())
			if action == "read" || action == "write" {
				if reader.bytes != len(packet) || len(pending.response) != 1 || !errors.Is(client.Err(), errUIDPeerClosed) {
					t.Fatalf("prefix: bytes=%d/%d responses=%d error=%v", reader.bytes, len(packet), len(pending.response), client.Err())
				}
			}
		})
	}
}
