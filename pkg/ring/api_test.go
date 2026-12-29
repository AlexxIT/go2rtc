package ring

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestGenerateHardwareID(t *testing.T) {
	id := generateHardwareID()
	if err := uuid.Validate(id); err != nil {
		t.Fatal(err)
	}
	if id == generateHardwareID() {
		t.Fatal("hardware ID must be different for every login")
	}
}

func TestNewRestClientExpiredToken(t *testing.T) {
	refreshToken := encodeAuthConfig(&AuthConfig{RT: "original", HID: "hid"})

	for _, tt := range []struct {
		name  string
		auth  any
		reuse bool
	}{
		{"refresh token keeps the rotated token", RefreshTokenAuth{RefreshToken: refreshToken}, true},
		{"email starts a new login", EmailAuth{Email: "user@example.com", Password: "password"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client, err := NewRestClient(tt.auth, nil)
			if err != nil {
				t.Fatal(err)
			}

			client.authToken = &AuthTokenResponse{}
			client.authConfig = &AuthConfig{RT: "rotated", HID: client.hardwareID}
			client.tokenExpiry = time.Now().Add(-time.Minute)

			cached, err := NewRestClient(tt.auth, nil)
			if err != nil {
				t.Fatal(err)
			}
			if reuse := cached == client; reuse != tt.reuse {
				t.Fatalf("reuse = %v, want %v", reuse, tt.reuse)
			}
		})
	}
}
