-- +goose Up
-- An export template chooses what its reports' PDFs attach (the logbook and
-- tasks as JSON, the logbook's files filtered by type, media type and
-- revocation) and the digital signature fields they carry. A report keeps
-- what its PDF attached and a copy of the template's fields, with their
-- state in the signed PDF.
ALTER TABLE export_templates
    ADD COLUMN embed_logbook       boolean NOT NULL DEFAULT false,
    ADD COLUMN embed_tasks         boolean NOT NULL DEFAULT false,
    ADD COLUMN embed_files         boolean NOT NULL DEFAULT false,
    ADD COLUMN embed_revoked_files boolean NOT NULL DEFAULT false,
    ADD COLUMN embed_media_types   text[] NOT NULL DEFAULT '{}';

CREATE TABLE export_template_file_types (
    template  uuid NOT NULL REFERENCES export_templates (id),
    file_type uuid NOT NULL REFERENCES file_types (id),
    PRIMARY KEY (template, file_type)
);

CREATE TABLE export_template_signature_fields (
    template uuid NOT NULL REFERENCES export_templates (id),
    position integer NOT NULL CHECK (position >= 0),
    name     text NOT NULL CHECK (name ~ '^[A-Za-z0-9_-]{1,64}$'),
    label    text NOT NULL,
    user_id  uuid REFERENCES users (id),
    required boolean NOT NULL DEFAULT false,
    PRIMARY KEY (template, position),
    UNIQUE (template, name)
);

ALTER TABLE reports ADD COLUMN embeds jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(embeds) = 'array');

CREATE TABLE report_signature_fields (
    report      uuid NOT NULL REFERENCES reports (id),
    position    integer NOT NULL CHECK (position >= 0),
    name        text NOT NULL,
    label       text NOT NULL,
    user_id     uuid REFERENCES users (id),
    required    boolean NOT NULL DEFAULT false,
    signed      boolean NOT NULL DEFAULT false,
    signer_name text NOT NULL DEFAULT '',
    signed_at   timestamptz,
    PRIMARY KEY (report, position),
    UNIQUE (report, name)
);

CREATE TRIGGER export_template_file_types_audit AFTER INSERT OR UPDATE OR DELETE ON export_template_file_types
    FOR EACH ROW EXECUTE FUNCTION audit_row_change('template');
CREATE TRIGGER export_template_signature_fields_audit AFTER INSERT OR UPDATE OR DELETE ON export_template_signature_fields
    FOR EACH ROW EXECUTE FUNCTION audit_row_change('template');
CREATE TRIGGER report_signature_fields_audit AFTER INSERT OR UPDATE OR DELETE ON report_signature_fields
    FOR EACH ROW EXECUTE FUNCTION audit_row_change('report');

-- +goose Down
DROP TABLE report_signature_fields;
ALTER TABLE reports DROP COLUMN embeds;
DROP TABLE export_template_signature_fields;
DROP TABLE export_template_file_types;
ALTER TABLE export_templates
    DROP COLUMN embed_media_types,
    DROP COLUMN embed_revoked_files,
    DROP COLUMN embed_files,
    DROP COLUMN embed_tasks,
    DROP COLUMN embed_logbook;
