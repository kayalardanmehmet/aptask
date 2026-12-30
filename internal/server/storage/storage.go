package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ErrNotFound is returned when the requested storage key does not exist.
var ErrNotFound = errors.New("storage object not found")

// ObjectInfo describes metadata returned by Store.Get.
type ObjectInfo struct {
	ContentType string
	Size        int64
}

// Store is the pluggable attachment storage backend implemented by local disk and S3/R2 drivers.
type Store interface {
	Driver() string
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	Get(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error)
	Delete(ctx context.Context, key string) error
}

// Config selects and configures a storage backend.
type Config struct {
	Driver            string // "local" (default) or "s3"
	UploadsDir        string
	S3Endpoint        string
	S3Region          string
	S3BucketName      string
	S3AccessKeyID     string
	S3SecretAccessKey string
	HTTPClient        *http.Client
}

// New constructs the configured storage driver.
func New(cfg Config) (Store, error) {
	driver := strings.ToLower(strings.TrimSpace(cfg.Driver))
	if driver == "" {
		driver = "local"
	}

	switch driver {
	case "local":
		dir := strings.TrimSpace(cfg.UploadsDir)
		if dir == "" {
			dir = "./data/uploads"
		}
		return NewLocalStore(dir)
	case "s3", "r2":
		return NewS3Store(S3Config{
			Endpoint:        cfg.S3Endpoint,
			Region:          cfg.S3Region,
			BucketName:      cfg.S3BucketName,
			AccessKeyID:     cfg.S3AccessKeyID,
			SecretAccessKey: cfg.S3SecretAccessKey,
			HTTPClient:      cfg.HTTPClient,
		})
	default:
		return nil, fmt.Errorf("unsupported storage driver %q (expected 'local' or 's3')", cfg.Driver)
	}
}

func validateKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	key = strings.TrimLeft(key, "/")
	if key == "" {
		return "", errors.New("storage key cannot be empty")
	}
	if strings.Contains(key, "\\") || strings.Contains(key, "\x00") {
		return "", fmt.Errorf("invalid storage key %q", key)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("invalid storage key segment in %q", key)
		}
	}
	return key, nil
}
