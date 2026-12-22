package xiaomi

import (
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xiaomi"
)

const (
	cloudRetryDelay = time.Minute
	cloudMaxDelay   = 30 * time.Minute
)

var tokens map[string]string
var clouds = map[string]*cloudSession{}
var cloudsMu sync.Mutex

type cloudSession struct {
	mu        sync.Mutex
	cloud     *xiaomi.Cloud
	err       error
	retryAt   time.Time
	lastReset time.Time
	delay     time.Duration
}

func getCloudSession(userID string) *cloudSession {
	cloudsMu.Lock()
	defer cloudsMu.Unlock()
	if clouds[userID] == nil {
		clouds[userID] = &cloudSession{}
	}
	return clouds[userID]
}

// Only callers for the same account wait for its login. The global mutex is
// never held during network requests or the network retry delay.
func getCloud(userID string, stale *xiaomi.Cloud) (*xiaomi.Cloud, error) {
	s := getCloudSession(userID)
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if stale != nil && s.cloud == stale {
		if now.Before(s.retryAt) {
			return nil, xiaomi.ErrUnauthorized
		}
		// A late 401 from an old request must not discard a newer session.
		s.cloud = nil
		if s.lastReset.IsZero() || now.Sub(s.lastReset) >= 2*cloudMaxDelay {
			s.delay = cloudRetryDelay
		} else {
			s.delay = min(s.delay*2, cloudMaxDelay)
		}
		s.lastReset = now
		log.Debug().Dur("retry_delay", s.delay).Msg("xiaomi: session expired, logging in again")
	}
	if s.cloud != nil {
		return s.cloud, nil
	}
	if now.Before(s.retryAt) {
		return nil, s.err
	}

	cloudsMu.Lock()
	token := tokens[userID]
	cloudsMu.Unlock()
	cloud, err := loginCloud(userID, token)
	if err != nil {
		if s.delay == 0 {
			s.delay = cloudRetryDelay
		}
		s.err = err
		s.retryAt = time.Now().Add(s.delay)
		s.delay = min(s.delay*2, cloudMaxDelay)
		log.Debug().Dur("retry_delay", time.Until(s.retryAt)).Msg("xiaomi: login failed, cooling down")
		return nil, err
	}
	s.cloud = cloud
	s.err = nil
	// Normal expiry can refresh immediately. If a replacement is immediately
	// rejected too, wait before replacing it again to avoid a login storm.
	if !s.lastReset.IsZero() {
		s.retryAt = time.Now().Add(s.delay)
	} else {
		s.retryAt = time.Time{}
	}
	return cloud, nil
}

func loginCloud(userID, token string) (*xiaomi.Cloud, error) {
	for attempt := 0; ; attempt++ {
		cloud := xiaomi.NewCloud(AppXiaomiHome)
		err := cloud.LoginWithToken(userID, token)
		if err == nil {
			return cloud, nil
		}
		var networkError *url.Error
		if attempt == 1 || !errors.As(err, &networkError) {
			return nil, err
		}
		log.Debug().Msg("xiaomi: login network error, retrying once")
		time.Sleep(time.Second)
	}
}

func cloudRequest(userID, region, apiURL, params string) ([]byte, error) {
	cloud, err := getCloud(userID, nil)
	if err != nil {
		return nil, err
	}
	res, err := cloud.Request(GetBaseURL(region), apiURL, params, nil)
	if !errors.Is(err, xiaomi.ErrUnauthorized) {
		return res, err
	}
	cloud, err = getCloud(userID, cloud)
	if err != nil {
		return nil, err
	}
	// Retry the original request at most once, even if the new session fails.
	return cloud.Request(GetBaseURL(region), apiURL, params, nil)
}

// An explicit login replaces the cached session and clears any cooldown,
// including when Xiaomi returns the same pass token as before.
func setCloudCredentials(userID, token string, cloud *xiaomi.Cloud) {
	s := getCloudSession(userID)
	s.mu.Lock()
	defer s.mu.Unlock()
	cloudsMu.Lock()
	if tokens == nil {
		tokens = map[string]string{}
	}
	tokens[userID] = token
	cloudsMu.Unlock()
	s.cloud = cloud
	s.err = nil
	s.retryAt = time.Time{}
	s.lastReset = time.Time{}
	s.delay = 0
}
