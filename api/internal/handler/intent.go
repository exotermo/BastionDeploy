package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"exodeploy/internal/actionrequest"
	"exodeploy/internal/repository"
	"github.com/gin-gonic/gin"
)

var repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// IntakePolicy is operator configuration, never unsigned request metadata.
type IntakePolicy struct {
	ProjectID   string
	Repository  string
	Environment string
	Target      string
	App         string
}

type IntentStore interface {
	ReserveID(context.Context) (string, error)
	CreateWithID(context.Context, repository.Intent) (repository.Intent, bool, error)
	AttachAction(context.Context, string, string) error
}

type Intake struct {
	Store  IntentStore
	Prelo  actionrequest.Client
	Policy IntakePolicy
}

// Signed JSON from a GitHub Action. Its workflowRef is inside the signed body.
// Legacy push webhooks are rejected by routing and can no longer enqueue work.
type intakeBody struct {
	Repository  string `json:"repository"`
	CommitSHA   string `json:"commitSha"`
	Environment string `json:"environment"`
	Target      string `json:"target"`
	App         string `json:"app"`
	WorkflowRef string `json:"workflowRef"`
	Branch      string `json:"branch"`
}

func (h Intake) Handle(c *gin.Context) {
	var body intakeBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	if h.Prelo == nil || h.Store == nil || h.Policy.Repository == "" || !repositoryPattern.MatchString(body.Repository) ||
		body.Repository != h.Policy.Repository || body.Environment != h.Policy.Environment ||
		body.Target != h.Policy.Target || body.App != h.Policy.App || body.WorkflowRef == "" ||
		len(body.WorkflowRef) > 180 || strings.ContainsAny(body.WorkflowRef, "\n\r") || body.Branch == "" {
		c.JSON(http.StatusForbidden, gin.H{"error": "deploy is not configured or permitted"})
		return
	}
	// Logical key is independent of GitHub delivery ID. Distinct targets/SHAs
	// always produce distinct requests, while redelivery finds the same intent.
	logical := body.Repository + "\x00" + body.CommitSHA + "\x00" + body.Environment + "\x00" + body.Target
	keySum := sha256.Sum256([]byte(logical))
	key := "deploy:" + hex.EncodeToString(keySum[:])
	id, err := h.Store.ReserveID(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "storage unavailable"})
		return
	}
	p := actionrequest.DeployPayload{Repository: body.Repository, CommitSHA: body.CommitSHA,
		Environment: body.Environment, Target: body.Target, App: body.App, DeployRequestID: id}
	hash, err := actionrequest.Hash(p)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid commit SHA"})
		return
	}
	in := repository.Intent{DeployID: id, ProjectID: h.Policy.ProjectID, Payload: p, PayloadHash: hash, IdempotencyKey: key, Branch: body.Branch, Status: "pending"}
	in, _, err = h.Store.CreateWithID(c.Request.Context(), in)
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, repository.ErrIdempotencyConflict) {
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"error": "could not persist deploy intent"})
		return
	}
	if in.ActionRequestID == "" {
		request := actionrequest.Create{Kind: "deploy", ProjectID: in.ProjectID, Payload: in.Payload,
			PayloadHash: in.PayloadHash, Impact: "Implantar " + in.Payload.Repository + " em " + in.Payload.Target,
			RequestedBy: "github:" + in.Payload.Repository + "@" + body.WorkflowRef, IdempotencyKey: in.IdempotencyKey}
		if len(request.Impact) > 300 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "impact too long"})
			return
		}
		created, err := h.Prelo.Create(c.Request.Context(), request)
		if err != nil || !actionrequest.MatchesExact(created, in.Payload, in.PayloadHash, in.ProjectID) ||
			(created.Status != actionrequest.Pending && created.Status != actionrequest.Approved) || created.ID == "" {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Prelo did not accept the exact request"})
			return
		}
		if err := h.Store.AttachAction(c.Request.Context(), in.DeployID, created.ID); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "could not record Prelo request"})
			return
		}
		in.ActionRequestID = created.ID
	}
	c.JSON(http.StatusAccepted, gin.H{"deployId": in.DeployID, "actionRequestId": in.ActionRequestID, "status": "PENDING"})
}
