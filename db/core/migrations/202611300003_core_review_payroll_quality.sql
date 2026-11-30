-- +goose Up

ALTER TABLE workgroups.contribution_policy_revisions
    ADD COLUMN review_accuracy_percent integer NOT NULL DEFAULT 0 CHECK (review_accuracy_percent BETWEEN 0 AND 100),
    ADD COLUMN review_bonus_per_vote bigint NOT NULL DEFAULT 0 CHECK (review_bonus_per_vote BETWEEN 0 AND 1000000),
    ADD CONSTRAINT review_payroll_terms CHECK (
        (group_kind = 'review' OR (review_accuracy_percent = 0 AND review_bonus_per_vote = 0))
        AND (review_bonus_per_vote = 0 OR review_accuracy_percent > 0)
    );

ALTER TABLE workgroups.payroll_payments DROP CONSTRAINT payroll_payments_amount_check,
    ADD CONSTRAINT payroll_payments_amount_check CHECK (
        amount BETWEEN 1 AND CASE WHEN group_kind = 'review' THEN 51000000 ELSE 1000000 END
    );

CREATE TABLE workgroups.review_payroll_audits (
    round_id uuid PRIMARY KEY REFERENCES review.torrent_review_rounds(id),
    verifier_id uuid NOT NULL REFERENCES identity.users(id),
    verdict text NOT NULL CHECK (verdict IN ('approve', 'reject', 'unverifiable')),
    reason text NOT NULL CHECK (char_length(btrim(reason)) BETWEEN 10 AND 1000),
    authorization_decision_id uuid NOT NULL,
    recorded_at timestamptz NOT NULL
);
CREATE TRIGGER review_payroll_audits_immutable
BEFORE UPDATE OR DELETE ON workgroups.review_payroll_audits
FOR EACH ROW EXECUTE FUNCTION review.reject_torrent_decision_mutation();
CREATE INDEX torrent_review_votes_tenure_month_idx
    ON review.torrent_review_votes (membership_transition_id, occurred_at);

CREATE VIEW workgroups.review_payroll_vote_evidence AS
SELECT vote.id AS vote_id, vote.round_id, vote.torrent_id, tenure.membership_id,
       vote.occurred_at, vote.decision AS vote, torrent.title, torrent.state AS torrent_state,
       round.expected_torrent_version, torrent.version AS current_version,
       round.status = 'resolved' OR torrent.version <> round.expected_torrent_version AS closed,
       COALESCE(audit.verdict, final.decision) AS verdict,
       COALESCE(audit.reason, final.reason) AS reason
FROM review.torrent_review_votes vote
JOIN workgroups.membership_transitions tenure ON tenure.id = vote.membership_transition_id
JOIN review.torrent_review_rounds round ON round.id = vote.round_id
JOIN torrents.torrents torrent ON torrent.id = vote.torrent_id
LEFT JOIN workgroups.review_payroll_audits audit ON audit.round_id = round.id
LEFT JOIN review.torrent_decisions final ON final.id = round.final_decision_id
    AND final.resolution_source = 'staff' AND final.reviewer_id <> torrent.uploader_id
    AND NOT EXISTS (SELECT 1 FROM review.torrent_review_votes participant
                    WHERE participant.round_id = round.id AND participant.voter_id = final.reviewer_id);

REVOKE ALL ON workgroups.review_payroll_audits, workgroups.review_payroll_vote_evidence FROM PUBLIC;

-- +goose StatementBegin
CREATE FUNCTION review.release_title_key(title text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT lower(btrim(regexp_replace(regexp_replace(title, '[._[:space:]]+', ' ', 'g'),
        ' +[\[(]?(2160p|1080p|1080i|720p|480p|576p|4k|uhd|web-dl|webrip|blu.?ray|bdrip|hdtv)([^[:alnum:]].*|$)', '', 'i')))
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION review.release_group_key(title text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT lower((regexp_match(title, '-([[:alnum:]][[:alnum:]_]{1,39})([.]([mM][kK][vV]|[mM][pP]4))?[[:space:]]*$'))[1])
$$;
-- +goose StatementEnd

CREATE INDEX torrents_review_release_title_idx ON torrents.torrents (category_id, review.release_title_key(title))
    WHERE state = 'published';
CREATE INDEX torrent_screenshot_heads_active_set_idx ON torrents.torrent_screenshot_set_heads (active_set_id);

-- +goose StatementBegin
CREATE FUNCTION review.similar_releases(pending_id bigint)
RETURNS TABLE (id bigint, title text, reasons text[], score integer)
LANGUAGE sql STABLE AS $$
    WITH target AS MATERIALIZED (
        SELECT torrent.*, review.release_title_key(torrent.title) AS title_key,
               COALESCE(review.release_group_key(torrent.title), review.release_group_key(torrent.content_name)) AS group_key
        FROM torrents.torrents torrent WHERE torrent.id = pending_id AND torrent.state = 'pending_review'
    ), shared_screenshots AS MATERIALIZED (
        SELECT DISTINCT sibling.torrent_id
        FROM torrents.torrent_screenshot_set_heads own
        JOIN torrents.torrent_screenshot_set_items shot ON shot.set_id = own.active_set_id
        JOIN torrents.torrent_screenshot_set_items shared ON shared.object_id = shot.object_id
        JOIN torrents.torrent_screenshot_set_heads sibling ON sibling.active_set_id = shared.set_id
        WHERE own.torrent_id = pending_id AND sibling.torrent_id <> pending_id
    ), candidates AS (
        SELECT existing.id FROM target
        JOIN torrents.torrents existing ON existing.category_id = target.category_id
          AND review.release_title_key(existing.title) = target.title_key
        WHERE target.title_key <> '' AND existing.state = 'published'
        UNION
        SELECT shared.torrent_id FROM shared_screenshots shared
    ), matches AS (
        SELECT existing.id, existing.title, screenshot.torrent_id IS NOT NULL AS same_screenshot,
               target.title_key <> '' AND target.title_key = review.release_title_key(existing.title) AS same_title,
               lower(regexp_replace(existing.title, '[._[:space:]]+', ' ', 'g')) =
                   lower(regexp_replace(target.title, '[._[:space:]]+', ' ', 'g')) AS same_full_title,
               COALESCE(target.group_key = COALESCE(review.release_group_key(existing.title),
                   review.release_group_key(existing.content_name)), false) AS same_group,
               existing.total_size_bytes = target.total_size_bytes AS same_size,
               EXISTS (SELECT 1 FROM torrents.torrent_facet_values facet
                   JOIN torrents.torrent_facet_values other USING (facet_id, option_key)
                   WHERE facet.torrent_id = target.id AND other.torrent_id = existing.id
                     AND facet.facet_id = 'resolution' AND facet.option_key <> 'other') AS same_resolution
        FROM target CROSS JOIN candidates
        JOIN torrents.torrents existing ON existing.id = candidates.id AND existing.state = 'published'
        JOIN catalog.categories category ON category.id = existing.category_id AND category.enabled
        LEFT JOIN shared_screenshots screenshot ON screenshot.torrent_id = existing.id
        WHERE existing.category_id = target.category_id
    )
    SELECT matches.id, matches.title,
           array_remove(ARRAY[
               CASE WHEN same_title THEN 'title' END, CASE WHEN same_group THEN 'release_group' END,
               CASE WHEN same_screenshot THEN 'screenshot' END, CASE WHEN same_size THEN 'size' END,
               CASE WHEN same_resolution THEN 'resolution' END
           ], NULL),
           8 * same_full_title::integer + 4 * same_screenshot::integer + 2 * same_size::integer + same_group::integer
    FROM matches
    WHERE same_full_title OR same_title AND (same_group OR same_size OR same_screenshot) OR same_screenshot AND same_size
    ORDER BY 4 DESC, matches.id DESC
    LIMIT 3
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM workgroups.review_payroll_audits)
       OR EXISTS (SELECT 1 FROM workgroups.contribution_policy_revisions WHERE review_accuracy_percent > 0)
       OR EXISTS (SELECT 1 FROM workgroups.payroll_payments WHERE amount > 1000000) THEN
        RAISE EXCEPTION 'review payroll history must be preserved';
    END IF;
END;
$$;
-- +goose StatementEnd
DROP FUNCTION review.similar_releases(bigint);
DROP INDEX torrents.torrent_screenshot_heads_active_set_idx;
DROP INDEX torrents.torrents_review_release_title_idx;
DROP FUNCTION review.release_group_key(text);
DROP FUNCTION review.release_title_key(text);
DROP INDEX review.torrent_review_votes_tenure_month_idx;
DROP VIEW workgroups.review_payroll_vote_evidence;
DROP TABLE workgroups.review_payroll_audits;
ALTER TABLE workgroups.payroll_payments DROP CONSTRAINT payroll_payments_amount_check,
    ADD CONSTRAINT payroll_payments_amount_check CHECK (amount BETWEEN 1 AND 1000000);
ALTER TABLE workgroups.contribution_policy_revisions DROP CONSTRAINT review_payroll_terms,
    DROP COLUMN review_accuracy_percent, DROP COLUMN review_bonus_per_vote;
