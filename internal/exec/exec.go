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
	streams.HandleOutputFunc("nut", outputNUT)
	streams.MarkInsecure("exec")

	log = app.GetLogger("exec")
}

var allowPaths []string

func execHandle(rawURL string) (core.Producer, error) {
	rawURL, rawQuery, _ := strings.Cut(rawURL, "#")
	return Open(rawURL, rawURL[5:], streams.ParseQuery(rawQuery), nil)
}

// Input attaches stdin before the output is opened. The callback owns its
// media tracks and releases them when the process exits.
type Input func(io.WriteCloser, <-chan struct{}) error

// Open starts a producer with optional stdin and either stdout or RTSP output.
func Open(source, command string, query url.Values, input Input) (core.Producer, error) {
	var path string

	// The output placeholder selects RTSP; otherwise media travels over pipes.
	if i := strings.Index(command, "{output}"); i >= 0 {
		if rtsp.Port == "" {
			return nil, errors.New("exec: rtsp module disabled")
		}

		// Each launch needs its own path, including retries of the same command.
		path = "/" + core.RandString(32, 16)
		command = command[:i] + "rtsp://127.0.0.1:" + rtsp.Port + path + command[i+8:]
	}

	args := shell.QuoteSplit(command)
	if len(args) == 0 || args[0] == "" {
		return nil, errors.New("exec: empty command")
	}
	if allowPaths != nil && !slices.Contains(allowPaths, args[0]) {
		return nil, errors.New("exec: bin not in allow_paths: " + args[0])
	}

	if query.Get("backchannel") == "1" {
		if input != nil {
			return nil, errors.New("exec: backchannel owns stdin")
		}
		return handleBackchannel(source, args, query)
	}
	if path != "" {
		return handleRTSP(source, args, path, query, input)
	}
	return handlePipe(source, args, query, input)
}

func startProcess(args []string, query url.Values, transport string, input Input) (*exec.Process, error) {
	opt := processOptions(query)
	opt.Stdin = input != nil || transport == "pipe"
	opt.Stdout = transport == "pipe"

	process, err := exec.Start(args, opt)
	if err != nil {
		return nil, err
	}

	// The child may need input before it can open its output.
	if input != nil {
		if err = input(core.NewTimeoutWriter(pipeInput{process}, ioTimeout(query)), process.Done()); err != nil {
			return nil, finishStartup(process, err, transport)
		}
	}
	return process, nil
}

// Closing stdin must not close the process or discard unread stdout.
type pipeInput struct {
	*exec.Process
}

func (p pipeInput) Close() error {
	return p.CloseStdin()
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

	if log.Trace().Enabled() {
		opt.Stderr = &logWriter{}
	}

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

// ioTimeout controls streaming reads and writes, with the same value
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

// finishStartup retains the legacy timeout prefix, cause and final stderr.
func finishStartup(process *exec.Process, err error, transport string) error {
	err = finishProcess(process, err, transport)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("exec: timeout: %w", err)
	}
	return err
}

var log zerolog.Logger

// logWriter forwards stderr at trace level. pkg/exec keeps its own stderr tail.
type logWriter struct{}

func (l *logWriter) Write(p []byte) (int, error) {
	if b := trimSpace(p); b != nil {
		log.Trace().Msgf("[exec] %s", b)
	}
	return len(p), nil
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

	if i := slices.Index(args, "-i"); i > 0 && i < len(args)-1 {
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
