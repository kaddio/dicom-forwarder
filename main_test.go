package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRedactToken(t *testing.T) {
	if got := redactToken("abcd1234567890"); strings.Contains(got, "1234") || !strings.HasPrefix(got, "abcd") {
		t.Fatalf("token not redacted: %q", got)
	}
	if redactToken("ab") != "****" {
		t.Fatal("short tokens must be fully hidden")
	}
}

func TestCheckConnectionInterpretsStatuses(t *testing.T) {
	cases := []struct {
		status int
		ok     bool
	}{{400, true}, {401, false}, {403, false}, {404, false}, {500, false}}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		message, ok := checkConnection(context.Background(), srv.URL, "token-token-token")
		srv.Close()
		if ok != tc.ok || message == "" {
			t.Errorf("status %d: ok=%v message=%q", tc.status, ok, message)
		}
	}
}

func TestCheckConnectionReportsUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	if _, ok := checkConnection(context.Background(), url, "token-token-token"); ok {
		t.Fatal("unreachable server must fail the check")
	}
}

func TestEnvFallback(t *testing.T) {
	t.Setenv("KADDIO_TEST_VALUE", " from-env ")
	if envOr("KADDIO_TEST_VALUE", "x") != "from-env" || envOr("KADDIO_UNSET_VALUE", "x") != "x" {
		t.Fatal("env fallback broken")
	}
}
