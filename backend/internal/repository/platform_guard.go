package repository

import (
	"context"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbgroup "github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	dbsetting "github.com/Wei-Shaw/sub2api/ent/setting"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Last line of defense behind the service-layer checks: only supported
// platforms (anthropic, openai) can be newly written to accounts or groups.
// The one exception is a new antigravity group while the
// antigravity_platform_enabled settings row says exactly "true". The row is
// read from the database right before the insert (no process cache); it is
// not locked, so a switch turned off between that read and the insert does
// not stop the insert. Accepted: single-admin site, and the admin turning
// the switch off is the same person creating groups. Antigravity accounts
// stay refused (the OAuth flow of PR-G2 will add its own path).
//
// Create rejects every other platform. Update accepts an unsupported platform
// only when it equals the platform already stored on the row (soft-deleted
// rows included), so unrelated fields of a legacy row can still be saved but
// no row can be moved onto an unsupported platform. No group is moved to or
// from antigravity, whatever the switch says.

func guardPlatformCreate(platform string) error {
	return service.ValidateSupportedPlatform(platform)
}

func guardGroupPlatformCreate(ctx context.Context, client *dbent.Client, platform string) error {
	if platform != service.PlatformAntigravity {
		return service.ValidateSupportedPlatform(platform)
	}
	enabled, err := client.Setting.Query().
		Where(dbsetting.KeyEQ(service.SettingKeyAntigravityPlatformEnabled), dbsetting.ValueEQ("true")).
		Exist(ctx)
	if err != nil {
		return err
	}
	if enabled {
		return nil
	}
	return service.ErrPlatformRetired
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
	stored, err := client.Group.Query().
		Where(dbgroup.IDEQ(id)).
		Select(dbgroup.FieldPlatform).
		Strings(mixins.SkipSoftDelete(ctx))
	if err != nil {
		return err
	}
	if len(stored) == 1 {
		if stored[0] == platform {
			return nil
		}
		if stored[0] == service.PlatformAntigravity || platform == service.PlatformAntigravity {
			return service.ErrAntigravityGroupPlatformChange
		}
	}
	if service.IsSupportedPlatform(platform) {
		return nil
	}
	return service.ValidateSupportedPlatform(platform)
}
