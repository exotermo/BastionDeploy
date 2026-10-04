package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"exodeploy/internal/actionrequest"
	"exodeploy/internal/repository"
	"github.com/gin-gonic/gin"
)

type memoryIntents struct {
	value  repository.Intent
	next   int
	writes int
}

func (s *memoryIntents) ReserveID(context.Context) (string, error) { s.next++; return "d1", nil }
func (s *memoryIntents) CreateWithID(_ context.Context, in repository.Intent) (repository.Intent, bool, error) {
	if s.value.DeployID != "" {
		return s.value, false, nil
	}
	s.value = in
	s.writes++
	return in, true, nil
}
func (s *memoryIntents) AttachAction(_ context.Context, _, id string) error {
	s.value.ActionRequestID = id
	return nil
}

type intakePrelo struct {
	action      actionrequest.Request
	creates     int
	unavailable bool
}

func (p *intakePrelo) Create(_ context.Context, in actionrequest.Create) (actionrequest.Request, error) {
	p.creates++
	if p.unavailable {
		return actionrequest.Request{}, errors.New("offline")
	}
	if p.action.ID == "" {
		p.action = actionrequest.Request{ID: "a1", Kind: "deploy", ProjectID: in.ProjectID, Payload: in.Payload, PayloadHash: in.PayloadHash, Risk: "HIGH", Status: actionrequest.Pending}
	}
	return p.action, nil
}
func (*intakePrelo) Get(context.Context, string) (actionrequest.Request, error) {
	return actionrequest.Request{}, errors.New("unused")
}
func (*intakePrelo) Report(context.Context, string, actionrequest.Result) error {
	return errors.New("unused")
}

func TestIntakePersistsBeforeRequestAndDeduplicates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &memoryIntents{}
	prelo := &intakePrelo{unavailable: true}
	h := Intake{Store: store, Prelo: prelo, Policy: IntakePolicy{ProjectID: "p1", Repository: "exotermo/app", Environment: "production", Target: "app.example.com", App: "app"}}
	body, _ := json.Marshal(intakeBody{Repository: "exotermo/app", CommitSHA: "0123456789abcdef0123456789abcdef01234567", Environment: "production", Target: "app.example.com", App: "app", WorkflowRef: "main", Branch: "main"})
	call := func() int {
		r := gin.New()
		r.POST("/", h.Handle)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)))
		return w.Code
	}
	if got := call(); got != 503 || store.writes != 1 {
		t.Fatalf("offline: status=%d writes=%d", got, store.writes)
	}
	prelo.unavailable = false
	if got := call(); got != 202 || store.writes != 1 || prelo.creates != 2 || store.value.ActionRequestID != "a1" {
		t.Fatalf("replay: status=%d writes=%d creates=%d", got, store.writes, prelo.creates)
	}
	if got := call(); got != 202 || store.writes != 1 || prelo.creates != 2 {
		t.Fatalf("duplicate: status=%d writes=%d creates=%d", got, store.writes, prelo.creates)
	}
	if store.value.Payload.DeployRequestID != "d1" {
		t.Fatal("deploy identity changed")
	}
}
