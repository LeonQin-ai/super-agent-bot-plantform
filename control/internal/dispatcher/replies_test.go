package dispatcher

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/LeonQin-ai/super-agent-bot-plantform/control/internal/store"
)

func TestReplyRetryDoesNotRerunAgentOrChangeApplication(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	task, _, err := st.IngestFeishuAppEvent(ctx, store.FeishuAppScope{Tenant: "tenant", AppID: "app"}, "evt", "user", "chat", "work", "om_original")
	if err != nil {
		t.Fatal(err)
	}
	task, err = st.ClaimNextTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	runs, attempts := 0, 0
	d := New(st, nil)
	d.ConfigureAgentRuntime(func(context.Context, string, string, string) (string, error) { runs++; return "actual result", nil })
	d.ConfigureScopedReplies(func(_ context.Context, route, message, id, answer string) error {
		attempts++
		if route != "tenant/app" || message != "om_original" || id != task.ID || answer != "actual result" {
			t.Fatalf("reply identity changed: %q %q %q %q", route, message, id, answer)
		}
		return errors.New("temporary delivery error")
	})
	d.dispatch(ctx, task)
	d.deliverReplies(ctx)
	if runs != 1 || attempts != 1 {
		t.Fatalf("unexpected runs=%d attempts=%d", runs, attempts)
	}
	// Advance the persisted retry deadline without sleeping.
	if err = st.RecordReplyAttempt(ctx, task.ID, false, time.Now().Unix()-1000); err != nil {
		t.Fatal(err)
	}
	restarted := New(st, nil)
	restarted.ConfigureScopedReplies(func(_ context.Context, route, message, id, answer string) error {
		attempts++
		if route != "tenant/app" || message != "om_original" || id != task.ID || answer != "actual result" {
			t.Fatal("retry changed original reply")
		}
		return nil
	})
	restarted.deliverReplies(ctx)
	restarted.deliverReplies(ctx)
	if runs != 1 || attempts != 2 {
		t.Fatalf("retry replayed task or reply: runs=%d attempts=%d", runs, attempts)
	}
}
