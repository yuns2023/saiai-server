//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// createRecordingRedeemRepo records Create calls; everything else panics.
type createRecordingRedeemRepo struct {
	RedeemCodeRepository
	created []RedeemCode
}

func (r *createRecordingRedeemRepo) Create(_ context.Context, code *RedeemCode) error {
	code.ID = int64(len(r.created) + 1)
	r.created = append(r.created, *code)
	return nil
}

func TestAdminService_GenerateRedeemCodes_OnePerUserSharesOneBatch(t *testing.T) {
	repo := &createRecordingRedeemRepo{}
	svc := &adminServiceImpl{redeemCodeRepo: repo}

	codes, err := svc.GenerateRedeemCodes(context.Background(), &GenerateRedeemCodesInput{
		Count: 3, Type: RedeemTypeBalance, Value: 5, OnePerUser: true,
	})
	require.NoError(t, err)
	require.Len(t, codes, 3)
	require.NotNil(t, codes[0].BatchID)
	require.NotEmpty(t, *codes[0].BatchID)
	for _, c := range repo.created {
		require.True(t, c.OnePerUser)
		require.NotNil(t, c.BatchID)
		require.Equal(t, *codes[0].BatchID, *c.BatchID)
	}

	again, err := svc.GenerateRedeemCodes(context.Background(), &GenerateRedeemCodesInput{
		Count: 1, Type: RedeemTypeBalance, Value: 5, OnePerUser: true,
	})
	require.NoError(t, err)
	require.NotEqual(t, *codes[0].BatchID, *again[0].BatchID, "each generate request is its own batch")
}

func TestAdminService_GenerateRedeemCodes_NoLimitHasNoBatch(t *testing.T) {
	repo := &createRecordingRedeemRepo{}
	svc := &adminServiceImpl{redeemCodeRepo: repo}

	_, err := svc.GenerateRedeemCodes(context.Background(), &GenerateRedeemCodesInput{Count: 2, Type: RedeemTypeBalance, Value: 5})
	require.NoError(t, err)
	for _, c := range repo.created {
		require.False(t, c.OnePerUser)
		require.Nil(t, c.BatchID)
	}
}

func TestAdminService_GenerateRedeemCodes_OnePerUserRefusedForInvitation(t *testing.T) {
	repo := &createRecordingRedeemRepo{}
	svc := &adminServiceImpl{redeemCodeRepo: repo}

	_, err := svc.GenerateRedeemCodes(context.Background(), &GenerateRedeemCodesInput{Count: 1, Type: RedeemTypeInvitation, OnePerUser: true})
	require.ErrorIs(t, err, ErrRedeemOnePerUserInvitation)
	require.Empty(t, repo.created)
}
