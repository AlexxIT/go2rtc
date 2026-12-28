package exec

import (
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/internal/streams"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/AlexxIT/go2rtc/pkg/format"
	"github.com/AlexxIT/go2rtc/pkg/shell"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

// transcoder is a backchannel that sends the audio it receives (e.g. a
// browser's microphone) through an external encoder, and plays the
// encoder's output to the stream. It lets a microphone talk to cameras that
// take only a codec browsers can't send. Transcoders are named in the config,
// because only the config can name a program:
//
//	transcode:
//	  aac: ffmpeg -f s16le -ar 16000 -ac 1 -i - -c:a aac -f adts -#audio=pcml/16000#output=aac/16000
//
// and used automatically by every stream with a source that takes the output
// codec, when no source takes the microphone's codec (see streams.Player).
//
// The encoder reads audio in the "audio" codec on stdin (G.711 from the
// microphone is converted to PCM if needed) and writes any format that format.Open
// reads, e.g. ADTS, or LOAS for AAC-ELD, to stdout.
type transcoder struct {
	core.Connection
	args  []string
	input *core.Codec
	play  func(core.Producer) error

	mu      sync.Mutex
	process *exec.Process
	stopped bool
}

func newTranscoder(args []string, audio string) (*transcoder, error) {
	input := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	if audio != "" {
		if input = core.ParseCodecString(audio); input == nil {
			return nil, errors.New("exec: unsupported audio format: " + audio)
		}
	}

	codecs := []*core.Codec{input}
	switch input.Name {
	case core.CodecPCM, core.CodecPCML:
		// microphones in G.711 are converted to the encoder's PCM input
		codecs = append(codecs,
			&core.Codec{Name: core.CodecPCMA, ClockRate: 8000},
			&core.Codec{Name: core.CodecPCMU, ClockRate: 8000},
		)
	}

	return &transcoder{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "transcoder",
			Protocol:   "pipe",
			Medias: []*core.Media{
				{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: codecs},
			},
		},
		args:  args,
		input: input,
	}, nil
}

// SetPlay sets where the encoder's output goes: the stream (streams.Player).
func (t *transcoder) SetPlay(play func(core.Producer) error) {
	t.mu.Lock()
	t.play = play
	t.mu.Unlock()
}

func (t *transcoder) GetTrack(*core.Media, *core.Codec) (*core.Receiver, error) {
	return nil, core.ErrCantGetTrack
}

func (t *transcoder) AddTrack(media *core.Media, _ *core.Codec, track *core.Receiver) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		return errors.New("exec: transcoder stopped")
	}
	var p *exec.Process
	write := func(packet *rtp.Packet) {
		_, _ = p.Write(packet.Payload)
	}
	if track.Codec.Name != t.input.Name || track.Codec.ClockRate != t.input.ClockRate {
		dst := *t.input
		dst.PayloadType = core.PayloadTypeRAW
		if dst.Channels == 0 {
			dst.Channels = 1
		}
		write = transcode.Handler(&dst, track.Codec, write)
		if write == nil {
			return errors.New("exec: unsupported microphone format")
		}
	}
	if t.process == nil {
		if len(t.args) == 0 || (allowPaths != nil && !slices.Contains(allowPaths, t.args[0])) {
			return errors.New("exec: unavailable transcoder")
		}
		opt := processOptions(nil)
		opt.Stdin, opt.Stdout = true, true
		p, err := exec.Start(t.args, opt)
		if err != nil {
			return err
		}
		t.process = p
	}
	p = t.process
	sender := core.NewSender(media, track.Codec)
	sender.Handler = write
	sender.HandleRTP(track)
	t.Senders = append(t.Senders, sender)
	return nil
}

func (t *transcoder) Stop() error {
	t.mu.Lock()
	t.stopped = true
	p := t.process
	t.mu.Unlock()
	if p != nil {
		_ = p.Close()
	}
	return t.Connection.Stop()
}

func (t *transcoder) Start() error {
	t.mu.Lock()
	p, play := t.process, t.play
	t.mu.Unlock()
	if p == nil {
		return errors.New("exec: transcoder without tracks")
	}
	defer p.Close()
	if play == nil {
		return errors.New("exec: transcoder without destination")
	}
	prod, err := format.Open(core.NewTimeoutReaderSize(p, ioTimeout(nil), core.BufferSize))
	if err != nil {
		return err
	}
	if err = play(prod); err != nil {
		_ = prod.Stop()
		return err
	}
	return p.Wait()
}

var sourcesMu sync.RWMutex

// transcodeSources returns a transcoder's command and params for the codec
// the stream's source takes.
var transcodeSources = map[string]func(output *core.Codec) string{}

// AddTranscoder registers a transcoder from code, e.g. the ffmpeg module's
// built-in ones. source returns the command and its params (#audio=) for the
// codec the stream's source takes, which matches output.
func AddTranscoder(name string, output *core.Codec, source func(output *core.Codec) string) {
	sourcesMu.Lock()
	transcodeSources[name] = source
	sourcesMu.Unlock()
	streams.AddTranscoder(name, output)
}

// initTranscoders registers the transcoders named in the config. They are
// tried before built-in ones.
func initTranscoders() {
	var cfg struct {
		Mod map[string]string `yaml:"transcode"`
	}
	app.LoadConfig(&cfg)

	for name, source := range cfg.Mod {
		_, rawQuery, _ := strings.Cut(source, "#")
		output := core.ParseCodecString(streams.ParseQuery(rawQuery).Get("output"))
		if output == nil {
			log.Warn().Str("transcoder", name).Msg("[exec] transcoder needs #output=<codec>")
			continue
		}
		AddTranscoder(name, output, func(*core.Codec) string { return source })
	}

	// Sources can only name a registered transcoder, so the API may add them
	streams.HandleFunc("transcode", transcodeHandle)
}

func transcodeHandle(rawURL string) (core.Producer, error) {
	name, rawQuery, _ := strings.Cut(rawURL[len("transcode:"):], "#")
	sourcesMu.RLock()
	source, ok := transcodeSources[name]
	sourcesMu.RUnlock()
	if !ok {
		return nil, errors.New("exec: unknown transcoder: " + name)
	}

	output := core.ParseCodecString(streams.ParseQuery(rawQuery).Get("output"))
	if output == nil {
		return nil, errors.New("exec: transcoder without output: " + rawURL)
	}

	cmdline, rawQuery, _ := strings.Cut(source(output), "#")
	return newTranscoder(shell.QuoteSplit(cmdline), streams.ParseQuery(rawQuery).Get("audio"))
}
