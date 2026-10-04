package worker

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"time"

	"exodeploy/agent/internal/runner"
	"exodeploy/internal/actionrequest"
	"exodeploy/internal/repository"
	_ "github.com/lib/pq"
)

// Old Redis jobs are ignored: they contain no Prelo authorization.
type Worker struct {
	db     *sql.DB
	store  IntentStore
	prelo  actionrequest.Client
	runner Runner
	policy DeploymentPolicy
}

type DeploymentPolicy struct{ Repository, Environment, Target, App string }

func (p DeploymentPolicy) Allows(in repository.Intent) bool {
	return p.Repository != "" && p.Environment != "" && p.Target != "" && p.App != "" &&
		in.Payload.Repository == p.Repository && in.Payload.Environment == p.Environment &&
		in.Payload.Target == p.Target && in.Payload.App == p.App
}

type IntentStore interface {
	Pending(context.Context, int) ([]repository.Intent, error)
	Transition(context.Context, string, string, string) (bool, error)
	TerminalUnreported(context.Context, int) ([]repository.Intent, error)
	MarkReported(context.Context, string, int64) error
}
type Runner interface {
	Deploy(context.Context, string, string, string, *runner.DeployOptions) error
}

func New(cfg *Config) (*Worker, error) {
	policy := DeploymentPolicy{cfg.AllowedRepository, cfg.DeployEnvironment, cfg.DeployTarget, cfg.DeployApp}
	if !policy.Allows(repository.Intent{Payload: actionrequest.DeployPayload{Repository: cfg.AllowedRepository, Environment: cfg.DeployEnvironment, Target: cfg.DeployTarget, App: cfg.DeployApp}}) {
		return nil, fmt.Errorf("deployment policy is incomplete")
	}
	client, err := actionrequest.NewHTTPClient(cfg.PreloURL, cfg.PreloAPIKey)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("postgres", cfg.DatabaseURL())
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return &Worker{db: db, store: repository.IntentRepository{DB: db}, prelo: client, runner: runner.NewDockerRunner(), policy: policy}, nil
}

func (w *Worker) Close() { w.db.Close() }

func (w *Worker) Start(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		w.processPending(ctx)
		w.retryTerminalReports(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) processPending(ctx context.Context) {
	intents, err := w.store.Pending(ctx, 20)
	if err != nil {
		log.Printf("intent query failed: %v", err)
		return
	}
	for _, in := range intents {
		if ctx.Err() != nil {
			return
		}
		if !w.policy.Allows(in) {
			log.Printf("deployment policy rejected %s", in.DeployID)
			continue
		}
		// A webhook is only a hint. Every attempt confirms the Prelo state.
		action, err := w.prelo.Get(ctx, in.ActionRequestID)
		if err != nil {
			log.Printf("approval lookup failed for %s: %v", in.DeployID, err)
			continue
		}
		if !actionrequest.MatchesExact(action, in.Payload, in.PayloadHash, in.ProjectID) || action.ID != in.ActionRequestID {
			log.Printf("approval mismatch for %s", in.DeployID)
			continue
		}
		switch action.Status {
		case actionrequest.Denied, actionrequest.Expired:
			_, _ = w.store.Transition(ctx, in.DeployID, "pending", stringLower(action.Status))
			continue
		case actionrequest.Approved:
			if !actionrequest.MayStart(action, in.Payload, in.PayloadHash, in.ProjectID, time.Now()) {
				continue
			}
		default:
			continue
		}
		if err := w.prelo.Report(ctx, in.ActionRequestID, actionrequest.Result{Status: "RUNNING", Message: "Deploy iniciado", ReportedAt: time.Now().UTC(), Sequence: 1}); err != nil {
			log.Printf("RUNNING report failed for %s: %v", in.DeployID, err)
			continue
		}
		claimed, err := w.store.Transition(ctx, in.DeployID, "pending", "running")
		if err != nil || !claimed {
			continue
		}
		repoURL := "https://github.com/" + in.Payload.Repository + ".git"
		err = w.runner.Deploy(ctx, in.Payload.App, repoURL, in.Payload.CommitSHA, &runner.DeployOptions{ContainerPort: 8080})
		status := "success"
		if err != nil {
			status = "failed"
			log.Printf("deploy %s failed: %v", in.DeployID, err)
		}
		if _, updateErr := w.store.Transition(ctx, in.DeployID, "running", status); updateErr != nil {
			log.Printf("deploy state update failed: %v", updateErr)
		}
	}
}

func (w *Worker) retryTerminalReports(ctx context.Context) {
	intents, err := w.store.TerminalUnreported(ctx, 20)
	if err != nil {
		return
	}
	for _, in := range intents {
		status := "FAILED"
		if in.Status == "success" {
			status = "SUCCEEDED"
		}
		result := actionrequest.Result{Status: status, Message: fmt.Sprintf("Deploy %s", in.Status), ReportedAt: time.Now().UTC(), Sequence: 2}
		if err := w.prelo.Report(ctx, in.ActionRequestID, result); err != nil {
			log.Printf("terminal report failed for %s: %v", in.DeployID, err)
			continue
		}
		_ = w.store.MarkReported(ctx, in.DeployID, 2)
	}
}

func stringLower(s actionrequest.Status) string {
	if s == actionrequest.Denied {
		return "denied"
	}
	return "expired"
}
