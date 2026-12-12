package config

import "testing"

func TestProblems(t *testing.T) {
	dev := Config{JWTSecret: DevJWTSecret, IntegrationKey: DevIntegrationKey, CORSOrigins: []string{"*"}}
	if got := len(dev.Problems()); got != 3 {
		t.Fatalf("dev defaults: want 3 problems, got %d", got)
	}
	prod := Config{JWTSecret: "x9f2kQ7mP4vR8sT1wY6zB3nC5dF0gH2j", IntegrationKey: "k3Lp9Qw2Er7Ty5Ui8Op1As4D",
		CORSOrigins: []string{"https://pulse.example"}}
	if p := prod.Problems(); len(p) != 0 {
		t.Fatalf("strong config flagged: %v", p)
	}
}
