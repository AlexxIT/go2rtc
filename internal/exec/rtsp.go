package exec

import (
	"errors"
	"net"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/AlexxIT/go2rtc/pkg/rtsp"
)

// Each pending launch owns a one-element channel indexed by its unique path.
// The mutex protects registration, delivery and removal, not process I/O.
var (
	waiters   = make(map[string]chan *rtsp.Conn)
	waitersMu sync.Mutex
)

// offerRTSP is called after the server completes the RTSP handshake.
// Returning true transfers ownership of the connection to the exec source.
func offerRTSP(conn *rtsp.Conn) bool {
	waitersMu.Lock()
	defer waitersMu.Unlock()

	path := conn.URL.Path
	waiter := waiters[path]
	if waiter == nil {
		return false
	}

	// Keep delivery and removal atomic with respect to removeWaiter.
	// Never block under the shared lock, even if a waiter cannot accept data.
	select {
	case waiter <- conn:
		delete(waiters, path) // accept only one connection per launch
		return true
	default:
		return false
	}
}

// removeWaiter prevents further delivery before draining the channel.
// Closing a connection is done outside the lock so other launches can proceed.
func removeWaiter(path string, waiter chan *rtsp.Conn) {
	waitersMu.Lock()
	delete(waiters, path)
	waitersMu.Unlock()

	// A connection may have arrived just as the process exited or timed out.
	// Close it if ownership was not transferred to a producer.
	select {
	case conn := <-waiter:
		_ = conn.Close()
	default:
	}
}

// handleRTSP launches an external RTSP publisher and waits for its connection.
// The media travels over RTSP, so neither stdin nor stdout pipes are needed.
func handleRTSP(source string, args []string, path string, query url.Values) (core.Producer, error) {
	opt := processOptions(query)
	if log.Debug().Enabled() {
		opt.Stderr = &logWriter{debug: true}
	}

	// Register before starting the process: it may connect immediately.
	waiter := make(chan *rtsp.Conn, 1)
	waitersMu.Lock()
	waiters[path] = waiter
	waitersMu.Unlock()

	log.Debug().Strs("args", args).Msg("[exec] run rtsp")
	started := time.Now()

	process, err := exec.Start(args, opt)
	if err != nil {
		removeWaiter(path, waiter)
		log.Error().Err(err).Str("source", source).Send()
		return nil, err
	}

	conn, err := waitRTSP(process, waiter, startTimeout(query))
	// On success the channel is empty and conn belongs to the producer.
	// On failure removeWaiter closes any connection delivered concurrently.
	removeWaiter(path, waiter)
	if err != nil {
		err = finishProcess(process, err, "rtsp")
		log.Error().Err(err).Str("source", source).Send()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, errors.New("exec: timeout")
		}
		return nil, err
	}

	// The startup timer no longer applies. Handle manages streaming deadlines.
	conn.Timeout = ioTimeout(query)

	setRemoteInfo(conn, source, args)
	log.Debug().Stringer("launch", time.Since(started)).Msg("[exec] run rtsp")

	return &rtspProducer{Conn: conn, process: process}, nil
}

func waitRTSP(process *exec.Process, waiter chan *rtsp.Conn, timeout time.Duration) (*rtsp.Conn, error) {
	// A nil channel disables only the timeout case, not process exit detection.
	var deadline <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		deadline = timer.C
	}

	select {
	case <-deadline:
		return nil, os.ErrDeadlineExceeded
	case <-process.Done():
		if err := process.Wait(); err != nil {
			return nil, err
		}
		return nil, errors.New("process exited before RTSP connection")
	case conn := <-waiter:
		return conn, nil
	}
}

// rtspProducer owns both the accepted RTSP connection and its process.
// Keeping the embedded Conn preserves tracks, metadata and JSON output.
type rtspProducer struct {
	*rtsp.Conn
	process *exec.Process
}

func (p *rtspProducer) Start() error {
	// Stop and reap the process while preserving tracks for reconnection.
	return finishProcess(p.process, p.Conn.Start(), "rtsp")
}

func (p *rtspProducer) Stop() error {
	// Stop may race with Start returning. Process.Close and Wait are repeatable.
	_ = p.process.Close()

	err := p.Conn.Stop()
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	return errors.Join(err, p.process.Wait())
}
