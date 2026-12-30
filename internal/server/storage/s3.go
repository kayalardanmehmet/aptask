package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const emptyPayloadSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// S3Config configures the pure-Go S3 / Cloudflare R2 / MinIO storage driver.
type S3Config struct {
	Endpoint        string
	Region          string
	BucketName      string
	AccessKeyID     string
	SecretAccessKey string
	HTTPClient      *http.Client
	Now             func() time.Time
}

// S3Store implements Store using pure-Go AWS Signature Version 4 over HTTPS path-style requests.
// This guarantees zero external SDK bloat and clean compatibility with Cloudflare R2, AWS S3, and MinIO.
type S3Store struct {
	endpoint        *url.URL
	region          string
	bucket          string
	accessKeyID     string
	secretAccessKey string
	client          *http.Client
	now             func() time.Time
}

func NewS3Store(cfg S3Config) (*S3Store, error) {
	endpointRaw := strings.TrimSpace(cfg.Endpoint)
	bucket := strings.TrimSpace(cfg.BucketName)
	accessKey := strings.TrimSpace(cfg.AccessKeyID)
	secretKey := strings.TrimSpace(cfg.SecretAccessKey)
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "auto"
	}

	if bucket == "" {
		return nil, errors.New("S3_BUCKET_NAME is required when APTASK_STORAGE_DRIVER=s3")
	}
	if accessKey == "" || secretKey == "" {
		return nil, errors.New("S3_ACCESS_KEY_ID and S3_SECRET_ACCESS_KEY are required when APTASK_STORAGE_DRIVER=s3")
	}
	if endpointRaw == "" {
		endpointRaw = fmt.Sprintf("https://s3.%s.amazonaws.com", region)
	}
	parsed, err := url.Parse(strings.TrimRight(endpointRaw, "/"))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid S3_ENDPOINT %q", endpointRaw)
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	return &S3Store{
		endpoint:        parsed,
		region:          region,
		bucket:          bucket,
		accessKeyID:     accessKey,
		secretAccessKey: secretKey,
		client:          httpClient,
		now:             nowFn,
	}, nil
}

func (s *S3Store) Driver() string {
	return "s3"
}

func (s *S3Store) objectPath(key string) (string, error) {
	cleanKey, err := validateKey(key)
	if err != nil {
		return "", err
	}
	basePath := strings.TrimRight(s.endpoint.Path, "/")
	segments := []string{awsEncodeURISegment(s.bucket)}
	for _, seg := range strings.Split(cleanKey, "/") {
		segments = append(segments, awsEncodeURISegment(seg))
	}
	return basePath + "/" + strings.Join(segments, "/"), nil
}

func (s *S3Store) buildRequest(ctx context.Context, method, key string, body []byte, contentType string) (*http.Request, error) {
	canonicalURI, err := s.objectPath(key)
	if err != nil {
		return nil, err
	}

	rawURL := s.endpoint.Scheme + "://" + s.endpoint.Host + canonicalURI
	var bodyReader io.Reader
	payloadHash := emptyPayloadSHA256
	if body != nil {
		bodyReader = bytes.NewReader(body)
		sum := sha256.Sum256(body)
		payloadHash = hex.EncodeToString(sum[:])
	}

	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = int64(len(body))
	}

	now := s.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Host = s.endpoint.Host
	req.Header.Set("Host", s.endpoint.Host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	signHeaders := map[string]string{
		"host":                 s.endpoint.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if contentType != "" {
		signHeaders["content-type"] = strings.TrimSpace(contentType)
	}

	keys := make([]string, 0, len(signHeaders))
	for k := range signHeaders {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var canonicalHeaders strings.Builder
	for _, k := range keys {
		canonicalHeaders.WriteString(k)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(signHeaders[k])
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(keys, ";")

	canonicalRequest := strings.Join([]string{
		method,
		canonicalURI,
		"", // no query parameters
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	reqHash := sha256.Sum256([]byte(canonicalRequest))
	credentialScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		hex.EncodeToString(reqHash[:]),
	}, "\n")

	signingKey := deriveSigningKey(s.secretAccessKey, dateStamp, s.region, "s3")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	authHeader := fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.accessKeyID, credentialScope, signedHeaders, signature,
	)
	req.Header.Set("Authorization", authHeader)
	return req, nil
}

func (s *S3Store) Put(ctx context.Context, key string, r io.Reader, _ int64, contentType string) error {
	payload, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("read s3 upload payload: %w", err)
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	req, err := s.buildRequest(ctx, http.MethodPut, key, payload, contentType)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("s3 put %s: %w", key, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("s3 put %s failed (%d): %s", key, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return nil
}

func (s *S3Store) Get(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error) {
	req, err := s.buildRequest(ctx, http.MethodGet, key, nil, "")
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, ObjectInfo{}, fmt.Errorf("s3 get %s: %w", key, err)
	}

	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, ObjectInfo{}, ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		return nil, ObjectInfo{}, fmt.Errorf("s3 get %s failed (%d): %s", key, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}

	return resp.Body, ObjectInfo{
		ContentType: resp.Header.Get("Content-Type"),
		Size:        resp.ContentLength,
	}, nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	req, err := s.buildRequest(ctx, http.MethodDelete, key, nil, "")
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("s3 delete %s: %w", key, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	return fmt.Errorf("s3 delete %s failed (%d): %s", key, resp.StatusCode, strings.TrimSpace(string(snippet)))
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func deriveSigningKey(secretKey, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

// awsEncodeURISegment percent-encodes a single URI path segment per AWS SigV4 (RFC 3986 unreserved).
func awsEncodeURISegment(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
