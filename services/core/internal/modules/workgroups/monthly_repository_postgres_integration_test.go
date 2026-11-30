package workgroups

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestWorkgroupMonthlyEvidenceAndConfirmedPayroll(t *testing.T) {
	databaseURL := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repository := NewPostgresRepository(pool)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	month := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	sharesAt := month.Add(time.Hour)
	afterClose := month.AddDate(0, 1, 0).Add(time.Hour)
	userID, retentionID, reseedID, reseedTransition, reviewID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO identity.users (id,credential_ref,username,display_name,status)
          VALUES ($1,$2,$3,'Monthly worker','active')`, userID, uuid.New(), "monthly-"+userID.String()[:8])
	exec(`INSERT INTO economy.magic_accounts (id,user_id,account_kind,account_code,balance,updated_at)
          VALUES ($1::uuid,$1::uuid,'member','member:' || ($1::uuid)::text,0,$2)`, userID, month)
	for _, member := range []struct {
		id, transition uuid.UUID
		kind           GroupKind
	}{
		{retentionID, uuid.New(), GroupRetention}, {reseedID, reseedTransition, GroupReseed}, {reviewID, uuid.New(), GroupReview},
	} {
		exec(`INSERT INTO workgroups.memberships (id,group_kind,user_id,status,source,started_at,updated_at)
              VALUES ($1,$2,$3,'active','staff',$4,$4)`, member.id, member.kind, userID, sharesAt)
		exec(`INSERT INTO workgroups.membership_transitions (id,membership_id,group_kind,user_id,transition,to_status,actor_id,source,reason,authorization_decision_id,state_version,occurred_at)
              VALUES ($1,$2,$3,$4,'joined','active',$4,'staff','monthly integration fixture',$5,1,$6)`,
			member.transition, member.id, member.kind, userID, uuid.New(), sharesAt)
	}
	category := "monthly-" + userID.String()[:8]
	exec(`INSERT INTO catalog.categories (id,name,display_order,enabled,created_at,updated_at)
          VALUES ($1,'Monthly test',100000 + abs(hashtext($1)) % 900000,true,$2,$2)`, category, month)
	insertTorrent := func(submittedAt time.Time, approvedAt *time.Time, source string) int64 {
		t.Helper()
		objectID := uuid.New()
		digest := sha256.Sum256(objectID[:])
		exec(`INSERT INTO torrents.torrent_objects (id,content_sha256,byte_length,parser_version,validation_profile,info_offset,info_length,created_at)
              VALUES ($1,$2,256,'integration-v1','strict_upload',0,128,$3)`, objectID, digest[:], submittedAt)
		var torrentID int64
		if err := pool.QueryRow(ctx, `
INSERT INTO torrents.torrents (uploader_id,category_id,object_id,info_hash_v1,content_name,title,total_size_bytes,payload_size_bytes,
    file_count,piece_length_bytes,piece_count,state,version,submitted_at,published_at,state_changed_at,updated_at)
VALUES ($1,$2,$3,$4,'monthly.bin','Monthly test',4096,4096,1,16384,1,
    CASE WHEN $6::timestamptz IS NULL THEN 'pending_review' ELSE 'published' END,
    CASE WHEN $6::timestamptz IS NULL THEN 1 ELSE 2 END,$5,$6,COALESCE($6,$5),COALESCE($6,$5))
RETURNING id`, userID, category, objectID, digest[:20], submittedAt, approvedAt).Scan(&torrentID); err != nil {
			t.Fatal(err)
		}
		if approvedAt != nil {
			var tenure *uuid.UUID
			if source == "trusted_workgroup" {
				tenure = &reseedTransition
			}
			exec(`INSERT INTO review.torrent_decisions (id,torrent_id,reviewer_id,decision,reason_code,reason,
                expected_torrent_version,resulting_torrent_version,resulting_state,authorization_decision_id,
                occurred_at,resolution_source,membership_transition_id)
              VALUES ($1,$2,$3,'approve','meets_requirements','monthly integration fixture',1,2,'published',$4,$5,$6,$7)`,
				uuid.New(), torrentID, userID, uuid.New(), *approvedAt, source, tenure)
		}
		return torrentID
	}
	target := insertTorrent(sharesAt, &sharesAt, "trusted_workgroup")
	insertTorrent(sharesAt, &afterClose, "staff")
	pendingTorrent := insertTorrent(sharesAt, nil, "")
	insertTorrent(month, &sharesAt, "staff")
	publications, err := repository.ReseedPublications(ctx, reseedID, month, afterClose, 2, 0)
	if err != nil || publications.Counted != 2 || publications.Pending != 1 || publications.Total != 3 || len(publications.Items) != 2 {
		t.Fatalf("reseed publications = %+v, error = %v", publications, err)
	}
	if err := repository.SaveRetentionTarget(ctx, target, 1, false, userID, uuid.New(), sharesAt); err != nil {
		t.Fatal(err)
	}
	if err := repository.ClaimRetentionTarget(ctx, target, userID, uuid.New(), sharesAt.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	targets, err := repository.RetentionTargets(ctx, userID, 20, 0)
	if err != nil || len(targets) != 1 || targets[0].ClaimedAt == nil {
		t.Fatalf("retention targets = %+v, error = %v", targets, err)
	}
	for _, window := range []time.Time{sharesAt, sharesAt.Add(time.Hour)} {
		digest := bytes.Repeat([]byte{1}, 32)
		exec(`
INSERT INTO economy.seeding_reward_evidence_windows (
    window_start,window_end,built_at,window_evidence_sha256,projection_sha256,snapshot_id,snapshot_sequence,
    snapshot_observed_at,item_count,chunk_count,received_chunk_count,status,created_at,completed_at
) VALUES ($1,$2,$2,$3,$3,$4,1,$1,1,1,1,'complete',$2,$2)`, window, window.Add(time.Hour), digest, uuid.New())
		exec(`INSERT INTO economy.seeding_reward_evidence_items (
                 window_start,user_id,torrent_id,active_seconds,raw_uploaded_bytes,snapshot_seeders,snapshot_leechers,tracker_evidence_sha256
              ) VALUES ($1,$2,$3,3600,0,1,0,$4)`, window, userID, target, digest)
	}
	exec("UPDATE economy.seeding_reward_evidence_packing_control SET enabled = true WHERE singleton")
	exec("SELECT economy.seeding_reward_evidence_pack_batch(1)")
	repair, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = repair.Rollback(ctx) }()
	recoveredHour := sharesAt.Add(2 * time.Hour)
	for _, hour := range []time.Time{sharesAt, recoveredHour} {
		digest := sha256.Sum256([]byte(hour.String()))
		if _, err := repair.Exec(ctx, `
INSERT INTO workgroups.retention_reconciled_windows (
    window_start,window_end,source_schema,source_evidence_sha256,source_item_count,artifact_sha256,operator_reference
) VALUES ($1,$2,'seeding.evidence.v3',$3,1,$3,'integration:retention-only')`, hour, hour.Add(time.Hour), digest[:]); err != nil {
			t.Fatal(err)
		}
		if _, err := repair.Exec(ctx, `
INSERT INTO workgroups.retention_reconciled_items (window_start,user_id,torrent_id,active_seconds,source_evidence_sha256)
VALUES ($1,$2,$3,1800,$4)`, hour, userID, target, digest[:]); err != nil {
			t.Fatal(err)
		}
	}
	if err := repair.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	progress, err := repository.RetentionProgress(ctx, uuid.Nil, retentionID, month, afterClose)
	if err != nil || len(progress.Items) != 1 || progress.Items[0].ActiveSeconds != 7200 ||
		progress.QualifiedCount != 1 || progress.QualifiedBytes != 4096 || progress.CompleteHours != 3 {
		t.Fatalf("retention progress = %+v, error = %v", progress, err)
	}
	values, _, err := repository.contributionValues(ctx, MetricSeedingActiveSeconds, []uuid.UUID{retentionID}, month, afterClose)
	if err != nil || values[retentionID] != 9000 {
		t.Fatalf("retention contribution = %+v, error = %v", values, err)
	}
	var queued int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM economy.seeding_reward_work_items WHERE window_start=$1", recoveredHour).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("retention-only evidence queued %d ordinary rewards, error = %v", queued, err)
	}
	input := PayrollInput{MembershipID: retentionID, Group: GroupRetention, Month: month, Amount: 500000, MinimumCount: 1}
	preview, err := repository.PreviewPayroll(ctx, input, afterClose)
	if err != nil || preview.State != "eligible" || preview.MissingHours == 0 {
		t.Fatalf("preview = %+v, error = %v", preview, err)
	}
	expected, _ := hex.DecodeString(preview.Digest)
	changed := input
	changed.Amount++
	if _, err := repository.PayPayroll(ctx, changed, expected, userID, uuid.New(), afterClose); !errors.Is(err, ErrPayrollPreviewChanged) {
		t.Fatalf("changed preview = %v", err)
	}
	for range 2 {
		paid, err := repository.PayPayroll(ctx, input, expected, userID, uuid.New(), afterClose)
		if err != nil || paid.State != "paid" || paid.TransactionID == nil || paid.Contribution != 1 {
			t.Fatalf("payroll = %+v, error = %v", paid, err)
		}
	}
	var balance int64
	if err := pool.QueryRow(ctx, "SELECT balance FROM economy.magic_accounts WHERE id=$1", userID).Scan(&balance); err != nil || balance != input.Amount {
		t.Fatalf("paid balance = %d, error = %v", balance, err)
	}

	retentionUser, autoRetention := uuid.New(), uuid.New()
	claimStart := month.AddDate(0, 1, 0).Add(-2 * time.Hour)
	exec(`INSERT INTO identity.users (id,credential_ref,username,display_name,status)
	      VALUES ($1,$2,$3,'Automatic retention','active')`, retentionUser, uuid.New(), "monthly-"+retentionUser.String()[:8])
	exec(`INSERT INTO economy.magic_accounts (id,user_id,account_kind,account_code,balance,updated_at)
	      VALUES ($1::uuid,$1::uuid,'member','member:' || ($1::uuid)::text,0,$2)`, retentionUser, month)
	exec(`INSERT INTO workgroups.memberships (id,group_kind,user_id,status,source,started_at,updated_at)
	      VALUES ($1,'retention',$2,'active','staff',$3,$3)`, autoRetention, retentionUser, claimStart)
	exec(`INSERT INTO workgroups.membership_transitions (id,membership_id,group_kind,user_id,transition,to_status,actor_id,source,reason,authorization_decision_id,state_version,occurred_at)
	      VALUES ($1,$2,'retention',$3,'joined','active',$4,'staff','automatic retention fixture',$5,1,$6)`,
		uuid.New(), autoRetention, retentionUser, userID, uuid.New(), claimStart)
	if err := repository.ClaimRetentionTarget(ctx, target, retentionUser, uuid.New(), claimStart); err != nil {
		t.Fatal(err)
	}
	recordHour := func(window time.Time, seeding bool) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		itemCount := 0
		if seeding {
			itemCount = 1
		}
		digest := sha256.Sum256([]byte(window.String()))
		if _, err := tx.Exec(ctx, `
INSERT INTO workgroups.retention_reconciled_windows (
    window_start,window_end,source_schema,source_evidence_sha256,source_item_count,artifact_sha256,operator_reference,reconciled_at
) VALUES ($1,$2,'seeding.evidence.v3',$3,$4,$3,'integration:automatic-payroll',$5)`,
			window, window.Add(time.Hour), digest[:], itemCount, afterClose); err != nil {
			t.Fatal(err)
		}
		if seeding {
			if _, err := tx.Exec(ctx, `
INSERT INTO workgroups.retention_reconciled_items (window_start,user_id,torrent_id,active_seconds,source_evidence_sha256)
VALUES ($1,$2,$3,3600,$4)`, window, retentionUser, target, digest[:]); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	recordHour(claimStart, true)

	contributionPolicy, err := repository.contributionPolicy(ctx, GroupReseed, month)
	if err != nil {
		t.Fatal(err)
	}
	for counted := int64(publications.Counted); counted < contributionPolicy.TargetValue; counted++ {
		insertTorrent(sharesAt, &sharesAt, "trusted_workgroup")
	}
	const retainedWage, reseedWage = 25000, 30000
	exec(`INSERT INTO workgroups.payroll_policies (group_kind,effective_month,amount,minimum_count,minimum_bytes,configured_by,authorization_decision_id,configured_at)
	      VALUES ('retention',$1,$2,1,4096,$3,$4,$1), ('reseed',$1,$5,0,0,$3,$6,$1), ('review',$1,$5,0,0,$3,$7,$1)`,
		month, retainedWage, userID, uuid.New(), reseedWage, uuid.New(), uuid.New())

	if batch, err := repository.SettlePayrollBatch(ctx, claimStart, 10); err != nil || batch != (PayrollBatch{}) {
		t.Fatalf("open month payroll = %+v, %v", batch, err)
	}
	batch, err := repository.SettlePayrollBatch(ctx, afterClose, 10)
	if err != nil || batch.Queued != 3 || batch.Paid != 0 || batch.Pending != 2 || batch.BelowTarget != 1 {
		t.Fatalf("original automatic payroll = %+v, %v", batch, err)
	}
	autoInput := PayrollInput{MembershipID: autoRetention, Group: GroupRetention, Month: month}
	if status, err := repository.PreviewPayroll(ctx, autoInput, afterClose); err != nil ||
		status.State != "pending_evidence" || status.MissingHours != 1 || status.Contribution != 1 {
		t.Fatalf("claim-scoped pending evidence = %+v, %v", status, err)
	}
	if _, err := repository.PayPayroll(ctx, autoInput, expected, userID, uuid.New(), afterClose); !errors.Is(err, ErrPayrollAutomatic) {
		t.Fatalf("manual issue of automatic month = %v", err)
	}

	// A later cycle policy must not change the wage of a pending job.
	current := time.Now().UTC()
	if calendarMonthStart(current).After(month) {
		currentMonth := calendarMonthStart(current)
		nextMonth := currentMonth.AddDate(0, 1, 0)
		saved, err := repository.SavePayrollPolicy(ctx, GroupRetention, PayrollTerms{
			Amount: 0, MinimumCount: 2,
		}, userID, uuid.New(), current, currentMonth)
		if err != nil || saved.ID == 0 || !saved.EffectiveMonth.Equal(currentMonth) {
			t.Fatalf("configure current wage = %+v, %v", saved, err)
		}
		nextTerms := saved.PayrollTerms
		nextTerms.Amount = retainedWage + 1000
		scheduled, err := repository.SavePayrollPolicy(ctx, GroupRetention, nextTerms, userID, uuid.New(), current, nextMonth)
		if err != nil || scheduled.ID == saved.ID || !scheduled.EffectiveMonth.Equal(nextMonth) {
			t.Fatalf("configure next month's wage = %+v, %v", scheduled, err)
		}
		active, err := repository.PayrollPolicy(ctx, GroupRetention, currentMonth)
		if err != nil || active.ID != saved.ID || active.Amount != 0 {
			t.Fatalf("next month changed current pause: %+v, %v", active, err)
		}
		next, err := repository.PayrollPolicy(ctx, GroupRetention, nextMonth)
		if err != nil || next.ID != scheduled.ID || next.Amount != nextTerms.Amount {
			t.Fatalf("read next month's rule: %+v, %v", next, err)
		}
		if _, err := repository.SavePayrollPolicy(ctx, GroupRetention, nextTerms, userID, uuid.New(), current, month); !errors.Is(err, ErrPayrollMonthClosed) {
			t.Fatalf("edit closed month error = %v", err)
		}
	}
	recordHour(claimStart.Add(time.Hour), false)
	exec(`UPDATE torrents.torrents SET state='published', version=2, published_at=$2, state_changed_at=$2, updated_at=$2 WHERE id=$1`,
		pendingTorrent, afterClose)
	exec(`INSERT INTO review.torrent_decisions (id,torrent_id,reviewer_id,decision,reason_code,reason,
	          expected_torrent_version,resulting_torrent_version,resulting_state,authorization_decision_id,occurred_at,resolution_source)
	      VALUES ($1,$2,$3,'approve','meets_requirements','automatic payroll late approval',1,2,'published',$4,$5,'staff')`,
		uuid.New(), pendingTorrent, userID, uuid.New(), afterClose)
	retryAt := afterClose.Add(payrollEvidenceRetry)
	if batch, err := repository.SettlePayrollBatch(ctx, retryAt, 10); err != nil || batch.Paid != 2 || batch.Pending != 0 {
		t.Fatalf("automatic wage after evidence = %+v, %v", batch, err)
	}
	if batch, err := repository.SettlePayrollBatch(ctx, retryAt.Add(time.Hour), 10); err != nil || batch != (PayrollBatch{}) {
		t.Fatalf("automatic wage replay = %+v, %v", batch, err)
	}
	for _, receipt := range []struct {
		group GroupKind
		user  uuid.UUID
		wage  int64
	}{
		{GroupRetention, retentionUser, retainedWage},
		{GroupReseed, userID, reseedWage},
	} {
		var paid, policyID int64
		if err := pool.QueryRow(ctx, `
SELECT amount,payroll_policy_id FROM workgroups.payroll_payments
WHERE group_kind=$1 AND user_id=$2 AND period_starts_at=$3`, receipt.group, receipt.user, month).Scan(&paid, &policyID); err != nil ||
			paid != receipt.wage || policyID < 1 {
			t.Fatalf("automatic receipt %s = %d under policy %d, %v", receipt.group, paid, policyID, err)
		}
	}
}
