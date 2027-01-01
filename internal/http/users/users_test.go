package users

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"files-uploader/internal/http/middleware"
	userrepository "files-uploader/internal/repository/users"
	usersservice "files-uploader/internal/service/users"
	"files-uploader/internal/testutil"
)

const account = `{"email":"ana@example.com","name":"Ana","password":"pass1"}`

func newRouter(t *testing.T) http.Handler {
	t.Helper()
	tokens, conf := testutil.NewTokenService(t), testutil.CookieConfig()
	serv := usersservice.NewUserService(userrepository.NewUserRepo(testutil.NewDB(t)), tokens)
	return NewRouter(nil, serv, conf, middleware.Protect(tokens, conf))
}

func send(h http.Handler, method, path, body, csrf string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for _, c := range cookies {
		r.AddCookie(c)
	}
	r.Header.Set("X-CSRF-Token", csrf)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestRegisterLoginAndLogout(t *testing.T) {
	h := newRouter(t)
	if w := send(h, "POST", "/register", account, "", nil); w.Code != http.StatusOK {
		t.Fatalf("register = %d %s", w.Code, w.Body)
	}
	w := send(h, "POST", "/login", account, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("login = %d %s", w.Code, w.Body)
	}
	cookies := w.Result().Cookies()
	var csrf string
	for _, c := range cookies {
		if c.Name == "csrf_token" {
			csrf = c.Value
		}
		if c.Name == "session" && !c.HttpOnly {
			t.Error("the session cookie must be HttpOnly")
		}
	}

	if w := send(h, "GET", "/me", "", "", cookies); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"Ana"`) {
		t.Errorf("me = %d %s", w.Code, w.Body)
	}
	if w := send(h, "POST", "/logout", "", "", cookies); w.Code != http.StatusForbidden {
		t.Errorf("logout without csrf token = %d, want 403", w.Code)
	}
	if w := send(h, "POST", "/logout", "", csrf, cookies); w.Code != http.StatusNoContent {
		t.Errorf("logout = %d, want 204", w.Code)
	}
}

func TestRejectedRequests(t *testing.T) {
	h := newRouter(t)
	if w := send(h, "POST", "/register", account, "", nil); w.Code != http.StatusOK {
		t.Fatalf("register = %d %s", w.Code, w.Body)
	}
	tests := map[string]struct {
		method, path, body string
		want               int
	}{
		"email already used": {"POST", "/register", account, http.StatusBadRequest},
		"empty body":         {"POST", "/register", "", http.StatusBadRequest},
		"wrong password":     {"POST", "/login", `{"email":"ana@example.com","password":"nope"}`, http.StatusBadRequest},
		"unknown user":       {"POST", "/login", `{"email":"bob@example.com","password":"pass1"}`, http.StatusBadRequest},
		"no session":         {"GET", "/me", "", http.StatusUnauthorized},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if w := send(h, tt.method, tt.path, tt.body, "", nil); w.Code != tt.want {
				t.Errorf("status = %d %s, want %d", w.Code, w.Body, tt.want)
			}
		})
	}
}
