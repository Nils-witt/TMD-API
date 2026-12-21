# Reports

Migration `00008` adds `export_templates` and `reports` (see [`entities.md`](https://github.com/Nils-witt/TMD-API/blob/main/entities.md)), `00009` their shares, `00011` the `intermediate_report` audit action, `00060` the embeds and signature fields.

| Resource | Routes |
|---|---|
| Export templates | `GET /api/v1/export-templates`, `GET /api/v1/export-templates/{id}`; with `export-templates.manage`: `POST`, `PUT/PATCH/DELETE …/{id}`, `POST /api/v1/export-templates/preview` |
| Intermediate reports | `POST /api/v1/missions/{id}/intermediate-report` (`{"template"}`) |
| Reports | `GET/POST /api/v1/reports` (filters `mission`, `signed`), `GET /api/v1/reports/{id}`, `POST /api/v1/reports/{id}/signed`, `PUT /api/v1/reports/{id}/shares`, `GET /api/v1/reports/{id}/pdf`, `GET /api/v1/reports/{id}/signed-pdf` |

The rules:

- **Intermediate reports** render a mission in any status with a template and convert it to PDF with [Gotenberg](https://gotenberg.dev) (`GOTENBERG_URL`). The template sees `is_intermediate` as true, and every page carries a diagonal "INTERMEDIATE REPORT" watermark with the creation time and user. The PDF is not stored; an `intermediate_report` audit entry of the mission (changes `template` and `status`) records that it was made, and a PDF whose entry could not be written is not returned. Without `GOTENBERG_URL`, intermediate and final reports answer 503; a failing conversion answers 502, a template that fails to render 422.
- **Reports** store the PDF of a `done` or `closed` mission (409 otherwise) and the data it was rendered from (without image content). They are never deleted. The admin group sees every report; anyone else only the reports they created, sign as a user, or that are shared with them or one of their groups (others answer 404). The creator or the admin group shares a report with users and groups (`PUT /api/v1/reports/{id}/shares` with `{"users": [user IDs], "groups": [group names]}`), who may read it and its PDFs but not sign it. The report's creator or the admin group uploads the signed PDF once (409 after that), as `multipart/form-data` with a `signing` JSON part (`signatures`: each a `user_id` of an enabled user or an external `name`, and `signed_at`; `note`) and a `file` part. PDFs are stored under `BLOB_DIR`.
- **Embeds**: a report's PDF attaches what its template chose (`logbook.json`, `tasks.json`, logbook files); the report lists them in `embeds`.
- **Signature fields**: when the template defines them, the PDF of a final report carries empty digital signature fields, signed in a PDF reader. The signed PDF uploaded must sign every required field (else 400), and the report's `signature_fields` show which fields are signed, by whom and when, as the signatures record it. With fields, `signatures` may be empty: they are taken from the signed fields (the field's user, else the signer's name in the signature, else the field's label). The API reads the fields but does **not** verify the signatures cryptographically; check them in a PDF reader.

The templates themselves are configured by administrators, see [Export templates](../runtime/export-templates.md).
