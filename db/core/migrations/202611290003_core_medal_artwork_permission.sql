-- +goose Up

INSERT INTO authz.permissions (action, description, risk_level, relationship, credential_audience, grantable, discoverable)
VALUES ('economy.medal.artwork.read', '读取公开勋章图片', 'low', 'none', 'anonymous', false, false)
ON CONFLICT (action) DO NOTHING;

-- +goose Down

DELETE FROM authz.permissions WHERE action = 'economy.medal.artwork.read';
