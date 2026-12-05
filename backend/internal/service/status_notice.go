package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// StatusNoticeMaxRunes bounds the public status page notice (plain text).
const StatusNoticeMaxRunes = 500

// StatusNotice is the admin notice of the public status page (setting
// status_notice, JSON). It is shown while [StartsAt, EndsAt) contains now; a
// missing bound is open. Text is plain text: the page renders it escaped.
type StatusNotice struct {
	Text     string     `json:"text"`
	StartsAt *time.Time `json:"starts_at"`
	EndsAt   *time.Time `json:"ends_at"`
}

var (
	ErrStatusNoticeTextRequired = infraerrors.BadRequest("STATUS_NOTICE_TEXT_REQUIRED", "notice text is required")
	ErrStatusNoticeTextTooLong  = infraerrors.BadRequest("STATUS_NOTICE_TEXT_TOO_LONG", fmt.Sprintf("notice text must be at most %d characters", StatusNoticeMaxRunes))
	ErrStatusNoticeTextInvalid  = infraerrors.BadRequest("STATUS_NOTICE_TEXT_INVALID", "notice text must be plain text")
	ErrStatusNoticeWindow       = infraerrors.BadRequest("STATUS_NOTICE_WINDOW_INVALID", "notice start must be before its end")
	// ErrStatusNoticeCorrupt: the stored notice does not decode (the admin
	// page offers to remove it).
	ErrStatusNoticeCorrupt = infraerrors.Conflict("STATUS_NOTICE_CORRUPT", "the stored status page notice is not valid; remove it and publish again")
)

// Normalize trims the text, stores the bounds in UTC (second precision) and
// validates the notice as it will be stored.
func (n *StatusNotice) Normalize() error {
	if n == nil {
		return ErrStatusNoticeTextRequired
	}
	n.Text = strings.TrimSpace(strings.ReplaceAll(n.Text, "\r\n", "\n"))
	if n.Text == "" {
		return ErrStatusNoticeTextRequired
	}
	if !utf8.ValidString(n.Text) {
		return ErrStatusNoticeTextInvalid
	}
	if utf8.RuneCountInString(n.Text) > StatusNoticeMaxRunes {
		return ErrStatusNoticeTextTooLong
	}
	for _, r := range n.Text {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || r == '\u2028' || r == '\u2029') {
			return ErrStatusNoticeTextInvalid
		}
	}
	for _, t := range []**time.Time{&n.StartsAt, &n.EndsAt} {
		if *t != nil {
			v := (*t).UTC().Truncate(time.Second)
			*t = &v
		}
	}
	if n.StartsAt != nil && n.EndsAt != nil && !n.StartsAt.Before(*n.EndsAt) {
		return ErrStatusNoticeWindow
	}
	return nil
}

// EffectiveAt reports whether the notice is shown at now: [StartsAt, EndsAt).
func (n *StatusNotice) EffectiveAt(now time.Time) bool {
	if n == nil || n.Text == "" {
		return false
	}
	if n.StartsAt != nil && now.Before(*n.StartsAt) {
		return false
	}
	if n.EndsAt != nil && !now.Before(*n.EndsAt) {
		return false
	}
	return true
}

// parseStatusNotice decodes the stored setting ("" = no notice). A stored
// value that does not decode or validate is reported as an error.
func parseStatusNotice(raw string) (*StatusNotice, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var n StatusNotice
	if err := json.Unmarshal([]byte(raw), &n); err != nil {
		return nil, fmt.Errorf("decode status notice: %w", err)
	}
	if err := n.Normalize(); err != nil {
		return nil, fmt.Errorf("invalid stored status notice: %w", err)
	}
	return &n, nil
}

// GetStatusNotice returns the stored notice (nil = none), whether or not it
// is currently effective.
func (s *SettingService) GetStatusNotice(ctx context.Context) (*StatusNotice, error) {
	values, err := s.settingRepo.GetMultiple(ctx, []string{SettingKeyStatusNotice})
	if err != nil {
		return nil, fmt.Errorf("get status notice: %w", err)
	}
	n, err := parseStatusNotice(values[SettingKeyStatusNotice])
	if err != nil {
		return nil, ErrStatusNoticeCorrupt.WithCause(err)
	}
	return n, nil
}

// SetStatusNotice validates and stores the notice (its own setting row: an
// ordinary settings save never writes it).
func (s *SettingService) SetStatusNotice(ctx context.Context, n *StatusNotice) (*StatusNotice, error) {
	if n == nil {
		return nil, ErrStatusNoticeTextRequired
	}
	v := *n
	if err := v.Normalize(); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(&v)
	if err != nil {
		return nil, err
	}
	if err := s.settingRepo.Set(ctx, SettingKeyStatusNotice, string(encoded)); err != nil {
		return nil, fmt.Errorf("set status notice: %w", err)
	}
	return &v, nil
}

// ClearStatusNotice removes the notice (stored as "").
func (s *SettingService) ClearStatusNotice(ctx context.Context) error {
	if err := s.settingRepo.Set(ctx, SettingKeyStatusNotice, ""); err != nil {
		return fmt.Errorf("clear status notice: %w", err)
	}
	return nil
}
