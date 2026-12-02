package workgroups

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRetentionSelectionsReserveSeatsAndPreserveEarnedCredit(t *testing.T) {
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

	month := calendarMonthStart(time.Now()).AddDate(1, 0, 0)
	firstHour := month.Add(12 * time.Hour)
	nextMonth := month.AddDate(0, 1, 0)
	var users, memberships [3]uuid.UUID
	for i := range users {
		users[i], memberships[i] = uuid.New(), uuid.New()
		exec(`INSERT INTO identity.users (id,credential_ref,username,display_name,status)
VALUES ($1,$2,$3,'Retention worker','active')`, users[i], uuid.New(), "selection-"+users[i].String()[:8])
		exec(`INSERT INTO workgroups.memberships (id,group_kind,user_id,status,source,started_at,updated_at)
VALUES ($1,'retention',$2,'active','staff',$3,$3)`, memberships[i], users[i], month)
		exec(`INSERT INTO workgroups.membership_transitions
(id,membership_id,group_kind,user_id,transition,to_status,actor_id,source,reason,authorization_decision_id,state_version,occurred_at)
VALUES ($1,$2,'retention',$3,'joined','active',$3,'staff','selection integration fixture',$4,1,$5)`,
			uuid.New(), memberships[i], users[i], uuid.New(), month)
	}
	exec(`INSERT INTO workgroups.payroll_policies
(group_kind,effective_month,amount,minimum_count,minimum_bytes,configured_by,authorization_decision_id,configured_at,retention_hours,retention_slots)
VALUES ('retention',$1,0,1,4096,$2,$3,$1,1,2)`, month, users[0], uuid.New())
	category := "selection-" + users[0].String()[:8]
	exec(`INSERT INTO catalog.categories (id,name,display_order,enabled,created_at,updated_at)
VALUES ($1,'Retention test',100000 + abs(hashtext($1)) % 900000,true,$2,$2)`, category, month)
	objectID := uuid.New()
	digest := sha256.Sum256(objectID[:])
	exec(`INSERT INTO torrents.torrent_objects (id,content_sha256,byte_length,parser_version,validation_profile,info_offset,info_length,created_at)
VALUES ($1,$2,256,'integration-v1','strict_upload',0,128,$3)`, objectID, digest[:], month)
	var torrentID int64
	if err := pool.QueryRow(ctx, `INSERT INTO torrents.torrents
(uploader_id,category_id,object_id,info_hash_v1,content_name,title,total_size_bytes,payload_size_bytes,
file_count,piece_length_bytes,piece_count,state,version,submitted_at,published_at,state_changed_at,updated_at)
VALUES ($1,$2,$3,$4,'retention.bin','Retention test',4096,4096,1,16384,1,'published',2,$5,$5,$5,$5)
RETURNING id`, users[0], category, objectID, digest[:20], month).Scan(&torrentID); err != nil {
		t.Fatal(err)
	}

	type claimResult struct {
		member int
		err    error
	}
	claims := make(chan claimResult, len(users))
	for i := range users {
		go func() {
			if i == len(users)-1 {
				result, err := repository.ImportRetentionChoices(ctx, users[i], []int64{torrentID}, uuid.New(), firstHour)
				if err == nil && len(result.AtCapacity) == 1 {
					err = ErrRetentionSeatsFull
				}
				claims <- claimResult{i, err}
				return
			}
			claims <- claimResult{i, repository.ChangeRetentionChoice(ctx, users[i], torrentID, 0, uuid.New(), firstHour)}
		}()
	}
	var selected []int
	rejected := -1
	for range users {
		result := <-claims
		switch {
		case result.err == nil:
			selected = append(selected, result.member)
		case errors.Is(result.err, ErrRetentionSeatsFull):
			rejected = result.member
		default:
			t.Fatal(result.err)
		}
	}
	if len(selected) != 2 || rejected < 0 {
		t.Fatalf("selected %v, rejected %d, want two seats and one rejection", selected, rejected)
	}
	earned, early := selected[0], selected[1]
	full, err := repository.ImportRetentionChoices(ctx, users[rejected], []int64{torrentID}, uuid.New(), firstHour)
	if err != nil || full.Claimed != 0 || len(full.AtCapacity) != 1 || full.AtCapacity[0].TorrentID != torrentID {
		t.Fatalf("under contention, full seat result = %+v, error = %v", full, err)
	}
	repeated, err := repository.ImportRetentionChoices(ctx, users[earned], []int64{torrentID}, uuid.New(), firstHour)
	if err != nil || repeated.Claimed != 0 || repeated.AlreadyClaimed != 1 || len(repeated.AtCapacity) != 0 {
		t.Fatalf("repeated bulk claim = %+v, error = %v", repeated, err)
	}
	listItem := func(member int, now time.Time) RetentionChoice {
		t.Helper()
		choices, err := repository.RetentionChoices(ctx, users[member], torrentID, "retention", 25, 0, now)
		if err != nil || len(choices.Items) != 1 || choices.SlotLimit != 2 || choices.RequiredHours != 1 {
			t.Fatalf("retention choices = %+v, error = %v", choices, err)
		}
		return choices.Items[0]
	}
	change := func(member int, id int64, now time.Time) {
		t.Helper()
		if err := repository.ChangeRetentionChoice(ctx, users[member], torrentID, id, uuid.New(), now); err != nil {
			t.Fatal(err)
		}
	}
	earnedItem, earlyItem := listItem(earned, firstHour), listItem(early, firstHour)
	if earnedItem.SelectionID == nil || earlyItem.SelectionID == nil || earnedItem.Remaining != 0 {
		t.Fatalf("active seats = %+v, %+v", earnedItem, earlyItem)
	}

	evidenceEnd := firstHour.Add(time.Hour)
	evidence, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = evidence.Rollback(ctx) }()
	if _, err := evidence.Exec(ctx, `INSERT INTO workgroups.retention_reconciled_windows
(window_start,window_end,source_schema,source_evidence_sha256,source_item_count,artifact_sha256,operator_reference,reconciled_at)
VALUES ($1,$2,'seeding.evidence.v3',$3,1,$3,'integration:retention-selection',$2)`, firstHour, evidenceEnd, digest[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := evidence.Exec(ctx, `INSERT INTO workgroups.retention_reconciled_items
(window_start,user_id,torrent_id,active_seconds,source_evidence_sha256)
VALUES ($1,$2,$3,3600,$4)`, firstHour, users[earned], torrentID, digest[:]); err != nil {
		t.Fatal(err)
	}
	if err := evidence.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	change(earned, *earnedItem.SelectionID, evidenceEnd)
	if item := listItem(rejected, evidenceEnd); item.Available || item.Remaining != 0 {
		t.Fatalf("earned release reopened a seat: %+v", item)
	}
	change(early, *earlyItem.SelectionID, evidenceEnd)
	change(rejected, 0, evidenceEnd)
	progress, err := repository.RetentionProgress(ctx, users[early], uuid.Nil, month, evidenceEnd)
	if err != nil || len(progress.Items) != 0 || progress.ExpectedHours != 0 {
		t.Fatalf("early release still counted: %+v, error = %v", progress, err)
	}
	change(earned, 0, evidenceEnd)
	change(earned, *earnedItem.SelectionID, evidenceEnd)
	if item := listItem(earned, evidenceEnd); item.SelectionID == nil || *item.SelectionID == *earnedItem.SelectionID {
		t.Fatalf("a stale release changed the new selection: %+v", item)
	} else {
		change(earned, *item.SelectionID, evidenceEnd)
	}
	preview, err := repository.PreviewPayroll(ctx, PayrollInput{
		Group: GroupRetention, MembershipID: memberships[earned], Month: month,
	}, nextMonth)
	if err != nil || preview.Input.Amount != 0 || preview.State != "eligible" || preview.Contribution != 1 ||
		preview.QualifiedBytes != 4096 || preview.MissingHours != 0 {
		t.Fatalf("paused preview = %+v, error = %v", preview, err)
	}
	exec(`INSERT INTO economy.magic_accounts (id,user_id,account_kind,account_code,balance,updated_at)
VALUES ($1::uuid,$1::uuid,'member','member:' || ($1::uuid)::text,0,$2)`, users[earned], month)
	exec(`WITH policy AS (
    INSERT INTO workgroups.payroll_policies
    (group_kind,effective_month,amount,minimum_count,minimum_bytes,configured_by,authorization_decision_id,configured_at,retention_hours,retention_slots)
    VALUES ('retention',$1,1000,1,4096,$2,$3,$1,1,2) RETURNING id
)
INSERT INTO workgroups.payroll_cycles (group_kind,period_starts_at,policy_id)
SELECT 'retention',$1,id FROM policy`, month, users[earned], uuid.New())
	exec(`INSERT INTO workgroups.payroll_jobs (group_kind,period_starts_at,membership_id,check_after)
VALUES ('retention',$1,$2,$3)`, month, memberships[earned], nextMonth)
	job := payrollJob{Group: GroupRetention, Month: month, MembershipID: memberships[earned]}
	if state, err := repository.settlePayrollJob(ctx, job, nextMonth); err != nil || state != "paid" {
		t.Fatalf("automatic payroll = %q, error = %v", state, err)
	}
	if state, err := repository.settlePayrollJob(ctx, job, nextMonth.Add(time.Hour)); err != nil || state != "" {
		t.Fatalf("automatic payroll retry = %q, error = %v", state, err)
	}
	var balance int64
	if err := pool.QueryRow(ctx, "SELECT balance FROM economy.magic_accounts WHERE id=$1", users[earned]).Scan(&balance); err != nil || balance != 1000 {
		t.Fatalf("automatic payroll balance = %d, error = %v", balance, err)
	}
	if item := listItem(early, nextMonth); !item.Available || item.Remaining != 1 {
		t.Fatalf("next month should carry only the live selection: %+v", item)
	}
	progress, err = repository.RetentionProgress(ctx, users[rejected], uuid.Nil, nextMonth, nextMonth.Add(time.Hour))
	if err != nil || len(progress.Items) != 1 || progress.QualifiedCount != 0 || progress.Items[0].ActiveSeconds != 0 {
		t.Fatalf("next month progress = %+v, error = %v", progress, err)
	}

	// One choice already carries forward. A lower future limit reserves that
	// seat while the current month's payroll still has a two-seat rule.
	exec(`INSERT INTO workgroups.payroll_policies
(group_kind,effective_month,amount,minimum_count,minimum_bytes,configured_by,authorization_decision_id,configured_at,retention_hours,retention_slots)
VALUES ('retention',$1,0,1,4096,$2,$3,$4,1,1)`, nextMonth.AddDate(0, 1, 0), users[0], uuid.New(), nextMonth)
	if item := listItem(early, nextMonth); item.Available || item.Remaining != 0 {
		t.Fatalf("next month reservation left a seat available: %+v", item)
	}
	if err := repository.ChangeRetentionChoice(ctx, users[early], torrentID, 0, uuid.New(), nextMonth); !errors.Is(err, ErrRetentionSeatsFull) {
		t.Fatalf("reservation allowed an extra claim: %v", err)
	}
}
