package auth

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/requestguard"
)

func TestAntigravityLocalAttemptBudgetIsTerminalWithoutModelCooldown(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	g := requestguard.Guard{Root: t.TempDir(), Now: func() time.Time { return now }}
	const model = "gemini-4-neon-xhigh"
	for i := 0; i < requestguard.MaxAttempts; i++ {
		ticket, err := g.Begin(ctx, "account", "same", "generate")
		if err != nil {
			t.Fatal(err)
		}
		err = ticket.Result(0, nil, nil) // Transport EOF, no HTTP response.
		ticket.Close()
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(requestguard.Interval + time.Millisecond)
	}
	_, denied := g.Begin(ctx, "account", "same", "generate")
	if denied == nil {
		t.Fatal("duplicate was admitted")
	}
	err := &url.Error{Op: "Post", URL: "https://example.invalid", Err: denied}
	resultErr := resultErrorFromError(err)
	if !isTerminalRequestStopError(err) || !resultErr.IsRequestScoped() || resultErr.HTTPStatus != http.StatusConflict {
		t.Fatalf("incorrect duplicate classification: %+v", resultErr)
	}
	m := NewManager(nil, nil, nil)
	a := &Auth{ID: "account", Provider: "antigravity"}
	if _, err := m.Register(ctx, a); err != nil {
		t.Fatal(err)
	}
	m.MarkResult(ctx, Result{AuthID: a.ID, Provider: a.Provider, Model: model, Error: resultErr, RetryAfter: retryAfterFromError(err)})
	assertNoCooldown(t, m, a.ID, model)
	next, errNext := g.Begin(ctx, "account", "different-request", "generate")
	if errNext != nil {
		t.Fatal(errNext)
	}
	next.Close()
}
