-- +goose Up
-- Export templates and mission reports (see entities.md). Export templates are
-- pongo2 sources the admin group writes; a mission is printed with one as PDF.
-- A report stores such a PDF of a done or closed mission and the data it was
-- rendered from, and is signed once by uploading the signed PDF. PDF contents
-- are blobs in BLOB_DIR, addressed by digest.

CREATE TABLE export_templates (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    source     text NOT NULL DEFAULT '',
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);

-- Reports are never deleted (deleted_at stays NULL). The signed_* columns are
-- set together, once.
CREATE TABLE reports (
    id            uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    mission       uuid NOT NULL REFERENCES missions (id),
    template      uuid NOT NULL REFERENCES export_templates (id),
    pdf_digest    text NOT NULL CHECK (pdf_digest ~ '^[0-9a-f]{64}$'),
    pdf_size      bigint NOT NULL CHECK (pdf_size >= 0),
    data          jsonb NOT NULL,
    signed_digest text CHECK (signed_digest ~ '^[0-9a-f]{64}$'),
    signed_size   bigint CHECK (signed_size >= 0),
    -- [{"user_id": <uuid|null>, "name": <text>, "signed_at": <RFC 3339>}]
    signatures    jsonb CHECK (signatures IS NULL OR jsonb_typeof(signatures) = 'array'),
    signed_note   text,
    signed_by     text,
    signed_at     timestamptz,
    created_by    text NOT NULL,
    updated_by    text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    deleted_at    timestamptz CHECK (deleted_at IS NULL),
    CHECK ((signed_digest IS NULL) = (signed_size IS NULL)
       AND (signed_digest IS NULL) = (signatures IS NULL)
       AND (signed_digest IS NULL) = (signed_note IS NULL)
       AND (signed_digest IS NULL) = (signed_by IS NULL)
       AND (signed_digest IS NULL) = (signed_at IS NULL))
);
CREATE INDEX reports_mission_idx ON reports (mission, id);
CREATE INDEX reports_created_by_idx ON reports (created_by, id);
CREATE INDEX reports_signatures_idx ON reports USING gin (signatures jsonb_path_ops);

CREATE TRIGGER export_templates_meta BEFORE INSERT OR UPDATE ON export_templates
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER export_templates_audit AFTER INSERT OR UPDATE OR DELETE ON export_templates
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER reports_meta BEFORE INSERT OR UPDATE ON reports
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER reports_audit AFTER INSERT OR UPDATE OR DELETE ON reports
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- The default mission report, so a new installation can print; the admin
-- group may change or delete it. It is recorded as changed by "migration".
SELECT set_config('app.actor', 'migration', true);
-- +goose StatementBegin
INSERT INTO export_templates (name, source) VALUES ('Mission report', $tpl$<style>
  h1 { margin: 0 0 4px; font-size: 20pt; }
  h2 { margin: 18px 0 6px; font-size: 13pt; border-bottom: 1px solid #999; padding-bottom: 2px; }
  .meta { color: #555; margin: 0 0 12px; }
  dl { display: grid; grid-template-columns: max-content 1fr; gap: 2px 12px; margin: 0; }
  dt { font-weight: 600; }
  dd { margin: 0; }
  table { width: 100%; border-collapse: collapse; }
  th, td { text-align: left; vertical-align: top; padding: 3px 6px; border-bottom: 1px solid #ddd; }
  th { background: #f0f0f0; }
  tr { break-inside: avoid; }
  .revoked td { text-decoration: line-through; color: #777; }
  .revoked td.note { text-decoration: none; font-style: italic; }
  .muted { color: #777; }
  figure { margin: 8px 0; break-inside: avoid; }
  figure img { max-width: 100%; max-height: 120mm; }
  figcaption { font-size: 9pt; color: #555; }
  .signatures { display: flex; gap: 20mm; margin-top: 30mm; break-inside: avoid; }
  .signature { flex: 1; border-top: 1px solid #111; padding-top: 3px; font-size: 9pt; color: #555; }
  footer { margin-top: 24px; font-size: 8pt; color: #777; }
</style>

<h1>{{ mission.event }}</h1>
<p class="meta">
  {{ mission.status_label }}{% if mission.type %} · {% if mission.type_group %}{{ mission.type_group.name }} / {% endif %}{{ mission.type.name }}{% endif %}
  · created {{ mission.created_at|date:"02.01.2006 15:04" }}{% if mission.created_by %} by {{ mission.created_by }}{% endif %}
</p>

<h2>Mission</h2>
<dl>
  {% if mission.address.text %}<dt>Address</dt><dd>{{ mission.address.text }}</dd>{% endif %}
  {% if mission.address.latitude %}<dt>Coordinates</dt><dd>{{ mission.address.latitude|floatformat:5 }}, {{ mission.address.longitude|floatformat:5 }}</dd>{% endif %}
  {% if mission.callee %}<dt>Callee</dt><dd>{{ mission.callee }}{% if mission.callee_phone %} ({{ mission.callee_phone }}){% endif %}</dd>{% endif %}
  {% if mission.tags %}<dt>Tags</dt><dd>{{ mission.tags|join:", " }}</dd>{% endif %}
</dl>

<h2>Tasks</h2>
{% if tasks %}
<table>
  <tr><th>Scheduled</th><th>Task</th><th>Done</th></tr>
  {% for t in tasks %}
  <tr>
    <td>{% if t.scheduled_at %}{{ t.scheduled_at|date:"02.01.2006 15:04" }}{% else %}<span class="muted">no time</span>{% endif %}</td>
    <td>{{ t.name }}{% if t.description %}<br><span class="muted">{{ t.description|linebreaksbr }}</span>{% endif %}</td>
    <td>{% if t.done %}{{ t.done_at|date:"02.01.2006 15:04" }}{% if t.done_by %} by {{ t.done_by }}{% endif %}{% else %}<span class="muted">open</span>{% endif %}</td>
  </tr>
  {% endfor %}
</table>
{% else %}
<p class="muted">No tasks.</p>
{% endif %}

<h2>Logbook</h2>
{% if entries %}
<table>
  <tr><th>#</th><th>Time</th><th>Type</th><th>Entry</th><th>Author</th></tr>
  {% for e in entries %}
  <tr{% if e.revoked %} class="revoked"{% endif %}>
    <td>{{ e.number }}</td>
    <td>{{ e.created_at|date:"02.01.2006 15:04" }}</td>
    <td>{% if e.type %}{{ e.type.name }}{% endif %}</td>
    <td>
      {% if e.sender or e.receiver %}<span class="muted">{{ e.sender }} → {{ e.receiver }}</span><br>{% endif %}
      {{ e.text|linebreaksbr }}
      {% for f in e.files %}<br><span class="muted">📎 {{ f.name }}</span>{% endfor %}
    </td>
    <td>{{ e.created_by }}</td>
  </tr>
  {% if e.revoked %}
  <tr class="revoked"><td class="note" colspan="5">Revoked {{ e.revoked_at|date:"02.01.2006 15:04" }}{% if e.revoked_by %} by {{ e.revoked_by }}{% endif %}{% if e.revoke_reason %}: {{ e.revoke_reason }}{% endif %}</td></tr>
  {% endif %}
  {% endfor %}
</table>
{% else %}
<p class="muted">The logbook is empty.</p>
{% endif %}

{% if files %}
<h2>Attachments</h2>
{% for f in files %}
{% if f.is_image and f.data_uri and not f.revoked %}
<figure>
  <img src="{{ f.data_uri }}" alt="{{ f.name }}">
  <figcaption>{{ f.name }} · {{ f.type.name }} · {{ f.created_at|date:"02.01.2006 15:04" }}</figcaption>
</figure>
{% else %}
<p>{% if f.revoked %}<s>{{ f.name }}</s> <span class="muted">(revoked)</span>{% else %}{{ f.name }}{% endif %} <span class="muted">· {{ f.type.name }} · {{ f.media_type }}</span></p>
{% endif %}
{% endfor %}
{% endif %}

<div class="signatures">
  <div class="signature">Date, name and signature</div>
  <div class="signature">Date, name and signature</div>
</div>

<footer>Exported {{ exported_at|date:"02.01.2006 15:04" }}{% if exported_by %} by {{ exported_by }}{% endif %} · Mission {{ mission.id }}</footer>
$tpl$);
-- +goose StatementEnd

-- +goose Down
DROP TABLE reports;
DROP TABLE export_templates;
