package repository

import (
	"context"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbgroup "github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Last line of defense behind the service-layer checks: only supported
// platforms (anthropic, openai) can be newly written to accounts or groups.
//
// Create rejects every other platform. Update accepts an unsupported platform
// only when it equals the platform already stored on the row (soft-deleted
// rows included), so unrelated fields of a legacy row can still be saved but
// no row can be moved onto an unsupported platform.

func guardPlatformCreate(platform string) error {
	return service.ValidateSupportedPlatform(platform)
}

func guardAccountPlatformUpdate(ctx context.Context, client *dbent.Client, id int64, platform string) error {
	if service.IsSupportedPlatform(platform) {
		return nil
	}
	unchanged, err := client.Account.Query().
		Where(dbaccount.IDEQ(id), dbaccount.PlatformEQ(platform)).
		Exist(mixins.SkipSoftDelete(ctx))
	if err != nil {
		return err
	}
	if unchanged {
		return nil
	}
	return service.ValidateSupportedPlatform(platform)
}

func guardGroupPlatformUpdate(ctx context.Context, client *dbent.Client, id int64, platform string) error {
	if service.IsSupportedPlatform(platform) {
		return nil
	}
	unchanged, err := client.Group.Query().
		Where(dbgroup.IDEQ(id), dbgroup.PlatformEQ(platform)).
		Exist(mixins.SkipSoftDelete(ctx))
	if err != nil {
		return err
	}
	if unchanged {
		return nil
	}
	return service.ValidateSupportedPlatform(platform)
}
