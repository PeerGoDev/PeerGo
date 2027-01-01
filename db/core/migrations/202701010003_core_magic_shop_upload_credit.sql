-- +goose Up

-- The immutable shop order is also the receipt for the non-settlement
-- credit. Store its total GiB and the resulting effective upload in bytes.
ALTER TABLE economy.magic_shop_orders
    DROP CONSTRAINT magic_shop_orders_item_key_check,
    ADD COLUMN upload_gib integer,
    ADD COLUMN credited_uploaded_after bigint,
    ADD CONSTRAINT magic_shop_orders_item_key_check CHECK (item_key IN (
        'invite', 'temporary_invite', 'vip', 'upload_credit',
        'name_color_solid', 'name_color_gradient', 'makeup_card'
    )),
    ADD CONSTRAINT magic_shop_orders_upload_credit_check CHECK (
        (item_key <> 'upload_credit' AND upload_gib IS NULL AND credited_uploaded_after IS NULL)
        OR (item_key = 'upload_credit' AND upload_gib IS NOT NULL
            AND upload_gib BETWEEN quantity AND quantity * 1048576
            AND upload_gib % quantity = 0
            AND credited_uploaded_after IS NOT NULL
            AND credited_uploaded_after >= upload_gib::bigint * 1073741824)
    );

WITH revised AS (
    UPDATE economy.magic_store_settings
    SET document = jsonb_set(document, '{upload_credit}',
            '{"enabled":false,"price":10000,"gib":1,"monthly_limit":10}'::jsonb),
        version = version + 1, updated_at = transaction_timestamp()
    WHERE singleton AND NOT (document ? 'upload_credit')
    RETURNING version, document, updated_at
)
INSERT INTO economy.magic_store_settings_revisions (version, document, reason, occurred_at)
SELECT version, document, '新增魔力兑换有效上传量配置，默认关闭。', updated_at FROM revised;

-- +goose Down

-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM economy.magic_shop_orders WHERE item_key = 'upload_credit') THEN
        RAISE EXCEPTION 'upload credits exist; roll forward to preserve their receipts';
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE economy.magic_shop_orders
    DROP CONSTRAINT magic_shop_orders_upload_credit_check,
    DROP CONSTRAINT magic_shop_orders_item_key_check,
    DROP COLUMN credited_uploaded_after,
    DROP COLUMN upload_gib,
    ADD CONSTRAINT magic_shop_orders_item_key_check CHECK (item_key IN (
        'invite', 'temporary_invite', 'vip',
        'name_color_solid', 'name_color_gradient', 'makeup_card'
    ));

WITH reverted AS (
    UPDATE economy.magic_store_settings
    SET document = document - 'upload_credit', version = version + 1, updated_at = transaction_timestamp()
    WHERE singleton AND document ? 'upload_credit'
    RETURNING version, document, updated_at
)
INSERT INTO economy.magic_store_settings_revisions (version, document, reason, occurred_at)
SELECT version, document, '回退尚未产生订单的魔力兑换上传量配置。', updated_at FROM reverted;
