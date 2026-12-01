-- +goose Up
INSERT INTO authz.permissions (
    action, description, risk_level, relationship, credential_audience, grantable, discoverable
) VALUES (
    'notification.feedback.read', '查看会员提交的站内反馈', 'medium', 'none', 'staff-session', true, true
);

INSERT INTO authz.role_permissions (role_id, action)
VALUES ('site_admin', 'notification.feedback.read');

CREATE INDEX support_feedbacks_recent_idx ON community.support_feedbacks (created_at DESC, id DESC);

-- +goose Down
DROP INDEX community.support_feedbacks_recent_idx;
DELETE FROM authz.role_permissions WHERE action = 'notification.feedback.read';
DELETE FROM authz.permissions WHERE action = 'notification.feedback.read';
