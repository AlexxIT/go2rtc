package exec

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/exec"
)

// A connection exposes media and can be stopped independently of its
// direction. Reading and writing are optional capabilities.
type connection interface {
	GetMedias() []*core.Media
	Stop() error
}

// producer owns the process independently of its media connection. Streams
// moves tracks to the next producer before calling Stop on the old one.
type producer struct {
	connection
	core.Info
	process   *exec.Process
	transport string
}

func wrapProducer(conn connection, info core.Info, process *exec.Process, transport string) core.Producer {
	p := &producer{connection: conn, Info: info, process: process, transport: transport}

	// Do not advertise a backchannel for read-only endpoints.
	if cons, ok := conn.(core.Consumer); ok {
		return &duplexProducer{producer: p, consumer: cons}
	}
	return p
}

func (p *producer) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	if prod, ok := p.connection.(core.Producer); ok {
		return prod.GetTrack(media, codec)
	}

	// A write-only endpoint still acts as a stream source, but has no receiver.
	return nil, core.ErrCantGetTrack
}

func (p *producer) Start() error {
	var err error
	prod, ok := p.connection.(core.Producer)
	if ok && p.transport == "pipe" {
		// A metadata-only pipe has no stdout read loop. Keep the child
		// alive for reverse audio even though stdout has already ended.
		ok = slices.ContainsFunc(prod.GetMedias(), func(media *core.Media) bool {
			return media.Direction == core.DirectionRecvonly
		})
	}
	if ok {
		err = prod.Start()
	} else {
		// Write-only endpoints have no media loop. They live as long as
		// the process, even when no audio is being sent.
		err = p.process.Wait()
	}

	// Reap the process before reconnecting, but preserve the media tracks.
	// Calling connection.Stop here would detach tracks before streams can
	// move them to the replacement producer.
	return finishProcess(p.process, err, p.transport)
}

func (p *producer) Stop() error {
	// Interrupt blocked I/O before stopping media tracks and joining the child.
	_ = p.process.Close()

	err := p.connection.Stop()

	// The media transport may already have been closed during shutdown.
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	return processError(p.process, err, p.transport)
}

// Preserve the original media endpoint metadata in the streams API.
func (p *producer) MarshalJSON() ([]byte, error) {
	return json.Marshal(p.connection)
}

// duplexProducer exposes the Consumer interface only when the endpoint can
// receive media. This includes write-only backchannels.
type duplexProducer struct {
	*producer
	consumer core.Consumer
}

func (p *duplexProducer) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	err := p.consumer.AddTrack(media, codec, track)
	if err != nil && p.transport == "pipe" {
		if stderr := p.process.Stderr(); stderr != "" {
			err = fmt.Errorf("%w\n%s", err, stderr)
		}
	}
	return err
}

// Forward optional track cleanup to protocols with separate backchannel sessions.
func (p *duplexProducer) StopUnusedTracks() {
	if cons, ok := p.consumer.(interface{ StopUnusedTracks() }); ok {
		cons.StopUnusedTracks()
	}
}
