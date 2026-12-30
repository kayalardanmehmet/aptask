package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aptask/internal/protocol"
)

type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("server error (%d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("server error (%d)", e.StatusCode)
}

type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

func New(baseURL, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Token:   strings.TrimSpace(token),
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

type WhoAmIResponse struct {
	Worker   protocol.Worker             `json:"worker"`
	Projects []protocol.Project          `json:"projects"`
	Settings *protocol.WorkspaceSettings `json:"settings,omitempty"`
	Version  string                      `json:"version"`
}

type UpsertBindingRequest struct {
	ComponentID string              `json:"component_id"`
	RunnerType  protocol.RunnerType `json:"runner_type"`
	LocalPath   string              `json:"local_path"`
	Hostname    string              `json:"hostname,omitempty"`
}

func (c *Client) WhoAmI(ctx context.Context) (WhoAmIResponse, error) {
	var resp WhoAmIResponse
	if err := c.doJSON(ctx, http.MethodGet, "/api/worker/whoami", nil, &resp); err != nil {
		return WhoAmIResponse{}, err
	}
	return resp, nil
}

func (c *Client) UpsertBinding(ctx context.Context, req UpsertBindingRequest) (protocol.WorkerBinding, error) {
	var resp struct {
		Binding protocol.WorkerBinding `json:"binding"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/worker/bindings", req, &resp); err != nil {
		return protocol.WorkerBinding{}, err
	}
	return resp.Binding, nil
}

func (c *Client) ClaimTask(ctx context.Context, componentIDs []string) (protocol.ClaimTaskResponse, error) {
	var resp protocol.ClaimTaskResponse
	body := protocol.ClaimTaskRequest{ComponentIDs: componentIDs}
	if err := c.doJSON(ctx, http.MethodPost, "/api/worker/tasks/claim", body, &resp); err != nil {
		return protocol.ClaimTaskResponse{}, err
	}
	return resp, nil
}

func (c *Client) UpdateTask(ctx context.Context, taskID string, req protocol.WorkerTaskUpdateRequest) (protocol.Task, error) {
	var resp struct {
		Task protocol.Task `json:"task"`
	}
	if err := c.doJSON(ctx, http.MethodPatch, "/api/worker/tasks/"+url.PathEscape(taskID), req, &resp); err != nil {
		return protocol.Task{}, err
	}
	return resp.Task, nil
}

func (c *Client) GetTask(ctx context.Context, taskRef string) (protocol.WorkerTaskDetailResponse, error) {
	var resp protocol.WorkerTaskDetailResponse
	if err := c.doJSON(ctx, http.MethodGet, "/api/worker/tasks/"+url.PathEscape(taskRef), nil, &resp); err != nil {
		return protocol.WorkerTaskDetailResponse{}, err
	}
	return resp, nil
}

func (c *Client) ListCleanupTasks(ctx context.Context) ([]protocol.CleanupTaskItem, error) {
	var resp struct {
		Tasks []protocol.CleanupTaskItem `json:"tasks"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/worker/tasks/cleanup", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Tasks, nil
}

// DownloadAttachment streams an attachment from the server directly to destPath atomically.
func (c *Client) DownloadAttachment(ctx context.Context, attachmentID, destPath string) error {
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		c.BaseURL+"/api/worker/attachments/"+url.PathEscape(attachmentID),
		nil,
	)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)

	res, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		var errPayload struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &errPayload)
		return &APIError{
			StatusCode: res.StatusCode,
			Message:    errPayload.Error,
		}
	}

	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create attachment dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".dl-*")
	if err != nil {
		return fmt.Errorf("create temp attachment file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, res.Body); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("download attachment %s: %w", attachmentID, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("finalize attachment %s: %w", attachmentID, err)
	}
	cleanup = false
	return nil
}

// UploadTaskAttachments uploads one or more local files to POST /api/worker/tasks/{id}/attachments
// for a task currently claimed by this worker.
func (c *Client) UploadTaskAttachments(ctx context.Context, taskID string, filePaths []string) ([]protocol.TaskAttachment, error) {
	if len(filePaths) == 0 {
		return nil, nil
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, p := range filePaths {
		f, err := os.Open(p)
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", p, err)
		}
		part, err := mw.CreateFormFile("files", filepath.Base(p))
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("create multipart field for %s: %w", p, err)
		}
		if _, err := io.Copy(part, f); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		_ = f.Close()
	}
	if err := mw.Close(); err != nil {
		return nil, fmt.Errorf("finalize multipart upload: %w", err)
	}

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		c.BaseURL+"/api/worker/tasks/"+url.PathEscape(taskID)+"/attachments",
		&body,
	)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	res, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var errPayload struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &errPayload)
		return nil, &APIError{
			StatusCode: res.StatusCode,
			Message:    errPayload.Error,
		}
	}

	var out struct {
		Attachments []protocol.TaskAttachment `json:"attachments"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode upload response: %w", err)
	}
	return out.Attachments, nil
}

// WorkerWSURL returns the WebSocket URL for /api/ws/worker derived from BaseURL.
func (c *Client) WorkerWSURL() (string, error) {
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return "", fmt.Errorf("invalid server url: %w", err)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported server url scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/ws/worker"
	return u.String(), nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, dst any) error {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var errPayload struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &errPayload)
		return &APIError{
			StatusCode: res.StatusCode,
			Message:    errPayload.Error,
		}
	}

	if dst != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, dst); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}
