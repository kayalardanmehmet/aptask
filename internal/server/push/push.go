package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"aptask/internal/protocol"
	"aptask/internal/server/store"
)

const (
	settingVAPIDPublicKey  = "vapid_public_key"
	settingVAPIDPrivateKey = "vapid_private_key"
	defaultPushTTL         = 3600 // 1 hour
	defaultDispatchTimeout = 10 * time.Second
	maxConcurrentSends     = 8
)

// NotificationPayload is the JSON body decrypted and displayed by the PWA Service Worker.
type NotificationPayload struct {
	Title  string              `json:"title"`
	Body   string              `json:"body"`
	URL    string              `json:"url"`
	Tag    string              `json:"tag,omitempty"`
	Status protocol.TaskStatus `json:"status,omitempty"`
	TaskID string              `json:"task_id,omitempty"`
	SeqNum int                 `json:"seq_num,omitempty"`
}

// Config configures VAPID identity for Web Push notifications.
type Config struct {
	Subject    string
	PublicKey  string
	PrivateKey string
}

// Sender sends a single encrypted Web Push notification to a browser push endpoint.
// Returning an HTTP status code (e.g. 201, 404, 410) lets Service prune expired subscriptions.
type Sender interface {
	Send(ctx context.Context, sub store.PushSubscriptionRecord, payload []byte, opts SendOptions) (statusCode int, err error)
}

type SendOptions struct {
	Subject         string
	VAPIDPublicKey  string
	VAPIDPrivateKey string
	TTL             int
	Urgency         webpush.Urgency
}

// WebPushSender implements Sender using github.com/SherClockHolmes/webpush-go.
type WebPushSender struct {
	HTTPClient *http.Client
}

func (s *WebPushSender) Send(ctx context.Context, sub store.PushSubscriptionRecord, payload []byte, opts SendOptions) (int, error) {
	subscriber := strings.TrimSpace(opts.Subject)
	if !strings.HasPrefix(strings.ToLower(subscriber), "https://") {
		subscriber = strings.TrimPrefix(subscriber, "mailto:")
	}
	if subscriber == "" {
		subscriber = "admin@example.com"
	}

	httpClient := s.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultDispatchTimeout}
	}

	resp, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{
		Endpoint: sub.Endpoint,
		Keys: webpush.Keys{
			P256dh: sub.P256DH,
			Auth:   sub.Auth,
		},
	}, &webpush.Options{
		HTTPClient:      httpClient,
		Subscriber:      subscriber,
		VAPIDPublicKey:  opts.VAPIDPublicKey,
		VAPIDPrivateKey: opts.VAPIDPrivateKey,
		TTL:             opts.TTL,
		Urgency:         opts.Urgency,
	})
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
			return resp.StatusCode, err
		}
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, nil
}

// DispatchReport summarizes the outcome of sending a notification batch.
type DispatchReport struct {
	Attempted int `json:"attempted"`
	Sent      int `json:"sent"`
	Removed   int `json:"removed"`
	Failed    int `json:"failed"`
}

// Service manages VAPID keys and dispatches Web Push notifications to subscribed PWA devices.
type Service struct {
	store   *store.Store
	sender  Sender
	subject string

	mu         sync.RWMutex
	publicKey  string
	privateKey string

	sem chan struct{}
	wg  sync.WaitGroup
}

func NewService(st *store.Store, cfg Config, sender Sender) *Service {
	if sender == nil {
		sender = &WebPushSender{}
	}
	subject := strings.TrimSpace(cfg.Subject)
	if subject == "" {
		subject = "mailto:admin@example.com"
	}
	return &Service{
		store:      st,
		sender:     sender,
		subject:    subject,
		publicKey:  strings.TrimSpace(cfg.PublicKey),
		privateKey: strings.TrimSpace(cfg.PrivateKey),
		sem:        make(chan struct{}, maxConcurrentSends),
	}
}

// EnsureKeys resolves VAPID keys from env config, persisted server_settings, or generates and saves a new keypair.
func (s *Service) EnsureKeys(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.publicKey != "" && s.privateKey != "" {
		return nil
	}

	if s.store != nil {
		pub, errPub := s.store.GetSetting(ctx, settingVAPIDPublicKey)
		priv, errPriv := s.store.GetSetting(ctx, settingVAPIDPrivateKey)
		if errPub == nil && errPriv == nil && strings.TrimSpace(pub) != "" && strings.TrimSpace(priv) != "" {
			s.publicKey = strings.TrimSpace(pub)
			s.privateKey = strings.TrimSpace(priv)
			return nil
		}
		if errPub != nil && !errors.Is(errPub, store.ErrNotFound) {
			return fmt.Errorf("load vapid public key: %w", errPub)
		}
		if errPriv != nil && !errors.Is(errPriv, store.ErrNotFound) {
			return fmt.Errorf("load vapid private key: %w", errPriv)
		}
	}

	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return fmt.Errorf("generate vapid keys: %w", err)
	}
	if s.store != nil {
		if err := s.store.SetSetting(ctx, settingVAPIDPublicKey, pub); err != nil {
			return fmt.Errorf("persist vapid public key: %w", err)
		}
		if err := s.store.SetSetting(ctx, settingVAPIDPrivateKey, priv); err != nil {
			return fmt.Errorf("persist vapid private key: %w", err)
		}
	}
	s.publicKey = pub
	s.privateKey = priv
	log.Printf("Generated and persisted new VAPID keypair for Web Push notifications")
	return nil
}

func (s *Service) PublicKey() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.publicKey
}

func (s *Service) Enabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.publicKey != "" && s.privateKey != ""
}

// Shutdown waits briefly for any in-flight async push deliveries to finish.
func (s *Service) Shutdown() {
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

// ShouldNotifyStatus reports whether transitioning into status triggers a team Web Push notification.
func ShouldNotifyStatus(status protocol.TaskStatus) bool {
	switch status {
	case protocol.TaskStatusNeedsInput, protocol.TaskStatusInReview, protocol.TaskStatusFailed:
		return true
	default:
		return false
	}
}

// BuildTaskNotification constructs the notification title, body, and deep-link URL for a task attention state.
func BuildTaskNotification(task protocol.Task) NotificationPayload {
	var prefix string
	var body string

	switch task.Status {
	case protocol.TaskStatusNeedsInput:
		prefix = "Needs Input"
		body = strings.TrimSpace(task.PendingQuestion)
		if body == "" {
			body = "AI agent asked a clarifying question and is waiting for your reply."
		}
	case protocol.TaskStatusInReview:
		prefix = "Ready for Review"
		body = strings.TrimSpace(task.ResultSummary)
		if body == "" {
			body = "Branch pushed and ready for your review."
		}
	case protocol.TaskStatusFailed:
		prefix = "Task Failed"
		body = strings.TrimSpace(task.ResultSummary)
		if body == "" {
			body = "Task execution failed. Open task details to inspect logs or retry."
		}
	default:
		prefix = "Task Updated"
		body = strings.TrimSpace(task.ResultSummary)
	}

	title := fmt.Sprintf("%s · #%d %s", prefix, task.SeqNum, strings.TrimSpace(task.Title))
	if len(title) > 120 {
		title = title[:117] + "..."
	}
	body = collapseWhitespace(body)
	if len(body) > 180 {
		body = body[:177] + "..."
	}

	return NotificationPayload{
		Title:  title,
		Body:   body,
		URL:    fmt.Sprintf("/projects/%s?task=%s", task.ProjectID, task.ID),
		Tag:    fmt.Sprintf("aptask-task-%s", task.ID),
		Status: task.Status,
		TaskID: task.ID,
		SeqNum: task.SeqNum,
	}
}

// NotifyTaskStatus asynchronously delivers a Web Push notification to all subscribed devices.
func (s *Service) NotifyTaskStatus(task protocol.Task) {
	if !ShouldNotifyStatus(task.Status) || !s.Enabled() || s.store == nil {
		return
	}
	payload := BuildTaskNotification(task)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), defaultDispatchTimeout)
		defer cancel()

		subs, err := s.store.ListAllPushSubscriptions(ctx)
		if err != nil || len(subs) == 0 {
			return
		}
		_ = s.dispatchBatch(ctx, subs, payload, webpush.UrgencyHigh)
	}()
}

// SendTest synchronously sends a test notification to all push subscriptions registered by userID.
func (s *Service) SendTest(ctx context.Context, userID string) (DispatchReport, error) {
	if !s.Enabled() {
		return DispatchReport{}, errors.New("web push notifications are not configured")
	}
	if s.store == nil {
		return DispatchReport{}, errors.New("store unavailable")
	}
	subs, err := s.store.ListPushSubscriptionsByUser(ctx, userID)
	if err != nil {
		return DispatchReport{}, err
	}
	if len(subs) == 0 {
		return DispatchReport{}, nil
	}

	payload := NotificationPayload{
		Title: "aptask · Notifications active",
		Body:  "You will receive alerts when tasks need input, enter review, or fail.",
		URL:   "/",
		Tag:   "aptask-test",
	}
	return s.dispatchBatch(ctx, subs, payload, webpush.UrgencyNormal), nil
}

func (s *Service) dispatchBatch(ctx context.Context, subs []store.PushSubscriptionRecord, payload NotificationPayload, urgency webpush.Urgency) DispatchReport {
	raw, err := json.Marshal(payload)
	if err != nil {
		return DispatchReport{}
	}

	s.mu.RLock()
	opts := SendOptions{
		Subject:         s.subject,
		VAPIDPublicKey:  s.publicKey,
		VAPIDPrivateKey: s.privateKey,
		TTL:             defaultPushTTL,
		Urgency:         urgency,
	}
	s.mu.RUnlock()

	var reportMu sync.Mutex
	report := DispatchReport{Attempted: len(subs)}

	var batchWG sync.WaitGroup
	for _, sub := range subs {
		batchWG.Add(1)
		s.sem <- struct{}{}
		go func(sub store.PushSubscriptionRecord) {
			defer batchWG.Done()
			defer func() { <-s.sem }()

			sendCtx, cancel := context.WithTimeout(ctx, defaultDispatchTimeout)
			statusCode, sendErr := s.sender.Send(sendCtx, sub, raw, opts)
			cancel()

			if sendErr == nil && statusCode >= 200 && statusCode < 300 {
				reportMu.Lock()
				report.Sent++
				reportMu.Unlock()
				return
			}

			// 404 Not Found or 410 Gone means the push subscription expired or was revoked by the browser.
			if statusCode == http.StatusNotFound || statusCode == http.StatusGone {
				_ = s.store.DeletePushSubscriptionByEndpoint(context.Background(), sub.Endpoint)
				reportMu.Lock()
				report.Removed++
				reportMu.Unlock()
				return
			}

			reportMu.Lock()
			report.Failed++
			reportMu.Unlock()
			log.Printf("webpush delivery failed (status=%d, endpoint=%s): %v", statusCode, truncateEndpoint(sub.Endpoint), sendErr)
		}(sub)
	}
	batchWG.Wait()
	return report
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateEndpoint(ep string) string {
	if len(ep) <= 48 {
		return ep
	}
	return ep[:45] + "..."
}
