package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"exodeploy/agent/internal/runner"
	"exodeploy/internal/actionrequest"
	"exodeploy/internal/repository"
)

type fakeStore struct {
	rows        []repository.Intent
	transitions int
	status      string
}

func (f *fakeStore) Pending(context.Context, int) ([]repository.Intent, error) { return f.rows, nil }
func (f *fakeStore) Transition(_ context.Context, _, _, to string) (bool, error) {
	f.transitions++
	f.status = to
	return true, nil
}
func (f *fakeStore) TerminalUnreported(context.Context, int) ([]repository.Intent, error) {
	return nil, nil
}
func (f *fakeStore) MarkReported(context.Context, string, int64) error { return nil }

type fakeRunner struct {
	calls int
	sha   string
}

func (f *fakeRunner) Deploy(_ context.Context, _, _, sha string, _ *runner.DeployOptions) error {
	f.calls++
	f.sha = sha
	return nil
}

type fakePrelo struct {
	response  actionrequest.Request
	getErr    error
	getCalls  int
	reportErr error
}

func (f *fakePrelo) Create(context.Context, actionrequest.Create) (actionrequest.Request, error) {
	return actionrequest.Request{}, errors.New("unused")
}
func (f *fakePrelo) Get(context.Context, string) (actionrequest.Request, error) {
	f.getCalls++
	return f.response, f.getErr
}
func (f *fakePrelo) Report(context.Context, string, actionrequest.Result) error { return f.reportErr }

func TestWorkerFailClosedAndExactSHA(t *testing.T) {
	p := actionrequest.DeployPayload{Repository: "exotermo/app", CommitSHA: "0123456789abcdef0123456789abcdef01234567", Environment: "production", Target: "app.example.com", App: "app", DeployRequestID: "d1"}
	h, _ := actionrequest.Hash(p)
	in := repository.Intent{DeployID: "d1", ProjectID: "p1", Payload: p, PayloadHash: h, ActionRequestID: "a1", Status: "pending"}
	base := actionrequest.Request{ID: "a1", ProjectID: "p1", Kind: "deploy", Risk: "HIGH", Payload: p, PayloadHash: h, ExpiresAt: time.Now().Add(30 * time.Minute)}
	for _, tc := range []struct {
		name                string
		status              actionrequest.Status
		getErr, errorReport bool
		mismatch            bool
		wantCalls           int
	}{
		{"pending", actionrequest.Pending, false, false, false, 0},
		{"denied", actionrequest.Denied, false, false, false, 0},
		{"expired", actionrequest.Expired, false, false, false, 0},
		{"network error", actionrequest.Approved, true, false, false, 0},
		{"hash mismatch", actionrequest.Approved, false, false, true, 0},
		{"report error", actionrequest.Approved, false, true, false, 0},
		{"approved", actionrequest.Approved, false, false, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{rows: []repository.Intent{in}}
			run := &fakeRunner{}
			prelo := &fakePrelo{response: base}
			prelo.response.Status = tc.status
			if tc.getErr {
				prelo.getErr = errors.New("offline")
			}
			if tc.errorReport {
				prelo.reportErr = errors.New("offline")
			}
			if tc.mismatch {
				prelo.response.PayloadHash = "sha256:wrong"
			}
			w := &Worker{store: store, prelo: prelo, runner: run, policy: DeploymentPolicy{p.Repository, p.Environment, p.Target, p.App}}
			w.processPending(context.Background())
			if prelo.getCalls != 1 || run.calls != tc.wantCalls {
				t.Fatalf("GET=%d deploy=%d", prelo.getCalls, run.calls)
			}
			if run.calls == 1 && run.sha != p.CommitSHA {
				t.Fatalf("executed SHA %s", run.sha)
			}
		})
	}
}
