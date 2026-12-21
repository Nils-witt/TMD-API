# Export templates

Export templates are what [reports](../user/reports.md) are rendered from. Reading them is open to every caller; `POST`, `PUT/PATCH/DELETE /api/v1/export-templates/{id}` and `POST /api/v1/export-templates/preview` need the personal permission `export-templates.manage`.

- **Export templates** are [pongo2](https://github.com/flosch/pongo2) (Jinja-like) sources for the body of an HTML page; a source must compile to be saved. They cannot load other templates or files, and the page they render into loads nothing but inline styles and `data:` images, so the PDF converter fetches nothing. The migration seeds a "Mission report" template. The variables are listed in [`entities.md`](https://github.com/Nils-witt/TMD-API/blob/main/entities.md); times are shown in `REPORT_TIME_ZONE`.

- **Embeds** attach the report's source data to its PDF, for a reader to extract (in Acrobat or `pdfdetach`): `logbook.json` (the mission, its entries and their files' metadata, as the template variables show them), `tasks.json` (the tasks not archived) and the logbook's files, which file types and media types (`image/*`, `application/pdf`) narrow, revoked ones only if chosen. Embeds of at most 64 MiB in all; a larger report is refused. Attaching needs Gotenberg 9. The template variable `embeds` lists the attached files.
- **Signature fields** become empty digital signature fields in the PDF of a final report, which the signers sign in a PDF reader. Each has a `name` (unique in the template), a `label` shown in its box, optionally the user expected to sign (`user_id`) and whether it is `required`. The source places a field with `{{ signature("lead") }}`; fields it does not place follow the page in a "Signatures" section. An intermediate report shows the boxes without fields. A report keeps the fields its template had when it was made.

The preview renders a template that is not saved yet, like an intermediate report; it needs Gotenberg (`GOTENBERG_URL`).
