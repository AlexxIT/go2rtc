package wyze

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// Wyze HL K-command opcodes. Cross-referenced against
// wyzecam/tutk_protocol.py @ mrlt8/docker-wyze-bridge (HW-tested catalog) and
// AlexxIT/go2rtc pkg/tutk/helpers.go. Response opcode is always Kxxxxx+1; only
// one outstanding request per opcode is safe (correlation is by code).
const (
	KCmdCheckCameraInfo   = 10020
	KCmdCheckCameraParams = 10020 // same opcode, different payload
	KCmdCheckConnStatus   = 10446
	KCmdGetBatteryUsage   = 10448

	// Status light (network LED)
	KCmdGetStatusLight = 10030
	KCmdSetStatusLight = 10032 // [value:1] 1=on 2=off

	// Night vision
	KCmdGetNightVision = 10040
	KCmdSetNightVision = 10042 // [status:1] 1=on 2=off 3=auto

	// IR LED
	KCmdGetIRLED = 10044 // 1=any IR LED on 2=all off
	KCmdSetIRLED = 10046 // [status:1] 1=on 2=off, the far LEDs only

	// IR groups of a camera with far and near LEDs: [count:1] + count x
	// [id:1 state:1], id 1=far 2=near, state 1=on 2=off.
	KCmdGetIRGroups = 10620
	KCmdSetIRGroups = 10622

	// Video params (K10052 is multiplexed — subclasses share the opcode)
	KCmdGetVideoParam   = 10050
	KCmdSetVideoParamDB = 10052 // WYZEDB3/WVOD1/HL_WCO2/WYZEC1
	KCmdSetFPS          = 10052 // [0,0,0,fps,0,0]
	KCmdSetBitrate      = 10052 // <HBBBB bitrate + 4 zeros
	KCmdSetHFlip        = 10052 // [0,0,0,0,h,0]
	KCmdSetVFlip        = 10052 // [0,0,0,0,0,v]

	// OSD
	KCmdGetOSDStatus     = 10070
	KCmdSetOSDStatus     = 10072 // [value:1]
	KCmdGetOSDLogoStatus = 10074
	KCmdSetOSDLogoStatus = 10076 // [value:1]

	// Time + timezone
	KCmdGetCameraTime = 10090
	KCmdSetCameraTime = 10092 // <I timestamp
	KCmdSetTimeZone   = 10302 // <b signed int8 -11..13

	// Motion (SET opcode differs by model: old models K10202, others K10206)
	KCmdGetMotionAlarm    = 10200
	KCmdSetMotionAlarmOld = 10202 // WYZEDB3/WVOD1/HL_WCO2/WYZEC1: [value:1, 0]
	KCmdSetMotionAlarmNew = 10206 // everything else: [value:1, 0]
	KCmdGetMotionTagging  = 10290
	KCmdSetMotionTagging  = 10292 // [value:1]

	// Take photo (to SD card)
	KCmdTakePhoto = 10058 // [1]

	// Night mode auto-switch threshold (dusk vs dark)
	KCmdGetAutoSwitchNightType = 10624
	KCmdSetAutoSwitchNightType = 10626 // [type:1] 1=dusk 2=dark

	// Alarm / siren — fires siren + flashing LED together
	KCmdSetAlarmFlashing = 10630 // [v:1, v:1] value duplicated
	KCmdGetAlarmFlashing = 10632

	// Spotlight (WYZEC3L / floodlight lineage)
	KCmdGetSpotlight = 10640
	KCmdSetSpotlight = 10646 // [status:1]

	// Integrated light (HL_CFL2, HL_BC): getIntegratedFloodlightInfo and
	// setIntegratedFloodlightInfo of the mrlt8 catalog. JSON payload.
	KCmdGetFloodlight = 10788
	KCmdSetFloodlight = 10790

	// Built-in light of the HL_CAM4. JSON payload; the read gives realSwitch,
	// 1=on 2=off. The write takes temSwitch.
	KCmdGetWhiteLight = 10820
	KCmdSetWhiteLight = 10822

	// RTSP switch
	KCmdSetRtspSwitch = 10600 // [value:1]
	KCmdGetRtspParam  = 10604

	// Pan/tilt motor
	KCmdRotateByDegree  = 11000 // <hhB h:i16 v:i16 speed:u8
	KCmdRotateByAction  = 11002 // [dir:1, dir:1, speed:1] (dir duplicated)
	KCmdResetRotate     = 11004 // [position:1]
	KCmdGetCurCruise    = 11006 // <I ts; resp <IBH ts + v:u8 + h:u16
	KCmdGetCruisePoints = 11010 // resp [count:1] + count x <BHB v:u8 h:u16 wait:u8
	KCmdSetCruisePoints = 11012 // [count:1] + count x <BHB v:u8 h:u16 wait:u8
	KCmdGetCruise       = 11014
	KCmdSetCruise       = 11016 // [value:1] 1=on 2=off
	KCmdSetPTZPosition  = 11018 // <IBH ts_ms + v:u8(0-40) + h:u16(0-350)
	KCmdGetMotionTrack  = 11020
	KCmdSetMotionTrack  = 11022 // [value:1] 1=on 2=off

	// Doorbell quick-response canned phrases (not siren!)
	KCmdResponseQuickMessage = 11635 // [value:1] 1-3

	// Destructive — deliberately not surfaced via typed wrappers.
	KCmdFormatSDCard   = 10242
	KCmdSetDeviceState = 10444
)

// ErrOpcodeSerialization is returned when SendControlWait is called for an
// opcode that already has an outstanding wait. Wyze correlates responses purely
// by opcode, so only one outstanding request per opcode is safe.
var ErrOpcodeSerialization = errors.New("wyze: opcode already has outstanding wait")

// ErrNotSupported is returned when a command is refused for the camera model.
var ErrNotSupported = errors.New("wyze: command not supported")

// SendControl frames an HL K-command and sends it fire-and-forget.
func (c *Client) SendControl(cmdID uint16, payload []byte) error {
	return c.conn.WriteIOCtrl(tutk.HL(cmdID, payload))
}

// SendControlWait sends an HL K-command and waits for the respID response.
// Only one wait per opcode may be outstanding (ErrOpcodeSerialization).
func (c *Client) SendControlWait(cmdID, respID uint16, payload []byte, timeout time.Duration) ([]byte, error) {
	c.ctrlMu.Lock()
	if c.ctrlWaits == nil {
		c.ctrlWaits = make(map[uint16]struct{})
	}
	if _, busy := c.ctrlWaits[cmdID]; busy {
		c.ctrlMu.Unlock()
		return nil, ErrOpcodeSerialization
	}
	c.ctrlWaits[cmdID] = struct{}{}
	c.ctrlMu.Unlock()

	defer func() {
		c.ctrlMu.Lock()
		delete(c.ctrlWaits, cmdID)
		c.ctrlMu.Unlock()
	}()

	return c.conn.WriteAndWaitIOCtrl(tutk.HL(cmdID, payload), c.matchHL(respID), timeout)
}

// ─── Typed wrappers on Client ──────────────────────────────────────

// SetNightVision picks status: 1=on, 2=off, 3=auto.
func (c *Client) SetNightVision(mode byte) error {
	if mode < 1 || mode > 3 {
		return fmt.Errorf("wyze: night_vision mode %d outside [1,3]", mode)
	}
	return c.SendControl(KCmdSetNightVision, []byte{mode})
}

// SetIRLED switches the IR LEDs: 1=on, 2=off. The near LEDs of a camera with
// two IR groups do not change; use SetIRGroups there.
func (c *Client) SetIRLED(mode byte) error {
	if mode < 1 || mode > 2 {
		return fmt.Errorf("wyze: ir_led mode %d outside [1,2]", mode)
	}
	return c.SendControl(KCmdSetIRLED, []byte{mode})
}

// IRGroups is the state of the far and near IR LEDs.
type IRGroups struct {
	Far  bool `json:"far"`
	Near bool `json:"near"`
}

// optionalTimeout is short: a camera without the setting does not answer.
const optionalTimeout = 3 * time.Second

// GetIRGroups reads the far and near IR LEDs with K10620.
func (c *Client) GetIRGroups() (*IRGroups, error) {
	return c.irGroups(KCmdGetIRGroups, nil)
}

// SetIRGroups switches the far and near IR LEDs with K10622. The reply
// repeats the payload.
func (c *Client) SetIRGroups(far, near bool) error {
	got, err := c.irGroups(KCmdSetIRGroups, []byte{2, 1, onOff(far), 2, onOff(near)})
	if err != nil {
		return err
	}
	if want := (IRGroups{Far: far, Near: near}); *got != want {
		return fmt.Errorf("wyze: ir groups are %+v, want %+v", *got, want)
	}
	return nil
}

func (c *Client) irGroups(cmdID uint16, payload []byte) (*IRGroups, error) {
	c.irMu.Lock()
	defer c.irMu.Unlock()
	data, err := c.SendControlWait(cmdID, cmdID+1, payload, optionalTimeout)
	if err != nil {
		return nil, err
	}
	return parseIRGroups(c.extractHL(data))
}

func parseIRGroups(hl []byte) (*IRGroups, error) {
	_, payload, ok := tutk.ParseHL(hl)
	if !ok || len(payload) < 1 {
		return nil, fmt.Errorf("wyze: short ir groups response (%d bytes)", len(payload))
	}
	n := int(payload[0])
	if len(payload) < 1+2*n {
		return nil, fmt.Errorf("wyze: response has %d ir groups in %d bytes", n, len(payload))
	}
	states := map[byte]bool{}
	for i := range n {
		states[payload[1+2*i]] = payload[2+2*i] == 1
	}
	far, hasFar := states[1]
	near, hasNear := states[2]
	if !hasFar || !hasNear {
		return nil, fmt.Errorf("%w: camera has no far and near IR LEDs", ErrNotSupported)
	}
	return &IRGroups{Far: far, Near: near}, nil
}

// When the auto mode of night vision switches on.
const (
	NightTriggerDusk byte = 1
	NightTriggerDark byte = 2
)

// GetNightTrigger reads when automatic night vision switches on (K10624):
// NightTriggerDusk or NightTriggerDark.
func (c *Client) GetNightTrigger() (byte, error) {
	c.nightMu.Lock()
	defer c.nightMu.Unlock()
	data, err := c.SendControlWait(KCmdGetAutoSwitchNightType, KCmdGetAutoSwitchNightType+1, nil, optionalTimeout)
	if err != nil {
		return 0, err
	}
	return parseNightTrigger(c.extractHL(data))
}

// SetNightTrigger selects when automatic night vision switches on (K10626).
func (c *Client) SetNightTrigger(v byte) error {
	if v != NightTriggerDusk && v != NightTriggerDark {
		return fmt.Errorf("wyze: night trigger %d outside [1,2]", v)
	}
	c.nightMu.Lock()
	defer c.nightMu.Unlock()
	hl, err := c.SendControlWait(KCmdSetAutoSwitchNightType, KCmdSetAutoSwitchNightType+1, []byte{v}, optionalTimeout)
	if err != nil {
		return err
	}
	if _, payload, ok := tutk.ParseHL(c.extractHL(hl)); !ok || len(payload) < 1 || payload[0] != 1 {
		return fmt.Errorf("wyze: night trigger not set, reply %x", payload)
	}
	return nil
}

func parseNightTrigger(hl []byte) (byte, error) {
	_, payload, ok := tutk.ParseHL(hl)
	if !ok || len(payload) < 1 {
		return 0, fmt.Errorf("wyze: short night trigger response (%d bytes)", len(payload))
	}
	if v := payload[0]; v == NightTriggerDusk || v == NightTriggerDark {
		return v, nil
	}
	return 0, fmt.Errorf("%w: night trigger is %d", ErrNotSupported, payload[0])
}

// SetSpotlight toggles the spotlight. On=1, Off=2 on the wire. A camera with
// an integrated light takes K10790 and the HL_CAM4 takes K10822; they ignore
// K10646.
func (c *Client) SetSpotlight(on bool) error {
	if c.hasIntegratedLight() {
		return c.SendControl(KCmdSetFloodlight, floodlightPayload(on))
	}
	if c.model == "HL_CAM4" {
		return c.SendControl(KCmdSetWhiteLight, fmt.Appendf(nil, `{"whiteLightInfo":{"temSwitch":%d}}`, onOff(on)))
	}
	return c.SendControl(KCmdSetSpotlight, []byte{onOff(on)})
}

func (c *Client) hasIntegratedLight() bool {
	return c.model == "HL_CFL2" || c.model == "HL_BC"
}

// floodlightPayload is the K10790 body. switch is 1=on, 2=off.
func floodlightPayload(on bool) []byte {
	return []byte(`{"floodlightInfo":{"protocolVersion":"1","switchActionType":"1","switch":"` +
		string(rune('0'+onOff(on))) + `"}}`)
}

// SetSiren fires the alarm siren + flashing LED. Value is duplicated in the
// 2-byte payload (Wyze protocol quirk).
func (c *Client) SetSiren(on bool) error {
	v := onOff(on)
	return c.SendControl(KCmdSetAlarmFlashing, []byte{v, v})
}

// SetHorizontalFlip flips the image horizontally (K10052, h at index [4]).
func (c *Client) SetHorizontalFlip(on bool) error {
	return c.SendControl(KCmdSetHFlip, []byte{0, 0, 0, 0, flipValue(on), 0})
}

// SetVerticalFlip flips the image vertically (K10052, v at index [5]).
func (c *Client) SetVerticalFlip(on bool) error {
	return c.SendControl(KCmdSetVFlip, []byte{0, 0, 0, 0, 0, flipValue(on)})
}

// TakePhoto asks the camera to save a photo to its SD card.
func (c *Client) TakePhoto() error {
	return c.SendControl(KCmdTakePhoto, []byte{1})
}

// RotateByAction nudges the pan/tilt motor one step in a direction.
// dir: 0=stop, 1=left, 2=right, 3=up, 4=down. speed: 1-9 (0 = default 5).
//
// K11002 payload is [horizontal, vertical, speed] where horizontal is
// 1=left/2=right and vertical is 1=up/2=down (wyzecam K11002SetRotaryByAction).
// The axes are separate bytes; sending dir in both would move diagonally.
func (c *Client) RotateByAction(dir, speed byte) error {
	var h, v byte
	switch dir {
	case 0:
		// stop: both axes idle
	case 1, 2:
		h = dir
	case 3, 4:
		v = dir - 2
	default:
		return fmt.Errorf("wyze: rotate direction %d outside [0,4]", dir)
	}
	return c.SendControl(KCmdRotateByAction, []byte{h, v, clampSpeed(speed)})
}

// clampSpeed maps a requested motor speed onto the firmware's 1-9 range,
// using the wyzecam default of 5 when unset or out of range.
func clampSpeed(speed byte) byte {
	if speed < 1 || speed > 9 {
		return 5
	}
	return speed
}

// RotateByDegree moves by relative degrees. Vertical is int16 on the wire but
// firmware rejects values outside int8 range; enforce client-side to fail fast.
func (c *Client) RotateByDegree(hDeg, vDeg int16, speed byte) error {
	if vDeg < -128 || vDeg > 127 {
		return fmt.Errorf("wyze: rotate vDeg %d outside firmware limit int8", vDeg)
	}
	p := make([]byte, 5)
	binary.LittleEndian.PutUint16(p[0:], uint16(hDeg))
	binary.LittleEndian.PutUint16(p[2:], uint16(vDeg))
	p[4] = clampSpeed(speed)
	return c.SendControl(KCmdRotateByDegree, p)
}

// SetPTZPosition moves to an absolute position. Timestamp is injected here
// (camera uses it for sequencing). Ranges are model-dependent: Pan v1/v2 tilt
// 0-40, Pan v3 reports tilt 0-180 (0 = straight up) and pan 0-359, so only the
// widest physical bounds are enforced here; the firmware clamps the rest.
func (c *Client) SetPTZPosition(vertical byte, horizontal uint16) error {
	if vertical > 180 {
		return fmt.Errorf("wyze: ptz vertical %d outside [0,180]", vertical)
	}
	if horizontal > 359 {
		return fmt.Errorf("wyze: ptz horizontal %d outside [0,359]", horizontal)
	}
	p := make([]byte, 7)
	binary.LittleEndian.PutUint32(p[0:], uint32(time.Now().UnixMilli()%1_000_000_000))
	p[4] = vertical
	binary.LittleEndian.PutUint16(p[5:], horizontal)
	return c.SendControl(KCmdSetPTZPosition, p)
}

// GetPTZPosition asks the motor for its current absolute position.
// K11006 request carries a uint32 timestamp; the K11007 response payload is
// <IBH = uint32 timestamp, uint8 vertical (0-40), uint16 horizontal (0-350).
func (c *Client) GetPTZPosition() (vertical byte, horizontal uint16, err error) {
	c.ptzReadMu.Lock()
	defer c.ptzReadMu.Unlock()
	req := make([]byte, 4)
	binary.LittleEndian.PutUint32(req, uint32(time.Now().Unix()))
	data, err := c.SendControlWait(KCmdGetCurCruise, KCmdGetCurCruise+1, req, 5*time.Second)
	if err != nil {
		return 0, 0, err
	}
	return parsePTZPosition(c.extractHL(data))
}

func parsePTZPosition(hl []byte) (vertical byte, horizontal uint16, err error) {
	_, payload, ok := tutk.ParseHL(hl)
	if !ok || len(payload) < 7 {
		return 0, 0, fmt.Errorf("wyze: short K11007 response (%d bytes)", len(payload))
	}
	return payload[4], binary.LittleEndian.Uint16(payload[5:]), nil
}

// ResetRotation returns the motor to its stored home position.
func (c *Client) ResetRotation() error {
	return c.SendControl(KCmdResetRotate, []byte{3})
}

// SetCruise turns the pan cruise loop on or off.
func (c *Client) SetCruise(on bool) error {
	return c.SendControl(KCmdSetCruise, []byte{onOff(on)})
}

// CruisePoint is one stop of the pan cruise loop. Time is the wait at
// the point in seconds.
type CruisePoint struct {
	Vertical   byte   `json:"vertical"`
	Horizontal uint16 `json:"horizontal"`
	Time       byte   `json:"time"`
}

// cruisePointWait is the wait when none is given.
const cruisePointWait = 10

// GetCruisePoints reads the stored cruise points with K11010.
func (c *Client) GetCruisePoints() ([]CruisePoint, error) {
	c.cruiseReadMu.Lock()
	defer c.cruiseReadMu.Unlock()
	data, err := c.SendControlWait(KCmdGetCruisePoints, KCmdGetCruisePoints+1, nil, 5*time.Second)
	if err != nil {
		return nil, err
	}
	return parseCruisePoints(c.extractHL(data))
}

func parseCruisePoints(hl []byte) ([]CruisePoint, error) {
	_, payload, ok := tutk.ParseHL(hl)
	if !ok || len(payload) < 1 {
		return nil, fmt.Errorf("wyze: short K11011 response (%d bytes)", len(payload))
	}
	n := int(payload[0])
	if len(payload) < 1+4*n {
		return nil, fmt.Errorf("wyze: K11011 has %d points in %d bytes", n, len(payload))
	}
	points := make([]CruisePoint, n)
	for i := range points {
		p := payload[1+4*i:]
		points[i] = CruisePoint{Vertical: p[0], Horizontal: binary.LittleEndian.Uint16(p[1:]), Time: p[3]}
	}
	return points, nil
}

// SetCruisePoints stores the cruise points with K11012. A point with no
// time waits 10 s.
func (c *Client) SetCruisePoints(points []CruisePoint) error {
	if len(points) > 255 {
		return fmt.Errorf("wyze: %d cruise points, max 255", len(points))
	}
	p := make([]byte, 1, 1+4*len(points))
	p[0] = byte(len(points))
	for _, pt := range points {
		if pt.Vertical > 180 || pt.Horizontal > 359 {
			return fmt.Errorf("wyze: cruise point (%d, %d) outside [0,180] x [0,359]", pt.Vertical, pt.Horizontal)
		}
		wait := pt.Time
		if wait == 0 {
			wait = cruisePointWait
		}
		p = append(p, pt.Vertical, byte(pt.Horizontal), byte(pt.Horizontal>>8), wait)
	}
	return c.SendControl(KCmdSetCruisePoints, p)
}

// SetMotionTracking turns pan motion tracking on or off.
func (c *Client) SetMotionTracking(on bool) error {
	return c.SendControl(KCmdSetMotionTrack, []byte{onOff(on)})
}

// SetStatusLight turns the network status LED on or off.
func (c *Client) SetStatusLight(on bool) error {
	return c.SendControl(KCmdSetStatusLight, []byte{onOff(on)})
}

// SetMotionDetection turns the camera's motion alarm on or off. The opcode
// depends on the model; the old set is the same one that uses the K10052
// resolution layout.
func (c *Client) SetMotionDetection(on bool) error {
	cmd := uint16(KCmdSetMotionAlarmNew)
	if c.useDoorbellResolution() {
		cmd = KCmdSetMotionAlarmOld
	}
	return c.SendControl(cmd, []byte{onOff(on), 0})
}

// SetMotionTagging turns the box drawn around motion on or off.
func (c *Client) SetMotionTagging(on bool) error {
	return c.SendControl(KCmdSetMotionTagging, []byte{onOff(on)})
}

// SetBitrate sets the encoder bitrate in KB/s (K10052 <HBBBB, zero = no change).
func (c *Client) SetBitrate(kbps int) error {
	if err := c.checkVideoParamLayout("bitrate"); err != nil {
		return err
	}
	if kbps < 1 || kbps > 0xFFFF {
		return fmt.Errorf("wyze: bitrate %d outside [1,65535]", kbps)
	}
	p := make([]byte, 6)
	binary.LittleEndian.PutUint16(p, uint16(kbps))
	return c.SendControl(KCmdSetBitrate, p)
}

// SetFPS sets the encoder frame rate (K10052, fps at index [3]).
func (c *Client) SetFPS(fps int) error {
	if err := c.checkVideoParamLayout("fps"); err != nil {
		return err
	}
	if fps < 1 || fps > 0xFF {
		return fmt.Errorf("wyze: fps %d outside [1,255]", fps)
	}
	return c.SendControl(KCmdSetFPS, []byte{0, 0, 0, byte(fps), 0, 0})
}

// checkVideoParamLayout refuses WYZEDB3: its K10052 is the SetResolvingBit
// layout (bitrate + frame size), and a partial write there is not verified.
func (c *Client) checkVideoParamLayout(name string) error {
	if c.model == "WYZEDB3" {
		return fmt.Errorf("%w: %s on WYZEDB3", ErrNotSupported, name)
	}
	return nil
}

// DefaultParamIDs are the K10020 ids the old bridge read in one call:
// status light, night vision, bitrate, resolution, fps, hor flip, ver flip,
// motion detection, motion tagging, IR LED. The others are time watermark 8,
// sound detection 15, motion and sound sensitivity 23 and 24 (1 to 255),
// record sound 26, logo watermark 47.
var DefaultParamIDs = []byte{1, 2, 3, 4, 5, 6, 7, 8, 13, 15, 21, 23, 24, 26, 47, 50}

// GetParams reads camera settings with K10020 [count, id...]. The camera
// answers with a JSON object, one key per id. Firmware 4.50.4 and 4.51-4.53
// omit bitrate and resolution; use GetVideoParam for those.
func (c *Client) GetParams(ids []byte) (json.RawMessage, error) {
	if len(ids) == 0 || len(ids) > 0xFF {
		return nil, fmt.Errorf("wyze: param id count %d outside [1,255]", len(ids))
	}
	c.paramsReadMu.Lock()
	defer c.paramsReadMu.Unlock()

	req := append([]byte{byte(len(ids))}, ids...)
	data, err := c.SendControlWait(KCmdCheckCameraParams, KCmdCheckCameraParams+1, req, 5*time.Second)
	if err != nil {
		return nil, err
	}
	return parseParams(c.extractHL(data))
}

func parseParams(hl []byte) (json.RawMessage, error) {
	_, payload, ok := tutk.ParseHL(hl)
	if !ok {
		return nil, errors.New("wyze: K10021 response is not an HL frame")
	}
	payload = bytes.TrimRight(payload, "\x00")
	if !json.Valid(payload) {
		return nil, fmt.Errorf("wyze: K10021 response is not JSON: %q", payload)
	}
	return json.RawMessage(payload), nil
}

// VideoParam is the K10051 response (<HBBBB).
type VideoParam struct {
	Bitrate uint16 `json:"bitrate"`
	Res     byte   `json:"res"`
	FPS     byte   `json:"fps"`
	HorFlip byte   `json:"hor_flip"`
	VerFlip byte   `json:"ver_flip"`
}

// GetVideoParam reads bitrate, resolution, fps and flips with K10050.
func (c *Client) GetVideoParam() (*VideoParam, error) {
	c.videoReadMu.Lock()
	defer c.videoReadMu.Unlock()

	data, err := c.SendControlWait(KCmdGetVideoParam, KCmdGetVideoParam+1, nil, 5*time.Second)
	if err != nil {
		return nil, err
	}
	return parseVideoParam(c.extractHL(data))
}

func parseVideoParam(hl []byte) (*VideoParam, error) {
	_, payload, ok := tutk.ParseHL(hl)
	if !ok || len(payload) < 6 {
		return nil, fmt.Errorf("wyze: short K10051 response (%d bytes)", len(payload))
	}
	return &VideoParam{
		Bitrate: binary.LittleEndian.Uint16(payload),
		Res:     payload[2],
		FPS:     payload[3],
		HorFlip: payload[4],
		VerFlip: payload[5],
	}, nil
}

// flipValue is the K10052 and K10050 flip byte: 1 is the normal image,
// 2 is flipped (V3, V4). Both at 2 turn the picture by 180 degrees.
func flipValue(on bool) byte {
	if on {
		return 2
	}
	return 1
}

func onOff(on bool) byte {
	if on {
		return 1
	}
	return 2
}

// ─── Producer forwards (drive the live stream's camera) ────────────

func (p *Producer) Control(cmdID uint16, payload []byte) error {
	return p.client.SendControl(cmdID, payload)
}
func (p *Producer) SetNightVision(mode byte) error       { return p.client.SetNightVision(mode) }
func (p *Producer) SetIRLED(mode byte) error             { return p.client.SetIRLED(mode) }
func (p *Producer) GetIRGroups() (*IRGroups, error)      { return p.client.GetIRGroups() }
func (p *Producer) SetIRGroups(far, near bool) error     { return p.client.SetIRGroups(far, near) }
func (p *Producer) GetNightTrigger() (byte, error)       { return p.client.GetNightTrigger() }
func (p *Producer) SetNightTrigger(v byte) error         { return p.client.SetNightTrigger(v) }
func (p *Producer) SetSpotlight(on bool) error           { return p.client.SetSpotlight(on) }
func (p *Producer) SetSiren(on bool) error               { return p.client.SetSiren(on) }
func (p *Producer) SetHorizontalFlip(on bool) error      { return p.client.SetHorizontalFlip(on) }
func (p *Producer) SetVerticalFlip(on bool) error        { return p.client.SetVerticalFlip(on) }
func (p *Producer) TakePhoto() error                     { return p.client.TakePhoto() }
func (p *Producer) RotateByAction(dir, speed byte) error { return p.client.RotateByAction(dir, speed) }
func (p *Producer) RotateByDegree(h, v int16, s byte) error {
	return p.client.RotateByDegree(h, v, s)
}
func (p *Producer) SetPTZPosition(v byte, h uint16) error   { return p.client.SetPTZPosition(v, h) }
func (p *Producer) ResetRotation() error                    { return p.client.ResetRotation() }
func (p *Producer) GetPTZPosition() (byte, uint16, error)   { return p.client.GetPTZPosition() }
func (p *Producer) SetCruise(on bool) error                 { return p.client.SetCruise(on) }
func (p *Producer) GetCruisePoints() ([]CruisePoint, error) { return p.client.GetCruisePoints() }
func (p *Producer) SetCruisePoints(points []CruisePoint) error {
	return p.client.SetCruisePoints(points)
}
func (p *Producer) SetMotionTracking(on bool) error  { return p.client.SetMotionTracking(on) }
func (p *Producer) SetStatusLight(on bool) error     { return p.client.SetStatusLight(on) }
func (p *Producer) SetMotionDetection(on bool) error { return p.client.SetMotionDetection(on) }
func (p *Producer) SetMotionTagging(on bool) error   { return p.client.SetMotionTagging(on) }
func (p *Producer) SetBitrate(kbps int) error        { return p.client.SetBitrate(kbps) }
func (p *Producer) SetFPS(fps int) error             { return p.client.SetFPS(fps) }
func (p *Producer) GetParams(ids []byte) (json.RawMessage, error) {
	return p.client.GetParams(ids)
}
func (p *Producer) GetVideoParam() (*VideoParam, error) { return p.client.GetVideoParam() }
