package exec

import (
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/internal/streams"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/AlexxIT/go2rtc/pkg/shell"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

// A configured encoder receives microphone audio on stdin. The stream
// owns the process and plays its NUT output through the camera backchannel.
type transcoder struct {
	core.Connection
	args   []string
	input  *core.Codec
	output *core.Codec
	stream *streams.Stream

	mu      sync.Mutex
	process *exec.Process
	stopped bool
}

func newTranscoder(args []string, audio string, stream *streams.Stream, output *core.Codec) (*transcoder, error) {
	input := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	if audio != "" {
		if input = core.ParseCodecString(audio); input == nil {
			return nil, errors.New("exec: unsupported audio format: " + audio)
		}
	}

	codecs := []*core.Codec{input}
	switch input.Name {
	case core.CodecPCM, core.CodecPCML:
		// G.722 has an 8 kHz RTP clock and decodes to 16 kHz PCM.
		codecs = append(codecs, &core.Codec{Name: core.CodecG722, ClockRate: 8000, Channels: 1})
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
		args:   args,
		input:  input,
		output: output,
		stream: stream,
	}, nil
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
	p := t.process
	t.mu.Unlock()
	if p == nil {
		return errors.New("exec: transcoder without tracks")
	}
	defer p.Close()
	prod, err := openAudio(core.NewTimeoutReaderSize(p, ioTimeout(nil), core.BufferSize), t.output)
	if err != nil {
		return err
	}
	if err = t.stream.Play(prod); err != nil {
		_ = prod.Stop()
		return err
	}
	return p.Wait()
}

// openAudio only adapts the private encoder output. Ordinary NUT readers
// keep MPEG4-GENERIC for both AAC profiles.
func openAudio(r io.Reader, output *core.Codec) (*nut.Producer, error) {
	prod, err := nut.Open(r)
	if err != nil {
		return nil, err
	}
	medias := prod.GetMedias()
	if len(medias) != 1 || medias[0].Kind != core.KindAudio {
		return nil, errors.New("exec: expected one NUT audio stream")
	}
	codec := medias[0].Codecs[0]
	if codec.Name == core.CodecAAC {
		config, err := hex.DecodeString(core.Between(codec.FmtpLine, "config=", ";"))
		if err != nil {
			return nil, err
		}
		if typ, _, _, _ := aac.DecodeConfig(config); typ == aac.TypeAACELD {
			// NUT validates the indexed sample rate. The next bit after the
			// escaped object type, rate index and channel count selects 480 samples.
			if len(config) < 3 || config[2]&0x10 == 0 {
				return nil, errors.New("exec: expected 480-sample AAC-ELD frames")
			}
			// NUT receivers identify their track by codec pointer.
			codec.Name = core.CodecELD
		}
	}
	if !codec.Match(output) {
		return nil, errors.New("exec: unexpected encoder output: " + codec.String())
	}
	return prod, nil
}

func initTranscoders() {
	var cfg struct {
		Mod map[string]string `yaml:"transcode"`
	}
	app.LoadConfig(&cfg)
	for _, name := range slices.Sorted(maps.Keys(cfg.Mod)) {
		if err := registerTranscoder(name, cfg.Mod[name]); err != nil {
			log.Warn().Err(err).Str("transcoder", name).Msg("[exec] invalid transcoder")
		}
	}
}

func registerTranscoder(name, source string) error {
	cmdline, rawQuery, _ := strings.Cut(source, "#")
	query := streams.ParseQuery(rawQuery)
	output := core.ParseCodecString(query.Get("output"))
	if output == nil {
		return errors.New("exec: missing or unsupported #output codec")
	}
	args, audio := shell.QuoteSplit(cmdline), query.Get("audio")
	streams.AddTranscoder(name, output, func(stream *streams.Stream, codec *core.Codec) (core.Producer, error) {
		return newTranscoder(args, audio, stream, codec)
	})
	return nil
}
