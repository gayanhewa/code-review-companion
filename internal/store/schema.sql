CREATE TABLE pr (
  id         INTEGER PRIMARY KEY,
  repo       TEXT NOT NULL,
  number     INTEGER NOT NULL,
  url        TEXT NOT NULL,
  title      TEXT NOT NULL,
  author     TEXT NOT NULL,
  state      TEXT NOT NULL DEFAULT 'reviewing'
             CHECK (state IN ('reviewing','deciding','staged','waiting-on-author','re-review-needed','done')),
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  archived_at TEXT,
  UNIQUE (repo, number)
);

CREATE TABLE round (
  id               INTEGER PRIMARY KEY,
  pr_id            INTEGER NOT NULL REFERENCES pr(id),
  n                INTEGER NOT NULL,
  head_sha         TEXT NOT NULL,
  base_sha         TEXT NOT NULL,
  summary          TEXT NOT NULL DEFAULT '',
  verdict_override TEXT NOT NULL DEFAULT '' CHECK (verdict_override IN ('','approve','changes')),
  review_url       TEXT NOT NULL DEFAULT '',
  dispatched_at    TEXT,
  created_at       TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE (pr_id, n)
);

CREATE TABLE run (
  id          INTEGER PRIMARY KEY,
  round_id    INTEGER NOT NULL REFERENCES round(id),
  kind        TEXT NOT NULL CHECK (kind IN ('review','adversarial')),
  model       TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'running' CHECK (status IN ('running','finished')),
  started_at  TEXT NOT NULL DEFAULT (datetime('now')),
  finished_at TEXT
);

CREATE TABLE finding (
  id            INTEGER PRIMARY KEY,
  round_id      INTEGER NOT NULL REFERENCES round(id),
  run_id        INTEGER NOT NULL REFERENCES run(id),
  file          TEXT NOT NULL DEFAULT '',
  line_start    INTEGER NOT NULL DEFAULT 0,
  line_end      INTEGER NOT NULL DEFAULT 0,
  snippet       TEXT NOT NULL DEFAULT '',
  severity      TEXT NOT NULL CHECK (severity IN ('blocker','should-fix','nit','question')),
  claim         TEXT NOT NULL,
  evidence      TEXT NOT NULL,
  suggestion    TEXT NOT NULL DEFAULT '',
  ruling        TEXT NOT NULL DEFAULT 'pending' CHECK (ruling IN ('pending','confirmed','refuted','uncertain')),
  ruling_reason TEXT NOT NULL DEFAULT '',
  ruling_by     TEXT NOT NULL DEFAULT '',
  decision      TEXT NOT NULL DEFAULT 'undecided' CHECK (decision IN ('undecided','keep','drop')),
  carried_from  INTEGER REFERENCES finding(id),
  resolution    TEXT NOT NULL DEFAULT 'n/a' CHECK (resolution IN ('n/a','fixed','not-fixed','partly')),
  resolution_note TEXT NOT NULL DEFAULT '',
  created_at    TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE setting (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE repo (
  name   TEXT PRIMARY KEY,
  dir    TEXT NOT NULL,
  skill  TEXT NOT NULL DEFAULT ''
);
