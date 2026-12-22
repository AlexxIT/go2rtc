package reolink

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
)

func TestSharedTCPKeepsSiblingWhenProfileReopens(t *testing.T) {
	listener, logins := listenSharedTCPFixture(t)
	registry := testRegistry(nil)
	endpoint := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	open := func(route string, history uint8) *baichuanInput {
		t.Helper()
		_, input := openSharedTCPFixture(t, ctx, registry, "viewer:fixture@127.0.0.1:"+endpoint+route, history)
		return input
	}

	main := open("/main?options=sharedtcp:0", 0)
	sub := open("/sub?options=sharedtcp:true", 0)
	if main.shared == nil || main.client != sub.client || logins.Load() != 1 {
		t.Fatal("two compatible previews did not share one login")
	}
	expectSharedTCPVideo(t, ctx, main, 10)
	expectSharedTCPVideo(t, ctx, sub, 11)
	requireNoError(t, main.Close())
	reopened := open("/main?options=sharedtcp:true", 0)
	if reopened.client == sub.client || logins.Load() != 2 {
		t.Fatal("reopened preview reused its retired key on the sibling's socket")
	}
	expectSharedTCPVideo(t, ctx, reopened, 10)
	expectSharedTCPVideo(t, ctx, sub, 21)
	history := open("/extern?options=sharedtcp:true", 1)
	if history.shared != nil || logins.Load() != 3 {
		t.Fatal("history reused the live socket")
	}
	plain := open("/extern", 0)
	if plain.shared != nil || logins.Load() != 4 {
		t.Fatal("the default shared a socket")
	}
	requireNoError(t, sub.Close())
	select {
	case <-sub.client.Done():
	default:
		t.Fatal("the final shared preview did not release the socket")
	}

	wideMain := open("/main?options=sharedtcp:0", 0)
	wideSub := open("/sub?options=sharedtcp:0", 0)
	teleMain := open("/main?channel=1&options=sharedtcp:1", 0)
	teleSub := open("/sub?channel=1&options=sharedtcp:1", 0)
	if wideMain.client != wideSub.client || teleMain.client != teleSub.client ||
		wideMain.client == teleMain.client || logins.Load() != 6 {
		t.Fatal("the two groups did not use one independent login each")
	}
	// Both otherwise eligible sources must stay outside the first camera's group.
	_, otherLogin := openSharedTCPFixture(t, ctx, registry, "other:fixture@127.0.0.1:"+endpoint+"/extern?options=sharedtcp:0", 0)
	_, otherEndpoint := openSharedTCPFixture(t, ctx, registry, "viewer:fixture@localhost:"+endpoint+"/extern?options=sharedtcp:0", 0)
	if otherLogin.client == wideMain.client || otherEndpoint.client == wideMain.client || logins.Load() != 8 {
		t.Fatal("a connection group crossed an endpoint or a login")
	}
	requireNoError(t, wideMain.client.Close())
	expectSharedTCPVideo(t, ctx, teleMain, 10)
	expectSharedTCPVideo(t, ctx, teleSub, 11)
}

func TestSharedTCPWaitsForReleasedSocket(t *testing.T) {
	listener, logins := listenSharedTCPFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	main, err := parseURL("reolink://viewer:fixture@" + listener.Addr().String() + "/main?options=sharedtcp:0")
	requireNoError(t, err)
	registry := testRegistry(nil)
	camera := &Camera{registry: registry, key: registry.cameraKey(main), remote: main.remote}
	old, err := camera.acquireTCP(ctx, main)
	requireNoError(t, err)
	t.Cleanup(func() { _ = old.client.Close() })

	// Hold the state after the last user leaves and before the socket closes.
	registry.mu.Lock()
	old.users = 0
	registry.mu.Unlock()

	type acquisition struct {
		shared *sharedTCP
		err    error
	}
	acquire := func(ctx context.Context, s source) <-chan acquisition {
		result := make(chan acquisition, 1)
		go func() {
			shared, err := camera.acquireTCP(ctx, s)
			result <- acquisition{shared, err}
		}()
		return result
	}
	wait := func(ctx context.Context, s source) <-chan acquisition {
		t.Helper()
		waiting := &observedDoneContext{Context: ctx, requested: make(chan struct{})}
		result := acquire(waiting, s)
		select {
		case <-waiting.requested:
		case <-result:
			t.Fatal("acquisition returned while the old socket was still open")
		case <-ctx.Done():
			t.Fatal("acquisition did not reach the wait")
		}
		return result
	}
	receive := func(result <-chan acquisition) acquisition {
		t.Helper()
		select {
		case got := <-result:
			return got
		case <-ctx.Done():
			t.Fatal("acquisition did not complete")
			return acquisition{}
		}
	}

	canceled, cancelWaiter := context.WithCancel(ctx)
	defer cancelWaiter()
	first := wait(canceled, main)
	cancelWaiter()
	if got := receive(first); got.shared != nil || !errors.Is(got.err, context.Canceled) {
		t.Fatalf("canceled acquisition: %v", got.err)
	}

	sub := main
	sub.stream = baichuan.StreamSub
	if shared, err := camera.acquireTCP(canceled, sub); shared != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("acquisition with an already canceled context: %v", err)
	}
	retry := wait(ctx, sub)
	registry.mu.Lock()
	replaced := camera.shared[main.sharedGroup] != old || old.users != 0
	registry.mu.Unlock()
	if replaced {
		t.Fatal("waiting acquisition replaced or leased the old socket")
	}
	other := main
	other.sharedGroup++
	independent := receive(acquire(ctx, other))
	requireNoError(t, independent.err)
	if independent.shared == nil || independent.shared == old || logins.Load() != 2 {
		t.Fatal("other group did not open its own socket during teardown")
	}
	t.Cleanup(func() { _ = independent.shared.release() })
	requireNoError(t, old.client.Close())
	got := receive(retry)
	requireNoError(t, got.err)
	if got.shared == nil || got.shared == old || logins.Load() != 3 {
		t.Fatal("waiting acquisition did not open a replacement socket")
	}
	requireNoError(t, got.shared.release())
}

type fixtureCommandHook func(net.Conn, [20]byte, uint32) (bool, error)

func listenSharedTCPFixture(t *testing.T, hooks ...fixtureCommandHook) (*net.TCPListener, *atomic.Int32) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	requireNoError(t, err)
	var logins atomic.Int32
	var handlers sync.WaitGroup
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		for {
			conn, err := listener.AcceptTCP()
			if err != nil {
				return
			}
			handlers.Add(1)
			go func() {
				defer handlers.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				if err := serveSharedTCPFixture(conn, &logins, hooks...); err != nil &&
					!errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
					t.Errorf("camera fixture: %v", err)
				}
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-accepted
		handlers.Wait()
	})
	return listener, &logins
}

func openSharedTCPFixture(t *testing.T, ctx context.Context, registry *Registry, authorityAndRoute string, history uint8) (*Producer, *baichuanInput) {
	t.Helper()
	s, err := parseURL("reolink://" + authorityAndRoute)
	requireNoError(t, err)
	s.preRecord = history
	profile := registry.acquire(registry.cameraKey(s), s)
	t.Cleanup(profile.cancel)
	source, err := openBaichuan(ctx, profile.camera, s)
	requireNoError(t, err)
	input := source.(*baichuanInput)
	t.Cleanup(func() { _ = input.Close() })
	return profile, input
}

func expectSharedTCPVideo(t *testing.T, ctx context.Context, input *baichuanInput, marker byte) {
	t.Helper()
	packet, err := input.Read(ctx)
	if err != nil || packet.Kind != baichuan.MediaVideoP || len(packet.Data) != 8 || packet.Data[7] != marker {
		t.Fatalf("wrong media for preview, want marker %d, got %v (%v)", marker, packet, err)
	}
}

func TestSharedTCPWaiterAfterFailedLogin(t *testing.T) {
	for _, mode := range []string{"caller canceled", "camera rejected"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			requireNoError(t, err)
			defer listener.Close()
			deadline := time.Now().Add(5 * time.Second)
			requireNoError(t, listener.SetDeadline(deadline))
			ctx, cancel := context.WithDeadline(context.Background(), deadline)
			defer cancel()
			main, err := parseURL("reolink://viewer:fixture@" + listener.Addr().String() + "/main?options=sharedtcp:true")
			requireNoError(t, err)
			registry := testRegistry(nil)
			camera := &Camera{registry: registry, key: registry.cameraKey(main), remote: main.remote}
			acquire := func(ctx context.Context, s source) <-chan error {
				result := make(chan error, 1)
				go func() {
					switch shared, err := camera.acquireTCP(ctx, s); {
					case err != nil:
						result <- err
					case shared == nil:
						result <- errors.New("expected a shared socket")
					default:
						result <- shared.release()
					}
				}()
				return result
			}
			leaderCtx, cancelLeader := context.WithCancel(ctx)
			defer cancelLeader()
			leader := acquire(leaderCtx, main)
			peer, err := listener.AcceptTCP()
			requireNoError(t, err)
			defer peer.Close()
			requireNoError(t, peer.SetDeadline(deadline))
			var nonce [20]byte
			_, err = io.ReadFull(peer, nonce[:])
			requireNoError(t, err)

			sub := main
			sub.stream = baichuan.StreamSub
			waiting := &observedDoneContext{Context: ctx, requested: make(chan struct{})}
			waiter := acquire(waiting, sub)
			select {
			case <-waiting.requested:
			case <-ctx.Done():
				t.Fatal("sibling did not wait for login")
			}
			if mode == "camera rejected" {
				requireNoError(t, writeSharedTCPFixture(peer, nonce, 1, loginRefusedStatus, nil))
				for _, result := range []<-chan error{leader, waiter} {
					var status *baichuan.StatusError
					if err := <-result; !errors.As(err, &status) || status.Code != loginRefusedStatus {
						t.Fatalf("lost camera rejection: %v", err)
					}
				}
				if _, err := camera.acquireTCP(ctx, sub); !errors.Is(err, errLoginCooldown) {
					t.Fatalf("subsequent login bypassed cooldown: %v", err)
				}
				return
			}
			cancelLeader()
			if err := <-leader; !errors.Is(err, context.Canceled) {
				t.Fatalf("leader cancellation: %v", err)
			}
			retry, err := listener.AcceptTCP()
			requireNoError(t, err)
			defer retry.Close()
			requireNoError(t, retry.SetDeadline(deadline))
			var logins atomic.Int32
			if err := serveSharedTCPFixture(retry, &logins); !errors.Is(err, io.EOF) || logins.Load() != 1 {
				t.Fatalf("replacement login: count=%d, err=%v", logins.Load(), err)
			}
			requireNoError(t, <-waiter)
		})
	}
}

// The fixture uses the plaintext login variant and emits well-formed late
// media after StopPreview. It also sends a marked packet on the active sibling.
func serveSharedTCPFixture(conn net.Conn, logins *atomic.Int32, hooks ...fixtureCommandHook) error {
	active := make(map[[2]byte][20]byte)
	for {
		var request [20]byte
		if _, err := io.ReadFull(conn, request[:]); err != nil {
			return err
		}
		class := binary.LittleEndian.Uint16(request[18:])
		size := int64(binary.LittleEndian.Uint32(request[8:]))
		if class == 0x6414 {
			size += 4
		}
		if _, err := io.CopyN(io.Discard, conn, size); err != nil {
			return err
		}
		const login, preview, stop = 1, 3, 4
		command := binary.LittleEndian.Uint32(request[4:])
		if len(hooks) != 0 {
			if handled, err := hooks[0](conn, request, command); err != nil {
				return err
			} else if handled {
				continue
			}
		}
		key := [2]byte{request[12], request[13]}
		status := uint16(200)
		var payload []byte
		switch command {
		case login:
			if class == 0x6514 {
				status = 0xdd00
				payload = []byte("<body><Encryption><nonce>0123456789ABCDEF</nonce></Encryption></body>")
			} else {
				logins.Add(1)
			}
		case preview:
			active[key] = request
		case stop:
			delete(active, key)
		case 93: // Keepalive.
		default:
			status = 400
		}
		if err := writeSharedTCPFixture(conn, request, command, status, payload); err != nil {
			return err
		}
		if command == preview {
			if err := writeSharedTCPFixture(conn, request, preview, 200, sharedTCPFixtureVideo(10+key[1])); err != nil {
				return err
			}
		}
		if command == stop && len(active) != 0 {
			if err := writeSharedTCPFixture(conn, request, preview, 200, sharedTCPFixtureVideo(99)); err != nil {
				return err
			}
			for key, other := range active {
				if err := writeSharedTCPFixture(conn, other, preview, 200, sharedTCPFixtureVideo(20+key[1])); err != nil {
					return err
				}
			}
		}
	}
}

func writeSharedTCPFixture(conn net.Conn, incoming [20]byte, command uint32, status uint16, payload []byte) error {
	packet := make([]byte, 24+len(payload))
	copy(packet[:20], incoming[:])
	binary.LittleEndian.PutUint32(packet[4:], command)
	binary.LittleEndian.PutUint32(packet[8:], uint32(len(payload)))
	binary.LittleEndian.PutUint16(packet[16:], status)
	binary.LittleEndian.PutUint16(packet[18:], 0x6414)
	copy(packet[24:], payload)
	_, err := conn.Write(packet)
	return err
}

func sharedTCPFixtureVideo(marker byte) []byte {
	frame := make([]byte, 32)
	binary.LittleEndian.PutUint32(frame, 0x63643130)
	copy(frame[4:8], "H264")
	binary.LittleEndian.PutUint32(frame[8:], 8)
	copy(frame[24:], []byte{0, 0, 0, 1, 0x41, 0x9a, 0x20, marker})
	return frame
}
