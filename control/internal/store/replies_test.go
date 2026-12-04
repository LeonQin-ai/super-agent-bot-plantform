package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestReplySurvivesRestartAndBacksOff(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "outbox.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	task, _, err := st.IngestFeishuAppEvent(ctx, FeishuAppScope{Tenant: "a", AppID: "app-a"}, "evt", "user", "chat", "hello", "om_1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.ClaimNextTask(ctx); err != nil {
		t.Fatal(err)
	}
	if err = st.CompleteTask(ctx, task.ID, "answer"); err != nil {
		t.Fatal(err)
	}
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	items, err := st.PendingReplies(ctx, 100)
	if err != nil || len(items) != 1 {
		t.Fatalf("restart: %+v %v", items, err)
	}
	if items[0].Route != "a/app-a" || items[0].MessageID != "om_1" || items[0].Answer != "answer" {
		t.Fatalf("lost reply identity: %+v", items[0])
	}
	if err = st.RecordReplyAttempt(ctx, task.ID, false, 100); err != nil {
		t.Fatal(err)
	}
	items, err = st.PendingReplies(ctx, 129)
	if err != nil || len(items) != 0 {
		t.Fatalf("retry too early: %+v %v", items, err)
	}
	items, err = st.PendingReplies(ctx, 130)
	if err != nil || len(items) != 1 {
		t.Fatalf("retry missing: %+v %v", items, err)
	}
	if err = st.RecordReplyAttempt(ctx, task.ID, false, 130); err != nil {
		t.Fatal(err)
	}
	items, err = st.PendingReplies(ctx, 189)
	if err != nil || len(items) != 0 {
		t.Fatalf("second retry too early: %+v %v", items, err)
	}
	if err = st.RecordReplyAttempt(ctx, task.ID, true, 190); err != nil {
		t.Fatal(err)
	}
	if err = st.RecordReplyAttempt(ctx, task.ID, false, 191); err != nil {
		t.Fatal(err)
	}
	items, err = st.PendingReplies(ctx, 10000)
	if err != nil || len(items) != 0 {
		t.Fatalf("delivered reply requeued: %+v %v", items, err)
	}
}

func TestOnlyFeishuTerminalResultsEnterOutbox(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	a, err := st.CreateAgent(ctx, "a", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{`{"source":"api","message_id":"om_api"}`, `{"source":"feishu"}`, `{}`} {
		task, err := st.CreateTask(ctx, a.ID, "", p)
		if err != nil {
			t.Fatal(err)
		}
		if err = st.FailTask(ctx, task.ID, "failure", "failed"); err != nil {
			t.Fatal(err)
		}
	}
	task, _, err := st.IngestFeishuEvent(ctx, "cancel", "user", "chat", "cancel me", "om_cancel")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.CancelTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	items, err := st.PendingReplies(ctx, 1000)
	if err != nil || len(items) != 0 {
		t.Fatalf("unexpected replies: %+v %v", items, err)
	}
	failed, _, err := st.IngestFeishuEvent(ctx, "failed", "user", "chat", "fail me", "om_failed")
	if err != nil {
		t.Fatal(err)
	}
	if err = st.FailTask(ctx, failed.ID, "message_execution_failed", "failure explanation"); err != nil {
		t.Fatal(err)
	}
	items, err = st.PendingReplies(ctx, 1000)
	if err != nil || len(items) != 1 || items[0].TaskID != failed.ID || items[0].Answer != "failure explanation" {
		t.Fatalf("failed task reply lost: %+v %v", items, err)
	}
}
