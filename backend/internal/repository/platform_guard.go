package repository

import (
	"context"
	"database/sql"
	"errors"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbgroup "github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	dbsetting "github.com/Wei-Shaw/sub2api/ent/setting"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Last line of defense behind the service-layer checks: only supported
// platforms (anthropic, openai) can be newly written to accounts or groups,
// except:
//   - a new antigravity group while settings.antigravity_platform_enabled is "true";
//   - a marked (agy_v2) oauth antigravity account created inside
//     AntigravityOAuthService while settings.antigravity_platform_enabled is
//     locked with FOR SHARE and equals "true";
//   - a new grok group while settings.grok_platform_enabled is "true" (FOR SHARE);
//   - a marked (grok_v1) oauth grok account created inside GrokOAuthService
//     while settings.grok_platform_enabled is locked with FOR SHARE and equals "true".
//
// Update forbids moving any account row to or from antigravity or grok,
// forbids adding markers to unmarked rows, and forbids changing marked rows
// away from oauth or stripping their markers. Unrelated fields of a legacy
// unmarked row can still be saved.

func guardAccountPlatformCreate(ctx context.Context, client *dbent.Client, account *service.Account) error {
	if account == nil {
		return service.ErrAccountNilInput
	}
	if account.Platform == service.PlatformAntigravity {
		var val string
		err := scanSingleRow(ctx, client,
			"SELECT value FROM settings WHERE key = $1 FOR SHARE",
			[]any{service.SettingKeyAntigravityPlatformEnabled}, &val)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return service.ErrPlatformRetired
			}
			return err
		}
		if val != "true" {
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
	if account.Platform == service.PlatformGrok {
		var val string
		err := scanSingleRow(ctx, client,
			"SELECT value FROM settings WHERE key = $1 FOR SHARE",
			[]any{service.SettingKeyGrokPlatformEnabled}, &val)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return service.ErrPlatformUnsupported
			}
			return err
		}
		if val != "true" {
			return service.ErrPlatformUnsupported
		}
		if !service.IsGrokOAuthCreateContext(ctx) {
			return service.ErrPlatformUnsupported
		}
		if account.Type != service.AccountTypeOAuth || !service.HasGrokAccountMarker(account.Credentials) {
			return service.ErrGrokAccountNotManageable
		}
		return nil
	}
	return service.ValidateSupportedPlatform(account.Platform)
}

func guardGroupPlatformCreate(ctx context.Context, client *dbent.Client, platform string) error {
	if platform == service.PlatformAntigravity {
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
	if platform == service.PlatformGrok {
		var val string
		err := scanSingleRow(ctx, client,
			"SELECT value FROM settings WHERE key = $1 FOR SHARE",
			[]any{service.SettingKeyGrokPlatformEnabled}, &val)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return service.ErrPlatformUnsupported
			}
			return err
		}
		if val == "true" {
			return nil
		}
		return service.ErrPlatformUnsupported
	}
	return service.ValidateSupportedPlatform(platform)
}

func guardAccountPlatformUpdate(ctx context.Context, client *dbent.Client, id int64, platform, accountType string, credentials map[string]any) error {
	// Fetch only platform first so Claude/OpenAI updates never load credentials JSONB.
	storedPlatform, err := client.Account.Query().
		Where(dbaccount.IDEQ(id)).
		Select(dbaccount.FieldPlatform).
		String(mixins.SkipSoftDelete(ctx))
	if err != nil {
		if dbent.IsNotFound(err) {
			return service.ValidateSupportedPlatform(platform)
		}
		return err
	}
	if storedPlatform != platform {
		if storedPlatform == service.PlatformAntigravity || platform == service.PlatformAntigravity ||
			storedPlatform == service.PlatformGrok || platform == service.PlatformGrok {
			return service.ErrPlatformUnsupported
		}
		return service.ValidateSupportedPlatform(platform)
	}
	if platform != service.PlatformAntigravity && platform != service.PlatformGrok {
		// Unchanged platform keeps legacy rows editable for unrelated fields.
		return nil
	}
	stored, err := client.Account.Query().
		Where(dbaccount.IDEQ(id)).
		Select(dbaccount.FieldType, dbaccount.FieldCredentials).
		Only(mixins.SkipSoftDelete(ctx))
	if err != nil {
		if dbent.IsNotFound(err) {
			return service.ErrAccountNotFound
		}
		return err
	}
	if platform == service.PlatformAntigravity {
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
	wasMarked := service.HasGrokAccountMarker(stored.Credentials)
	nowMarked := service.HasGrokAccountMarker(credentials)
	if !wasMarked && nowMarked {
		return service.ErrGrokAccountNotManageable
	}
	if wasMarked && (accountType != service.AccountTypeOAuth || !nowMarked) {
		return service.ErrGrokAccountNotManageable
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
		if stored[0] == service.PlatformGrok || platform == service.PlatformGrok {
			return service.ErrGrokGroupPlatformChange
		}
	}
	if service.IsSupportedPlatform(platform) {
		return nil
	}
	return service.ValidateSupportedPlatform(platform)
}
