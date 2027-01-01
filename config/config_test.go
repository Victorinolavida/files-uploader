package config

import (
	"strings"
	"testing"
	"time"
)

func setBaseEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"APP_ENV", "DATABASE_URL", "S3_BUCKET", "AWS_REGION", "AWS_S3_PUBLIC_URL",
		"REDIST_HOST", "REDIST_PORT", "TOKEN_SECRET", "CSRF_SECRET", "COOKIE_TTL", "COOKIE_SECURE",
		"HEALTH_PORT",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("PORT", "3000")
	t.Setenv("TOKEN_TTL", "2h")
	t.Setenv("AWS_S3_URL", "http://minio:9000")
}

func TestLoadDefaults(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("TOKEN_SECRET", "token-secret")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 3000 {
		t.Errorf("Port = %d, want 3000", cfg.Port)
	}
	if cfg.RedisAddr != "localhost:6379" {
		t.Errorf("RedisAddr = %q", cfg.RedisAddr)
	}
	if cfg.TokenConfig.TTL != 2*time.Hour || cfg.CookieConfig.TTL != 2*time.Hour {
		t.Errorf("TTLs = %v, %v, want 2h", cfg.TokenConfig.TTL, cfg.CookieConfig.TTL)
	}
	if cfg.CookieConfig.Secret != "token-secret" {
		t.Error("CSRF secret should fall back to the token secret")
	}
}

func TestLoadPublicURL(t *testing.T) {
	tests := map[string]struct{ public, want string }{
		"falls back to AWS_S3_URL": {"", "http://minio:9000"},
		"uses AWS_S3_PUBLIC_URL":   {"http://localhost:8080", "http://localhost:8080"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			setBaseEnv(t)
			t.Setenv("AWS_S3_PUBLIC_URL", tt.public)
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.PublicURL != tt.want || cfg.URL != "http://minio:9000" {
				t.Errorf("PublicURL = %q, URL = %q", cfg.PublicURL, cfg.URL)
			}
		})
	}
}

func TestLoadProduction(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("APP_ENV", "production")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.CookieConfig.Secure {
		t.Error("cookies must be secure in production")
	}
	if cfg.User != "" || cfg.Password != "" {
		t.Error("local MinIO credentials must not be used in production")
	}
}

func TestLoadInvalidPort(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("PORT", "abc")
	if _, err := Load(); err == nil {
		t.Fatal("expected an error")
	}
}

func TestLoadHealthPort(t *testing.T) {
	for raw, want := range map[string]int{"": 8081, "1": 1, "9090": 9090, "65535": 65535} {
		t.Run(raw, func(t *testing.T) {
			setBaseEnv(t)
			t.Setenv("HEALTH_PORT", raw)
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.HealthPort != want {
				t.Errorf("HealthPort = %d, want %d", cfg.HealthPort, want)
			}
		})
	}
}

func TestLoadInvalidHealthPort(t *testing.T) {
	for _, raw := range []string{"abc", "0", "-1", "65536", "80.5", " "} {
		t.Run(raw, func(t *testing.T) {
			setBaseEnv(t)
			t.Setenv("HEALTH_PORT", raw)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "HEALTH_PORT") {
				t.Errorf("err = %v, want one that names HEALTH_PORT", err)
			}
		})
	}
}
