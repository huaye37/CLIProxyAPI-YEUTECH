package auth

import (
	"testing"
	"time"
)

func TestClearLocalAntigravityCreditsHintPreservesNewerRefresh(t *testing.T) {
	const id = "credits-clear-snapshot"
	t.Cleanup(func() {
		antigravityCreditsHintByAuth.Delete(id)
		antigravityCreditsHintCurrentScope.Delete(id)
	})
	auth := &Auth{ID: id}
	stale := AntigravityCreditsHint{Known: true, Available: false, UpdatedAt: time.Now().Add(-time.Hour)}
	fresh := AntigravityCreditsHint{Known: true, Available: true, CreditAmount: 2516, UpdatedAt: time.Now()}
	SetAntigravityCreditsHintForAuth(auth, stale)
	observed, _ := GetAntigravityCreditsHintForAuth(auth)
	// Deterministically interleave the refresh between the old read and clear.
	SetAntigravityCreditsHintForAuth(auth, fresh)
	if ClearLocalAntigravityCreditsHintIfUnchanged(auth, observed) {
		t.Fatal("stale cleanup overwrote a newer credit refresh")
	}
	if got, _ := GetAntigravityCreditsHintForAuth(auth); got != fresh {
		t.Fatalf("fresh credit hint changed: %#v", got)
	}
	SetAntigravityCreditsHintForAuth(auth, stale)
	if !ClearLocalAntigravityCreditsHintIfUnchanged(auth, stale) {
		t.Fatal("unchanged stale hint was not invalidated")
	}
	if hint, _ := GetAntigravityCreditsHintForAuth(auth); hint.Known || hint.UpdatedAt.IsZero() {
		t.Fatalf("invalidated hint = %#v", hint)
	}
}
