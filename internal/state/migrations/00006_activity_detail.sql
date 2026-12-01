-- +goose Up
-- Detalle de cada entrada de actividad (ADR-015): cliente MCP, mensaje del agente y resumen del cambio (JSON de notediff.Summary).
ALTER TABLE activity ADD COLUMN client TEXT NOT NULL DEFAULT '';
ALTER TABLE activity ADD COLUMN message TEXT NOT NULL DEFAULT '';
ALTER TABLE activity ADD COLUMN summary TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE activity DROP COLUMN summary;
ALTER TABLE activity DROP COLUMN message;
ALTER TABLE activity DROP COLUMN client;
