-- +goose Up

-- Only Privacy Vault can open the delivery envelope. A historical invitation
-- requires proof of the original token and bound email before sealing. Resends
-- preserve the original digest, email binding and expiry.
ALTER TABLE identity.registration_invitations
    ADD COLUMN invitation_delivery bytea,
    ADD COLUMN last_email_attempt_at timestamptz,
    ADD COLUMN last_resend_authorization_decision_id uuid,
    ADD CONSTRAINT registration_invitations_delivery_valid CHECK (
        (invitation_delivery IS NULL AND last_email_attempt_at IS NULL
            AND last_resend_authorization_decision_id IS NULL)
        OR (source_kind = 'member' AND email_binding_hmac IS NOT NULL
            AND (invitation_delivery IS NULL OR (
                octet_length(invitation_delivery) BETWEEN 1 AND 4096
                AND revoked_at IS NULL AND consumed_at IS NULL))
            AND last_email_attempt_at IS NOT NULL
            AND last_email_attempt_at >= created_at AND last_email_attempt_at < expires_at
            AND (last_email_attempt_at = created_at OR last_resend_authorization_decision_id IS NOT NULL))
    );

CREATE INDEX registration_invitations_delivery_expiry_idx
    ON identity.registration_invitations (expires_at, id)
    WHERE invitation_delivery IS NOT NULL AND claimed_by IS NULL;

-- +goose Down

-- Keep each active link, its current binding, and every issue/refund event.
DROP INDEX identity.registration_invitations_delivery_expiry_idx;
ALTER TABLE identity.registration_invitations
    DROP CONSTRAINT registration_invitations_delivery_valid,
    DROP COLUMN last_resend_authorization_decision_id,
    DROP COLUMN last_email_attempt_at,
    DROP COLUMN invitation_delivery;
