package hooks

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRunEnvAndOutput(t *testing.T) {
	out, err := Run(context.Background(), `echo "hi $CMAM_APP"`, []string{"CMAM_APP=wgo"}, 0)
	if err != nil || out != "hi wgo" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestRunFailureIncludesOutput(t *testing.T) {
	_, err := Run(context.Background(), `echo boom >&2; exit 3`, nil, 0)
	if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("err=%v", err)
	}
}

func TestRunTimeoutKillsGroup(t *testing.T) {
	start := time.Now()
	_, err := Run(context.Background(), `sleep 30 & sleep 30`, nil, 200*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err=%v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("hook not killed promptly")
	}
}

func TestValidate(t *testing.T) {
	if err := (Hooks{PostInstall: strings.Repeat("x", MaxLen+1)}).Validate(); err == nil {
		t.Fatal("expected length error")
	}
	if err := (Hooks{PostInstall: "echo ok"}).Validate(); err != nil {
		t.Fatal(err)
	}
}
