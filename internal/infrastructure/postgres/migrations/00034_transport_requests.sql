-- +goose Up
-- Transport requests: an UHS function asks for a patient to be transported.
-- The request is a mission of a mission type offered for it
-- (transport_request), at the UHS's address, linked to the patient.

ALTER TABLE mission_types ADD COLUMN transport_request boolean NOT NULL DEFAULT false;

-- Where the UHS is: the mission address of its transport requests, with the
-- fields of a mission's address.
ALTER TABLE uhs
    ADD COLUMN address_street       text NOT NULL DEFAULT '',
    ADD COLUMN address_house_number text NOT NULL DEFAULT '',
    ADD COLUMN address_city         text NOT NULL DEFAULT '',
    ADD COLUMN address_district     text NOT NULL DEFAULT '',
    ADD COLUMN address_object_name  text NOT NULL DEFAULT '',
    -- {"lat": <number>, "lon": <number>} (WGS 84), as missions.address_coordinates.
    ADD COLUMN address_coordinates  jsonb CHECK (address_coordinates IS NULL OR (
        jsonb_typeof(address_coordinates -> 'lat') = 'number' AND
        jsonb_typeof(address_coordinates -> 'lon') = 'number'));

-- One row per request: which UHS asked to transport which patient, and the
-- mission created for it. The patient's link to the mission is a
-- patient_missions row as any other, so dispatch may change it; this row
-- keeps where the request came from.
CREATE TABLE transport_requests (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    patient    uuid NOT NULL REFERENCES patients (id),
    mission    uuid NOT NULL REFERENCES missions (id),
    uhs        uuid NOT NULL REFERENCES uhs (id),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    created_function_id text NOT NULL DEFAULT '',
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    text NOT NULL DEFAULT '',
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id text NOT NULL DEFAULT '',
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    text NOT NULL DEFAULT '',
    updated_scope       text NOT NULL DEFAULT '',
    deleted_at timestamptz
);
CREATE UNIQUE INDEX transport_requests_mission_key ON transport_requests (mission) WHERE deleted_at IS NULL;
CREATE INDEX transport_requests_patient_idx ON transport_requests (patient, id) WHERE deleted_at IS NULL;

CREATE TRIGGER transport_requests_meta BEFORE INSERT OR UPDATE ON transport_requests
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER transport_requests_audit AFTER INSERT OR UPDATE OR DELETE ON transport_requests
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE transport_requests;
ALTER TABLE uhs
    DROP COLUMN address_street, DROP COLUMN address_house_number, DROP COLUMN address_city,
    DROP COLUMN address_district, DROP COLUMN address_object_name, DROP COLUMN address_coordinates;
ALTER TABLE mission_types DROP COLUMN transport_request;
