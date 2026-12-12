package repository

import (
	"context"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/cryptopaycredit"
	"github.com/Wei-Shaw/sub2api/ent/redeemcode"
	"github.com/Wei-Shaw/sub2api/ent/redeemcodepurchase"
	"github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

type redeemCodeRepository struct {
	client *dbent.Client
}

func NewRedeemCodeRepository(client *dbent.Client) service.RedeemCodeRepository {
	return &redeemCodeRepository{client: client}
}

func (r *redeemCodeRepository) Create(ctx context.Context, code *service.RedeemCode) error {
	// Joins the caller's transaction when there is one, so an admin record
	// commits or rolls back together with the change it describes.
	client := clientFromContext(ctx, r.client)
	created, err := client.RedeemCode.Create().
		SetCode(code.Code).
		SetType(code.Type).
		SetValue(code.Value).
		SetStatus(code.Status).
		SetNotes(code.Notes).
		SetValidityDays(code.ValidityDays).
		SetNillableUsedBy(code.UsedBy).
		SetNillableUsedAt(code.UsedAt).
		SetNillableGroupID(code.GroupID).
		SetNillableBatchID(code.BatchID).
		SetOnePerUser(code.OnePerUser).
		Save(ctx)
	if err == nil {
		code.ID = created.ID
		code.CreatedAt = created.CreatedAt
	}
	return err
}

func (r *redeemCodeRepository) CreateBatch(ctx context.Context, codes []service.RedeemCode) error {
	if len(codes) == 0 {
		return nil
	}

	builders := make([]*dbent.RedeemCodeCreate, 0, len(codes))
	for i := range codes {
		c := &codes[i]
		b := r.client.RedeemCode.Create().
			SetCode(c.Code).
			SetType(c.Type).
			SetValue(c.Value).
			SetStatus(c.Status).
			SetNotes(c.Notes).
			SetValidityDays(c.ValidityDays).
			SetNillableUsedBy(c.UsedBy).
			SetNillableUsedAt(c.UsedAt).
			SetNillableGroupID(c.GroupID).
			SetNillableBatchID(c.BatchID).
			SetOnePerUser(c.OnePerUser)
		builders = append(builders, b)
	}

	return r.client.RedeemCode.CreateBulk(builders...).Exec(ctx)
}

func (r *redeemCodeRepository) GetByID(ctx context.Context, id int64) (*service.RedeemCode, error) {
	m, err := r.client.RedeemCode.Query().
		Where(redeemcode.IDEQ(id)).
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, service.ErrRedeemCodeNotFound
		}
		return nil, err
	}
	return redeemCodeEntityToService(m), nil
}

func (r *redeemCodeRepository) GetByCode(ctx context.Context, code string) (*service.RedeemCode, error) {
	m, err := r.client.RedeemCode.Query().
		Where(redeemcode.CodeEQ(code)).
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, service.ErrRedeemCodeNotFound
		}
		return nil, err
	}
	return redeemCodeEntityToService(m), nil
}

// redeemCodeBatchClaimIndex is the partial unique index of migration 146.
const redeemCodeBatchClaimIndex = "redeem_codes_batch_claim_once"

func (r *redeemCodeRepository) Delete(ctx context.Context, id int64) error {
	// The claim guard is part of the DELETE, so a code redeemed between the
	// caller's checks and this statement is never removed.
	affected, err := r.client.RedeemCode.Delete().Where(
		redeemcode.IDEQ(id),
		redeemcode.Not(redeemcode.And(redeemcode.OnePerUser(true), redeemcode.UsedByNotNil())),
	).Exec(ctx)
	if err != nil {
		return err
	}
	if affected == 0 {
		claimed, err := r.client.RedeemCode.Query().Where(
			redeemcode.IDEQ(id), redeemcode.OnePerUser(true), redeemcode.UsedByNotNil(),
		).Exist(ctx)
		if err != nil {
			return err
		}
		if claimed {
			return service.ErrRedeemCodeClaimImmutable
		}
	}
	return nil
}

func (r *redeemCodeRepository) SetStatus(ctx context.Context, id int64, status string) error {
	client := clientFromContext(ctx, r.client)
	affected, err := client.RedeemCode.Update().
		Where(redeemcode.IDEQ(id)).
		SetStatus(status).
		Save(ctx)
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrRedeemCodeNotFound
	}
	return nil
}

func (r *redeemCodeRepository) HasBatchClaim(ctx context.Context, batchID string, userID int64) (bool, error) {
	client := clientFromContext(ctx, r.client)
	return client.RedeemCode.Query().Where(
		redeemcode.BatchIDEQ(batchID),
		redeemcode.OnePerUser(true),
		redeemcode.UsedByEQ(userID),
	).Exist(ctx)
}

func (r *redeemCodeRepository) List(ctx context.Context, params pagination.PaginationParams) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	return r.ListWithFilters(ctx, params, "", "", "")
}

func (r *redeemCodeRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, codeType, status, search string) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	q := r.client.RedeemCode.Query()

	if codeType != "" {
		q = q.Where(redeemcode.TypeEQ(codeType))
	}
	if status != "" {
		q = q.Where(redeemcode.StatusEQ(status))
	}
	if search != "" {
		q = q.Where(
			redeemcode.Or(
				redeemcode.CodeContainsFold(search),
				redeemcode.HasUserWith(user.EmailContainsFold(search)),
				redeemcode.BatchIDEQ(search),
			),
		)
	}

	total, err := q.Count(ctx)
	if err != nil {
		return nil, nil, err
	}

	codes, err := q.
		WithUser().
		WithGroup().
		Offset(params.Offset()).
		Limit(params.Limit()).
		Order(dbent.Desc(redeemcode.FieldID)).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}

	outCodes := redeemCodeEntitiesToService(codes)

	return outCodes, paginationResultFromTotal(int64(total), params), nil
}

func (r *redeemCodeRepository) Update(ctx context.Context, code *service.RedeemCode) error {
	up := r.client.RedeemCode.UpdateOneID(code.ID).
		SetCode(code.Code).
		SetType(code.Type).
		SetValue(code.Value).
		SetStatus(code.Status).
		SetNotes(code.Notes).
		SetValidityDays(code.ValidityDays)

	if code.UsedBy != nil {
		up.SetUsedBy(*code.UsedBy)
	} else {
		up.ClearUsedBy()
	}
	if code.UsedAt != nil {
		up.SetUsedAt(*code.UsedAt)
	} else {
		up.ClearUsedAt()
	}
	if code.GroupID != nil {
		up.SetGroupID(*code.GroupID)
	} else {
		up.ClearGroupID()
	}

	updated, err := up.Save(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return service.ErrRedeemCodeNotFound
		}
		return err
	}
	code.CreatedAt = updated.CreatedAt
	return nil
}

func (r *redeemCodeRepository) Use(ctx context.Context, id, userID int64) error {
	now := time.Now()
	client := clientFromContext(ctx, r.client)
	affected, err := client.RedeemCode.Update().
		Where(redeemcode.IDEQ(id), redeemcode.StatusEQ(service.StatusUnused)).
		SetStatus(service.StatusUsed).
		SetUsedBy(userID).
		SetUsedAt(now).
		Save(ctx)
	if err != nil {
		if isUniqueViolation(err, redeemCodeBatchClaimIndex) {
			return service.ErrRedeemBatchAlreadyClaimed
		}
		return err
	}
	if affected == 0 {
		return service.ErrRedeemCodeUsed
	}
	return nil
}

func (r *redeemCodeRepository) ListByUser(ctx context.Context, userID int64, limit int) ([]service.RedeemCode, error) {
	if limit <= 0 {
		limit = 10
	}

	codes, err := r.client.RedeemCode.Query().
		Where(redeemcode.UsedByEQ(userID)).
		WithGroup().
		Order(dbent.Desc(redeemcode.FieldUsedAt)).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}

	return redeemCodeEntitiesToService(codes), nil
}

// ListByUserPaginated returns paginated balance/concurrency history for a user.
// Supports optional type filter (e.g. "balance", "admin_balance", "concurrency", "admin_concurrency", "subscription").
func (r *redeemCodeRepository) ListByUserPaginated(ctx context.Context, userID int64, params pagination.PaginationParams, codeType string) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	q := r.client.RedeemCode.Query().
		Where(redeemcode.UsedByEQ(userID))

	// Optional type filter
	if codeType != "" {
		q = q.Where(redeemcode.TypeEQ(codeType))
	}

	total, err := q.Count(ctx)
	if err != nil {
		return nil, nil, err
	}

	codes, err := q.
		WithGroup().
		Offset(params.Offset()).
		Limit(params.Limit()).
		Order(dbent.Desc(redeemcode.FieldUsedAt)).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}

	return redeemCodeEntitiesToService(codes), paginationResultFromTotal(int64(total), params), nil
}

func (r *redeemCodeRepository) IsPurchased(ctx context.Context, id int64) (bool, error) {
	return clientFromContext(ctx, r.client).RedeemCodePurchase.Query().
		Where(redeemcodepurchase.RedeemCodeIDEQ(id)).
		Exist(ctx)
}

// SumPositiveBalanceByUser returns the user's total recharged amount: positive balance/admin_balance
// codes the user redeemed plus credited stablecoin top-ups. Native payment orders are not added
// separately: fulfilling an order redeems a balance code for it, which the code sum already counts.
// Codes bought by users with their balance are not recharges, whoever redeemed them.
func (r *redeemCodeRepository) SumPositiveBalanceByUser(ctx context.Context, userID int64) (float64, error) {
	codes, err := scanSum(ctx, r.client.RedeemCode.Query().
		Where(
			redeemcode.UsedByEQ(userID),
			redeemcode.ValueGT(0),
			redeemcode.TypeIn("balance", "admin_balance"),
			redeemCodeNotPurchased(),
		).
		Aggregate(dbent.As(dbent.Sum(redeemcode.FieldValue), "sum")))
	if err != nil {
		return 0, err
	}
	crypto, err := scanSum(ctx, creditedCryptoTopUps(r.client, userID).
		Aggregate(dbent.As(dbent.Sum(cryptopaycredit.FieldAmount), "sum")))
	if err != nil {
		return 0, err
	}
	// Both sums stay exact decimals; the interface's float64 is produced once, here.
	return codes.Add(crypto).InexactFloat64(), nil
}

// creditedCryptoTopUps selects the user's stablecoin top-ups that reached the balance. A
// crypto_pay_credits row is written only in the transaction that adds its amount to users.balance
// (CryptoPayService.creditDeposit); observed, finalized-but-uncredited, held and orphaned deposits
// have none. Crypto credits create no redeem code or payment order, so adding them to code- or
// order-based checks never counts one top-up twice.
func creditedCryptoTopUps(client *dbent.Client, userID int64) *dbent.CryptoPayCreditQuery {
	return client.CryptoPayCredit.Query().Where(
		cryptopaycredit.UserIDEQ(userID),
		cryptopaycredit.AmountGT(decimal.Zero),
	)
}

// scanSum runs a single numeric "sum" aggregate without going through float64; an empty set
// (SQL NULL) is 0.
func scanSum(ctx context.Context, sel interface {
	Scan(context.Context, any) error
}) (decimal.Decimal, error) {
	var result []struct {
		Sum decimal.NullDecimal `json:"sum"`
	}
	if err := sel.Scan(ctx, &result); err != nil {
		return decimal.Zero, err
	}
	if len(result) == 0 || !result[0].Sum.Valid {
		return decimal.Zero, nil
	}
	return result[0].Sum.Decimal, nil
}

func redeemCodeEntityToService(m *dbent.RedeemCode) *service.RedeemCode {
	if m == nil {
		return nil
	}
	out := &service.RedeemCode{
		ID:           m.ID,
		Code:         m.Code,
		Type:         m.Type,
		Value:        m.Value,
		Status:       m.Status,
		UsedBy:       m.UsedBy,
		UsedAt:       m.UsedAt,
		Notes:        derefString(m.Notes),
		CreatedAt:    m.CreatedAt,
		GroupID:      m.GroupID,
		ValidityDays: m.ValidityDays,
		OwnerUserID:  m.OwnerUserID,
		BatchID:      m.BatchID,
		OnePerUser:   m.OnePerUser,
	}
	if m.Edges.User != nil {
		out.User = userEntityToService(m.Edges.User)
	}
	if m.Edges.Group != nil {
		out.Group = groupEntityToService(m.Edges.Group)
	}
	return out
}

func redeemCodeEntitiesToService(models []*dbent.RedeemCode) []service.RedeemCode {
	out := make([]service.RedeemCode, 0, len(models))
	for i := range models {
		if s := redeemCodeEntityToService(models[i]); s != nil {
			out = append(out, *s)
		}
	}
	return out
}
