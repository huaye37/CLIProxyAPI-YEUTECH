package requestguard

import (
	"context"
	"testing"
	"time"
)

func TestExplicitAccountResetIsScopedAndCompareGuarded(t *testing.T) {
	g, now := fixture(t)
	ctx := context.Background()
	a, b := hash("a"), hash("b")
	put := func(key string, d time.Duration) {
		t.Helper()
		if err := g.change(ctx, func(s *State) error { s.Accounts[key] = now.Add(d); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	put(a, time.Hour)
	put(b, time.Hour)
	finish, err := g.PrepareAccountReset(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	put(a, 2*time.Hour)
	if err := finish(); err == nil {
		t.Fatal("new refusal lost")
	}
	finish, err = g.PrepareAccountReset(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if err = finish(); err != nil {
		t.Fatal(err)
	}
	if err = g.change(ctx, func(s *State) error {
		if !s.Accounts[a].IsZero() || s.Accounts[b].IsZero() {
			t.Fatal("wrong account reset")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	put(hash("a\x00quota-group:gemini"), time.Hour)
	if _, err = g.PrepareAccountReset(ctx, "a"); err == nil {
		t.Fatal("active upstream quota group ignored")
	}
	if err = g.Pause(time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err = g.PrepareAccountReset(ctx, "b"); err == nil {
		t.Fatal("active provider pause ignored")
	}
}
