package service

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

type RedeemCode struct {
	ID        int64
	Code      string
	Type      string
	Value     float64
	Status    string
	UsedBy    *int64
	UsedAt    *time.Time
	Notes     string
	CreatedAt time.Time

	GroupID      *int64
	ValidityDays int
	// OwnerUserID is the user who generated this invitation code; nil for admin codes.
	OwnerUserID *int64
	// BatchID / OnePerUser (migration 146): codes of one admin generate
	// request with the "one per user" limit share BatchID; a user can redeem
	// at most one code of such a batch. Set at creation only.
	BatchID    *string
	OnePerUser bool

	User  *User
	Group *Group
}

func (r *RedeemCode) IsUsed() bool {
	return r.Status == StatusUsed
}

func (r *RedeemCode) CanUse() bool {
	return r.Status == StatusUnused
}

func GenerateRedeemCode() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
