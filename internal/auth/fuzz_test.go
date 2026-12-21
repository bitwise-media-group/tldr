// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package auth

// Fuzzing what a client controls before it has signed in: the return path a
// sign-in redirects back to, and the cookies. Seeds run with the unit tests;
// to explore one:
//
//	make fuzz FUZZ=FuzzSafeReturn FUZZ_PKG=./internal/auth FUZZTIME=1m

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func FuzzSafeReturn(f *testing.F) {
	for _, s := range []string{
		"/", "/docs/", "/docs/a?b=c", "//evil.example", "/\\evil.example", "https://evil.example/",
		"/%2F%2Fevil.example", "/docs/\t/x", "javascript:alert(1)", "/_/auth/callback?x", "/_/auth/login?return=/",
		"/docs/@evil.example", "/docs/../../", "\\\\evil", "/a#frag", "/" + strings.Repeat("a", 2048),
	} {
		f.Add(s)
	}
	base, _ := url.Parse("https://docs.example.com/")
	f.Fuzz(func(t *testing.T, in string) {
		out := SafeReturn(in)
		if out == "/" {
			return
		}
		if out != in {
			t.Fatalf("SafeReturn(%q) = %q: neither the input nor /", in, out)
		}
		// What a browser does with it: backslashes and tabs or newlines are
		// stripped or read as slashes, so check the form it would resolve.
		browser := strings.NewReplacer("\\", "/", "\t", "", "\n", "", "\r", "").Replace(out)
		if !strings.HasPrefix(browser, "/") || strings.HasPrefix(browser, "//") {
			t.Fatalf("SafeReturn(%q) = %q, which a browser reads as another origin", in, out)
		}
		u, err := url.Parse(out)
		if err != nil {
			t.Fatalf("SafeReturn(%q) = %q, unparseable: %v", in, out, err)
		}
		if r := base.ResolveReference(u); r.Host != base.Host || r.Scheme != base.Scheme {
			t.Fatalf("SafeReturn(%q) = %q resolves to %s", in, out, r)
		}
		if strings.HasPrefix(u.Path, LoginPath) || strings.HasPrefix(u.Path, CallbackPath) ||
			strings.HasPrefix(u.Path, LogoutPath) {
			t.Fatalf("SafeReturn(%q) = %q returns into the auth endpoints", in, out)
		}
	})
}

// fuzzAuth is an Authenticator whose issuer is never contacted: every
// request these targets make fails before discovery.
func fuzzAuth(f *testing.F) (*Authenticator, *time.Time) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	a, err := New(Config{
		Issuer: "https://issuer.invalid", ClientID: "tldr", ClientSecret: "fuzz-secret",
		ExternalURL: "https://docs.example.com", Now: func() time.Time { return now },
	})
	if err != nil {
		f.Fatal(err)
	}
	return a, &now
}

// FuzzSessionCookie: only a cookie the server sealed opens a page; anything
// else, however close, is a 401 for an API path.
func FuzzSessionCookie(f *testing.F) {
	a, now := fuzzAuth(f)
	valid := fixedSeal(f, a, sessionCookie, Session{Subject: "u", Email: "u@example.com", Expires: now.Add(time.Hour)})
	// Sealed under the login cookie's name: must not open as a session.
	login := fixedSeal(f, a, loginCookie, Session{Subject: "u", Expires: now.Add(time.Hour)})
	expired := fixedSeal(f, a, sessionCookie, Session{Subject: "u", Expires: now.Add(-time.Second)})
	noSubject := fixedSeal(f, a, sessionCookie, Session{Expires: now.Add(time.Hour)})
	for _, s := range []string{valid, login, expired, noSubject, "", "x", valid[:len(valid)-1], valid + "A",
		strings.ToUpper(valid), "e30", strings.Repeat("A", 4096)} {
		f.Add(s)
	}
	// Admitted requests answer 418, or 500 if Require let one through
	// without its session.
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, has := SessionFrom(r.Context()); !has {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusTeapot)
	})
	h := a.Require(ok, func(string) bool { return true })
	f.Fuzz(func(t *testing.T, value string) {
		value = sanitizeCookie(value)
		r := httptest.NewRequest(http.MethodGet, "/_/sites.json", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: value})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		want := http.StatusUnauthorized
		if value == valid {
			want = http.StatusTeapot
		}
		if w.Code != want {
			t.Fatalf("cookie %q: status %d, want %d", value, w.Code, want)
		}
	})
}

// FuzzCallback: a callback whose login cookie the server did not seal never
// sets a session or redirects, whatever the query carries.
func FuzzCallback(f *testing.F) {
	a, now := fuzzAuth(f)
	l := login{State: "s", Verifier: "v", Nonce: "n", Return: "/", Expires: now.Add(-time.Minute)}
	stale := fixedSeal(f, a, loginCookie, l)
	l.Expires = now.Add(time.Minute)
	asSession := fixedSeal(f, a, sessionCookie, l) // a live login, under the session's name
	for _, seed := range []struct{ cookie, query string }{
		{"", "code=c&state=s"}, {"garbage", "code=c&state=s"}, {stale, "code=c&state=s"},
		{asSession, "code=c&state=s"}, {"x", "error=access_denied"}, {"", ""},
	} {
		f.Add(seed.cookie, seed.query)
	}
	f.Fuzz(func(t *testing.T, cookie, query string) {
		r := httptest.NewRequest(http.MethodGet, CallbackPath, nil)
		r.URL.RawQuery = query
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: loginCookie, Value: sanitizeCookie(cookie)})
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("cookie %q query %q: status %d, want 400", cookie, query, w.Code)
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == sessionCookie && c.MaxAge >= 0 {
				t.Fatalf("cookie %q query %q set a session", cookie, query)
			}
		}
	})
}

// fixedSeal seals v as seal does, under a fixed nonce: the fuzzer runs its
// seeds in worker processes, so a seed must seal to the same value in each.
func fixedSeal(f *testing.F, a *Authenticator, name string, v any) string {
	f.Helper()
	plain, err := json.Marshal(v)
	if err != nil {
		f.Fatal(err)
	}
	nonce := make([]byte, a.seal.aead.NonceSize())
	out := a.seal.aead.Seal(nonce, nonce, plain, []byte(name))
	return base64.RawURLEncoding.EncodeToString(out)
}

// sanitizeCookie keeps the bytes net/http would send in a cookie value.
func sanitizeCookie(v string) string {
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r >= 0x7f || r == '"' || r == ';' || r == '\\' || r == ',' {
			return -1
		}
		return r
	}, v)
}
