package homekit

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

// The consumer's conn is the controller's HAP session. Ending one video
// session must not close it: the controller keeps using it for requests,
// starting with the response to the request that ended the session.
func TestConsumerStopKeepsControllerConn(t *testing.T) {
	accessory, controller := net.Pipe()
	t.Cleanup(func() {
		_ = accessory.Close()
		_ = controller.Close()
	})

	consumer := NewConsumer(accessory, nil)
	require.NoError(t, consumer.Stop())

	go func() {
		b := make([]byte, 4)
		_, _ = controller.Read(b)
	}()

	_, err := accessory.Write([]byte("ping"))
	require.NoError(t, err)
}
