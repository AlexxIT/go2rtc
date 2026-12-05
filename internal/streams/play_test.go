package streams

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInternalProducerRemovedAfterStopProducers(t *testing.T) {
	stream := NewStream("x://config")
	external := &testProducer{}
	stream.AddProducer(external)

	// Play adds the source as an internal producer and removes it by its conn
	// once the source finishes.
	src := &testProducer{}
	stream.AddInternalProducer(src)
	require.Len(t, stream.producers, 3)

	// Any consumer added to or removed from the stream stops producers that
	// nothing reads, which includes the internal one while it still plays.
	stream.stopProducers()

	stream.RemoveProducer(src)
	require.Len(t, stream.producers, 2)
	require.Equal(t, "x://config", stream.producers[0].url)
	require.Equal(t, external, stream.producers[1].conn)
}
