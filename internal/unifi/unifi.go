package unifi

import (
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/unifi"
)

func Init() {
	streams.HandleFunc("unifi", func(source string) (core.Producer, error) {
		return unifi.Dial(source)
	})
}
