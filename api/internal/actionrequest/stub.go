package actionrequest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Stub implements the frozen contract for local tests while Prelo PR-3 is absent.
// Production code receives Client and never branches on mock mode.
type Stub struct {
	mu       sync.Mutex
	Requests map[string]Request
	ByKey    map[string]string
	Results  map[string]Result
}

func NewStub() *Stub {
	return &Stub{Requests: map[string]Request{}, ByKey: map[string]string{}, Results: map[string]Result{}}
}

func (s *Stub) Create(_ context.Context, in Create) (Request, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash, err := Hash(in.Payload)
	if err != nil || hash != in.PayloadHash {
		return Request{}, errors.New("payload_hash_mismatch")
	}
	if id := s.ByKey[in.IdempotencyKey]; id != "" {
		r := s.Requests[id]
		if r.PayloadHash != hash {
			return Request{}, errors.New("idempotency_conflict")
		}
		return r, nil
	}
	id := fmt.Sprintf("stub-%d", len(s.Requests)+1)
	r := Request{ID: id, WorkspaceID: "stub-workspace", ProjectID: in.ProjectID, Kind: in.Kind,
		Payload: in.Payload, PayloadHash: hash, Risk: "HIGH", Impact: in.Impact,
		RequestedBy: in.RequestedBy, IdempotencyKey: in.IdempotencyKey,
		Status: Pending, CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(30 * time.Minute)}
	s.Requests[id], s.ByKey[in.IdempotencyKey] = r, id
	return r, nil
}

func (s *Stub) Get(_ context.Context, id string) (Request, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.Requests[id]
	if !ok {
		return Request{}, errors.New("not found")
	}
	if r.Status == Pending && time.Now().After(r.ExpiresAt) {
		r.Status = Expired
		s.Requests[id] = r
	}
	return r, nil
}

func (s *Stub) Decide(id string, status Status) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.Requests[id]
	if !ok || r.Status != Pending || (status != Approved && status != Denied && status != Expired) {
		return errors.New("invalid transition")
	}
	r.Status = status
	s.Requests[id] = r
	return nil
}

func (s *Stub) Report(_ context.Context, id string, result Result) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.Requests[id]
	if !ok || r.Status != Approved {
		return errors.New("not approved")
	}
	if result.Status != "RUNNING" && result.Status != "SUCCEEDED" && result.Status != "FAILED" && result.Status != "ROLLED_BACK" && result.Status != "CANCELLED" {
		return errors.New("invalid result")
	}
	if old, ok := s.Results[id]; ok && result.Sequence <= old.Sequence {
		return nil
	}
	s.Results[id] = result
	return nil
}
