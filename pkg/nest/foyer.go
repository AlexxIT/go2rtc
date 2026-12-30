package nest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/pion/ice/v4"
)

const foyerURL = "https://googlehomefoyer-pa.googleapis.com/$rpc/google.internal.home.foyer.v1.CameraService/"

type foyer struct {
	Local
	http    *http.Client
	token   func() (string, error)
	session string
}

var errOfferRejected = errors.New("nest: Google Home rejected the local offer")

func (f *foyer) request(ctx context.Context, method string, body []byte, headers http.Header) ([]byte, error) {
	token, err := f.token()
	if err != nil || token == "" || strings.ContainsAny(token, " \r\n\t") {
		return nil, errors.New("nest: Google Home token unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, foyerURL+method, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header = headers
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := f.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("nest: %s request failed", method)
	}
	defer res.Body.Close()
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) > limit {
		return nil, errors.New("nest: invalid Google Home response")
	}
	if res.StatusCode != http.StatusOK {
		// Incompatible offers can return gRPC INTERNAL (13) rather than
		// INVALID_ARGUMENT. Do not retry an arbitrary HTTP 500.
		if method == "JoinStream" && (res.StatusCode == 400 || res.StatusCode == 415 || res.StatusCode == 500 && internalStatus(data)) {
			return nil, errOfferRejected
		}
		return nil, fmt.Errorf("nest: %s HTTP %d", method, res.StatusCode)
	}
	return data, nil
}

func internalStatus(data []byte) bool {
	var fields []json.RawMessage
	if json.Unmarshal(data, &fields) == nil && len(fields) > 0 {
		return string(fields[0]) == "13"
	}
	var status struct{ Error struct{ Status string } }
	return json.Unmarshal(data, &status) == nil && status.Error.Status == "INTERNAL"
}

func (f *foyer) call(ctx context.Context, method string, args []any) ([]json.RawMessage, error) {
	body, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	data, err := f.request(ctx, method, body, http.Header{"Content-Type": {"application/json+protobuf"}})
	if err != nil {
		return nil, err
	}
	var reply []json.RawMessage
	if json.Unmarshal(data, &reply) != nil {
		return nil, errors.New("nest: invalid Google Home response")
	}
	return reply, nil
}

func (f *foyer) intent(ctx context.Context) error {
	_, err := f.call(ctx, "SendCameraViewIntent", []any{[]any{[]any{[]any{f.DeviceID}, 1}}})
	return err
}

func (f *foyer) open(ctx context.Context, offer string) (string, error) {
	if err := f.intent(ctx); err != nil {
		return "", err
	}
	// Google Home JoinStream: SDP, stream, action, session, local, protocol,
	// reserved, requested resolution and stream type.
	reply, err := f.call(ctx, "JoinStream", []any{offer, f.StreamID, "offer", nil, true, 1, nil, 2, 1})
	if err != nil {
		return "", err
	}
	var answer, action string
	if len(reply) < 3 || json.Unmarshal(reply[2], &f.session) != nil || f.session == "" ||
		json.Unmarshal(reply[1], &action) != nil || action != "answer" ||
		json.Unmarshal(reply[0], &answer) != nil || answer == "" {
		return "", errors.New("nest: missing stream answer")
	}
	if len(reply) > 7 {
		switch string(reply[7]) {
		case "null", "0", `"0"`:
		default:
			return "", errors.New("nest: local stream rejected")
		}
	}
	return answer, nil
}

func (f *foyer) end() {
	if f.session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = f.call(ctx, "JoinStream", []any{nil, f.StreamID, "end", f.session, nil, nil, 2})
}

// Do not allow ICE to try relay, TCP, hostname, or other camera candidates.
func localAnswer(s string, camera net.IP) (string, error) {
	var lines []string
	found := false
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if raw, ok := strings.CutPrefix(line, "a=candidate:"); ok {
			c, err := ice.UnmarshalCandidate(raw)
			if err != nil || c.Type() != ice.CandidateTypeHost || c.NetworkType() != ice.NetworkTypeUDP4 || !camera.Equal(net.ParseIP(c.Address())) {
				continue
			}
			found = true
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	if !found {
		return "", errors.New("nest: no direct camera candidate")
	}
	return strings.Join(lines, "\r\n") + "\r\n", nil
}
