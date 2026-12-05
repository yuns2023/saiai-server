//go:build integration

package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ---- fixture: committed rows, hard-deleted in t.Cleanup ----

const (
	payoutTestEVMAddress = "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"
	payoutTestPayer      = "0x00000000000000000000000000000000000000a1"
)

// payoutTestTxHash + two hex digits is a 0x + 64 hex tx hash.
var payoutTestTxHash = "0x" + strings.Repeat("0", 62)

// payoutTestKeyVersions are retired payer keys inserted by the tests (no
// active key, so the one-active-key index is never touched).
var payoutTestKeyVersion = 900001

// newPayoutFixture registers its cleanup after the market fixture's, so it
// runs first: payout rows reference ledger entries. The daily quota of the
// test requests that still hold it is released.
func newPayoutFixture(t *testing.T) *mktFixture {
	t.Helper()
	f := newMktFixture(t)
	t.Cleanup(func() {
		bg := context.Background()
		users := pq.Array(f.users)
		tx, err := integrationDB.BeginTx(bg, nil)
		if err != nil {
			return
		}
		defer func() { _ = tx.Rollback() }()
		_, _ = tx.ExecContext(bg, "SET LOCAL session_replication_role = replica")
		_, _ = tx.ExecContext(bg, `
			UPDATE owner_payout_daily_quota q SET committed_cents = q.committed_cents - s.cents
			FROM (SELECT COALESCE(claimed_quota_day, quota_day) AS day, SUM(amount_cents) AS cents FROM owner_payout_requests
				WHERE owner_user_id = ANY($1) AND quota_state <> 'released' GROUP BY 1) s
			WHERE q.day = s.day`, users)
		_, _ = tx.ExecContext(bg, `DELETE FROM owner_payout_attempts WHERE intent_id IN (SELECT i.id FROM owner_payout_intents i
			JOIN owner_payout_requests r ON r.id = i.request_id WHERE r.owner_user_id = ANY($1))`, users)
		_, _ = tx.ExecContext(bg, `DELETE FROM owner_payout_intents WHERE request_id IN (SELECT id FROM owner_payout_requests WHERE owner_user_id = ANY($1))`, users)
		_, _ = tx.ExecContext(bg, `DELETE FROM owner_payout_requests WHERE owner_user_id = ANY($1)`, users)
		_, _ = tx.ExecContext(bg, `DELETE FROM owner_payout_destinations WHERE user_id = ANY($1)`, users)
		_ = tx.Commit()
	})
	return f
}

func newPayoutRepo() *ownerPayoutRepository {
	return &ownerPayoutRepository{db: integrationDB}
}

// payoutDefaults: min 10, max 200 and a cap far above anything the tests
// reserve.
func payoutDefaults(t *testing.T) {
	t.Helper()
	setMarketSetting(t, service.SettingKeyOwnerPayoutMinUSD, "10")
	setMarketSetting(t, service.SettingKeyOwnerPayoutMaxUSD, "200")
	setMarketSetting(t, service.SettingKeyOwnerPayoutDailyCapUSD, "100000")
	setMarketSetting(t, service.SettingKeyMarketMinConvertUSD, "1")
}

// payoutOwner: an owner with `available` matured earnings (accrues) and a
// usable Arbitrum USDC destination.
func payoutOwner(t *testing.T, f *mktFixture, available ...string) mktSale {
	t.Helper()
	s := basicSale(f, 100)
	for _, a := range available {
		seedAccrue(t, s, a, time.Now().Add(-time.Hour))
	}
	payoutDestination(t, s.owner, service.OwnerPayoutNetworkArbitrum, "USDC", payoutTestEVMAddress, nil, true)
	return s
}

// payoutDestination stores a version through the repository; usable
// back-dates it past the 24 h cooldown (triggers off, CHECKs still on).
func payoutDestination(t *testing.T, user int64, network, asset, address string, tokenAccount *string, usable bool) *service.OwnerPayoutDestination {
	t.Helper()
	ctx := context.Background()
	d, _, err := newPayoutRepo().SetDestination(ctx, service.OwnerPayoutDestinationInput{UserID: user, Network: network, Asset: asset,
		Address: address, TokenAccount: tokenAccount})
	require.NoError(t, err)
	require.Equal(t, d.CreatedAt.Add(24*time.Hour), d.UsableAt)
	if usable {
		withTriggersOff(t, `UPDATE owner_payout_destinations SET created_at = created_at - INTERVAL '25 hours',
			usable_at = usable_at - INTERVAL '25 hours' WHERE id = $1`, d.ID)
	}
	return d
}

func withTriggersOff(t *testing.T, query string, args ...any) {
	t.Helper()
	ctx := context.Background()
	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, "SET LOCAL session_replication_role = replica")
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, query, args...)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
}

func payoutInput(owner int64, amount string) service.OwnerPayoutCreateInput {
	a, err := service.ParseOwnerPayoutAmount(amount)
	if err != nil {
		panic(err)
	}
	return service.OwnerPayoutCreateInput{OwnerUserID: owner, RequestID: uuid.NewString(), Network: service.OwnerPayoutNetworkArbitrum,
		Asset: "USDC", Amount: a}
}

func payoutBalances(t *testing.T, owner int64) *service.OwnerEarningBalances {
	t.Helper()
	b, err := newEarningRepo().Balances(context.Background(), owner)
	require.NoError(t, err)
	return b
}

func todayQuota(t *testing.T) int64 {
	t.Helper()
	var c sql.NullInt64
	err := integrationDB.QueryRowContext(context.Background(),
		`SELECT committed_cents FROM owner_payout_daily_quota WHERE day = (clock_timestamp() AT TIME ZONE 'UTC')::date`).Scan(&c)
	if errors.Is(err, sql.ErrNoRows) {
		return 0
	}
	require.NoError(t, err)
	return c.Int64
}

// payerKey makes the network claimable: an active payer key, an unpaused
// chain state row (state_version 0) and, on Arbitrum, a sender with nonces
// 0..99 allocated. Everything is removed in t.Cleanup.
func payerKey(t *testing.T, network, publicKey string) int {
	t.Helper()
	ctx := context.Background()
	v := payoutTestKeyVersion
	payoutTestKeyVersion++
	_, err := integrationDB.ExecContext(ctx, `INSERT INTO owner_payout_payer_keys (network, key_version, public_key) VALUES ($1, $2, $3)`, network, v, publicKey)
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, `INSERT INTO owner_payout_chain_state (network, signing_paused) VALUES ($1, FALSE)
		ON CONFLICT (network) DO UPDATE SET signing_paused = FALSE, frozen_at = NULL, state_version = 0`, network)
	require.NoError(t, err)
	if network == service.OwnerPayoutNetworkArbitrum {
		_, err = integrationDB.ExecContext(ctx, `INSERT INTO owner_payout_evm_senders (chain_id, sender, next_nonce) VALUES (42161, $1, 100)
			ON CONFLICT (chain_id, sender) DO UPDATE SET next_nonce = 100, frozen_at = NULL`, publicKey)
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = integrationDB.ExecContext(bg, `DELETE FROM owner_payout_evm_senders WHERE sender = $1`, publicKey)
		_, _ = integrationDB.ExecContext(bg, `DELETE FROM owner_payout_chain_state WHERE network = $1`, network)
		withTriggersOff(t, `DELETE FROM owner_payout_payer_keys WHERE network = $1 AND key_version = $2`, network, v)
	})
	return v
}

// claimSQL simulates the payer's claim: a conditional update of a queued
// request (claim and intent versions + 1, payer bound, quota claimed).
const claimSQL = `UPDATE owner_payout_requests SET status = 'reserved', claim_version = claim_version + 1,
	intent_version = intent_version + 1, payer_address = $2, key_version = $3, reserved_at = clock_timestamp(),
	quota_state = 'claimed', claimed_quota_day = quota_day
	WHERE id = $1 AND status = 'queued'`

func requirePQCodeOf(t *testing.T, err error, code string, msg ...any) {
	t.Helper()
	require.Error(t, err, msg...)
	var pqErr *pq.Error
	require.True(t, errors.As(err, &pqErr), "want a pq error, got %v", err)
	require.Equal(t, code, string(pqErr.Code), append([]any{pqErr.Message}, msg...)...)
}

// ---- create / idempotency / cancel ----

func TestOwnerPayoutCreateIdempotencyAndCancel(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	s := payoutOwner(t, f, "30", "20")
	seedAccrue(t, s, "7", time.Now().Add(time.Hour)) // frozen: never paid out
	repo := newPayoutRepo()
	quota0 := todayQuota(t)

	in := payoutInput(s.owner, "20")
	rec, err := repo.CreatePayoutRequest(ctx, in)
	require.NoError(t, err)
	require.False(t, rec.Replayed)
	require.Equal(t, service.OwnerPayoutStatusQueued, rec.Status)
	require.Equal(t, int64(2000), rec.AmountCents)
	require.Equal(t, int64(20000000), rec.AmountUnits)
	require.Equal(t, "20.00", rec.AmountText)
	require.Equal(t, payoutTestEVMAddress, rec.Address)
	require.Equal(t, "0xaf88d065e77c8cc2239327c5edb3a432268e5831", rec.AssetContract)
	require.Equal(t, "2000", rec.RequestedAmount)
	require.Equal(t, time.Now().UTC().Format(time.DateOnly), rec.QuotaDay)
	require.Equal(t, quota0+2000, todayQuota(t))
	b := payoutBalances(t, s.owner)
	require.True(t, b.Available.Equal(dec(t, "30")), b.Available.String())
	require.True(t, b.Frozen.Equal(dec(t, "7")))
	require.True(t, b.PayoutNet.Equal(dec(t, "20")))

	// Replay: the original, even after the balance and settings changed.
	setMarketSetting(t, service.SettingKeyOwnerPayoutMinUSD, "100")
	again, err := repo.CreatePayoutRequest(ctx, in)
	require.NoError(t, err)
	require.True(t, again.Replayed)
	require.Equal(t, rec.ID, again.ID)
	setMarketSetting(t, service.SettingKeyOwnerPayoutMinUSD, "10")
	// Same key, other payload: conflict.
	for _, mutate := range []func(*service.OwnerPayoutCreateInput){
		func(i *service.OwnerPayoutCreateInput) { i.Amount = service.OwnerPayoutAmount{Cents: 2001} },
		func(i *service.OwnerPayoutCreateInput) { i.Amount = service.OwnerPayoutAmount{All: true} },
		func(i *service.OwnerPayoutCreateInput) { i.Asset = "USDT" },
		func(i *service.OwnerPayoutCreateInput) { i.Network = service.OwnerPayoutNetworkSolana },
	} {
		other := in
		mutate(&other)
		_, err := repo.CreatePayoutRequest(ctx, other)
		require.ErrorIs(t, err, service.ErrOwnerPayoutConflict)
	}
	// One open request per owner.
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "10"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutOpenRequest)

	// Cancel: refund + quota release; a repeat returns it.
	cancelled, err := repo.CancelPayoutRequest(ctx, s.owner, rec.ID)
	require.NoError(t, err)
	require.False(t, cancelled.Replayed)
	require.Equal(t, service.OwnerPayoutStatusCancelled, cancelled.Status)
	require.NotNil(t, cancelled.RefundEntryID)
	require.NotNil(t, cancelled.CancelledAt)
	require.Equal(t, "released", cancelled.QuotaState)
	require.Equal(t, quota0, todayQuota(t))
	b = payoutBalances(t, s.owner)
	require.True(t, b.Available.Equal(dec(t, "50")), b.Available.String())
	require.True(t, b.PayoutNet.IsZero())
	repeat, err := repo.CancelPayoutRequest(ctx, s.owner, rec.ID)
	require.NoError(t, err)
	require.True(t, repeat.Replayed)
	_, err = repo.CancelPayoutRequest(ctx, s.owner+1_000_000, rec.ID)
	require.ErrorIs(t, err, service.ErrOwnerPayoutNotFound, "another owner's request is not found")
	// The replay of the cancelled request's key still returns it.
	again, err = repo.CreatePayoutRequest(ctx, in)
	require.NoError(t, err)
	require.True(t, again.Replayed)
	require.Equal(t, service.OwnerPayoutStatusCancelled, again.Status)

	// Withdraw all floors the available sum to cents, then checks min/max.
	seedAccrue(t, s, "0.009", time.Now().Add(-time.Hour)) // available 50.009
	setMarketSetting(t, service.SettingKeyOwnerPayoutMaxUSD, "50")
	all, err := repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "all"))
	require.NoError(t, err)
	require.Equal(t, int64(5000), all.AmountCents)
	require.Equal(t, "all", all.RequestedAmount)
	b = payoutBalances(t, s.owner)
	require.True(t, b.Available.Equal(dec(t, "0.009")), b.Available.String())
	_, err = repo.CancelPayoutRequest(ctx, s.owner, all.ID)
	require.NoError(t, err)
	setMarketSetting(t, service.SettingKeyOwnerPayoutMaxUSD, "50.00")
	seedAccrue(t, s, "1", time.Now().Add(-time.Hour)) // 51.009 floors to 51.00 > max
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "all"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutAboveMaximum)
	setMarketSetting(t, service.SettingKeyOwnerPayoutMaxUSD, "200")

	// Minimum, maximum and available.
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "9.99"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutBelowMinimum)
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "200.01"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutAboveMaximum)
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "51.01"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutInsufficient)

	// Withdraw all of $9.999 floors to $9.99: below the minimum, never
	// rounded up.
	small := payoutOwner(t, f, "9.999")
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(small.owner, "all"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutBelowMinimum)

	// Destination: none, cooling, revoked; owner disabled.
	noDest := basicSale(f, 100)
	seedAccrue(t, noDest, "20", time.Now().Add(-time.Hour))
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(noDest.owner, "10"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutNoDestination)
	payoutDestination(t, noDest.owner, service.OwnerPayoutNetworkArbitrum, "USDC", payoutTestEVMAddress, nil, false)
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(noDest.owner, "10"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutCooling)
	_, err = repo.RevokeDestination(ctx, noDest.owner, service.OwnerPayoutNetworkArbitrum, "USDC")
	require.NoError(t, err)
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(noDest.owner, "10"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutNoDestination)
	_, err = repo.RevokeDestination(ctx, noDest.owner, service.OwnerPayoutNetworkArbitrum, "USDC")
	require.ErrorIs(t, err, service.ErrOwnerPayoutNoDestination)
	_, err = integrationDB.ExecContext(ctx, "UPDATE users SET status = 'disabled' WHERE id = $1", s.owner)
	require.NoError(t, err)
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "10"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutOwnerDisabled)
}

// Re-adding or replacing an address is a new version with a new cooldown;
// only one version per (user, network, asset) is current.
func TestOwnerPayoutDestinationVersions(t *testing.T) {
	ctx := context.Background()
	f := newPayoutFixture(t)
	owner := f.user(0)
	repo := newPayoutRepo()
	first := payoutDestination(t, owner, service.OwnerPayoutNetworkArbitrum, "USDC", payoutTestEVMAddress, nil, true)
	second, previous, err := repo.SetDestination(ctx, service.OwnerPayoutDestinationInput{UserID: owner, Network: service.OwnerPayoutNetworkArbitrum,
		Asset: "USDC", Address: payoutTestEVMAddress})
	require.NoError(t, err)
	require.NotNil(t, previous)
	require.Equal(t, first.ID, previous.ID)
	require.NotNil(t, previous.RevokedAt)
	require.NotEqual(t, first.ID, second.ID)
	require.True(t, second.UsableAt.After(time.Now().Add(23*time.Hour)), "same address again: new cooldown")
	wallet := "4Nd1mBQtrMJVYVfKf2PJy9NZUZdTAsp7D4xWLs4gDB4T"
	ata, err := chain.SolanaATA(wallet, "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", chain.SolanaTokenProgram)
	require.NoError(t, err)
	payoutDestination(t, owner, service.OwnerPayoutNetworkSolana, "USDC", wallet, &ata, false)
	cur, _, err := repo.CurrentDestinations(ctx, owner)
	require.NoError(t, err)
	require.Len(t, cur, 2)
	all, err := repo.ListDestinationVersions(ctx, service.OwnerPayoutDestinationQuery{OwnerUserID: owner, Limit: 10})
	require.NoError(t, err)
	require.Len(t, all, 3)

	step := func(query string, args ...any) error {
		tx, err := integrationDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.ExecContext(ctx, query, args...)
		return err
	}
	require.Error(t, step(`UPDATE owner_payout_destinations SET address = '0x0000000000000000000000000000000000000001' WHERE id = $1`, second.ID))
	require.Error(t, step(`UPDATE owner_payout_destinations SET usable_at = clock_timestamp() WHERE id = $1`, second.ID))
	require.Error(t, step(`UPDATE owner_payout_destinations SET revoked_at = clock_timestamp() WHERE id = $1`, first.ID), "revoked once")
	require.Error(t, step(`DELETE FROM owner_payout_destinations WHERE id = $1`, second.ID))
	require.Error(t, step(`INSERT INTO owner_payout_destinations (user_id, network, asset, address, created_at, usable_at, revoked_at)
		VALUES ($1, 'arbitrum-one', 'USDT', $2, NOW(), NOW(), NOW())`, owner, payoutTestEVMAddress))
	requirePQCodeOf(t, step(`INSERT INTO owner_payout_destinations (user_id, network, asset, address, created_at, usable_at)
		VALUES ($1, 'arbitrum-one', 'USDC', $2, NOW(), NOW())`, owner, payoutTestEVMAddress), "23505", "one current version")
	requirePQCodeOf(t, step(`INSERT INTO owner_payout_destinations (user_id, network, asset, address, created_at, usable_at)
		VALUES ($1, 'solana-mainnet', 'USDT', $2, NOW(), NOW())`, owner, wallet), "23514", "Solana needs its token account")
	// A client-supplied cooldown is ignored: the trigger stamps both times.
	var created, usable time.Time
	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO owner_payout_destinations (user_id, network, asset, address, created_at, usable_at)
		VALUES ($1, 'arbitrum-one', 'USDT', $2, NOW() - INTERVAL '10 days', NOW() - INTERVAL '9 days') RETURNING created_at, usable_at`,
		owner, payoutTestEVMAddress).Scan(&created, &usable))
	require.NoError(t, tx.Rollback())
	require.WithinDuration(t, time.Now(), created, time.Minute)
	require.Equal(t, created.Add(24*time.Hour), usable)
}

// ---- concurrency ----

// The same $20 cannot be both converted and paid out.
func TestOwnerPayoutCreateVsConvert(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	for i := 0; i < 5; i++ {
		s := payoutOwner(t, f, "20")
		_, err := integrationDB.ExecContext(ctx, "INSERT INTO owner_earning_wallets (user_id) VALUES ($1) ON CONFLICT DO NOTHING", s.owner)
		require.NoError(t, err)
		errs := runConcurrently(2, func(i int) error {
			if i == 0 {
				_, err := newEarningRepo().Convert(ctx, service.OwnerEarningConvertInput{OwnerUserID: s.owner, Amount: dec(t, "20"), RequestID: uuid.NewString()})
				return err
			}
			_, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "20"))
			return err
		})
		wins := 0
		for j, err := range errs {
			switch {
			case err == nil:
				wins++
			case j == 0:
				require.ErrorIs(t, err, service.ErrOwnerEarningInsufficient)
			default:
				require.ErrorIs(t, err, service.ErrOwnerPayoutInsufficient)
			}
		}
		require.Equal(t, 1, wins)
		b := payoutBalances(t, s.owner)
		require.True(t, b.Available.IsZero(), b.Available.String())
		require.True(t, b.Converted.Add(b.PayoutNet).Equal(dec(t, "20")))
	}
}

// A create waiting for the wallet behind a reverse that holds it past the
// accrue's maturity sees the reverse once it gets the lock.
func TestOwnerPayoutCreateWaitingBehindReverseAcrossMaturity(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	s := payoutOwner(t, f)
	at := time.Now().Add(1200 * time.Millisecond)
	seedAccrue(t, s, "30", at)
	_, err := integrationDB.ExecContext(ctx, "INSERT INTO owner_earning_wallets (user_id) VALUES ($1) ON CONFLICT DO NOTHING", s.owner)
	require.NoError(t, err)

	reached, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	reverseBeforeCommit = func() {
		close(reached)
		<-release
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		releaseFn()
		wg.Wait()
		reverseBeforeCommit = nil
	})
	reverseErr := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		res, err := newEarningRepo().Reverse(ctx, service.OwnerEarningReverseInput{OwnerUserID: &s.owner, AsOf: time.Now()})
		if err == nil && res.ReversedCount != 1 {
			err = fmt.Errorf("reversed %d", res.ReversedCount)
		}
		reverseErr <- err
	}()
	select {
	case <-reached:
	case err := <-reverseErr:
		t.Fatalf("reverse returned before its commit hook: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("reverse did not reach its commit hook")
	}
	createErr := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "30"))
		createErr <- err
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := integrationDB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND query LIKE '%owner_earning_wallets%FOR UPDATE%')`).Scan(&waiting)
		return err == nil && waiting
	}, 10*time.Second, 20*time.Millisecond, "create waits for the wallet")
	time.Sleep(time.Until(at) + 200*time.Millisecond)
	releaseFn()
	require.NoError(t, <-reverseErr)
	require.ErrorIs(t, <-createErr, service.ErrOwnerPayoutInsufficient)
	b := payoutBalances(t, s.owner)
	require.True(t, b.PayoutNet.IsZero())
	require.True(t, b.Reversed.Equal(dec(t, "30")))
	var n int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM owner_payout_requests WHERE owner_user_id = $1", s.owner).Scan(&n))
	require.Zero(t, n)
}

// Two owners racing for the last room of the site-wide daily cap: exactly
// one gets it; a cancellation gives the room back.
func TestOwnerPayoutDailyCapAcrossOwners(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	a := payoutOwner(t, f, "50")
	b := payoutOwner(t, f, "50")
	used := todayQuota(t)
	setMarketSetting(t, service.SettingKeyOwnerPayoutDailyCapUSD, service.OwnerPayoutCentsDecimal(used+3000).StringFixed(2))
	owners := []int64{a.owner, b.owner}
	results := make([]*service.OwnerPayoutRequest, 2)
	errs := runConcurrently(2, func(i int) error {
		rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(owners[i], "20"))
		results[i] = rec
		return err
	})
	winner := -1
	for i, err := range errs {
		if err == nil {
			require.Equal(t, -1, winner, "only one fits")
			winner = i
			continue
		}
		require.ErrorIs(t, err, service.ErrOwnerPayoutDailyCap)
	}
	require.NotEqual(t, -1, winner)
	require.Equal(t, used+2000, todayQuota(t))
	loser := owners[1-winner]
	_, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(loser, "10"))
	require.NoError(t, err, "the remaining $10 still fits")
	_, err = newPayoutRepo().CancelPayoutRequest(ctx, owners[winner], results[winner].ID)
	require.NoError(t, err)
	require.Equal(t, used+1000, todayQuota(t))
}

// Cancel and the payer's claim race on a queued request: exactly one wins.
func TestOwnerPayoutCancelVsClaim(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, payoutTestPayer)
	for i := 0; i < 6; i++ {
		s := payoutOwner(t, f, "20")
		rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "20"))
		require.NoError(t, err)
		var claimed int64
		errs := runConcurrently(2, func(j int) error {
			if j == 0 {
				_, err := newPayoutRepo().CancelPayoutRequest(ctx, s.owner, rec.ID)
				return err
			}
			res, err := integrationDB.ExecContext(ctx, claimSQL, rec.ID, payoutTestPayer, key)
			if err != nil {
				return err
			}
			claimed, err = res.RowsAffected()
			return err
		})
		require.NoError(t, errs[1])
		var status string
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT status FROM owner_payout_requests WHERE id = $1", rec.ID).Scan(&status))
		b := payoutBalances(t, s.owner)
		if errs[0] == nil {
			require.Zero(t, claimed, "cancel won: the claim updated nothing")
			require.Equal(t, service.OwnerPayoutStatusCancelled, status)
			require.True(t, b.Available.Equal(dec(t, "20")))
		} else {
			require.ErrorIs(t, errs[0], service.ErrOwnerPayoutNotCancellable)
			require.Equal(t, int64(1), claimed)
			require.Equal(t, service.OwnerPayoutStatusReserved, status)
			require.True(t, b.Available.IsZero(), "no refund for a claimed request")
			var refunds int
			require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM owner_earning_entries WHERE owner_user_id = $1 AND kind = 'payout_refund'", s.owner).Scan(&refunds))
			require.Zero(t, refunds)
			// Void the claim before signing: queued again, cancellable; the
			// quota is released on the claimed day.
			_, err := integrationDB.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, rec.ID)
			require.NoError(t, err)
			quota := todayQuota(t)
			_, err = newPayoutRepo().CancelPayoutRequest(ctx, s.owner, rec.ID)
			require.NoError(t, err)
			require.Equal(t, quota-2000, todayQuota(t))
		}
	}

	// Deterministic order: the claim holds the row when the cancel starts.
	s := payoutOwner(t, f, "20")
	rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "20"))
	require.NoError(t, err)
	claim, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = claim.Rollback() }()
	res, err := claim.ExecContext(ctx, claimSQL, rec.ID, payoutTestPayer, key)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	cancelErr := make(chan error, 1)
	go func() {
		_, err := newPayoutRepo().CancelPayoutRequest(ctx, s.owner, rec.ID)
		cancelErr <- err
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := integrationDB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND query LIKE '%UPDATE owner_payout_requests%cancelled%')`).Scan(&waiting)
		return err == nil && waiting
	}, 10*time.Second, 20*time.Millisecond, "cancel waits for the claimed row")
	require.NoError(t, claim.Commit())
	require.ErrorIs(t, <-cancelErr, service.ErrOwnerPayoutNotCancellable)
	require.True(t, payoutBalances(t, s.owner).Available.IsZero())
}

// ---- ledger guards and the state machine ----

func TestOwnerPayoutLedgerGuards(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	s := payoutOwner(t, f, "50")
	other := payoutOwner(t, f, "50")
	repo := newPayoutRepo()
	rec, err := repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "20"))
	require.NoError(t, err)
	var accrueID int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT id FROM owner_earning_entries WHERE owner_user_id = $1 AND kind = 'accrue' LIMIT 1", s.owner).Scan(&accrueID))

	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	step := func(name, query string, args ...any) error {
		_, err := tx.ExecContext(ctx, "SAVEPOINT s")
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, query, args...)
		if err == nil {
			// Deferred link checks fire here instead of at commit.
			_, err = tx.ExecContext(ctx, "SET CONSTRAINTS owner_earning_entries_payout_link IMMEDIATE")
			if _, derr := tx.ExecContext(ctx, "SET CONSTRAINTS owner_earning_entries_payout_link DEFERRED"); derr != nil && err == nil {
				err = derr
			}
		}
		if err != nil {
			_, rbErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT s")
			require.NoError(t, rbErr, name)
		} else {
			_, relErr := tx.ExecContext(ctx, "RELEASE SAVEPOINT s")
			require.NoError(t, relErr, name)
		}
		return err
	}
	refund := `INSERT INTO owner_earning_entries (owner_user_id, kind, amount, reverses_entry_id) VALUES ($1, 'payout_refund', $2::numeric, $3)`

	requirePQCodeOf(t, step("payout without request", `INSERT INTO owner_earning_entries (owner_user_id, kind, amount) VALUES ($1, 'payout', -5)`, s.owner), "23514")
	requirePQCodeOf(t, step("positive payout", `INSERT INTO owner_earning_entries (owner_user_id, kind, amount) VALUES ($1, 'payout', 5)`, s.owner), "23514")
	requirePQCodeOf(t, step("payout 3 decimals", `INSERT INTO owner_earning_entries (owner_user_id, kind, amount) VALUES ($1, 'payout', -5.001)`, s.owner), "23514")
	requirePQCodeOf(t, step("payout with available_at", `INSERT INTO owner_earning_entries (owner_user_id, kind, amount, available_at) VALUES ($1, 'payout', -5, NOW())`, s.owner), "23514")
	requirePQCodeOf(t, step("refund other owner", refund, other.owner, "20", rec.PayoutEntryID), "23514")
	requirePQCodeOf(t, step("refund wrong amount", refund, s.owner, "19.99", rec.PayoutEntryID), "23514")
	requirePQCodeOf(t, step("refund negative", refund, s.owner, "-20", rec.PayoutEntryID), "23514")
	requirePQCodeOf(t, step("refund of an accrue", refund, s.owner, "50", accrueID), "23514")
	requirePQCodeOf(t, step("refund without cancelling the request", refund, s.owner, "20", rec.PayoutEntryID), "23514")
	requirePQCodeOf(t, step("reverse of a payout", `INSERT INTO owner_earning_entries (owner_user_id, kind, amount, reverses_entry_id, available_at)
		VALUES ($1, 'reverse', -20, $2, NOW())`, s.owner, rec.PayoutEntryID), "23514")
	requirePQCodeOf(t, step("request: change amount", `UPDATE owner_payout_requests SET amount_cents = 1, amount_units = 10000, amount = 0.01 WHERE id = $1`, rec.ID), "23001")
	requirePQCodeOf(t, step("request: change address", `UPDATE owner_payout_requests SET address = '0x0000000000000000000000000000000000000001' WHERE id = $1`, rec.ID), "23001")
	requirePQCodeOf(t, step("request: queued to paid", `UPDATE owner_payout_requests SET status = 'paid', final_tx_id = 'x', final_evidence = '{}', paid_at = NOW(), quota_state = 'claimed', claimed_quota_day = quota_day WHERE id = $1`, rec.ID), "23514")
	requirePQCodeOf(t, step("request: queued to refunded", `UPDATE owner_payout_requests SET status = 'refunded', refunded_at = NOW() WHERE id = $1`, rec.ID), "23514")
	requirePQCodeOf(t, step("request: delete", `DELETE FROM owner_payout_requests WHERE id = $1`, rec.ID), "23001")
	requirePQCodeOf(t, step("request: forged created_at", `INSERT INTO owner_payout_requests (owner_user_id, request_id, requested_amount, destination_id,
		network, asset, asset_contract, address, amount_cents, amount_units, amount, quota_day, payout_entry_id, created_at, updated_at)
		SELECT owner_user_id, $2, requested_amount, destination_id, network, asset, asset_contract, address, amount_cents, amount_units, amount,
			(NOW() - INTERVAL '3 days')::date, payout_entry_id, NOW() - INTERVAL '3 days', NOW() FROM owner_payout_requests WHERE id = $1`, rec.ID, uuid.NewString()), "23514")
	require.NoError(t, tx.Rollback())

	// Cancel through the repository, then: a second refund is a duplicate;
	// the cancelled request is frozen.
	_, err = repo.CancelPayoutRequest(ctx, s.owner, rec.ID)
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, refund, s.owner, "20", rec.PayoutEntryID)
	requirePQCodeOf(t, err, "23505", "one refund per payout")
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_requests SET status_reason = 'x' WHERE id = $1`, rec.ID)
	requirePQCodeOf(t, err, "23001", "final requests are frozen")
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_earning_entries SET amount = -1 WHERE id = $1`, rec.PayoutEntryID)
	require.Error(t, err, "entries stay insert-only")

	// A request whose destination is still cooling cannot be inserted even
	// with a correct payout entry.
	cooling := payoutOwner(t, f, "50")
	coolDest := payoutDestination(t, cooling.owner, service.OwnerPayoutNetworkArbitrum, "USDT", payoutTestEVMAddress, nil, false)
	tx, err = integrationDB.BeginTx(ctx, walletTxOptions)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	var entryID int64
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO owner_earning_entries (owner_user_id, kind, amount) VALUES ($1, 'payout', -10) RETURNING id`, cooling.owner).Scan(&entryID))
	_, err = tx.ExecContext(ctx, `INSERT INTO owner_payout_requests (owner_user_id, request_id, requested_amount, destination_id, network, asset,
		asset_contract, address, amount_cents, amount_units, amount, quota_day, payout_entry_id, created_at, updated_at)
		VALUES ($1, $2, '1000', $3, 'arbitrum-one', 'USDT', '0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9', $4, 1000, 10000000, 10,
			(clock_timestamp() AT TIME ZONE 'UTC')::date, $5, clock_timestamp(), clock_timestamp())`,
		cooling.owner, uuid.NewString(), coolDest.ID, payoutTestEVMAddress, entryID)
	requirePQCodeOf(t, err, "23514", "cooling destination")
}

// The payer's state machine on the BE-1 schema: claim → intent → signed
// attempt → paid; refunds only when every attempt had no effect; EVM
// nonces belong to one non-voided intent; one active intent per network.
func TestOwnerPayoutIntentsAndAttempts(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, payoutTestPayer)
	repo := newPayoutRepo()
	a := payoutOwner(t, f, "50")
	b := payoutOwner(t, f, "50")
	ra, err := repo.CreatePayoutRequest(ctx, payoutInput(a.owner, "20"))
	require.NoError(t, err)
	rb, err := repo.CreatePayoutRequest(ctx, payoutInput(b.owner, "20"))
	require.NoError(t, err)

	exec := func(query string, args ...any) error {
		_, err := integrationDB.ExecContext(ctx, query, args...)
		return err
	}
	require.NoError(t, exec(`UPDATE owner_payout_chain_state SET signing_paused = TRUE WHERE network = 'arbitrum-one'`))
	requirePQCodeOf(t, exec(claimSQL, ra.ID, payoutTestPayer, key), "23514", "no claim while paused")
	require.NoError(t, exec(`UPDATE owner_payout_chain_state SET signing_paused = FALSE WHERE network = 'arbitrum-one'`))
	requirePQCodeOf(t, exec(claimSQL, ra.ID, payoutTestPayer, key+1), "23514", "not the active payer key")
	require.NoError(t, exec(claimSQL, ra.ID, payoutTestPayer, key))
	requirePQCodeOf(t, exec(claimSQL, rb.ID, payoutTestPayer, key), "23505", "one in-flight request per network")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET claim_version = claim_version + 1 WHERE id = $1`, ra.ID), "23001", "claim identity fixed while reserved")

	intent := `INSERT INTO owner_payout_intents (request_id, network, intent_version, claim_version, sender, key_version, chain_id, evm_nonce,
			chain_state_version)
		VALUES ($1, 'arbitrum-one', $2, $3, $4, $5, 42161, $6, 0) RETURNING id`
	var i1 int64
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, intent, ra.ID, 1, 0, payoutTestPayer, key, 7).Scan(&i1), "23514", "stale claim version")
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, intent, ra.ID, 1, 1, payoutTestPayer, key, 100).Scan(&i1), "23514", "nonce not allocated")
	{
		// The CHECK alone (triggers and FKs off): a NULL chain id must not
		// slip through (it would also escape the nonce unique index).
		tx, err := integrationDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, "SET LOCAL session_replication_role = replica")
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, `INSERT INTO owner_payout_intents (request_id, network, intent_version, claim_version,
			sender, key_version, chain_id, evm_nonce, chain_state_version) VALUES ($1, 'arbitrum-one', 1, 1, $2, $3, NULL, 7, 0)`,
			ra.ID, payoutTestPayer, key)
		requirePQCodeOf(t, err, "23514", "an EVM intent needs its chain id")
		require.NoError(t, tx.Rollback())
	}
	require.NoError(t, integrationDB.QueryRowContext(ctx, intent, ra.ID, 1, 1, payoutTestPayer, key, 7).Scan(&i1))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, ra.ID),
		"23514", "void the intent before returning to queued")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_intents SET state = 'closed' WHERE id = $1`, i1), "23514", "close only with a final request")
	// Void the claim before signing: the nonce is free again.
	require.NoError(t, exec(`UPDATE owner_payout_intents SET state = 'voided' WHERE id = $1`, i1))
	require.NoError(t, exec(`UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, ra.ID))
	require.NoError(t, exec(claimSQL, ra.ID, payoutTestPayer, key))
	var i2 int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, intent, ra.ID, 2, 2, payoutTestPayer, key, 7).Scan(&i2))
	var dup int64
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, intent, ra.ID, 2, 2, payoutTestPayer, key, 8).Scan(&dup), "23514", "one live intent per request")

	attempt := `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx) VALUES ($1, 'arbitrum-one', $2, '\x02f8'::bytea) RETURNING id`
	tx1 := payoutTestTxHash + "01"
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'signed', signed_at = clock_timestamp() WHERE id = $1`, ra.ID), "23514",
		"signed needs a persisted attempt")
	var at1 int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, attempt, i2, tx1).Scan(&at1))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_intents SET state = 'voided' WHERE id = $1`, i2), "23514", "an intent with an attempt is never voided")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, ra.ID),
		"23514", "never back to queued once signed bytes exist")
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, attempt, i2, tx1).Scan(&dup), "23505", "tx id unique per network")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET signed_tx = '\x00'::bytea WHERE id = $1`, at1), "23001", "signed bytes are immutable")
	require.NoError(t, exec(`UPDATE owner_payout_requests SET status = 'signed', signed_at = clock_timestamp() WHERE id = $1`, ra.ID))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET payer_address = '0x00000000000000000000000000000000000000b2' WHERE id = $1`, ra.ID), "23001", "payer fixed once signed")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'queued' WHERE id = $1`, ra.ID), "23514", "signed never goes back to queued")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'refunded', refunded_at = clock_timestamp() WHERE id = $1`, ra.ID), "23514")
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'broadcast', broadcast_count = 1 WHERE id = $1`, at1))

	// Refunded only when every attempt is final without effect (the refund
	// entry goes in the same transaction).
	refundTx := func(id int64, owner int64, entry int64) error {
		tx, err := integrationDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		var refundID int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO owner_earning_entries (owner_user_id, kind, amount, reverses_entry_id)
			VALUES ($1, 'payout_refund', 20, $2) RETURNING id`, owner, entry).Scan(&refundID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'refunded', refund_entry_id = $2, refunded_at = clock_timestamp(),
			quota_state = 'released' WHERE id = $1`, id, refundID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_daily_quota q SET committed_cents = q.committed_cents - r.amount_cents
			FROM owner_payout_requests r WHERE r.id = $1 AND q.day = COALESCE(r.claimed_quota_day, r.quota_day)`, id); err != nil {
			return err
		}
		return tx.Commit()
	}
	requirePQCodeOf(t, refundTx(ra.ID, a.owner, ra.PayoutEntryID), "23514", "a broadcast attempt may have paid")

	// Paid requires a succeeded attempt with the final tx id.
	paid := `UPDATE owner_payout_requests SET status = 'paid', final_tx_id = $2, final_evidence = '{"block":1}', paid_at = clock_timestamp(),
		fee_native_units = 21000, fee_asset = 'ETH' WHERE id = $1`
	requirePQCodeOf(t, exec(paid, ra.ID, tx1), "23514", "attempt not succeeded yet")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = 'succeeded', finalized_at = clock_timestamp(), outcome_evidence = '{"status":1}' WHERE id = $1`, at1),
		"23514", "a landed attempt records its fee")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = 'succeeded', finalized_at = clock_timestamp(), outcome_evidence = 'null', fee_native_units = 1 WHERE id = $1`, at1),
		"23514", "evidence is an object, not JSON null")
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'succeeded', finalized_at = clock_timestamp(), outcome_evidence = '{"status":1}',
		fee_native_units = 21000 WHERE id = $1`, at1))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = 'failed' WHERE id = $1`, at1), "23001", "final outcomes are frozen")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'paid', final_tx_id = $2, final_evidence = '{"block":1}', paid_at = clock_timestamp()
		WHERE id = $1`, ra.ID, tx1), "23514", "paid records the actual fee")
	require.NoError(t, exec(paid, ra.ID, tx1))
	require.NoError(t, exec(`UPDATE owner_payout_intents SET state = 'closed' WHERE id = $1`, i2))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status_reason = 'x' WHERE id = $1`, ra.ID), "23001", "paid is final")

	// The other request: the same nonce is taken by a non-voided intent.
	require.NoError(t, exec(claimSQL, rb.ID, payoutTestPayer, key))
	var i3 int64
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, intent, rb.ID, 1, 1, payoutTestPayer, key, 7).Scan(&i3), "23505", "nonce owned by one intent")
	require.NoError(t, integrationDB.QueryRowContext(ctx, intent, rb.ID, 1, 1, payoutTestPayer, key, 8).Scan(&i3))
	var at3 int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, attempt, i3, payoutTestTxHash+"03").Scan(&at3))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'confirming' WHERE id = $1`, rb.ID), "23514", "reserved goes to signed first")
	require.NoError(t, exec(`UPDATE owner_payout_requests SET status = 'signed', signed_at = clock_timestamp() WHERE id = $1`, rb.ID))
	require.NoError(t, exec(`UPDATE owner_payout_requests SET status = 'confirming', confirming_at = clock_timestamp() WHERE id = $1`, rb.ID))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = 'expired', finalized_at = clock_timestamp(), outcome_evidence = '{}' WHERE id = $1`, at3),
		"23514", "EVM attempts never expire")
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'failed', finalized_at = clock_timestamp(), outcome_evidence = '{"status":0}',
		fee_native_units = 30000 WHERE id = $1`, at3))
	require.NoError(t, refundTx(rb.ID, b.owner, rb.PayoutEntryID))
	bb := payoutBalances(t, b.owner)
	require.True(t, bb.Available.Equal(dec(t, "50")))

	// Ledger listing: paid / refunded / refund statuses with the request id.
	entries, err := newEarningRepo().ListEntries(ctx, a.owner, 0, 10)
	require.NoError(t, err)
	statuses := map[string]string{}
	for _, e := range entries {
		statuses[e.Kind] = e.Status
		if e.Kind == service.OwnerEarningEntryPayout {
			require.Equal(t, ra.ID, *e.PayoutRequestID)
		}
	}
	require.Equal(t, service.OwnerEarningStatusPaid, statuses[service.OwnerEarningEntryPayout])
	entries, err = newEarningRepo().ListEntries(ctx, b.owner, 0, 10)
	require.NoError(t, err)
	statuses = map[string]string{}
	for _, e := range entries {
		statuses[e.Kind] = e.Status
		if strings.HasPrefix(e.Kind, "payout") {
			require.Equal(t, rb.ID, *e.PayoutRequestID)
		}
	}
	require.Equal(t, service.OwnerEarningStatusRefunded, statuses[service.OwnerEarningEntryPayout])
	require.Equal(t, service.OwnerEarningStatusRefund, statuses[service.OwnerEarningEntryPayoutRefund])
}

// Solana attempts need blockhash + lastValidBlockHeight + context slot.
func TestOwnerPayoutSolanaAttemptShape(t *testing.T) {
	ctx := context.Background()
	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	// Only the CHECK is under test (no intent row): constraint triggers
	// off, CHECKs still on.
	_, err = tx.ExecContext(ctx, "SET LOCAL session_replication_role = replica")
	require.NoError(t, err)
	sig := strings.Repeat("5", 88)
	_, err = tx.ExecContext(ctx, `SAVEPOINT s`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx) VALUES (1, 'solana-mainnet', $1, '\x01'::bytea)`, sig)
	requirePQCodeOf(t, err, "23514", "missing blockhash triple")
	_, err = tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT s`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx, solana_blockhash,
		solana_last_valid_block_height, solana_context_slot) VALUES (1, 'solana-mainnet', $1, '\x01'::bytea, $2, 10, 9)`, sig, strings.Repeat("4", 44))
	require.NoError(t, err)
}

// Payout rows move balances (available and the admin overview) but never
// the per-day / per-account earnings.
func TestOwnerPayoutBalancesAndEarningsViews(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	s := payoutOwner(t, f, "40")
	seedAccrue(t, s, "5", time.Now().Add(48*time.Hour))
	earnings := newEarningRepo()
	asOf := time.Now()
	days := []service.OwnerEarningDay{{Date: "d", Start: asOf.Add(-24 * time.Hour), End: asOf.Add(time.Hour)}}
	before, err := earnings.DailyEarnings(ctx, service.OwnerEarningDailyQuery{OwnerUserID: s.owner, Days: days, AsOf: asOf})
	require.NoError(t, err)
	require.NotEmpty(t, before)
	cards := &hostedOwnerRepository{db: integrationDB}
	cardsBefore, err := cards.SummarizeOwnedEarnings(ctx, s.owner, asOf.Add(-7*24*time.Hour), asOf.Add(-24*time.Hour), asOf.Add(time.Hour))
	require.NoError(t, err)
	require.NotEmpty(t, cardsBefore)

	rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "15.25"))
	require.NoError(t, err)
	after, err := earnings.DailyEarnings(ctx, service.OwnerEarningDailyQuery{OwnerUserID: s.owner, Days: days, AsOf: asOf})
	require.NoError(t, err)
	require.Equal(t, before, after, "payout rows are not earnings")
	cardsAfter, err := cards.SummarizeOwnedEarnings(ctx, s.owner, asOf.Add(-7*24*time.Hour), asOf.Add(-24*time.Hour), asOf.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, cardsBefore, cardsAfter, "nor per-account earnings")

	b := payoutBalances(t, s.owner)
	require.True(t, b.Available.Equal(dec(t, "24.75")), b.Available.String())
	require.True(t, b.Frozen.Equal(dec(t, "5")))
	require.True(t, b.PayoutNet.Equal(dec(t, "15.25")))
	require.True(t, b.Accrued.Equal(b.Frozen.Add(b.Available).Add(b.Converted).Add(b.Reversed).Add(b.PayoutNet)), "ledger conserves")
	sums, _, _, err := earnings.AdminSummaries(ctx, &s.owner, 0, 10)
	require.NoError(t, err)
	require.Len(t, sums, 1)
	require.Equal(t, b.Available.String(), sums[0].Available)
	require.Equal(t, b.Frozen.String(), sums[0].Frozen)
	require.Equal(t, "15.25", sums[0].PayoutTotal)

	entries, err := earnings.ListEntries(ctx, s.owner, 0, 10)
	require.NoError(t, err)
	require.Equal(t, service.OwnerEarningEntryPayout, entries[0].Kind)
	require.Equal(t, service.OwnerEarningStatusPayoutPending, entries[0].Status)
	require.True(t, entries[0].Amount.Equal(dec(t, "-15.25")))
	require.Equal(t, rec.ID, *entries[0].PayoutRequestID)
	for _, e := range entries[1:] {
		require.Nil(t, e.PayoutRequestID)
	}

	// Convert uses the same formula: only the 24.75 left is convertible.
	_, err = earnings.Convert(ctx, service.OwnerEarningConvertInput{OwnerUserID: s.owner, Amount: dec(t, "24.76"), RequestID: uuid.NewString()})
	require.ErrorIs(t, err, service.ErrOwnerEarningInsufficient)
	_, err = earnings.Convert(ctx, service.OwnerEarningConvertInput{OwnerUserID: s.owner, Amount: dec(t, "24.75"), RequestID: uuid.NewString()})
	require.NoError(t, err)
	require.True(t, payoutBalances(t, s.owner).Available.IsZero())
}

// Attempt insert and intent void serialize on the request row: whichever
// commits first, the other sees it (never a voided intent with an attempt).
func TestOwnerPayoutAttemptVsVoidSerialized(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, payoutTestPayer)
	for round, attemptFirst := range []bool{true, false} {
		s := payoutOwner(t, f, "20")
		rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "20"))
		require.NoError(t, err)
		_, err = integrationDB.ExecContext(ctx, claimSQL, rec.ID, payoutTestPayer, key)
		require.NoError(t, err)
		var intentID int64
		require.NoError(t, integrationDB.QueryRowContext(ctx, `INSERT INTO owner_payout_intents (request_id, network, intent_version, claim_version,
			sender, key_version, chain_id, evm_nonce, chain_state_version) VALUES ($1, 'arbitrum-one', 1, 1, $2, $3, 42161, $4, 0) RETURNING id`,
			rec.ID, payoutTestPayer, key, 10+round).Scan(&intentID))
		attemptSQL := `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx) VALUES ($1, 'arbitrum-one', $2, '\x02'::bytea)`
		voidSQL := `UPDATE owner_payout_intents SET state = 'voided' WHERE id = $1`
		first, err := integrationDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		// Runs before the fixture cleanup even when an assertion fails, so
		// the cleanup never waits on this transaction's locks.
		t.Cleanup(func() { _ = first.Rollback() })
		if attemptFirst {
			_, err = first.ExecContext(ctx, attemptSQL, intentID, fmt.Sprintf("%s%02d", payoutTestTxHash, 40+round))
		} else {
			_, err = first.ExecContext(ctx, voidSQL, intentID)
		}
		require.NoError(t, err)
		secondErr := make(chan error, 1)
		secondCtx, cancelSecond := context.WithTimeout(ctx, 30*time.Second)
		t.Cleanup(cancelSecond)
		go func() {
			if attemptFirst {
				_, err := integrationDB.ExecContext(secondCtx, voidSQL, intentID)
				secondErr <- err
				return
			}
			_, err := integrationDB.ExecContext(secondCtx, attemptSQL, intentID, fmt.Sprintf("%s%02d", payoutTestTxHash, 50+round))
			secondErr <- err
		}()
		require.Eventually(t, func() bool {
			var waiting bool
			err := integrationDB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE wait_event_type = 'Lock' AND (query LIKE '%INSERT INTO owner_payout_attempts%' OR query LIKE '%UPDATE owner_payout_intents%'))`).Scan(&waiting)
			return err == nil && waiting
		}, 10*time.Second, 20*time.Millisecond, "the second writer waits for the request row")
		require.NoError(t, first.Commit())
		requirePQCodeOf(t, <-secondErr, "23514")
		var attempts int
		var state string
		require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT count(a.id), i.state FROM owner_payout_intents i
			LEFT JOIN owner_payout_attempts a ON a.intent_id = i.id WHERE i.id = $1 GROUP BY i.state`, intentID).Scan(&attempts, &state))
		if attemptFirst {
			require.Equal(t, 1, attempts)
			require.Equal(t, "active", state)
		} else {
			require.Zero(t, attempts)
			require.Equal(t, "voided", state)
		}
		// Leave the network free for the next round: finish this request.
		if attemptFirst {
			_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'signed' WHERE id = $1`, rec.ID)
			require.NoError(t, err)
			withTriggersOff(t, `UPDATE owner_payout_requests SET status = 'review' WHERE id = $1`, rec.ID)
			withTriggersOff(t, `UPDATE owner_payout_intents SET state = 'closed', closed_at = clock_timestamp() WHERE id = $1`, intentID)
			withTriggersOff(t, `UPDATE owner_payout_requests SET status = 'paid', final_tx_id = 'x', final_evidence = '{}', paid_at = NOW(),
				fee_native_units = 0, fee_asset = 'ETH' WHERE id = $1`, rec.ID)
		} else {
			_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, rec.ID)
			require.NoError(t, err)
		}
	}
}

// Solana: a second signature for the same payout only after the first is
// proven without effect.
func TestOwnerPayoutSolanaResign(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	payer := "4Nd1mBQtrMJVYVfKf2PJy9NZUZdTAsp7D4xWLs4gDB4T"
	key := payerKey(t, service.OwnerPayoutNetworkSolana, payer)
	s := basicSale(f, 100)
	seedAccrue(t, s, "20", time.Now().Add(-time.Hour))
	wallet := "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"
	ata, err := chain.SolanaATA(wallet, "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", chain.SolanaTokenProgram)
	require.NoError(t, err)
	payoutDestination(t, s.owner, service.OwnerPayoutNetworkSolana, "USDC", wallet, &ata, true)
	in := payoutInput(s.owner, "20")
	in.Network = service.OwnerPayoutNetworkSolana
	rec, err := newPayoutRepo().CreatePayoutRequest(ctx, in)
	require.NoError(t, err)
	require.Equal(t, ata, *rec.TokenAccount)
	_, err = integrationDB.ExecContext(ctx, claimSQL, rec.ID, payer, key)
	require.NoError(t, err)
	var intentID int64
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, `INSERT INTO owner_payout_intents (request_id, network, intent_version, claim_version,
		sender, key_version, chain_state_version) VALUES ($1, 'solana-mainnet', 1, 1, $2, $3, 5) RETURNING id`, rec.ID, payer, key).Scan(&intentID),
		"23514", "stale chain state version")
	require.NoError(t, integrationDB.QueryRowContext(ctx, `INSERT INTO owner_payout_intents (request_id, network, intent_version, claim_version,
		sender, key_version, chain_state_version) VALUES ($1, 'solana-mainnet', 1, 1, $2, $3, 0) RETURNING id`, rec.ID, payer, key).Scan(&intentID))
	attempt := `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx, solana_blockhash, solana_last_valid_block_height,
		solana_context_slot) VALUES ($1, 'solana-mainnet', $2, '\x01'::bytea, $3, 100, 90) RETURNING id`
	var a1, a2 int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, attempt, intentID, strings.Repeat("5", 88), strings.Repeat("4", 44)).Scan(&a1))
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, attempt, intentID, strings.Repeat("6", 88), strings.Repeat("3", 44)).Scan(&a2),
		"23514", "the first signature may still land")
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_attempts SET state = 'broadcast', broadcast_count = 1 WHERE id = $1`, a1)
	require.NoError(t, err)
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, attempt, intentID, strings.Repeat("6", 88), strings.Repeat("3", 44)).Scan(&a2), "23514")
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_attempts SET state = 'expired', finalized_at = clock_timestamp(),
		outcome_evidence = '{"finalized_block_height":101}' WHERE id = $1`, a1)
	require.NoError(t, err)
	require.NoError(t, integrationDB.QueryRowContext(ctx, attempt, intentID, strings.Repeat("6", 88), strings.Repeat("3", 44)).Scan(&a2))
}
