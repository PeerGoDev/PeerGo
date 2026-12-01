-- +goose Up
CREATE TABLE economy.scratch_packs (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES identity.users (id),
    request_id uuid NOT NULL,
    quantity integer NOT NULL CHECK (quantity IN (1, 20, 50)),
    gifted integer NOT NULL CHECK (gifted = CASE quantity WHEN 20 THEN 1 WHEN 50 THEN 3 ELSE 0 END),
    remaining integer NOT NULL CHECK (remaining BETWEEN 0 AND quantity + gifted),
    unit_price bigint NOT NULL CHECK (unit_price > 0),
    settings_version bigint NOT NULL REFERENCES economy.magic_store_settings_revisions (version),
    purchase_transaction_id uuid NOT NULL UNIQUE REFERENCES economy.magic_transactions (id),
    purchased_at timestamptz NOT NULL,
    UNIQUE (user_id, request_id),
    UNIQUE (id, user_id, purchase_transaction_id)
);

CREATE INDEX scratch_packs_member_stock_idx ON economy.scratch_packs (user_id, purchased_at, id) WHERE remaining > 0;

-- +goose StatementBegin
CREATE FUNCTION economy.protect_scratch_pack_purchase() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'scratch pack purchase evidence is immutable';
    END IF;
    IF NEW.remaining <> OLD.remaining - 1 OR (to_jsonb(NEW) - 'remaining') <> (to_jsonb(OLD) - 'remaining') THEN
        RAISE EXCEPTION 'a scratch pack can only consume one card at a time';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER scratch_packs_preserve_purchase BEFORE UPDATE OR DELETE ON economy.scratch_packs
    FOR EACH ROW EXECUTE FUNCTION economy.protect_scratch_pack_purchase();
REVOKE ALL ON economy.scratch_packs FROM PUBLIC;

ALTER TABLE economy.scratch_cards DROP CONSTRAINT scratch_cards_purchase_transaction_id_key;
ALTER TABLE economy.scratch_cards
    ADD COLUMN pack_id uuid,
    ADD COLUMN reward_kind text CHECK (reward_kind IN ('none', 'magic', 'makeup', 'id', 'vip', 'medal')),
    ADD COLUMN reward_days integer CHECK (reward_days BETWEEN 1 AND 30),
    ADD COLUMN reward_until timestamptz,
    ADD CONSTRAINT scratch_card_pack_reference FOREIGN KEY (pack_id, user_id, purchase_transaction_id)
        REFERENCES economy.scratch_packs (id, user_id, purchase_transaction_id),
    ADD CONSTRAINT scratch_card_reward_shape CHECK (
        (pack_id IS NULL AND reward_kind IS NULL AND reward_days IS NULL AND reward_until IS NULL)
        OR (pack_id IS NOT NULL AND reward_kind IS NOT NULL
            AND (reward_days IS NOT NULL) = (reward_kind IN ('id', 'vip'))
            AND (reward_until IS NOT NULL) = (reward_kind IN ('id', 'vip'))
            AND (prize > 0) = (reward_kind = 'magic'))
    );
CREATE UNIQUE INDEX scratch_cards_legacy_purchase_idx ON economy.scratch_cards (purchase_transaction_id) WHERE pack_id IS NULL;
CREATE INDEX scratch_cards_winners_idx ON economy.scratch_cards (purchased_at DESC, id DESC)
    WHERE pack_id IS NOT NULL AND reward_kind <> 'none';

ALTER TABLE identity.user_vip_transitions DROP CONSTRAINT user_vip_transitions_origin_check,
    DROP CONSTRAINT user_vip_transitions_origin_actor_check,
    ADD CONSTRAINT user_vip_transitions_origin_check CHECK (origin IN ('legacy_migration', 'system_backfill', 'staff', 'shop', 'scratch')),
    ADD CONSTRAINT user_vip_transitions_origin_actor_check CHECK ((origin = 'staff') = (actor_id IS NOT NULL));

ALTER TABLE economy.medal_definitions DROP CONSTRAINT medal_definitions_acquisition_method_check,
    ADD CONSTRAINT medal_definitions_acquisition_method_check CHECK (
        acquisition_method IN ('purchase', 'grant', 'sponsor', 'workgroup', 'developer', 'scratch')
    ),
    ADD CONSTRAINT scratch_medal_exclusive CHECK (acquisition_method <> 'scratch' OR (
        duration_days = 0 AND price = 0 AND NOT is_workgroup AND NOT pool_eligible AND inventory IS NULL
        AND upload_bonus_bps = 0 AND download_discount_bps = 0 AND magic_bonus_bps = 0
        AND invite_bonus = 0 AND periodic_reward_magic = 0
    ));
CREATE UNIQUE INDEX medal_definitions_scratch_idx ON economy.medal_definitions (acquisition_method)
    WHERE acquisition_method = 'scratch';

-- +goose StatementBegin
CREATE FUNCTION economy.protect_scratch_medal_source() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.acquisition_method = 'scratch' AND NEW.acquisition_method <> 'scratch' THEN
        RAISE EXCEPTION 'the scratch medal must remain exclusive to scratch cards';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER preserve_scratch_medal_source BEFORE UPDATE OF acquisition_method ON economy.medal_definitions
    FOR EACH ROW EXECUTE FUNCTION economy.protect_scratch_medal_source();

INSERT INTO economy.medal_definitions (
    name, description, acquisition_method, price, duration_days, display_on_page, priority,
    upload_bonus_bps, download_discount_bps, magic_bonus_bps, invite_bonus, is_workgroup,
    pool_eligible, periodic_reward_magic, created_at, updated_at
) VALUES ('万里挑一', '刮刮乐稀有奖品，永久收藏。', 'scratch', 0, 0, true, 0,
    0, 0, 0, 0, false, false, 0, transaction_timestamp(), transaction_timestamp());

WITH revised AS (
    UPDATE economy.magic_store_settings
    SET document = jsonb_set(jsonb_set(jsonb_set(document, '{scratch}', (document->'scratch') || '{
        "ticket_mode": true, "price": 1000, "daily_limit": 20,
        "prizes": [
            {"label":"谢谢参与","kind":"none","payout":0,"weight":6864},
            {"label":"保底","kind":"magic","payout":1000,"weight":1800},
            {"label":"小赚","kind":"magic","payout":2000,"weight":800},
            {"label":"丰收","kind":"magic","payout":5000,"weight":300},
            {"label":"暴击","kind":"magic","payout":10000,"weight":100},
            {"label":"补签卡","kind":"makeup","payout":2000,"weight":60},
            {"label":"纯色 ID 1 天","kind":"id","days":1,"payout":6500,"weight":50},
            {"label":"纯色 ID 7 天","kind":"id","days":7,"payout":45000,"weight":15},
            {"label":"VIP 1 天","kind":"vip","days":1,"payout":16000,"weight":10},
            {"label":"万里挑一勋章","kind":"medal","payout":200000,"weight":1}
        ]
    }'::jsonb), '{makeup_card,window_days}', '7'), '{makeup_card,maximum_holding}', '7'),
    version = version + 1, updated_at = transaction_timestamp()
    WHERE singleton
    RETURNING version, document, updated_at
)
INSERT INTO economy.magic_store_settings_revisions (version, document, reason, occurred_at)
SELECT version, document, '启用新版刮刮乐购卡库存与权益奖池', updated_at FROM revised;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM economy.scratch_packs) OR EXISTS (
        SELECT 1 FROM identity.user_vip_transitions WHERE origin = 'scratch'
    ) OR EXISTS (
        SELECT 1 FROM economy.user_medals AS holding JOIN economy.medal_definitions AS medal ON medal.id = holding.medal_id
        WHERE medal.acquisition_method = 'scratch'
    ) THEN
        RAISE EXCEPTION 'scratch purchases or awards exist; roll forward to preserve their evidence';
    END IF;
END $$;
-- +goose StatementEnd

WITH ticket_activation AS (
    SELECT max(version) AS version FROM economy.magic_store_settings_revisions
    WHERE actor_id IS NULL AND reason = '启用新版刮刮乐购卡库存与权益奖池'
), original AS (
    SELECT original.document FROM economy.magic_store_settings_revisions AS original
    JOIN ticket_activation AS ticket ON original.version = ticket.version - 1
), restored AS (
    UPDATE economy.magic_store_settings AS current
    SET document = jsonb_set(jsonb_set(jsonb_set(current.document, '{scratch}', original.document->'scratch'),
        '{makeup_card,window_days}', original.document #> '{makeup_card,window_days}'),
        '{makeup_card,maximum_holding}', original.document #> '{makeup_card,maximum_holding}'),
        version = current.version + 1, updated_at = transaction_timestamp()
    FROM original WHERE current.singleton
    RETURNING current.version, current.document, current.updated_at
)
INSERT INTO economy.magic_store_settings_revisions (version, document, reason, occurred_at)
SELECT version, document, '回退尚未产生购卡的刮刮乐库存规则', updated_at FROM restored;

DROP TRIGGER preserve_scratch_medal_source ON economy.medal_definitions;
DROP FUNCTION economy.protect_scratch_medal_source();
DELETE FROM economy.medal_definitions WHERE acquisition_method = 'scratch';
DROP INDEX economy.medal_definitions_scratch_idx;
ALTER TABLE economy.medal_definitions DROP CONSTRAINT scratch_medal_exclusive,
    DROP CONSTRAINT medal_definitions_acquisition_method_check,
    ADD CONSTRAINT medal_definitions_acquisition_method_check CHECK (
        acquisition_method IN ('purchase', 'grant', 'sponsor', 'workgroup', 'developer')
    );

ALTER TABLE identity.user_vip_transitions DROP CONSTRAINT user_vip_transitions_origin_check,
    DROP CONSTRAINT user_vip_transitions_origin_actor_check,
    ADD CONSTRAINT user_vip_transitions_origin_check CHECK (origin IN ('legacy_migration', 'system_backfill', 'staff', 'shop')),
    ADD CONSTRAINT user_vip_transitions_origin_actor_check CHECK ((origin = 'staff') = (actor_id IS NOT NULL));

DROP INDEX economy.scratch_cards_legacy_purchase_idx;
DROP INDEX economy.scratch_cards_winners_idx;
ALTER TABLE economy.scratch_cards DROP CONSTRAINT scratch_card_pack_reference,
    DROP CONSTRAINT scratch_card_reward_shape,
    DROP COLUMN pack_id, DROP COLUMN reward_kind, DROP COLUMN reward_days, DROP COLUMN reward_until,
    ADD UNIQUE (purchase_transaction_id);
DROP TABLE economy.scratch_packs;
DROP FUNCTION economy.protect_scratch_pack_purchase();
