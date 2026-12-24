-- The extension the exclusion constraints of the work schedule (migration 0007) need: it lets a gist index compare
-- TEXT with = next to a range with &&. It ships with PostgreSQL (contrib) and is trusted since PostgreSQL 13, so the
-- role that owns the database may create it without being a superuser. It is a migration of its own on purpose: a
-- role that may not create extensions fails here, on this single statement, and the schema of 0007 is not touched,
-- so the operator creates the extension and forces the version back (docs/before-first-release.md, row 21).
-- IF NOT EXISTS: an extension the operator installed beforehand is a notice, not an error.
CREATE EXTENSION IF NOT EXISTS btree_gist;
