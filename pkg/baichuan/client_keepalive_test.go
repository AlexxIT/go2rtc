package baichuan

import (
	"context"
	"errors"
	"testing"
	"time"
)

func keepAliveTestClient(t *testing.T, status uint16) (*Client, *Preview) {
	t.Helper()
	cam := newTestCamera(t, "admin", "password", func(cfg *Config) { cfg.Timeout = 20 * time.Millisecond })
	client, peer, cfg := cam.client, cam.peer, cam.cfg
	go func() {
		for {
			frame, err := readFrame(peer, cfg.Limits)
			if err != nil {
				return
			}
			if status != 0 {
				if err = writeTestFrame(peer, header{
					Command: commandPing, Sequence: frame.header.Sequence,
					ResponseCode: status, Class: classOffset,
				}, nil, nil, cipherState{}, false); err != nil {
					return
				}
			}
		}
	}()
	parser, err := NewMediaParser(cfg.Limits)
	requireNoError(t, err)
	preview := &Preview{
		client: client, key: previewKey{channel: 0, stream: 0},
		messages:   make(chan message, previewQueueMessages),
		queueLimit: int64(cfg.Limits.MaxMediaBuffer), done: make(chan struct{}), parser: parser,
	}
	requireNoError(t, client.addPreview(preview))
	return client, preview
}

func keepAliveVideoFrame() []byte {
	return makeVideoFixture(videoFrameFixture{
		magic: mediaPFrameMin, codec: "H264", payload: []byte{0, 0, 0, 1, 0x41, 0x9a, 0x20, 0}, declared: 8,
	})
}

func TestKeepAliveUsesCompleteMediaProgressOnlyForMissingReplies(t *testing.T) {
	for _, test := range []struct {
		name    string
		status  uint16
		partial bool
	}{
		{name: "advancing"},
		{name: "partial", partial: true},
		{name: "refused", status: 403},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, preview := keepAliveTestClient(t, test.status)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			frame := keepAliveVideoFrame()
			if test.partial {
				frame = frame[:4]
				readDone := make(chan struct{})
				go func() {
					defer close(readDone)
					_, _ = preview.Read(ctx)
				}()
				defer func() {
					cancel()
					<-readDone
				}()
			}
			failures, lastPackets := 0, client.mediaPackets.Load()
			for i := range 3 {
				preview.deliver(message{payload: frame})
				if !test.partial {
					packet, err := preview.Read(ctx)
					if err != nil || packet.Kind != MediaVideoP || len(packet.Data) != 8 {
						t.Fatalf("video packet: kind=%d size=%d err=%v", packet.Kind, len(packet.Data), err)
					}
				}
				stop := client.keepAliveStep(&failures, &lastPackets)
				if want := i == 2 && (test.partial || test.status != 0); stop != want {
					t.Fatalf("ping %d: stopped=%t, want %t", i+1, stop, want)
				}
			}
			switch {
			case test.partial:
				if !errors.Is(client.Err(), context.DeadlineExceeded) {
					t.Fatalf("incomplete video kept client alive: %v", client.Err())
				}
			case test.status != 0:
				var status *StatusError
				if !errors.As(client.Err(), &status) || status.Code != test.status {
					t.Fatalf("unexpected rejection error: %v", client.Err())
				}
			default:
				select {
				case <-client.Done():
					t.Fatal("advancing preview was closed")
				default:
				}
			}
		})
	}
}

func TestCanceledRequestsPreserveClient(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pending bool
		send    func(*Client, context.Context) error
	}{
		{
			name:    "round-trip",
			pending: true,
			send: func(client *Client, ctx context.Context) error {
				_, err := client.roundTrip(ctx, request{command: commandPing, class: classOffset})
				return err
			},
		},
		{
			name: "write-request",
			send: func(client *Client, ctx context.Context) error {
				return client.writeRequest(ctx, request{command: commandTalkData, class: classOffset})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cam := newTestCamera(t, "admin", "password", func(cfg *Config) { cfg.Timeout = time.Second })
			client, cameraConn, cfg := cam.client, cam.peer, cam.cfg

			ctx, cancel := context.WithCancel(context.Background())
			requireNoError(t, client.lockQuery(ctx, &client.sendMu))
			locked := true
			defer func() {
				cancel()
				if locked {
					client.sendMu.Unlock()
				}
			}()
			client.reqMu.Lock()
			sequence := client.seq
			client.reqMu.Unlock()
			requestErr := make(chan error, 1)
			go func() { requestErr <- tc.send(client, ctx) }()
			waitFor(t, time.Second, func() bool {
				client.reqMu.Lock()
				defer client.reqMu.Unlock()
				if tc.pending {
					return len(client.reqs) != 0
				}
				return client.seq != sequence
			})
			cancel()
			var requestFailure error
			select {
			case requestFailure = <-requestErr:
			case <-time.After(time.Second):
				t.Fatal("canceled request remained blocked")
			}
			client.sendMu.Unlock()
			locked = false
			if !errors.Is(requestFailure, context.Canceled) {
				t.Fatalf("unexpected canceled request error: %v", requestFailure)
			}
			select {
			case <-client.Done():
				t.Fatalf("client shut down after canceled request: %v", client.Err())
			default:
			}
			client.reqMu.Lock()
			pending := len(client.reqs)
			client.reqMu.Unlock()
			if pending != 0 {
				t.Fatalf("canceled request retained %d reservations", pending)
			}

			cameraErr := make(chan error, 1)
			go func() {
				value, err := readFrame(cameraConn, cfg.Limits)
				if err == nil && (value.header.Command != commandPing || value.header.Sequence != sequence+1) {
					err = errors.New("unexpected request before follow-up ping")
				}
				if err == nil {
					err = writeTestFrame(cameraConn, header{
						Command: commandPing, Sequence: value.header.Sequence, ResponseCode: 200,
					}, nil, nil, cipherState{}, false)
				}
				cameraErr <- err
			}()
			if _, err := client.roundTrip(context.Background(), request{command: commandPing, class: classOffset}); err != nil {
				t.Fatalf("client unusable after cancellation: %v", err)
			}
			requireNoError(t, <-cameraErr)
		})
	}
}
