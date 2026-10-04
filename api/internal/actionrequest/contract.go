package actionrequest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

var shaPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

type DeployPayload struct {
	Repository      string `json:"repository"`
	CommitSHA       string `json:"commitSha"`
	Environment     string `json:"environment"`
	Target          string `json:"target"`
	App             string `json:"app"`
	DeployRequestID string `json:"deployRequestId"`
}

// Canonical follows the frozen action-requests contract: lexicographic JSON keys,
// UTF-8 strings, no whitespace and no unnecessary HTML escaping.
func Canonical(payload DeployPayload) ([]byte, error) {
	if !shaPattern.MatchString(payload.CommitSHA) || payload.Repository == "" || payload.Environment == "" || payload.Target == "" || payload.App == "" || payload.DeployRequestID == "" {
		return nil, errors.New("invalid deploy payload")
	}
	fields := map[string]string{
		"repository": payload.Repository, "commitSha": payload.CommitSHA,
		"environment": payload.Environment, "target": payload.Target,
		"app": payload.App, "deployRequestId": payload.DeployRequestID,
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(fields); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

func Hash(payload DeployPayload) (string, error) {
	canonical, err := Canonical(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

type Status string

const (
	Pending  Status = "PENDING"
	Approved Status = "APPROVED"
	Denied   Status = "DENIED"
	Expired  Status = "EXPIRED"
)

type Request struct {
	ID             string        `json:"id"`
	WorkspaceID    string        `json:"workspaceId"`
	ProjectID      string        `json:"projectId"`
	Kind           string        `json:"kind"`
	Payload        DeployPayload `json:"payload"`
	PayloadHash    string        `json:"payloadHash"`
	Risk           string        `json:"risk"`
	Impact         string        `json:"impact"`
	RequestedBy    string        `json:"requestedBy"`
	IdempotencyKey string        `json:"idempotencyKey"`
	Status         Status        `json:"status"`
	ExpiresAt      time.Time     `json:"expiresAt"`
	CreatedAt      time.Time     `json:"createdAt"`
}

type Create struct {
	Kind           string        `json:"kind"`
	ProjectID      string        `json:"projectId"`
	Payload        DeployPayload `json:"payload"`
	PayloadHash    string        `json:"payloadHash"`
	Impact         string        `json:"impact"`
	RequestedBy    string        `json:"requestedBy"`
	IdempotencyKey string        `json:"idempotencyKey"`
}

type Result struct {
	Status         string    `json:"status"`
	Message        string    `json:"message"`
	URL            string    `json:"url,omitempty"`
	ArtifactDigest string    `json:"artifactDigest,omitempty"`
	ReportedAt     time.Time `json:"reportedAt"`
	Sequence       int64     `json:"sequence"`
}

func MatchesExact(r Request, p DeployPayload, hash string, projectID string) bool {
	return r.Kind == "deploy" && r.ProjectID == projectID && r.Risk == "HIGH" &&
		r.PayloadHash == hash && r.Payload == p
}

func MayStart(r Request, p DeployPayload, hash, projectID string, now time.Time) bool {
	return MatchesExact(r, p, hash, projectID) && r.Status == Approved && !now.After(r.ExpiresAt.Add(10*time.Minute))
}
