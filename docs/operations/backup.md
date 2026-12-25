# Backup and restore

All state is in PostgreSQL and `BLOB_DIR`; Redis holds only coordination state and can be lost. Back up both together: dump the database first, then copy `BLOB_DIR`. With `INSTANCE_ROLE` set, `KEYS_DIR` belongs in the backup too ([Read-only caches](caches.md)); without it, a lost key is only replaced by a new one. Blobs are content-addressed and only ever added, so the later copy holds every file the dump refers to. The TMD root's [Backup and restore](https://nils-witt.github.io/TMD/#/operations/backup) covers the whole stack.
