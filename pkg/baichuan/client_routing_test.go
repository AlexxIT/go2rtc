package baichuan

import (
	"errors"
	"testing"
	"time"
)

func TestClientStartPreviewZeroedError(t *testing.T) {
	cam := newTestCamera(t, "", "", nil)
	cam.client.logged = true
	requireNoError(t, cam.peer.SetDeadline(time.Now().Add(time.Second)))
	result := make(chan error, 1)
	go func() {
		_, err := cam.client.StartPreview(t.Context(), 3, StreamSub)
		result <- err
	}()
	req, err := readFrame(cam.peer, cam.cfg.Limits)
	requireNoError(t, err)
	if req.header.Command != commandPreview || req.header.Channel != 3 || req.header.Stream != 1 {
		t.Fatalf("unexpected preview request: %+v", req.header)
	}
	requireNoError(t, writeTestFrame(cam.peer, header{
		Command: commandPreview, Sequence: req.header.Sequence, ResponseCode: 400,
	}, nil, []byte("<body/>"), cipherState{}, false))
	select {
	case err = <-result:
		var status *StatusError
		if !errors.As(err, &status) || status.Code != 400 {
			t.Fatalf("preview error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("preview waited instead of returning the matching status")
	}
	if cam.client.getPreview(req.header) != nil {
		t.Fatal("failed preview retained its route")
	}
}
