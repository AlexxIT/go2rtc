package baichuan

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseCapabilitiesRejectsLimits(t *testing.T) {
	if _, err := parseCapabilities(make([]byte, maxCapabilityBody+1)); err == nil {
		t.Fatal("accepted oversized response")
	}
	if _, err := parseCapabilities([]byte(`<body/>`)); err == nil {
		t.Fatal("accepted response without AbilityInfo")
	}
}

func TestClientDiscoveryCachesResponses(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	pending, reply := make(chan struct{}), make(chan struct{})
	client, cameraErr := discoveryPipe(t, true, func(cameraConn net.Conn, cfg Config, aes cipherState, requests map[uint32]message) error {
		close(pending)
		select {
		case <-reply:
		case <-ctx.Done():
			return ctx.Err()
		}
		for _, command := range []uint32{commandAbility, commandDeviceInfo} {
			message := requests[command]
			var payload string
			if command == commandAbility {
				payload = `<body><AbilityInfo><system><subModule><channelId>0</channelId><abilityValue>version_ro</abilityValue></subModule></system></AbilityInfo></body>`
			} else {
				payload = `<body><VersionInfo><type>E1 Zoom</type><itemNo>E340</itemNo></VersionInfo></body>`
			}
			if err := writeTestFrame(cameraConn, header{
				Command: command, Sequence: message.header.Sequence,
				ResponseCode: 200, Class: classOffset,
			}, nil, []byte(payload), aes, false); err != nil {
				return err
			}
		}
		return nil
	})

	type deviceResult struct {
		value DeviceInfo
		err   error
	}
	type capabilityResult struct {
		value Capabilities
		err   error
	}
	deviceDone := make(chan deviceResult, 1)
	capabilityDone := make(chan capabilityResult, 1)
	go func() {
		value, err := client.DeviceInfo(ctx)
		deviceDone <- deviceResult{value, err}
	}()
	go func() {
		value, err := client.Capabilities(ctx, 0)
		capabilityDone <- capabilityResult{value, err}
	}()
	select {
	case <-pending:
	case <-ctx.Done():
		t.Fatal("metadata requests never reached camera")
	}
	waiter, stop := context.WithCancel(ctx)
	stop()
	if _, err := client.DeviceInfo(waiter); !errors.Is(err, context.Canceled) {
		t.Fatalf("queued device query: %v", err)
	}
	if _, err := client.Capabilities(waiter, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("queued capability query: %v", err)
	}
	close(reply)
	device := <-deviceDone
	if device.err != nil || device.value.DisplayModel() != "E340" {
		t.Fatalf("device = %+v, %v", device.value, device.err)
	}
	capabilities := <-capabilityDone
	if capabilities.err != nil || !slices.Equal(capabilities.value.ObservedChannels, []uint8{0}) {
		t.Fatalf("capabilities = %+v, %v", capabilities.value, capabilities.err)
	}
	if cached, err := client.DeviceInfo(waiter); err != nil || cached != device.value {
		t.Fatalf("cached device = %+v, %v", cached, err)
	}
	capabilities.value.ObservedChannels[0] = 1
	if cached, err := client.Capabilities(waiter, 0); err != nil ||
		!slices.Equal(cached.ObservedChannels, []uint8{0}) {
		t.Fatalf("cached capabilities = %+v, %v", cached, err)
	}
	requireNoError(t, <-cameraErr)
}

func TestClientDiscoveryFailuresDoNotClosePreview(t *testing.T) {
	client, cameraErr := discoveryPipe(t, false, func(cameraConn net.Conn, cfg Config, aes cipherState, requests map[uint32]message) error {
		device := requests[commandDeviceInfo]
		if err := writeTestFrame(cameraConn, header{
			Command: commandDeviceInfo, Sequence: device.header.Sequence,
			ResponseCode: 500, Class: classOffset,
		}, nil, nil, aes, false); err != nil {
			return err
		}
		return servePreviewSession(cameraConn, cfg, aes, previewRoute{stream: StreamMain})
	})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	deviceDone := make(chan error, 1)
	capabilityDone := make(chan error, 1)
	go func() {
		_, err := client.DeviceInfo(ctx)
		deviceDone <- err
	}()
	go func() {
		_, err := client.Capabilities(ctx, 0)
		capabilityDone <- err
	}()
	var status *StatusError
	if err := <-deviceDone; !errors.As(err, &status) || status.Code != 500 {
		t.Fatalf("unexpected device failure: %v", err)
	}
	if err := <-capabilityDone; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected capability failure: %v", err)
	}

	previewCtx, previewCancel := context.WithTimeout(context.Background(), time.Second)
	defer previewCancel()
	preview, err := client.StartPreview(previewCtx, 0, StreamMain)
	if err != nil {
		t.Fatalf("preview after discovery failure: %v; camera: %v", err, <-cameraErr)
	}
	for _, kind := range []MediaKind{MediaInfo, MediaVideoI} {
		packet, err := preview.Read(previewCtx)
		if err != nil || packet.Kind != kind {
			t.Fatalf("unexpected preview packet: %+v, %v", packet, err)
		}
	}
	if err = preview.Close(); err != nil {
		t.Fatal(err)
	}
	requireNoError(t, <-cameraErr)
}

func discoveryPipe(t *testing.T, checkAbility bool, reply func(net.Conn, Config, cipherState, map[uint32]message) error) (*Client, <-chan error) {
	t.Helper()
	cam := newTestCamera(t, "admin", "password", nil)
	cameraErr := make(chan error, 1)
	go func() {
		defer cam.peer.Close()
		aes, err := serveLogin(cam.peer, cam.cfg)
		if err != nil {
			cameraErr <- err
			return
		}
		requests := make(map[uint32]message, 2)
		for range 2 {
			request, err := readTestMessage(cam.peer, cam.cfg.Limits, aes, false)
			if err != nil {
				cameraErr <- err
				return
			}
			if request.header.Command != commandDeviceInfo && request.header.Command != commandAbility {
				cameraErr <- fmt.Errorf("unexpected command %d", request.header.Command)
				return
			}
			if _, ok := requests[request.header.Command]; ok {
				cameraErr <- fmt.Errorf("duplicate command %d", request.header.Command)
				return
			}
			if checkAbility && request.header.Command == commandAbility &&
				(!strings.Contains(string(request.extension), "<userName>admin</userName>") ||
					!strings.Contains(string(request.extension), "<token>")) {
				cameraErr <- fmt.Errorf("invalid capability extension")
				return
			}
			requests[request.header.Command] = request
		}
		cameraErr <- reply(cam.peer, cam.cfg, aes, requests)
	}()
	return cam.client, cameraErr
}

func TestParseDeviceInfo(t *testing.T) {
	body := []byte(`<body><VersionInfo><type> E1 Zoom </type><itemNo>E340</itemNo>` +
		`<hardwareVersion>IPC_NT14</hardwareVersion><firmwareVersion>v3.2.0</firmwareVersion>` +
		`<name>private camera name</name><serialNumber>private serial</serialNumber></VersionInfo></body>`)
	value, err := parseDeviceInfo(body)
	requireNoError(t, err)
	if value.Type != "E1 Zoom" || value.Model != "E340" || value.DisplayModel() != "E340" ||
		value.Hardware != "IPC_NT14" || value.Firmware != "v3.2.0" {
		t.Fatalf("unexpected device information: %+v", value)
	}
	if strings.Contains(value.Type+value.Model+value.Hardware+value.Firmware, "private") {
		t.Fatalf("private fields escaped parser: %+v", value)
	}
}

func TestParseDeviceInfoFallbackAndLimits(t *testing.T) {
	value, err := parseDeviceInfo([]byte(`<body><VersionInfo><type>TrackFlex</type></VersionInfo></body>`))
	if err != nil || value.DisplayModel() != "TrackFlex" {
		t.Fatalf("fallback = %+v, %v", value, err)
	}
	for _, body := range [][]byte{
		make([]byte, maxDeviceInfoBody+1),
		[]byte(`<body/>`),
		[]byte(`<body><VersionInfo><type></type></VersionInfo></body>`),
		[]byte(`<body><VersionInfo><type>` + strings.Repeat("x", maxDeviceInfoField+1) +
			`</type></VersionInfo></body>`),
	} {
		if _, err = parseDeviceInfo(body); err == nil {
			t.Fatalf("accepted invalid device information of length %d", len(body))
		}
	}
}
