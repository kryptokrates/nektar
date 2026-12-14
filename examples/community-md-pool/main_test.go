package main

import (
	"context"
	"testing"
)

func TestCommunityMDPoolAntiPoisoningRuleBook(t *testing.T) {
	if err := run(context.Background()); err != nil {
		t.Fatalf("community-md-pool demo failed: %v", err)
	}
}
