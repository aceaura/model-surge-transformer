-- transformer-service 管理/诊断面 schema。单事务 + advisory lock 下执行。
-- 不存凭据、不存调度：仅诊断事件、dry-run 预览与矩阵运行结果。

CREATE TABLE IF NOT EXISTS diagnostic_events (
  id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  request_id  TEXT NOT NULL DEFAULT '',
  source      TEXT NOT NULL,
  code        TEXT NOT NULL,
  severity    TEXT NOT NULL,
  stage       TEXT NOT NULL,
  path        TEXT NOT NULL DEFAULT '',
  from_proto  TEXT NOT NULL DEFAULT '',
  to_proto    TEXT NOT NULL DEFAULT '',
  action      TEXT NOT NULL,
  reason      TEXT NOT NULL DEFAULT '',
  item_count  INT NOT NULL DEFAULT 0,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS diag_code_idx ON diagnostic_events (code, created_at);
CREATE INDEX IF NOT EXISTS diag_source_idx ON diagnostic_events (source, created_at);

CREATE TABLE IF NOT EXISTS dry_runs (
  id           TEXT PRIMARY KEY,
  inbound      TEXT NOT NULL,
  outbound     TEXT NOT NULL,
  strict       BOOLEAN NOT NULL DEFAULT FALSE,
  request_body JSONB NOT NULL,
  result       JSONB NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS matrix_runs (
  id          TEXT PRIMARY KEY,
  kind        TEXT NOT NULL,
  passed      INT NOT NULL,
  failed      INT NOT NULL,
  skipped     INT NOT NULL,
  detail      JSONB NOT NULL,
  duration_ms INT NOT NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);