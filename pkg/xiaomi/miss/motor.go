package miss

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xiaomi/crypto"
)

// Motor operations. Calibrate and get position were found by @bkulpa on the
// C300 (https://github.com/korasino/go2rtc/pull/1), with an absolute move (13)
// that the C200 ignores, so it still uses steps.
const (
	motorLeft        = 1 // angle goes up
	motorRight       = 2
	motorUp          = 3 // elevation goes up
	motorDown        = 4
	motorCalibrate   = 5
	motorGetPosition = 6
)

// Position is the camera's own pan/tilt scale: 1 to 101 on both axes.
const (
	PositionMin = 1
	PositionMax = 101
)

var (
	motorReplyTimeout = 3 * time.Second
	motorSettle       = 300 * time.Millisecond // between position reads while a step settles
)

// readCommands reads the command channel for the session's lifetime. Only motor
// replies (0x113) are kept, for Position; everything else is dropped, as before.
func (c *Client) readCommands() {
	for {
		cmd, data, err := c.Conn.ReadCommand()
		if err != nil {
			return
		}
		if cmd != cmdEncoded {
			continue
		}
		if data, err = crypto.Decode(data, c.key); err != nil || len(data) < 4 {
			continue
		}
		if binary.BigEndian.Uint32(data) != cmdMotorRes {
			continue
		}
		select {
		case c.motorRes <- bytes.TrimRight(data[4:], "\x00"):
		default: // nobody asked: the reply to a step
		}
	}
}

// Position asks the camera where it points.
func (c *Client) Position() (angle, elevation int, err error) {
	c.motorMu.Lock()
	defer c.motorMu.Unlock()
	return c.position()
}

func (c *Client) position() (angle, elevation int, err error) {
	for len(c.motorRes) > 0 {
		<-c.motorRes // a late reply to an earlier step
	}

	if err = c.Motor(motorGetPosition); err != nil {
		return
	}

	select {
	case data := <-c.motorRes:
		return parseMotorReply(data)
	case <-time.After(motorReplyTimeout):
		return 0, 0, errors.New("miss: motor: no position reply")
	}
}

// MoveTo uses native positioning on C300. Other models move by stepping and
// reading the position back, so it works on cameras that only step. Each axis
// stops within half a step of the target, or at its end stop.
func (c *Client) MoveTo(angle, elevation int) error {
	if angle < PositionMin || angle > PositionMax || elevation < PositionMin || elevation > PositionMax {
		return fmt.Errorf("miss: motor: position must be %d to %d", PositionMin, PositionMax)
	}

	c.motorMu.Lock()
	defer c.motorMu.Unlock()

	if c.nativePTZ() {
		return c.moveAbsolute(context.Background(), angle, elevation, false)
	}
	return stepTo(angle, elevation, c.position, c.step)
}

// step turns one step and waits until the camera stops. A step is answered
// with the position mid-move, in the same reply as a position query, so the
// step's reply is taken here: left in the channel, it would answer the next query.
func (c *Client) step(op int) error {
	for len(c.motorRes) > 0 {
		<-c.motorRes
	}
	if err := c.Motor(op); err != nil {
		return err
	}
	select {
	case <-c.motorRes:
	case <-time.After(motorReplyTimeout):
	}

	a0, e0 := -1, -1
	for range 8 {
		time.Sleep(motorSettle)
		a, e, err := c.position()
		if err != nil {
			return err
		}
		if a == a0 && e == e0 {
			break
		}
		a0, e0 = a, e
	}
	return nil
}

func stepTo(angle, elevation int, position func() (int, int, error), step func(op int) error) error {
	a, e, err := position()
	if err != nil {
		return err
	}

	pan := stepAxis{target: angle, tolerance: 2, more: motorLeft, less: motorRight}
	tilt := stepAxis{target: elevation, tolerance: 2, more: motorUp, less: motorDown}

	for range 60 { // 101 units at the smallest step seen (4) is 26 steps
		// One axis at a time: a second command while the motor turns is dropped.
		op := pan.next(a)
		if op == 0 {
			op = tilt.next(e)
		}
		if op == 0 {
			return nil
		}
		if err = step(op); err != nil {
			return err
		}
		if a, e, err = position(); err != nil {
			return err
		}
	}
	return errors.New("miss: motor: position not reached")
}

// stepAxis steps one axis toward its target. It learns the step size, so it
// stops within half a step, and stops at an end stop: three steps that don't
// move. Fewer is not enough: over P2P a step is sometimes carried out late.
type stepAxis struct {
	target, tolerance int
	more, less        int // operations that move this axis up and down
	last, lastOp      int
	stuck             int
}

func (s *stepAxis) next(pos int) int {
	if s.lastOp != 0 {
		if moved := abs(pos - s.last); moved == 0 {
			s.stuck++
		} else {
			s.stuck = 0
			s.tolerance = max(s.tolerance, moved/2)
		}
	}
	s.last, s.lastOp = pos, 0
	if s.stuck >= 3 || abs(s.target-pos) <= s.tolerance {
		return 0
	}
	if s.target > pos {
		s.lastOp = s.more
	} else {
		s.lastOp = s.less
	}
	return s.lastOp
}

func abs(i int) int {
	if i < 0 {
		return -i
	}
	return i
}

// Calibrate runs the camera's own end-stop calibration, which turns it through
// its whole range.
func (c *Client) Calibrate() error {
	return c.Motor(motorCalibrate)
}

func parseMotorReply(data []byte) (angle, elevation int, err error) {
	var v struct {
		Ret       *int     `json:"ret"`
		Angle     *float64 `json:"angle"` // some models answer in degrees, with decimals
		Elevation *float64 `json:"elevation"`
	}
	if err = json.Unmarshal(data, &v); err != nil {
		return 0, 0, fmt.Errorf("miss: motor: %w: %q", err, data)
	}
	if v.Angle == nil || v.Elevation == nil {
		return 0, 0, fmt.Errorf("miss: motor: no position in %q", data)
	}
	if v.Ret != nil && *v.Ret != 0 {
		return 0, 0, fmt.Errorf("miss: motor: ret %d", *v.Ret)
	}
	return int(math.Round(*v.Angle)), int(math.Round(*v.Elevation)), nil
}
