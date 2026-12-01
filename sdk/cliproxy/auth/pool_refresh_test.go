//go:build unix

package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/poollease"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func TestPoolNonLeaderDoesNotSendCredentialRefresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leader.lock")
	lease := poollease.New(path)
	if ok, err := lease.TryAcquire(); err != nil || !ok {
		t.Fatal("leader unavailable", err)
	}
	defer lease.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPoolNonLeaderRefreshChild$")
	cmd.Env = append(os.Environ(), "YEUTECH_POOL_REFRESH_LEADER_FILE="+path, "POOL_REFRESH_CHILD=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v %s", err, output)
	}
}

func TestPoolNonLeaderRefreshChild(t *testing.T) {
	if os.Getenv("POOL_REFRESH_CHILD") != "1" {
		return
	}
	manager := NewManager(nil, nil, nil)
	executor := &unauthorizedRefreshExecutor{id: "xai"}
	manager.RegisterExecutor(executor)
	value := &Auth{ID: "synthetic", Provider: "xai", Status: StatusActive, Metadata: map[string]any{"refresh_token": "synthetic"}}
	if _, err := manager.Register(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	_, err := manager.ForceRefreshAuth(context.Background(), value.ID)
	if failure, ok := err.(*Error); !ok || failure.Code != "pool_refresh_not_leader" || failure.HTTPStatus != 503 {
		t.Fatalf("wrong error: %v", err)
	}
	if executor.RefreshCalls() != 0 {
		t.Fatal("worker sent a refresh grant")
	}
	store := NewFileCooldownStateStore(filepath.Dir(os.Getenv("YEUTECH_POOL_REFRESH_LEADER_FILE")))
	if err := store.Save(context.Background(), []CooldownStateRecord{{AuthID: "synthetic"}}); !errors.Is(err, poollease.ErrNotLeader) {
		t.Fatalf("non-leader wrote shared cooldown state: %v", err)
	}
}

type eofThenSuccessExecutor struct {
	id    string
	calls atomic.Int32
}

func (e *eofThenSuccessExecutor) Identifier() string { return e.id }
func (e *eofThenSuccessExecutor) Execute(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}
func (e *eofThenSuccessExecutor) ExecuteStream(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return nil, nil
}
func (e *eofThenSuccessExecutor) CountTokens(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}
func (e *eofThenSuccessExecutor) HttpRequest(context.Context, *Auth, *http.Request) (*http.Response, error) {
	return nil, nil
}
func (e *eofThenSuccessExecutor) Refresh(_ context.Context, auth *Auth) (*Auth, error) {
	if e.calls.Add(1) == 1 {
		return nil, io.EOF
	}
	updated := auth.Clone()
	if updated.Metadata == nil {
		updated.Metadata = map[string]any{}
	}
	updated.Metadata["access_token"] = "fresh-access-token"
	updated.Metadata["expired"] = time.Now().Add(time.Hour).Format(time.RFC3339)
	return updated, nil
}

type stubFileStore struct{ saved *Auth }

func (s *stubFileStore) List(context.Context) ([]*Auth, error) {
	if s.saved == nil {
		return nil, nil
	}
	return []*Auth{s.saved.Clone()}, nil
}
func (s *stubFileStore) Save(_ context.Context, auth *Auth) (string, error) {
	s.saved = auth.Clone()
	return auth.ID, nil
}
func (s *stubFileStore) Delete(context.Context, string) error { return nil }

func TestPoolAntigravityTransientEOFRecoversWithoutClaimLockout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leader.lock")
	cmd := exec.Command(os.Args[0], "-test.run=^TestPoolAntigravityTransientEOFChild$")
	cmd.Env = append(os.Environ(), "YEUTECH_POOL_REFRESH_LEADER_FILE="+path, "POOL_REFRESH_EOF_CHILD=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v %s", err, output)
	}
}

func TestPoolAntigravityTransientEOFChild(t *testing.T) {
	if os.Getenv("POOL_REFRESH_EOF_CHILD") != "1" {
		return
	}
	// 1) Antigravity (non-rotating Google OAuth) must recover from a stale fence + transient EOF.
	agStore := &stubFileStore{}
	agMgr := NewManager(agStore, nil, nil)
	agExec := &eofThenSuccessExecutor{id: "antigravity"}
	agMgr.RegisterExecutor(agExec)
	agAuth := &Auth{
		ID:         "antigravity-test.json",
		Provider:   "antigravity",
		Status:     StatusActive,
		Attributes: map[string]string{AttributeSourceBackend: AuthSourceFile},
		Metadata:   map[string]any{"access_token": "old-access", "refresh_token": "reusable-refresh"},
	}
	if _, err := agMgr.Register(context.Background(), agAuth); err != nil {
		t.Fatal(err)
	}
	// Simulate a stale claim file left by an older build.
	if _, err := poollease.BeginRefresh(agAuth.ID, "old-access", "reusable-refresh"); err != nil {
		t.Fatalf("seed stale claim: %v", err)
	}
	if _, err := agMgr.ForceRefreshAuth(context.Background(), agAuth.ID); !errors.Is(err, io.EOF) {
		t.Fatalf("first antigravity refresh want io.EOF, got %v", err)
	}
	updated, err := agMgr.ForceRefreshAuth(context.Background(), agAuth.ID)
	if err != nil {
		t.Fatalf("second antigravity refresh must succeed after EOF, got %v", err)
	}
	if updated == nil || updated.Metadata["access_token"] != "fresh-access-token" {
		t.Fatalf("expected refreshed access token, got %+v", updated)
	}

	// 2) Single-use rotating provider (xai) must still fence ambiguous EOF behind refresh_outcome_unknown.
	xaiStore := &stubFileStore{}
	xaiMgr := NewManager(xaiStore, nil, nil)
	xaiExec := &eofThenSuccessExecutor{id: "xai"}
	xaiMgr.RegisterExecutor(xaiExec)
	xaiAuth := &Auth{
		ID:         "xai-test.json",
		Provider:   "xai",
		Status:     StatusActive,
		Attributes: map[string]string{AttributeSourceBackend: AuthSourceFile},
		Metadata:   map[string]any{"access_token": "old-xai-access", "refresh_token": "rotating-refresh"},
	}
	if _, err := xaiMgr.Register(context.Background(), xaiAuth); err != nil {
		t.Fatal(err)
	}
	xaiStore.saved = xaiAuth.Clone()
	if _, err := xaiMgr.ForceRefreshAuth(context.Background(), xaiAuth.ID); !errors.Is(err, io.EOF) {
		t.Fatalf("first xai refresh want io.EOF, got %v", err)
	}
	if _, err := xaiMgr.ForceRefreshAuth(context.Background(), xaiAuth.ID); err == nil {
		t.Fatal("second xai refresh must stay fenced after ambiguous EOF")
	} else if failure, ok := err.(*Error); !ok || failure.Code != "refresh_outcome_unknown" {
		t.Fatalf("expected refresh_outcome_unknown for xai, got %v", err)
	}
}
