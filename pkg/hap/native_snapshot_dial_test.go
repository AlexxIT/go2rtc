package hap

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDialFailureClosesSnapshotConnection(t *testing.T) {
	_, private, _ := ed25519.GenerateKey(rand.Reader)
	closed := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			closed <- err
			return
		}
		defer conn.Close()
		_, _ = io.CopyN(io.Discard, rw, r.ContentLength)
		if err = WriteResponse(rw.Writer, http.StatusOK, MimeTLV8, []byte{6, 1, 1}); err != nil {
			closed <- err
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		_, err = rw.ReadByte()
		closed <- err
	}))
	defer server.Close()
	source := fmt.Sprintf("homekit://%s?device_id=fixture&client_id=fixture&client_private=%x", strings.TrimPrefix(server.URL, "http://"), private)
	if client, err := Dial(source); err == nil || client != nil {
		t.Fatal("invalid verification was accepted")
	}
	select {
	case err := <-closed:
		if err != io.EOF {
			t.Fatalf("failed verification left socket open: %T", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not observe connection close")
	}
}

func TestDialVerificationTimeoutClosesSnapshotConnection(t *testing.T) {
	_, private, _ := ed25519.GenerateKey(rand.Reader)
	closed := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			closed <- err
			return
		}
		defer conn.Close()
		_, _ = io.CopyN(io.Discard, rw, r.ContentLength)
		_ = conn.SetReadDeadline(time.Now().Add(ConnDeadline + 2*time.Second))
		_, err = rw.ReadByte()
		closed <- err
	}))
	defer server.Close()
	source := fmt.Sprintf("homekit://%s?device_id=fixture&client_id=fixture&client_private=%x", strings.TrimPrefix(server.URL, "http://"), private)
	if client, err := Dial(source); err == nil || client != nil {
		t.Fatal("unanswered verification was accepted")
	}
	select {
	case err := <-closed:
		if err != io.EOF {
			t.Fatalf("timed out verification left socket open: %T", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out verification did not close connection")
	}
}
