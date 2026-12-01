//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// Unimplemented embedded methods panic: a call that should not happen fails.
type hostedGroupGuardRepoStub struct {
	HostedOwnerRepository
	exists     bool
	guardErr   error
	guardCalls [][4]int64
	plainCalls int
	lookups    int
}

func (r *hostedGroupGuardRepoStub) UserExists(context.Context, int64) (bool, error) {
	return r.exists, nil
}
func (r *hostedGroupGuardRepoStub) GetUserEmails(context.Context, []int64) (map[int64]string, error) {
	return map[int64]string{5: "x@example.invalid"}, nil
}
func (r *hostedGroupGuardRepoStub) SetAccountOwner(context.Context, int64, *int64, int64) (bool, error) {
	r.plainCalls++
	return true, nil
}
func (r *hostedGroupGuardRepoStub) SetAccountOwnerForHostedGroup(_ context.Context, accountID, ownerUserID, groupID, adminUserID int64) (bool, error) {
	r.guardCalls = append(r.guardCalls, [4]int64{accountID, ownerUserID, groupID, adminUserID})
	return r.guardErr == nil, r.guardErr
}
func (r *hostedGroupGuardRepoStub) ListHostedGroupOwners(context.Context, []int64) (map[int64]HostedGroupOwner, error) {
	r.lookups++
	return map[int64]HostedGroupOwner{}, nil
}

func TestSetAccountOwnerForHostedGroupService(t *testing.T) {
	ctx := context.Background()
	repo := &hostedGroupGuardRepoStub{exists: true}
	svc := NewHostedOwnerService(repo, nil)

	change, err := svc.SetAccountOwnerForHostedGroup(ctx, 12, 5, 9, 1)
	require.NoError(t, err)
	require.Equal(t, [][4]int64{{12, 5, 9, 1}}, repo.guardCalls)
	require.Zero(t, repo.plainCalls)
	require.Equal(t, int64(5), *change.OwnerUserID)
	require.Equal(t, "x@example.invalid", *change.OwnerEmail)

	repo.guardErr = ErrHostedGroupOwnerMismatch
	_, err = svc.SetAccountOwnerForHostedGroup(ctx, 12, 5, 9, 1)
	require.ErrorIs(t, err, ErrHostedGroupOwnerMismatch)
	require.Zero(t, repo.plainCalls, "never falls back to the unguarded write")

	for _, tc := range []struct {
		account, owner, group int64
		want                  error
	}{
		{12, 5, 0, ErrHostedOwnerInvalidExpectGroup},
		{12, 5, -1, ErrHostedOwnerInvalidExpectGroup},
		{12, 0, 9, ErrHostedOwnerInvalidOwnerID},
		{0, 5, 9, ErrAccountNotFound},
	} {
		_, err := svc.SetAccountOwnerForHostedGroup(ctx, tc.account, tc.owner, tc.group, 1)
		require.ErrorIs(t, err, tc.want)
	}
	repo.exists = false
	_, err = svc.SetAccountOwnerForHostedGroup(ctx, 12, 5, 9, 1)
	require.ErrorIs(t, err, ErrUserNotFound)
	require.Len(t, repo.guardCalls, 2, "invalid input never reaches the repository")

	// The unguarded assignment is unchanged.
	repo.exists = true
	owner := int64(5)
	_, err = svc.SetAccountOwner(ctx, 12, &owner, 1)
	require.NoError(t, err)
	require.Equal(t, 1, repo.plainCalls)
	require.Len(t, repo.guardCalls, 2)

	owners, err := svc.HostedGroupOwners(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, owners)
	require.Zero(t, repo.lookups, "no ids, no query")
}
