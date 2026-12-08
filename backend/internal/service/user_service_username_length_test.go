//go:build unit

package service

import (
	"context"
	"strings"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

// users.username is VARCHAR(100) characters: 100 CJK characters are fine,
// 101 is a 400 with a stable reason (it used to be an ent validator 500 from
// 34 CJK characters on).
func TestUpdateProfile_UsernameRuneLimit(t *testing.T) {
	ctx := context.Background()
	users := newSocialUserRepo()
	u := &User{Email: "len@example.com", Status: StatusActive}
	require.NoError(t, users.Create(ctx, u))
	us := NewUserService(users, nil, nil)

	ok := strings.Repeat("中", MaxUsernameRunes)
	got, err := us.UpdateProfile(ctx, u.ID, UpdateProfileRequest{Username: &ok})
	require.NoError(t, err)
	require.Equal(t, ok, got.Username)

	tooLong := ok + "中"
	_, err = us.UpdateProfile(ctx, u.ID, UpdateProfileRequest{Username: &tooLong})
	require.ErrorIs(t, err, ErrUsernameTooLong)
	require.Equal(t, "USERNAME_TOO_LONG", infraerrors.Reason(err))
	require.Equal(t, "100", infraerrors.FromError(err).Metadata["max"])
}
