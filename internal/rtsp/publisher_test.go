package rtsp

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/exec"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/rtsp"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
)

// The tests use their own listener and do not modify module configuration.
func registerTestPublisher(t *testing.T, port string) {
	t.Helper()

	oldPort := Port
	Port = port
	streams.HandlePublisherFunc("rtsp", newPublisher)

	t.Cleanup(func() {
		Port = oldPort
		streams.HandlePublisherFunc("rtsp", nil)
	})
}

func waitInputCleanup(t *testing.T, done <-chan struct{}) {
	t.Helper()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("input cleanup did not run")
	}
}

func testWaiterCount() int {
	waitersMu.Lock()
	defer waitersMu.Unlock()
	return len(waiters)
}

// A publisher that never connects must time out and unregister its waiter.
func TestRTSPStartupTimeout(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	registerTestPublisher(t, "1")
	command := fmt.Sprintf(`"%s" -test.run=^TestRTSPHelperProcess$ sleep -- {output}`, exe)

	started := time.Now()
	prod, err := exec.Open("exec:test", command, url.Values{"starttimeout": {"1s"}}, nil)
	if prod != nil {
		t.Fatalf("producer = %v, want nil", prod)
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("error = %v, want %v", err, os.ErrDeadlineExceeded)
	}
	if err == nil || !strings.Contains(err.Error(), "exec: timeout") {
		t.Fatalf("error = %v, want substring %q", err, "exec: timeout")
	}
	if err == nil || !strings.Contains(err.Error(), "startup stalled") {
		t.Fatalf("error = %v, want substring %q", err, "startup stalled")
	}
	if got := time.Since(started); got < time.Second {
		t.Fatalf("elapsed = %v, want >= %v", got, time.Second)
	}
	if got := time.Since(started); got >= 10*time.Second {
		t.Fatalf("elapsed = %v, want < %v", got, 10*time.Second)
	}

	if testWaiterCount() != 0 {
		t.Fatal("waiter was not removed")
	}
}

// Early process exit must preserve the child's stderr in the returned error.
func TestRTSPStartupExitError(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	// Disabling the startup timeout must still report a process exit.
	registerTestPublisher(t, "1")
	command := fmt.Sprintf(`"%s" -test.run=^TestRTSPHelperProcess$ exit-error -- {output}`, exe)
	prod, err := exec.Open("exec:test", command, url.Values{"starttimeout": {"-1"}}, nil)
	if prod != nil {
		t.Fatalf("producer = %v, want nil", prod)
	}
	if err == nil || !strings.Contains(err.Error(), "exec/rtsp:") {
		t.Fatalf("error = %v, want substring %q", err, "exec/rtsp:")
	}
	if err == nil || !strings.Contains(err.Error(), "pipe test failure") {
		t.Fatalf("error = %v, want substring %q", err, "pipe test failure")
	}
}

// A delivered but unclaimed connection must be closed on startup failure.
func TestRTSPWaiterCleanup(t *testing.T) {
	path := "/test-rtsp-cleanup"
	waiter := make(chan core.Producer, 1)
	waitersMu.Lock()
	waiters[path] = waiter
	waitersMu.Unlock()
	defer removeWaiter(path, waiter)

	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	conn := rtsp.NewServer(local)
	conn.URL = &url.URL{Path: path}

	if !offerPublisher(conn) {
		t.Fatal("RTSP connection was not accepted")
	}
	if offerPublisher(conn) {
		t.Fatal("RTSP connection was unexpectedly accepted")
	}

	// Simulate timeout or process exit after delivery but before receipt.
	if err := remote.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	removeWaiter(path, waiter)
	_, err := remote.Read(make([]byte, 1))
	if !errors.Is(err, io.EOF) {
		t.Fatalf("error = %v, want %v", err, io.EOF)
	}
	if offerPublisher(conn) {
		t.Fatal("RTSP connection was unexpectedly accepted")
	}
}

// Notify the test when the producer enters a transport read after the handshake.
type testRTSPReadConn struct {
	net.Conn
	reading chan struct{}
}

func (c *testRTSPReadConn) Read(b []byte) (int, error) {
	select {
	case c.reading <- struct{}{}:
	default:
	}
	return c.Conn.Read(b)
}

type testRTSPProducer struct {
	core.Producer
	conn   *rtsp.Conn
	exited <-chan struct{}
}

// Start a publisher that completes the handshake and then stays silent.
func startTestRTSPProducer(t *testing.T, timeout string) (*testRTSPProducer, <-chan struct{}) {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	registerTestPublisher(t, port)

	accepted := make(chan error, 1)
	reading := make(chan struct{}, 1)
	published := make(chan *rtsp.Conn, 1)
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			accepted <- err
			return
		}

		transport := &testRTSPReadConn{Conn: raw}
		conn := rtsp.NewServer(transport)
		err = conn.Accept()
		// Enable notifications only after the handshake, before handing off Conn.
		transport.reading = reading
		if err == nil && !offerPublisher(conn) {
			err = errors.New("RTSP connection was not accepted")
		}
		if err != nil {
			_ = conn.Close()
		} else {
			published <- conn
		}
		accepted <- err
	}()

	command := fmt.Sprintf(`"%s" -test.run=^TestRTSPHelperProcess$ -- {output}`, exe)
	exited := make(chan struct{})
	prod, err := exec.Open("exec:test", command, url.Values{
		"starttimeout": {"10"}, "timeout": {timeout},
	}, func(io.WriteCloser) (func(), error) {
		return func() { close(exited) }, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prod.Stop() })
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}

	return &testRTSPProducer{Producer: prod, conn: <-published, exited: exited}, reading
}

// A publisher that completes the handshake but sends no media must time out
// and be reaped before Start returns.
func TestRTSPProducerReadTimeout(t *testing.T) {
	p, _ := startTestRTSPProducer(t, "250ms")
	if got, want := p.conn.Timeout, 250*time.Millisecond; got != want {
		t.Fatalf("timeout = %v, want %v", got, want)
	}

	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- p.Start() }()
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("error = %v, want %v", err, os.ErrDeadlineExceeded)
		}
		if got := time.Since(started); got < 250*time.Millisecond {
			t.Fatalf("elapsed = %v, want >= %v", got, 250*time.Millisecond)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RTSP streaming read did not time out")
	}
	waitInputCleanup(t, p.exited)
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}

// Stop must release both the accepted connection and the child even if
// the producer has never been started.
func TestRTSPProducerStopBeforeStart(t *testing.T) {
	p, _ := startTestRTSPProducer(t, "-1")

	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	waitInputCleanup(t, p.exited)

	// The RTSP socket must be closed independently of the child process.
	_, err := p.conn.ReadRequest()
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("error = %v, want %v", err, net.ErrClosed)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}

// Stop must interrupt a pending streaming read even with deadlines disabled.
func TestRTSPProducerStop(t *testing.T) {
	p, reading := startTestRTSPProducer(t, "-1")

	done := make(chan error, 1)
	go func() { done <- p.Start() }()

	// Wait for an actual transport read, rather than relying on a sleep.
	select {
	case <-reading:
	case err := <-done:
		t.Fatalf("Start returned before reading: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("producer did not start reading")
	}

	select {
	case err := <-done:
		t.Fatalf("Start returned before Stop: %v", err)
	default:
	}

	stopped := make(chan error, 1)
	go func() { stopped <- p.Stop() }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return")
	}

	waitInputCleanup(t, p.exited)

	// Depending on whether Stop or EOF wins the race, Start may return
	// nil or a transport error. It must not remain blocked.
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Start blocked after Stop")
	}

	_, err := p.conn.ReadRequest()
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("error = %v, want %v", err, net.ErrClosed)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}

// A real TCP/RTSP handshake without a dependency on FFmpeg.
func TestRTSPHelperProcess(t *testing.T) {
	args := os.Args
	if len(args) < 3 || args[len(args)-2] != "--" {
		return
	}
	if len(args) >= 4 {
		switch args[len(args)-3] {
		case "sleep":
			_, _ = os.Stderr.WriteString("startup stalled")
			time.Sleep(time.Minute)
			return
		case "exit-error":
			_, _ = os.Stderr.WriteString("pipe test failure")
			os.Exit(7)
		case "stdin":
			var b [1]byte
			if _, err := io.ReadFull(os.Stdin, b[:]); err != nil || b[0] != 42 {
				t.Fatalf("stdin: %v, %v", b, err)
			}
		}
	}

	u, err := url.Parse(args[len(args)-1])
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	rd := bufio.NewReader(conn)

	sdp := "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=Test\r\nt=0 0\r\n" +
		"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=control:trackID=0\r\n"
	for i, request := range []struct{ method, target, headers, body string }{
		{"ANNOUNCE", u.String(), fmt.Sprintf("Content-Type: application/sdp\r\nContent-Length: %d\r\n", len(sdp)), sdp},
		{"SETUP", u.String() + "/trackID=0", "Transport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n", ""},
		{"RECORD", u.String(), "", ""},
	} {
		_, err = fmt.Fprintf(conn, "%s %s RTSP/1.0\r\nCSeq: %d\r\n%s\r\n%s", request.method, request.target, i+1, request.headers, request.body)
		if err != nil {
			t.Fatal(err)
		}
		res, err := tcp.ReadResponse(rd)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 {
			t.Fatalf("status = %d, want 200", res.StatusCode)
		}
	}

	// Send no media data and stay alive until go2rtc terminates the process.
	time.Sleep(time.Minute)
}

func TestOpenRTSPInput(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	registerTestPublisher(t, port)

	accepted := make(chan error, 1)
	go func() {
		raw, err := ln.Accept()
		if err == nil {
			// Exercise the real RTSP server's dispatch after the handshake.
			tcpHandler(rtsp.NewServer(raw))
		}
		accepted <- err
	}()

	command := fmt.Sprintf(`"%s" -test.run=^TestRTSPHelperProcess$ stdin -- {output}`, os.Args[0])
	done := make(chan struct{})
	prod, err := exec.Open("test", command, url.Values{"starttimeout": {"5"}}, func(w io.WriteCloser) (func(), error) {
		_, err := w.Write([]byte{42})
		return func() { close(done) }, err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()

	if _, ok := prod.(core.Consumer); !ok {
		t.Fatalf("producer = %T, want RTSP", prod)
	}
	if err = <-accepted; err != nil {
		t.Fatal(err)
	}
	if err = prod.Stop(); err != nil {
		t.Fatal(err)
	}
	waitInputCleanup(t, done)
}

func TestRTSPInputError(t *testing.T) {
	registerTestPublisher(t, "1")
	want := errors.New("input attachment failed")
	command := fmt.Sprintf(`"%s" -test.run=^TestRTSPHelperProcess$ sleep -- {output}`, os.Args[0])
	done := make(chan struct{})

	prod, err := exec.Open("test", command, nil, func(io.WriteCloser) (func(), error) {
		return func() { close(done) }, want
	})
	if prod != nil || !errors.Is(err, want) {
		t.Fatalf("producer = %v, error = %v", prod, err)
	}
	waitInputCleanup(t, done)

	if testWaiterCount() != 0 {
		t.Fatal("waiter was not removed")
	}
}

func TestOpenRTSPNoInput(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	registerTestPublisher(t, port)

	accepted := make(chan error, 1)
	go func() {
		raw, err := ln.Accept()
		if err == nil {
			tcpHandler(rtsp.NewServer(raw))
		}
		accepted <- err
	}()

	// A publisher can open its own input without an exec stdin pipe.
	command := fmt.Sprintf(`"%s" -test.run=^TestRTSPHelperProcess$ -- {output}`, os.Args[0])
	prod, err := exec.Open("test", command, url.Values{"starttimeout": {"5"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()

	if err = <-accepted; err != nil {
		t.Fatal(err)
	}
	if got := prod.GetMedias(); len(got) != 1 || got[0].Kind != core.KindVideo {
		t.Fatalf("unexpected publisher medias: %v", got)
	}
	if err = prod.Stop(); err != nil {
		t.Fatal(err)
	}
}

// Cancellation must wake a caller waiting for an unpublished reservation.
func TestPublisherCloseUnblocksReady(t *testing.T) {
	registerTestPublisher(t, "8554")
	p, err := streams.NewPublisher("rtsp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)

	started := make(chan struct{})
	done := make(chan bool, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		close(started)
		select {
		case prod, ok := <-p.Ready:
			done <- !ok || prod == nil
		case <-stop:
		}
	}()
	<-started
	p.Close()
	p.Close()

	select {
	case canceled := <-done:
		if !canceled {
			t.Fatal("canceled reservation delivered a producer")
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not unblock Ready")
	}
	if n := testWaiterCount(); n != 0 {
		t.Fatalf("remaining reservations = %d, want 0", n)
	}
}

// Simultaneous reservations must deliver exactly their own connections.
func TestPublisherConcurrentReservations(t *testing.T) {
	registerTestPublisher(t, "8554")
	const n = 16
	var publishers [n]*streams.Publisher
	var errs [n]error
	var wg sync.WaitGroup

	for i := range publishers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			publishers[i], errs[i] = streams.NewPublisher("rtsp")
		}(i)
	}
	wg.Wait()

	paths := make(map[string]bool, n)
	var conns [n]*rtsp.Conn
	var peers [n]net.Conn
	for i, p := range publishers {
		if p != nil {
			t.Cleanup(p.Close)
		}
		if errs[i] != nil {
			t.Error(errs[i])
		}
	}
	if t.Failed() {
		return
	}
	for i, p := range publishers {
		u, err := url.Parse(p.URL)
		if err != nil {
			t.Fatal(err)
		}
		if paths[u.Path] {
			t.Fatalf("duplicate reservation path %q", u.Path)
		}
		paths[u.Path] = true
		local, remote := net.Pipe()
		t.Cleanup(func() { _ = local.Close(); _ = remote.Close() })
		conns[i] = rtsp.NewServer(local)
		conns[i].URL = u
		peers[i] = remote
	}

	var accepted [n]bool
	for i := range conns {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			accepted[i] = offerPublisher(conns[i])
		}(i)
	}
	wg.Wait()

	for i, p := range publishers {
		if !accepted[i] {
			t.Fatalf("publisher %d was rejected", i)
		}
		select {
		case got := <-p.Ready:
			if got != conns[i] {
				t.Fatalf("publisher %d received %p, want %p", i, got, conns[i])
			}
		case <-time.After(time.Second):
			t.Fatalf("publisher %d was not delivered", i)
		}
		if offerPublisher(conns[i]) {
			t.Fatalf("publisher %d accepted twice", i)
		}
		p.Close()

		// Once claimed, Close must not close the accepted socket.
		if err := peers[i].SetReadDeadline(time.Now().Add(10 * time.Millisecond)); err != nil {
			t.Fatalf("publisher %d: %v", i, err)
		}
		_, err := peers[i].Read(make([]byte, 1))
		if e, ok := err.(net.Error); !ok || !e.Timeout() {
			t.Fatalf("publisher %d: read error = %v, want timeout (socket still open)", i, err)
		}
	}
	if count := testWaiterCount(); count != 0 {
		t.Fatalf("remaining reservations = %d, want 0", count)
	}
}

// Cancellation and delivery may race. With no receiver, any accepted socket
// must be closed, and no waiter or buffered connection may survive Close.
func TestPublisherConcurrentCloseAndOffer(t *testing.T) {
	registerTestPublisher(t, "8554")
	for i := 0; i < 32; i++ {
		p, err := streams.NewPublisher("rtsp")
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(p.URL)
		if err != nil {
			p.Close()
			t.Fatal(err)
		}
		local, remote := net.Pipe()
		conn := rtsp.NewServer(local)
		conn.URL = u
		if err := remote.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			p.Close()
			_ = local.Close()
			_ = remote.Close()
			t.Fatal(err)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		var accepted bool
		wg.Add(3)
		go func() {
			defer wg.Done()
			<-start
			accepted = offerPublisher(conn)
		}()
		for j := 0; j < 2; j++ {
			go func() {
				defer wg.Done()
				<-start
				p.Close()
			}()
		}
		close(start)
		wg.Wait()

		// Rejected connections remain the server's responsibility.
		if !accepted {
			_ = local.Close()
		}
		_, readErr := remote.Read(make([]byte, 1))
		_ = local.Close()
		_ = remote.Close()
		if readErr != io.EOF {
			t.Fatalf("iteration %d: read error = %v, want EOF", i, readErr)
		}
		select {
		case prod, ok := <-p.Ready:
			if ok || prod != nil {
				t.Fatalf("iteration %d: canceled publisher retained a producer", i)
			}
		default:
			t.Fatalf("iteration %d: Ready not closed", i)
		}
	}
	if count := testWaiterCount(); count != 0 {
		t.Fatalf("remaining reservations = %d, want 0", count)
	}
}
