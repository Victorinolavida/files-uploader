package fileservice

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"files-uploader/config"
	"files-uploader/internal/models"
	filesrepository "files-uploader/internal/repository/files"
	"files-uploader/internal/service"
	"files-uploader/internal/testutil"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
)

// fakeS3 answers the calls made by ProcessUpload for an object of a given size.
type fakeS3 struct {
	size  int
	deny  bool // refuse every request
	mu    sync.Mutex
	calls []string
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	f.mu.Unlock()

	if f.deny {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodHead:
		w.Header().Set("Content-Length", strconv.Itoa(f.size))
	case http.MethodPut:
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(`<CopyObjectResult><ETag>"x"</ETag></CopyObjectResult>`))
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	}
}

func newService(t *testing.T, storage http.Handler) service.FileService {
	t.Helper()
	server := httptest.NewServer(storage)
	t.Cleanup(server.Close)
	client := s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(server.URL),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider("user", "pass", ""),
	})
	return NewFileServices(filesrepository.NewFilesRepository(testutil.NewDB(t)), client, config.BucketConfig{
		Bucket: "bucket", URL: server.URL, PublicURL: "http://localhost:8080",
	})
}

func saveFile(t *testing.T, serv service.FileService, size int) *models.File {
	t.Helper()
	file, err := models.NewFile(uuid.New(), "a.txt", "text/plain", size)
	if err != nil {
		t.Fatal(err)
	}
	if err := serv.SaveFileMetadata(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestProcessUploadPublishesValidFile(t *testing.T) {
	ctx := context.Background()
	storage := &fakeS3{size: 100}
	serv := newService(t, storage)
	file := saveFile(t, serv, 100)
	quarantineKey := file.ObjectKey

	got, err := serv.ProcessUpload(ctx, quarantineKey)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Status != string(models.Uploaded) || !strings.HasPrefix(got.ObjectKey, "files/") {
		t.Fatalf("file = %+v", got)
	}

	want := []string{
		"HEAD /bucket/" + quarantineKey,
		"PUT /bucket/" + got.ObjectKey,
		"DELETE /bucket/" + quarantineKey,
	}
	if strings.Join(storage.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("storage calls = %v, want %v", storage.calls, want)
	}
	files, err := serv.ListFiles(ctx, file.UserID)
	if err != nil || len(files) != 1 {
		t.Errorf("listed %d files, err = %v, want 1", len(files), err)
	}
}

func TestProcessUploadRejectsSizeMismatch(t *testing.T) {
	ctx := context.Background()
	storage := &fakeS3{size: 999}
	serv := newService(t, storage)
	file := saveFile(t, serv, 100)

	got, err := serv.ProcessUpload(ctx, file.ObjectKey)
	if err != nil || got != nil {
		t.Fatalf("file = %+v, err = %v, want nil, nil", got, err)
	}
	if last := storage.calls[len(storage.calls)-1]; last != "DELETE /bucket/"+file.ObjectKey {
		t.Errorf("last call = %s, want the object deleted", last)
	}
	files, err := serv.ListFiles(ctx, file.UserID)
	if err != nil || len(files) != 0 {
		t.Errorf("listed %d files, err = %v, want 0", len(files), err)
	}
}

func TestDeleteFileKeepsFileWhenStorageFails(t *testing.T) {
	ctx := context.Background()
	storage := &fakeS3{size: 100}
	serv := newService(t, storage)
	file := saveFile(t, serv, 100)
	if _, err := serv.ProcessUpload(ctx, file.ObjectKey); err != nil {
		t.Fatal(err)
	}
	listed := func() int {
		files, err := serv.ListFiles(ctx, file.UserID)
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}

	storage.deny = true
	if err := serv.DeleteFile(ctx, file.UserID, file.ID); err == nil || listed() != 1 {
		t.Fatalf("err = %v, listed = %d, want an error and the file still listed", err, listed())
	}

	storage.deny = false
	if err := serv.DeleteFile(ctx, file.UserID, file.ID); err != nil || listed() != 0 {
		t.Fatalf("err = %v, listed = %d, want the file deleted", err, listed())
	}
	want := "DELETE /bucket/files/" + file.UserID.String() + "/" + file.ID.String()
	if last := storage.calls[len(storage.calls)-1]; last != want {
		t.Errorf("last call = %s, want %s", last, want)
	}
}

func TestPresignedURLsUsePublicURL(t *testing.T) {
	ctx := context.Background()
	serv := newService(t, &fakeS3{})

	upload, _, err := serv.PresignSingle(ctx, "key", "text/plain", 10)
	if err != nil {
		t.Fatal(err)
	}
	parts, _, err := serv.PresignPartRange(ctx, "key", "upload-id", []int{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	download, _, err := serv.PresignDownload(ctx, "key", "a.txt", "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{upload.URL, parts[0].URL, parts[1].URL, download.URL} {
		if !strings.HasPrefix(url, "http://localhost:8080/bucket/key?") {
			t.Errorf("url = %s, want the public address", url)
		}
	}
}
