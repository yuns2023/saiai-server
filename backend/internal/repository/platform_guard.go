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
// Create rejects every unsupported platform, except a marked (agy_v2) oauth
// antigravity account created inside AntigravityOAuthService while the
// antigravity_platform_enabled settings row says exactly "true".
//
// Update forbids moving any account row to or from antigravity, forbids adding
// agy_v2:true to a historical unmarked antigravity row, and forbids changing a
// marked antigravity row away from oauth or stripping its agy_v2 marker.
// Unrelated fields of a legacy unmarked row can still be saved.

func guardAccountPlatformCreate(ctx context.Context, client *dbent.Client, account *service.Account) error {
	if account == nil {
		return service.ErrAccountNilInput
	}
	if account.Platform != service.PlatformAntigravity {
		return service.ValidateSupportedPlatform(account.Platform)
	}
	enabled, err := client.Setting.Query().
		Where(dbsetting.KeyEQ(service.SettingKeyAntigravityPlatformEnabled), dbsetting.ValueEQ("true")).
		Exist(ctx)
	if err != nil {
		return err
	}
	if !enabled {
		return service.ErrPlatformRetired
	}
	if !service.IsAntigravityOAuthCreateContext(ctx) {
		return service.ErrPlatformUnsupported
	}
	if account.Type != service.AccountTypeOAuth || !service.HasAntigravityAccountMarker(account.Credentials) {
		return service.ErrAntigravityAccountNotManageable
	}
	return nil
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

func guardAccountPlatformUpdate(ctx context.Context, client *dbent.Client, id int64, platform, accountType string, credentials map[string]any) error {
	stored, err := client.Account.Query().
		Where(dbaccount.IDEQ(id)).
		Select(dbaccount.FieldPlatform, dbaccount.FieldType, dbaccount.FieldCredentials).
		Only(mixins.SkipSoftDelete(ctx))
	if err != nil {
		if dbent.IsNotFound(err) {
			return service.ValidateSupportedPlatform(platform)
		}
		return err
	}
	if stored.Platform != platform {
		if stored.Platform == service.PlatformAntigravity || platform == service.PlatformAntigravity {
			return service.ErrPlatformUnsupported
		}
		return service.ValidateSupportedPlatform(platform)
	}
	if platform != service.PlatformAntigravity {
		// Unchanged platform keeps legacy rows editable for unrelated fields.
		return nil
	}
	wasMarked := service.HasAntigravityAccountMarker(stored.Credentials)
	nowMarked := service.HasAntigravityAccountMarker(credentials)
	if !wasMarked && nowMarked {
		return service.ErrAntigravityAccountNotManageable
	}
	if wasMarked && (accountType != service.AccountTypeOAuth || !nowMarked) {
		return service.ErrAntigravityAccountNotManageable
	}
	return nil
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
