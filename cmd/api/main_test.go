package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"files-uploader/internal/health"
	filesrouter "files-uploader/internal/http/files"
	"files-uploader/internal/http/middleware"
	"files-uploader/internal/http/users"
	"files-uploader/internal/testutil"
)

const (
	okBody          = `{"status":"ok"}`
	unavailableBody = `{"status":"unavailable"}`
)

// newTestMux has the real routers and auth middleware. The services are nil:
// no request in these tests gets that far.
func newTestMux(t *testing.T, ready ...health.Check) *http.ServeMux {
	t.Helper()
	tokens, conf := testutil.NewTokenService(t), testutil.CookieConfig()
	protect := middleware.Protect(tokens, conf)
	pageAuth := middleware.RequirePageAuth(tokens, conf.Name, "/register")
	return newMux(
		filesrouter.NewRouter(nil, nil, nil, conf.CSRFName, protect, pageAuth),
		users.NewRouter(nil, nil, conf, protect),
		ready,
	)
}

// get sends a request without cookies or CSRF token.
func get(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func expect(t *testing.T, h http.Handler, path string, code int, body string) {
	t.Helper()
	if w := get(h, path); w.Code != code || w.Body.String() != body {
		t.Errorf("GET %s = %d %s, want %d %s", path, w.Code, w.Body, code, body)
	}
}

func check(name string, err error) health.Check {
	return health.Check{Name: name, Run: func(context.Context) error { return err }}
}

func TestHealthWhenDependenciesFail(t *testing.T) {
	mux := newTestMux(t,
		check("database", nil),
		check("redis", errors.New("dial tcp 10.0.0.7:6379: refused")),
		check("storage", errors.New("bucket not found")),
	)
	expect(t, mux, "/healthz", http.StatusServiceUnavailable, unavailableBody)
	expect(t, mux, "/livez", http.StatusOK, okBody)
}

func TestHealthWhenDependenciesWork(t *testing.T) {
	mux := newTestMux(t, check("database", nil), check("redis", nil), check("storage", nil))
	expect(t, mux, "/healthz", http.StatusOK, okBody)
	expect(t, mux, "/livez", http.StatusOK, okBody)
}

func TestRoutesStillReachTheirHandlers(t *testing.T) {
	t.Chdir("../..") // the templates are read from the root of the repo
	mux := newTestMux(t)
	tests := []struct {
		path     string
		code     int
		location string
		body     string
	}{
		{"/", http.StatusSeeOther, "/home", ""},
		{"/home", http.StatusSeeOther, "/register", ""},
		{"/uploads/list", http.StatusUnauthorized, "", "unauthenticated"},
		{"/missing", http.StatusNotFound, "", "not found"},
		{"/users/me", http.StatusUnauthorized, "", "unauthenticated"},
		{"/login", http.StatusOK, "", "Welcome back"},
		{"/register", http.StatusOK, "", "Create an account"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			w := get(mux, tt.path)
			if w.Code != tt.code || w.Header().Get("Location") != tt.location || !strings.Contains(w.Body.String(), tt.body) {
				t.Errorf("GET %s = %d, Location %q, body %s", tt.path, w.Code, w.Header().Get("Location"), w.Body)
			}
		})
	}
}
