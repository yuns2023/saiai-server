//go:build integration

package repository

import (
	"context"
	"database/sql"
	"encoding/json"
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

// payoutTestOtherWallet is a second (public) Solana address.
const payoutTestOtherWallet = "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"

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
	return payoutInputFor(owner, service.OwnerPayoutNetworkArbitrum, "USDC", amount)
}

// payoutInputFor names the owner's current destination version as the
// expected one (0 when there is none), as a client that read the list does.
func payoutInputFor(owner int64, network, asset, amount string) service.OwnerPayoutCreateInput {
	a, err := service.ParseOwnerPayoutAmount(amount)
	if err != nil {
		panic(err)
	}
	var destID int64
	_ = integrationDB.QueryRowContext(context.Background(), `SELECT id FROM owner_payout_destinations
		WHERE user_id = $1 AND network = $2 AND asset = $3 AND revoked_at IS NULL`, owner, network, asset).Scan(&destID)
	return service.OwnerPayoutCreateInput{OwnerUserID: owner, RequestID: uuid.NewString(), Network: network, Asset: asset, Amount: a, ExpectedDestinationID: destID}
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
	_, err = integrationDB.ExecContext(ctx, `INSERT INTO owner_payout_chain_state (network, signing_paused, payouts_enabled) VALUES ($1, FALSE, TRUE)
		ON CONFLICT (network) DO UPDATE SET signing_paused = FALSE, payouts_enabled = TRUE, frozen_at = NULL, state_version = 0`, network)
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

	// Destination: none, cooling, revoked — the expected version is not the
	// current usable one: DESTINATION_CHANGED; owner disabled.
	noDest := basicSale(f, 100)
	seedAccrue(t, noDest, "20", time.Now().Add(-time.Hour))
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(noDest.owner, "10"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutDestChanged)
	cooling := payoutDestination(t, noDest.owner, service.OwnerPayoutNetworkArbitrum, "USDC", payoutTestEVMAddress, nil, false)
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(noDest.owner, "10"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutDestChanged, "cooling is not usable")
	_, err = repo.RevokeDestination(ctx, noDest.owner, service.OwnerPayoutNetworkArbitrum, "USDC", cooling.ID)
	require.NoError(t, err)
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(noDest.owner, "10"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutDestChanged)
	_, err = repo.RevokeDestination(ctx, noDest.owner, service.OwnerPayoutNetworkArbitrum, "USDC", cooling.ID)
	require.ErrorIs(t, err, service.ErrOwnerPayoutDestChanged, "nothing current to revoke")
	require.True(t, payoutBalances(t, noDest.owner).PayoutNet.IsZero())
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

// ---- payer-shaped helpers (the transactions BE-2 will run) ----

const intentSQL = `INSERT INTO owner_payout_intents (request_id, network, intent_version, claim_version, sender, key_version, chain_id, evm_nonce,
		chain_state_version)
	VALUES ($1, 'arbitrum-one', $2, $3, $4, $5, 42161, $6, 0) RETURNING id`

// evmAttemptSQL: $3 is the chain state version the signer read before
// signing (as the payer passes it in production).
const evmAttemptSQL = `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx, max_fee_native_units, authorized_state_version)
	VALUES ($1, 'arbitrum-one', $2, '\x02f8'::bytea, 50000, $3) RETURNING id`

// chainVersion reads the chain state version, as a signer does before
// signing.
func chainVersion(t *testing.T, network string) int64 {
	t.Helper()
	var v int64
	require.NoError(t, integrationDB.QueryRowContext(context.Background(),
		`SELECT state_version FROM owner_payout_chain_state WHERE network = $1`, network).Scan(&v))
	return v
}

// signTx persists the attempt and moves the request reserved → signed in
// one transaction (the production shape).
func signTx(t *testing.T, requestID int64, attemptSQL string, args ...any) (int64, error) {
	t.Helper()
	ctx := context.Background()
	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	var id int64
	if err := tx.QueryRowContext(ctx, attemptSQL, args...).Scan(&id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'signed', signed_at = clock_timestamp() WHERE id = $1`, requestID); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// finishTx: request → paid (or refunded with its refund entry) + intent
// closed + quota released for refunds, one transaction.
func finishTx(t *testing.T, requestID int64, paidTx string) error {
	t.Helper()
	ctx := context.Background()
	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	if paidTx != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'paid', final_tx_id = $2, final_evidence = '{"block":1}',
			paid_at = clock_timestamp(), fee_native_units = 21000, fee_asset = 'ETH' WHERE id = $1`, requestID, paidTx); err != nil {
			return err
		}
	} else {
		var refundID int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO owner_earning_entries (owner_user_id, kind, amount, reverses_entry_id)
			SELECT r.owner_user_id, 'payout_refund', r.amount, r.payout_entry_id FROM owner_payout_requests r WHERE r.id = $1 RETURNING id`,
			requestID).Scan(&refundID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'refunded', refund_entry_id = $2, refunded_at = clock_timestamp(),
			quota_state = 'released' WHERE id = $1`, requestID, refundID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_daily_quota q SET committed_cents = q.committed_cents - r.amount_cents
			FROM owner_payout_requests r WHERE r.id = $1 AND q.day = COALESCE(r.claimed_quota_day, r.quota_day)`, requestID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM owner_payout_requests WHERE id = $1 FOR UPDATE`, requestID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE owner_payout_intents SET state = 'closed' WHERE request_id = $1 AND state = 'active'`, requestID); err != nil {
		return err
	}
	return tx.Commit()
}

// The payer's state machine on the BE-1 schema: claim → intent → signed
// attempt → paid; refunds only when every attempt had no effect; one
// active intent per network.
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

	var i1 int64
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, intentSQL, ra.ID, 1, 0, payoutTestPayer, key, 7).Scan(&i1), "23514", "stale claim version")
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, intentSQL, ra.ID, 1, 1, payoutTestPayer, key, 100).Scan(&i1), "23514", "nonce not allocated")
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
	require.NoError(t, integrationDB.QueryRowContext(ctx, intentSQL, ra.ID, 1, 1, payoutTestPayer, key, 7).Scan(&i1))
	var dup int64
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, intentSQL, ra.ID, 1, 1, payoutTestPayer, key, 8).Scan(&dup), "23514", "one live intent per request")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, ra.ID),
		"23514", "void the intent before returning to queued")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_intents SET state = 'closed' WHERE id = $1`, i1), "23514", "close only with a final request")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'signed', signed_at = clock_timestamp() WHERE id = $1`, ra.ID), "23514",
		"signed needs a persisted attempt")

	// S2: an attempt committed while the request is still reserved is
	// rejected at commit.
	tx1 := payoutTestTxHash + "01"
	{
		tx, err := integrationDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		var id int64
		require.NoError(t, tx.QueryRowContext(ctx, evmAttemptSQL, i1, tx1, chainVersion(t, service.OwnerPayoutNetworkArbitrum)).Scan(&id))
		_, err = tx.ExecContext(ctx, "SAVEPOINT s")
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, ra.ID)
		requirePQCodeOf(t, err, "23514", "never back to queued once signed bytes exist")
		_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT s")
		require.NoError(t, err)
		requirePQCodeOf(t, tx.Commit(), "23514", "attempt without reserved → signed in the same transaction")
	}
	at1, err := signTx(t, ra.ID, evmAttemptSQL, i1, tx1, chainVersion(t, service.OwnerPayoutNetworkArbitrum))
	require.NoError(t, err)
	_, err = signTx(t, ra.ID, evmAttemptSQL, i1, tx1, chainVersion(t, service.OwnerPayoutNetworkArbitrum))
	requirePQCodeOf(t, err, "23505", "tx id unique per network")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_intents SET state = 'voided' WHERE id = $1`, i1), "23514", "an intent with an attempt is never voided")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET signed_tx = '\x00'::bytea WHERE id = $1`, at1), "23001", "signed bytes are immutable")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET max_fee_native_units = 1 WHERE id = $1`, at1), "23001", "max fee is immutable")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET payer_address = '0x00000000000000000000000000000000000000b2' WHERE id = $1`, ra.ID), "23001", "payer fixed once signed")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'queued' WHERE id = $1`, ra.ID), "23514", "signed never goes back to queued")
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'broadcast', broadcast_count = 1 WHERE id = $1`, at1))
	requirePQCodeOf(t, finishTx(t, ra.ID, ""), "23514", "a broadcast attempt may have paid")

	// Paid requires a succeeded attempt (with its fee) and, at commit, no
	// active intent.
	requirePQCodeOf(t, finishTx(t, ra.ID, tx1), "23514", "attempt not succeeded yet")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = 'succeeded', finalized_at = clock_timestamp(), outcome_evidence = '{"status":1}' WHERE id = $1`, at1),
		"23514", "a landed attempt records its fee")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = 'succeeded', finalized_at = clock_timestamp(), outcome_evidence = 'null', fee_native_units = 1 WHERE id = $1`, at1),
		"23514", "evidence is an object, not JSON null")
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'succeeded', finalized_at = clock_timestamp(), outcome_evidence = '{"status":1}',
		fee_native_units = 21000 WHERE id = $1`, at1))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = 'failed' WHERE id = $1`, at1), "23001", "final outcomes are frozen")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'paid', final_tx_id = $2, final_evidence = '{"block":1}', paid_at = clock_timestamp()
		WHERE id = $1`, ra.ID, tx1), "23514", "paid records the actual fee")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'paid', final_tx_id = $2, final_evidence = '{"block":1}', paid_at = clock_timestamp(),
		fee_native_units = 21000, fee_asset = 'ETH' WHERE id = $1`, ra.ID, tx1), "23514", "S2: paid with an active intent is rejected at commit")
	require.NoError(t, finishTx(t, ra.ID, tx1))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status_reason = 'x' WHERE id = $1`, ra.ID), "23001", "paid is final")

	// The other request: claimed, signed, failed on chain, refunded.
	require.NoError(t, exec(claimSQL, rb.ID, payoutTestPayer, key))
	var i3 int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, intentSQL, rb.ID, 1, 1, payoutTestPayer, key, 8).Scan(&i3))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_requests SET status = 'confirming' WHERE id = $1`, rb.ID), "23514", "reserved goes to signed first")
	at3, err := signTx(t, rb.ID, evmAttemptSQL, i3, payoutTestTxHash+"03", chainVersion(t, service.OwnerPayoutNetworkArbitrum))
	require.NoError(t, err)
	require.NoError(t, exec(`UPDATE owner_payout_requests SET status = 'confirming', confirming_at = clock_timestamp() WHERE id = $1`, rb.ID))
	for _, st := range []string{"expired", "absent_proven"} {
		requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = $2, finalized_at = clock_timestamp(),
			outcome_evidence = '{"proof_window":[1,2],"sources":["a"]}' WHERE id = $1`, at3, st), "23514", "EVM attempts are never "+st)
	}
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'failed', finalized_at = clock_timestamp(), outcome_evidence = '{"status":0}',
		fee_native_units = 30000 WHERE id = $1`, at3))
	require.NoError(t, finishTx(t, rb.ID, ""))
	require.True(t, payoutBalances(t, b.owner).Available.Equal(dec(t, "50")))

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

// B3: an EVM nonce is released by voiding an intent that never had an
// attempt, and owned forever once an attempt exists — across two
// different requests.
func TestOwnerPayoutNonceOwnership(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, payoutTestPayer)
	repo := newPayoutRepo()
	a := payoutOwner(t, f, "50")
	b := payoutOwner(t, f, "50")
	c := payoutOwner(t, f, "50")
	ra, err := repo.CreatePayoutRequest(ctx, payoutInput(a.owner, "20"))
	require.NoError(t, err)
	rb, err := repo.CreatePayoutRequest(ctx, payoutInput(b.owner, "20"))
	require.NoError(t, err)
	rc, err := repo.CreatePayoutRequest(ctx, payoutInput(c.owner, "20"))
	require.NoError(t, err)
	exec := func(query string, args ...any) error {
		_, err := integrationDB.ExecContext(ctx, query, args...)
		return err
	}
	// Request A takes nonce 20, is voided before signing → released.
	require.NoError(t, exec(claimSQL, ra.ID, payoutTestPayer, key))
	var ia int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, intentSQL, ra.ID, 1, 1, payoutTestPayer, key, 20).Scan(&ia))
	require.NoError(t, exec(`UPDATE owner_payout_intents SET state = 'voided' WHERE id = $1`, ia))
	require.NoError(t, exec(`UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, ra.ID))
	// Request B reuses nonce 20, signs it: owned forever.
	require.NoError(t, exec(claimSQL, rb.ID, payoutTestPayer, key))
	var ib int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, intentSQL, rb.ID, 1, 1, payoutTestPayer, key, 20).Scan(&ib), "a never-signed nonce is reusable")
	at, err := signTx(t, rb.ID, evmAttemptSQL, ib, payoutTestTxHash+"20", chainVersion(t, service.OwnerPayoutNetworkArbitrum))
	require.NoError(t, err)
	requirePQCodeOf(t, exec(`UPDATE owner_payout_intents SET state = 'voided' WHERE id = $1`, ib), "23514", "a signed intent is never voided")
	// B ends (failed on chain, refunded): the nonce stays B's.
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'failed', finalized_at = clock_timestamp(), outcome_evidence = '{"status":0}',
		fee_native_units = 1 WHERE id = $1`, at))
	require.NoError(t, finishTx(t, rb.ID, ""))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_intents SET state = 'voided' WHERE id = $1`, ib), "23001", "a closed intent is never voided")
	require.NoError(t, exec(claimSQL, rc.ID, payoutTestPayer, key))
	var ic int64
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, intentSQL, rc.ID, 1, 1, payoutTestPayer, key, 20).Scan(&ic), "23505", "a signed nonce is never reused")
	require.NoError(t, integrationDB.QueryRowContext(ctx, intentSQL, rc.ID, 1, 1, payoutTestPayer, key, 21).Scan(&ic))
}

// S1: a pause (or key change) serializes with signing; a stale signer
// cannot persist an attempt after the pause committed.
func TestOwnerPayoutPauseBlocksStaleSigner(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, payoutTestPayer)
	s := payoutOwner(t, f, "50")
	rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "20"))
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, claimSQL, rec.ID, payoutTestPayer, key)
	require.NoError(t, err)
	var intentID int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, intentSQL, rec.ID, 1, 1, payoutTestPayer, key, 30).Scan(&intentID))

	// Pause committed first on another connection, then the stale signer.
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_chain_state SET signing_paused = TRUE, state_version = state_version + 1 WHERE network = 'arbitrum-one'`)
	require.NoError(t, err)
	_, err = signTx(t, rec.ID, evmAttemptSQL, intentID, payoutTestTxHash+"30", chainVersion(t, service.OwnerPayoutNetworkArbitrum))
	requirePQCodeOf(t, err, "23514", "paused")
	// Resumed, but the version moved: the intent from before the pause is stale.
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_chain_state SET signing_paused = FALSE WHERE network = 'arbitrum-one'`)
	require.NoError(t, err)
	_, err = signTx(t, rec.ID, evmAttemptSQL, intentID, payoutTestTxHash+"30", chainVersion(t, service.OwnerPayoutNetworkArbitrum))
	requirePQCodeOf(t, err, "23514", "state version changed since the intent")

	// Admin toggling owner_payout_enabled bumps the version in the same tx.
	var v0, v1, v2 int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT state_version FROM owner_payout_chain_state WHERE network = 'arbitrum-one'`).Scan(&v0))
	setMarketSetting(t, service.SettingKeyOwnerPayoutEnabled, "false")
	require.NoError(t, newPayoutRepo().UpdatePayoutSettings(ctx, map[string]string{service.SettingKeyOwnerPayoutEnabled: "true"}))
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT state_version FROM owner_payout_chain_state WHERE network = 'arbitrum-one'`).Scan(&v1))
	require.Equal(t, v0+1, v1)
	require.NoError(t, newPayoutRepo().UpdatePayoutSettings(ctx, map[string]string{service.SettingKeyOwnerPayoutEnabled: "true", service.SettingKeyOwnerPayoutMinUSD: "11"}))
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT state_version FROM owner_payout_chain_state WHERE network = 'arbitrum-one'`).Scan(&v2))
	require.Equal(t, v1, v2, "unchanged switch: no bump")

	// A fresh claim on the current version signs; a pause issued while the
	// signer holds the chain row waits for it.
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_intents SET state = 'voided' WHERE id = $1`, intentID)
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, rec.ID)
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, claimSQL, rec.ID, payoutTestPayer, key)
	require.NoError(t, err)
	require.NoError(t, integrationDB.QueryRowContext(ctx, `INSERT INTO owner_payout_intents (request_id, network, intent_version, claim_version,
		sender, key_version, chain_id, evm_nonce, chain_state_version) VALUES ($1, 'arbitrum-one', 2, 2, $2, $3, 42161, 31, $4) RETURNING id`,
		rec.ID, payoutTestPayer, key, v2).Scan(&intentID))
	signer, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = signer.Rollback() })
	var attemptID int64
	require.NoError(t, signer.QueryRowContext(ctx, evmAttemptSQL, intentID, payoutTestTxHash+"31", chainVersion(t, service.OwnerPayoutNetworkArbitrum)).Scan(&attemptID))
	_, err = signer.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'signed', signed_at = clock_timestamp() WHERE id = $1`, rec.ID)
	require.NoError(t, err)
	pauseCtx, cancelPause := context.WithTimeout(ctx, 30*time.Second)
	t.Cleanup(cancelPause)
	pauseErr := make(chan error, 1)
	go func() {
		_, err := integrationDB.ExecContext(pauseCtx, `UPDATE owner_payout_chain_state SET signing_paused = TRUE, state_version = state_version + 1 WHERE network = 'arbitrum-one'`)
		pauseErr <- err
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := integrationDB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND query LIKE '%UPDATE owner_payout_chain_state%')`).Scan(&waiting)
		return err == nil && waiting
	}, 10*time.Second, 20*time.Millisecond, "the pause waits for the signer")
	require.NoError(t, signer.Commit())
	require.NoError(t, <-pauseErr)
	// The request is signed now; a further attempt (same nonce) after the
	// pause is rejected by the attempt guard alone.
	var extra int64
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, evmAttemptSQL, intentID, payoutTestTxHash+"32", chainVersion(t, service.OwnerPayoutNetworkArbitrum)).Scan(&extra), "23514", "paused: no new attempt")
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_chain_state SET signing_paused = FALSE WHERE network = 'arbitrum-one'`)
	require.NoError(t, err)
	// v2 is what the signer read before the pause; it is stale now.
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, evmAttemptSQL, intentID, payoutTestTxHash+"32", v2).Scan(&extra), "23514", "stale signer after resume")
	withTriggersOff(t, `UPDATE owner_payout_payer_keys SET retired_at = clock_timestamp() WHERE network = 'arbitrum-one' AND key_version = $1`, key)
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, evmAttemptSQL, intentID, payoutTestTxHash+"32", chainVersion(t, service.OwnerPayoutNetworkArbitrum)).Scan(&extra), "23514", "retired key")
	withTriggersOff(t, `UPDATE owner_payout_payer_keys SET retired_at = NULL WHERE network = 'arbitrum-one' AND key_version = $1`, key)
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_chain_state SET payouts_enabled = FALSE WHERE network = 'arbitrum-one'`)
	require.NoError(t, err)
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, evmAttemptSQL, intentID, payoutTestTxHash+"32", chainVersion(t, service.OwnerPayoutNetworkArbitrum)).Scan(&extra), "23514", "payouts disabled")
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_chain_state SET payouts_enabled = TRUE WHERE network = 'arbitrum-one'`)
	require.NoError(t, err)
	require.NoError(t, integrationDB.QueryRowContext(ctx, evmAttemptSQL, intentID, payoutTestTxHash+"32", chainVersion(t, service.OwnerPayoutNetworkArbitrum)).Scan(&extra), "same nonce, current version, active key")
}

// B5: a payer key is never a payout address (set, request, claim).
func TestOwnerPayoutPayerKeyIsNotADestination(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	repo := newPayoutRepo()
	s := payoutOwner(t, f, "50") // destination = payoutTestEVMAddress, set before the key exists
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, strings.ToLower(payoutTestEVMAddress))
	other := f.user(0)
	_, _, err := repo.SetDestination(ctx, service.OwnerPayoutDestinationInput{UserID: other, Network: service.OwnerPayoutNetworkArbitrum,
		Asset: "USDC", Address: payoutTestEVMAddress})
	require.ErrorIs(t, err, service.ErrOwnerPayoutAddressForbidden, "checksummed address equals the lowercase payer key")
	_, err = integrationDB.ExecContext(ctx, `INSERT INTO owner_payout_destinations (user_id, network, asset, address, created_at, usable_at)
		VALUES ($1, 'arbitrum-one', 'USDT', $2, NOW(), NOW())`, other, payoutTestEVMAddress)
	requirePQCodeOf(t, err, "23514", "the DB guard too")
	_, err = repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "20"))
	require.ErrorIs(t, err, service.ErrOwnerPayoutAddressForbidden, "key installed after the address was set")
	// A request created before the key existed cannot be claimed.
	withTriggersOff(t, `UPDATE owner_payout_payer_keys SET public_key = '0x00000000000000000000000000000000000000c3' WHERE network = 'arbitrum-one' AND key_version = $1`, key)
	rec, err := repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "20"))
	require.NoError(t, err)
	withTriggersOff(t, `UPDATE owner_payout_payer_keys SET public_key = $2 WHERE network = 'arbitrum-one' AND key_version = $1`, key, strings.ToLower(payoutTestEVMAddress))
	_, err = integrationDB.ExecContext(ctx, claimSQL, rec.ID, strings.ToLower(payoutTestEVMAddress), key)
	requirePQCodeOf(t, err, "23514", "claim re-checks the address against the payer keys")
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
	_, err = tx.ExecContext(ctx, `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx, max_fee_native_units, authorized_state_version) VALUES (1, 'solana-mainnet', $1, '\x01'::bytea, 5000, 0)`, sig)
	requirePQCodeOf(t, err, "23514", "missing blockhash triple")
	_, err = tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT s`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx, solana_blockhash,
		solana_last_valid_block_height, solana_context_slot, authorized_state_version) VALUES (1, 'solana-mainnet', $1, '\x01'::bytea, $2, 10, 9, 0)`, sig, strings.Repeat("4", 44))
	requirePQCodeOf(t, err, "23502", "max fee is required")
	_, err = tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT s`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx, solana_blockhash,
		solana_last_valid_block_height, solana_context_slot, max_fee_native_units, authorized_state_version) VALUES (1, 'solana-mainnet', $1, '\x01'::bytea, $2, 10, 9, 5000, 0)`, sig, strings.Repeat("4", 44))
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
		require.NoError(t, integrationDB.QueryRowContext(ctx, intentSQL, rec.ID, 1, 1, payoutTestPayer, key, 10+round).Scan(&intentID))
		voidSQL := `UPDATE owner_payout_intents SET state = 'voided' WHERE id = $1`
		first, err := integrationDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		// Runs before the fixture cleanup even when an assertion fails, so
		// the cleanup never waits on this transaction's locks.
		t.Cleanup(func() { _ = first.Rollback() })
		if attemptFirst {
			var id int64
			require.NoError(t, first.QueryRowContext(ctx, evmAttemptSQL, intentID, fmt.Sprintf("%s%02d", payoutTestTxHash, 40+round),
				chainVersion(t, service.OwnerPayoutNetworkArbitrum)).Scan(&id))
			_, err = first.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'signed', signed_at = clock_timestamp() WHERE id = $1`, rec.ID)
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
			_, err := integrationDB.ExecContext(secondCtx, `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx, max_fee_native_units,
				authorized_state_version) VALUES ($1, 'arbitrum-one', $2, '\x02'::bytea, 1, 0)`, intentID, fmt.Sprintf("%s%02d", payoutTestTxHash, 50+round))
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
			// Leave the network free for the next round.
			withTriggersOff(t, `UPDATE owner_payout_intents SET state = 'closed', closed_at = clock_timestamp() WHERE id = $1`, intentID)
			withTriggersOff(t, `UPDATE owner_payout_requests SET status = 'paid', final_tx_id = 'x', final_evidence = '{}', paid_at = NOW(),
				fee_native_units = 0, fee_asset = 'ETH' WHERE id = $1`, rec.ID)
		} else {
			require.Zero(t, attempts)
			require.Equal(t, "voided", state)
			_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, rec.ID)
			require.NoError(t, err)
		}
	}
}

// B4: Solana — expired (cannot land any more, history unknown) unlocks
// nothing; only failed or absent_proven allow a re-sign or a refund.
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
	rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInputFor(s.owner, service.OwnerPayoutNetworkSolana, "USDC", "20"))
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
	// lastValidBlockHeight 100, context slot 90; $4 is the chain state
	// version the signer read before signing.
	attempt := `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx, solana_blockhash, solana_last_valid_block_height,
		solana_context_slot, max_fee_native_units, authorized_state_version) VALUES ($1, 'solana-mainnet', $2, '\x01'::bytea, $3, 100, 90, 5000, $4)
		RETURNING id`
	exec := func(query string, args ...any) error {
		_, err := integrationDB.ExecContext(ctx, query, args...)
		return err
	}
	insert := func(sig, blockhash string) (int64, error) {
		var id int64
		err := integrationDB.QueryRowContext(ctx, attempt, intentID, sig, blockhash, chainVersion(t, service.OwnerPayoutNetworkSolana)).Scan(&id)
		return id, err
	}
	a1, err := signTx(t, rec.ID, attempt, intentID, strings.Repeat("5", 88), strings.Repeat("4", 44), chainVersion(t, service.OwnerPayoutNetworkSolana))
	require.NoError(t, err)
	_, err = insert(strings.Repeat("6", 88), strings.Repeat("3", 44))
	requirePQCodeOf(t, err, "23514", "the first signature may still land")
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'broadcast', broadcast_count = 1 WHERE id = $1`, a1))
	require.NoError(t, exec(`UPDATE owner_payout_requests SET status = 'review', review_at = clock_timestamp() WHERE id = $1`, rec.ID))
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'expired', finalized_at = clock_timestamp(),
		outcome_evidence = '{"finalized_block_height":101}' WHERE id = $1`, a1))
	_, err = insert(strings.Repeat("6", 88), strings.Repeat("3", 44))
	requirePQCodeOf(t, err, "23514", "expired alone never unlocks a re-sign")
	requirePQCodeOf(t, finishTx(t, rec.ID, ""), "23514", "expired alone never unlocks a refund")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = 'broadcast' WHERE id = $1`, a1), "23001", "expired only moves to a final outcome")
	// absent_proven: order and shape of the evidence. Attempt: lastValid
	// 100, context slot 90; each case breaks exactly one rule of the valid
	// evidence below.
	const pw = `"proof_window":{"from_slot":90,"to_slot":140}`
	for name, ev := range map[string]string{
		"no window or sources":         `{"observed_finalized_block_height":101,"observed_finalized_slot":140}`,
		"observed = lastValid":         `{"observed_finalized_block_height":100,"observed_finalized_slot":140,` + pw + `,"sources":["rpc-a"]}`,
		"observed < lastValid":         `{"observed_finalized_block_height":"99","observed_finalized_slot":140,` + pw + `,"sources":["rpc-a"]}`,
		"observed not numeric":         `{"observed_finalized_block_height":"x101","observed_finalized_slot":140,` + pw + `,"sources":["rpc-a"]}`,
		"observed missing":             `{"observed_finalized_slot":140,` + pw + `,"sources":["rpc-a"]}`,
		"observed slot missing":        `{"observed_finalized_block_height":101,` + pw + `,"sources":["rpc-a"]}`,
		"observed slot null":           `{"observed_finalized_block_height":101,"observed_finalized_slot":null,` + pw + `,"sources":["rpc-a"]}`,
		"observed slot not numeric":    `{"observed_finalized_block_height":101,"observed_finalized_slot":"1.4e2",` + pw + `,"sources":["rpc-a"]}`,
		"observed slot before context": `{"observed_finalized_block_height":101,"observed_finalized_slot":89,"proof_window":{"from_slot":80,"to_slot":140},"sources":["rpc-a"]}`,
		"null proof_window":            `{"observed_finalized_block_height":101,"observed_finalized_slot":140,"proof_window":null,"sources":["rpc-a"]}`,
		"array proof_window":           `{"observed_finalized_block_height":101,"observed_finalized_slot":140,"proof_window":[90,140],"sources":["rpc-a"]}`,
		"from > to":                    `{"observed_finalized_block_height":101,"observed_finalized_slot":140,"proof_window":{"from_slot":141,"to_slot":140},"sources":["rpc-a"]}`,
		"window starts after context":  `{"observed_finalized_block_height":101,"observed_finalized_slot":140,"proof_window":{"from_slot":95,"to_slot":160},"sources":["rpc-a"]}`,
		"window ends before observed":  `{"observed_finalized_block_height":101,"observed_finalized_slot":140,"proof_window":{"from_slot":90,"to_slot":139},"sources":["rpc-a"]}`,
		"to before the context slot":   `{"observed_finalized_block_height":101,"observed_finalized_slot":140,"proof_window":{"from_slot":10,"to_slot":89},"sources":["rpc-a"]}`,
		"null sources":                 `{"observed_finalized_block_height":101,"observed_finalized_slot":140,` + pw + `,"sources":null}`,
		"empty sources":                `{"observed_finalized_block_height":101,"observed_finalized_slot":140,` + pw + `,"sources":[]}`,
		"null source":                  `{"observed_finalized_block_height":101,"observed_finalized_slot":140,` + pw + `,"sources":[null]}`,
		"empty source":                 `{"observed_finalized_block_height":101,"observed_finalized_slot":140,` + pw + `,"sources":["rpc-a",""]}`,
	} {
		requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = 'absent_proven', outcome_evidence = $2::jsonb WHERE id = $1`, a1, ev), "23514", name)
	}
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'absent_proven', outcome_evidence = $2::jsonb WHERE id = $1`, a1,
		`{"observed_finalized_block_height":101,"observed_finalized_slot":140,`+pw+`,"sources":["rpc-a","rpc-b"]}`))

	// review → pause → resume: the next legitimate attempt signs with the
	// new version; a signer still holding the old version is rejected.
	var before int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT state_version FROM owner_payout_chain_state WHERE network = 'solana-mainnet'`).Scan(&before))
	require.NoError(t, exec(`UPDATE owner_payout_chain_state SET signing_paused = TRUE, state_version = state_version + 1 WHERE network = 'solana-mainnet'`))
	_, err = insert(strings.Repeat("6", 88), strings.Repeat("3", 44))
	requirePQCodeOf(t, err, "23514", "paused")
	require.NoError(t, exec(`UPDATE owner_payout_chain_state SET signing_paused = FALSE, state_version = state_version + 1 WHERE network = 'solana-mainnet'`))
	var stale int64
	requirePQCodeOf(t, integrationDB.QueryRowContext(ctx, `INSERT INTO owner_payout_attempts (intent_id, network, tx_id, signed_tx, solana_blockhash,
		solana_last_valid_block_height, solana_context_slot, max_fee_native_units, authorized_state_version)
		VALUES ($1, 'solana-mainnet', $2, '\x01'::bytea, $3, 100, 90, 5000, $4) RETURNING id`,
		intentID, strings.Repeat("7", 88), strings.Repeat("2", 44), before).Scan(&stale), "23514", "stale signer after resume")
	a2, err := insert(strings.Repeat("6", 88), strings.Repeat("3", 44))
	require.NoError(t, err, "a proven-absent attempt allows a re-sign after pause and resume")
	requirePQCodeOf(t, finishTx(t, rec.ID, ""), "23514", "the new attempt is live")
	// Straight from signed to absent_proven: a window that skips slots
	// 90–94 is rejected; one covering context slot 90 through the observed
	// slot 160 is accepted.
	requirePQCodeOf(t, exec(`UPDATE owner_payout_attempts SET state = 'absent_proven', finalized_at = clock_timestamp(),
		outcome_evidence = '{"observed_finalized_block_height":"150","observed_finalized_slot":"160","proof_window":{"from_slot":"95","to_slot":"160"},"sources":["rpc-a"]}' WHERE id = $1`, a2),
		"23514", "gap between the context slot and the window")
	require.NoError(t, exec(`UPDATE owner_payout_attempts SET state = 'absent_proven', finalized_at = clock_timestamp(),
		outcome_evidence = '{"observed_finalized_block_height":"150","observed_finalized_slot":"160","proof_window":{"from_slot":"90","to_slot":"160"},"sources":["rpc-a"]}' WHERE id = $1`, a2))
	require.NoError(t, finishTx(t, rec.ID, ""))
	require.True(t, payoutBalances(t, s.owner).Available.Equal(dec(t, "20")))
}

// B1: the request is rejected when the address version the service checked
// (Solana: wallet + ATA on chain) is no longer the current one.
func TestOwnerPayoutCreateRejectsChangedDestination(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	s := payoutOwner(t, f, "50")
	// Version A is checked, then version B replaces it.
	checked := payoutInput(s.owner, "20")
	payoutDestination(t, s.owner, service.OwnerPayoutNetworkArbitrum, "USDC", payoutTestEVMAddress, nil, true)
	_, err := newPayoutRepo().CreatePayoutRequest(ctx, checked)
	require.ErrorIs(t, err, service.ErrOwnerPayoutDestChanged)
	require.True(t, payoutBalances(t, s.owner).PayoutNet.IsZero())
	// The checked version was revoked and nothing replaced it.
	revokedCheck := payoutInput(s.owner, "20")
	_, err = newPayoutRepo().RevokeDestination(ctx, s.owner, service.OwnerPayoutNetworkArbitrum, "USDC", revokedCheck.ExpectedDestinationID)
	require.NoError(t, err)
	_, err = newPayoutRepo().CreatePayoutRequest(ctx, revokedCheck)
	require.ErrorIs(t, err, service.ErrOwnerPayoutDestChanged, "checked version gone: changed, not 'no destination'")
	payoutDestination(t, s.owner, service.OwnerPayoutNetworkArbitrum, "USDC", payoutTestEVMAddress, nil, true)
	current := payoutInput(s.owner, "20")
	rec, err := newPayoutRepo().CreatePayoutRequest(ctx, current)
	require.NoError(t, err)
	require.Equal(t, current.ExpectedDestinationID, rec.DestinationID)
	// A replay with the same version is the stored request, even after the
	// address changed again; another version is another payload.
	payoutDestination(t, s.owner, service.OwnerPayoutNetworkArbitrum, "USDC", payoutTestEVMAddress, nil, true)
	replay, err := newPayoutRepo().CreatePayoutRequest(ctx, current)
	require.NoError(t, err)
	require.True(t, replay.Replayed)
	require.Equal(t, rec.ID, replay.ID)
	checked.RequestID = rec.RequestID
	_, err = newPayoutRepo().CreatePayoutRequest(ctx, checked)
	require.ErrorIs(t, err, service.ErrOwnerPayoutConflict, "same key, older version")
	newer := payoutInput(s.owner, "20")
	newer.RequestID = rec.RequestID
	_, err = newPayoutRepo().CreatePayoutRequest(ctx, newer)
	require.ErrorIs(t, err, service.ErrOwnerPayoutConflict, "same key, the now-current version")
	require.True(t, payoutBalances(t, s.owner).PayoutNet.Equal(dec(t, "20")), "exactly one debit")
}

// Revoke acts only on the version the owner saw: a stale id revokes
// nothing, the current one is revoked.
func TestOwnerPayoutRevokeExpectedVersion(t *testing.T) {
	ctx := context.Background()
	f := newPayoutFixture(t)
	owner := f.user(0)
	repo := newPayoutRepo()
	first := payoutDestination(t, owner, service.OwnerPayoutNetworkArbitrum, "USDC", payoutTestEVMAddress, nil, true)
	second := payoutDestination(t, owner, service.OwnerPayoutNetworkArbitrum, "USDC", payoutTestEVMAddress, nil, false)
	other := payoutDestination(t, owner, service.OwnerPayoutNetworkArbitrum, "USDT", payoutTestEVMAddress, nil, true)

	for _, id := range []int64{first.ID, other.ID, 0, -1, second.ID + 1_000_000} {
		_, err := repo.RevokeDestination(ctx, owner, service.OwnerPayoutNetworkArbitrum, "USDC", id)
		require.ErrorIs(t, err, service.ErrOwnerPayoutDestChanged, id)
	}
	// Another owner cannot revoke this owner's version by id.
	_, err := repo.RevokeDestination(ctx, f.user(1), service.OwnerPayoutNetworkArbitrum, "USDC", second.ID)
	require.ErrorIs(t, err, service.ErrOwnerPayoutDestChanged)
	cur, _, err := repo.CurrentDestinations(ctx, owner)
	require.NoError(t, err)
	require.Len(t, cur, 2, "nothing revoked")

	revoked, err := repo.RevokeDestination(ctx, owner, service.OwnerPayoutNetworkArbitrum, "USDC", second.ID)
	require.NoError(t, err)
	require.Equal(t, second.ID, revoked.ID)
	require.NotNil(t, revoked.RevokedAt)
	cur, _, err = repo.CurrentDestinations(ctx, owner)
	require.NoError(t, err)
	require.Len(t, cur, 1)
	require.Equal(t, other.ID, cur[0].ID)

	// The admin list names the owner.
	all, err := repo.ListDestinationVersions(ctx, service.OwnerPayoutDestinationQuery{OwnerUserID: owner, Limit: 10})
	require.NoError(t, err)
	require.Len(t, all, 3)
	var email string
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT email FROM users WHERE id = $1`, owner).Scan(&email))
	require.NotEmpty(t, email)
	for _, d := range all {
		require.Equal(t, email, d.OwnerEmail)
	}
}

// The service path as POST /hosted/payouts drives it with the gate open:
// the expected version decides, replays compare it, and the owner view
// carries the quota days.
func TestOwnerPayoutServiceCreateExpectedDestination(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	s := payoutOwner(t, f, "50")
	svc := service.NewOwnerPayoutService(newPayoutRepo(), nil, nil, nil, nil, nil)
	// Arbitrum One is not offered (Solana only since 2026-12-06): refused
	// before any lookup. It is offered again below so this test keeps
	// exercising the expected-version path without a Solana RPC.
	_, err := svc.CreateRequest(ctx, s.owner, service.OwnerPayoutCreateRequest{RequestID: uuid.NewString(), Network: service.OwnerPayoutNetworkArbitrum,
		Asset: "USDT", Amount: "20", ExpectedDestinationID: 1})
	require.ErrorIs(t, err, service.ErrOwnerPayoutInvalidAsset)
	prevNetworks := service.OwnerPayoutOfferedNetworks
	service.OwnerPayoutOfferedNetworks = []string{service.OwnerPayoutNetworkArbitrum, service.OwnerPayoutNetworkSolana}
	t.Cleanup(func() { service.OwnerPayoutOfferedNetworks = prevNetworks })
	// The service only offers USDT (OwnerPayoutOfferedAssets).
	payoutDestination(t, s.owner, service.OwnerPayoutNetworkArbitrum, "USDT", payoutTestEVMAddress, nil, true)
	cur, dbNow, err := newPayoutRepo().CurrentDestination(ctx, s.owner, service.OwnerPayoutNetworkArbitrum, "USDT")
	require.NoError(t, err)
	require.False(t, cur.UsableAt.After(dbNow))
	// Another owner's version: positive, real, and certainly not this one.
	foreign := payoutDestination(t, f.user(1), service.OwnerPayoutNetworkArbitrum, "USDT", payoutTestEVMAddress, nil, true)
	require.NotEqual(t, cur.ID, foreign.ID)
	req := service.OwnerPayoutCreateRequest{RequestID: uuid.NewString(), Network: service.OwnerPayoutNetworkArbitrum, Asset: "USDT", Amount: "20",
		ExpectedDestinationID: foreign.ID}
	// The same request for the fixture's USDC version: refused (not offered)
	// before any lookup, nothing created.
	fixtureUSDC, _, err := newPayoutRepo().CurrentDestination(ctx, s.owner, service.OwnerPayoutNetworkArbitrum, "USDC")
	require.NoError(t, err)
	_, err = svc.CreateRequest(ctx, s.owner, service.OwnerPayoutCreateRequest{RequestID: uuid.NewString(), Network: service.OwnerPayoutNetworkArbitrum,
		Asset: "USDC", Amount: "20", ExpectedDestinationID: fixtureUSDC.ID})
	require.ErrorIs(t, err, service.ErrOwnerPayoutInvalidAsset)

	_, err = svc.CreateRequest(ctx, s.owner, req)
	require.ErrorIs(t, err, service.ErrOwnerPayoutDestChanged)
	req.ExpectedDestinationID = cur.ID
	view, err := svc.CreateRequest(ctx, s.owner, req)
	require.NoError(t, err)
	require.False(t, view.Replayed)
	day := view.CreatedAt.UTC().Format(time.DateOnly)
	nextDay := view.CreatedAt.UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	require.NotNil(t, view.QuotaDay)
	require.Equal(t, day, *view.QuotaDay)
	require.Nil(t, view.ClaimedQuotaDay)

	// A version still cooling by the database clock: refused by the
	// pre-check (no chain call), nothing created.
	solUSDT, ok := service.OwnerPayoutAsset(service.OwnerPayoutNetworkSolana, "USDT")
	require.True(t, ok)
	solWallet := "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"
	solATA, err := chain.SolanaATA(solWallet, solUSDT.Contract, chain.SolanaTokenProgram)
	require.NoError(t, err)
	cooling := payoutDestination(t, s.owner, service.OwnerPayoutNetworkSolana, "USDT", solWallet, &solATA, false)
	_, err = svc.CreateRequest(ctx, s.owner, service.OwnerPayoutCreateRequest{RequestID: uuid.NewString(), Network: service.OwnerPayoutNetworkSolana,
		Asset: "USDT", Amount: "10", ExpectedDestinationID: cooling.ID})
	require.ErrorIs(t, err, service.ErrOwnerPayoutDestChanged)

	// Replay: same payload = the stored request; another version = conflict.
	again, err := svc.CreateRequest(ctx, s.owner, req)
	require.NoError(t, err)
	require.True(t, again.Replayed)
	require.Equal(t, view.ID, again.ID)
	other := req
	other.ExpectedDestinationID = foreign.ID
	_, err = svc.CreateRequest(ctx, s.owner, other)
	require.ErrorIs(t, err, service.ErrOwnerPayoutConflict)

	// The claimed day reaches the owner list as YYYY-MM-DD.
	withTriggersOff(t, `UPDATE owner_payout_requests SET quota_state = 'claimed', claimed_quota_day = quota_day + 1 WHERE id = $1`, view.ID)
	// Back to the quota day it holds, so the fixture cleanup releases it.
	defer withTriggersOff(t, `UPDATE owner_payout_requests SET quota_state = 'reserved', claimed_quota_day = NULL WHERE id = $1`, view.ID)
	page, err := svc.Requests(ctx, s.owner, 0, 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, day, *page.Items[0].QuotaDay)
	require.Equal(t, nextDay, *page.Items[0].ClaimedQuotaDay)
	b, err := json.Marshal(page.Items[0])
	require.NoError(t, err)
	require.Contains(t, string(b), `"claimed_quota_day":"`+nextDay+`"`)
}

// Fix round 3: concurrent first PUTs of the switch from an empty settings
// table bump the chain version exactly once and mirror the value; turning
// it off blocks claims and attempts.
func TestOwnerPayoutSettingsSwitchConcurrentFirstWrite(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	key := payerKey(t, service.OwnerPayoutNetworkArbitrum, payoutTestPayer)
	repo := newPayoutRepo()
	version := func() (v int64, enabled bool) {
		require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT state_version, payouts_enabled FROM owner_payout_chain_state WHERE network = 'arbitrum-one'`).Scan(&v, &enabled))
		return v, enabled
	}
	// Remove the switch row for the test, restore it afterwards.
	setMarketSetting(t, service.SettingKeyOwnerPayoutEnabled, "false")
	for round := 0; round < 5; round++ {
		_, err := integrationDB.ExecContext(ctx, `DELETE FROM settings WHERE key = $1`, service.SettingKeyOwnerPayoutEnabled)
		require.NoError(t, err)
		_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_chain_state SET payouts_enabled = FALSE WHERE network = 'arbitrum-one'`)
		require.NoError(t, err)
		v0, _ := version()
		errs := runConcurrently(2, func(i int) error {
			vals := map[string]string{service.SettingKeyOwnerPayoutEnabled: "true", service.SettingKeyOwnerPayoutMinUSD: "10"}
			if i == 1 {
				vals[service.SettingKeyOwnerPayoutMaxUSD] = "200"
				vals[service.SettingKeyOwnerPayoutDailyCapUSD] = "100000"
			}
			return newPayoutRepo().UpdatePayoutSettings(ctx, vals)
		})
		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		v1, enabled := version()
		require.Equal(t, v0+1, v1, "round %d: exactly one bump", round)
		require.True(t, enabled)
	}

	// Off: mirrored, bumped, and claims / attempts refuse.
	s := payoutOwner(t, f, "50")
	rec, err := repo.CreatePayoutRequest(ctx, payoutInput(s.owner, "20"))
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, claimSQL, rec.ID, payoutTestPayer, key)
	require.NoError(t, err)
	vOn, _ := version()
	var intentID int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, `INSERT INTO owner_payout_intents (request_id, network, intent_version, claim_version,
		sender, key_version, chain_id, evm_nonce, chain_state_version) VALUES ($1, 'arbitrum-one', 1, 1, $2, $3, 42161, 40, $4) RETURNING id`,
		rec.ID, payoutTestPayer, key, vOn).Scan(&intentID))
	require.NoError(t, repo.UpdatePayoutSettings(ctx, map[string]string{service.SettingKeyOwnerPayoutEnabled: "false"}))
	vOff, enabled := version()
	require.False(t, enabled)
	require.Equal(t, vOn+1, vOff)
	_, err = signTx(t, rec.ID, evmAttemptSQL, intentID, payoutTestTxHash+"40", chainVersion(t, service.OwnerPayoutNetworkArbitrum))
	requirePQCodeOf(t, err, "23514", "switch off: no signing")
	other := payoutOwner(t, f, "50")
	rec2, err := repo.CreatePayoutRequest(ctx, payoutInput(other.owner, "20"))
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_intents SET state = 'voided' WHERE id = $1`, intentID)
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_requests SET status = 'queued', payer_address = NULL, key_version = NULL WHERE id = $1`, rec.ID)
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, claimSQL, rec2.ID, payoutTestPayer, key)
	requirePQCodeOf(t, err, "23514", "switch off: no claim")
}

// Fix round 3: payer keys are permanent; Solana addresses compare exactly.
func TestOwnerPayoutPayerKeysPermanentAndExact(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	payer := "4Nd1mBQtrMJVYVfKf2PJy9NZUZdTAsp7D4xWLs4gDB4T"
	key := payerKey(t, service.OwnerPayoutNetworkSolana, payer)
	exec := func(query string, args ...any) error {
		_, err := integrationDB.ExecContext(ctx, query, args...)
		return err
	}
	requirePQCodeOf(t, exec(`DELETE FROM owner_payout_payer_keys WHERE network = 'solana-mainnet' AND key_version = $1`, key), "23001", "no delete")
	replacement := payoutTestOtherWallet
	requirePQCodeOf(t, exec(`UPDATE owner_payout_payer_keys SET public_key = $2 WHERE network = 'solana-mainnet' AND key_version = $1`, key,
		replacement), "23001", "no public key change")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_payer_keys SET key_version = key_version + 1 WHERE network = 'solana-mainnet' AND key_version = $1`, key), "23001")
	require.NoError(t, exec(`UPDATE owner_payout_payer_keys SET retired_at = clock_timestamp() WHERE network = 'solana-mainnet' AND key_version = $1`, key))
	requirePQCodeOf(t, exec(`UPDATE owner_payout_payer_keys SET retired_at = NULL WHERE network = 'solana-mainnet' AND key_version = $1`, key), "23001", "retirement is one-way")
	requirePQCodeOf(t, exec(`UPDATE owner_payout_payer_keys SET retired_at = clock_timestamp() + INTERVAL '1 day' WHERE network = 'solana-mainnet' AND key_version = $1`, key), "23001")

	// The retired key is still never a destination; a base58 string that
	// differs only in letter case is another address and is allowed.
	owner := f.user(0)
	ata := "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB"
	repo := newPayoutRepo()
	_, _, err := repo.SetDestination(ctx, service.OwnerPayoutDestinationInput{UserID: owner, Network: service.OwnerPayoutNetworkSolana,
		Asset: "USDC", Address: payer, TokenAccount: &ata})
	require.ErrorIs(t, err, service.ErrOwnerPayoutAddressForbidden)
	caseVariant := strings.ToLower(payer[:8]) + payer[8:]
	require.NotEqual(t, payer, caseVariant)
	_, _, err = repo.SetDestination(ctx, service.OwnerPayoutDestinationInput{UserID: owner, Network: service.OwnerPayoutNetworkSolana,
		Asset: "USDC", Address: caseVariant, TokenAccount: &ata})
	require.NoError(t, err, "Solana base58 is case-sensitive")
}

// A frozen network (e.g. after a database restore) blocks the owner's
// cancel: the queued request may already have been paid on chain.
func TestOwnerPayoutCancelRejectedWhileNetworkFrozen(t *testing.T) {
	ctx := context.Background()
	payoutDefaults(t)
	f := newPayoutFixture(t)
	s := payoutOwner(t, f, "50")
	rec, err := newPayoutRepo().CreatePayoutRequest(ctx, payoutInput(s.owner, "20"))
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, `INSERT INTO owner_payout_chain_state (network, frozen_at, frozen_reason)
		VALUES ('arbitrum-one', clock_timestamp(), 'restore') ON CONFLICT (network) DO UPDATE SET frozen_at = clock_timestamp(), frozen_reason = 'restore'`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), `DELETE FROM owner_payout_chain_state WHERE network = 'arbitrum-one'`)
	})
	quota := todayQuota(t)
	_, err = newPayoutRepo().CancelPayoutRequest(ctx, s.owner, rec.ID)
	require.ErrorIs(t, err, service.ErrOwnerPayoutNetworkFrozen)
	b := payoutBalances(t, s.owner)
	require.True(t, b.PayoutNet.Equal(dec(t, "20")), "no refund while frozen")
	require.Equal(t, quota, todayQuota(t), "quota still held")
	// Unfrozen after reconciliation: the cancel goes through.
	_, err = integrationDB.ExecContext(ctx, `UPDATE owner_payout_chain_state SET frozen_at = NULL, frozen_reason = NULL WHERE network = 'arbitrum-one'`)
	require.NoError(t, err)
	_, err = newPayoutRepo().CancelPayoutRequest(ctx, s.owner, rec.ID)
	require.NoError(t, err)
	require.True(t, payoutBalances(t, s.owner).PayoutNet.IsZero())
}
