package server

import (
	"os"
	"strconv"
	"strings"
)

const defaultMaxUploadBytes int64 = 20 << 20 // 20 MiB

type Config struct {
	Addr          string
	DBPath        string
	WebDist       string
	AdminEmail    string
	AdminName     string
	AdminPassword string
	CookieSecure  bool

	// Attachment storage
	StorageDriver     string
	UploadsDir        string
	MaxUploadBytes    int64
	S3Endpoint        string
	S3Region          string
	S3BucketName      string
	S3AccessKeyID     string
	S3SecretAccessKey string

	// VAPID Web Push
	VAPIDSubject    string
	VAPIDPublicKey  string
	VAPIDPrivateKey string
}

func LoadConfigFromEnv() Config {
	baseURL := os.Getenv("APTASK_BASE_URL")
	cookieSecure := strings.HasPrefix(strings.ToLower(baseURL), "https://")
	if v := strings.ToLower(os.Getenv("APTASK_COOKIE_SECURE")); v == "true" || v == "1" {
		cookieSecure = true
	} else if v == "false" || v == "0" {
		cookieSecure = false
	}

	adminEmail := envOrDefault("APTASK_ADMIN_EMAIL", "admin@example.com")
	maxUpload := defaultMaxUploadBytes
	if raw := strings.TrimSpace(os.Getenv("APTASK_MAX_UPLOAD_BYTES")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			maxUpload = parsed
		}
	}

	return Config{
		Addr:              envOrDefault("APTASK_ADDR", ":8080"),
		DBPath:            envOrDefault("APTASK_DB_PATH", "./data/aptask.db"),
		WebDist:           envOrDefault("APTASK_WEB_DIST", "./web/dist"),
		AdminEmail:        adminEmail,
		AdminName:         envOrDefault("APTASK_ADMIN_NAME", "Admin"),
		AdminPassword:     os.Getenv("APTASK_ADMIN_PASSWORD"),
		CookieSecure:      cookieSecure,
		StorageDriver:     envOrDefault("APTASK_STORAGE_DRIVER", "local"),
		UploadsDir:        envOrDefault("APTASK_UPLOADS_DIR", "./data/uploads"),
		MaxUploadBytes:    maxUpload,
		S3Endpoint:        strings.TrimSpace(os.Getenv("S3_ENDPOINT")),
		S3Region:          envOrDefault("S3_REGION", "auto"),
		S3BucketName:      strings.TrimSpace(os.Getenv("S3_BUCKET_NAME")),
		S3AccessKeyID:     strings.TrimSpace(os.Getenv("S3_ACCESS_KEY_ID")),
		S3SecretAccessKey: strings.TrimSpace(os.Getenv("S3_SECRET_ACCESS_KEY")),
		VAPIDSubject:      envOrDefault("VAPID_SUBJECT", "mailto:"+adminEmail),
		VAPIDPublicKey:    strings.TrimSpace(os.Getenv("VAPID_PUBLIC_KEY")),
		VAPIDPrivateKey:   strings.TrimSpace(os.Getenv("VAPID_PRIVATE_KEY")),
	}
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
