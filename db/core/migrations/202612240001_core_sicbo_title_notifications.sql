-- +goose Up

-- Record the slot on the holding so that a settings change cannot affect
-- existing grants or turn ordinary holdings into title awards.
ALTER TABLE economy.user_medals
    ADD COLUMN sicbo_slot text CHECK (
        sicbo_slot IS NULL OR (sicbo_slot IN ('daily', 'monthly') AND expires_at IS NOT NULL)
    );

CREATE UNIQUE INDEX user_medals_sicbo_wearing_idx
    ON economy.user_medals (user_id, sicbo_slot)
    WHERE sicbo_slot IS NOT NULL AND state = 'wearing';

CREATE INDEX user_medals_sicbo_expiry_idx
    ON economy.user_medals (expires_at, user_id)
    WHERE sicbo_slot IS NOT NULL AND state = 'wearing';

-- Time-limited medals granted automatically to the sicbo title holders
-- (daily god / daily charity / monthly god / monthly charity) get one inbox
-- message each so the member learns the medal name, the settled net PnL, the
-- magic bonus and when the medal expires. (recipient_user_id, title_kind,
-- period) is unique, so re-settling a completed period never duplicates an
-- inbox item.

CREATE TABLE community.sicbo_title_notifications (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    recipient_user_id uuid NOT NULL REFERENCES identity.users (id) ON DELETE RESTRICT,
    title_kind text NOT NULL CHECK (title_kind IN ('daily_god', 'daily_charity', 'monthly_god', 'monthly_charity')),
    period text NOT NULL CHECK (
        (title_kind LIKE 'daily%' AND period ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}$') OR
        (title_kind LIKE 'monthly%' AND period ~ '^[0-9]{4}-[0-9]{2}$')
    ),
    medal_id bigint NOT NULL REFERENCES economy.medal_definitions (id) ON DELETE RESTRICT,
    net_pnl bigint NOT NULL,
    magic_bonus_bps integer NOT NULL CHECK (magic_bonus_bps BETWEEN 0 AND 100000),
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL,
    read_at timestamptz,
    archived_at timestamptz,
    UNIQUE (recipient_user_id, title_kind, period),
    CHECK (read_at IS NULL OR read_at >= created_at),
    CHECK (archived_at IS NULL OR archived_at >= created_at),
    CHECK (expires_at > created_at)
);

CREATE INDEX sicbo_title_notifications_recipient_recent_idx
    ON community.sicbo_title_notifications (recipient_user_id, created_at DESC, id DESC)
    WHERE archived_at IS NULL;

CREATE INDEX sicbo_title_notifications_recipient_unread_idx
    ON community.sicbo_title_notifications (recipient_user_id, created_at DESC, id DESC)
    WHERE read_at IS NULL AND archived_at IS NULL;

-- +goose StatementBegin
CREATE FUNCTION community.protect_sicbo_title_notification()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'sicbo title notifications cannot be deleted';
    END IF;
    IF TG_OP = 'INSERT' THEN
        RETURN NEW;
    END IF;
    IF OLD.id IS DISTINCT FROM NEW.id
       OR OLD.recipient_user_id IS DISTINCT FROM NEW.recipient_user_id
       OR OLD.title_kind IS DISTINCT FROM NEW.title_kind
       OR OLD.period IS DISTINCT FROM NEW.period
       OR OLD.medal_id IS DISTINCT FROM NEW.medal_id
       OR OLD.net_pnl IS DISTINCT FROM NEW.net_pnl
       OR OLD.magic_bonus_bps IS DISTINCT FROM NEW.magic_bonus_bps
       OR OLD.expires_at IS DISTINCT FROM NEW.expires_at
       OR OLD.created_at IS DISTINCT FROM NEW.created_at THEN
        RAISE EXCEPTION 'sicbo title notification source is immutable';
    END IF;
    IF OLD.read_at IS NOT NULL AND OLD.read_at IS DISTINCT FROM NEW.read_at THEN
        RAISE EXCEPTION 'notification read state is monotonic';
    END IF;
    IF OLD.archived_at IS NOT NULL AND OLD.archived_at IS DISTINCT FROM NEW.archived_at THEN
        RAISE EXCEPTION 'notification archive state is monotonic';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER sicbo_title_notifications_protected
BEFORE INSERT OR UPDATE OR DELETE ON community.sicbo_title_notifications
FOR EACH ROW EXECUTE FUNCTION community.protect_sicbo_title_notification();

REVOKE ALL ON community.sicbo_title_notifications FROM PUBLIC;

-- +goose Down

DROP TRIGGER sicbo_title_notifications_protected ON community.sicbo_title_notifications;
DROP FUNCTION community.protect_sicbo_title_notification();
DROP TABLE community.sicbo_title_notifications;
ALTER TABLE economy.user_medals DROP COLUMN sicbo_slot;
