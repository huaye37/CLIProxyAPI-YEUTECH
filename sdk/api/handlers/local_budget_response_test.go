package handlers

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/requestguard"
)

func TestLocalBudgetResponseAndRealRateLimitRemainDistinct(t *testing.T) {
	denied := &requestguard.Denied{Reason: "identical request attempt budget exhausted", Wait: time.Minute}
	err := &url.Error{Op: "Post", URL: "https://example.invalid", Err: denied}
	var result ErrorResponse
	if e := json.Unmarshal(BuildErrorResponseBodyWithError(denied.StatusCode(), err.Error(), err), &result); e != nil ||
		result.Error.Code != "request_attempt_budget_exhausted" || result.Error.Retryable == nil || *result.Error.Retryable {
		t.Fatalf("local error body: %+v (%v)", result, e)
	}
	if e := json.Unmarshal(BuildErrorResponseBodyWithError(http.StatusTooManyRequests, "upstream rate limit", nil), &result); e != nil ||
		result.Error.Code != "rate_limit_exceeded" {
		t.Fatalf("real 429 body: %+v (%v)", result, e)
	}
}
