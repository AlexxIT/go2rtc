package wyze

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// Settings of the picture, the sound and the light. The K10020 id of each
// one is in DefaultParamIDs.
const (
	KCmdGetSoundAlarm  = 10254
	KCmdSetSoundAlarm  = 10256 // [value:1, sensitivity:1] sensitivity 0=no change
	KCmdGetRecordSound = 10330
	KCmdSetRecordSound = 10332 // [value:1] 1=on 2=off

	paramMotionAlarm = 13
	paramSoundAlarm  = 15
)

// SetTimeWatermark shows or hides the date and time in the picture.
func (c *Client) SetTimeWatermark(on bool) error {
	return c.SendControl(KCmdSetOSDStatus, []byte{onOff(on)})
}

// SetLogoWatermark shows or hides the logo in the picture.
func (c *Client) SetLogoWatermark(on bool) error {
	return c.SendControl(KCmdSetOSDLogoStatus, []byte{onOff(on)})
}

// SetRecordSound switches the sound of the recordings and the stream.
func (c *Client) SetRecordSound(on bool) error {
	return c.SendControl(KCmdSetRecordSound, []byte{onOff(on)})
}

// SetSoundDetection turns the camera's sound alarm on or off.
func (c *Client) SetSoundDetection(on bool) error {
	if err := c.checkAlarmLayout("sound detection"); err != nil {
		return err
	}
	return c.SendControl(KCmdSetSoundAlarm, []byte{onOff(on), 0})
}

// SetMotionSensitivity sets the motion alarm's sensitivity, 1 to 100.
func (c *Client) SetMotionSensitivity(percent int) error {
	return c.setSensitivity(KCmdSetMotionAlarmNew, paramMotionAlarm, percent)
}

// SetSoundSensitivity sets the sound alarm's sensitivity, 1 to 100.
func (c *Client) SetSoundSensitivity(percent int) error {
	return c.setSensitivity(KCmdSetSoundAlarm, paramSoundAlarm, percent)
}

// setSensitivity writes [state, sensitivity]. The state goes in the same
// command, so it is read first and written back.
func (c *Client) setSensitivity(cmdID uint16, stateParam byte, percent int) error {
	if percent < 1 || percent > 100 {
		return fmt.Errorf("wyze: sensitivity %d outside [1,100]", percent)
	}
	if err := c.checkAlarmLayout("sensitivity"); err != nil {
		return err
	}
	raw, err := c.GetParams([]byte{stateParam})
	if err != nil {
		return err
	}
	state, err := paramValue(raw, stateParam)
	if err != nil {
		return err
	}
	if state != 1 && state != 2 {
		return fmt.Errorf("wyze: param %d is %d, want 1 or 2", stateParam, state)
	}
	return c.SendControl(cmdID, []byte{byte(state), sensitivityByte(percent)})
}

// sensitivityByte is percent on the camera's scale of 1 to 255.
func sensitivityByte(percent int) byte {
	return byte(max(1, percent*255/100))
}

// checkAlarmLayout refuses the models with the old alarm commands: their
// sensitivity has another scale.
func (c *Client) checkAlarmLayout(name string) error {
	if c.useDoorbellResolution() {
		return fmt.Errorf("%w: %s on %s", ErrNotSupported, name, c.model)
	}
	return nil
}

// paramValue reads one id of a GetParams reply. Firmware sends a number or
// a string.
func paramValue(raw json.RawMessage, id byte) (int, error) {
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil {
		return 0, err
	}
	n, ok := jsonInt(params[strconv.Itoa(int(id))])
	if !ok {
		return 0, fmt.Errorf("%w: camera does not report param %d", ErrNotSupported, id)
	}
	return n, nil
}

func jsonInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), x == math.Trunc(x)
	case string:
		n, err := strconv.Atoi(x)
		return n, err == nil
	}
	return 0, false
}

// floodlightFull is full brightness in K10788 and K10790. K10820 of the
// HL_CAM4 counts in percent.
const floodlightFull = 255

// LightInfo is the state of a camera's own light. nil is not reported.
type LightInfo struct {
	On             *bool `json:"on,omitempty"`
	Brightness     *int  `json:"brightness,omitempty"`       // 1 to 100
	FlashWithSiren *bool `json:"flash_with_siren,omitempty"` // HL_CFL2, HL_BC
}

// GetLight reads the light of a camera with an integrated light (K10788) or
// of an HL_CAM4 (K10820).
func (c *Client) GetLight() (*LightInfo, error) {
	cmd := uint16(KCmdGetFloodlight)
	switch {
	case c.hasIntegratedLight():
	case c.model == "HL_CAM4":
		cmd = KCmdGetWhiteLight
	default:
		return nil, fmt.Errorf("%w: light state on %s", ErrNotSupported, c.model)
	}
	c.lightMu.Lock()
	defer c.lightMu.Unlock()
	data, err := c.SendControlWait(cmd, cmd+1, nil, optionalTimeout)
	if err != nil {
		return nil, err
	}
	return parseLight(c.extractHL(data))
}

func parseLight(hl []byte) (*LightInfo, error) {
	_, payload, ok := tutk.ParseHL(hl)
	if !ok {
		return nil, fmt.Errorf("wyze: light response is not an HL frame")
	}
	var reply struct {
		Floodlight map[string]any `json:"floodlightInfo"`
		WhiteLight map[string]any `json:"whiteLightInfo"`
	}
	if err := json.Unmarshal(payload, &reply); err != nil {
		return nil, fmt.Errorf("wyze: light response: %w", err)
	}
	props, state, full := reply.Floodlight, "switch", floodlightFull
	if props == nil {
		props, state, full = reply.WhiteLight, "realSwitch", 100
	}
	info := &LightInfo{On: jsonOnOff(props[state]), FlashWithSiren: jsonOnOff(props["sirenLightFlash"])}
	if n, ok := jsonInt(props["brightness"]); ok && n >= 1 && n <= full {
		// Rounded down, as the Wyze app does.
		percent := max(1, n*100/full)
		info.Brightness = &percent
	}
	return info, nil
}

// jsonOnOff reads a switch: 1 is on and 2 is off.
func jsonOnOff(v any) *bool {
	n, ok := jsonInt(v)
	if !ok || n < 1 || n > 2 {
		return nil
	}
	on := n == 1
	return &on
}

// SetLight writes the values of info that are not nil to a camera with an
// integrated light.
func (c *Client) SetLight(info LightInfo) error {
	if !c.hasIntegratedLight() {
		return fmt.Errorf("%w: light settings on %s", ErrNotSupported, c.model)
	}
	if info.On != nil {
		if err := c.SetSpotlight(*info.On); err != nil {
			return err
		}
	}
	if b := info.Brightness; b != nil {
		if *b < 1 || *b > 100 {
			return fmt.Errorf("wyze: brightness %d outside [1,100]", *b)
		}
		// Rounded up, so that the same percent reads back.
		if err := c.setFloodlight("brightness", (*b*floodlightFull+99)/100); err != nil {
			return err
		}
	}
	if f := info.FlashWithSiren; f != nil {
		return c.setFloodlight("sirenLightFlash", int(onOff(*f)))
	}
	return nil
}

func (c *Client) setFloodlight(key string, value int) error {
	return c.SendControl(KCmdSetFloodlight,
		fmt.Appendf(nil, `{"floodlightInfo":{"protocolVersion":"1","%s":"%d"}}`, key, value))
}

func (p *Producer) SetTimeWatermark(on bool) error  { return p.client.SetTimeWatermark(on) }
func (p *Producer) SetLogoWatermark(on bool) error  { return p.client.SetLogoWatermark(on) }
func (p *Producer) SetRecordSound(on bool) error    { return p.client.SetRecordSound(on) }
func (p *Producer) SetSoundDetection(on bool) error { return p.client.SetSoundDetection(on) }
func (p *Producer) SetMotionSensitivity(percent int) error {
	return p.client.SetMotionSensitivity(percent)
}
func (p *Producer) SetSoundSensitivity(percent int) error {
	return p.client.SetSoundSensitivity(percent)
}
func (p *Producer) GetLight() (*LightInfo, error) { return p.client.GetLight() }
func (p *Producer) SetLight(info LightInfo) error { return p.client.SetLight(info) }
