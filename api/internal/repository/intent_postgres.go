package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"exodeploy/internal/actionrequest"
)

type Intent struct {
	DeployID        string
	ProjectID       string
	Payload         actionrequest.DeployPayload
	PayloadHash     string
	IdempotencyKey  string
	ActionRequestID string
	Branch          string
	Status          string
}

type IntentRepository struct{ DB *sql.DB }

var ErrIdempotencyConflict = errors.New("idempotency_conflict")

// ReserveID allocates the deploy ID before canonical hashing. The caller uses this
// ID both in the payload and as the persisted deployment identity.
func (r IntentRepository) ReserveID(ctx context.Context) (string, error) {
	var id string
	err := r.DB.QueryRowContext(ctx, `SELECT gen_random_uuid()`).Scan(&id)
	return id, err
}

func (r IntentRepository) CreateWithID(ctx context.Context, in Intent) (Intent, bool, error) {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return Intent{}, false, err
	}
	defer tx.Rollback()
	var existingID string
	err = tx.QueryRowContext(ctx, `SELECT deploy_id FROM deploy_intents WHERE idempotency_key=$1 FOR UPDATE`, in.IdempotencyKey).Scan(&existingID)
	if err == nil {
		old, err := findIntent(ctx, tx, existingID)
		if err != nil {
			return Intent{}, false, err
		}
		// A replay has a different provisional deployRequestId. Compare the immutable
		// logical fields, then return the original payload/hash and action request.
		if old.ProjectID != in.ProjectID || old.Payload.Repository != in.Payload.Repository ||
			old.Payload.CommitSHA != in.Payload.CommitSHA || old.Payload.Environment != in.Payload.Environment ||
			old.Payload.Target != in.Payload.Target || old.Payload.App != in.Payload.App {
			return Intent{}, false, ErrIdempotencyConflict
		}
		return old, false, tx.Commit()
	}
	if err != sql.ErrNoRows {
		return Intent{}, false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO deploys (id,app_name,branch,commit_sha,status,triggered_by)
		VALUES ($1,$2,$3,$4,'pending','github')`, in.DeployID, in.Payload.App, in.Branch, in.Payload.CommitSHA)
	if err != nil {
		return Intent{}, false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO deploy_intents
		(deploy_id,project_id,repository,commit_sha,environment,target,app,branch,payload_hash,idempotency_key)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, in.DeployID, in.ProjectID,
		in.Payload.Repository, in.Payload.CommitSHA, in.Payload.Environment, in.Payload.Target,
		in.Payload.App, in.Branch, in.PayloadHash, in.IdempotencyKey)
	if err != nil {
		return Intent{}, false, err
	}
	return in, true, tx.Commit()
}

func findIntent(ctx context.Context, tx *sql.Tx, id string) (Intent, error) {
	var in Intent
	in.DeployID = id
	var action sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT project_id,repository,commit_sha,environment,target,app,branch,
		payload_hash,idempotency_key,action_request_id,status FROM deploy_intents WHERE deploy_id=$1`, id).
		Scan(&in.ProjectID, &in.Payload.Repository, &in.Payload.CommitSHA, &in.Payload.Environment,
			&in.Payload.Target, &in.Payload.App, &in.Branch, &in.PayloadHash, &in.IdempotencyKey, &action, &in.Status)
	in.Payload.DeployRequestID = id
	in.ActionRequestID = action.String
	return in, err
}

func (r IntentRepository) AttachAction(ctx context.Context, id, actionID string) error {
	res, err := r.DB.ExecContext(ctx, `UPDATE deploy_intents SET action_request_id=$2,updated_at=now()
		WHERE deploy_id=$1 AND status='pending' AND (action_request_id IS NULL OR action_request_id=$2)`, id, actionID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("intent changed")
	}
	return nil
}

func (r IntentRepository) Pending(ctx context.Context, limit int) ([]Intent, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT deploy_id,project_id,repository,commit_sha,environment,target,app,branch,
		payload_hash,idempotency_key,action_request_id,status FROM deploy_intents
		WHERE status='pending' AND action_request_id IS NOT NULL ORDER BY created_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Intent
	for rows.Next() {
		var in Intent
		if err := rows.Scan(&in.DeployID, &in.ProjectID, &in.Payload.Repository, &in.Payload.CommitSHA,
			&in.Payload.Environment, &in.Payload.Target, &in.Payload.App, &in.Branch,
			&in.PayloadHash, &in.IdempotencyKey, &in.ActionRequestID, &in.Status); err != nil {
			return nil, err
		}
		in.Payload.DeployRequestID = in.DeployID
		out = append(out, in)
	}
	return out, rows.Err()
}

func (r IntentRepository) Transition(ctx context.Context, id, from, to string) (bool, error) {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE deploy_intents SET status=$3,updated_at=now() WHERE deploy_id=$1 AND status=$2`, id, from, to)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE deploys SET status=$2,updated_at=now() WHERE id=$1`, id, to)
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (r IntentRepository) Sequence(ctx context.Context, id string) (int64, error) {
	var value int64
	err := r.DB.QueryRowContext(ctx, `UPDATE deploy_intents SET result_sequence=result_sequence+1
		WHERE deploy_id=$1 RETURNING result_sequence`, id).Scan(&value)
	return value, err
}

func (r IntentRepository) TerminalUnreported(ctx context.Context, limit int) ([]Intent, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT deploy_id,action_request_id,status FROM deploy_intents
		WHERE status IN ('success','failed') AND result_sequence<2 AND action_request_id IS NOT NULL LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Intent
	for rows.Next() {
		var in Intent
		if err := rows.Scan(&in.DeployID, &in.ActionRequestID, &in.Status); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

func (r IntentRepository) MarkReported(ctx context.Context, id string, seq int64) error {
	_, err := r.DB.ExecContext(ctx, `UPDATE deploy_intents SET result_sequence=GREATEST(result_sequence,$2) WHERE deploy_id=$1`, id, seq)
	return err
}

func (in Intent) Validate() error {
	if in.DeployID == "" || in.ProjectID == "" || in.IdempotencyKey == "" || in.Branch == "" {
		return fmt.Errorf("missing intent field")
	}
	if in.Payload.DeployRequestID != in.DeployID {
		return fmt.Errorf("deploy id mismatch")
	}
	return nil
}
