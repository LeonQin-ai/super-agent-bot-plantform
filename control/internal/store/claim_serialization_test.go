package store

import (
	"context"
	"errors"
	"testing"
)

func TestClaimSerializesAgentWithoutBlockingOtherAgents(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	a, err := st.CreateAgent(ctx, "tenant-a", "supervisor")
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateAgent(ctx, "tenant-b", "supervisor")
	if err != nil {
		t.Fatal(err)
	}
	first, err := st.CreateTask(ctx, a.ID, "first", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := st.ClaimNextTask(ctx)
	if err != nil || claimed.ID != first.ID {
		t.Fatalf("first claim: %+v %v", claimed, err)
	}
	second, err := st.CreateTask(ctx, a.ID, "second", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.ClaimNextTask(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("busy Agent claim: %v", err)
	}
	other, err := st.CreateTask(ctx, b.ID, "other", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err = st.ClaimNextTask(ctx)
	if err != nil || claimed.ID != other.ID {
		t.Fatalf("other tenant blocked: %+v %v", claimed, err)
	}
	if err = st.CompleteTask(ctx, first.ID, "done"); err != nil {
		t.Fatal(err)
	}
	claimed, err = st.ClaimNextTask(ctx)
	if err != nil || claimed.ID != second.ID {
		t.Fatalf("Agent did not resume: %+v %v", claimed, err)
	}
}
