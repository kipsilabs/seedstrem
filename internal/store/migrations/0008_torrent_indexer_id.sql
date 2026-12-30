-- Keep the original indexer name for seeding. A name alone cannot identify
-- the source of an existing download after a tracker is renamed.
ALTER TABLE torrents ADD COLUMN indexer_id INTEGER NOT NULL DEFAULT 0;
