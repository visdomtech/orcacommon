//go:build e2e

package turnstile

import (
	"context"
	"slices"
	"testing"

	"github.com/visdomtech/orcacommon/ephemeralauth"
)

func TestTurnstileIntegration_AlwaysPass(t *testing.T) {
	tv := ephemeralauth.NewTurnstileVerifier(ephemeralauth.TurnstileTestAlwaysPassSecret)

	ok, err := tv.Verify(context.Background(), "test-token-for-always-pass", "")
	if err != nil {
		t.Fatalf("Verify() error: %v", err)
	}
	if !ok {
		t.Error("Verify() = false, want true for always-pass dummy secret")
	}
}

func TestTurnstileIntegration_AlwaysFail(t *testing.T) {
	tv := ephemeralauth.NewTurnstileVerifier(ephemeralauth.TurnstileTestAlwaysFailSecret)

	ok, err := tv.Verify(context.Background(), "test-token-for-always-fail", "")
	if err != nil {
		t.Fatalf("Verify() error: %v", err)
	}
	if ok {
		t.Error("Verify() = true, want false for always-fail dummy secret")
	}
}

func TestTurnstileIntegration_TokenExpired(t *testing.T) {
	tv := ephemeralauth.NewTurnstileVerifier(ephemeralauth.TurnstileTestTokenExpiredSecret)

	result, err := tv.VerifyWithDetails(context.Background(), "test-token-for-expired", "")
	if err != nil {
		t.Fatalf("VerifyWithDetails() error: %v", err)
	}
	if result.Success {
		t.Error("Success = true, want false for token-expired dummy secret")
	}
	if !slices.Contains(result.ErrorCodes, "timeout-or-duplicate") {
		t.Errorf("ErrorCodes = %v, want to contain 'timeout-or-duplicate'", result.ErrorCodes)
	}
}
