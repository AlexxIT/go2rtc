package exec

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	server "github.com/AlexxIT/go2rtc/internal/rtsp"
	"github.com/AlexxIT/go2rtc/pkg/rtsp"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
)

// A publisher that never connects must time out and unregister its waiter.
func TestRTSPStartupTimeout(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	path := "/test-rtsp-timeout"
	started := time.Now()
	prod, err := handleRTSP("exec:test", []string{exe, "-test.run=^TestPipeHelperProcess$", "--", "sleep"}, path, url.Values{"starttimeout": {"1s"}}, nil)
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

	waitersMu.Lock()
	_, ok := waiters[path]
	waitersMu.Unlock()
	if ok {
		t.Fatal("waiter was not removed")
	}
}

// Early process exit must preserve the child's stderr in the returned error.
func TestRTSPStartupExitError(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	// Disabling the startup timeout must still report a process exit.
	prod, err := handleRTSP("exec:test", []string{exe, "-test.run=^TestPipeHelperProcess$", "--", "exit-error"}, "/test-rtsp-exit", url.Values{"starttimeout": {"-1"}}, nil)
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
	waiter := make(chan *rtsp.Conn, 1)
	waitersMu.Lock()
	waiters[path] = waiter
	waitersMu.Unlock()
	defer removeWaiter(path, waiter)

	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	conn := rtsp.NewServer(local)
	conn.URL = &url.URL{Path: path}

	if !offerRTSP(conn) {
		t.Fatal("RTSP connection was not accepted")
	}
	if offerRTSP(conn) {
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
	if offerRTSP(conn) {
		t.Fatal("RTSP connection was unexpectedly accepted")
	}
}

// A full channel must not block delivery to another launch. Normally an
// accepted waiter is removed immediately, so prefill one to exercise the
// defensive nonblocking send explicitly.
func TestRTSPWaitersIndependent(t *testing.T) {
	fullPath, otherPath := "/test-rtsp-full", "/test-rtsp-other"
	full, other := make(chan *rtsp.Conn, 1), make(chan *rtsp.Conn, 1)
	fullConn := &rtsp.Conn{URL: &url.URL{Path: fullPath}}
	otherConn := &rtsp.Conn{URL: &url.URL{Path: otherPath}}
	full <- fullConn

	waitersMu.Lock()
	waiters[fullPath], waiters[otherPath] = full, other
	waitersMu.Unlock()
	defer func() {
		waitersMu.Lock()
		delete(waiters, fullPath)
		delete(waiters, otherPath)
		waitersMu.Unlock()
	}()

	done := make(chan [2]bool, 1)
	go func() {
		// Attempt the full waiter first, then deliver to a different launch.
		done <- [2]bool{offerRTSP(fullConn), offerRTSP(otherConn)}
	}()
	select {
	case got := <-done:
		if want := [2]bool{false, true}; got != want {
			t.Fatalf("delivery results = %v, want %v", got, want)
		}
	case <-time.After(time.Second):
		// Free a slot so a regression to a blocking send cannot hang cleanup.
		select {
		case <-full:
		default:
		}
		<-done
		t.Fatal("full waiter blocked RTSP delivery")
	}

	if got := <-full; got != fullConn {
		t.Fatalf("connection = %p, want %p", got, fullConn)
	}
	if got := <-other; got != otherConn {
		t.Fatalf("connection = %p, want %p", got, otherConn)
	}
	if offerRTSP(otherConn) {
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

// Start a publisher that completes the handshake and then stays silent.
func startTestRTSPProducer(t *testing.T, timeout string) (*rtspProducer, <-chan struct{}) {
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

	accepted := make(chan error, 1)
	reading := make(chan struct{}, 1)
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
		if err == nil && !offerRTSP(conn) {
			err = fmt.Errorf("RTSP connection was not accepted")
		}
		if err != nil {
			_ = conn.Close()
		}
		accepted <- err
	}()

	path := "/" + t.Name()
	source := "rtsp://" + ln.Addr().String() + path
	prod, err := handleRTSP("exec:test", []string{exe, "-test.run=^TestRTSPHelperProcess$", "--", source}, path, url.Values{
		"starttimeout": {"10"}, "timeout": {timeout},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := prod.(*rtspProducer)
	t.Cleanup(func() { _ = p.Stop() })
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
	return p, reading
}

// A publisher that completes the handshake but sends no media must time out
// and be reaped before Start returns.
func TestRTSPProducerReadTimeout(t *testing.T) {
	t.Parallel()

	p, _ := startTestRTSPProducer(t, "250ms")
	if got, want := p.Timeout, 250*time.Millisecond; got != want {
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
	select {
	case <-p.process.Done():
	default:
		t.Fatal("process was not reaped before Start returned")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}

// Stop must release both the accepted connection and the child even if
// the producer has never been started.
func TestRTSPProducerStopBeforeStart(t *testing.T) {
	t.Parallel()

	p, _ := startTestRTSPProducer(t, "-1")

	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.process.Done():
	default:
		t.Fatal("process was not reaped before Stop returned")
	}

	// The RTSP socket must be closed independently of the child process.
	_, err := p.Conn.ReadRequest()
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("error = %v, want %v", err, net.ErrClosed)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}

// Stop must interrupt a pending streaming read even with deadlines disabled.
func TestRTSPProducerStop(t *testing.T) {
	t.Parallel()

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

	select {
	case <-p.process.Done():
	default:
		t.Fatal("process was not reaped before Stop returned")
	}

	// Depending on whether Stop or EOF wins the race, Start may return
	// nil or a transport error. It must not remain blocked.
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Start blocked after Stop")
	}

	_, err := p.Conn.ReadRequest()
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
	if len(args) >= 4 && args[len(args)-3] == "stdin" {
		var b [1]byte
		if _, err := io.ReadFull(os.Stdin, b[:]); err != nil || b[0] != 42 {
			t.Fatalf("stdin: %v, %v", b, err)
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

	oldPort := server.Port
	defer func() { server.Port = oldPort }()
	_, server.Port, _ = net.SplitHostPort(ln.Addr().String())

	accepted := make(chan error, 1)
	go func() {
		raw, err := ln.Accept()
		if err == nil {
			conn := rtsp.NewServer(raw)
			err = conn.Accept()
			if err == nil && !offerRTSP(conn) {
				err = errors.New("RTSP connection was not accepted")
			}
			if err != nil {
				_ = conn.Close()
			}
		}
		accepted <- err
	}()

	command := fmt.Sprintf(`"%s" -test.run=^TestRTSPHelperProcess$ stdin -- {output}`, os.Args[0])
	var done <-chan struct{}
	prod, err := Open("test", command, url.Values{"starttimeout": {"5"}}, func(w io.WriteCloser, exited <-chan struct{}) error {
		done = exited
		_, err := w.Write([]byte{42})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()

	if _, ok := prod.(*rtspProducer); !ok {
		t.Fatalf("producer = %T, want RTSP", prod)
	}
	if err = <-accepted; err != nil {
		t.Fatal(err)
	}
	if err = prod.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	default:
		t.Fatal("process not reaped")
	}
}

func TestRTSPInputError(t *testing.T) {
	path := "/test-rtsp-input-error"
	want := errors.New("input attachment failed")
	args := []string{os.Args[0], "-test.run=^TestPipeHelperProcess$", "--", "sleep"}
	var done <-chan struct{}

	prod, err := handleRTSP("test", args, path, nil, func(_ io.WriteCloser, exited <-chan struct{}) error {
		done = exited
		return want
	})
	if prod != nil || !errors.Is(err, want) {
		t.Fatalf("producer = %v, error = %v", prod, err)
	}
	select {
	case <-done:
	default:
		t.Fatal("process not reaped")
	}

	waitersMu.Lock()
	_, ok := waiters[path]
	waitersMu.Unlock()
	if ok {
		t.Fatal("waiter was not removed")
	}
}
