-- +goose Up
-- Indexes for listing and searching missions. All are partial on active
-- missions, like every mission query (deleted_at IS NULL).
--
-- pg_trgm makes the case-insensitive substring filters of the mission search
-- (ILIKE '%…%') use an index instead of scanning every mission. It is a
-- trusted extension: the database owner may create it without superuser.
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- GET /api/v1/missions?status=… pages by id within a status.
CREATE INDEX missions_status_idx ON missions (status, id) WHERE deleted_at IS NULL;
-- Search filters and sorts by creation time.
CREATE INDEX missions_created_at_idx ON missions (created_at) WHERE deleted_at IS NULL;

CREATE INDEX missions_occurred_event_trgm_idx ON missions USING gin (occurred_event gin_trgm_ops) WHERE deleted_at IS NULL;
CREATE INDEX missions_address_street_trgm_idx ON missions USING gin (address_street gin_trgm_ops) WHERE deleted_at IS NULL;
CREATE INDEX missions_address_city_trgm_idx ON missions USING gin (address_city gin_trgm_ops) WHERE deleted_at IS NULL;
CREATE INDEX missions_address_object_name_trgm_idx ON missions USING gin (address_object_name gin_trgm_ops) WHERE deleted_at IS NULL;
CREATE INDEX missions_callee_trgm_idx ON missions USING gin (callee gin_trgm_ops) WHERE deleted_at IS NULL;

-- +goose Down
DROP INDEX missions_callee_trgm_idx;
DROP INDEX missions_address_object_name_trgm_idx;
DROP INDEX missions_address_city_trgm_idx;
DROP INDEX missions_address_street_trgm_idx;
DROP INDEX missions_occurred_event_trgm_idx;
DROP INDEX missions_created_at_idx;
DROP INDEX missions_status_idx;
DROP EXTENSION IF EXISTS pg_trgm;
