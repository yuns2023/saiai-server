//go:build integration

package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

type denyFixture struct {
	accounts *accountRepository
	keys     *apiKeyRepository
	userIDs  []int64
	keyIDs   []int64
	accIDs   []int64
}

func newDenyFixture(t *testing.T) *denyFixture {
	t.Helper()
	f := &denyFixture{
		accounts: newAccountRepositoryWithSQL(integrationEntClient, integrationDB, nil),
		keys:     newAPIKeyRepositoryWithSQL(integrationEntClient, integrationDB),
	}
	t.Cleanup(func() {
		bg := context.Background()
		// Hard deletes (raw SQL bypasses the soft-delete mixin); the deny rows
		// go with them through ON DELETE CASCADE.
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM scheduler_outbox WHERE account_id = ANY($1)", pq.Array(f.accIDs))
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM accounts WHERE id = ANY($1)", pq.Array(f.accIDs))
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM api_keys WHERE id = ANY($1)", pq.Array(f.keyIDs))
		_, _ = integrationDB.ExecContext(bg, "DELETE FROM users WHERE id = ANY($1)", pq.Array(f.userIDs))
	})
	return f
}

func (f *denyFixture) user(t *testing.T) int64 {
	t.Helper()
	u := mustCreateUser(t, integrationEntClient, &service.User{Email: "deny-" + uuid.NewString() + "@example.invalid"})
	f.userIDs = append(f.userIDs, u.ID)
	return u.ID
}

func (f *denyFixture) key(t *testing.T, userID int64) *service.APIKey {
	t.Helper()
	k := mustCreateApiKey(t, integrationEntClient, &service.APIKey{UserID: userID, Key: "sk-deny-" + uuid.NewString(), Name: "deny"})
	f.keyIDs = append(f.keyIDs, k.ID)
	return k
}

func (f *denyFixture) account(t *testing.T) int64 {
	t.Helper()
	a := mustCreateAccount(t, integrationEntClient, &service.Account{Name: "deny " + uuid.NewString(), Platform: service.PlatformOpenAI,
		Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "x"}})
	f.accIDs = append(f.accIDs, a.ID)
	return a.ID
}

func (f *denyFixture) save(t *testing.T, accountID int64, deny service.AccountDenyListUpdate) *service.AccountDenyListChange {
	t.Helper()
	_, change, err := f.accounts.UpdateLockedWithDenyLists(context.Background(), accountID, func(*service.Account) error { return nil }, deny)
	require.NoError(t, err)
	return change
}

func denyRows(t *testing.T, table, column string, accountID int64) []int64 {
	t.Helper()
	ids, err := queryInt64s(context.Background(), integrationDB, "SELECT "+column+" FROM "+table+" WHERE account_id = $1 ORDER BY 1", accountID)
	require.NoError(t, err)
	if ids == nil {
		ids = []int64{}
	}
	return ids
}

func ids(v ...int64) *[]int64 { return &v }

func TestAccountDenyListAdminWriteSemantics(t *testing.T) {
	ctx := context.Background()
	f := newDenyFixture(t)
	acc := f.account(t)
	u1, u2, u3 := f.user(t), f.user(t), f.user(t)
	k1, k2 := f.key(t, u1), f.key(t, u2)

	// Replace both lists.
	change := f.save(t, acc, service.AccountDenyListUpdate{UserIDs: ids(u1, u2, u2), APIKeyIDs: ids(k1.ID)})
	require.ElementsMatch(t, []int64{u1, u2}, change.UserIDs)
	require.Equal(t, []int64{k1.ID}, change.APIKeyIDs)
	require.ElementsMatch(t, []int64{u1, u2}, denyRows(t, "account_denied_users", "user_id", acc))

	// nil = unchanged: only the key list is written; change lists old ∪ new keys only.
	change = f.save(t, acc, service.AccountDenyListUpdate{APIKeyIDs: ids(k2.ID)})
	require.Nil(t, change.UserIDs)
	require.ElementsMatch(t, []int64{k1.ID, k2.ID}, change.APIKeyIDs)
	require.ElementsMatch(t, []int64{u1, u2}, denyRows(t, "account_denied_users", "user_id", acc))
	require.Equal(t, []int64{k2.ID}, denyRows(t, "account_denied_api_keys", "api_key_id", acc))

	// Re-saving the same list still reports it (re-invalidation).
	change = f.save(t, acc, service.AccountDenyListUpdate{UserIDs: ids(u1, u2)})
	require.ElementsMatch(t, []int64{u1, u2}, change.UserIDs)

	// A soft-deleted user's row is kept (hidden) across a replace and a clear.
	_, err := integrationDB.ExecContext(ctx, "UPDATE users SET deleted_at = NOW() WHERE id = $1", u2)
	require.NoError(t, err)
	lists, err := f.accounts.GetAccountDenyLists(ctx, acc)
	require.NoError(t, err)
	require.Equal(t, []int64{u1}, lists.UserIDs, "soft-deleted user hidden")
	require.Equal(t, []service.CarpoolAPIKeyRef{{ID: k2.ID, UserID: u2, Name: "deny"}}, lists.APIKeys)
	f.save(t, acc, service.AccountDenyListUpdate{UserIDs: ids(u3)})
	require.ElementsMatch(t, []int64{u2, u3}, denyRows(t, "account_denied_users", "user_id", acc))
	change = f.save(t, acc, service.AccountDenyListUpdate{UserIDs: ids()})
	require.ElementsMatch(t, []int64{u2, u3}, change.UserIDs)
	require.Equal(t, []int64{u2}, denyRows(t, "account_denied_users", "user_id", acc))

	counts, err := f.accounts.CountAccountDenyLists(ctx, []int64{acc, acc + 1_000_000})
	require.NoError(t, err)
	require.Equal(t, map[int64]service.AccountDenyListCounts{acc: {Users: 0, APIKeys: 1}}, counts)

	// Submitting a soft-deleted or missing ID fails the whole save, nothing written.
	_, _, err = f.accounts.UpdateLockedWithDenyLists(ctx, acc, func(a *service.Account) error { a.Name = "must-not-commit"; return nil },
		service.AccountDenyListUpdate{UserIDs: ids(u2)})
	require.ErrorIs(t, err, service.ErrInvalidAccountDeniedUsers)
	_, _, err = f.accounts.UpdateLockedWithDenyLists(ctx, acc, func(*service.Account) error { return nil },
		service.AccountDenyListUpdate{APIKeyIDs: ids(k1.ID + 1_000_000)})
	require.ErrorIs(t, err, service.ErrInvalidAccountDeniedAPIKeys)
	got, err := f.accounts.GetByID(ctx, acc)
	require.NoError(t, err)
	require.NotEqual(t, "must-not-commit", got.Name, "the account row rolled back with the deny write")
}

// Every generic writer goes through accountRepository.Update / UpdateLocked;
// none of them may touch the deny rows.
func TestAccountDenyListSurvivesGenericWrites(t *testing.T) {
	ctx := context.Background()
	f := newDenyFixture(t)
	acc := f.account(t)
	u1 := f.user(t)
	k1 := f.key(t, u1)
	f.save(t, acc, service.AccountDenyListUpdate{UserIDs: ids(u1), APIKeyIDs: ids(k1.ID)})

	stale, err := f.accounts.GetByID(ctx, acc)
	require.NoError(t, err)
	stale.Name = "whole-row write"
	require.NoError(t, f.accounts.Update(ctx, stale))
	_, err = f.accounts.UpdateLocked(ctx, acc, func(a *service.Account) error { a.Notes = nil; return nil })
	require.NoError(t, err)
	require.NoError(t, f.accounts.UpdateExtra(ctx, acc, map[string]any{"k": "v"}))

	require.Equal(t, []int64{u1}, denyRows(t, "account_denied_users", "user_id", acc))
	require.Equal(t, []int64{k1.ID}, denyRows(t, "account_denied_api_keys", "api_key_id", acc))
}

func TestGetByKeyForAuthLoadsDenySets(t *testing.T) {
	ctx := context.Background()
	f := newDenyFixture(t)
	a1, a2, a3 := f.account(t), f.account(t), f.account(t)
	owner, other := f.user(t), f.user(t)
	key := f.key(t, owner)
	sibling := f.key(t, owner)
	otherKey := f.key(t, other)

	loaded, err := f.keys.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.True(t, loaded.AccountDenyLoaded)
	require.Equal(t, []int64{}, loaded.UserDeniedAccountIDs, "loaded, empty")
	require.Equal(t, []int64{}, loaded.KeyDeniedAccountIDs)

	f.save(t, a3, service.AccountDenyListUpdate{UserIDs: ids(owner)})
	f.save(t, a1, service.AccountDenyListUpdate{UserIDs: ids(owner), APIKeyIDs: ids(key.ID, otherKey.ID)})
	f.save(t, a2, service.AccountDenyListUpdate{APIKeyIDs: ids(key.ID)})

	loaded, err = f.keys.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.Equal(t, []int64{a1, a3}, loaded.UserDeniedAccountIDs)
	require.Equal(t, []int64{a1, a2}, loaded.KeyDeniedAccountIDs)

	loaded, err = f.keys.GetByKeyForAuth(ctx, sibling.Key)
	require.NoError(t, err)
	require.Equal(t, []int64{a1, a3}, loaded.UserDeniedAccountIDs, "user deny covers every key of the user")
	require.Equal(t, []int64{}, loaded.KeyDeniedAccountIDs)

	loaded, err = f.keys.GetByKeyForAuth(ctx, otherKey.Key)
	require.NoError(t, err)
	require.Equal(t, []int64{}, loaded.UserDeniedAccountIDs)
	require.Equal(t, []int64{a1}, loaded.KeyDeniedAccountIDs)

	// A failed deny lookup fails the authentication (never an empty set).
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, _, err = f.keys.loadAccountDenySets(cancelled, owner, key.ID)
	require.Error(t, err)
}

func TestMarketAdmissionChecksDenyListInBothTransactions(t *testing.T) {
	ctx := context.Background()
	f := newMarketFixture(t)
	df := newDenyFixture(t)
	owner, buyer := f.user(t), f.user(t)
	buyerKey := df.key(t, buyer)
	tier := f.group(t, true)
	listedAcc := f.account(t, owner)
	f.configure(t, listedAcc, tier)
	_, err := f.list(listedAcc, owner, tier)
	require.NoError(t, err)

	// Buyer path (AdmitMarket transaction).
	sel := buyerSelection(t, f, listedAcc, tier, owner)
	req := buyerRequest(listedAcc, tier, buyer)
	req.APIKeyID = buyerKey.ID
	df.save(t, listedAcc, service.AccountDenyListUpdate{APIKeyIDs: ids(buyerKey.ID)})
	v := admit(t, f, sel, req)
	require.False(t, v.Admitted)
	require.Equal(t, "account_denied", v.Reason)
	require.Zero(t, admissionCount(t, listedAcc))
	df.save(t, listedAcc, service.AccountDenyListUpdate{APIKeyIDs: ids(), UserIDs: ids(buyer)})
	req = buyerRequest(listedAcc, tier, buyer)
	req.APIKeyID = buyerKey.ID
	require.Equal(t, "account_denied", admit(t, f, sel, req).Reason)
	df.save(t, listedAcc, service.AccountDenyListUpdate{UserIDs: ids()})
	req = buyerRequest(listedAcc, tier, buyer)
	req.APIKeyID = buyerKey.ID
	require.True(t, admit(t, f, sel, req).Admitted)

	// Platform path (read-only checkMarketCandidate transaction).
	platformAcc := f.account(t, 0)
	require.NoError(t, f.accounts.BindGroups(ctx, platformAcc, []int64{tier}))
	platformSel := &service.MarketSelection{Class: service.MarketClassPlatform, AccountID: platformAcc, GroupID: tier, Concurrency: 4}
	platformReq := &service.MarketAdmissionRequest{Class: service.MarketClassPlatform, AccountID: platformAcc, GroupID: tier, AuthUserID: buyer, APIKeyID: buyerKey.ID}
	require.True(t, admit(t, f, platformSel, platformReq).Admitted)
	df.save(t, platformAcc, service.AccountDenyListUpdate{APIKeyIDs: ids(buyerKey.ID)})
	require.Equal(t, "account_denied", admit(t, f, platformSel, platformReq).Reason)
	df.save(t, platformAcc, service.AccountDenyListUpdate{APIKeyIDs: ids(), UserIDs: ids(buyer)})
	require.Equal(t, "account_denied", admit(t, f, platformSel, platformReq).Reason)
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM account_denied_users WHERE account_id = ANY($1)", pq.Array([]int64{listedAcc, platformAcc}))
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM account_denied_api_keys WHERE account_id = ANY($1)", pq.Array([]int64{listedAcc, platformAcc}))
	})
}
