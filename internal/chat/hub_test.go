package chat

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/zhafran/trevora-backend/internal/platform/cache"
)

// Two hubs stand in for two API replicas sharing Redis: an event published on one must reach a
// connection held by the other.
func TestHubFanOutAcrossInstances(t *testing.T) {
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rdb, err := cache.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, b := NewHub(rdb, log), NewHub(rdb, log)
	go a.Run(ctx)
	go b.Run(ctx)
	time.Sleep(200 * time.Millisecond) // let subscriptions attach

	user := &client{userID: "u-1", role: "traveller", send: make(chan []byte, 4)}
	admin := &client{userID: "a-1", role: "admin", send: make(chan []byte, 4)}
	b.mu.Lock()
	b.users[user.userID] = map[*client]struct{}{user: {}}
	b.users[admin.userID] = map[*client]struct{}{admin: {}}
	b.mu.Unlock()

	a.SendToUsers(ctx, []string{"u-1"}, Event{Event: "message:new", Payload: map[string]string{"text": "halo"}})
	a.SendToRole(ctx, "admin", Event{Event: "message:new", Payload: map[string]string{"text": "support"}})

	for _, c := range []*client{user, admin} {
		select {
		case raw := <-c.send:
			var ev Event
			if err := json.Unmarshal(raw, &ev); err != nil || ev.Event != "message:new" {
				t.Fatalf("bad event %s", raw)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s did not receive the event from the other instance", c.userID)
		}
	}
	select {
	case raw := <-user.send:
		t.Fatalf("traveller received an admin-only event: %s", raw)
	case <-time.After(200 * time.Millisecond):
	}
}
