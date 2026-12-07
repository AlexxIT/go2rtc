package webrtc

import (
	"errors"
	"testing"
)

func TestOfferWithoutMedia(t *testing.T) {
	const offer = "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n"

	for _, tt := range []struct {
		name string
		set  func(*Conn, string) error
	}{
		{"offer", (*Conn).SetOffer},
		{"reoffer", func(c *Conn, offer string) error {
			_, err := c.SetReOffer(offer)
			return err
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &Conn{offer: "previous offer"}
			if err := tt.set(c, offer); !errors.Is(err, errNoMediaDescriptions) {
				t.Fatalf("expected no media descriptions error, got %v", err)
			}
			if c.offer != "previous offer" {
				t.Fatal("invalid offer changed connection state")
			}
		})
	}
}
