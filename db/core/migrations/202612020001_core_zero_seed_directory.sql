-- +goose Up
ALTER TABLE catalog.torrent_swarm_stats ADD COLUMN zero_seed_since timestamptz,
    ADD CONSTRAINT torrent_swarm_zero_seed_observation CHECK (
        zero_seed_since IS NULL OR (seeders = 0 AND zero_seed_since <= observed_at)
    );

-- +goose Down
ALTER TABLE catalog.torrent_swarm_stats DROP COLUMN zero_seed_since;
