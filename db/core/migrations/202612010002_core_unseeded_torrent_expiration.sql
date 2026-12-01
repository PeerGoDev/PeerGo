-- +goose Up
CREATE TABLE torrents.unseeded_publications (
    torrent_id bigint PRIMARY KEY REFERENCES torrents.torrents (id) ON DELETE RESTRICT,
    zero_since timestamptz,
    last_observed_at timestamptz,
    expired_at timestamptz,
    CHECK ((zero_since IS NULL) = (last_observed_at IS NULL)),
    CHECK (zero_since <= last_observed_at),
    CHECK (expired_at IS NULL OR (last_observed_at IS NOT NULL AND expired_at >= last_observed_at))
);

CREATE INDEX unseeded_publications_due_idx
    ON torrents.unseeded_publications (zero_since, torrent_id)
    WHERE expired_at IS NULL AND zero_since IS NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION torrents.track_first_publication_for_expiration() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state = 'published' AND (TG_OP = 'INSERT' OR OLD.published_at IS NULL) THEN
        INSERT INTO torrents.unseeded_publications (torrent_id) VALUES (NEW.id)
        ON CONFLICT (torrent_id) DO NOTHING;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER track_first_publication_for_expiration
    AFTER INSERT OR UPDATE OF state ON torrents.torrents
    FOR EACH ROW EXECUTE FUNCTION torrents.track_first_publication_for_expiration();

-- +goose Down
DROP TRIGGER track_first_publication_for_expiration ON torrents.torrents;
DROP FUNCTION torrents.track_first_publication_for_expiration();
DROP TABLE torrents.unseeded_publications;
