-- +goose Up
-- Métricas de uso (ADR-018): 90 días de detalle en searches y uses; después, conteos diarios en metrics_daily.
-- Las consultas son texto del usuario: viven solo aquí, nunca en el vault ni en git.
CREATE TABLE searches (
  id INTEGER PRIMARY KEY, kb TEXT NOT NULL, ts INTEGER NOT NULL, source TEXT NOT NULL,
  query TEXT NOT NULL, results INTEGER NOT NULL, duration_us INTEGER NOT NULL,
  paths TEXT NOT NULL DEFAULT '', opened TEXT NOT NULL DEFAULT ''
);
CREATE INDEX searches_kb_ts ON searches(kb, ts);
CREATE TABLE uses (
  id INTEGER PRIMARY KEY, kb TEXT NOT NULL, ts INTEGER NOT NULL, source TEXT NOT NULL,
  tool TEXT NOT NULL, path TEXT NOT NULL DEFAULT ''
);
CREATE INDEX uses_kb_ts ON uses(kb, ts);
CREATE TABLE metrics_daily (
  kb TEXT NOT NULL, day TEXT NOT NULL, source TEXT NOT NULL, metric TEXT NOT NULL, n INTEGER NOT NULL,
  PRIMARY KEY (kb, day, source, metric)
);

-- +goose Down
DROP TABLE metrics_daily;
DROP INDEX uses_kb_ts;
DROP TABLE uses;
DROP INDEX searches_kb_ts;
DROP TABLE searches;
