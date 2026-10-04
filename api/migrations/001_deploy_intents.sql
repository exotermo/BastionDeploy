-- Apply after the existing deploys table. Old rows are preserved and cannot enter
-- the new execution path because they have no row in deploy_intents.
CREATE TABLE IF NOT EXISTS deploy_intents (
    deploy_id UUID PRIMARY KEY REFERENCES deploys(id),
    project_id UUID NOT NULL,
    repository TEXT NOT NULL,
    commit_sha CHAR(40) NOT NULL,
    environment TEXT NOT NULL,
    target TEXT NOT NULL,
    app TEXT NOT NULL,
    branch TEXT NOT NULL,
    payload_hash TEXT NOT NULL,
    idempotency_key TEXT NOT NULL UNIQUE,
    action_request_id UUID UNIQUE,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','success','failed','denied','expired')),
    result_sequence BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
