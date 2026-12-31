package nest

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
)

// Some cameras need binary JoinStream plus a Google Home client environment.
// The wire fields below are for signaling, not Nest SDM or the media itself.
func stringField(b []byte, field protowire.Number, s string) []byte {
	return protowire.AppendString(protowire.AppendTag(b, field, protowire.BytesType), s)
}

func numberField(b []byte, field protowire.Number, n uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(b, field, protowire.VarintType), n)
}

// Fixed client compatibility values, not an individual user's device or location.
func clientEnvironment() string {
	app := numberField(nil, 1, 34)
	app = stringField(app, 2, "3.27.1.6")
	app = stringField(app, 3, "com.google.android.apps.chromecast.app")
	app = numberField(app, 4, 1)
	env := numberField(nil, 1, 1)
	env = stringField(env, 2, string(app))
	env = stringField(env, 9, string(numberField(nil, 1, 301407498)))
	env = stringField(env, 13, "UTC")
	env = numberField(env, 14, 1)
	return base64.StdEncoding.EncodeToString(env)
}

func (f *foyer) openModern(ctx context.Context, offer string) (string, error) {
	// Retain transport-wide congestion control and audio level, not the
	// additional RTP extensions Pion offers by default. ICE is not trickled.
	var lines []string
	for _, line := range strings.Split(offer, "\r\n") {
		if strings.HasPrefix(line, "a=ice-options:") || strings.HasPrefix(line, "a=max-message-size:") {
			continue
		}
		if strings.HasPrefix(line, "a=extmap:") && !strings.HasPrefix(line, "a=extmap:1 ") && !strings.HasPrefix(line, "a=extmap:2 ") {
			continue
		}
		lines = append(lines, line)
	}
	b := stringField(nil, 1, strings.Join(lines, "\r\n"))
	b = stringField(b, 2, f.StreamID)
	b = stringField(b, 3, "offer")
	b = numberField(b, 5, 1) // local
	b = numberField(b, 6, 1) // WebRTC
	b = numberField(b, 8, 2) // resolution
	data, err := f.request(ctx, "JoinStream", b, http.Header{
		"Content-Type":            {"application/x-protobuf"},
		"Accept":                  {"*/*"},
		"Accept-Language":         {"en"},
		"X-Ios-Bundle-Identifier": {"com.google.Chromecast"},
		"Foyer-Gha-Environment":   {clientEnvironment()},
		"User-Agent":              nil,
	})
	if err != nil {
		return "", err
	}
	return f.readAnswer(data)
}

func (f *foyer) readAnswer(data []byte) (string, error) {
	var answer, action string
	for len(data) > 0 {
		field, kind, n := protowire.ConsumeTag(data)
		if n < 0 {
			return "", errors.New("nest: malformed JoinStream reply")
		}
		data = data[n:]
		if field <= 3 && kind == protowire.BytesType {
			value, size := protowire.ConsumeString(data)
			if size < 0 {
				return "", errors.New("nest: malformed JoinStream field")
			}
			switch field {
			case 1:
				answer = value
			case 2:
				action = value
			case 3:
				f.session = value
			}
			data = data[size:]
			continue
		}
		if field == 8 && kind == protowire.VarintType {
			if status, size := protowire.ConsumeVarint(data); size < 0 || status != 0 {
				return "", errOfferRejected
			}
		}
		size := protowire.ConsumeFieldValue(field, kind, data)
		if size < 0 {
			return "", errors.New("nest: malformed JoinStream reply")
		}
		data = data[size:]
	}
	if action != "answer" || answer == "" || f.session == "" {
		return "", errors.New("nest: missing stream answer")
	}
	return answer, nil
}
