-- +goose Up
-- Where a mission leads to (e.g. a patient's hospital), with the fields of its
-- address.
ALTER TABLE missions
    ADD COLUMN destination_street       text NOT NULL DEFAULT '',
    ADD COLUMN destination_house_number text NOT NULL DEFAULT '',
    ADD COLUMN destination_city         text NOT NULL DEFAULT '',
    ADD COLUMN destination_district     text NOT NULL DEFAULT '',
    ADD COLUMN destination_object_name  text NOT NULL DEFAULT '',
    -- {"lat": <number>, "lon": <number>} (WGS 84), as address_coordinates.
    ADD COLUMN destination_coordinates  jsonb CHECK (destination_coordinates IS NULL OR (
        jsonb_typeof(destination_coordinates -> 'lat') = 'number' AND
        jsonb_typeof(destination_coordinates -> 'lon') = 'number'));

-- +goose Down
ALTER TABLE missions
    DROP COLUMN destination_street, DROP COLUMN destination_house_number, DROP COLUMN destination_city,
    DROP COLUMN destination_district, DROP COLUMN destination_object_name, DROP COLUMN destination_coordinates;
