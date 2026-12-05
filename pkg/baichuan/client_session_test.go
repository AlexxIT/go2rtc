package baichuan

import (
	"context"
	"crypto/fips140"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestClientRejectsFIPSOnly(t *testing.T) {
	const child = "BAICHUAN_TEST_FIPS_ONLY"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if os.Getenv(child) == "" {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), child+"=1", "GODEBUG=fips140=only")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("strict FIPS subprocess: %v\n%s", err, out)
		}
		return
	}
	if !fips140.Enforced() {
		t.Fatal("strict FIPS enforcement is inactive")
	}

	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	requireNoError(t, err)
	defer listener.Close()
	cfg := NewConfig("127.0.0.1", "user", "password")
	cfg.Port = uint16(listener.Addr().(*net.TCPAddr).Port)
	client, err := Dial(ctx, cfg)
	if client != nil {
		_ = client.Close()
	}
	if client != nil || !errors.Is(err, errLoginFIPS) {
		t.Fatalf("Dial returned %v, %v", client, err)
	}
	requireNoError(t, listener.SetDeadline(time.Now().Add(20*time.Millisecond)))
	conn, err := listener.AcceptTCP()
	if conn != nil {
		_ = conn.Close()
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Dial contacted the camera listener: %v", err)
	}

	cam := newTestCamera(t, "user", "password", nil)
	if err = cam.client.Login(ctx); !errors.Is(err, errLoginFIPS) {
		t.Fatalf("Login returned %v", err)
	}
	requireNoError(t, cam.client.Close())
}

func TestClientLoginEncryption(t *testing.T) {
	for _, tc := range []struct {
		code    uint16
		login   encryption
		ack     encryption
		session encryption
	}{
		{0xdd00, encryptionNone, encryptionNone, encryptionNone},
		{0xdd01, encryptionBC, encryptionBC, encryptionBC},
		{0xdd12, encryptionBC, encryptionBC, encryptionAES},
		{0xdd02, encryptionBC, encryptionAES, encryptionAES},
		{0xdd03, encryptionBC, encryptionAES, encryptionAES},
	} {
		t.Run(fmt.Sprintf("%04x", tc.code), func(t *testing.T) {
			cam := newTestCamera(t, "user", "password", nil)
			client, camera, cfg := cam.client, cam.peer, cam.cfg
			requireNoError(t, camera.SetDeadline(time.Now().Add(2*time.Second)))
			readyKey, ready, err := client.reserve(request{command: commandAbility})
			requireNoError(t, err)
			defer client.release(readyKey, ready)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- client.Login(ctx) }()

			nonceRequest, err := readFrame(camera, cfg.Limits)
			requireNoError(t, err)
			const nonce = "synthetic-nonce"
			state := cipherState{mode: tc.login}
			requireNoError(t, writeTestFrame(camera, header{
				Command: commandLogin, Sequence: nonceRequest.header.Sequence, ResponseCode: tc.code,
			}, nil, []byte("<body><Encryption><nonce>"+nonce+"</nonce></Encryption></body>"), state, false))
			auth, err := readTestMessage(camera, cfg.Limits, state, false)
			requireNoError(t, err)
			body, err := buildLogin(cfg.username, cfg.password, nonce)
			requireNoError(t, err)
			if string(auth.payload) != string(body) {
				t.Fatal("authentication did not use negotiated login cipher")
			}
			state.setAESKey(deriveAESKey(nonce, cfg.password))
			state.mode = tc.ack
			requireNoError(t, writeTestFrame(camera, header{
				Command: commandLogin, Sequence: auth.header.Sequence, ResponseCode: 200,
			}, []byte("<body/>"), []byte("<body/>"), state, false))
			state.mode = tc.session
			requireNoError(t, writeTestFrame(camera, header{
				Command: commandAbility, Sequence: readyKey.sequence, ResponseCode: 200,
			}, nil, []byte("<body><Ready/></body>"), state, false))
			requireNoError(t, writeTestFrame(camera, header{
				Command: commandLogin, Sequence: 65535, ResponseCode: 0xdd12,
			}, []byte("<body/>"), []byte("<body/>"), cipherState{mode: encryptionBC}, false))
			requireNoError(t, <-done)
			select {
			case msg := <-ready.response:
				if string(msg.payload) != "<body><Ready/></body>" {
					t.Error("control immediately after login used the previous cipher")
				}
			case <-ctx.Done():
				t.Fatal("control immediately after login was not delivered")
			}

			go func() {
				msg, err := client.roundTrip(ctx, request{
					command: commandDeviceInfo, class: classOffset, payload: []byte("<body><Probe/></body>"),
				})
				if err == nil && string(msg.payload) != "<body><Reply/></body>" {
					err = errors.New("control response did not use negotiated session cipher")
				}
				done <- err
			}()
			probe, err := readTestMessage(camera, cfg.Limits, state, false)
			requireNoError(t, err)
			if h := probe.header; h.Command != commandDeviceInfo || h.Channel != 0 || h.Stream != 0 || string(probe.payload) != "<body><Probe/></body>" {
				t.Fatalf("invalid session probe: %+v %s", h, probe.payload)
			}
			requireNoError(t, writeTestReply(camera, probe.header, 200, nil, []byte("<body><Reply/></body>"), state, false))
			requireNoError(t, <-done)
		})
	}
}

func TestClientPreviewAfterQueuedResponse(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(fmt.Sprint(explicit), func(t *testing.T) {
			cam := newTestCamera(t, "user", "password", nil)
			client, camera, cfg := cam.client, cam.peer, cam.cfg
			_ = camera.SetDeadline(time.Now().Add(time.Second))
			key, pending, err := client.reserve(request{command: commandPreview})
			requireNoError(t, err)
			defer client.release(key, pending)
			preview := &Preview{
				client: client, messages: make(chan message, 1), done: make(chan struct{}),
				queueLimit: int64(cfg.Limits.MaxMediaBuffer),
			}
			if err = client.addPreview(preview); err != nil {
				t.Fatal(err)
			}
			h := header{Command: commandPreview, Sequence: key.sequence, ResponseCode: 200}
			if err = writeTestFrame(camera, h, nil, nil, cipherState{}, false); err != nil {
				t.Fatal(err)
			}
			var extension []byte
			if explicit {
				extension = []byte(binaryExtensionXML)
			}
			other := header{Command: commandTalkData, ResponseCode: 200}
			requireNoError(t, writeTestFrame(camera, other, []byte(binaryExtensionXML), infoFixture(), cipherState{}, true))
			// Keep the ACK unread, as when roundTrip's caller is descheduled.
			if err = writeTestFrame(camera, h, extension, infoFixture(), cipherState{}, true); err != nil {
				t.Fatal(err)
			}
			select {
			case msg := <-preview.messages:
				if !msg.binary || string(msg.payload) != string(infoFixture()) {
					t.Fatal("first media payload was not delivered intact")
				}
			case <-client.Done():
				t.Fatal(client.Err())
			case <-time.After(time.Second):
				t.Fatal("first media payload was not delivered")
			}
			if len(pending.response) != 1 || client.pending(key).response != nil {
				t.Fatal("ACK did not complete its reservation before media")
			}
		})
	}
}
