package streams

import (
	"encoding/json"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

type Stream struct {
	producers []*Producer
	consumers []core.Consumer
	mu        sync.Mutex
	pending   atomic.Int32
}

func NewStream(source any) *Stream {
	switch source := source.(type) {
	case string:
		return &Stream{
			producers: []*Producer{NewProducer(source)},
		}
	case []string:
		s := new(Stream)
		for _, str := range source {
			s.producers = append(s.producers, NewProducer(str))
		}
		return s
	case []any:
		s := new(Stream)
		for _, src := range source {
			str, ok := src.(string)
			if !ok {
				log.Error().Msgf("[stream] NewStream: Expected string, got %v", src)
				continue
			}
			s.producers = append(s.producers, NewProducer(str))
		}
		return s
	case map[string]any:
		return NewStream(source["url"])
	case nil:
		return new(Stream)
	default:
		panic(core.Caller())
	}
}

// getProducers returns a stable slice without holding the stream lock during
// producer operations, which may themselves acquire locks or perform I/O.
func (s *Stream) getProducers() []*Producer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.producers)
}

func (s *Stream) snapshot() ([]*Producer, []core.Consumer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.producers), slices.Clone(s.consumers)
}

func (s *Stream) Sources() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sources := make([]string, 0, len(s.producers))
	for _, prod := range s.producers {
		sources = append(sources, prod.source())
	}
	return sources
}

func (s *Stream) SetSource(source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, prod := range s.producers {
		prod.SetSource(source)
	}
}

func (s *Stream) RemoveConsumer(cons core.Consumer) {
	_ = cons.Stop()

	s.mu.Lock()
	for i, consumer := range s.consumers {
		if consumer == cons {
			s.consumers = append(s.consumers[:i], s.consumers[i+1:]...)
			break
		}
	}
	s.mu.Unlock()

	s.stopProducers()
}

func (s *Stream) AddProducer(prod core.Producer) {
	producer := &Producer{conn: prod, state: stateExternal, url: "external"}
	s.mu.Lock()
	s.producers = append(s.producers, producer)
	s.mu.Unlock()
}

func (s *Stream) RemoveProducer(prod core.Producer) {
	s.mu.Lock()
	for i, producer := range s.producers {
		if producer.connection() == prod {
			s.producers = append(s.producers[:i], s.producers[i+1:]...)
			break
		}
	}
	s.mu.Unlock()
}

// StopConnection stops consumer or external/internal producer by connection ID.
// Producers from config are skipped, because other consumers depend on them.
func (s *Stream) StopConnection(id uint32) bool {
	var cons core.Consumer
	var prod core.Producer

	s.mu.Lock()
	for _, consumer := range s.consumers {
		if connID(consumer) == id {
			cons = consumer
			break
		}
	}
	if cons == nil {
		for _, producer := range s.producers {
			if producer.state != stateExternal && producer.state != stateInternal {
				continue
			}
			if producer.conn != nil && connID(producer.conn) == id {
				prod = producer.conn
				break
			}
		}
	}
	s.mu.Unlock()

	switch {
	case cons != nil:
		s.RemoveConsumer(cons)
	case prod != nil:
		_ = prod.Stop()
		s.RemoveProducer(prod)
	default:
		return false
	}
	return true
}

func connID(v any) uint32 {
	if c, err := marshalConn(v); err == nil {
		return c.ID
	}
	return 0
}

func (s *Stream) stopProducers() {
	if s.pending.Load() > 0 {
		log.Trace().Msg("[streams] skip stop pending producer")
		return
	}

	// Never hold the stream lock while waiting for a producer lock. A
	// producer may be attaching its own input consumer during Dial.
	for _, producer := range s.getProducers() {
		producer.mu.Lock()
		if s.pending.Load() == 0 {
			producer.stopUnusedLocked()
		}
		producer.mu.Unlock()
	}
}

func (s *Stream) MarshalJSON() ([]byte, error) {
	producers, consumers := s.snapshot()
	var info = struct {
		Producers []*Producer     `json:"producers"`
		Consumers []core.Consumer `json:"consumers"`
	}{
		Producers: producers,
		Consumers: consumers,
	}
	return json.Marshal(info)
}
