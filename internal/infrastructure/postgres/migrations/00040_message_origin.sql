-- +goose Up
-- Where a message came from (a unit, a caller, …), as free text; '' for
-- none. messages_immutable keeps it unchanged, as it lists only the tags as
-- mutable.
ALTER TABLE messages ADD COLUMN origin text NOT NULL DEFAULT '' CHECK (char_length(origin) <= 200);

-- +goose Down
ALTER TABLE messages DROP COLUMN origin;
