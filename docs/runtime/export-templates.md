# Export templates

Export templates are what [reports](../user/reports.md) are rendered from. Reading them is open to every caller; `POST`, `PUT/PATCH/DELETE /api/v1/export-templates/{id}` and `POST /api/v1/export-templates/preview` need the personal permission `export-templates.manage`.

- **Export templates** are [pongo2](https://github.com/flosch/pongo2) (Jinja-like) sources for the body of an HTML page; a source must compile to be saved. They cannot load other templates or files, and the page they render into loads nothing but inline styles and `data:` images, so the PDF converter fetches nothing. The migration seeds a "Mission report" template. The variables are listed in [`entities.md`](https://github.com/Nils-witt/TMD-API/blob/main/entities.md); times are shown in `REPORT_TIME_ZONE`.

The preview renders a template that is not saved yet, like an intermediate report; it needs Gotenberg (`GOTENBERG_URL`).
