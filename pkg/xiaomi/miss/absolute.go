package miss

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"
)

// Only the direct C300 v2 session has been verified with operation 13.
// An unanswered command is not evidence that the camera didn't move.
func (c *Client) nativePTZ() bool {
	return c.model == "xiaomi.camera.c01a01" && c.subdid == ""
}

func (p *Producer) SupportsCenter() bool {
	return p.client.nativePTZ()
}

func (p *Producer) Center(ctx context.Context) error {
	c := p.client
	if !c.nativePTZ() {
		return fmt.Errorf("miss: centering unsupported on %s", c.model)
	}
	c.motorMu.Lock()
	defer c.motorMu.Unlock()
	return c.moveAbsolute(ctx, 50, 50, true)
}

func absoluteCommand(angle, elevation int) []byte {
	data := binary.BigEndian.AppendUint32(nil, cmdMotorReq)
	return fmt.Appendf(data, `{"operation":13,"angle":%d,"elevation":%d}`, angle, elevation)
}

// Caller holds motorMu. Keep the existing session and its only command reader.
func (c *Client) moveAbsolute(ctx context.Context, angle, elevation int, center bool) error {
	return verifyAbsolute(ctx, angle, elevation, center, c.position, c.WriteCommand, 2*time.Second)
}

func verifyAbsolute(ctx context.Context, angle, elevation int, center bool,
	position func() (int, int, error), write func([]byte) error, settle time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a, e, err := position()
	if err != nil {
		return err
	}
	// Centering tolerates small offsets. An explicit target must still
	// trigger a move when the user asks for a small correction.
	panTol, tiltTol := 2, 2
	if center {
		panTol, tiltTol = 3, 5
	}
	atTarget := func() bool {
		return abs(a-angle) <= panTol && abs(e-elevation) <= tiltTol
	}
	if (a == angle && e == elevation) || (center && atTarget()) {
		return nil
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = write(absoluteCommand(angle, elevation)); err != nil {
		return err
	}

	// Poll without resending the move. Motor replies have no request ID.
	// Require two in-range samples to reduce false success from late replies.
	startA, startE := a, e
	confirmed := false
	// A C300 may still report intermediate positions after six seconds.
	// Allow eight polls, but never send a second move. This bounds poll
	// count, not the time spent waiting for camera responses.
	for range 8 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(settle):
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		a, e, err = position()
		if err != nil {
			return err
		}
		reached := atTarget() && (a != startA || e != startE)
		if confirmed && reached {
			return nil
		}
		confirmed = reached
	}
	return fmt.Errorf("miss: target %d/%d not confirmed, last position %d/%d", angle, elevation, a, e)
}
