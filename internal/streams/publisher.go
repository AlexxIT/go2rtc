package streams

import (
	"errors"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// Publisher reserves a local URL for a single incoming producer. Receiving
// from Ready transfers ownership. Close cancels the reservation and releases
// any unclaimed producer; it does not stop a producer already received.
// Ready is closed after delivery or cancellation.
// Close can be called more than once. The caller should defer it as soon as
// a reservation is created, including when launching the publisher fails.
type Publisher struct {
	URL   string
	Ready <-chan core.Producer
	Close func()
}

// PublisherHandler reserves a URL for an incoming producer.
type PublisherHandler func() (*Publisher, error)

// Like source handlers, publisher handlers are registered during module init.
var publisherHandlers = map[string]PublisherHandler{}

// HandlePublisherFunc registers a local publishing protocol during module init.
func HandlePublisherFunc(scheme string, handler PublisherHandler) {
	publisherHandlers[scheme] = handler
}

// NewPublisher reserves an incoming producer using a registered protocol.
func NewPublisher(scheme string) (*Publisher, error) {
	if handler := publisherHandlers[scheme]; handler != nil {
		return handler()
	}
	return nil, errors.New("streams: " + scheme + " module disabled")
}
