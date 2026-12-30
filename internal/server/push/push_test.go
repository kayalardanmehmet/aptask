package push_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"
	"testing"

	"aptask/internal/protocol"
	"aptask/internal/server/push"
	"aptask/internal/server/store"
)

type recordedDelivery struct {
	Endpoint string
	Payload  push.NotificationPayload
	Opts     push.SendOptions
}

type fakeSender struct {
	mu          sync.Mutex
	deliveries  []recordedDelivery
	statusByURL map[string]int
}

func (f *fakeSender) Send(_ context.Context, sub store.PushSubscriptionRecord, payload []byte, opts push.SendOptions) (int, error) {
	var parsed push.NotificationPayload
	_ = json.Unmarshal(payload, &parsed)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.deliveries = append(f.deliveries, recordedDelivery{
		Endpoint: sub.Endpoint,
		Payload:  parsed,
		Opts:     opts,
	})
	if code, ok := f.statusByURL[sub.Endpoint]; ok {
		return code, nil
	}
	return http.StatusCreated, nil
}

func (f *fakeSender) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.deliveries)
}

func TestVAPIDKeyPersistenceAndEnvOverride(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "push-keys.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	svc1 := push.NewService(st, push.Config{Subject: "mailto:admin@example.com"}, &fakeSender{})
	if err := svc1.EnsureKeys(ctx); err != nil {
		t.Fatalf("EnsureKeys(1): %v", err)
	}
	pub1 := svc1.PublicKey()
	if pub1 == "" || !svc1.Enabled() {
		t.Fatalf("expected auto-generated VAPID public key")
	}

	// Second boot without env keys must reuse persisted keys.
	svc2 := push.NewService(st, push.Config{Subject: "mailto:admin@example.com"}, &fakeSender{})
	if err := svc2.EnsureKeys(ctx); err != nil {
		t.Fatalf("EnsureKeys(2): %v", err)
	}
	if svc2.PublicKey() != pub1 {
		t.Fatalf("expected persisted VAPID key %q, got %q", pub1, svc2.PublicKey())
	}

	// Explicit env keys override persisted keys.
	svc3 := push.NewService(st, push.Config{
		Subject:    "mailto:admin@example.com",
		PublicKey:  "ENV_PUB_KEY",
		PrivateKey: "ENV_PRIV_KEY",
	}, &fakeSender{})
	if err := svc3.EnsureKeys(ctx); err != nil {
		t.Fatalf("EnsureKeys(3): %v", err)
	}
	if svc3.PublicKey() != "ENV_PUB_KEY" {
		t.Fatalf("expected env override public key, got %q", svc3.PublicKey())
	}
}

func TestDispatchAndStaleSubscriptionPruning(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "push-dispatch.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	user, err := st.CreateUser(ctx, "dev@example.com", "Dev", "hash", protocol.RoleAdmin)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	_, err = st.UpsertPushSubscription(ctx, user.ID, "https://push.example/active", "p256dh-1", "auth-1", "Chrome")
	if err != nil {
		t.Fatalf("Upsert active sub: %v", err)
	}
	_, err = st.UpsertPushSubscription(ctx, user.ID, "https://push.example/expired", "p256dh-2", "auth-2", "Safari")
	if err != nil {
		t.Fatalf("Upsert expired sub: %v", err)
	}

	sender := &fakeSender{
		statusByURL: map[string]int{
			"https://push.example/active":  http.StatusCreated,
			"https://push.example/expired": http.StatusGone,
		},
	}

	svc := push.NewService(st, push.Config{Subject: "mailto:admin@example.com"}, sender)
	if err := svc.EnsureKeys(ctx); err != nil {
		t.Fatalf("EnsureKeys: %v", err)
	}

	// SendTest verifies synchronous delivery + 410 Gone auto-pruning.
	report, err := svc.SendTest(ctx, user.ID)
	if err != nil {
		t.Fatalf("SendTest: %v", err)
	}
	if report.Attempted != 2 || report.Sent != 1 || report.Removed != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}

	remaining, err := st.ListAllPushSubscriptions(ctx)
	if err != nil {
		t.Fatalf("ListAllPushSubscriptions: %v", err)
	}
	if len(remaining) != 1 || remaining[0].Endpoint != "https://push.example/active" {
		t.Fatalf("expected only active subscription remaining, got %+v", remaining)
	}

	// NotifyTaskStatus dispatches asynchronously with deep-link URL.
	svc.NotifyTaskStatus(protocol.Task{
		ID:              "tsk_42",
		SeqNum:          42,
		ProjectID:       "prj_99",
		Title:           "Fix mobile header padding",
		Status:          protocol.TaskStatusNeedsInput,
		PendingQuestion: "Should we keep sticky search on mobile?",
	})
	svc.Shutdown()

	if sender.count() != 3 {
		t.Fatalf("expected 3 total deliveries (2 test + 1 task), got %d", sender.count())
	}
	last := sender.deliveries[2]
	if last.Payload.URL != "/projects/prj_99?task=tsk_42" {
		t.Fatalf("unexpected deep-link URL: %q", last.Payload.URL)
	}
	if last.Payload.Status != protocol.TaskStatusNeedsInput {
		t.Fatalf("unexpected status: %q", last.Payload.Status)
	}
}
