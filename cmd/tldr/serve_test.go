// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoopbackOnly(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080", "127.0.0.2:1"} {
		if err := loopbackOnly(ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for _, bad := range []string{":8080", "0.0.0.0:8080", "10.0.0.1:8080", "[::]:8080", "example.com:80", "nonsense"} {
		if loopbackOnly(bad) == nil {
			t.Errorf("%s allowed", bad)
		}
	}
}

func TestSplitList(t *testing.T) {
	if got := splitList(""); len(got) != 0 {
		t.Errorf("empty = %v", got)
	}
	if got := splitList("a@x, b@x,,"); len(got) != 2 || got[1] != "b@x" {
		t.Errorf("list = %v", got)
	}
}

func TestNewAuthenticator(t *testing.T) {
	dir := t.TempDir()
	for name, v := range map[string]string{
		"issuer": "https://dex.example.com", "clientID": "tldr-tldr", "clientSecret": "s",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join(dir, "nonexistent")
	const ext = "https://docs.example.com"
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))

	// none never reads the OIDC client, and says who can read
	a, _, err := newAuthenticator(authNone, missing, "", ext, time.Hour, log)
	if err != nil || a != nil {
		t.Errorf("none: %v, %v; want no Authenticator and no error", a, err)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "anyone") {
		t.Errorf("none logged no warning: %q", logs.String())
	}
	if _, _, err := newAuthenticator(authNone, missing, "eng@example.com", ext, time.Hour, log); err == nil ||
		!strings.Contains(err.Error(), "--allowed-groups") {
		t.Errorf("none with groups: %v, want refused", err)
	}
	// groups that split to nothing are no groups
	if _, _, err := newAuthenticator(authNone, missing, " , ", ext, time.Hour, log); err != nil {
		t.Errorf("none with an empty group list: %v", err)
	}

	if _, _, err := newAuthenticator("bogus", dir, "", ext, time.Hour, log); err == nil ||
		!strings.Contains(err.Error(), "required, optional, none") {
		t.Errorf("unknown mode: %v, want refused with the valid modes", err)
	}

	for mode, anonymous := range map[string]bool{authRequired: false, authOptional: true} {
		a, anon, err := newAuthenticator(mode, dir, "eng@example.com", ext, time.Hour, log)
		if err != nil || a == nil || anon != anonymous {
			t.Errorf("%s: %v anonymous=%v, %v; want an Authenticator, anonymous=%v", mode, a, anon, err, anonymous)
		}
		if _, _, err := newAuthenticator(mode, missing, "", ext, time.Hour, log); err == nil ||
			!strings.Contains(err.Error(), "--oidc-dir") {
			t.Errorf("%s without a client: %v, want an --oidc-dir error", mode, err)
		}
	}
}

func TestAuthFlagsExclusive(t *testing.T) {
	cmd := serveCmd()
	cmd.SetArgs([]string{"--auth=none", "--insecure-no-auth", "--listen", "127.0.0.1:0"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "insecure-no-auth") {
		t.Errorf("--auth with --insecure-no-auth: %v, want refused", err)
	}
}
