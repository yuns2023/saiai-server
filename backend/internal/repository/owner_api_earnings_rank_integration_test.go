//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ---- seeding (committed rows; mktFixture hard-deletes them) ----

// seedOwnerSale inserts a shared_sale event of s (owner s.owner, account
// s.account) created at createdAt and, when earning > 0, its accrue entry
// with the same created_at. A zero earning gets a zero reason and no accrue.
func seedOwnerSale(t *testing.T, s mktSale, earning, standardCost string, createdAt, availableAt time.Time) (eventID, accrueID int64) {
	t.Helper()
	ctx := context.Background()
	admission := (time.Now().UnixNano() & 0x7fffffffffff) + mktSeedSeq.Add(1)
	zero := dec(t, earning).IsZero()
	var reason any
	if zero {
		reason = "zero_charge"
	}
	require.NoError(t, integrationDB.QueryRowContext(ctx, `
		INSERT INTO usage_settlement_events (request_id, api_key_id, category, rule_version, buyer_user_id, account_id, owner_user_id,
			owner_source, self_purchase, standard_cost, charge_input, charge_source, owner_earning, admission_id, charged_amount,
			platform_amount, platform_cut_rate, earning_available_at, earning_zero_reason, created_at)
		VALUES ($1, $2, 'shared_sale', 2, $3, $4, $5, 'admission', FALSE, $6::numeric, $6::numeric, 'balance', $7::numeric, $8,
			$7::numeric, 0, 0, $9, $10, $11)
		RETURNING id`, "seed-"+uuid.NewString(), s.key, s.buyer, s.account, s.owner, standardCost, earning, admission,
		availableAt, reason, createdAt).Scan(&eventID))
	if zero {
		return eventID, 0
	}
	accrueID = rawAccrue(t, s.owner, earning, eventID, createdAt, availableAt)
	return eventID, accrueID
}

// rawAccrue writes an accrue row directly (no guard), for shapes the
// settlement never writes (another owner's event).
func rawAccrue(t *testing.T, owner int64, amount string, eventID int64, createdAt, availableAt time.Time) int64 {
	t.Helper()
	var id int64
	require.NoError(t, integrationDB.QueryRowContext(context.Background(), `
		INSERT INTO owner_earning_entries (owner_user_id, kind, amount, settlement_event_id, available_at, created_at)
		VALUES ($1, 'accrue', $2::numeric, $3, $4, $5) RETURNING id`, owner, amount, eventID, availableAt, createdAt).Scan(&id))
	return id
}

// seedReverse writes a reverse of accrueID; eventID nil = a reverse without
// its own settlement_event_id (mapped through the accrue).
func seedReverse(t *testing.T, owner, accrueID int64, eventID *int64, amount string, createdAt, availableAt time.Time) {
	t.Helper()
	_, err := integrationDB.ExecContext(context.Background(), `
		INSERT INTO owner_earning_entries (owner_user_id, kind, amount, reverses_entry_id, settlement_event_id, available_at, created_at)
		VALUES ($1, 'reverse', -($2::numeric), $3, $4, $5, $6)`, owner, amount, accrueID, eventID, availableAt, createdAt)
	require.NoError(t, err)
}

func seedConvert(t *testing.T, owner int64, amount string, createdAt time.Time) {
	t.Helper()
	_, err := integrationDB.ExecContext(context.Background(), `
		INSERT INTO owner_earning_entries (owner_user_id, kind, amount, convert_request_id, created_at)
		VALUES ($1, 'convert', -($2::numeric), $3, $4)`, owner, amount, uuid.NewString(), createdAt)
	require.NoError(t, err)
}

func saleOf(f *mktFixture, owner, buyer, key int64) mktSale {
	account, ownerEvent := f.account(owner)
	return mktSale{buyer: buyer, key: key, account: account, owner: owner, ownerEvent: ownerEvent, group: 900000 + account}
}

func requireDecEqual(t *testing.T, want, got string, msgAndArgs ...any) {
	t.Helper()
	note := ""
	if len(msgAndArgs) > 0 {
		if format, ok := msgAndArgs[0].(string); ok {
			note = fmt.Sprintf(format, msgAndArgs[1:]...)
		}
	}
	require.True(t, dec(t, want).Equal(dec(t, got)), "want %s, got %s: %s", want, got, note)
}

// ---- owned-accounts card earnings ----

// Card earnings follow the ledger: the ledger row's owner authorizes it,
// accrue + reverse by entry time, a reverse maps to its account through its
// own event or (NULL) through the accrue it reverses even when that accrue
// is outside the window; the event must be the same owner's shared_sale.
func TestOwnerCardEarningsFollowTheLedger(t *testing.T) {
	ctx := context.Background()
	f := newMktFixture(t)
	ownerA, ownerB := f.user(0), f.user(0)
	buyer := f.user(100)
	key := f.key(buyer)
	a1, a2, b1 := saleOf(f, ownerA, buyer, key), saleOf(f, ownerA, buyer, key), saleOf(f, ownerB, buyer, key)
	repo := &hostedOwnerRepository{db: integrationDB}

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	since7d, since24h := now.Add(-7*24*time.Hour), now.Add(-24*time.Hour)
	later := now.Add(7 * 24 * time.Hour)
	h := time.Hour

	seedOwnerSale(t, a1, "1", "5", now.Add(-2*h), later)   // 24h + 7d
	seedOwnerSale(t, a1, "2", "10", now.Add(-72*h), later) // 7d only
	seedOwnerSale(t, a1, "0.5", "2", since7d, later)       // exactly at the 7d start: in
	seedOwnerSale(t, a1, "100", "500", now, later)         // exactly at until: out
	seedOwnerSale(t, a1, "50", "250", since7d.Add(-time.Microsecond), later)
	_, old := seedOwnerSale(t, a1, "4", "20", now.Add(-8*24*h), later)
	seedReverse(t, ownerA, old, nil, "4", now.Add(-h), later) // original outside the window, NULL event id
	seedOwnerSale(t, a1, "0", "7", now.Add(-h), later)        // zero-earning sale: no accrue
	seedConvert(t, ownerA, "0.3", now.Add(-h))                // belongs to no account

	// a2: only a reverse in the window (its own event id), no sale.
	oldEvent, oldA2 := seedOwnerSale(t, a2, "3", "9", now.Add(-10*24*h), later)
	seedReverse(t, ownerA, oldA2, &oldEvent, "3", now.Add(-30*time.Minute), later)

	// ownerB's own sales on b1.
	seedOwnerSale(t, b1, "9", "45", now.Add(-h), later)
	_, bOld := seedOwnerSale(t, b1, "6", "30", now.Add(-48*h), later)
	// Rows of ownerA that point at ownerB's sales (written around the
	// guards): an accrue on B's event, a reverse of B's accrue. Neither is
	// ownerA's sale.
	bZeroEvent, _ := seedOwnerSale(t, b1, "0", "1", now.Add(-h), later)
	rawAccrue(t, ownerA, "13", bZeroEvent, now.Add(-h), later)
	seedReverse(t, ownerA, bOld, nil, "6", now.Add(-h), later)
	// ownerA's reverse (no event id) of an accrue that is ownerB's, even
	// though that accrue points at ownerA's own event: not ownerA's sale.
	aZeroEvent, _ := seedOwnerSale(t, a1, "0", "1", now.Add(-h), later)
	foreign := rawAccrue(t, ownerB, "21", aZeroEvent, now.Add(-h), later)
	seedReverse(t, ownerA, foreign, nil, "21", now.Add(-h), later)
	// An accrue on ownerA's own event that is not a sale (P2b shadow row).
	var shadowEvent int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, `
		INSERT INTO usage_settlement_events (request_id, api_key_id, category, rule_version, buyer_user_id, account_id, owner_user_id,
			owner_source, self_purchase, standard_cost, charge_input, charge_source, created_at)
		VALUES ($1, $2, 'owned_other', 1, $3, $4, $5, 'settlement', FALSE, 1, 1, 'balance', $6) RETURNING id`,
		"seed-"+uuid.NewString(), key, buyer, a1.account, ownerA, now.Add(-h)).Scan(&shadowEvent))
	rawAccrue(t, ownerA, "17", shadowEvent, now.Add(-h), later)

	got, err := repo.SummarizeOwnedEarnings(ctx, ownerA, since7d, since24h, now)
	require.NoError(t, err)
	require.Len(t, got, 2, "a1 and a2 only: %v", got)
	requireDecEqual(t, "-3", got[a1.account].Last24h.String(), "a1 24h = 1 - 4")
	requireDecEqual(t, "-0.5", got[a1.account].Last7d.String(), "a1 7d = 1 + 2 + 0.5 - 4")
	requireDecEqual(t, "-3", got[a2.account].Last24h.String())
	requireDecEqual(t, "-3", got[a2.account].Last7d.String())

	gotB, err := repo.SummarizeOwnedEarnings(ctx, ownerB, since7d, since24h, now)
	require.NoError(t, err)
	require.Len(t, gotB, 1)
	requireDecEqual(t, "9", gotB[b1.account].Last24h.String())
	requireDecEqual(t, "15", gotB[b1.account].Last7d.String(), "ownerA's reverse of B's accrue never reaches B's card either")

	none, err := repo.SummarizeOwnedEarnings(ctx, 0, since7d, since24h, now)
	require.NoError(t, err)
	require.Empty(t, none, "owner 0 is nobody, never everyone")
}

// ---- owned-accounts current labels ----

func seedApplication(t *testing.T, user, account int64, status, name string, reviewedAt *time.Time) {
	t.Helper()
	_, err := integrationDB.ExecContext(context.Background(), `
		INSERT INTO hosted_account_applications (user_id, status, display_name, upstream_account_uuid, account_id, reviewed_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, user, status, name, uuid.New(), account, reviewedAt)
	require.NoError(t, err)
}

// seedListing writes a listing row directly. group nil = no selected tier.
func seedListing(t *testing.T, account, owner int64, status string, group *int64, ask *string) {
	t.Helper()
	allowed := []int64{}
	if group != nil && status != service.MarketListingStatusRevoked {
		allowed = []int64{*group}
	}
	_, err := integrationDB.ExecContext(context.Background(), `
		INSERT INTO account_market_listings (account_id, owner_user_id, allowed_group_ids, selected_group_id, status, listed_at, ask_rate)
		VALUES ($1, $2, $3, $4, $5, CASE WHEN $5 = 'listed' THEN NOW() END, $6::numeric)
		ON CONFLICT (account_id) DO UPDATE SET owner_user_id = EXCLUDED.owner_user_id, allowed_group_ids = EXCLUDED.allowed_group_ids,
			selected_group_id = EXCLUDED.selected_group_id, status = EXCLUDED.status, listed_at = EXCLUDED.listed_at,
			ask_rate = EXCLUDED.ask_rate`,
		account, owner, pq.Array(allowed), group, status, ask)
	require.NoError(t, err)
}

func cleanupListings(t *testing.T, f *mktFixture) {
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM account_market_listings WHERE account_id = ANY($1)", pq.Array(f.accounts))
	})
}

func strPtr(v string) *string { return &v }

// "Current" and the labels come from one statement on the live owner
// column: soft-deleted, cleared and other owners' accounts are not current;
// only the owner's own approved application names the account; the e-mail
// is a non-blank string from extra; the listing must be the owner's.
func TestHostedOwnerCurrentAccountLabels(t *testing.T) {
	ctx := context.Background()
	f := newMktFixture(t)
	cleanupListings(t, f)
	ownerA, ownerB := f.user(0), f.user(0)
	acc1, _ := f.account(ownerA)
	acc2, _ := f.account(ownerA)
	acc3, _ := f.account(ownerA)
	acc4, _ := f.account(ownerB)
	acc5, _ := f.account(ownerA)
	acc6, _ := f.account(ownerA)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := integrationDB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	exec(`UPDATE accounts SET extra = jsonb_build_object('email_address', 'up1@example.invalid') WHERE id = $1`, acc1)
	exec(`UPDATE accounts SET extra = jsonb_build_object('email_address', '  ') WHERE id = $1`, acc2)
	exec(`UPDATE accounts SET extra = jsonb_build_object('email_address', 'deleted@example.invalid'), deleted_at = NOW() WHERE id = $1`, acc3)
	exec(`UPDATE accounts SET extra = jsonb_build_object('email_address', 'b@example.invalid') WHERE id = $1`, acc4)
	exec(`UPDATE accounts SET extra = jsonb_build_object('email_address', 'cleared@example.invalid'), owner_user_id = NULL WHERE id = $1`, acc5)
	exec(`INSERT INTO account_owner_events (account_id, old_owner_user_id, new_owner_user_id) VALUES ($1, $2, NULL)`, acc5, ownerA)
	exec(`UPDATE accounts SET extra = jsonb_build_object('email_address', 123) WHERE id = $1`, acc6)

	t1, t2, t3 := time.Now().Add(-48*time.Hour), time.Now().Add(-24*time.Hour), time.Now()
	seedApplication(t, ownerA, acc1, "approved", "Old Name", &t1)
	seedApplication(t, ownerA, acc1, "approved", "New Name", &t2)
	seedApplication(t, ownerA, acc1, "approved", "Unreviewed", nil)
	seedApplication(t, ownerA, acc1, "rejected", "Rejected Name", &t3)
	seedApplication(t, ownerB, acc1, "approved", "Someone Else", &t3)
	seedApplication(t, ownerB, acc2, "approved", "Applicant B", &t3)
	seedApplication(t, ownerA, acc3, "approved", "Deleted Name", &t3)
	seedApplication(t, ownerA, acc5, "approved", "Cleared Name", &t3)
	seedApplication(t, ownerA, acc6, "approved", "Unreviewed 1", nil)
	seedApplication(t, ownerA, acc6, "approved", "Unreviewed 2", nil)

	group := int64(870_000_000) + acc1
	ask := "0.05"
	seedListing(t, acc1, ownerA, service.MarketListingStatusListed, &group, &ask)
	seedListing(t, acc2, ownerB, service.MarketListingStatusUnlisted, &group, nil) // not ownerA's listing
	seedListing(t, acc6, ownerA, service.MarketListingStatusRevoked, nil, nil)
	seedListing(t, acc5, ownerA, service.MarketListingStatusUnlisted, &group, nil)

	repo := &hostedOwnerRepository{db: integrationDB, accounts: newAccountRepositoryWithSQL(testEntClient(t), integrationDB, nil)}
	got, err := repo.ListCurrentOwnedAccounts(ctx, ownerA, 200)
	require.NoError(t, err)
	require.Equal(t, []service.HostedOwnerCurrentAccount{
		{AccountID: acc1, ApplicationName: strPtr("New Name"), UpstreamEmail: strPtr("up1@example.invalid"), MarketStatus: strPtr("listed")},
		{AccountID: acc2},
		{AccountID: acc6, ApplicationName: strPtr("Unreviewed 2"), MarketStatus: strPtr("revoked")},
	}, got)
	limited, err := repo.ListCurrentOwnedAccounts(ctx, ownerA, 1)
	require.NoError(t, err)
	require.Len(t, limited, 1)
	none, err := repo.ListCurrentOwnedAccounts(ctx, 0, 200)
	require.NoError(t, err)
	require.Empty(t, none)

	// Through the service: past accounts carry explicit nulls.
	svc := service.NewHostedOwnerService(repo, repo.accounts)
	list, err := svc.ListOwnedAccounts(ctx, ownerA)
	require.NoError(t, err)
	byID := map[int64]service.OwnedHostedAccount{}
	for _, item := range list.Items {
		byID[item.AccountID] = item
	}
	require.Len(t, byID, 5, "acc1, acc2, acc6 current; acc3, acc5 past; never acc4")
	require.True(t, byID[acc1].Current)
	require.Equal(t, "New Name", *byID[acc1].ApplicationName)
	require.Equal(t, "up1@example.invalid", *byID[acc1].UpstreamEmail)
	require.Equal(t, "listed", *byID[acc1].MarketStatus)
	require.Equal(t, "0", byID[acc1].Last7d.OwnerEarning)
	for _, past := range []int64{acc3, acc5} {
		item := byID[past]
		require.False(t, item.Current, past)
		require.Nil(t, item.ApplicationName, past)
		require.Nil(t, item.UpstreamEmail, past)
		require.Nil(t, item.MarketStatus, past)
		raw, err := json.Marshal(item)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"upstream_email":null`)
	}
	raw, err := json.Marshal(list)
	require.NoError(t, err)
	for _, leak := range []string{"deleted@example.invalid", "cleared@example.invalid", "b@example.invalid", "Someone Else", "Applicant B", "Deleted Name", "Cleared Name"} {
		require.NotContains(t, string(raw), leak)
	}

	listB, err := svc.ListOwnedAccounts(ctx, ownerB)
	require.NoError(t, err)
	require.Len(t, listB.Items, 1)
	require.Equal(t, acc4, listB.Items[0].AccountID)
	require.Equal(t, "b@example.invalid", *listB.Items[0].UpstreamEmail)
	require.Nil(t, listB.Items[0].ApplicationName)
}

// ---- daily earnings ----

type dailyWant struct {
	date                           string
	account, sales                 int64
	std, amount, frozen, available string
}

// An admin owner without an application of their own sees the admin account
// name (accounts an admin created and owns have no application); their own
// application still wins; a blank name stays null; a non-admin owner never
// gets the admin name (acc2 in TestHostedOwnerCurrentAccountLabels).
func TestHostedOwnerCurrentAccountLabelsAdminOwner(t *testing.T) {
	ctx := context.Background()
	f := newMktFixture(t)
	cleanupListings(t, f)
	admin, plain := f.user(0), f.user(0)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := integrationDB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	exec(`UPDATE users SET role = 'admin' WHERE id = $1`, admin)
	accNamed, _ := f.account(admin)
	accApp, _ := f.account(admin)
	accBlank, _ := f.account(admin)
	accBlankApp, _ := f.account(admin)
	accPlain, _ := f.account(plain)
	exec(`UPDATE accounts SET name = 'relay-Max' WHERE id = $1`, accNamed)
	exec(`UPDATE accounts SET name = 'hidden behind own application' WHERE id = $1`, accBlankApp)
	exec(`UPDATE accounts SET name = 'internal note' WHERE id = $1`, accApp)
	exec(`UPDATE accounts SET name = '   ' WHERE id = $1`, accBlank)
	exec(`UPDATE accounts SET name = 'secret admin label' WHERE id = $1`, accPlain)
	reviewed := time.Now()
	seedApplication(t, admin, accApp, "approved", "My Application", &reviewed)
	// An own approved application, even with a blank name, means the admin name is not used.
	seedApplication(t, admin, accBlankApp, "approved", "   ", &reviewed)

	repo := &hostedOwnerRepository{db: integrationDB, accounts: newAccountRepositoryWithSQL(testEntClient(t), integrationDB, nil)}
	got, err := repo.ListCurrentOwnedAccounts(ctx, admin, 200)
	require.NoError(t, err)
	require.Equal(t, []service.HostedOwnerCurrentAccount{
		{AccountID: accNamed, ApplicationName: strPtr("relay-Max")},
		{AccountID: accApp, ApplicationName: strPtr("My Application")},
		{AccountID: accBlank},
		{AccountID: accBlankApp},
	}, got)

	gotPlain, err := repo.ListCurrentOwnedAccounts(ctx, plain, 200)
	require.NoError(t, err)
	require.Equal(t, []service.HostedOwnerCurrentAccount{{AccountID: accPlain}}, gotPlain)

	// A soft-deleted admin is no longer an admin owner.
	exec(`UPDATE users SET deleted_at = NOW() WHERE id = $1`, admin)
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), `UPDATE users SET deleted_at = NULL WHERE id = $1`, admin)
	})
	gotDeleted, err := repo.ListCurrentOwnedAccounts(ctx, admin, 200)
	require.NoError(t, err)
	require.Nil(t, gotDeleted[0].ApplicationName)
}

func requireDaily(t *testing.T, want []dailyWant, got []service.OwnerEarningDailyRow) {
	t.Helper()
	require.Len(t, got, len(want), "%+v", got)
	for i, w := range want {
		g := got[i]
		require.Equal(t, w.date, g.Date, i)
		require.Equal(t, w.account, g.AccountID, i)
		require.Equal(t, w.sales, g.Sales, i)
		requireDecEqual(t, w.std, g.StandardCost.String(), "standard_cost row %d", i)
		requireDecEqual(t, w.amount, g.Amount.String(), "amount row %d", i)
		requireDecEqual(t, w.frozen, g.Frozen.String(), "frozen row %d", i)
		requireDecEqual(t, w.available, g.Available.String(), "available row %d", i)
		require.True(t, g.Amount.Equal(g.Frozen.Add(g.Available)), "amount = frozen + available, row %d", i)
	}
}

func mustUTC(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, s)
	require.NoError(t, err)
	return v.UTC()
}

// Local days with a 23-hour DST day, entries exactly at boundaries, a
// partially unfrozen day, a reverse on a later day than its sale, a reverse
// without event id whose sale is outside the window, a zero-earning sale,
// another owner's rows and a convert.
func TestOwnerEarningDailyAggregation(t *testing.T) {
	ctx := context.Background()
	f := newMktFixture(t)
	ownerA, ownerB := f.user(0), f.user(0)
	buyer := f.user(100)
	key := f.key(buyer)
	a1, a2, b1 := saleOf(f, ownerA, buyer, key), saleOf(f, ownerA, buyer, key), saleOf(f, ownerB, buyer, key)
	require.Less(t, a1.account, a2.account)
	repo := newEarningRepo()
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	asOf := mustUTC(t, "2026-03-09T16:00:00Z")
	days := service.OwnerEarningDays(asOf, ny, 3) // 03-07, 03-08 (23h), 03-09
	frozen, available := asOf.Add(24*time.Hour), asOf.Add(-time.Hour)

	seedOwnerSale(t, a1, "1", "10", mustUTC(t, "2026-03-08T05:00:00Z"), asOf)          // 03-08 start; available_at = as_of → available
	seedOwnerSale(t, a1, "2", "20", mustUTC(t, "2026-03-09T03:59:59.999999Z"), frozen) // last instant of 03-08
	seedOwnerSale(t, a1, "4", "40", mustUTC(t, "2026-03-09T04:00:00Z"), frozen)        // 03-09 start
	e4Event, e4 := seedOwnerSale(t, a1, "0.5", "5", mustUTC(t, "2026-03-07T12:00:00Z"), available)
	seedOwnerSale(t, a1, "0.25", "2.5", mustUTC(t, "2026-03-07T13:00:00Z"), frozen)            // 03-07 partly frozen
	seedReverse(t, ownerA, e4, &e4Event, "0.5", mustUTC(t, "2026-03-09T10:00:00Z"), available) // reverse two days later
	seedOwnerSale(t, a1, "0", "3", mustUTC(t, "2026-03-09T11:00:00Z"), frozen)                 // zero earning: nothing
	seedOwnerSale(t, a1, "8", "80", mustUTC(t, "2026-03-07T04:59:59.999999Z"), frozen)         // 03-06 local: out
	seedOwnerSale(t, a1, "16", "160", mustUTC(t, "2026-03-10T04:00:00Z"), frozen)              // 03-10 local: out
	_, oldA2 := seedOwnerSale(t, a2, "3", "30", mustUTC(t, "2026-03-01T12:00:00Z"), frozen)
	seedReverse(t, ownerA, oldA2, nil, "3", mustUTC(t, "2026-03-08T20:00:00Z"), frozen) // NULL event id, sale outside the window
	seedConvert(t, ownerA, "0.1", mustUTC(t, "2026-03-08T12:00:00Z"))
	seedOwnerSale(t, b1, "7", "70", mustUTC(t, "2026-03-08T12:00:00Z"), frozen)

	got, err := repo.DailyEarnings(ctx, service.OwnerEarningDailyQuery{OwnerUserID: ownerA, Days: days, AsOf: asOf})
	require.NoError(t, err)
	requireDaily(t, []dailyWant{
		{"2026-03-09", a1.account, 1, "40", "3.5", "4", "-0.5"},
		{"2026-03-08", a1.account, 2, "30", "3", "2", "1"},
		{"2026-03-08", a2.account, 0, "0", "-3", "-3", "0"},
		{"2026-03-07", a1.account, 2, "7.5", "0.75", "0.25", "0.5"},
	}, got)

	gotB, err := repo.DailyEarnings(ctx, service.OwnerEarningDailyQuery{OwnerUserID: ownerB, Days: days, AsOf: asOf})
	require.NoError(t, err)
	requireDaily(t, []dailyWant{{"2026-03-08", b1.account, 1, "70", "7", "7", "0"}}, gotB)

	// A 25-hour day; both of its boundaries.
	autumnAsOf := mustUTC(t, "2026-11-02T18:00:00Z")
	autumn := service.OwnerEarningDays(autumnAsOf, ny, 2)                      // 11-01 (25h), 11-02
	seedOwnerSale(t, a2, "1", "1", mustUTC(t, "2026-11-01T04:00:00Z"), frozen) // 11-01 start
	seedOwnerSale(t, a2, "1", "1", mustUTC(t, "2026-11-02T04:30:00Z"), frozen) // 23:30 EST on 11-01
	seedOwnerSale(t, a2, "1", "1", mustUTC(t, "2026-11-02T05:00:00Z"), frozen) // 11-02 start
	seedOwnerSale(t, a2, "1", "1", mustUTC(t, "2026-11-01T03:59:59Z"), frozen) // 10-31 local: out
	got, err = repo.DailyEarnings(ctx, service.OwnerEarningDailyQuery{OwnerUserID: ownerA, Days: autumn, AsOf: autumnAsOf})
	require.NoError(t, err)
	requireDaily(t, []dailyWant{
		{"2026-11-02", a2.account, 1, "1", "1", "0", "1"},
		{"2026-11-01", a2.account, 2, "2", "2", "0", "2"},
	}, got)

	// A skipped local midnight (America/Sao_Paulo, 2018-11-04 00:00 → 01:00):
	// 02:30Z is still 23:30 on 11-03 locally.
	saoPaulo, err := time.LoadLocation("America/Sao_Paulo")
	require.NoError(t, err)
	gapAsOf := mustUTC(t, "2018-11-04T15:00:00Z")
	seedOwnerSale(t, a2, "1", "1", mustUTC(t, "2018-11-04T02:30:00Z"), frozen)
	seedOwnerSale(t, a2, "2", "2", mustUTC(t, "2018-11-04T03:00:00Z"), frozen)
	got, err = repo.DailyEarnings(ctx, service.OwnerEarningDailyQuery{OwnerUserID: ownerA, Days: service.OwnerEarningDays(gapAsOf, saoPaulo, 2), AsOf: gapAsOf})
	require.NoError(t, err)
	requireDaily(t, []dailyWant{
		{"2018-11-04", a2.account, 1, "2", "2", "2", "0"},
		{"2018-11-03", a2.account, 1, "1", "1", "1", "0"},
	}, got)

	// Nothing in range: an empty (non-nil) list.
	empty, err := repo.DailyEarnings(ctx, service.OwnerEarningDailyQuery{OwnerUserID: ownerA,
		Days: service.OwnerEarningDays(mustUTC(t, "2020-01-10T00:00:00Z"), ny, 3), AsOf: asOf})
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)

	// Guards: no "every owner" form, no gaps.
	_, err = repo.DailyEarnings(ctx, service.OwnerEarningDailyQuery{OwnerUserID: 0, Days: days, AsOf: asOf})
	require.Error(t, err)
	_, err = repo.DailyEarnings(ctx, service.OwnerEarningDailyQuery{OwnerUserID: ownerA, Days: []service.OwnerEarningDay{days[0], days[2]}, AsOf: asOf})
	require.Error(t, err)
}

// Through the service with the real clock: an unknown timezone falls back
// to the server timezone (UTC in this harness), a real one moves the day
// boundaries.
func TestOwnerEarningDailyServiceTimezoneFallback(t *testing.T) {
	ctx := context.Background()
	f := newMktFixture(t)
	owner := f.user(0)
	buyer := f.user(100)
	key := f.key(buyer)
	sale := saleOf(f, owner, buyer, key)
	todayUTC := time.Now().UTC().Truncate(24 * time.Hour)
	later := time.Now().Add(30 * 24 * time.Hour)
	// 01:00 UTC today and 23:00 UTC yesterday: two UTC days, one New York day.
	seedOwnerSale(t, sale, "1", "1", todayUTC.Add(time.Hour), later)
	seedOwnerSale(t, sale, "2", "2", todayUTC.Add(-time.Hour), later)
	svc := service.NewOwnerEarningService(newEarningRepo(), nil, nil, nil)

	for tz, wantRows := range map[string]int{"": 2, "Mars/Olympus": 2, "UTC": 2, "America/New_York": 1} {
		view, err := svc.Daily(ctx, owner, "3", tz)
		require.NoError(t, err, tz)
		require.Len(t, view.Items, wantRows, "%q: %+v", tz, view.Items)
		total := 0
		for _, item := range view.Items {
			require.Equal(t, sale.account, item.AccountID)
			total += int(item.Sales)
			require.Equal(t, item.Amount, item.FrozenAmount, "frozen until later")
			require.Equal(t, "0", item.AvailableAmount)
		}
		require.Equal(t, 2, total, tz)
	}
	view, err := svc.Daily(ctx, owner, "1", "UTC")
	require.NoError(t, err)
	if !time.Now().UTC().Truncate(24 * time.Hour).Equal(todayUTC) {
		t.Skip("crossed UTC midnight during the test; the days=1 check needs one UTC day")
	}
	require.Len(t, view.Items, 1, "days=1 is the local today")
	require.Equal(t, todayUTC.Format("2006-01-02"), view.Items[0].Date)
	require.Equal(t, "1", view.Items[0].Amount)
}

// ---- ask rank ----

// Rank among the candidates of the tier: listed with an ask on a live,
// active, schedulable, unpaused account; equal asks share a place; the
// ranked listing must be the asking owner's and a candidate itself.
func TestOwnerAskRankCandidates(t *testing.T) {
	ctx := context.Background()
	f := newMktFixture(t)
	cleanupListings(t, f)
	ownerA, ownerB := f.user(0), f.user(0)
	me, _ := f.account(ownerA)
	accounts := make([]int64, 10)
	for i := range accounts {
		accounts[i], _ = f.account(ownerB)
	}
	c2, c3, c4, c5, c6, c7, c8, c9, c10 := accounts[2], accounts[3], accounts[4], accounts[5], accounts[6], accounts[7], accounts[8], accounts[9], accounts[1]
	group := int64(880_000_000) + me
	other := group + 1
	ask := func(v string) *string { return &v }
	seedListing(t, me, ownerA, service.MarketListingStatusListed, &group, ask("0.05"))
	seedListing(t, c2, ownerB, service.MarketListingStatusListed, &group, ask("0.04"))
	seedListing(t, c3, ownerB, service.MarketListingStatusListed, &group, ask("0.0500")) // tie with me
	seedListing(t, c4, ownerB, service.MarketListingStatusListed, &group, ask("0.03"))   // unschedulable
	seedListing(t, c5, ownerB, service.MarketListingStatusListed, &group, ask("0.02"))   // deleted
	seedListing(t, c6, ownerB, service.MarketListingStatusListed, &group, ask("0.01"))   // status error
	seedListing(t, c7, ownerB, service.MarketListingStatusListed, &group, ask("0.01"))   // owner paused
	seedListing(t, c8, ownerB, service.MarketListingStatusListed, &other, ask("0.01"))   // other tier
	seedListing(t, c9, ownerB, service.MarketListingStatusUnlisted, &group, ask("0.01")) // not listed
	seedListing(t, c10, ownerB, service.MarketListingStatusListed, &group, nil)          // fixed price
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := integrationDB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	exec("UPDATE accounts SET schedulable = FALSE WHERE id = $1", c4)
	exec("UPDATE accounts SET deleted_at = NOW() WHERE id = $1", c5)
	exec("UPDATE accounts SET status = 'error' WHERE id = $1", c6)
	exec("UPDATE accounts SET owner_paused_at = NOW() WHERE id = $1", c7)

	repo := newMarketListingRepository(testEntClient(t), integrationDB, nil)
	rank := func(owner, account int64) *service.MarketAskRank {
		t.Helper()
		r, err := repo.OwnerAskRank(ctx, owner, account)
		require.NoError(t, err)
		return r
	}
	require.Equal(t, &service.MarketAskRank{Rank: 2, Total: 3, Version: 1}, rank(ownerA, me))
	require.Equal(t, &service.MarketAskRank{Rank: 2, Total: 3, Version: 1}, rank(ownerB, c3), "equal asks share a place")
	require.Equal(t, &service.MarketAskRank{Rank: 1, Total: 3, Version: 1}, rank(ownerB, c2))
	require.Equal(t, &service.MarketAskRank{Rank: 1, Total: 1, Version: 1}, rank(ownerB, c8), "alone in its tier")

	require.Nil(t, rank(ownerB, me), "another owner's account")
	require.Nil(t, rank(ownerA, c2), "not the asker's account")
	require.Nil(t, rank(0, me))
	for _, notCandidate := range []int64{c4, c5, c6, c7, c9, c10} {
		require.Nil(t, rank(ownerB, notCandidate), notCandidate)
	}

	// The ranked account paused / not listed / revoked / owner cleared.
	exec("UPDATE accounts SET owner_paused_at = NOW() WHERE id = $1", me)
	require.Nil(t, rank(ownerA, me), "paused")
	require.Equal(t, &service.MarketAskRank{Rank: 2, Total: 2, Version: 1}, rank(ownerB, c3), "a paused account is no competitor")
	exec("UPDATE accounts SET owner_paused_at = NULL WHERE id = $1", me)
	seedListing(t, me, ownerA, service.MarketListingStatusUnlisted, &group, nil)
	require.Nil(t, rank(ownerA, me), "unlisted")
	seedListing(t, me, ownerA, service.MarketListingStatusRevoked, nil, nil)
	require.Nil(t, rank(ownerA, me), "revoked")
	seedListing(t, me, ownerA, service.MarketListingStatusListed, &group, ask("0.045"))
	require.Equal(t, &service.MarketAskRank{Rank: 2, Total: 3, Version: 1}, rank(ownerA, me))
	require.Equal(t, &service.MarketAskRank{Rank: 3, Total: 3, Version: 1}, rank(ownerB, c3))
	exec("UPDATE accounts SET owner_user_id = NULL WHERE id = $1", me)
	require.Nil(t, rank(ownerA, me), "owner cleared")
	exec("UPDATE accounts SET owner_user_id = $2 WHERE id = $1", me, ownerA)
	seedListing(t, me, ownerB, service.MarketListingStatusListed, &group, ask("0.045"))
	require.Nil(t, rank(ownerA, me), "the listing row is another owner's")
	seedListing(t, me, ownerA, service.MarketListingStatusListed, &group, ask("0.045"))

	// The rank names the listing version it was computed for.
	exec("UPDATE account_market_listings SET version = version + 1 WHERE account_id = $1", me)
	require.Equal(t, &service.MarketAskRank{Rank: 2, Total: 3, Version: 2}, rank(ownerA, me))

	// The owner view through the real repository carries the rank.
	svc := service.NewMarketListingService(repo, NewSettingRepository(testEntClient(t)))
	view, err := svc.OwnerGet(ctx, ownerA, me)
	require.NoError(t, err)
	require.NotNil(t, view.AskRank)
	require.Equal(t, int64(2), *view.AskRank)
	require.Equal(t, int64(3), *view.AskRankTotal)
	require.Len(t, view.OwnerShareRate, 6)
}
