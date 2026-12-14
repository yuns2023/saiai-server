package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

// inviteRewardLockNamespace is the first key of the two-key per-inviter
// advisory lock (the two-key space never overlaps the one-key locks).
const inviteRewardLockNamespace = 147

type inviteRewardRepository struct {
	client *dbent.Client
}

func NewInviteRewardRepository(client *dbent.Client) service.InviteRewardRepository {
	return &inviteRewardRepository{client: client}
}

// inviteRewardSpendSQL: wallet usage of the user $1 (billing_type 0 = balance).
const inviteRewardSpendSQL = `
	SELECT COALESCE(SUM(l.actual_cost) FILTER (WHERE l.billing_type = 0), 0)
	FROM usage_logs l WHERE l.user_id = $1`

func (r *inviteRewardRepository) ListDue(ctx context.Context, since time.Time, threshold decimal.Decimal, limit int) ([]int64, error) {
	client := clientFromContext(ctx, r.client)
	// Candidates first (index on users), then each one's usage summed through
	// idx_usage_logs_user_id.
	rows, err := client.QueryContext(ctx, `
		SELECT u.id
		FROM users u
		CROSS JOIN LATERAL (
			SELECT COALESCE(SUM(l.actual_cost) FILTER (WHERE l.billing_type = 0), 0) AS spent
			FROM usage_logs l WHERE l.user_id = u.id
		) s
		WHERE u.invited_by_user_id IS NOT NULL
			AND u.invited_by_user_id <> u.id
			AND u.deleted_at IS NULL
			AND u.status = $1
			AND u.created_at >= $2
			AND NOT EXISTS (SELECT 1 FROM invite_rewards r WHERE r.invitee_user_id = u.id)
			AND s.spent >= $3::numeric
		ORDER BY u.created_at, u.id
		LIMIT $4
	`, service.StatusActive, since, threshold.String(), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (r *inviteRewardRepository) LockPair(ctx context.Context, inviteeID int64) (*service.InviteRewardLock, error) {
	if dbent.TxFromContext(ctx) == nil {
		return nil, errors.New("invite reward: LockPair needs a transaction")
	}
	client := clientFromContext(ctx, r.client)
	out := &service.InviteRewardLock{}
	var inviter sql.NullInt64
	err := scanSingleRow(ctx, client, `SELECT invited_by_user_id FROM users WHERE id = $1`, []any{inviteeID}, &inviter)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if !inviter.Valid || inviter.Int64 <= 0 {
		return out, nil
	}
	out.InviterUserID = inviter.Int64
	// Serializes the settlements of one inviter even when its users row is
	// gone (nothing to lock there). Taken before the row locks, always.
	if _, err := client.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1, hashtext('invite_reward:' || $2::text))`,
		inviteRewardLockNamespace, out.InviterUserID); err != nil {
		return nil, err
	}
	// Soft-deleted rows included (raw SQL: no soft-delete filter).
	rows, err := client.QueryContext(ctx, `
		SELECT id, deleted_at IS NOT NULL, status, invited_by_user_id, created_at
		FROM users WHERE id = ANY($1) ORDER BY id FOR UPDATE
	`, pq.Array([]int64{inviteeID, out.InviterUserID}))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p service.InviteRewardParty
		var invitedBy sql.NullInt64
		if err := rows.Scan(&p.ID, &p.Deleted, &p.Status, &invitedBy, &p.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if invitedBy.Valid {
			v := invitedBy.Int64
			p.InvitedByUserID = &v
		}
		switch p.ID {
		case inviteeID:
			out.Invitee = &p
		case out.InviterUserID:
			out.Inviter = &p
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// t: read once, after both locks.
	if err := scanSingleRow(ctx, client, `SELECT clock_timestamp()`, nil, &out.Now); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *inviteRewardRepository) LoadSettings(ctx context.Context) (map[string]string, error) {
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, `SELECT key, value FROM settings WHERE key = ANY($1)`, pq.Array(service.InviteRewardSettingKeys()))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (r *inviteRewardRepository) WalletSpend(ctx context.Context, userID int64) (decimal.Decimal, error) {
	var raw string
	if err := scanSingleRow(ctx, clientFromContext(ctx, r.client), `SELECT (`+inviteRewardSpendSQL+`)::text`, []any{userID}, &raw); err != nil {
		return decimal.Zero, err
	}
	v, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero, fmt.Errorf("parse spend: %w", err)
	}
	return v, nil
}

func (r *inviteRewardRepository) CountInviterSlots(ctx context.Context, inviterID int64, t time.Time) (int, error) {
	var n int
	err := scanSingleRow(ctx, clientFromContext(ctx, r.client), `
		SELECT COUNT(*) FROM invite_rewards
		WHERE inviter_user_id = $1
			AND inviter_status IN ('granted', 'inviter_inactive')
			AND created_at > $2::timestamptz - interval '30 days'
			AND created_at <= $2::timestamptz
	`, []any{inviterID, t}, &n)
	return n, err
}

func (r *inviteRewardRepository) InsertReward(ctx context.Context, row *service.InviteReward) (bool, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, `
		INSERT INTO invite_rewards (invitee_user_id, inviter_user_id, threshold_usd, reward_usd, inviter_cap,
			invitee_amount, inviter_amount, inviter_status, invitee_spend_at_grant, created_at)
		VALUES ($1, $2, $3::numeric, $4::numeric, $5, $6::numeric, $7::numeric, $8, $9::numeric, $10)
		ON CONFLICT (invitee_user_id) DO NOTHING
		RETURNING invitee_user_id
	`, row.InviteeUserID, row.InviterUserID, row.ThresholdUSD.String(), row.RewardUSD.String(), row.InviterCap,
		row.InviteeAmount.String(), row.InviterAmount.String(), row.InviterStatus, row.InviteeSpendAtGrant.String(), row.CreatedAt)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	inserted := rows.Next()
	return inserted, rows.Err()
}

func (r *inviteRewardRepository) RewardsByInvitees(ctx context.Context, inviteeIDs []int64) (map[int64]service.InviteReward, error) {
	out := map[int64]service.InviteReward{}
	if len(inviteeIDs) == 0 {
		return out, nil
	}
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, `
		SELECT invitee_user_id, inviter_user_id, threshold_usd::text, reward_usd::text, inviter_cap,
			invitee_amount::text, inviter_amount::text, inviter_status, invitee_spend_at_grant::text, created_at
		FROM invite_rewards WHERE invitee_user_id = ANY($1)
	`, pq.Array(inviteeIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row service.InviteReward
		var threshold, reward, inviteeAmount, inviterAmount, spend string
		if err := rows.Scan(&row.InviteeUserID, &row.InviterUserID, &threshold, &reward, &row.InviterCap,
			&inviteeAmount, &inviterAmount, &row.InviterStatus, &spend, &row.CreatedAt); err != nil {
			return nil, err
		}
		for _, f := range []struct {
			dst *decimal.Decimal
			raw string
		}{{&row.ThresholdUSD, threshold}, {&row.RewardUSD, reward}, {&row.InviteeAmount, inviteeAmount}, {&row.InviterAmount, inviterAmount}, {&row.InviteeSpendAtGrant, spend}} {
			v, err := decimal.NewFromString(f.raw)
			if err != nil {
				return nil, fmt.Errorf("parse invite reward: %w", err)
			}
			*f.dst = v
		}
		out[row.InviteeUserID] = row
	}
	return out, rows.Err()
}

func (r *inviteRewardRepository) InviteeInfo(ctx context.Context, userID int64) (*service.InviteRewardInviteeInfo, error) {
	var info service.InviteRewardInviteeInfo
	var invitedBy sql.NullInt64
	err := scanSingleRow(ctx, clientFromContext(ctx, r.client), `
		SELECT invited_by_user_id, created_at, status FROM users WHERE id = $1 AND deleted_at IS NULL
	`, []any{userID}, &invitedBy, &info.CreatedAt, &info.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if invitedBy.Valid {
		v := invitedBy.Int64
		info.InvitedByUserID = &v
	}
	return &info, nil
}

func (r *inviteRewardRepository) InviterCounts(ctx context.Context, inviterIDs []int64) (map[int64]service.InviteRewardInviterCounts, error) {
	out := map[int64]service.InviteRewardInviterCounts{}
	if len(inviterIDs) == 0 {
		return out, nil
	}
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, `
		SELECT inviter_user_id,
			COUNT(*) FILTER (WHERE inviter_status IN ('granted', 'inviter_inactive')
				AND created_at > clock_timestamp() - interval '30 days'),
			COUNT(*) FILTER (WHERE inviter_status = 'granted'
				AND created_at > clock_timestamp() - interval '30 days'),
			COUNT(*) FILTER (WHERE inviter_status = 'granted')
		FROM invite_rewards WHERE inviter_user_id = ANY($1)
		GROUP BY inviter_user_id
	`, pq.Array(inviterIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var c service.InviteRewardInviterCounts
		if err := rows.Scan(&id, &c.SlotsUsed, &c.GrantedRecent, &c.GrantedTotal); err != nil {
			return nil, err
		}
		out[id] = c
	}
	return out, rows.Err()
}
