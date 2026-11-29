-- +goose Up

ALTER TABLE social.interaction_notifications
    DROP CONSTRAINT interaction_notifications_kind_check,
    DROP CONSTRAINT interaction_notifications_check2,
    ADD CONSTRAINT interaction_notifications_kind_check
        CHECK (kind IN ('follow', 'post_like', 'post_repost', 'post_comment', 'comment_reply', 'mention')),
    ADD CONSTRAINT interaction_notifications_target_check CHECK (
        (kind = 'follow' AND post_id IS NULL AND comment_id IS NULL)
        OR (kind IN ('post_like', 'post_repost') AND post_id IS NOT NULL AND comment_id IS NULL)
        OR (kind IN ('post_comment', 'comment_reply') AND post_id IS NOT NULL AND comment_id IS NOT NULL)
        OR (kind = 'mention' AND post_id IS NOT NULL)
    );

-- +goose Down

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM social.interaction_notifications WHERE kind = 'mention') THEN
        RAISE EXCEPTION 'social mention notifications must be preserved';
    END IF;
END;
$$;
-- +goose StatementEnd
ALTER TABLE social.interaction_notifications
    DROP CONSTRAINT interaction_notifications_kind_check,
    DROP CONSTRAINT interaction_notifications_target_check,
    ADD CONSTRAINT interaction_notifications_kind_check
        CHECK (kind IN ('follow', 'post_like', 'post_repost', 'post_comment', 'comment_reply')),
    ADD CONSTRAINT interaction_notifications_check2 CHECK (
        (kind = 'follow' AND post_id IS NULL AND comment_id IS NULL)
        OR (kind IN ('post_like', 'post_repost') AND post_id IS NOT NULL AND comment_id IS NULL)
        OR (kind IN ('post_comment', 'comment_reply') AND post_id IS NOT NULL AND comment_id IS NOT NULL)
    );
