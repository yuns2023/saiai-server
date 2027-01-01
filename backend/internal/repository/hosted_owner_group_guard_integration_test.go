//go:build integration

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// Guarded owner assignment (expect_hosted_group_id): committed rows on real
// connections, hard-deleted in t.Cleanup.

type hostedGroupGuardFixture struct {
	owners   *hostedOwnerRepository
	accounts *accountRepository
	groups   *groupRepository

	x, y             int64 // users
	gx, gy, ordinary int64 // gx/gy: hosted groups of x/y
	accountIDs       []int64
	groupIDs         []int64
	userIDs          []int64
}

func newHostedGroupGuardFixture(t *testing.T) *hostedGroupGuardFixture {
	t.Helper()
	ctx := context.Background()
	client := testEntClient(t)
	accounts := newAccountRepositoryWithSQL(client, integrationDB, nil)
	f := &hostedGroupGuardFixture{
		owners:   &hostedOwnerRepository{db: integrationDB, accounts: accounts},
		accounts: accounts,
		groups:   newGroupRepositoryWithSQL(client, integrationDB),
	}
	suffix := uuid.NewString()
	user := func(tag string) int64 {
		u := mustCreateUser(t, client, &service.User{Email: "guard-" + tag + "-" + suffix + "@example.invalid"})
		f.userIDs = append(f.userIDs, u.ID)
		return u.ID
	}
	group := func(tag string) int64 {
		g := mustCreateGroup(t, client, &service.Group{Name: "guard-" + tag + "-" + suffix, Platform: service.PlatformAnthropic, RateMultiplier: 1})
		f.groupIDs = append(f.groupIDs, g.ID)
		return g.ID
	}
	f.x, f.y = user("x"), user("y")
	f.gx, f.gy, f.ordinary = group("gx"), group("gy"), group("ordinary")
	for owner, g := range map[int64]int64{f.x: f.gx, f.y: f.gy} {
		_, err := integrationDB.ExecContext(ctx, "INSERT INTO hosted_owner_groups (user_id, group_id) VALUES ($1, $2)", owner, g)
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		accountIDs, groupIDs, userIDs := pq.Array(f.accountIDs), pq.Array(f.groupIDs), pq.Array(f.userIDs)
		for _, stmt := range []struct {
			q    string
			args []any
		}{
			{"DELETE FROM account_owner_events WHERE account_id = ANY($1)", []any{accountIDs}},
			{"DELETE FROM scheduler_outbox WHERE account_id = ANY($1) OR group_id = ANY($2)", []any{accountIDs, groupIDs}},
			{"DELETE FROM account_groups WHERE account_id = ANY($1) OR group_id = ANY($2)", []any{accountIDs, groupIDs}},
			{"DELETE FROM hosted_owner_groups WHERE user_id = ANY($1) OR group_id = ANY($2)", []any{userIDs, groupIDs}},
			{"DELETE FROM accounts WHERE id = ANY($1)", []any{accountIDs}},
			{"DELETE FROM groups WHERE id = ANY($1)", []any{groupIDs}},
			{"DELETE FROM users WHERE id = ANY($1)", []any{userIDs}},
		} {
			_, _ = integrationDB.ExecContext(bg, stmt.q, stmt.args...)
		}
	})
	return f
}

// account creates an ownerless account bound (source admin) to the groups.
func (f *hostedGroupGuardFixture) account(t *testing.T, groups ...int64) int64 {
	t.Helper()
	acc := mustCreateAccount(t, testEntClient(t), &service.Account{Name: "guard " + uuid.NewString(), Platform: service.PlatformAnthropic, Type: service.AccountTypeSetupToken})
	f.accountIDs = append(f.accountIDs, acc.ID)
	if len(groups) > 0 {
		require.NoError(t, f.accounts.BindGroups(context.Background(), acc.ID, groups))
	}
	return acc.ID
}

func (f *hostedGroupGuardFixture) state(t *testing.T, accountID int64) (sql.NullInt64, int) {
	t.Helper()
	ctx := context.Background()
	var owner sql.NullInt64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT owner_user_id FROM accounts WHERE id = $1", accountID).Scan(&owner))
	var events int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM account_owner_events WHERE account_id = $1", accountID).Scan(&events))
	return owner, events
}

func TestSetAccountOwnerForHostedGroupRules(t *testing.T) {
	ctx := context.Background()
	f := newHostedGroupGuardFixture(t)

	// Happy path: exactly X's hosted group (ordinary groups may coexist).
	ok := f.account(t, f.ordinary, f.gx)
	changed, err := f.owners.SetAccountOwnerForHostedGroup(ctx, ok, f.x, f.gx, 1)
	require.NoError(t, err)
	require.True(t, changed)
	owner, events := f.state(t, ok)
	require.Equal(t, sql.NullInt64{Int64: f.x, Valid: true}, owner)
	require.Equal(t, 1, events)
	// Retried (already X): same verdict, history no-op.
	changed, err = f.owners.SetAccountOwnerForHostedGroup(ctx, ok, f.x, f.gx, 1)
	require.NoError(t, err)
	require.False(t, changed)
	_, events = f.state(t, ok)
	require.Equal(t, 1, events)

	mismatch := []struct {
		name   string
		groups []int64
		owner  int64
		group  int64
	}{
		{"two owners' hosted groups", []int64{f.gx, f.gy}, f.x, f.gx},
		{"expected group not bound", []int64{f.ordinary}, f.x, f.gx},
		{"no binding at all", nil, f.x, f.gx},
		{"group belongs to another user", []int64{f.gx}, f.y, f.gx},
		{"bound to the other owner's group only", []int64{f.gy}, f.x, f.gx},
		{"ordinary group passed as the hosted group", []int64{f.ordinary, f.gx}, f.x, f.ordinary},
	}
	for _, tc := range mismatch {
		acc := f.account(t, tc.groups...)
		_, err := f.owners.SetAccountOwnerForHostedGroup(ctx, acc, tc.owner, tc.group, 1)
		require.ErrorIs(t, err, service.ErrHostedGroupOwnerMismatch, tc.name)
		owner, events := f.state(t, acc)
		require.False(t, owner.Valid, tc.name)
		require.Zero(t, events, tc.name+": no event on a mismatch")
	}

	// Only admin bindings count: a market listing row (source='market') in
	// another owner's hosted group does not block, and one in X's group alone
	// is not a binding to it.
	market := func(acc, group int64) {
		t.Helper()
		_, err := integrationDB.ExecContext(ctx, `INSERT INTO account_groups (account_id, group_id, priority, created_at, source)
			VALUES ($1, $2, 1, NOW(), 'market')`, acc, group)
		require.NoError(t, err)
	}
	withMarket := f.account(t, f.gx)
	market(withMarket, f.gy)
	changed, err = f.owners.SetAccountOwnerForHostedGroup(ctx, withMarket, f.x, f.gx, 1)
	require.NoError(t, err)
	require.True(t, changed)
	_, events = f.state(t, withMarket)
	require.Equal(t, 1, events)
	marketOnly := f.account(t)
	market(marketOnly, f.gx)
	_, err = f.owners.SetAccountOwnerForHostedGroup(ctx, marketOnly, f.x, f.gx, 1)
	require.ErrorIs(t, err, service.ErrHostedGroupOwnerMismatch)
	owner, events = f.state(t, marketOnly)
	require.False(t, owner.Valid)
	require.Zero(t, events)

	// Only live groups count: a binding left on a soft-deleted hosted group
	// neither matches nor blocks.
	z := mustCreateUser(t, testEntClient(t), &service.User{Email: "guard-z-" + uuid.NewString() + "@example.invalid"})
	f.userIDs = append(f.userIDs, z.ID)
	gz := mustCreateGroup(t, testEntClient(t), &service.Group{Name: "guard-gz-" + uuid.NewString(), Platform: service.PlatformAnthropic, RateMultiplier: 1})
	f.groupIDs = append(f.groupIDs, gz.ID)
	_, err = integrationDB.ExecContext(ctx, "INSERT INTO hosted_owner_groups (user_id, group_id) VALUES ($1, $2)", z.ID, gz.ID)
	require.NoError(t, err)
	leftoverOnly := f.account(t, gz.ID)
	leftoverBeside := f.account(t, f.gx, gz.ID)
	_, err = integrationDB.ExecContext(ctx, "UPDATE groups SET deleted_at = NOW() WHERE id = $1", gz.ID)
	require.NoError(t, err)
	_, err = f.owners.SetAccountOwnerForHostedGroup(ctx, leftoverOnly, z.ID, gz.ID, 1)
	require.ErrorIs(t, err, service.ErrHostedGroupOwnerMismatch, "a soft-deleted hosted group never matches")
	owner, events = f.state(t, leftoverOnly)
	require.False(t, owner.Valid)
	require.Zero(t, events)
	changed, err = f.owners.SetAccountOwnerForHostedGroup(ctx, leftoverBeside, f.x, f.gx, 1)
	require.NoError(t, err, "a leftover binding on a soft-deleted hosted group does not block")
	require.True(t, changed)

	// The history rules still apply after the check: once Y's, the account
	// cannot go to X even when it sits in X's hosted group only.
	history := f.account(t, f.gx)
	_, err = f.owners.SetAccountOwner(ctx, history, &f.y, 1)
	require.NoError(t, err)
	_, err = f.owners.SetAccountOwner(ctx, history, nil, 1)
	require.NoError(t, err)
	_, err = f.owners.SetAccountOwnerForHostedGroup(ctx, history, f.x, f.gx, 1)
	require.ErrorIs(t, err, service.ErrAccountOwnerTransferForbidden)
	_, events = f.state(t, history)
	require.Equal(t, 2, events)

	_, err = f.owners.SetAccountOwnerForHostedGroup(ctx, f.accountIDs[0]+10_000_000, f.x, f.gx, 1)
	require.ErrorIs(t, err, service.ErrAccountNotFound)

	// Without the parameter the manual assignment keeps its semantics: no
	// group check at all.
	manual := f.account(t, f.gx, f.gy)
	changed, err = f.owners.SetAccountOwner(ctx, manual, &f.x, 1)
	require.NoError(t, err)
	require.True(t, changed)
	owner, events = f.state(t, manual)
	require.Equal(t, sql.NullInt64{Int64: f.x, Valid: true}, owner)
	require.Equal(t, 1, events)
}

// holder is a second connection's open transaction.
type holder struct {
	tx  *sql.Tx
	pid int64
}

func beginHolder(t *testing.T) *holder {
	t.Helper()
	tx, err := integrationDB.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	h := &holder{tx: tx}
	require.NoError(t, tx.QueryRowContext(context.Background(), "SELECT pg_backend_pid()").Scan(&h.pid))
	return h
}

func (h *holder) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	_, err := h.tx.ExecContext(context.Background(), q, args...)
	require.NoError(t, err)
}

// waitBlockedBy waits until some backend is waiting on a lock the holder
// holds, and checks the operation has not returned meanwhile.
func waitBlockedBy(t *testing.T, h *holder, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case err := <-done:
			t.Fatalf("operation finished while the holder still had its locks (err=%v)", err)
		default:
		}
		var waiting int
		require.NoError(t, integrationDB.QueryRowContext(context.Background(),
			"SELECT COUNT(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))", h.pid).Scan(&waiting))
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("operation never waited on the holder's locks")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func finish(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("operation did not finish after the holder ended")
		return nil
	}
}

// A binding change in flight when the owner is set: the guarded assignment
// waits for it and judges the committed result (409, nothing written).
func TestSetAccountOwnerForHostedGroupSeesConcurrentBindingChanges(t *testing.T) {
	ctx := context.Background()

	t.Run("original binding removed under the account lock", func(t *testing.T) {
		f := newHostedGroupGuardFixture(t)
		acc := f.account(t, f.gx)
		h := beginHolder(t)
		// BindGroups' order: account row lock, then the admin rows.
		h.exec(t, "SELECT 1 FROM accounts WHERE id = $1 FOR NO KEY UPDATE", acc)
		h.exec(t, "DELETE FROM account_groups WHERE account_id = $1 AND source = 'admin'", acc)
		h.exec(t, "INSERT INTO account_groups (account_id, group_id, priority, created_at) VALUES ($1, $2, 1, NOW())", acc, f.ordinary)
		done := make(chan error, 1)
		go func() { _, err := f.owners.SetAccountOwnerForHostedGroup(ctx, acc, f.x, f.gx, 1); done <- err }()
		waitBlockedBy(t, h, done)
		require.NoError(t, h.tx.Commit())
		require.ErrorIs(t, finish(t, done), service.ErrHostedGroupOwnerMismatch)
		owner, events := f.state(t, acc)
		require.False(t, owner.Valid)
		require.Zero(t, events)
	})

	t.Run("original binding removed by a group clear without the account lock", func(t *testing.T) {
		f := newHostedGroupGuardFixture(t)
		acc := f.account(t, f.gx)
		h := beginHolder(t)
		// DeleteAccountGroupsByGroupID's statement (it takes no account lock):
		// the row lock on the binding is what the guard waits for.
		h.exec(t, "DELETE FROM account_groups WHERE group_id = $1 AND source = 'admin'", f.gx)
		done := make(chan error, 1)
		go func() { _, err := f.owners.SetAccountOwnerForHostedGroup(ctx, acc, f.x, f.gx, 1); done <- err }()
		waitBlockedBy(t, h, done)
		require.NoError(t, h.tx.Commit())
		require.ErrorIs(t, finish(t, done), service.ErrHostedGroupOwnerMismatch)
		owner, events := f.state(t, acc)
		require.False(t, owner.Valid)
		require.Zero(t, events)
	})

	t.Run("second owner's hosted group added under the account lock", func(t *testing.T) {
		f := newHostedGroupGuardFixture(t)
		acc := f.account(t, f.gx)
		h := beginHolder(t)
		h.exec(t, "SELECT 1 FROM accounts WHERE id = $1 FOR NO KEY UPDATE", acc)
		h.exec(t, "INSERT INTO account_groups (account_id, group_id, priority, created_at) VALUES ($1, $2, 2, NOW())", acc, f.gy)
		done := make(chan error, 1)
		go func() { _, err := f.owners.SetAccountOwnerForHostedGroup(ctx, acc, f.x, f.gx, 1); done <- err }()
		waitBlockedBy(t, h, done)
		require.NoError(t, h.tx.Commit())
		require.ErrorIs(t, finish(t, done), service.ErrHostedGroupOwnerMismatch)
		owner, events := f.state(t, acc)
		require.False(t, owner.Valid)
		require.Zero(t, events)
	})

	t.Run("a soft delete of the group in flight is waited for", func(t *testing.T) {
		f := newHostedGroupGuardFixture(t)
		acc := f.account(t, f.gx)
		h := beginHolder(t)
		// A group soft delete (the row UPDATE) not committed yet.
		h.exec(t, "UPDATE groups SET deleted_at = NOW() WHERE id = $1", f.gx)
		done := make(chan error, 1)
		go func() { _, err := f.owners.SetAccountOwnerForHostedGroup(ctx, acc, f.x, f.gx, 1); done <- err }()
		waitBlockedBy(t, h, done)
		require.NoError(t, h.tx.Commit())
		require.ErrorIs(t, finish(t, done), service.ErrHostedGroupOwnerMismatch)
		owner, events := f.state(t, acc)
		require.False(t, owner.Valid)
		require.Zero(t, events)
	})

	t.Run("a mapping change waits for the guarded assignment", func(t *testing.T) {
		f := newHostedGroupGuardFixture(t)
		acc := f.account(t, f.gx)
		h := beginHolder(t)
		// ensureHostedOwnerGroup moves X's mapping to a new group: the guard
		// reads X's mapping row FOR SHARE, so in flight it is waited for.
		fresh := mustCreateGroup(t, testEntClient(t), &service.Group{Name: "guard-fresh-" + uuid.NewString(), Platform: service.PlatformAnthropic, RateMultiplier: 1})
		f.groupIDs = append(f.groupIDs, fresh.ID)
		h.exec(t, `INSERT INTO hosted_owner_groups (user_id, platform, group_id) VALUES ($1, $2, $3)
			ON CONFLICT (user_id, platform) DO UPDATE SET group_id = EXCLUDED.group_id, updated_at = NOW()`, f.x, service.PlatformAnthropic, fresh.ID)
		done := make(chan error, 1)
		go func() { _, err := f.owners.SetAccountOwnerForHostedGroup(ctx, acc, f.x, f.gx, 1); done <- err }()
		waitBlockedBy(t, h, done)
		require.NoError(t, h.tx.Commit())
		require.ErrorIs(t, finish(t, done), service.ErrHostedGroupOwnerMismatch)
		_, events := f.state(t, acc)
		require.Zero(t, events)
	})
}

// The guard locks the mapping before the bindings, so it cannot close a wait
// cycle with an approval (mapping, then group) and a group delete (group,
// then its bindings) running at the same time.
func TestSetAccountOwnerForHostedGroupNoDeadlockWithApprovalAndGroupDelete(t *testing.T) {
	ctx := context.Background()
	f := newHostedGroupGuardFixture(t)
	acc := f.account(t, f.gx)

	approval := beginHolder(t)
	approval.exec(t, "SELECT group_id FROM hosted_owner_groups WHERE user_id = $1 AND platform = $2 FOR UPDATE", f.x, service.PlatformAnthropic)
	groupDelete := beginHolder(t)
	groupDelete.exec(t, "SELECT id FROM groups WHERE id = $1 FOR UPDATE", f.gx)

	guard := make(chan error, 1)
	go func() { _, err := f.owners.SetAccountOwnerForHostedGroup(ctx, acc, f.x, f.gx, 1); guard <- err }()
	waitBlockedBy(t, approval, guard)

	approvalNext := make(chan error, 1)
	go func() {
		_, err := approval.tx.ExecContext(ctx, "SELECT id FROM groups WHERE id = $1 FOR UPDATE", f.gx)
		approvalNext <- err
	}()
	waitBlockedBy(t, groupDelete, approvalNext)

	// The group delete removes the bindings: nothing of them is held by the guard.
	_, err := groupDelete.tx.ExecContext(ctx, "DELETE FROM account_groups WHERE group_id = $1", f.gx)
	require.NoError(t, err)
	require.NoError(t, groupDelete.tx.Commit())
	require.NoError(t, finish(t, approvalNext))
	require.NoError(t, approval.tx.Commit())

	require.ErrorIs(t, finish(t, guard), service.ErrHostedGroupOwnerMismatch)
	_, events := f.state(t, acc)
	require.Zero(t, events)
}

// Every writer that adds admin bindings of an existing account takes the
// account row lock first, so it cannot slip a hosted binding in between the
// guard's check and its commit.
func TestAdminBindingWritersTakeTheAccountRowLock(t *testing.T) {
	ctx := context.Background()
	writers := map[string]func(f *hostedGroupGuardFixture, acc int64) error{
		"BindGroups": func(f *hostedGroupGuardFixture, acc int64) error {
			return f.accounts.BindGroups(ctx, acc, []int64{f.gx, f.gy})
		},
		"BindAccountsToGroup": func(f *hostedGroupGuardFixture, acc int64) error {
			return f.groups.BindAccountsToGroup(ctx, f.gy, []int64{acc})
		},
		"AddToGroup": func(f *hostedGroupGuardFixture, acc int64) error {
			return f.accounts.AddToGroup(ctx, acc, f.gy, 2)
		},
	}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			f := newHostedGroupGuardFixture(t)
			acc := f.account(t, f.gx)
			h := beginHolder(t)
			// What the guarded assignment holds while it checks and writes.
			h.exec(t, "SELECT 1 FROM accounts WHERE id = $1 FOR NO KEY UPDATE", acc)
			done := make(chan error, 1)
			go func() { done <- write(f, acc) }()
			waitBlockedBy(t, h, done)
			require.NoError(t, h.tx.Rollback())
			require.NoError(t, finish(t, done))
			var bound bool
			require.NoError(t, integrationDB.QueryRowContext(ctx,
				"SELECT EXISTS (SELECT 1 FROM account_groups WHERE account_id = $1 AND group_id = $2 AND source = 'admin')", acc, f.gy).Scan(&bound))
			require.True(t, bound)
		})
	}

	// BindAccountsToGroup still fails on an id with no account row (foreign
	// key), as before the lock.
	f := newHostedGroupGuardFixture(t)
	acc := f.account(t)
	require.Error(t, f.groups.BindAccountsToGroup(ctx, f.ordinary, []int64{acc, acc + 10_000_000}))
	require.NoError(t, f.groups.BindAccountsToGroup(ctx, f.ordinary, []int64{acc, acc}))
}

func TestListHostedGroupOwners(t *testing.T) {
	ctx := context.Background()
	f := newHostedGroupGuardFixture(t)
	owners, err := f.owners.ListHostedGroupOwners(ctx, []int64{f.gx, f.gy, f.ordinary})
	require.NoError(t, err)
	require.Len(t, owners, 2)
	require.Equal(t, f.x, owners[f.gx].UserID)
	require.Equal(t, f.y, owners[f.gy].UserID)
	require.Contains(t, owners[f.gx].Email, "guard-x-")
	require.NotContains(t, owners, f.ordinary)
	empty, err := f.owners.ListHostedGroupOwners(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, empty)
}
