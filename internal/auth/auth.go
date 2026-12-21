// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

// Package auth puts tldr behind dex: the OIDC authorization code flow with
// PKCE, and a stateless session in an AES-GCM sealed cookie.
//
// Two middlewares put a session in a request's context. Require admits only
// requests with a session and starts a sign-in for the rest: every page needs
// one. Identify admits every request and only recognizes a session when there
// is one: readers browse anonymously and sign in at LoginPath when they want
// to. In both, AllowedGroups decides who may hold a session.
//
// The client is the DexClient the manifests ship; dex-client-controller
// writes its credentials to the tldr-dex-client Secret (issuer, clientID,
// clientSecret), which the Deployment mounts as files. The session cookie
// carries sub, email, the allowed groups the user holds and an expiry; past
// it the next request runs the flow again (silently, while the user's dex
// session lives). There is no server-side state, so any replica serves any
// request.
package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/oauth2"

	"github.com/bitwise-media-group/tldr/internal/ui"
)

const (
	// LoginPath, CallbackPath and LogoutPath are the server's auth
	// endpoints; the DexClient's redirect URI is <external URL>/_/auth/callback.
	// LoginPath starts a sign-in and comes back to its return parameter.
	LoginPath    = "/_/auth/login"
	CallbackPath = "/_/auth/callback"
	LogoutPath   = "/_/auth/logout"

	sessionCookie = "tldr_session"
	loginCookie   = "tldr_login"
	loginTTL      = 10 * time.Minute
)

// signIns counts completed callbacks by result: ok, denied (outside every
// allowed group) or failed (anything else: an expired login, a bad token).
var signIns, _ = otel.Meter("github.com/bitwise-media-group/tldr/internal/auth").Int64Counter(
	"tldr.auth.sign_ins",
	metric.WithDescription("Sign-in callbacks, by result: ok, denied or failed."),
	metric.WithUnit("{sign-in}"))

// Config configures an Authenticator.
type Config struct {
	// Issuer, ClientID and ClientSecret identify the DexClient.
	Issuer       string
	ClientID     string
	ClientSecret string
	// ExternalURL is where users reach tldr (https://oss.<domain>); the
	// redirect URI is derived from it.
	ExternalURL string
	// AllowedGroups, when non-empty, admits only users holding at least one
	// of them. Empty admits every user dex authenticates (dex's connectors
	// already restrict sign-in to the org).
	AllowedGroups []string
	// SessionTTL bounds a session; the user signs in again after it.
	SessionTTL time.Duration
	// HTTPClient reaches the issuer (tests inject their fake's client).
	HTTPClient *http.Client
	Logger     *slog.Logger
	// Now is the clock (tests).
	Now func() time.Time
}

// ConfigFromDir reads issuer, clientID and clientSecret from the files of a
// mounted DexClient Secret.
func ConfigFromDir(dir string) (Config, error) {
	read := func(name string) (string, error) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return "", err
		}
		v := strings.TrimSpace(string(b))
		if v == "" {
			return "", fmt.Errorf("%s is empty", filepath.Join(dir, name))
		}
		return v, nil
	}
	var c Config
	var err error
	if c.Issuer, err = read("issuer"); err != nil {
		return c, err
	}
	if c.ClientID, err = read("clientID"); err != nil {
		return c, err
	}
	if c.ClientSecret, err = read("clientSecret"); err != nil {
		return c, err
	}
	return c, nil
}

// Session is what the sealed session cookie carries.
type Session struct {
	Subject string    `json:"sub"`
	Email   string    `json:"email,omitempty"`
	Groups  []string  `json:"groups,omitempty"`
	Expires time.Time `json:"exp"`
}

type login struct {
	State    string    `json:"state"`
	Verifier string    `json:"verifier"`
	Nonce    string    `json:"nonce"`
	Return   string    `json:"return"`
	Expires  time.Time `json:"exp"`
}

// Authenticator guards handlers with a dex sign-in.
type Authenticator struct {
	cfg    Config
	seal   *sealer
	secure bool
	log    *slog.Logger

	// The provider is discovered lazily (and retried) so a replica that
	// starts before dex is reachable still serves health checks.
	mu       sync.Mutex
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
}

// New validates cfg and builds an Authenticator. It does not contact the
// issuer.
func New(cfg Config) (*Authenticator, error) {
	if cfg.Issuer == "" || cfg.ClientID == "" {
		return nil, errors.New("auth: issuer and client ID are required")
	}
	u, err := url.Parse(cfg.ExternalURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("auth: external URL %q must be an http(s) origin", cfg.ExternalURL)
	}
	cfg.ExternalURL = strings.TrimSuffix(cfg.ExternalURL, "/")
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = time.Hour
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s, err := newSealer(cfg.ClientSecret)
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	return &Authenticator{cfg: cfg, seal: s, secure: u.Scheme == "https", log: cfg.Logger}, nil
}

func (a *Authenticator) provider(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.oauth != nil {
		return a.oauth, a.verifier, nil
	}
	ctx = oidc.ClientContext(ctx, a.cfg.HTTPClient)
	p, err := oidc.NewProvider(ctx, a.cfg.Issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("discover %s: %w", a.cfg.Issuer, err)
	}
	a.oauth = &oauth2.Config{
		ClientID:     a.cfg.ClientID,
		ClientSecret: a.cfg.ClientSecret,
		Endpoint:     p.Endpoint(),
		RedirectURL:  a.cfg.ExternalURL + CallbackPath,
		Scopes:       []string{oidc.ScopeOpenID, "email", "profile", "groups"},
	}
	a.verifier = p.Verifier(&oidc.Config{ClientID: a.cfg.ClientID, Now: a.cfg.Now})
	return a.oauth, a.verifier, nil
}

// Handles reports whether path is one of the Authenticator's own endpoints.
func Handles(path string) bool {
	return path == LoginPath || path == CallbackPath || path == LogoutPath
}

// LoginURL is the link that signs a reader in and brings them back to ret
// (a same-origin path; anything else comes back to /).
func LoginURL(ret string) string {
	return LoginPath + "?return=" + url.QueryEscape(SafeReturn(ret))
}

// ServeHTTP serves the login, callback and logout endpoints.
func (a *Authenticator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case LoginPath:
		ret := "/" // SafeReturn, spelled out so the redirect below sits behind the isLocalURL guard
		if q := r.URL.Query().Get("return"); isLocalURL(q) {
			ret = q
		}
		if s, ok := a.session(r); ok && a.allowed(s.Groups) {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, ret, http.StatusFound)
			return
		}
		a.begin(w, r, ret)
	case CallbackPath:
		a.callback(w, r)
	case LogoutPath:
		a.clear(w, sessionCookie, "/")
		notice(w, r, ui.Notice{
			Status: http.StatusOK, Title: "Signed out",
			Message: ui.Textf("You have signed out of the documentation index."),
			Actions: []ui.Action{{Text: "Sign in again", Href: LoginPath, Primary: true}},
		})
	default:
		http.NotFound(w, r)
	}
}

// Require admits requests with a valid session and starts a sign-in for the
// rest; an account outside every allowed group gets a 403. Only navigations
// are redirected to dex: paths in api (JSON endpoints), and any request a
// browser marks as something other than a navigation (a fetch, an image, a
// script), get a bare 401 instead. A redirect is no use to them, and each
// would start a sign-in of its own, overwriting the login cookie of the
// navigation that is actually signing in.
func (a *Authenticator) Require(next http.Handler, api func(path string) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s, ok := a.session(r); ok {
			if !a.allowed(s.Groups) {
				denied(w, r, s.Email, true)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, s)))
			return
		}
		if (api != nil && api(r.URL.Path)) || !navigation(r) {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		a.begin(w, r, r.URL.RequestURI())
	})
}

// Identify admits every request. One with a valid session whose groups are
// allowed carries it in its context (see SessionFrom), as under Require; any
// other is passed on anonymously: no redirect, no 401, no 403.
func (a *Authenticator) Identify(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s, ok := a.session(r); ok && a.allowed(s.Groups) {
			r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, s))
		}
		next.ServeHTTP(w, r)
	})
}

// navigation reports whether r may be a top-level navigation. Browsers mark
// every request with Sec-Fetch-Mode; a client that sends none (curl, an old
// browser) is given the benefit of the doubt.
func navigation(r *http.Request) bool {
	mode := r.Header.Get("Sec-Fetch-Mode")
	return mode == "" || mode == "navigate"
}

func (a *Authenticator) session(r *http.Request) (*Session, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, false
	}
	var s Session
	if err := a.seal.open(sessionCookie, c.Value, &s); err != nil {
		return nil, false
	}
	if !a.cfg.Now().Before(s.Expires) || s.Subject == "" {
		return nil, false
	}
	return &s, true
}

// allowed reports whether groups admit the user. The session only ever
// carries allowed groups (see grant), but the allow-list is re-checked so a
// narrowed list takes effect on the next request, not the next sign-in.
func (a *Authenticator) allowed(groups []string) bool {
	if len(a.cfg.AllowedGroups) == 0 {
		return true
	}
	for _, g := range groups {
		if slices.Contains(a.cfg.AllowedGroups, g) {
			return true
		}
	}
	return false
}

// grant narrows a user's groups to the allowed ones: the cookie stays small
// however many groups the directory returns.
func (a *Authenticator) grant(groups []string) []string {
	var out []string
	for _, g := range groups {
		if slices.Contains(a.cfg.AllowedGroups, g) {
			out = append(out, g)
		}
	}
	return out
}

// begin starts a sign-in that comes back to ret.
func (a *Authenticator) begin(w http.ResponseWriter, r *http.Request, ret string) {
	ret = SafeReturn(ret)
	oc, _, err := a.provider(r.Context())
	if err != nil {
		a.log.ErrorContext(r.Context(), "oidc discovery failed", slog.Any("err", err))
		again := ret
		if r.URL.Path == LoginPath {
			again = LoginURL(ret)
		}
		notice(w, r, ui.Notice{
			Status: http.StatusServiceUnavailable, Title: "Sign-in unavailable",
			Message: ui.Textf("The identity provider could not be reached. Try again shortly."),
			Actions: []ui.Action{{Text: "Try again", Href: again, Primary: true}},
		})
		return
	}
	l := login{
		State:    random(),
		Verifier: oauth2.GenerateVerifier(),
		Nonce:    random(),
		Return:   ret,
		Expires:  a.cfg.Now().Add(loginTTL),
	}
	if err := a.set(w, loginCookie, CallbackPath, l, loginTTL); err != nil {
		a.log.ErrorContext(r.Context(), "seal login cookie", slog.Any("err", err))
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	target := oc.AuthCodeURL(l.State, oauth2.S256ChallengeOption(l.Verifier), oidc.Nonce(l.Nonce))
	http.Redirect(w, r, target, http.StatusFound)
}

func (a *Authenticator) callback(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, msg string, err error) {
		a.log.WarnContext(r.Context(), "sign-in failed", slog.String("reason", msg), slog.Any("err", err))
		signIns.Add(r.Context(), 1, metric.WithAttributes(attribute.String("result", "failed")))
		n := ui.Notice{
			Status: status, Title: "Sign-in failed", Message: ui.Textf("%s", msg),
			Actions: []ui.Action{{Text: "Try again", Href: LoginPath, Primary: true}},
		}
		if msg == expired {
			n.Detail = ui.Textf("A sign-in has %d minutes to come back from the identity provider, "+
				"in the same browser it started in.", int(loginTTL/time.Minute))
		}
		notice(w, r, n)
	}
	c, err := r.Cookie(loginCookie)
	if err != nil {
		fail(http.StatusBadRequest, expired, err)
		return
	}
	a.clear(w, loginCookie, CallbackPath)
	var l login
	if err := a.seal.open(loginCookie, c.Value, &l); err != nil || !a.cfg.Now().Before(l.Expires) {
		fail(http.StatusBadRequest, expired, err)
		return
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		fail(http.StatusForbidden, "The identity provider refused the sign-in.", errors.New(e))
		return
	}
	if q.Get("state") == "" || q.Get("state") != l.State {
		fail(http.StatusBadRequest, "The sign-in response did not match the request.", nil)
		return
	}
	oc, verifier, err := a.provider(r.Context())
	if err != nil {
		fail(http.StatusServiceUnavailable, "The identity provider could not be reached.", err)
		return
	}
	ctx := oidc.ClientContext(r.Context(), a.cfg.HTTPClient)
	tok, err := oc.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(l.Verifier))
	if err != nil {
		fail(http.StatusBadGateway, "The sign-in code could not be redeemed.", err)
		return
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok {
		fail(http.StatusBadGateway, "The identity provider returned no ID token.", nil)
		return
	}
	idt, err := verifier.Verify(ctx, raw)
	if err != nil {
		fail(http.StatusBadGateway, "The ID token did not verify.", err)
		return
	}
	if idt.Nonce != l.Nonce {
		fail(http.StatusBadRequest, "The ID token was not issued for this sign-in.", nil)
		return
	}
	var claims struct {
		Email  string   `json:"email"`
		Groups []string `json:"groups"`
	}
	if err := idt.Claims(&claims); err != nil {
		fail(http.StatusBadGateway, "The ID token's claims could not be read.", err)
		return
	}
	if !a.allowed(claims.Groups) {
		a.log.InfoContext(r.Context(), "sign-in denied by group",
			slog.String("sub", idt.Subject), slog.String("email", claims.Email))
		signIns.Add(r.Context(), 1, metric.WithAttributes(attribute.String("result", "denied")))
		denied(w, r, claims.Email, false)
		return
	}
	s := Session{
		Subject: idt.Subject,
		Email:   claims.Email,
		Groups:  a.grant(claims.Groups),
		Expires: a.cfg.Now().Add(a.cfg.SessionTTL),
	}
	if err := a.set(w, sessionCookie, "/", s, a.cfg.SessionTTL); err != nil {
		a.log.ErrorContext(r.Context(), "seal session cookie", slog.Any("err", err))
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	a.log.InfoContext(r.Context(), "signed in", slog.String("sub", s.Subject), slog.String("email", s.Email))
	signIns.Add(r.Context(), 1, metric.WithAttributes(attribute.String("result", "ok")))
	http.Redirect(w, r, SafeReturn(l.Return), http.StatusFound)
}

func (a *Authenticator) set(w http.ResponseWriter, name, path string, v any, ttl time.Duration) error {
	val, err := a.seal.seal(name, v)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    val,
		Path:     path,
		MaxAge:   int(ttl.Seconds()),
		Secure:   a.secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func (a *Authenticator) clear(w http.ResponseWriter, name, path string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: path, MaxAge: -1,
		Secure: a.secure, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

// SafeReturn returns s if it is a same-origin path (see isLocalURL), and "/"
// otherwise.
func SafeReturn(s string) string {
	// The check is a boolean guard around the only return of s, the shape
	// CodeQL's go/unvalidated-url-redirection recognizes as a sanitizer
	// (by the name isLocalURL), so every redirect through SafeReturn is
	// known to be safe.
	if isLocalURL(s) {
		return s
	}
	return "/"
}

// isLocalURL reports whether s is a same-origin path (with an optional
// query) outside the auth endpoints: no scheme, no host, no
// protocol-relative "//" or "/\" that a browser would read as another
// origin, no control bytes.
func isLocalURL(s string) bool {
	if s == "" || s[0] != '/' || len(s) > 2048 {
		return false
	}
	if strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") {
		return false
	}
	for _, c := range s {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return false
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" {
		return false
	}
	for _, p := range []string{LoginPath, CallbackPath, LogoutPath} {
		if strings.HasPrefix(u.Path, p) {
			return false
		}
	}
	return true
}

func random() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// expired is the sign-in failure a stale or foreign login cookie causes, the
// one a reader is most likely to meet.
const expired = "The sign-in expired or was started in another browser."

type sessionKey struct{}

// SessionFrom returns the session Require or Identify found on the request.
func SessionFrom(ctx context.Context) (*Session, bool) {
	s, ok := ctx.Value(sessionKey{}).(*Session)
	return s, ok
}

// denied is the 403 for a signed-in account outside every allowed group.
// signedIn is whether the account holds a tldr session it could sign out of.
func denied(w http.ResponseWriter, r *http.Request, email string, signedIn bool) {
	n := ui.Notice{
		SignedIn: signedIn, Email: email,
		Status: http.StatusForbidden, Title: "Access denied",
		Message: ui.Textf("Your account is not in a group allowed to sign in to this documentation."),
	}
	if signedIn {
		n.Actions = []ui.Action{{Text: "Sign out", Href: LogoutPath, Primary: true}}
	}
	switch {
	case email != "" && signedIn:
		n.Detail = ui.Textf("Signed in as %s. To use another account, sign out first. "+
			"To join an allowed group, ask whoever runs your identity provider.", ui.Code(email))
	case email != "":
		n.Detail = ui.Textf("Signed in to the identity provider as %s. "+
			"To join an allowed group, ask whoever runs it.", ui.Code(email))
	}
	notice(w, r, n)
}

// notice renders one of the authenticator's pages at the path it was asked
// for, never cached.
func notice(w http.ResponseWriter, r *http.Request, n ui.Notice) {
	n.Host = r.Host
	n.Path = strings.TrimPrefix(r.URL.Path, "/")
	n.CacheControl = "no-store"
	ui.RenderNotice(w, r, n)
}
