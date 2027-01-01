package csrf

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestVerify(t *testing.T) {
	const secret = "secret"
	issue := func(secret string) string {
		token, err := Issue(secret)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	token, other, forged := issue(secret), issue(secret), issue("another-secret")

	tests := map[string]struct {
		cookie, header string
		want           error
	}{
		"valid":         {token, token, nil},
		"no cookie":     {"", token, ErrNoCSRFToken},
		"no header":     {token, "", ErrNoCSRFToken},
		"mismatch":      {token, other, ErrCSRFTokenMismatch},
		"bad signature": {forged, forged, ErrCSRFSignature},
		"malformed":     {"abc", "abc", ErrCSRFSignature},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			if tt.cookie != "" {
				r.AddCookie(&http.Cookie{Name: "csrf_token", Value: tt.cookie})
			}
			r.Header.Set("X-CSRF-Token", tt.header)
			if err := Verify(r, "csrf_token", secret); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}
