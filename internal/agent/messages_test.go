package agent

import (
	"strings"
	"testing"
)

func TestModelFailureUsesEmbeddedProviderStatus(t *testing.T) {
	message := modelMessage{ErrorMessage: `{"error":{"message":"Rate limit exceeded","code":429,"metadata":{"previous_errors":[{"code":429}]}}}`}
	got := modelFailure(message, "1:2")
	if !strings.HasPrefix(got, "模型服务限流") || strings.Contains(got, "previous_errors") {
		t.Fatalf("failure = %q", got)
	}
}
