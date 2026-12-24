package exec

import (
	"errors"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/AlexxIT/go2rtc/pkg/format"
	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/AlexxIT/go2rtc/pkg/shell"
	"github.com/AlexxIT/go2rtc/pkg/wav"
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

	// Adding this to `exec` because the backchannel depends on it anyway.
	format.Register(nut.Signature, func(rd core.PeekReader) (core.Producer, error) {
		return nut.Open(rd)
	})
	format.Register(wav.FourCC, func(rd core.PeekReader) (core.Producer, error) {
		return wav.Open(rd)
	})

	streams.HandleFunc("exec", func(rawURL string) (core.Producer, error) {
		rawURL, rawQuery, _ := strings.Cut(rawURL, "#")
		return Open(rawURL, rawURL[5:], streams.ParseQuery(rawQuery), nil)
	})
	streams.HandleOutputFunc("nut", outputNUT)
	streams.HandleOutputFunc("wav", outputWAV)
	streams.MarkInsecure("exec")

	log = app.GetLogger("exec")
}

var allowPaths []string
var log zerolog.Logger

// Input attaches stdin before the output is opened. The returned cleanup
// is called asynchronously after the process exits, even on startup failure.
// Closing the supplied writer sends EOF to stdin without stopping the child.
// Return nil cleanup if there are no attached resources to release.
type Input func(io.WriteCloser) (func(), error)

type backchannelProducer interface {
	WithBackchannel(io.WriteCloser, string) (core.Producer, error)
}

// Open starts an external media source with optional input from a stream.
// The input callback and the output transport are independent: a child can
// receive media over stdin and publish it over stdout or a local server.
func Open(source, command string, query url.Values, input Input) (_ core.Producer, err error) {
	transport := "pipe"
	var process *exec.Process

	// On failure, reap the child after releasing any reserved endpoint.
	defer func() {
		if err != nil && process != nil {
			err = finishStartup(process, err, transport)
			log.Error().Err(err).Str("source", source).Send()
		}
	}()

	var open func(*exec.Process) (connection, error)
	var deadline time.Time

	opt := processOptions(query)
	opt.Stdin = input != nil

	isRTSP := strings.Contains(command, "{output}")
	timeout := ioTimeout(query)

	// Select the pipes and media endpoint before starting the process.
	// The actual process launch is shared by all three cases.
	switch {
	case query.Get("backchannel") == "1":
		// Legacy audio sinks use stdin exclusively and announce no stdout media.
		if opt.Stdin {
			return nil, errors.New("exec: backchannel owns stdin")
		}
		if isRTSP {
			return nil, errors.New("exec: backchannel cannot publish RTSP")
		}

		// Validate the backchannel before launch and bind its writer afterwards.
		writer := core.NewTimeoutWriter(nil, timeout)
		backchannel, err := prepareBackchannel(query, writer)
		if err != nil {
			return nil, err
		}

		opt.Stdin = true
		open = func(p *exec.Process) (connection, error) {
			// Unlike pipeInput, closing this writer stops the child.
			// Otherwise a write-only source could wait forever after a write error.
			writer.DeadlineWriter = p
			return backchannel, nil
		}

	case isRTSP:
		// The legacy placeholder selects a local RTSP publisher. Reserve
		// its URL before launch so even an immediate connection can be accepted.
		publisher, err := streams.NewPublisher("rtsp")
		if err != nil {
			return nil, err
		}

		// Release the reservation on every return, not the claimed connection.
		defer publisher.Close()

		command = strings.Replace(command, "{output}", publisher.URL, 1)
		transport = "rtsp"
		open = func(p *exec.Process) (connection, error) {
			return waitPublisher(p, publisher.Ready, deadline)
		}

	default:
		// Reserve stdin before launch: a pipe cannot be added once the child
		// is running. An explicit input always needs it; otherwise reserve it
		// for reverse audio discovery unless backchannel=0 is set.
		opt.Stdin = input != nil || query.Get("backchannel") != "0"
		opt.Stdout = true
		open = func(p *exec.Process) (connection, error) {
			// Use a single buffered reader for probing and subsequent media reads.
			// All startup reads share one absolute deadline, including metadata.
			// Keep the per-read timeout disabled until discovery is complete.
			rd := core.NewTimeoutReaderSize(p, 0, core.BufferSize)
			if err := rd.SetReadDeadline(deadline); err != nil {
				return nil, err
			}

			// Detect the media format and read its headers without consuming
			// any buffered media packets needed by the producer.
			prod, err := format.Open(rd)
			if err != nil {
				return nil, err
			}

			// Input has already attached its writer before this callback runs.
			// Never discover or close a reverse channel on an occupied stdin.
			if input == nil && opt.Stdin {
				// Only formats supporting backchannels need to inspect their
				// metadata. They may return a producer with an audio sink.
				if bc, ok := prod.(backchannelProducer); ok {
					// A duplex source may keep streaming even if its speaker
					// fails. Close only stdin on write errors in that case.
					// A speaker-only source must stop the child on failure.
					var writer core.DeadlineWriter = p
					if len(prod.GetMedias()) != 0 {
						writer = pipeInput{p}
					}
					// The parent selects the reverse audio format.
					audio := query.Get("audio")
					if audio == "" {
						audio = "PCML/16000"
					}
					prod, err = bc.WithBackchannel(core.NewTimeoutWriter(writer, timeout), audio)
					if err != nil {
						return nil, err
					}
				}

				// Without a reverse channel, close only stdin. The child sees
				// EOF while stdout remains available for streaming.
				if _, ok := prod.(core.Consumer); !ok {
					_ = p.CloseStdin()
				}
			}

			// A metadata-only producer needs a reverse transport to be usable.
			if len(prod.GetMedias()) == 0 {
				return nil, errors.New("exec: no media")
			}

			// Discovery is complete. Clear the absolute startup deadline even
			// if the streaming timeout is disabled, then allow each transport
			// read to use a fresh deadline. Buffered reads need no new deadline.
			_ = rd.SetReadDeadline(time.Time{})
			rd.Timeout = timeout
			return prod, nil
		}
	}

	// Validate the final executable name after substituting placeholders.
	args := shell.QuoteSplit(command)
	if len(args) == 0 || args[0] == "" {
		return nil, errors.New("exec: empty command")
	}
	if allowPaths != nil && !slices.Contains(allowPaths, args[0]) {
		return nil, errors.New("exec: bin not in allow_paths: " + args[0])
	}

	log.Debug().Strs("args", args).Msg("[exec] run " + transport)
	started := time.Now()
	if timeout := startTimeout(query); timeout > 0 {
		deadline = started.Add(timeout)
	}

	process, err = exec.Start(args, opt)
	if err != nil {
		log.Error().Err(err).Str("source", source).Send()
		return nil, err
	}
	// The producer may still be probing its output when shutdown begins.
	// Closing here sends the configured signal and interrupts pending pipe I/O.
	unregisterStop := streams.OnShutdown(func() { _ = process.Close() })
	defer unregisterStop()

	// A transcoder may need input before it can announce its output tracks.
	if input != nil {
		cleanup, err := input(core.NewTimeoutWriter(pipeInput{process}, timeout))
		if cleanup != nil {
			// Schedule cleanup even if input returned an error after attaching tracks.
			// Cleanup may need producer locks held by the caller of Open.
			go func() {
				<-process.Done()
				cleanup()
			}()
		}
		if err != nil {
			return nil, err
		}
	}

	// Input and output share the startup budget. Input itself is synchronous.
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return nil, os.ErrDeadlineExceeded
	}

	// Discover the output media only after the input has been attached.
	conn, err := open(process)
	if err != nil {
		return nil, err
	}

	if !deadline.IsZero() && !time.Now().Before(deadline) {
		_ = process.Close()
		_ = conn.Stop()
		return nil, os.ErrDeadlineExceeded
	}

	// Configure streaming deadlines after opening the media endpoint.
	if p, ok := conn.(interface{ SetTimeout(time.Duration) }); ok {
		p.SetTimeout(timeout)
	}

	info, ok := conn.(core.Info)
	if !ok {
		_ = process.Close()
		_ = conn.Stop()
		return nil, errors.New("exec: missing producer info")
	}
	if opt.Stdout {
		info.SetProtocol("pipe")
	}
	setRemoteInfo(info, source, args)

	log.Debug().Stringer("launch", time.Since(started)).Msg("[exec] run " + transport)

	// Transfer ownership of the process and media endpoint to streams.
	return wrapProducer(conn, info, process, transport), nil
}

func setRemoteInfo(info core.Info, source string, args []string) {
	info.SetSource(source)

	// For FFmpeg-style commands, expose the actual remote input URL rather
	// than the local pipe or publisher address when one is available.
	if i := slices.Index(args, "-i"); i > 0 && i < len(args)-1 {
		rawURL := args[i+1]
		if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
			info.SetRemoteAddr(u.Host)
			info.SetURL(rawURL)
		}
	}
}
