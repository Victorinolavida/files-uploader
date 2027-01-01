package jwt

import (
	"context"
	"errors"
	"testing"
	"time"
)

var testConfig = Config{
	Secret: "test-secret-that-is-at-least-32-bytes", Issuer: "app", Audience: "web", TTL: time.Hour,
}

func newService(t *testing.T, change func(*Config)) *TokenService {
	t.Helper()
	cfg := testConfig
	if change != nil {
		change(&cfg)
	}
	serv, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return serv
}

func TestIssueAndVerify(t *testing.T) {
	ctx := context.Background()
	serv := newService(t, nil)
	token, err := serv.Issue(ctx, Claims{UserID: "user-1"})
	if err != nil {
		t.Fatal(err)
	}
	claims, err := serv.Verify(ctx, token)
	if err != nil || claims.UserID != "user-1" {
		t.Fatalf("claims = %+v, err = %v", claims, err)
	}
}

func TestVerifyRejects(t *testing.T) {
	ctx := context.Background()
	token, err := newService(t, nil).Issue(ctx, Claims{UserID: "user-1"})
	if err != nil {
		t.Fatal(err)
	}
	expired := newService(t, nil)
	expired.now = func() time.Time { return time.Now().Add(2 * time.Hour) }

	tests := map[string]struct {
		serv  *TokenService
		token string
	}{
		"malformed":      {newService(t, nil), "not-a-token"},
		"expired":        {expired, token},
		"other secret":   {newService(t, func(c *Config) { c.Secret = "another-secret-that-is-32-bytes-long" }), token},
		"other issuer":   {newService(t, func(c *Config) { c.Issuer = "other" }), token},
		"other audience": {newService(t, func(c *Config) { c.Audience = "other" }), token},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := tt.serv.Verify(ctx, tt.token); !errors.Is(err, ErrUnauthenticated) {
				t.Errorf("err = %v, want ErrUnauthenticated", err)
			}
		})
	}
}

func TestNewServiceRejectsShortSecret(t *testing.T) {
	cfg := testConfig
	cfg.Secret = "short"
	if _, err := NewService(cfg); err == nil {
		t.Fatal("expected an error")
	}
}
