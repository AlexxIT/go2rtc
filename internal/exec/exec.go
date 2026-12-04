package exec

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/internal/rtsp"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/AlexxIT/go2rtc/pkg/shell"
	"github.com/rs/zerolog"
)

func Init() {
	var cfg struct {
		Mod struct {
			AllowPaths []string `yaml:"allow_paths"`
		} `yaml:"exec"`
	}

	app.LoadConfig(&cfg)

	allowPaths = cfg.Mod.AllowPaths

	// Claim RTSP publishers launched by exec after their handshake completes.
	rtsp.HandleFunc(offerRTSP)

	streams.HandleFunc("exec", execHandle)
	streams.MarkInsecure("exec")

	log = app.GetLogger("exec")
}

var allowPaths []string

func execHandle(rawURL string) (core.Producer, error) {
	rawURL, rawQuery, _ := strings.Cut(rawURL, "#")
	query := streams.ParseQuery(rawQuery)

	// Preserve a stable source URL for diagnostics, without the per-launch path.
	source := rawURL

	var path string

	// The output placeholder selects RTSP; otherwise media travels over pipes.
	if i := strings.Index(rawURL, "{output}"); i > 0 {
		if rtsp.Port == "" {
			return nil, errors.New("exec: rtsp module disabled")
		}

		// Each launch needs its own path, including retries of the same command.
		path = "/" + core.RandString(32, 16)
		rawURL = rawURL[:i] + "rtsp://127.0.0.1:" + rtsp.Port + path + rawURL[i+8:]
	}

	args := shell.QuoteSplit(rawURL[5:]) // remove `exec:`
	if len(args) == 0 || args[0] == "" {
		return nil, errors.New("exec: empty command")
	}
	if allowPaths != nil && !slices.Contains(allowPaths, args[0]) {
		return nil, errors.New("exec: bin not in allow_paths: " + args[0])
	}

	// Both producer transports use the new process manager.
	if query.Get("backchannel") != "1" {
		if path != "" {
			return handleRTSP(source, args, path, query)
		}
		return handlePipe(source, args, query)
	}

	// Backchannel still uses the legacy process manager.
	cmd := shell.NewCommand(rawURL[5:])
	cmd.Stderr = &logWriter{
		buf:   make([]byte, 512),
		debug: log.Debug().Enabled(),
	}

	if s := query.Get("killsignal"); s != "" {
		sig := syscall.Signal(core.Atoi(s))
		// Use the shell package to preserve group signaling on Linux.
		cmd.SetKillSignal(sig)
		// Wrap the configured callback for logging without replacing its
		// platform-specific cancellation behavior.
		cancel := cmd.Cancel
		cmd.Cancel = func() error {
			log.Debug().Msgf("[exec] kill with signal=%d", sig)
			return cancel()
		}
	}

	if s := query.Get("killtimeout"); s != "" {
		// Override both os/exec cleanup timing and the Linux group grace period.
		cmd.WaitDelay = time.Duration(core.Atoi(s)) * time.Second
	}

	return pcm.NewBackchannel(cmd, query.Get("audio"))
}

// processOptions enables termination for go2rtc sources. Unlike pkg/exec,
// an exec source must stop its process by default to allow reconnection.
func processOptions(query url.Values) exec.Options {
	opt := exec.Options{KillSignal: os.Kill}
	if sig := core.Atoi(query.Get("killsignal")); sig > 0 {
		opt.KillSignal = syscall.Signal(sig)
	}

	// Zero selects the default grace period, while a negative value
	// disables escalation. pkg/exec itself has no implicit grace period.
	d, _ := ParseDuration(query.Get("killtimeout"))
	if d == 0 {
		d = 5 * time.Second
	}
	opt.KillTimeout = d

	return opt
}

// startTimeout bounds format probing or the wait for an RTSP connection.
// Missing, zero or invalid values select the default; negative disables it.
func startTimeout(query url.Values) time.Duration {
	timeout, _ := ParseDuration(query.Get("starttimeout"))
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	return timeout
}

// ioTimeout controls streaming reads after startup, with the same value
// semantics as startTimeout. It does not change RTSP handshake deadlines.
func ioTimeout(query url.Values) time.Duration {
	timeout, _ := ParseDuration(query.Get("timeout"))
	if timeout == 0 {
		timeout = core.ConnDeadline
	}
	return timeout
}

// finishProcess stops and reaps the process before returning to streams. EOF
// alone does not mean the child has exited; it may have only closed its output.
func finishProcess(process *exec.Process, err error, transport string) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		// Give a normally exiting child a short chance to publish its exit
		// status and final stderr before requesting termination.
		select {
		case <-process.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}

	// Close requests termination; Wait joins the process and drains stderr.
	// An explicitly disabled escalation timeout may allow Wait to block.
	_ = process.Close()
	waitErr := process.Wait()

	if waitErr != nil && !errors.Is(err, waitErr) {
		err = errors.Join(err, waitErr)
	}
	if err == nil {
		return nil
	}

	// Include the final diagnostics without losing errors.Is/As support.
	if stderr := strings.TrimSpace(process.Stderr()); stderr != "" {
		return fmt.Errorf("exec/%s: %w\n%s", transport, err, stderr)
	}
	return fmt.Errorf("exec/%s: %w", transport, err)
}

var log zerolog.Logger

// logWriter forwards stderr at debug level and optionally retains a prefix
// for the legacy backchannel. pkg/exec keeps its own stderr tail.
type logWriter struct {
	buf   []byte
	debug bool
	n     int
}

func (l *logWriter) String() string {
	if l.n == len(l.buf) {
		return string(l.buf) + "..."
	}
	return string(l.buf[:l.n])
}

func (l *logWriter) Write(p []byte) (n int, err error) {
	if l.n < cap(l.buf) {
		l.n += copy(l.buf[l.n:], p)
	}
	n = len(p)
	if l.debug {
		if p = trimSpace(p); p != nil {
			log.Debug().Msgf("[exec] %s", p)
		}
	}
	return
}

func trimSpace(b []byte) []byte {
	start := 0
	stop := len(b)
	for ; start < stop; start++ {
		if b[start] >= ' ' {
			break // trim all ASCII before 0x20
		}
	}
	for ; ; stop-- {
		if stop == start {
			return nil // skip empty output
		}
		if b[stop-1] > ' ' {
			break // trim all ASCII before 0x21
		}
	}
	return b[start:stop]
}

func setRemoteInfo(info core.Info, source string, args []string) {
	info.SetSource(source)

	if i := core.Index(args, "-i"); i > 0 && i < len(args)-1 {
		rawURL := args[i+1]
		if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
			info.SetRemoteAddr(u.Host)
			info.SetURL(rawURL)
		}
	}
}

// ParseDuration accepts legacy integer seconds and Go duration strings.
// Callers decide the default and the meaning of negative values.
func ParseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, errors.New("invalid duration")
	}
	if i, err := strconv.Atoi(s); err == nil {
		return time.Duration(i) * time.Second, nil
	}
	return time.ParseDuration(s)
}
