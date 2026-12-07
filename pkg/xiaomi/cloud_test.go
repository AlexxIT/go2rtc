package xiaomi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

type authTestTransport http.HandlerFunc

func (f authTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "account.xiaomi.com" {
		return nil, fmt.Errorf("unexpected host: %s", req.URL.Host)
	}

	w := httptest.NewRecorder()
	f(w, req)

	res := w.Result()
	res.Request = req

	return res, nil
}

func TestFinishAuth(t *testing.T) {
	tests := []struct {
		name    string
		skipURL string
	}{
		{"direct", ""},
		{"absolute", "https://account.xiaomi.com/skip"},
		{"relative", "/skip"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewCloud("xiaomiio")
			c.client.Transport = authTestTransport(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/location":
					// Credentials may be returned before the STS request.
					http.SetCookie(w, &http.Cookie{Name: "userId", Value: "42"})
					http.SetCookie(w, &http.Cookie{Name: "passToken", Value: "V1:pt"})
					w.Header().Set("Extension-Pragma", `{"ssecurity":"c2VjcmV0"}`)

					if tt.skipURL == "" {
						http.Redirect(w, r, "/sts", http.StatusFound)
					} else {
						http.Redirect(w, r, "/fe/confirm?skipUrl="+url.QueryEscape(tt.skipURL), http.StatusFound)
					}

				case "/fe/confirm":
					_, _ = w.Write([]byte("<html>confirm phone</html>"))

				case "/skip":
					http.Redirect(w, r, "/sts", http.StatusFound)

				case "/sts":
					http.SetCookie(w, &http.Cookie{Name: "cUserId", Value: "c42"})
					http.SetCookie(w, &http.Cookie{Name: "serviceToken", Value: "st"})
					_, _ = w.Write([]byte("ok"))

				default:
					t.Errorf("unexpected request: %s", r.URL)
					http.NotFound(w, r)
				}
			})

			require.NoError(t, c.finishAuth("https://account.xiaomi.com/location", true))

			require.Equal(t, "42", c.userID)
			require.Equal(t, "V1:pt", c.passToken)
			require.Equal(t, []byte("secret"), c.ssecurity)
			require.Equal(t, "userId=42; cUserId=c42; serviceToken=st", c.cookies)
		})
	}
}

func TestFinishAuthSkipOnce(t *testing.T) {
	var hits int

	c := NewCloud("xiaomiio")
	c.client.Transport = authTestTransport(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fe/confirm":
			_, _ = w.Write([]byte("<html>confirm phone</html>"))

		case "/skip":
			hits++
			http.Redirect(w, r, "/fe/confirm?skipUrl=/skip", http.StatusFound)

		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	})

	// The skipUrl endpoint redirects back to the same confirmation page.
	err := c.finishAuth("https://account.xiaomi.com/fe/confirm?skipUrl=/skip", true)

	require.Error(t, err)
	require.Equal(t, 1, hits)
}

func TestFinishAuthMissingCredentials(t *testing.T) {
	tests := []struct {
		name    string
		wantErr string
	}{
		{"userId", "xiaomi: missing userId or passToken"},
		{"passToken", "xiaomi: missing userId or passToken"},
		{"serviceToken", "xiaomi: missing serviceToken"},
		{"ssecurity", "xiaomi: missing ssecurity"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewCloud("xiaomiio")
			c.client.Transport = authTestTransport(func(w http.ResponseWriter, r *http.Request) {
				cookies := map[string]string{
					"userId":       "42",
					"passToken":    "V1:pt",
					"cUserId":      "c42",
					"serviceToken": "st",
				}

				delete(cookies, tt.name)

				for name, value := range cookies {
					http.SetCookie(w, &http.Cookie{Name: name, Value: value})
				}

				if tt.name != "ssecurity" {
					w.Header().Set("Extension-Pragma", `{"ssecurity":"c2VjcmV0"}`)
				}

				_, _ = w.Write([]byte("ok"))
			})

			err := c.finishAuth("https://account.xiaomi.com/sts", true)

			require.EqualError(t, err, tt.wantErr)
			require.Empty(t, c.cookies)
		})
	}
}

func TestLoginWithVerify(t *testing.T) {
	tests := []struct {
		name string
		flag string
	}{
		{"Phone", "4"},
		{"Email", "8"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewCloud("xiaomiio")
			c.auth = map[string]string{
				"flag":             tt.flag,
				"identity_session": "sess",
			}

			c.client.Transport = authTestTransport(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/identity/auth/verify" + tt.name:
					require.Equal(t, http.MethodPost, r.Method)

					query := r.URL.Query()

					require.Equal(t, tt.flag, query.Get("_flag"))
					require.Equal(t, "123456", query.Get("ticket"))
					require.Equal(t, "false", query.Get("trust"))
					require.Equal(t, "true", query.Get("_json"))

					cookie, err := r.Cookie("identity_session")
					require.NoError(t, err)
					require.Equal(t, "sess", cookie.Value)

					_, _ = w.Write([]byte(`&&&START&&&{"location":"https://account.xiaomi.com/sts"}`))

				case "/sts":
					http.SetCookie(w, &http.Cookie{Name: "userId", Value: "42"})
					http.SetCookie(w, &http.Cookie{Name: "passToken", Value: "V1:pt"})
					http.SetCookie(w, &http.Cookie{Name: "cUserId", Value: "c42"})
					http.SetCookie(w, &http.Cookie{Name: "serviceToken", Value: "st"})
					w.Header().Set("Extension-Pragma", `{"ssecurity":"c2VjcmV0"}`)
					_, _ = w.Write([]byte("ok"))

				default:
					t.Errorf("unexpected request: %s", r.URL)
					http.NotFound(w, r)
				}
			})

			require.NoError(t, c.LoginWithVerify("123456"))

			userID, passToken := c.UserToken()
			require.Equal(t, "42", userID)
			require.Equal(t, "V1:pt", passToken)
			require.Equal(t, []byte("secret"), c.ssecurity)
			require.Equal(t, "userId=42; cUserId=c42; serviceToken=st", c.cookies)
			require.Nil(t, c.auth)
		})
	}
}

func TestLoginWithVerifyFallback(t *testing.T) {
	var hits int

	c := NewCloud("xiaomiio")
	c.auth = map[string]string{
		"flag":             "4",
		"identity_session": "sess",
	}

	c.client.Transport = authTestTransport(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/identity/auth/verifyPhone":
			_, _ = w.Write([]byte(`&&&START&&&{"location":"https://account.xiaomi.com/location"}`))

		case "/location":
			// Verification returns a pass token but no service token.
			http.SetCookie(w, &http.Cookie{Name: "userId", Value: "42"})
			http.SetCookie(w, &http.Cookie{Name: "passToken", Value: "V1:pt"})

		case "/pass/serviceLogin":
			hits++

			userID, err := r.Cookie("userId")
			require.NoError(t, err)
			require.Equal(t, "42", userID.Value)

			passToken, err := r.Cookie("passToken")
			require.NoError(t, err)
			require.Equal(t, "V1:pt", passToken.Value)

			_, _ = w.Write([]byte(`&&&START&&&{
				"passToken":"V1:pt",
				"ssecurity":"c2VjcmV0",
				"location":"https://account.xiaomi.com/sts"
			}`))

		case "/sts":
			http.SetCookie(w, &http.Cookie{Name: "userId", Value: "42"})
			http.SetCookie(w, &http.Cookie{Name: "cUserId", Value: "c42"})
			http.SetCookie(w, &http.Cookie{Name: "serviceToken", Value: "st"})
			_, _ = w.Write([]byte("ok"))

		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	})

	require.NoError(t, c.LoginWithVerify("123456"))

	require.Equal(t, 1, hits)
	require.Equal(t, "42", c.userID)
	require.Equal(t, "V1:pt", c.passToken)
	require.Equal(t, []byte("secret"), c.ssecurity)
	require.Equal(t, "userId=42; cUserId=c42; serviceToken=st", c.cookies)
}

func TestAuthStartUnsupportedFlag(t *testing.T) {
	c := NewCloud("xiaomiio")
	c.auth = map[string]string{}

	c.client.Transport = authTestTransport(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/identity/list", r.URL.Path)
		_, _ = w.Write([]byte(`&&&START&&&{"code":2,"flag":16}`))
	})

	err := c.authStart("https://account.xiaomi.com/fe/service/identity/authStart")

	require.EqualError(t, err, "xiaomi: unsupported verify flag: 16")
}

func TestRequestUnauthorized(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			c := NewCloud("xiaomiio")
			c.client.Transport = authTestTransport(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
			_, err := c.Request("https://account.xiaomi.com", "/test", "{}", nil)
			require.Error(t, err)
			if status == http.StatusUnauthorized {
				require.ErrorIs(t, err, ErrUnauthorized)
				require.Contains(t, err.Error(), "401 Unauthorized")
			} else {
				require.NotErrorIs(t, err, ErrUnauthorized)
				require.EqualError(t, err, fmt.Sprintf("%d %s", status, http.StatusText(status)))
			}
		})
	}
}
