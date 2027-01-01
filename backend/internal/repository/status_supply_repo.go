package repository

import (
	"context"
	"database/sql"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// Status page supply read (service/status_page_service.go): the public ask
// tiers, their 'listed' rows and the facts of the listed accounts, in one
// read-only REPEATABLE READ snapshot (a fixed number of statements, no
// per-account query). Nothing is locked or written.

type statusSupplyRepository struct {
	db *sql.DB
}

// NewStatusSupplyReader serves the public status page.
func NewStatusSupplyReader(sqlDB *sql.DB) service.StatusSupplyReader {
	return &statusSupplyRepository{db: sqlDB}
}

// statusTierPredicate: live free-pricing (ask) market tiers across supported
// market platforms that a new ordinary buyer can pick (public, standard, no
// level requirement); inactive tiers are kept (shown closed). Callers filter
// out platforms whose user-visibility switch is off. Shared with the
// availability section (status_availability_repo.go), with statusTierOrder:
// both list the same tiers in the same order.
const statusTierPredicate = `g.deleted_at IS NULL AND g.platform IN ('anthropic', 'openai', 'antigravity', 'grok')
	AND g.market_tier AND g.market_pricing = 'ask'
	AND NOT g.is_exclusive AND g.subscription_type = 'standard' AND g.required_level_id IS NULL`

// statusTierOrder: the Key form's tier order (sort_order, id).
const statusTierOrder = `g.sort_order ASC, g.id ASC`

func (r *statusSupplyRepository) LoadStatusSupply(ctx context.Context, withListings bool) (*service.StatusSupply, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	out := &service.StatusSupply{}

	rows, err := tx.QueryContext(ctx, `
		SELECT g.id, g.platform, g.name, g.status = 'active', g.market_plan,
			g.market_ask_min::text, g.market_ask_max::text, g.market_ask_step::text
		FROM groups g
		WHERE `+statusTierPredicate+`
		ORDER BY `+statusTierOrder)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var (
			t                  service.StatusSupplyTier
			plan               sql.NullString
			askMin, askMax, st sql.NullString
		)
		if err := rows.Scan(&t.GroupID, &t.Platform, &t.Name, &t.Active, &plan, &askMin, &askMax, &st); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if !service.IsGroupPlatformUserVisible(t.Platform) {
			continue
		}
		if plan.Valid {
			v := plan.String
			t.Plan = &v
		}
		lo, hi, step := marketRateFromNull(askMin), marketRateFromNull(askMax), marketRateFromNull(st)
		if lo != nil && hi != nil && step != nil {
			t.AskRange = &service.MarketAskRange{Min: *lo, Max: *hi, Step: *step}
		}
		out.Tiers = append(out.Tiers, t)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// Maintenance: the tier list is all that is needed.
	if !withListings || len(out.Tiers) == 0 {
		return out, nil
	}
	// The tiers are known now: a failure below leaves them unknown instead
	// of failing the whole page.
	// A switch read as off is a confirmed close; an unread one is not.
	if out.MarketEnabled, err = marketSettingTrueTx(ctx, tx, service.SettingKeyMarketEnabled, false); err == nil && out.MarketEnabled {
		out.FreePricingEnabled, err = marketSettingTrueTx(ctx, tx, service.SettingKeyMarketFreePricingEnabled, false)
	}
	if err != nil {
		out.MarketEnabled, out.FreePricingEnabled = false, false
		out.SwitchesUnread = true
		out.ListingsReadError = err
		return out, nil
	}
	// Market or free pricing off: every tier is closed, no listings needed.
	if !out.MarketEnabled || !out.FreePricingEnabled {
		return out, nil
	}

	if err := loadStatusListings(ctx, tx, out); err != nil {
		for i := range out.Tiers {
			out.Tiers[i].Listings = nil
		}
		out.ListingsReadError = err
	}
	return out, nil
}

// loadStatusListings reads the listed rows of out's tiers and the facts of
// their accounts into out.
func loadStatusListings(ctx context.Context, tx *sql.Tx, out *service.StatusSupply) error {
	index := make(map[int64]int, len(out.Tiers))
	for i, t := range out.Tiers {
		index[t.GroupID] = i
	}
	// The listed rows of these tiers, with the facts the buyer admission
	// reads next to the account row (membership source, owner status, latest
	// owner event).
	groupIDs := make([]int64, 0, len(out.Tiers))
	for _, t := range out.Tiers {
		groupIDs = append(groupIDs, t.GroupID)
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT l.selected_group_id, l.account_id, l.owner_user_id, l.plan, l.ask_rate::text,
			EXISTS (SELECT 1 FROM account_groups ag
				WHERE ag.account_id = l.account_id AND ag.group_id = l.selected_group_id AND ag.source = 'market'),
			(SELECT u.status FROM users u WHERE u.id = l.owner_user_id AND u.deleted_at IS NULL),
			(SELECT e.new_owner_user_id FROM account_owner_events e
				WHERE e.account_id = l.account_id ORDER BY e.id DESC LIMIT 1)
		FROM account_market_listings l
		WHERE l.status = 'listed' AND l.selected_group_id = ANY($1)
		ORDER BY l.selected_group_id, l.account_id`, pq.Array(groupIDs))
	if err != nil {
		return err
	}
	var (
		refs       []statusListingRef
		accountIDs []int64
	)
	for rows.Next() {
		var (
			groupID    int64
			l          service.StatusSupplyListing
			plan, ask  sql.NullString
			ownerState sql.NullString
			eventOwner sql.NullInt64
		)
		if err := rows.Scan(&groupID, &l.AccountID, &l.ListingOwnerUserID, &plan, &ask, &l.MarketMember, &ownerState, &eventOwner); err != nil {
			_ = rows.Close()
			return err
		}
		if plan.Valid {
			v := plan.String
			l.ListingPlan = &v
		}
		l.AskRate = marketRateFromNull(ask)
		l.OwnerUserStatus = ownerState.String
		if eventOwner.Valid {
			v := eventOwner.Int64
			l.LatestOwnerEventOwner = &v
		}
		ti, ok := index[groupID]
		if !ok {
			continue
		}
		refs = append(refs, statusListingRef{tier: ti, listing: len(out.Tiers[ti].Listings)})
		out.Tiers[ti].Listings = append(out.Tiers[ti].Listings, l)
		accountIDs = append(accountIDs, l.AccountID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(accountIDs) == 0 {
		return nil
	}

	// The live listed accounts (same columns as the admission's account
	// read, plus the window start of the window-cost check). The listings
	// are known: if this read fails they stay (each unknown), so a tier
	// with no listing is still closed.
	if err := loadStatusAccounts(ctx, tx, out, refs, accountIDs); err != nil {
		for _, rf := range refs {
			l := &out.Tiers[rf.tier].Listings[rf.listing]
			l.Account = nil
			l.AccountUnreadable = true
		}
	}
	return nil
}

type statusListingRef struct{ tier, listing int }

func loadStatusAccounts(ctx context.Context, tx *sql.Tx, out *service.StatusSupply, refs []statusListingRef, accountIDs []int64) error {
	rows, err := tx.QueryContext(ctx,
		"SELECT "+marketAccountColumns+", session_window_start FROM accounts WHERE id = ANY($1) AND deleted_at IS NULL", pq.Array(accountIDs))
	if err != nil {
		return err
	}
	accounts := make(map[int64]*service.Account, len(accountIDs))
	undecodable := map[int64]bool{}
	for rows.Next() {
		var (
			row         marketAccountRow
			windowStart sql.NullTime
		)
		if err := rows.Scan(append(row.dest(), &windowStart)...); err != nil {
			_ = rows.Close()
			return err
		}
		a, err := row.account()
		if err != nil {
			// One account's stored JSON does not decode: that account is
			// unknown, the rest of the check goes on.
			undecodable[row.a.ID] = true
			continue
		}
		if windowStart.Valid {
			v := windowStart.Time
			a.SessionWindowStart = &v
		}
		accounts[a.ID] = a
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, rf := range refs {
		l := &out.Tiers[rf.tier].Listings[rf.listing]
		l.Account = accounts[l.AccountID]
		l.AccountUnreadable = undecodable[l.AccountID]
	}
	return nil
}
