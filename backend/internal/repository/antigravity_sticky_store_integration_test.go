//go:build integration

package repository

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type AntigravityStickyStoreSuite struct {
	IntegrationRedisSuite
	store service.AntigravityStickyStore
}

func (s *AntigravityStickyStoreSuite) SetupTest() {
	s.IntegrationRedisSuite.SetupTest()
	s.store = NewAntigravityStickyStore(s.rdb)
}

func (s *AntigravityStickyStoreSuite) TestAtomicClaimConfirmClearAndReplaceStale() {
	groupID := int64(7)
	keyID := int64(19)
	otherKeyID := int64(20)
	sess := "cascade-xyz"

	// 1. Initial claim sets pending with 120s TTL.
	claim, err := s.store.ClaimPendingNX(s.ctx, groupID, keyID, sess, 101, "tok-1", service.AntigravityStickyPendingTTL)
	require.NoError(s.T(), err)
	require.Equal(s.T(), service.AntigravityStickyClaimClaimed, claim.Status)
	require.Equal(s.T(), int64(101), claim.AccountID)
	pttl, err := s.rdb.PTTL(s.ctx, antigravityStickyPendingKey(groupID, keyID, sess)).Result()
	require.NoError(s.T(), err)
	require.Greater(s.T(), pttl, 100*time.Second)
	require.LessOrEqual(s.T(), pttl, 120*time.Second)

	// 2. Concurrent request sees pending (does not overwrite).
	claim2, err := s.store.ClaimPendingNX(s.ctx, groupID, keyID, sess, 102, "tok-2", service.AntigravityStickyPendingTTL)
	require.NoError(s.T(), err)
	require.Equal(s.T(), service.AntigravityStickyClaimPending, claim2.Status)
	require.Equal(s.T(), int64(101), claim2.AccountID)
	require.Equal(s.T(), "tok-1", claim2.OwnerToken)

	// 3. Different API key is completely isolated.
	claimOther, err := s.store.ClaimPendingNX(s.ctx, groupID, otherKeyID, sess, 103, "tok-other", service.AntigravityStickyPendingTTL)
	require.NoError(s.T(), err)
	require.Equal(s.T(), service.AntigravityStickyClaimClaimed, claimOther.Status)
	require.Equal(s.T(), int64(103), claimOther.AccountID)

	// 4. Non-owner cannot confirm or clear.
	ok, err := s.store.ConfirmIfOwner(s.ctx, groupID, keyID, sess, 101, "wrong-tok", service.AntigravityStickyConfirmedTTL)
	require.NoError(s.T(), err)
	require.False(s.T(), ok)
	removed, err := s.store.ClearIfOwner(s.ctx, groupID, keyID, sess, 101, "wrong-tok")
	require.NoError(s.T(), err)
	require.False(s.T(), removed)

	// 5. Owner promotes pending -> confirmed with 3600s TTL.
	ok, err = s.store.ConfirmIfOwner(s.ctx, groupID, keyID, sess, 101, "tok-1", service.AntigravityStickyConfirmedTTL)
	require.NoError(s.T(), err)
	require.True(s.T(), ok)
	cttl, err := s.rdb.PTTL(s.ctx, antigravityStickyConfirmedKey(groupID, keyID, sess)).Result()
	require.NoError(s.T(), err)
	require.Greater(s.T(), cttl, 3500*time.Second)
	require.LessOrEqual(s.T(), cttl, 3600*time.Second)

	// 6. B10: ReplaceStaleConfirmedIfAccount ignores mismatched stale ID and replaces matching stale ID.
	noRep, err := s.store.ReplaceStaleConfirmedIfAccount(s.ctx, groupID, keyID, sess, 999, 104, "tok-4", service.AntigravityStickyPendingTTL)
	require.NoError(s.T(), err)
	require.Equal(s.T(), service.AntigravityStickyClaimConfirmed, noRep.Status)
	require.Equal(s.T(), int64(101), noRep.AccountID)

	rep, err := s.store.ReplaceStaleConfirmedIfAccount(s.ctx, groupID, keyID, sess, 101, 104, "tok-4", service.AntigravityStickyPendingTTL)
	require.NoError(s.T(), err)
	require.Equal(s.T(), service.AntigravityStickyClaimClaimed, rep.Status)
	require.Equal(s.T(), int64(104), rep.AccountID)
	require.Equal(s.T(), "tok-4", rep.OwnerToken)

	// 7. Old owner cannot erase new binding.
	removed, err = s.store.ClearIfOwner(s.ctx, groupID, keyID, sess, 101, "tok-1")
	require.NoError(s.T(), err)
	require.False(s.T(), removed)

	// 8. Control affinity roundtrip.
	require.NoError(s.T(), s.store.SetControlAffinity(s.ctx, groupID, keyID, 104, service.AntigravityControlAffinityTTL))
	affID, found, err := s.store.GetControlAffinity(s.ctx, groupID, keyID)
	require.NoError(s.T(), err)
	require.True(s.T(), found)
	require.Equal(s.T(), int64(104), affID)
}

func TestAntigravityStickyStoreSuite(t *testing.T) {
	suite.Run(t, new(AntigravityStickyStoreSuite))
}
