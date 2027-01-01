package camera

import (
	"crypto/sha256"
	"fmt"

	"github.com/AlexxIT/go2rtc/pkg/hap"
)

// SessionStore tracks reservations independently of the transport.
// A busy result means another live session holds the slot.
type SessionStore interface {
	TryLockSession(key string) (lock SessionLock, busy bool)
}

// SessionLock protects a slot from local reclamation until Close.
type SessionLock interface {
	Owns(id string) bool
	Save(id string) error
	Close()
}

func (s *Stream) recoverStaleStreams(acc *hap.Accessory) bool {
	if s.sessionStore == nil {
		return false
	}
	released := false
	for _, service := range acc.Services {
		statusChar := service.GetCharacter(TypeStreamingStatus)
		var status StreamingStatus
		if statusChar == nil || statusChar.ReadTLV8(&status) != nil || status.Status != StreamingStatusInUse {
			continue
		}
		if s.recoverStaleStream(service) {
			released = true
		}
	}
	return released
}

func (s *Stream) recoverStaleStream(service *hap.Service) bool {
	lock, _ := s.lockSession(service.IID)
	if lock == nil {
		return false
	}
	defer lock.Close()

	endpoints := service.GetCharacter(TypeSetupEndpoints)
	var setup SetupEndpointsResponse
	if endpoints == nil || endpoints.ReadTLV8(&setup) != nil || setup.Status != 0 ||
		len(setup.SessionID) != 16 || !lock.Owns(setup.SessionID) {
		return false
	}
	// Some accessories omit the selected ID when a reservation never started.
	// If they do report it, require it to agree with the setup response.
	selected := service.GetCharacter(TypeSelectedStreamConfiguration)
	var config SelectedStreamConfiguration
	if selected == nil {
		return false
	}
	if selected.ReadTLV8(&config) == nil && config.Control.SessionID != "" && config.Control.SessionID != setup.SessionID {
		return false
	}
	return s.endSession(service, setup.SessionID) == nil
}

func (s *Stream) lockSession(iid uint64) (SessionLock, bool) {
	if s.sessionStore == nil {
		return nil, false
	}
	c := s.client
	key := sha256.Sum256(fmt.Appendf(nil, "%q/%x/%q/%x/%d", c.DeviceID, c.DevicePublic, c.ClientID, sha256.Sum256(c.ClientPrivate), iid))
	return s.sessionStore.TryLockSession(fmt.Sprintf("%x", key))
}
