DROP INDEX IF EXISTS outbox_events_published_at;
DROP INDEX IF EXISTS outbox_events_unpublished_key;
DROP INDEX IF EXISTS outbox_events_unpublished;
DROP TABLE IF EXISTS outbox_events;
