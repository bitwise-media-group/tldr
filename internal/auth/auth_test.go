// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// fakeIssuer is a minimal OIDC provider: discovery, JWKS, an authorize
// endpoint that signs the user in immediately, and a token endpoint that
// checks the PKCE verifier and returns an RS256 ID token.
type fakeIssuer struct {
	*httptest.Server
	t      *testing.T
	key    *rsa.PrivateKey
	signer jose.Signer

	mu        sync.Mutex
	codes     map[string]grant
	groups    []string
	nonceHack string // when set, issue ID tokens with this nonce instead
}

type grant struct {
	challenge, nonce string
}

func newIssuer(t *testing.T) *fakeIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIssuer{t: t, key: key, signer: signer, codes: map[string]grant{}, groups: []string{"eng@example.com"}}
	mux := http.NewServeMux()
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.URL,
			"authorization_endpoint":                f.URL + "/auth",
			"token_endpoint":                        f.URL + "/token",
			"jwks_uri":                              f.URL + "/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"},
		}})
	})
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
			http.Error(w, "PKCE required", http.StatusBadRequest)
			return
		}
		code := random()
		f.mu.Lock()
		f.codes[code] = grant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce")}
		f.mu.Unlock()
		back, _ := url.Parse(q.Get("redirect_uri"))
		bq := back.Query()
		bq.Set("code", code)
		bq.Set("state", q.Get("state"))
		back.RawQuery = bq.Encode()
		http.Redirect(w, r, back.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		g, ok := f.codes[r.PostForm.Get("code")]
		delete(f.codes, r.PostForm.Get("code"))
		groups, nonce := f.groups, g.nonce
		if f.nonceHack != "" {
			nonce = f.nonceHack
		}
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		claims, _ := json.Marshal(map[string]any{
			"iss": f.URL, "sub": "user-1", "aud": "tldr-tldr", "exp": time.Now().Add(time.Hour).Unix(),
			"iat": time.Now().Unix(), "nonce": nonce, "email": "user@example.com", "groups": groups,
		})
		jws, err := f.signer.Sign(claims)
		if err != nil {
			t.Error(err)
		}
		idt, _ := jws.CompactSerialize()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at", "token_type": "Bearer", "id_token": idt, "expires_in": 3600,
		})
	})
	return f
}

// harness is an Authenticator in front of a handler that echoes the path,
// behind its own test server, plus a browser-like client (cookie jar, no
// automatic redirects past the issuer).
type harness struct {
	app    *httptest.Server
	authn  *Authenticator
	client *http.Client
	now    time.Time
	mu     sync.Mutex
}

func newHarness(t *testing.T, iss *fakeIssuer, allowed []string) *harness {
	t.Helper()
	h := &harness{now: time.Now()}
	mux := http.NewServeMux()
	h.app = httptest.NewServer(mux)
	t.Cleanup(h.app.Close)
	a, err := New(Config{
		Issuer: iss.URL, ClientID: "tldr-tldr", ClientSecret: "s3cret",
		ExternalURL: h.app.URL, AllowedGroups: allowed, SessionTTL: time.Hour,
		Now: func() time.Time { h.mu.Lock(); defer h.mu.Unlock(); return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.authn = a
	page := a.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "page:"+r.URL.RequestURI())
	}), func(p string) bool { return p == "/_/sites.json" })
	mux.Handle("/_/auth/", a)
	mux.Handle("/", page)
	jar, _ := cookiejar.New(nil)
	h.client = &http.Client{Jar: jar}
	return h
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	h.now = h.now.Add(d)
	h.mu.Unlock()
}

func (h *harness) get(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := h.client.Get(h.app.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestSignInFlow(t *testing.T) {
	iss := newIssuer(t)
	h := newHarness(t, iss, nil)
	status, body := h.get(t, "/docs/guide/?tab=go")
	if status != 200 || body != "page:/docs/guide/?tab=go" {
		t.Fatalf("after sign-in: %d %q, want the original page", status, body)
	}
	// the session now admits further requests without the issuer
	iss.Close()
	if status, body := h.get(t, "/other/"); status != 200 || body != "page:/other/" {
		t.Errorf("with session: %d %q", status, body)
	}
}

func TestSessionCookieShape(t *testing.T) {
	iss := newIssuer(t)
	iss.groups = []string{"eng@example.com", "other@example.com"}
	h := newHarness(t, iss, []string{"eng@example.com"})
	h.get(t, "/")
	u, _ := url.Parse(h.app.URL)
	var c *http.Cookie
	for _, ck := range h.client.Jar.Cookies(u) {
		if ck.Name == sessionCookie {
			c = ck
		}
	}
	if c == nil {
		t.Fatal("no session cookie")
	}
	var s Session
	if err := h.authn.seal.open(sessionCookie, c.Value, &s); err != nil {
		t.Fatal(err)
	}
	if s.Subject != "user-1" || s.Email != "user@example.com" || len(s.Groups) != 1 || s.Groups[0] != "eng@example.com" {
		t.Errorf("session = %+v: want the allowed groups only", s)
	}
}

func TestAPIGets401(t *testing.T) {
	h := newHarness(t, newIssuer(t), nil)
	h.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if status, _ := h.get(t, "/_/sites.json"); status != http.StatusUnauthorized {
		t.Errorf("sites.json without a session: %d, want 401", status)
	}
	if status, _ := h.get(t, "/docs/"); status != http.StatusFound {
		t.Errorf("page without a session: %d, want 302", status)
	}
	// a browser's subresource or fetch never starts a sign-in (or sets the
	// login cookie a concurrent navigation depends on)
	for mode, want := range map[string]int{"cors": 401, "no-cors": 401, "same-origin": 401, "navigate": 302} {
		req, _ := http.NewRequest(http.MethodGet, h.app.URL+"/docs/search/search_index.json", nil)
		req.Header.Set("Sec-Fetch-Mode", mode)
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		setsLogin := false
		for _, c := range resp.Cookies() {
			setsLogin = setsLogin || c.Name == loginCookie
		}
		if resp.StatusCode != want || setsLogin != (want == 302) {
			t.Errorf("Sec-Fetch-Mode %s: status %d (login cookie set: %v), want %d", mode, resp.StatusCode, setsLogin, want)
		}
	}
}

func TestCookieTamper(t *testing.T) {
	h := newHarness(t, newIssuer(t), nil)
	h.get(t, "/")
	u, _ := url.Parse(h.app.URL)
	var val string
	for _, ck := range h.client.Jar.Cookies(u) {
		if ck.Name == sessionCookie {
			val = ck.Value
		}
	}
	raw, _ := base64.RawURLEncoding.DecodeString(val)
	raw[len(raw)-1] ^= 1
	tampered := base64.RawURLEncoding.EncodeToString(raw)

	for name, v := range map[string]string{"flipped bit": tampered, "garbage": "not-a-cookie", "empty": ""} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: v})
		if _, ok := h.authn.session(r); ok {
			t.Errorf("%s: session accepted", name)
		}
	}
	// a cookie sealed by another client secret
	other, _ := New(Config{Issuer: "https://x", ClientID: "c", ClientSecret: "different", ExternalURL: "https://x"})
	forged, _ := other.seal.seal(sessionCookie, Session{Subject: "admin", Expires: time.Now().Add(time.Hour)})
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: forged})
	if _, ok := h.authn.session(r); ok {
		t.Error("cookie sealed under another key accepted")
	}
	// a login cookie replayed as a session (same key, other name)
	replay, _ := h.authn.seal.seal(loginCookie, Session{Subject: "admin", Expires: time.Now().Add(time.Hour)})
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: replay})
	if _, ok := h.authn.session(r); ok {
		t.Error("cookie sealed under another name accepted")
	}
}

func TestSessionExpiry(t *testing.T) {
	iss := newIssuer(t)
	h := newHarness(t, iss, nil)
	h.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// sign in by following the redirects by hand
	follow := func(path string) int {
		target := h.app.URL + path
		for range 10 {
			resp, err := h.client.Get(target)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusFound {
				return resp.StatusCode
			}
			loc, _ := resp.Location()
			target = loc.String()
		}
		t.Fatal("redirect loop")
		return 0
	}
	if follow("/") != 200 {
		t.Fatal("sign-in failed")
	}
	if status, _ := h.get(t, "/"); status != 200 {
		t.Fatal("session not admitted")
	}
	h.advance(61 * time.Minute)
	if status, _ := h.get(t, "/"); status != http.StatusFound {
		t.Errorf("expired session: %d, want a fresh sign-in (302)", status)
	}
}

func TestGroupDeny(t *testing.T) {
	iss := newIssuer(t)
	iss.groups = []string{"sales@example.com"}
	h := newHarness(t, iss, []string{"eng@example.com"})
	status, body := h.get(t, "/docs/")
	if status != http.StatusForbidden || !strings.Contains(body, "Access denied") {
		t.Errorf("denied group: %d %q", status, body)
	}
	u, _ := url.Parse(h.app.URL)
	for _, ck := range h.client.Jar.Cookies(u) {
		if ck.Name == sessionCookie {
			t.Error("a denied user got a session")
		}
	}
	// a session minted before the allow-list narrowed stops working
	iss.groups = []string{"eng@example.com"}
	h2 := newHarness(t, iss, []string{"eng@example.com"})
	if status, _ := h2.get(t, "/"); status != 200 {
		t.Fatal("allowed group refused")
	}
	h2.authn.cfg.AllowedGroups = []string{"platform@example.com"}
	if status, _ := h2.get(t, "/"); status != http.StatusForbidden {
		t.Errorf("narrowed allow-list: %d, want 403", status)
	}
}

func TestCallbackRejects(t *testing.T) {
	iss := newIssuer(t)
	h := newHarness(t, iss, nil)
	// no login cookie
	if status, _ := h.get(t, CallbackPath+"?code=x&state=y"); status != http.StatusBadRequest {
		t.Errorf("callback without a login: %d", status)
	}
	// a state that does not match the login
	h.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := h.client.Get(h.app.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if status, _ := h.get(t, CallbackPath+"?code=x&state=wrong"); status != http.StatusBadRequest {
		t.Errorf("mismatched state: %d", status)
	}
	// an ID token minted for another sign-in (nonce mismatch)
	iss.nonceHack = "someone-elses"
	h.client.CheckRedirect = nil
	status, body := h.get(t, "/")
	if status != http.StatusBadRequest || !strings.Contains(body, "not issued for this sign-in") {
		t.Errorf("nonce mismatch: %d %q", status, body)
	}
}

func TestLogout(t *testing.T) {
	h := newHarness(t, newIssuer(t), nil)
	h.get(t, "/")
	if status, body := h.get(t, LogoutPath); status != 200 || !strings.Contains(body, "Signed out") {
		t.Fatalf("logout: %d %q", status, body)
	}
	u, _ := url.Parse(h.app.URL)
	for _, ck := range h.client.Jar.Cookies(u) {
		if ck.Name == sessionCookie {
			t.Error("session survived logout")
		}
	}
}

func TestOpenRedirect(t *testing.T) {
	tests := map[string]string{
		"/docs/guide/?x=1":              "/docs/guide/?x=1",
		"/":                             "/",
		"":                              "/",
		"//evil.example.com/":           "/",
		"/\\evil.example.com":           "/",
		"https://evil.example.com/":     "/",
		"javascript:alert(1)":           "/",
		"evil.example.com":              "/",
		"/%0d%0aSet-Cookie:x=y":         "/%0d%0aSet-Cookie:x=y",
		"/\r\nLocation: http://evil":    "/",
		"/_/auth/callback?code=1":       "/",
		"/_/auth/logout":                "/",
		"/" + strings.Repeat("a", 3000): "/",
	}
	for in, want := range tests {
		if got := SafeReturn(in); got != want {
			t.Errorf("SafeReturn(%q) = %q, want %q", in, got, want)
		}
	}
	// end to end: a sign-in started from a protocol-relative path lands on /
	h := newHarness(t, newIssuer(t), nil)
	if _, body := h.get(t, "//evil.example.com/x"); body != "page:/" && !strings.HasPrefix(body, "page:/") {
		t.Errorf("open redirect: landed on %q", body)
	}
}

func TestConfigFromDir(t *testing.T) {
	dir := t.TempDir()
	for name, v := range map[string]string{
		"issuer": "https://dex.example.com\n", "clientID": "tldr-tldr", "clientSecret": "s",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := ConfigFromDir(dir)
	if err != nil || c.Issuer != "https://dex.example.com" || c.ClientID != "tldr-tldr" || c.ClientSecret != "s" {
		t.Errorf("ConfigFromDir = %+v, %v", c, err)
	}
	_ = os.Remove(filepath.Join(dir, "clientSecret"))
	if _, err := ConfigFromDir(dir); err == nil {
		t.Error("missing clientSecret accepted")
	}
}

func TestNewValidates(t *testing.T) {
	for _, ext := range []string{"", "oss.example.com", "https://oss.example.com/docs", "ftp://x"} {
		if _, err := New(Config{Issuer: "https://dex", ClientID: "c", ClientSecret: "s", ExternalURL: ext}); err == nil {
			t.Errorf("external URL %q accepted", ext)
		}
	}
	if _, err := New(Config{Issuer: "https://dex", ClientID: "c", ExternalURL: "https://oss.example.com"}); err == nil {
		t.Error("empty client secret accepted")
	}
}

func TestSessionInContext(t *testing.T) {
	iss := newIssuer(t)
	h := newHarness(t, iss, nil)
	var got *Session
	inner := h.authn.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = SessionFrom(r.Context())
	}), nil)
	if status, _ := h.get(t, "/"); status != 200 {
		t.Fatal("sign-in failed")
	}
	u, _ := url.Parse(h.app.URL)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, ck := range h.client.Jar.Cookies(u) {
		r.AddCookie(ck)
	}
	inner.ServeHTTP(httptest.NewRecorder(), r)
	if got == nil || got.Email != "user@example.com" {
		t.Errorf("session in context = %+v", got)
	}
	if _, ok := SessionFrom(context.Background()); ok {
		t.Error("a bare context has a session")
	}
}

func TestDeniedPage(t *testing.T) {
	iss := newIssuer(t)
	iss.groups = []string{"sales@example.com"}
	h := newHarness(t, iss, []string{"eng@example.com"})
	_, body := h.get(t, "/docs/")
	for _, want := range []string{"Access denied", "<code>user@example.com</code>", `tldr-notice__status">403`} {
		if !strings.Contains(body, want) {
			t.Errorf("denied page missing %q", want)
		}
	}
}
