package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"files-uploader/config"
	"files-uploader/internal/csrf"
	"files-uploader/internal/dto"
	"files-uploader/internal/http/middleware"
	"files-uploader/internal/jwt"
	"files-uploader/internal/models"
	filesrepository "files-uploader/internal/repository/files"
	"files-uploader/internal/service"
	fileservice "files-uploader/internal/service/files"
	"files-uploader/internal/testutil"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
)

type app struct {
	handler http.Handler
	files   service.FileService
	tokens  *jwt.TokenService
}

func newApp(t *testing.T) *app {
	t.Helper()
	// Accepts every delete. Nothing else in these tests calls the storage.
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(storage.Close)
	client := s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(storage.URL),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider("user", "pass", ""),
	})
	files := fileservice.NewFileServices(
		filesrepository.NewFilesRepository(testutil.NewDB(t)), client, config.BucketConfig{Bucket: "bucket"},
	)
	tokens, conf := testutil.NewTokenService(t), testutil.CookieConfig()
	handler := NewRouter(nil, files, nil, conf.CSRFName,
		middleware.Protect(tokens, conf), middleware.RequirePageAuth(tokens, conf.Name, "/register"))
	return &app{handler, files, tokens}
}

// as sends a request with the session of the given user.
func (a *app) as(t *testing.T, user uuid.UUID, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	conf := testutil.CookieConfig()
	session, err := a.tokens.Issue(context.Background(), jwt.Claims{UserID: user.String()})
	if err != nil {
		t.Fatal(err)
	}
	token, err := csrf.Issue(conf.Secret)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.AddCookie(&http.Cookie{Name: conf.Name, Value: session})
	r.AddCookie(&http.Cookie{Name: conf.CSRFName, Value: token})
	r.Header.Set("X-CSRF-Token", token)
	w := httptest.NewRecorder()
	a.handler.ServeHTTP(w, r)
	return w
}

func TestCreateUpload(t *testing.T) {
	a := newApp(t)
	w := a.as(t, uuid.New(), "POST", "/uploads", `{"file_name":"a.txt","content_type":"text/plain","size_bytes":100}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	var resp dto.FileSingleUploadResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Mode != "single" || resp.Method != "PUT" || !strings.Contains(resp.URL, "/bucket/quarantine/") {
		t.Errorf("response = %+v", resp)
	}
}

func TestCreateUploadValidation(t *testing.T) {
	a := newApp(t)
	tests := map[string]string{
		"no name":      `{"content_type":"text/plain","size_bytes":100}`,
		"empty file":   `{"file_name":"a.txt","content_type":"text/plain","size_bytes":0}`,
		"too big":      `{"file_name":"a.txt","content_type":"text/plain","size_bytes":4294967297}`,
		"type blocked": `{"file_name":"a.exe","content_type":"application/x-msdownload","size_bytes":100}`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if w := a.as(t, uuid.New(), "POST", "/uploads", body); w.Code != http.StatusBadRequest {
				t.Errorf("status = %d %s, want 400", w.Code, w.Body)
			}
		})
	}
}

func TestCreateUploadEmptyBodySendsOneError(t *testing.T) {
	w := newApp(t).as(t, uuid.New(), "POST", "/uploads", "")
	if w.Code != http.StatusBadRequest || w.Body.String() != `{"message":"body empty"}` {
		t.Errorf("response = %d %s", w.Code, w.Body)
	}
}

func TestUsersOnlyReachTheirOwnFiles(t *testing.T) {
	a := newApp(t)
	ctx, owner, other := context.Background(), uuid.New(), uuid.New()

	multipart, err := models.NewFile(owner, "big.zip", "application/zip", 25_000_000)
	if err != nil {
		t.Fatal(err)
	}
	uploadID := "upload-1"
	multipart.MultipartUploadID = &uploadID
	done, err := models.NewFile(owner, "done.txt", "text/plain", 10)
	if err != nil {
		t.Fatal(err)
	}
	done.SetAsUploaded()
	for _, f := range []*models.File{multipart, done} {
		if err := a.files.SaveFileMetadata(ctx, f); err != nil {
			t.Fatal(err)
		}
	}

	const parts = `{"part_numbers":[1,2,3]}`
	if w := a.as(t, owner, "POST", "/uploads/upload-1/parts", parts); w.Code != http.StatusOK {
		t.Errorf("owner parts = %d %s, want 200", w.Code, w.Body)
	}
	if w := a.as(t, other, "POST", "/uploads/upload-1/parts", parts); w.Code != http.StatusNotFound {
		t.Errorf("other user parts = %d, want 404", w.Code)
	}
	if w := a.as(t, other, "POST", "/uploads/upload-1/complete", ""); w.Code != http.StatusNotFound {
		t.Errorf("other user complete = %d, want 404", w.Code)
	}

	for user, want := range map[uuid.UUID]int{owner: 1, other: 0} {
		var items []dto.FileListItem
		w := a.as(t, user, "GET", "/uploads/list", "")
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil || len(items) != want {
			t.Errorf("listed %d files, err = %v, want %d", len(items), err, want)
		}
	}
}

func TestDeleteUpload(t *testing.T) {
	a := newApp(t)
	owner, other := uuid.New(), uuid.New()
	save := func(uploaded bool) string {
		f, err := models.NewFile(owner, "a.txt", "text/plain", 10)
		if err != nil {
			t.Fatal(err)
		}
		if uploaded {
			f.SetAsUploaded()
		}
		if err := a.files.SaveFileMetadata(context.Background(), f); err != nil {
			t.Fatal(err)
		}
		return "/uploads/" + f.ID.String()
	}
	file, pending := save(true), save(false)

	steps := []struct {
		name string
		user uuid.UUID
		path string
		want int
	}{
		{"another user", other, file, http.StatusNotFound},
		{"not uploaded yet", owner, pending, http.StatusNotFound},
		{"unknown file", owner, "/uploads/" + uuid.NewString(), http.StatusNotFound},
		{"invalid id", owner, "/uploads/abc", http.StatusNotFound},
		{"owner", owner, file, http.StatusNoContent},
		{"already deleted", owner, file, http.StatusNotFound},
	}
	for _, s := range steps {
		if w := a.as(t, s.user, "DELETE", s.path, ""); w.Code != s.want {
			t.Errorf("%s: status = %d %s, want %d", s.name, w.Code, w.Body, s.want)
		}
	}
	if w := a.as(t, owner, "GET", "/uploads/list", ""); w.Body.String() != "[]" {
		t.Errorf("list after delete = %s, want []", w.Body)
	}
}

func TestRequestsWithoutSession(t *testing.T) {
	a := newApp(t)
	for path, want := range map[string]int{
		"/uploads/list": http.StatusUnauthorized,
		"/home":         http.StatusSeeOther,
	} {
		w := httptest.NewRecorder()
		a.handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Errorf("GET %s = %d, want %d", path, w.Code, want)
		}
	}
}

func TestIsConsecutive(t *testing.T) {
	tests := []struct {
		nums []int
		want bool
	}{
		{nil, true}, {[]int{1}, true}, {[]int{1, 2, 3}, true}, {[]int{3, 1, 2}, true},
		{[]int{1, 3}, false}, {[]int{1, 1, 2}, false},
	}
	for _, tt := range tests {
		if got := isConsecutive(tt.nums); got != tt.want {
			t.Errorf("isConsecutive(%v) = %v, want %v", tt.nums, got, tt.want)
		}
	}
}
