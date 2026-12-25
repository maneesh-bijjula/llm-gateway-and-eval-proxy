package config

import "testing"

func TestPortPrecedence(t *testing.T) {
	t.Setenv("GATEWAY_PORT", "")
	t.Setenv("PORT", "")
	if got := Load().Port; got != "8088" {
		t.Fatalf("expected default port 8088, got %q", got)
	}

	t.Setenv("PORT", "10000")
	if got := Load().Port; got != "10000" {
		t.Fatalf("expected PORT fallback 10000, got %q", got)
	}

	t.Setenv("GATEWAY_PORT", "9090")
	if got := Load().Port; got != "9090" {
		t.Fatalf("expected GATEWAY_PORT 9090 to win over PORT, got %q", got)
	}
}
