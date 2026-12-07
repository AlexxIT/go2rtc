package exec

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/rtsp"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/stretchr/testify/require"
)

// A publisher that never connects must time out and unregister its waiter.
func TestRTSPStartupTimeout(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	require.NoError(t, err)

	path := "/test-rtsp-timeout"
	started := time.Now()
	prod, err := handleRTSP("exec:test", []string{exe, "-test.run=^TestPipeHelperProcess$", "--", "sleep"}, path, url.Values{"starttimeout": {"1s"}})
	require.Nil(t, prod)
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	require.ErrorContains(t, err, "exec: timeout")
	require.ErrorContains(t, err, "startup stalled")
	require.GreaterOrEqual(t, time.Since(started), time.Second)
	require.Less(t, time.Since(started), 10*time.Second)

	waitersMu.Lock()
	_, ok := waiters[path]
	waitersMu.Unlock()
	require.False(t, ok)
}

// Early process exit must preserve the child's stderr in the returned error.
func TestRTSPStartupExitError(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	require.NoError(t, err)

	// Disabling the startup timeout must still report a process exit.
	prod, err := handleRTSP("exec:test", []string{exe, "-test.run=^TestPipeHelperProcess$", "--", "exit-error"}, "/test-rtsp-exit", url.Values{"starttimeout": {"-1"}})
	require.Nil(t, prod)
	require.ErrorContains(t, err, "exec/rtsp:")
	require.ErrorContains(t, err, "pipe test failure")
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

	require.True(t, offerRTSP(conn))
	require.False(t, offerRTSP(conn))

	// Simulate timeout or process exit after delivery but before receipt.
	require.NoError(t, remote.SetReadDeadline(time.Now().Add(time.Second)))
	removeWaiter(path, waiter)
	_, err := remote.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
	require.False(t, offerRTSP(conn))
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
		require.Equal(t, [2]bool{false, true}, got)
	case <-time.After(time.Second):
		// Free a slot so a regression to a blocking send cannot hang cleanup.
		select {
		case <-full:
		default:
		}
		<-done
		t.Fatal("full waiter blocked RTSP delivery")
	}

	require.Same(t, fullConn, <-full)
	require.Same(t, otherConn, <-other)
	require.False(t, offerRTSP(otherConn))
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
	require.NoError(t, err)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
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
	})
	require.NoError(t, err)
	p := prod.(*rtspProducer)
	t.Cleanup(func() { _ = p.Stop() })
	require.NoError(t, <-accepted)
	return p, reading
}

// A publisher that completes the handshake but sends no media must time out
// and be reaped before Start returns.
func TestRTSPProducerReadTimeout(t *testing.T) {
	t.Parallel()

	p, _ := startTestRTSPProducer(t, "250ms")
	require.Equal(t, 250*time.Millisecond, p.Timeout)

	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- p.Start() }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, os.ErrDeadlineExceeded)
		require.GreaterOrEqual(t, time.Since(started), 250*time.Millisecond)
	case <-time.After(5 * time.Second):
		t.Fatal("RTSP streaming read did not time out")
	}
	select {
	case <-p.process.Done():
	default:
		t.Fatal("process was not reaped before Start returned")
	}
	require.NoError(t, p.Stop())
}

// Stop must release both the accepted connection and the child even if
// the producer has never been started.
func TestRTSPProducerStopBeforeStart(t *testing.T) {
	t.Parallel()

	p, _ := startTestRTSPProducer(t, "-1")

	require.NoError(t, p.Stop())
	select {
	case <-p.process.Done():
	default:
		t.Fatal("process was not reaped before Stop returned")
	}

	// The RTSP socket must be closed independently of the child process.
	_, err := p.Conn.ReadRequest()
	require.ErrorIs(t, err, net.ErrClosed)
	require.NoError(t, p.Stop())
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
		require.NoError(t, err)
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
	require.ErrorIs(t, err, net.ErrClosed)
	require.NoError(t, p.Stop())
}

// A real TCP/RTSP handshake without a dependency on FFmpeg.
func TestRTSPHelperProcess(t *testing.T) {
	args := os.Args
	if len(args) < 3 || args[len(args)-2] != "--" {
		return
	}
	u, err := url.Parse(args[len(args)-1])
	require.NoError(t, err)
	conn, err := net.DialTimeout("tcp", u.Host, 5*time.Second)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	rd := bufio.NewReader(conn)

	sdp := "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=Test\r\nt=0 0\r\n" +
		"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=control:trackID=0\r\n"
	for i, request := range []struct{ method, target, headers, body string }{
		{"ANNOUNCE", u.String(), fmt.Sprintf("Content-Type: application/sdp\r\nContent-Length: %d\r\n", len(sdp)), sdp},
		{"SETUP", u.String() + "/trackID=0", "Transport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n", ""},
		{"RECORD", u.String(), "", ""},
	} {
		_, err = fmt.Fprintf(conn, "%s %s RTSP/1.0\r\nCSeq: %d\r\n%s\r\n%s", request.method, request.target, i+1, request.headers, request.body)
		require.NoError(t, err)
		res, err := tcp.ReadResponse(rd)
		require.NoError(t, err)
		require.Equal(t, 200, res.StatusCode)
	}

	// Send no media data and stay alive until go2rtc terminates the process.
	time.Sleep(time.Minute)
}
