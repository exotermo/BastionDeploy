package actionrequest

import (
	"context"
	"strings"
	"testing"
	"time"
)

func vector() DeployPayload {
	return DeployPayload{Repository: "exotermo/loja", CommitSHA: "0123456789abcdef0123456789abcdef01234567", Environment: "production", Target: "loja.example.com", App: "loja", DeployRequestID: "d1"}
}

func TestCanonicalContractVector(t *testing.T) {
	p := vector()
	b, err := Canonical(p)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"app":"loja","commitSha":"0123456789abcdef0123456789abcdef01234567","deployRequestId":"d1","environment":"production","repository":"exotermo/loja","target":"loja.example.com"}`
	if string(b) != want {
		t.Fatalf("canonical mismatch: %s", b)
	}
	hash, err := Hash(p)
	if err != nil || hash != "sha256:10c22d67a404931356d344a6c56a7161e8a4b156269b1eae19331fcdc7773a6a" {
		t.Fatalf("hash = %s, %v", hash, err)
	}
}

func TestStubIdempotencyAndDecisionGate(t *testing.T) {
	ctx := context.Background()
	stub := NewStub()
	p := vector()
	hash, _ := Hash(p)
	in := Create{Kind: "deploy", ProjectID: "project-1", Payload: p, PayloadHash: hash, IdempotencyKey: "delivery-1"}
	a, err := stub.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	b, err := stub.Create(ctx, in)
	if err != nil || a.ID != b.ID {
		t.Fatalf("idempotency: %v", err)
	}
	if MayStart(a, p, hash, "project-1", time.Now()) {
		t.Fatal("PENDING started")
	}
	in.Payload.Target = "other.example.com"
	in.PayloadHash, _ = Hash(in.Payload)
	if _, err := stub.Create(ctx, in); err == nil || !strings.Contains(err.Error(), "idempotency_conflict") {
		t.Fatalf("conflict: %v", err)
	}
	if err := stub.Report(ctx, a.ID, Result{Status: "RUNNING", Sequence: 1}); err == nil {
		t.Fatal("PENDING report accepted")
	}
	if err := stub.Decide(a.ID, Approved); err != nil {
		t.Fatal(err)
	}
	approved, _ := stub.Get(ctx, a.ID)
	if !MayStart(approved, p, hash, "project-1", time.Now()) {
		t.Fatal("approved exact request rejected")
	}
	if MayStart(approved, in.Payload, hash, "project-1", time.Now()) {
		t.Fatal("changed payload accepted")
	}
	if err := stub.Report(ctx, a.ID, Result{Status: "RUNNING", Sequence: 1}); err != nil {
		t.Fatal(err)
	}
	if err := stub.Report(ctx, a.ID, Result{Status: "FAILED", Sequence: 0}); err != nil {
		t.Fatal(err)
	}
	if stub.Results[a.ID].Status != "RUNNING" {
		t.Fatal("old sequence overwrote current result")
	}
}

func TestDeniedExpiredAndOldApprovalNeverStart(t *testing.T) {
	ctx := context.Background()
	p := vector()
	h, _ := Hash(p)
	for _, status := range []Status{Denied, Expired} {
		s := NewStub()
		r, _ := s.Create(ctx, Create{Kind: "deploy", ProjectID: "p", Payload: p, PayloadHash: h, IdempotencyKey: string(status)})
		if err := s.Decide(r.ID, status); err != nil {
			t.Fatal(err)
		}
		r, _ = s.Get(ctx, r.ID)
		if MayStart(r, p, h, "p", time.Now()) {
			t.Fatalf("%s started", status)
		}
	}
	r := Request{Kind: "deploy", ProjectID: "p", Risk: "HIGH", Payload: p, PayloadHash: h, Status: Approved, ExpiresAt: time.Now().Add(-11 * time.Minute)}
	if MayStart(r, p, h, "p", time.Now()) {
		t.Fatal("old approval started")
	}
}
