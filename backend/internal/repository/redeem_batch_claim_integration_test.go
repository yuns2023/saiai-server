//go:build integration

package repository

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/redeemcode"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// countingRedeemCache grants every lock and counts failed-attempt increments.
type countingRedeemCache struct{ increments atomic.Int64 }

func (c *countingRedeemCache) GetRedeemAttemptCount(context.Context, int64) (int, error) {
	return 0, nil
}
func (c *countingRedeemCache) IncrementRedeemAttemptCount(context.Context, int64) error {
	c.increments.Add(1)
	return nil
}
func (c *countingRedeemCache) AcquireRedeemLock(context.Context, string, time.Duration) (bool, error) {
	return true, nil
}
func (c *countingRedeemCache) ReleaseRedeemLock(context.Context, string) error { return nil }

type batchClaimFixture struct {
	t     *testing.T
	ctx   context.Context
	stamp string
	repo  *redeemCodeRepository
	cache *countingRedeemCache
	svc   *service.RedeemService
	seq   int
}

func newBatchClaimFixture(t *testing.T) *batchClaimFixture {
	t.Helper()
	f := &batchClaimFixture{
		t:     t,
		ctx:   context.Background(),
		stamp: fmt.Sprintf("%x", time.Now().UnixNano()),
		repo:  NewRedeemCodeRepository(integrationEntClient).(*redeemCodeRepository),
		cache: &countingRedeemCache{},
	}
	f.svc = service.NewRedeemService(f.repo, NewUserRepository(integrationEntClient, integrationDB), nil, f.cache, nil, integrationEntClient, nil, nil, nil)
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = integrationDB.ExecContext(ctx, `DELETE FROM redeem_codes WHERE code LIKE $1`, "BC"+f.stamp+"%")
		_, _ = integrationDB.ExecContext(ctx, `DELETE FROM users WHERE email LIKE $1`, "bc-"+f.stamp+"-%")
	})
	return f
}

func (f *batchClaimFixture) user(name string) int64 {
	f.t.Helper()
	u, err := integrationEntClient.User.Create().
		SetEmail("bc-" + f.stamp + "-" + name + "@example.com").
		SetPasswordHash("x").
		Save(f.ctx)
	require.NoError(f.t, err)
	return u.ID
}

func (f *batchClaimFixture) codes(batchID *string, onePerUser bool, n int) []string {
	f.t.Helper()
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		f.seq++
		c := &service.RedeemCode{
			Code:       fmt.Sprintf("BC%s%03d", f.stamp, f.seq),
			Type:       service.RedeemTypeBalance,
			Value:      5,
			Status:     service.StatusUnused,
			BatchID:    batchID,
			OnePerUser: onePerUser,
		}
		require.NoError(f.t, f.repo.Create(f.ctx, c))
		out = append(out, c.Code)
	}
	return out
}

func (f *batchClaimFixture) get(code string) *service.RedeemCode {
	f.t.Helper()
	c, err := f.repo.GetByCode(f.ctx, code)
	require.NoError(f.t, err)
	return c
}

func (f *batchClaimFixture) balance(userID int64) float64 {
	f.t.Helper()
	var b float64
	require.NoError(f.t, integrationDB.QueryRowContext(f.ctx, `SELECT balance FROM users WHERE id = $1`, userID).Scan(&b))
	return b
}

func TestRedeemBatchClaim_OnePerUser(t *testing.T) {
	f := newBatchClaimFixture(t)
	batch := uuid.NewString()
	codes := f.codes(&batch, true, 3)
	alice, bob := f.user("alice"), f.user("bob")
	start := f.balance(alice)

	_, err := f.svc.Redeem(f.ctx, alice, codes[0])
	require.NoError(t, err)

	_, err = f.svc.Redeem(f.ctx, alice, codes[1])
	require.ErrorIs(t, err, service.ErrRedeemBatchAlreadyClaimed)
	require.Equal(t, service.StatusUnused, f.get(codes[1]).Status, "the refused code stays redeemable")
	require.InDelta(t, start+5, f.balance(alice), 1e-9, "one benefit only")
	require.Zero(t, f.cache.increments.Load(), "a batch refusal is not a failed attempt")

	_, err = f.svc.Redeem(f.ctx, bob, codes[1])
	require.NoError(t, err, "another user redeems the same batch")

	// Another batch, and codes without the limit, are not affected.
	other := uuid.NewString()
	_, err = f.svc.Redeem(f.ctx, alice, f.codes(&other, true, 1)[0])
	require.NoError(t, err)
	plain := f.codes(nil, false, 2)
	_, err = f.svc.Redeem(f.ctx, alice, plain[0])
	require.NoError(t, err)
	_, err = f.svc.Redeem(f.ctx, alice, plain[1])
	require.NoError(t, err)

	// An expired claim still counts, and expiring keeps the user.
	require.NoError(t, f.repo.SetStatus(f.ctx, f.get(codes[0]).ID, service.StatusExpired))
	expired := f.get(codes[0])
	require.Equal(t, service.StatusExpired, expired.Status)
	require.NotNil(t, expired.UsedBy)
	require.Equal(t, alice, *expired.UsedBy)
	_, err = f.svc.Redeem(f.ctx, alice, codes[2])
	require.ErrorIs(t, err, service.ErrRedeemBatchAlreadyClaimed)
}

// Two different codes of one batch, same user, past the pre-check: the claim
// index lets only the first commit through and maps the second to the
// batch error; the losing code stays unused.
func TestRedeemBatchClaim_ConcurrentUseBlockedByIndex(t *testing.T) {
	f := newBatchClaimFixture(t)
	batch := uuid.NewString()
	codes := f.codes(&batch, true, 2)
	alice := f.user("alice")
	first, second := f.get(codes[0]), f.get(codes[1])

	tx1, err := integrationEntClient.Tx(f.ctx)
	require.NoError(t, err)
	defer func() { _ = tx1.Rollback() }()
	require.NoError(t, f.repo.Use(dbent.NewTxContext(f.ctx, tx1), first.ID, alice))

	var wg sync.WaitGroup
	var secondErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		tx2, err := integrationEntClient.Tx(f.ctx)
		if err != nil {
			secondErr = err
			return
		}
		defer func() { _ = tx2.Rollback() }()
		secondErr = f.repo.Use(dbent.NewTxContext(f.ctx, tx2), second.ID, alice)
		if secondErr == nil {
			secondErr = tx2.Commit()
		}
	}()
	time.Sleep(300 * time.Millisecond) // tx2 waits on the index entry of tx1
	require.NoError(t, tx1.Commit())
	wg.Wait()

	require.ErrorIs(t, secondErr, service.ErrRedeemBatchAlreadyClaimed)
	require.Equal(t, service.StatusUsed, f.get(codes[0]).Status)
	require.Equal(t, service.StatusUnused, f.get(codes[1]).Status)
}

// Concurrent full redeems of two codes of one batch: exactly one benefit.
func TestRedeemBatchClaim_ConcurrentRedeemOneBenefit(t *testing.T) {
	f := newBatchClaimFixture(t)
	batch := uuid.NewString()
	codes := f.codes(&batch, true, 4)
	alice := f.user("alice")
	start := f.balance(alice)

	var wg sync.WaitGroup
	var ok, claimed atomic.Int64
	for _, c := range codes {
		wg.Add(1)
		go func(code string) {
			defer wg.Done()
			_, err := f.svc.Redeem(f.ctx, alice, code)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, service.ErrRedeemBatchAlreadyClaimed):
				claimed.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}(c)
	}
	wg.Wait()
	require.EqualValues(t, 1, ok.Load())
	require.EqualValues(t, len(codes)-1, claimed.Load())
	require.InDelta(t, start+5, f.balance(alice), 1e-9)
	n, err := integrationEntClient.RedeemCode.Query().Where(redeemcode.BatchIDEQ(batch), redeemcode.StatusEQ(service.StatusUnused)).Count(f.ctx)
	require.NoError(t, err)
	require.Equal(t, len(codes)-1, n)
}

func TestRedeemBatchClaim_DeleteKeepsClaim(t *testing.T) {
	f := newBatchClaimFixture(t)
	batch := uuid.NewString()
	codes := f.codes(&batch, true, 2)
	plain := f.codes(nil, false, 1)
	alice := f.user("alice")
	_, err := f.svc.Redeem(f.ctx, alice, codes[0])
	require.NoError(t, err)
	_, err = f.svc.Redeem(f.ctx, alice, plain[0])
	require.NoError(t, err)

	claimedID := f.get(codes[0]).ID
	require.ErrorIs(t, f.repo.Delete(f.ctx, claimedID), service.ErrRedeemCodeClaimImmutable)
	f.get(codes[0]) // still there

	require.NoError(t, f.repo.Delete(f.ctx, f.get(codes[1]).ID), "an unused limited code can be deleted")
	require.NoError(t, f.repo.Delete(f.ctx, f.get(plain[0]).ID), "used codes without the limit keep the old behaviour")
	require.NoError(t, f.repo.Delete(f.ctx, 1<<60), "a missing code is a no-op")
}

func TestRedeemBatchClaim_SearchByBatchAndCheck(t *testing.T) {
	f := newBatchClaimFixture(t)
	batch := uuid.NewString()
	f.codes(&batch, true, 2)
	f.codes(nil, false, 1)

	list, page, err := f.repo.ListWithFilters(f.ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", batch)
	require.NoError(t, err)
	require.EqualValues(t, 2, page.Total)
	for _, c := range list {
		require.NotNil(t, c.BatchID)
		require.Equal(t, batch, *c.BatchID)
		require.True(t, c.OnePerUser)
	}

	err = f.repo.Create(f.ctx, &service.RedeemCode{
		Code: fmt.Sprintf("BC%sNOB", f.stamp), Type: service.RedeemTypeBalance, Value: 1,
		Status: service.StatusUnused, OnePerUser: true,
	})
	require.Error(t, err, "one_per_user needs a batch (CHECK)")
}
