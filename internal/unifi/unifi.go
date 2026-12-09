package unifi

import (
	"net/url"
	"strings"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/creds"
	"github.com/AlexxIT/go2rtc/pkg/unifi"
)

func Init() {
	log := app.GetLogger("unifi")

	streams.HandleFunc("unifi", func(source string) (core.Producer, error) {
		client, err := unifi.Dial(source)
		if err != nil {
			return nil, err
		}
		client.OnSession = func(session *unifi.Session) {
			log.Debug().Str("codec", session.Codec).Int("rate", session.SamplingRate).Msg("[unifi] talkback session")
		}
		return client, nil
	})

	// hide api_key of configured sources before they are dialed
	for _, sources := range streams.GetAllSources() {
		for _, source := range sources {
			if s, ok := strings.CutPrefix(source, "unifi:"); ok {
				if u, err := url.Parse(s); err == nil {
					creds.AddSecret(u.Query().Get("api_key"))
				}
			}
		}
	}
}
