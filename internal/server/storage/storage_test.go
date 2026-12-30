package storage_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"aptask/internal/server/storage"
)

func TestLocalStoreCRUDAndSecurity(t *testing.T) {
	ctx := context.Background()
	st, err := storage.New(storage.Config{
		Driver:     "local",
		UploadsDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("storage.New(local): %v", err)
	}
	if st.Driver() != "local" {
		t.Fatalf("expected driver 'local', got %q", st.Driver())
	}

	key := "tasks/tsk_123/att_abc-screen.png"
	payload := []byte("fake-png-content-1234567890")
	if err := st.Put(ctx, key, bytes.NewReader(payload), int64(len(payload)), "image/png"); err != nil {
		t.Fatalf("Put: %v", err)
	}

	rc, info, err := st.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: got %q, want %q", got, payload)
	}
	if info.Size != int64(len(payload)) {
		t.Fatalf("size mismatch: got %d, want %d", info.Size, len(payload))
	}

	// Delete removes the object cleanly and Get returns ErrNotFound.
	if err := st.Delete(ctx, key); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, _, err := st.Get(ctx, key); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}

	// Path traversal keys must be rejected.
	for _, badKey := range []string{"../escape.txt", "tasks/../../etc/passwd", "", "tasks//double"} {
		if err := st.Put(ctx, badKey, bytes.NewReader(payload), int64(len(payload)), "text/plain"); err == nil {
			t.Fatalf("expected error for unsafe key %q", badKey)
		}
	}
}

func TestS3StoreSigV4CRUD(t *testing.T) {
	ctx := context.Background()

	type storedObj struct {
		data        []byte
		contentType string
	}
	var mu sync.Mutex
	objects := make(map[string]storedObj)

	fakeS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIA_TEST/20261230/auto/s3/aws4_request, SignedHeaders=") {
			t.Errorf("unexpected Authorization header: %q", auth)
			http.Error(w, "invalid signature", http.StatusForbidden)
			return
		}
		if r.Header.Get("X-Amz-Date") != "20261230T120000Z" {
			t.Errorf("unexpected X-Amz-Date: %q", r.Header.Get("X-Amz-Date"))
			http.Error(w, "bad date", http.StatusForbidden)
			return
		}

		mu.Lock()
		defer mu.Unlock()

		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			sum := sha256.Sum256(body)
			if got := r.Header.Get("X-Amz-Content-Sha256"); got != hex.EncodeToString(sum[:]) {
				t.Errorf("sha256 header mismatch: got %q, want %q", got, hex.EncodeToString(sum[:]))
				http.Error(w, "checksum mismatch", http.StatusBadRequest)
				return
			}
			objects[r.URL.Path] = storedObj{
				data:        body,
				contentType: r.Header.Get("Content-Type"),
			}
			w.WriteHeader(http.StatusOK)

		case http.MethodGet:
			obj, ok := objects[r.URL.Path]
			if !ok {
				http.Error(w, "NoSuchKey", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", obj.contentType)
			_, _ = w.Write(obj.data)

		case http.MethodDelete:
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)

		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}))
	defer fakeS3.Close()

	fixedTime := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	st, err := storage.NewS3Store(storage.S3Config{
		Endpoint:        fakeS3.URL,
		Region:          "auto",
		BucketName:      "aptask-bucket",
		AccessKeyID:     "AKIA_TEST",
		SecretAccessKey: "SECRET_TEST",
		HTTPClient:      fakeS3.Client(),
		Now:             func() time.Time { return fixedTime },
	})
	if err != nil {
		t.Fatalf("NewS3Store: %v", err)
	}
	if st.Driver() != "s3" {
		t.Fatalf("expected driver 's3', got %q", st.Driver())
	}

	key := "tasks/tsk_1/att_9-my screenshot.png"
	payload := []byte("r2-object-bytes")
	if err := st.Put(ctx, key, bytes.NewReader(payload), int64(len(payload)), "image/png"); err != nil {
		t.Fatalf("S3 Put: %v", err)
	}

	rc, info, err := st.Get(ctx, key)
	if err != nil {
		t.Fatalf("S3 Get: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, payload) {
		t.Fatalf("S3 Get mismatch: got %q, want %q", got, payload)
	}
	if info.ContentType != "image/png" {
		t.Fatalf("S3 ContentType = %q, want image/png", info.ContentType)
	}

	if err := st.Delete(ctx, key); err != nil {
		t.Fatalf("S3 Delete: %v", err)
	}
	if _, _, err := st.Get(ctx, key); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after S3 delete, got %v", err)
	}
}
