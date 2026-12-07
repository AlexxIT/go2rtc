package xiaomi

import (
	"crypto/rc4"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xiaomi"
	"github.com/stretchr/testify/require"
)

type cloudTestTransport func(*http.Request) (*http.Response, error)

func (f cloudTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type cloudServer struct {
	apiMessage      string
	logins          atomic.Int32
	requests        atomic.Int32
	rejectLogin     atomic.Bool
	rejectRequests  atomic.Bool
	networkFailures atomic.Int32
	apiStatus       atomic.Int32
	onLogin         func(*http.Request)
	onRequest       func(*http.Request)
}

func setupCloudServer(t *testing.T) *cloudServer {
	t.Helper()
	oldTransport := http.DefaultTransport
	oldClouds, oldTokens := clouds, tokens
	clouds = map[string]*cloudSession{}
	tokens = map[string]string{"42": "token", "43": "token"}
	server := &cloudServer{}
	http.DefaultTransport = cloudTestTransport(server.serve)
	t.Cleanup(func() { http.DefaultTransport = oldTransport; clouds, tokens = oldClouds, oldTokens })
	return server
}

func (s *cloudServer) serve(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	switch r.URL.Path {
	case "/pass/serviceLogin":
		n := s.logins.Add(1)
		if s.onLogin != nil {
			s.onLogin(r)
		}
		if s.networkFailures.Add(-1) >= 0 {
			return nil, fmt.Errorf("simulated network failure")
		}
		if s.rejectLogin.Load() {
			_, _ = w.Write([]byte(`&&&START&&&{"code":70016}`))
		} else {
			_, _ = fmt.Fprintf(w, `&&&START&&&{"ssecurity":"c2VjcmV0","location":"https://account.xiaomi.com/sts?session=%d"}`, n)
		}
	case "/sts":
		http.SetCookie(w, &http.Cookie{Name: "serviceToken", Value: r.URL.Query().Get("session")})
		http.SetCookie(w, &http.Cookie{Name: "cUserId", Value: "c42"})
	case "/app/test":
		s.requests.Add(1)
		if s.onRequest != nil {
			s.onRequest(r)
		}
		cookie, _ := r.Cookie("serviceToken")
		switch {
		case s.apiStatus.Load() != 0:
			w.WriteHeader(int(s.apiStatus.Load()))
		case s.rejectRequests.Load() || cookie == nil || cookie.Value == "1":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			if err := r.ParseForm(); err != nil {
				return nil, err
			}
			nonce, err := base64.StdEncoding.DecodeString(r.Form.Get("_nonce"))
			if err != nil {
				return nil, err
			}
			key := sha256.Sum256(append([]byte("secret"), nonce...))
			cipher, err := rc4.NewCipher(key[:])
			if err != nil {
				return nil, err
			}
			discard := make([]byte, 1024)
			cipher.XORKeyStream(discard, discard)
			body := []byte(`{"code":0,"result":{"ok":true}}`)
			if s.apiMessage != "" {
				body = []byte(fmt.Sprintf(`{"code":1,"message":%q}`, s.apiMessage))
			}
			cipher.XORKeyStream(body, body)
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(body)))
		}
	default:
		return nil, fmt.Errorf("unexpected test request: %s", r.URL)
	}
	res := w.Result()
	res.Request = r
	return res, nil
}

func TestCloudRefresh(t *testing.T) {
	s := setupCloudServer(t)
	result, err := cloudRequest("42", "cn", "/test", "{}")
	require.NoError(t, err)
	require.JSONEq(t, `{"ok":true}`, string(result))
	require.EqualValues(t, 2, s.logins.Load())
	require.EqualValues(t, 2, s.requests.Load())
}

func TestCloudConcurrentRefresh(t *testing.T) {
	s := setupCloudServer(t)
	const callers = 20
	var oldRequests atomic.Int32
	allOld := make(chan struct{})
	s.onRequest = func(r *http.Request) {
		cookie, _ := r.Cookie("serviceToken")
		if cookie.Value == "1" {
			if oldRequests.Add(1) == callers {
				close(allOld)
			}
			select {
			case <-allOld:
			case <-time.After(5 * time.Second):
			}
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Go(func() { _, err := cloudRequest("42", "cn", "/test", "{}"); errs <- err })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, callers, oldRequests.Load())
	require.EqualValues(t, 2, s.logins.Load())
}

func TestCloudLoginFailureCooldown(t *testing.T) {
	s := setupCloudServer(t)
	s.rejectLogin.Store(true)
	_, first := getCloud("42", nil)
	require.Error(t, first)
	for range 10 {
		_, err := getCloud("42", nil)
		require.Equal(t, first, err)
	}
	require.EqualValues(t, 1, s.logins.Load())
	session := getCloudSession("42")
	session.retryAt = time.Now().Add(-time.Second)
	_, err := getCloud("42", nil)
	require.Error(t, err)
	require.InDelta(t, 2*time.Minute, float64(time.Until(session.retryAt)), float64(time.Second))
	s.rejectLogin.Store(false)
	session.retryAt = time.Now().Add(-time.Second)
	_, err = getCloud("42", nil)
	require.NoError(t, err)
	require.EqualValues(t, 3, s.logins.Load())
}

func TestCloudRepeatedUnauthorizedBackoff(t *testing.T) {
	s := setupCloudServer(t)
	s.rejectRequests.Store(true)
	_, err := cloudRequest("42", "cn", "/test", "{}")
	require.ErrorIs(t, err, xiaomi.ErrUnauthorized)
	for range 10 {
		_, err = cloudRequest("42", "cn", "/test", "{}")
		require.ErrorIs(t, err, xiaomi.ErrUnauthorized)
	}
	require.EqualValues(t, 2, s.logins.Load())
	session := getCloudSession("42")
	require.Equal(t, time.Minute, session.delay)
	for range 6 {
		session.retryAt = time.Now().Add(-time.Second)
		_, err = cloudRequest("42", "cn", "/test", "{}")
		require.ErrorIs(t, err, xiaomi.ErrUnauthorized)
	}
	require.Equal(t, cloudMaxDelay, session.delay)
	session.lastReset = time.Now().Add(-3 * cloudMaxDelay)
	session.retryAt = time.Now().Add(-time.Second)
	s.rejectRequests.Store(false)
	_, err = cloudRequest("42", "cn", "/test", "{}")
	require.NoError(t, err)
	// Force a normal expiry after the previous session has been healthy.
	_, err = getCloud("42", session.cloud)
	require.NoError(t, err)
	require.Equal(t, cloudRetryDelay, session.delay)
}

func TestCloudNonAuthErrorDoesNotRefresh(t *testing.T) {
	s := setupCloudServer(t)
	s.apiStatus.Store(http.StatusServiceUnavailable)
	_, err := cloudRequest("42", "cn", "/test", "{}")
	require.EqualError(t, err, "503 Service Unavailable")
	require.EqualValues(t, 1, s.logins.Load())
	require.EqualValues(t, 1, s.requests.Load())
}

func TestCloudNetworkLoginRetry(t *testing.T) {
	s := setupCloudServer(t)
	s.networkFailures.Store(1)
	_, err := getCloud("42", nil)
	require.NoError(t, err)
	require.EqualValues(t, 2, s.logins.Load())
}

func TestCloudNetworkLoginRetryBound(t *testing.T) {
	s := setupCloudServer(t)
	s.networkFailures.Store(10)
	_, err := getCloud("42", nil)
	require.Error(t, err)
	_, err = getCloud("42", nil)
	require.Error(t, err)
	require.EqualValues(t, 2, s.logins.Load())
}

func TestCloudAccountsLoginIndependently(t *testing.T) {
	s := setupCloudServer(t)
	blocked, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	s.onLogin = func(r *http.Request) {
		cookie, _ := r.Cookie("userId")
		if cookie.Value == "42" {
			close(blocked)
			<-release
		}
	}
	first := make(chan error, 1)
	go func() { _, err := getCloud("42", nil); first <- err }()
	<-blocked
	second := make(chan error, 1)
	go func() { _, err := getCloud("43", nil); second <- err }()
	select {
	case err := <-second:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		unblock()
		<-first
		<-second
		t.Fatal("one account blocked another account's login")
	}
	unblock()
	require.NoError(t, <-first)
}

func TestCloudExplicitLoginClearsCooldown(t *testing.T) {
	s := setupCloudServer(t)
	s.rejectLogin.Store(true)
	_, err := getCloud("42", nil)
	require.Error(t, err)
	fresh := xiaomi.NewCloud(AppXiaomiHome)
	setCloudCredentials("42", "token", fresh)
	actual, err := getCloud("42", nil)
	require.NoError(t, err)
	require.Same(t, fresh, actual)
	session := getCloudSession("42")
	require.True(t, session.retryAt.IsZero())
	require.Zero(t, session.delay)
	require.EqualValues(t, 1, s.logins.Load())
}

func TestCloudStaleFailureKeepsNewSession(t *testing.T) {
	setupCloudServer(t)
	old, err := getCloud("42", nil)
	require.NoError(t, err)
	fresh, err := getCloud("42", old)
	require.NoError(t, err)
	actual, err := getCloud("42", old)
	require.NoError(t, err)
	require.NotSame(t, old, fresh)
	require.Same(t, fresh, actual)
}

func TestCloudBusinessErrorContaining401DoesNotRefresh(t *testing.T) {
	s := setupCloudServer(t)
	// Session 1 is intentionally expired in the fake server; use session 2.
	s.logins.Store(1)
	s.apiMessage = "device 401 is unavailable"
	_, err := cloudRequest("42", "cn", "/test", "{}")
	require.EqualError(t, err, "xiaomi: device 401 is unavailable")
	require.EqualValues(t, 2, s.logins.Load())
	require.EqualValues(t, 1, s.requests.Load())
}

func TestCloudConcurrentFailedRefresh(t *testing.T) {
	s := setupCloudServer(t)
	old, err := getCloud("42", nil)
	require.NoError(t, err)
	s.rejectLogin.Store(true)
	const callers = 20
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Go(func() { _, err := getCloud("42", old); errs <- err })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.Error(t, err)
	}
	require.EqualValues(t, 2, s.logins.Load())
}
