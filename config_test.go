package main

import (
	"strings"
	"testing"
)

func TestConnectDatabaseRequiresDatabaseURL(t *testing.T) {
	for _, test := range []struct {
		name  string
		value string
	}{
		{name: "empty"},
		{name: "whitespace", value: " \t "},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", test.value)
			pool, err := connectDatabase()
			if err == nil {
				if pool != nil {
					pool.Close()
				}
				t.Fatal("expected missing DATABASE_URL to fail")
			}
			if err.Error() != "DATABASE_URL is required" {
				t.Fatalf("expected clear missing-configuration error, got %q", err)
			}
		})
	}
}

func TestConnectDatabaseDoesNotExposeInvalidURL(t *testing.T) {
	const secret = "config-test-secret"
	t.Setenv("DATABASE_URL", "postgres://user:"+secret+"@localhost:5432/taskmanager?sslmode=invalid")
	pool, err := connectDatabase()
	if pool != nil {
		pool.Close()
	}
	if err == nil {
		t.Fatal("expected invalid DATABASE_URL to fail")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("database configuration error exposed credential: %q", err)
	}
	if err.Error() != "DATABASE_URL is invalid" {
		t.Fatalf("expected sanitized configuration error, got %q", err)
	}
}

func TestCookieSecureProductionPolicy(t *testing.T) {
	tests := []struct {
		name         string
		appEnv       string
		cookieSecure string
		want         bool
	}{
		{name: "production overrides false", appEnv: "production", cookieSecure: "false", want: true},
		{name: "production defaults secure", appEnv: "production", want: true},
		{name: "production value is normalized", appEnv: " Production ", cookieSecure: "false", want: true},
		{name: "development explicitly insecure", appEnv: "development", cookieSecure: "false"},
		{name: "development can opt in", appEnv: "development", cookieSecure: "true", want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("APP_ENV", test.appEnv)
			t.Setenv("COOKIE_SECURE", test.cookieSecure)
			if got := cookieSecure(); got != test.want {
				t.Fatalf("cookieSecure() = %t, want %t", got, test.want)
			}
		})
	}
}
