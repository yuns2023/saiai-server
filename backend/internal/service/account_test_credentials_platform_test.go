//go:build unit

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountServiceTestCredentialsRefusesRetiredAndUnknownPlatforms(t *testing.T) {
	repo := &mockAccountRepoBasic{accountsByID: map[int64]*Account{
		1: {ID: 1, Platform: PlatformAnthropic},
		2: {ID: 2, Platform: PlatformOpenAI},
		3: {ID: 3, Platform: PlatformGemini},
		4: {ID: 4, Platform: PlatformAntigravity},
		5: {ID: 5, Platform: PlatformSora},
		6: {ID: 6, Platform: "future-platform"},
	}}
	svc := &AccountService{accountRepo: repo}
	ctx := context.Background()

	require.NoError(t, svc.TestCredentials(ctx, 1))
	require.NoError(t, svc.TestCredentials(ctx, 2))
	for _, id := range []int64{3, 4, 5} {
		err := svc.TestCredentials(ctx, id)
		require.True(t, errors.Is(err, ErrPlatformRetired), "account %d: %v", id, err)
	}
	err := svc.TestCredentials(ctx, 6)
	require.True(t, errors.Is(err, ErrPlatformUnsupported), "unknown platform: %v", err)
	require.False(t, errors.Is(err, ErrPlatformRetired))
}
