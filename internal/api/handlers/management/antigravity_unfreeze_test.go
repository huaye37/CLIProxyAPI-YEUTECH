package management

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/requestguard"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestResetQuotaClearsAntigravityGuardBeforeSuccess(t *testing.T) {
	const account = "fixture@example.invalid"
	ctx := context.Background()
	cfg := &config.Config{AuthDir: t.TempDir(), Antigravity: config.AntigravityConfig{RequestProtection: true}}
	g := requestguard.Guard{Root: filepath.Join(cfg.AuthDir, ".yeutech-antigravity-protection")}
	ticket, err := g.Begin(ctx, account, "first", "generate")
	if err != nil {
		t.Fatal(err)
	}
	err = ticket.Result(400, nil, []byte(`{"error":{"message":"user location is not supported"}}`))
	ticket.Close()
	if err != nil {
		t.Fatal(err)
	}
	if ticket, err = g.Begin(ctx, account, "second", "generate"); err == nil {
		ticket.Close()
		t.Fatal("missing initial cooldown")
	}

	manager := coreauth.NewManager(nil, nil, nil)
	a := &coreauth.Auth{ID: "fixture-antigravity", Provider: "antigravity", Metadata: map[string]any{"email": "  Fixture@Example.Invalid "}}
	index := a.EnsureIndex()
	if _, err = manager.Register(ctx, a); err != nil {
		t.Fatal(err)
	}
	h := NewHandlerWithoutConfigFilePath(cfg, manager)
	reset := func() int {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v8/management/routing/cooldown/reset", strings.NewReader(`{"auth_index":"`+index+`"}`))
		h.ResetQuota(c)
		return rec.Code
	}
	if status := reset(); status != 200 {
		t.Fatalf("reset returned %d", status)
	}
	ticket, err = g.Begin(ctx, account, "second", "generate")
	if err != nil {
		t.Fatal(err)
	}
	ticket.Close()
	if err = g.Pause(time.Hour); err != nil {
		t.Fatal(err)
	}
	if status := reset(); status != http.StatusConflict {
		t.Fatalf("paused provider returned %d", status)
	}
}
