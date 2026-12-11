//go:build unix

package auth

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestPoolReenablePersistedTOSAfterRestart(t *testing.T) {
	if os.Getenv("YEUTECH_TEST_REENABLE_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPoolReenablePersistedTOSAfterRestart$")
		cmd.Env = append(os.Environ(), "YEUTECH_TEST_REENABLE_CHILD=1",
			"YEUTECH_POOL_REFRESH_LEADER_FILE="+filepath.Join(t.TempDir(), "leader.lock"),
			"YEUTECH_POOL_REFRESH_GATE_FILE=", "YEUTECH_POOL_LEADERSHIP_FILE=")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("pool test: %v\n%s", err, out)
		}
		return
	}

	ctx := WithSkipPersist(context.Background())
	store, err := NewPoolCooldownStateStore(poolTestRoot(t), "", "blue")
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager(nil, nil, nil)
	manager.SetCooldownStateStore(store)
	auth := &Auth{ID: "fixture", Provider: "antigravity", Status: StatusDisabled, Disabled: true,
		Metadata: map[string]any{"access_token": "fixture-token", "disabled": true, "disabled_reason": "TOS_VIOLATION"}}
	if _, err := manager.Register(ctx, auth); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishTerminal(auth.ID, "fixture-model", "fixture-token", "", "tos_violation", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	_, committed, err := manager.Modify(ctx, auth.ID, 0, func(a *Auth) error {
		a.Disabled = false
		a.Status = StatusActive
		a.Metadata["disabled"] = false
		return nil
	})
	if err != nil || !committed {
		t.Fatalf("enable failed: %v", err)
	}
	if err := manager.syncPoolCooldownStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	got, ok := manager.GetByID(auth.ID)
	if !ok || got.Disabled || got.Status == StatusDisabled {
		t.Fatal("pool replayed the old suspension after explicit enable")
	}
	if err := store.PublishTerminal(auth.ID, "fixture-model", "fixture-token", "", "tos_violation", time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := manager.syncPoolCooldownStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	got, _ = manager.GetByID(auth.ID)
	if !got.Disabled {
		t.Fatal("a new provider rejection must still suspend the credential")
	}
}
