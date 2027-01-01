package models

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestNewFileMode(t *testing.T) {
	tests := map[string]struct {
		size  int
		mode  UploadMode
		parts int
	}{
		"one byte":              {1, SinglePart, 1},
		"just below the limit":  {BreakPoint - 1, SinglePart, 1},
		"at the limit":          {BreakPoint, MultiPart, 1},
		"just over one part":    {BreakPoint + 1, MultiPart, 2},
		"25 MB":                 {25_000_000, MultiPart, 3},
		"largest file accepted": {MaxSize, MultiPart, 410},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f, err := NewFile(uuid.New(), "a.txt", "text/plain", tt.size)
			if err != nil {
				t.Fatal(err)
			}
			if f.Mode != string(tt.mode) || f.PartCount != tt.parts {
				t.Errorf("mode = %s, parts = %d, want %s, %d", f.Mode, f.PartCount, tt.mode, tt.parts)
			}
			if f.PartSize > BreakPoint || f.PartSize*f.PartCount < tt.size {
				t.Errorf("%d parts of %d bytes do not fit %d bytes", f.PartCount, f.PartSize, tt.size)
			}
			if f.Status != string(PendingStatus) || !strings.HasPrefix(f.ObjectKey, "quarantine/") {
				t.Errorf("status = %s, key = %s", f.Status, f.ObjectKey)
			}
		})
	}
}

func TestNewFileRejectsInvalidSize(t *testing.T) {
	for _, size := range []int{0, MaxSize + 1} {
		if _, err := NewFile(uuid.New(), "a.txt", "text/plain", size); err == nil {
			t.Errorf("size %d: expected an error", size)
		}
	}
}

func TestFileStatusChanges(t *testing.T) {
	f, err := NewFile(uuid.New(), "a.txt", "text/plain", 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetAsUploading(); err != nil {
		t.Fatal(err)
	}
	if err := f.SetAsUploading(); err == nil {
		t.Error("only pending files can change to uploading")
	}
	f.SetAsUploaded()
	if f.Status != string(Uploaded) || !strings.HasPrefix(f.ObjectKey, "files/") {
		t.Errorf("status = %s, key = %s", f.Status, f.ObjectKey)
	}
}

func TestNewUser(t *testing.T) {
	tests := map[string]struct {
		email, name, password string
		want                  error
	}{
		"valid":          {"ana@example.com", "Ana", "pass1", nil},
		"bad email":      {"ana@example", "Ana", "pass1", ErrInvalidEmail},
		"short name":     {"ana@example.com", "An", "pass1", ErrInvalidName},
		"short password": {"ana@example.com", "Ana", "abc", ErrInvalidPassword},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			u, err := NewUser(tt.email, tt.name, tt.password)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if err != nil {
				return
			}
			if !CheckPassword(tt.password, u.Password) || CheckPassword("wrong", u.Password) {
				t.Error("password check does not match the hash")
			}
		})
	}
}
