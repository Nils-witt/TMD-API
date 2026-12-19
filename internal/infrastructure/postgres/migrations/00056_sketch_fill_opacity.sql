-- +goose Up
-- How opaque an area's fill is drawn, per shape, so everyone sees the same.
-- 0.25 is what clients drew before it could be set.
ALTER TABLE sketch_shapes
    ADD COLUMN fill_opacity double precision NOT NULL DEFAULT 0.25
        CHECK (fill_opacity >= 0 AND fill_opacity <= 1);

-- +goose Down
ALTER TABLE sketch_shapes DROP COLUMN fill_opacity;
