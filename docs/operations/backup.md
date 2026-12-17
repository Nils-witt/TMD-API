# Backup and restore

All state is in PostgreSQL and `BLOB_DIR`; Redis holds only coordination state and can be lost. Back up both together: dump the database first, then copy `BLOB_DIR`. Blobs are content-addressed and only ever added, so the later copy holds every file the dump refers to. The TMD root's [`Backup.md`](https://github.com/Nils-witt/TMD/blob/main/Backup.md) covers the whole stack.
