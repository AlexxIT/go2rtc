package streams

import (
	"sync"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

type connectionTestProducer struct{ core.Connection }

func (p *connectionTestProducer) Start() error { return nil }

func TestProducerConnections(t *testing.T) {
	want := &connectionTestProducer{}
	stream := &Stream{producers: []*Producer{{}, {conn: want}}}
	connections := stream.ProducerConnections()
	if len(connections) != 1 || connections[0] != want {
		t.Fatalf("connections = %#v", connections)
	}
}

func TestProducerConnectionsConcurrentSwap(t *testing.T) {
	connection := &connectionTestProducer{}
	producer := &Producer{conn: connection}
	stream := &Stream{producers: []*Producer{producer}}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			producer.mu.Lock()
			if i%2 == 0 {
				producer.conn = nil
			} else {
				producer.conn = connection
			}
			producer.mu.Unlock()
		}
	}()
	for i := 0; i < 1000; i++ {
		_ = stream.ProducerConnections()
	}
	wg.Wait()
}
