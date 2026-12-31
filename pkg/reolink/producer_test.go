package reolink

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/creds"
)

func TestParseURLErrorRedactsMalformedSource(t *testing.T) {
	const source = "reolink://sentinel-user:sentinel-pass@camera:%zz"
	_, err := parseURL(source)
	if err == nil || strings.Contains(err.Error(), "sentinel") {
		t.Fatalf("unsafe parse error: %v", err)
	}
}

func TestParseUIDErrorRegistersSecret(t *testing.T) {
	const uid = "MalformedUID1234"
	const source = "reolink://admin:pass@" + uid + "?transport=uid&unknown=1"
	if _, err := parseURL(source); err == nil {
		t.Fatal("accepted invalid UID source")
	}
	if redacted := creds.SecretString(source); strings.Contains(redacted, uid) {
		t.Fatalf("UID source leaked: %s", redacted)
	}
}

func TestProducerValueFormattingRedactsSource(t *testing.T) {
	const username, password, uid = "formatter-user-sentinel", "formatter-pass-sentinel", "ABC1234567890001"
	for _, endpoint := range []string{"camera/main?backchannel=0", uid + "/main?transport=uid&backchannel=0"} {
		s, err := parseURL("reolink://" + username + ":" + password + "@" + endpoint)
		requireNoError(t, err)
		// Match Dial's cleared identity fields while retaining Config's credentials.
		s.username, s.password, s.identity = "", "", ""
		camera := &Camera{remote: s.remote, epochs: make(map[ProfileKey]mediaEpoch)}
		p := newProducer(camera, ProfileKey{}, 1, s, nil)
		defer p.cancel()
		// This fresh owner has no worker, timer or previously acquired lock.
		// Reflection avoids a typed copy of a mutex-bearing value in the test.
		value := reflect.ValueOf(p).Elem().Interface()
		for name, subject := range map[string]any{
			"pointer": p, "value": value,
			"nested pointer": struct{ Owner any }{Owner: p},
			"nested value":   struct{ Owner any }{Owner: value},
			"slice value":    []any{value}, "map value": map[string]any{"owner": value},
		} {
			for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%o", "%O", "%b", "%f", "%F", "%e", "%E", "%g", "%G", "%c", "%U", "%t", "%p", "%T"} {
				text := fmt.Sprintf(verb, subject)
				for _, sentinel := range []string{username, password, uid} {
					for _, encoded := range []string{sentinel, fmt.Sprintf("%x", sentinel), fmt.Sprintf("%X", sentinel)} {
						if strings.Contains(text, encoded) {
							t.Errorf("formatted %s using %s exposes source sentinel", name, verb)
						}
					}
				}
			}
		}
	}
}

func timestampAfter(value, previous uint32) bool {
	delta := value - previous
	return delta != 0 && delta < 1<<31
}

func TestBackchannelRejectsOversizedPacketBeforeDial(t *testing.T) {
	b := newTestBackchannel(t, baichuan.TalkFormat{SampleRate: 16000, SamplesPerBlock: 1016}, nil)
	requireNoError(t, b.setCodec(&core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1}))
	if err := b.Write(b.producer.stopCtx, make([]byte, maxTalkPacketSamples*8000/16000+1)); err == nil || !strings.Contains(err.Error(), "sample limit") {
		t.Fatalf("unexpected oversized packet error: %v", err)
	}
}
