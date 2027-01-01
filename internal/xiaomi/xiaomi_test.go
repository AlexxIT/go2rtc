package xiaomi

import (
	"errors"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/xiaomi"
	"github.com/rs/zerolog"
)

var errUnauthorized = &xiaomi.StatusError{Code: 401, Status: "401 Unauthorized"}

func setupFakeCloud(t *testing.T, answer func(cloud *xiaomi.Cloud, call int) ([]byte, error)) (logins *int) {
	t.Helper()

	oldLogin, oldDo := loginWithToken, cloudDo
	t.Cleanup(func() {
		loginWithToken, cloudDo = oldLogin, oldDo
		clouds = nil
		tokens = nil
	})

	log = zerolog.Nop()
	clouds = nil
	tokens = map[string]string{"123": "V1:pass"}

	logins = new(int)
	loginWithToken = func(userID, token string) (*xiaomi.Cloud, error) {
		if token != "V1:pass" {
			t.Fatalf("login with token %q", token)
		}
		*logins++
		return xiaomi.NewCloud(AppXiaomiHome), nil
	}

	calls := 0
	cloudDo = func(cloud *xiaomi.Cloud, baseURL, apiURL, params string) ([]byte, error) {
		calls++
		return answer(cloud, calls)
	}
	return logins
}

func TestCloudRequestLogsInAgainAfterExpiredSession(t *testing.T) {
	var first *xiaomi.Cloud
	logins := setupFakeCloud(t, func(cloud *xiaomi.Cloud, call int) ([]byte, error) {
		if call == 1 {
			first = cloud
			return nil, errUnauthorized
		}
		if cloud == first {
			t.Fatal("retry must use a fresh session")
		}
		return []byte(`{"ok":1}`), nil
	})

	res, err := cloudRequest("123", "cn", "/v2/device/miss_get_vendor", "{}")
	if err != nil || string(res) != `{"ok":1}` {
		t.Fatalf("got %q, %v", res, err)
	}
	if *logins != 2 {
		t.Fatalf("logins = %d, want 2", *logins)
	}

	// the fresh session stays cached
	if _, err = cloudRequest("123", "cn", "/x", "{}"); err != nil {
		t.Fatal(err)
	}
	if *logins != 2 {
		t.Fatalf("logins = %d, want 2", *logins)
	}
}

func TestCloudRequestRetriesOnlyOnce(t *testing.T) {
	logins := setupFakeCloud(t, func(*xiaomi.Cloud, int) ([]byte, error) {
		return nil, errUnauthorized
	})

	if _, err := cloudRequest("123", "cn", "/x", "{}"); err == nil || err.Error() != "401 Unauthorized" {
		t.Fatalf("err = %v", err)
	}
	if *logins != 2 {
		t.Fatalf("logins = %d, want 2", *logins)
	}
}

func TestCloudRequestKeepsSessionOnOtherErrors(t *testing.T) {
	logins := setupFakeCloud(t, func(*xiaomi.Cloud, int) ([]byte, error) {
		return nil, errors.New("xiaomi: no available vendor support")
	})

	for i := 0; i < 2; i++ {
		if _, err := cloudRequest("123", "cn", "/x", "{}"); err == nil {
			t.Fatal("want error")
		}
	}
	if *logins != 1 {
		t.Fatalf("logins = %d, want 1", *logins)
	}
}

func TestIsAuthError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{errUnauthorized, true},
		{&xiaomi.StatusError{Code: 403, Status: "403 Forbidden"}, true},
		{&xiaomi.StatusError{Code: 500, Status: "500 Internal Server Error"}, false},
		{errors.New("401 Unauthorized"), false},
	} {
		if got := xiaomi.IsAuthError(tc.err); got != tc.want {
			t.Errorf("IsAuthError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
