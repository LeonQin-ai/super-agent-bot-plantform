package evolverbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LeonQin-ai/super-agent-bot-plantform/control/internal/store"
)

func TestBridgeTracksAcknowledgementsAndTenantScope(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "platform with space.db")
	platform, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = platform.Close() })
	allowed, err := platform.CreateAgent(ctx, "tenant-a", "supervisor")
	if err != nil {
		t.Fatal(err)
	}
	private, err := platform.CreateAgent(ctx, "tenant-b", "supervisor")
	if err != nil {
		t.Fatal(err)
	}
	const prompt = `{"source":"api","content":"private message"}`
	late, err := platform.CreateTask(ctx, allowed.ID, "older-task", prompt)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := platform.ClaimNextTask(ctx)
	if err != nil || claimed.ID != late.ID {
		t.Fatalf("claim delayed task: %+v, %v", claimed, err)
	}
	for _, agent := range []string{private.ID, allowed.ID} {
		task, err := platform.CreateTask(ctx, agent, "failed-task", prompt)
		if err != nil {
			t.Fatal(err)
		}
		if err := platform.FailTask(ctx, task.ID, "private-error-code", "private error result"); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	var bodies []string
	var traces []observation
	var invalidReceipt = true
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/traces" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("t", 32) {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		var obs observation
		if err != nil || json.Unmarshal(body, &obs) != nil {
			http.Error(w, "invalid observation", http.StatusBadRequest)
			return
		}
		mu.Lock()
		bodies = append(bodies, string(body))
		traces = append(traces, obs)
		ack := obs.ID
		if invalidReceipt {
			ack = "mismatched-id"
			invalidReceipt = false
		}
		mu.Unlock()
		fmt.Fprintf(w, `{"id":%q}`, ack)
	}))
	t.Cleanup(listener.Close)
	cfg := Config{
		PlatformDB: dbPath, Checkpoint: filepath.Join(dir, "cursor.db"), Tenant: "tenant-a", Source: "fixture", EvolverURL: listener.URL,
		IDKey: strings.Repeat("k", 32), Token: strings.Repeat("t", 32),
	}
	bridge, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.conn.ExecContext(ctx, "CREATE TABLE platform.bridge_test_writes (denied TEXT)"); err == nil {
		t.Fatal("platform was not attached read-only")
	}
	if n, err := bridge.Poll(ctx); err == nil || n != 0 {
		t.Fatalf("invalid acknowledgement updated cursor: %d %v", n, err)
	}
	if err := bridge.Close(); err != nil {
		t.Fatal(err)
	}
	bridge, err = Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := bridge.Poll(ctx); err != nil || n != 1 {
		t.Fatalf("restart did not retry only the allowed terminal task: %d %v", n, err)
	}
	if err := platform.CompleteTask(ctx, late.ID, "private successful result"); err != nil {
		t.Fatal(err)
	}
	if n, err := bridge.Poll(ctx); err != nil || n != 1 {
		t.Fatalf("late completion was skipped: %d %v", n, err)
	}
	if err := bridge.Close(); err != nil {
		t.Fatal(err)
	}
	bridge, err = Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := bridge.Poll(ctx); err != nil || n != 0 {
		t.Fatalf("acknowledged tasks were sent again: %d %v", n, err)
	}
	if err := bridge.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(traces) != 3 || traces[0] != traces[1] || traces[0].Category != "execution" || traces[0].Succeeded ||
		!traces[2].Succeeded || traces[2].Category != "success" || !strings.HasPrefix(traces[2].ID, "platform-") {
		t.Errorf("unexpected deduplicable outcomes: %+v", traces)
	}
	for _, body := range bodies {
		for _, marker := range []string{"private", "tenant-", allowed.ID, late.ID, "retry_succeeded", "trusted"} {
			if strings.Contains(body, marker) {
				t.Errorf("private or privileged field in outbound body: %s", body)
			}
		}
	}
	mu.Unlock()
	cfg.Tenant = "tenant-b"
	if other, err := Open(ctx, cfg); err == nil {
		_ = other.Close()
		t.Fatal("cursor was rebound to another tenant")
	}
}

func TestEndpointRejectsUntrustedOrigins(t *testing.T) {
	for _, raw := range []string{"http://192.0.2.1:8085", "http://localhost:8085", "http://127.0.0.1", "http://127.0.0.1:8085/path", "https://user@localhost", "https://localhost?", "https://localhost#"} {
		if _, err := endpoint(raw); err == nil {
			t.Errorf("unexpected endpoint acceptance: %q", raw)
		}
	}
	for _, raw := range []string{"https://evolver.example.test", "http://127.0.0.1:8085", "http://[::1]:8085/"} {
		if got, err := endpoint(raw); err != nil || !strings.HasSuffix(got, "/v1/traces") {
			t.Errorf("unexpected endpoint rejection: %q: %s %v", raw, got, err)
		}
	}
}
