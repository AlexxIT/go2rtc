package wyze

import (
	"encoding/binary"
	"fmt"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// Night vision commands, as the Wyze app sends them over TUTK. Get: request
// 10040, reply 10041 with one byte: 1 on, 2 off, 3 auto (4 and 5 also mean
// auto). Set: request 10042 with one byte (1, 2 or 3), reply 10043 with 1
// when the camera accepted it.
const (
	KCmdGetNightVision     = 10040
	KCmdGetNightVisionResp = 10041
	KCmdSetNightVision     = 10042
	KCmdSetNightVisionResp = 10043

	NightVisionOn   byte = 1
	NightVisionOff  byte = 2
	NightVisionAuto byte = 3
)

// nightVisionSetRequest builds the K10042 request. Only 1 (on), 2 (off) and
// 3 (auto) are allowed.
func nightVisionSetRequest(mode byte) ([]byte, error) {
	if mode != NightVisionOn && mode != NightVisionOff && mode != NightVisionAuto {
		return nil, fmt.Errorf("wyze: night vision mode %d not allowed", mode)
	}
	return tutk.HL(KCmdSetNightVision, []byte{mode}), nil
}

// parseNightVisionSetReply reads a K10043 reply. true means the camera
// accepted the request, not that the mode changed: re-read to confirm.
func parseNightVisionSetReply(hl []byte) (bool, error) {
	cmd, payload, ok := tutk.ParseHL(hl)
	if !ok || cmd != KCmdSetNightVisionResp {
		return false, fmt.Errorf("wyze: not a K10043 reply")
	}
	if len(payload) < 1 {
		return false, fmt.Errorf("wyze: K10043 reply has no value")
	}
	return payload[0] == 1, nil
}

// SetNightVision sends K10042 and waits for K10043. It reports only whether
// the camera accepted the request; call GetNightVision to confirm the mode.
func (c *Client) SetNightVision(mode byte) (bool, error) {
	req, err := nightVisionSetRequest(mode)
	if err != nil {
		return false, err
	}
	data, err := c.conn.WriteAndWaitIOCtrl(req, c.matchHL(KCmdSetNightVisionResp), 5*time.Second)
	if err != nil {
		return false, fmt.Errorf("wyze: K10042 failed: %w", err)
	}
	return parseNightVisionSetReply(c.extractHL(data))
}

// GetNightVision asks the camera for its night vision mode. It sets nothing.
func (c *Client) GetNightVision() (byte, error) {
	b := make([]byte, 16)
	copy(b, "HL")
	b[2] = 5
	binary.LittleEndian.PutUint16(b[4:], KCmdGetNightVision)
	data, err := c.conn.WriteAndWaitIOCtrl(b, c.matchHL(KCmdGetNightVisionResp), 5*time.Second)
	if err != nil {
		return 0, fmt.Errorf("wyze: K10040 failed: %w", err)
	}
	_, payload, ok := tutk.ParseHL(c.extractHL(data))
	if !ok || len(payload) < 1 {
		return 0, fmt.Errorf("wyze: K10041 reply has no value")
	}
	return payload[0], nil
}
