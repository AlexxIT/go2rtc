package xiaomi

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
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

			if err := c.finishAuth("https://account.xiaomi.com/location", true); err != nil {
				t.Fatal(err)
			}

			if got := c.userID; got != "42" {
				t.Fatalf("c.userID = %q, want %q", got, "42")
			}
			if got := c.passToken; got != "V1:pt" {
				t.Fatalf("c.passToken = %q, want %q", got, "V1:pt")
			}
			if want, got := []byte("secret"), c.ssecurity; !bytes.Equal(got, want) {
				t.Fatalf("c.ssecurity = %x, want %x", got, want)
			}
			if got := c.cookies; got != "userId=42; cUserId=c42; serviceToken=st" {
				t.Fatalf("c.cookies = %q, want %q", got, "userId=42; cUserId=c42; serviceToken=st")
			}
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

	if err == nil {
		t.Fatal("finishAuth succeeded unexpectedly")
	}
	if got := hits; got != 1 {
		t.Fatalf("hits = %v, want %v", got, 1)
	}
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

			if err, want := err, tt.wantErr; err == nil || err.Error() != want {
				t.Fatalf("error = %v, want %v", err, want)
			}
			if got := len(c.cookies); got != 0 {
				t.Fatalf("len(c.cookies) = %v, want %v", got, 0)
			}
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
					if got := r.Method; got != http.MethodPost {
						t.Fatalf("r.Method = %q, want %q", got, http.MethodPost)
					}

					query := r.URL.Query()

					if want, got := tt.flag, query.Get("_flag"); got != want {
						t.Fatalf("query.Get(\"_flag\") = %q, want %q", got, want)
					}
					if got := query.Get("ticket"); got != "123456" {
						t.Fatalf("query.Get(\"ticket\") = %q, want %q", got, "123456")
					}
					if got := query.Get("trust"); got != "false" {
						t.Fatalf("query.Get(\"trust\") = %q, want %q", got, "false")
					}
					if got := query.Get("_json"); got != "true" {
						t.Fatalf("query.Get(\"_json\") = %q, want %q", got, "true")
					}

					cookie, err := r.Cookie("identity_session")
					if err != nil {
						t.Fatal(err)
					}
					if got := cookie.Value; got != "sess" {
						t.Fatalf("cookie.Value = %q, want %q", got, "sess")
					}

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

			if err := c.LoginWithVerify("123456"); err != nil {
				t.Fatal(err)
			}

			userID, passToken := c.UserToken()
			if got := userID; got != "42" {
				t.Fatalf("userID = %q, want %q", got, "42")
			}
			if got := passToken; got != "V1:pt" {
				t.Fatalf("passToken = %q, want %q", got, "V1:pt")
			}
			if want, got := []byte("secret"), c.ssecurity; !bytes.Equal(got, want) {
				t.Fatalf("c.ssecurity = %x, want %x", got, want)
			}
			if got := c.cookies; got != "userId=42; cUserId=c42; serviceToken=st" {
				t.Fatalf("c.cookies = %q, want %q", got, "userId=42; cUserId=c42; serviceToken=st")
			}
			if got := c.auth; got != nil {
				t.Fatalf("c.auth = %v, want nil", got)
			}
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
			if err != nil {
				t.Fatal(err)
			}
			if got := userID.Value; got != "42" {
				t.Fatalf("userID.Value = %q, want %q", got, "42")
			}

			passToken, err := r.Cookie("passToken")
			if err != nil {
				t.Fatal(err)
			}
			if got := passToken.Value; got != "V1:pt" {
				t.Fatalf("passToken.Value = %q, want %q", got, "V1:pt")
			}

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

	if err := c.LoginWithVerify("123456"); err != nil {
		t.Fatal(err)
	}

	if got := hits; got != 1 {
		t.Fatalf("hits = %v, want %v", got, 1)
	}
	if got := c.userID; got != "42" {
		t.Fatalf("c.userID = %q, want %q", got, "42")
	}
	if got := c.passToken; got != "V1:pt" {
		t.Fatalf("c.passToken = %q, want %q", got, "V1:pt")
	}
	if want, got := []byte("secret"), c.ssecurity; !bytes.Equal(got, want) {
		t.Fatalf("c.ssecurity = %x, want %x", got, want)
	}
	if got := c.cookies; got != "userId=42; cUserId=c42; serviceToken=st" {
		t.Fatalf("c.cookies = %q, want %q", got, "userId=42; cUserId=c42; serviceToken=st")
	}
}

func TestAuthStartUnsupportedFlag(t *testing.T) {
	c := NewCloud("xiaomiio")
	c.auth = map[string]string{}

	c.client.Transport = authTestTransport(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Path; got != "/identity/list" {
			t.Fatalf("r.URL.Path = %q, want %q", got, "/identity/list")
		}
		_, _ = w.Write([]byte(`&&&START&&&{"code":2,"flag":16}`))
	})

	err := c.authStart("https://account.xiaomi.com/fe/service/identity/authStart")

	if err, want := err, "xiaomi: unsupported verify flag: 16"; err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestLoginWithVerifyRedirectOrder(t *testing.T) {
	for _, tt := range []struct {
		name        string
		first, last string
	}{
		{"issued", "", "fixture"},
		{"cleared", "fixture", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := NewCloud("xiaomiio")
			c.auth = map[string]string{"flag": "4"}
			c.client.Transport = authTestTransport(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/identity/auth/verifyPhone":
					_, _ = w.Write([]byte(`&&&START&&&{"location":"https://account.xiaomi.com/start"}`))
				case "/start":
					http.SetCookie(w, &http.Cookie{Name: "passToken", Value: tt.first, Path: "/"})
					http.Redirect(w, r, "/finish", http.StatusFound)
				case "/finish":
					http.SetCookie(w, &http.Cookie{Name: "passToken", Value: tt.last, Path: "/"})
					http.SetCookie(w, &http.Cookie{Name: "userId", Value: "fixture"})
					http.SetCookie(w, &http.Cookie{Name: "serviceToken", Value: "fixture"})
					w.Header().Set("Extension-Pragma", `{"ssecurity":"AQ=="}`)
				default:
					t.Fatal("unexpected request")
				}
			})

			err := c.LoginWithVerify("fixture")
			if tt.last == "" {
				if err == nil || err.Error() != "xiaomi: missing userId or passToken" || c.cookies != "" {
					t.Fatal("expected rejection after cookie was cleared")
				}
			} else if err != nil || c.passToken != tt.last {
				t.Fatal("expected successful login with the latest cookie")
			}
		})
	}
}

func TestLoginWithVerifyRejected(t *testing.T) {
	c := NewCloud("xiaomiio")
	c.auth = map[string]string{"flag": "4"}
	c.client.Transport = authTestTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/identity/auth/verifyPhone" {
			t.Fatal("unexpected follow-up request")
		}
		_, _ = w.Write([]byte(`&&&START&&&{"code":70014}`))
	})
	if err := c.LoginWithVerify("fixture"); err == nil || err.Error() != `xiaomi: {"code":70014}` || c.cookies != "" {
		t.Fatal("expected rejection without login")
	}
}
