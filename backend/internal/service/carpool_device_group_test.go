package service

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type platformStateHarness struct {
	now       int64
	scans     int
	timeCalls int
	items     []*CarpoolDeviceRecord
}

func (h *platformStateHarness) apply(t *testing.T, record *CarpoolDeviceRecord, in *CarpoolPlatformInput) {
	t.Helper()
	require.NoError(t, ApplyCarpoolPlatformState(record, in,
		func() (int64, error) { h.timeCalls++; return h.now, nil },
		func() ([]*CarpoolDeviceRecord, error) { h.scans++; return h.items, nil }))
}

func macARM(major string) *CarpoolPlatformInput {
	if major == "" {
		return &CarpoolPlatformInput{Family: "macos", Arch: "arm64"}
	}
	return &CarpoolPlatformInput{Family: "macos", Arch: "arm64", SelfReport: true, Major: major}
}

func TestCarpoolPlatformState_BorrowOnceAndSelfWins(t *testing.T) {
	// Case 1: A self-reported 15; C (legacy, no platform fields) borrows it;
	// D (explicit none) stays empty; D then self-reports.
	h := &platformStateHarness{now: 1000}
	a := &CarpoolDeviceRecord{DeviceKey: "a"}
	h.apply(t, a, macARM("15"))
	require.Equal(t, CarpoolPlatformSourceSelf, a.PlatformSource)
	require.Equal(t, int64(1000), a.PlatformSelfAt)
	require.Equal(t, 0, h.scans)

	c := &CarpoolDeviceRecord{DeviceKey: "c"}
	d := &CarpoolDeviceRecord{DeviceKey: "d", PlatformFamily: "macos", PlatformArch: "arm64", PlatformSource: CarpoolPlatformSourceNone}
	h.items = []*CarpoolDeviceRecord{a, c, d}
	h.apply(t, c, macARM(""))
	require.Equal(t, "15", c.PlatformMajor)
	require.Equal(t, CarpoolPlatformSourceBorrowed, c.PlatformSource)
	require.Equal(t, 1, h.scans)
	key, ok := CarpoolPlatformGroupKey(c)
	require.True(t, ok)
	require.Equal(t, "macos|15|arm64", key)

	h.apply(t, d, macARM(""))
	require.Equal(t, "", d.PlatformMajor)
	require.Equal(t, CarpoolPlatformSourceNone, d.PlatformSource)
	require.Equal(t, 1, h.scans, "a decided device never scans again")
	key, _ = CarpoolPlatformGroupKey(d)
	require.Equal(t, "macos||arm64", key)

	// Borrowed is fixed: a later self-report of A does not move C.
	h.now = 2000
	h.apply(t, a, macARM("26"))
	h.apply(t, c, macARM(""))
	require.Equal(t, "15", c.PlatformMajor)

	h.now = 3000
	h.apply(t, d, macARM("26"))
	require.Equal(t, CarpoolPlatformSourceSelf, d.PlatformSource)
	require.Equal(t, "26", d.PlatformMajor)
	require.Equal(t, int64(3000), d.PlatformSelfAt)
}

func TestCarpoolPlatformState_RedecideOnlyOnExplicitPlatformChange(t *testing.T) {
	// Case 2.
	h := &platformStateHarness{now: 1}
	a := &CarpoolDeviceRecord{DeviceKey: "a", PlatformFamily: "macos", PlatformArch: "arm64", PlatformMajor: "15", PlatformSource: CarpoolPlatformSourceSelf, PlatformSelfAt: 5}
	b := &CarpoolDeviceRecord{DeviceKey: "b", PlatformFamily: "macos", PlatformArch: "x64", PlatformMajor: "14", PlatformSource: CarpoolPlatformSourceSelf, PlatformSelfAt: 1}
	c := &CarpoolDeviceRecord{DeviceKey: "c"}
	h.items = []*CarpoolDeviceRecord{a, b, c}
	h.apply(t, c, macARM(""))
	require.Equal(t, "15", c.PlatformMajor)

	// Missing arch: the gateway passes no input (nil) -> unchanged.
	before := *c
	h.apply(t, c, nil)
	require.Equal(t, before, *c)

	// Explicit macos/x64 without major: re-decided for x64, never keeps
	// the arm64 borrow.
	h.apply(t, c, &CarpoolPlatformInput{Family: "macos", Arch: "x64"})
	require.Equal(t, "x64", c.PlatformArch)
	require.Equal(t, "14", c.PlatformMajor)
	require.Equal(t, CarpoolPlatformSourceBorrowed, c.PlatformSource)
	require.Equal(t, 2, h.scans)

	// Same for a self-reported device that changes arch.
	h.apply(t, a, &CarpoolPlatformInput{Family: "macos", Arch: "x64"})
	require.Equal(t, CarpoolPlatformSourceBorrowed, a.PlatformSource)
	require.Equal(t, int64(0), a.PlatformSelfAt)
}

func TestCarpoolPlatformState_CandidateOrderIsStable(t *testing.T) {
	// Case 3: same-millisecond self-reports -> smallest DeviceKey wins in
	// any order; a busy borrowed device is never a candidate.
	a := &CarpoolDeviceRecord{DeviceKey: "aaa", PlatformFamily: "macos", PlatformArch: "arm64", PlatformMajor: "15", PlatformSource: CarpoolPlatformSourceSelf, PlatformSelfAt: 7}
	b := &CarpoolDeviceRecord{DeviceKey: "bbb", PlatformFamily: "macos", PlatformArch: "arm64", PlatformMajor: "26", PlatformSource: CarpoolPlatformSourceSelf, PlatformSelfAt: 7}
	busy := &CarpoolDeviceRecord{DeviceKey: "000", PlatformFamily: "macos", PlatformArch: "arm64", PlatformMajor: "14", PlatformSource: CarpoolPlatformSourceBorrowed, LastSeenAt: 1 << 40}
	stale := &CarpoolDeviceRecord{DeviceKey: "001", PlatformFamily: "macos", PlatformArch: "arm64", PlatformMajor: "13", PlatformSource: CarpoolPlatformSourceSelf, PlatformSelfAt: 6, LastSeenAt: 1 << 41}
	bogus := &CarpoolDeviceRecord{DeviceKey: "002", PlatformFamily: "macos", PlatformArch: "arm64", PlatformMajor: "99", PlatformSource: CarpoolPlatformSourceSelf, PlatformSelfAt: 9}
	for _, order := range [][]*CarpoolDeviceRecord{{a, b, busy, stale, bogus}, {bogus, stale, busy, b, a}, {b, busy, a, bogus, stale}} {
		h := &platformStateHarness{items: order}
		c := &CarpoolDeviceRecord{DeviceKey: "ccc"}
		h.apply(t, c, macARM(""))
		require.Equal(t, "15", c.PlatformMajor)
	}

	// Never borrow a borrowed value, even when it is the only one.
	h := &platformStateHarness{items: []*CarpoolDeviceRecord{busy}}
	c := &CarpoolDeviceRecord{DeviceKey: "ccc"}
	h.apply(t, c, macARM(""))
	require.Equal(t, CarpoolPlatformSourceNone, c.PlatformSource)
	require.Empty(t, c.PlatformMajor)
}

func TestCarpoolPlatformState_LinuxAndUnknownMajors(t *testing.T) {
	h := &platformStateHarness{now: 5}
	l := &CarpoolDeviceRecord{DeviceKey: "l"}
	h.apply(t, l, &CarpoolPlatformInput{Family: "linux", Arch: "x64"})
	require.Equal(t, CarpoolPlatformSourceNone, l.PlatformSource)
	require.Equal(t, 0, h.scans, "Linux never scans")
	key, _ := CarpoolPlatformGroupKey(l)
	require.Equal(t, "linux||x64", key)
	h.apply(t, l, &CarpoolPlatformInput{Family: "linux", Arch: "x64", SelfReport: true, Major: "6"})
	require.Equal(t, CarpoolPlatformSourceSelf, l.PlatformSource)
	require.Equal(t, "", l.PlatformMajor)

	// An invalid self-reported major is ignored entirely.
	w := &CarpoolDeviceRecord{DeviceKey: "w"}
	h.apply(t, w, &CarpoolPlatformInput{Family: "windows", Arch: "x64", SelfReport: true, Major: "12"})
	require.Equal(t, CarpoolDeviceRecord{DeviceKey: "w"}, *w)

	// Unknown family/arch never write.
	h.apply(t, w, &CarpoolPlatformInput{Family: "freebsd", Arch: "x64"})
	h.apply(t, w, &CarpoolPlatformInput{Family: "windows", Arch: "ia32"})
	require.Equal(t, CarpoolDeviceRecord{DeviceKey: "w"}, *w)
	_, ok := CarpoolPlatformGroupKey(w)
	require.False(t, ok)
}

func TestCarpoolPlatformState_Errors(t *testing.T) {
	boom := errors.New("boom")
	r := &CarpoolDeviceRecord{DeviceKey: "r"}
	err := ApplyCarpoolPlatformState(r, macARM("15"), func() (int64, error) { return 0, boom }, nil)
	require.ErrorIs(t, err, boom)
	err = ApplyCarpoolPlatformState(r, macARM(""), nil, func() ([]*CarpoolDeviceRecord, error) { return nil, boom })
	require.ErrorIs(t, err, boom)
}

func TestCarpoolGroupDeviceIDPerAccount(t *testing.T) {
	svc := NewIdentityService(nil, "secret")
	a := svc.computeOAuthCarpoolGroupDeviceID(1, "macos|15|arm64")
	require.Len(t, a, 64)
	require.Equal(t, a, svc.computeOAuthCarpoolGroupDeviceID(1, "macos|15|arm64"))
	require.NotEqual(t, a, svc.computeOAuthCarpoolGroupDeviceID(2, "macos|15|arm64"))
	require.NotEqual(t, a, svc.computeOAuthCarpoolGroupDeviceID(1, "macos|26|arm64"))
	require.NotEqual(t, a, svc.computeOAuthCarpoolDeviceID(1, "macos|15|arm64"))
	require.Empty(t, svc.computeOAuthCarpoolGroupDeviceID(1, ""))
}

func TestCarpoolGroupDeviceIDsSwitch(t *testing.T) {
	account := func(extra map[string]any) *Account {
		base := map[string]any{"claude_oauth_mode": ClaudeOAuthModeCarpool}
		for k, v := range extra {
			base[k] = v
		}
		return &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth, Extra: base}
	}
	require.False(t, account(nil).IsClaudeOAuthCarpoolGroupDeviceIDsEnabled(), "absent = off")
	require.False(t, account(map[string]any{ClaudeOAuthCarpoolGroupDeviceIDsKey: "true"}).IsClaudeOAuthCarpoolGroupDeviceIDsEnabled(), "malformed = off")
	require.True(t, account(map[string]any{ClaudeOAuthCarpoolGroupDeviceIDsKey: true}).IsClaudeOAuthCarpoolGroupDeviceIDsEnabled())

	unlimited := account(map[string]any{ClaudeOAuthCarpoolGroupDeviceIDsKey: true, "claude_oauth_carpool_unlimited_devices": true})
	require.False(t, unlimited.IsClaudeOAuthCarpoolGroupDeviceIDsEnabled())
	require.ErrorIs(t, validateClaudeOAuthCarpoolGroupDeviceIDs(unlimited), ErrClaudeOAuthCarpoolGroupDeviceIDsNeedLimit)
	require.NoError(t, validateClaudeOAuthCarpoolGroupDeviceIDs(account(map[string]any{ClaudeOAuthCarpoolGroupDeviceIDsKey: true})))
	require.NoError(t, validateClaudeOAuthCarpoolGroupDeviceIDs(account(map[string]any{"claude_oauth_carpool_unlimited_devices": true})))

	shared := account(map[string]any{ClaudeOAuthCarpoolGroupDeviceIDsKey: true})
	shared.Extra["claude_oauth_mode"] = ClaudeOAuthModeShared
	require.False(t, shared.IsClaudeOAuthCarpoolGroupDeviceIDsEnabled(), "carpool only")
}

func TestCarpoolGroupFallbackWarnRateLimited(t *testing.T) {
	now := time.Unix(1000, 0)
	var warned []int64
	w := &carpoolGroupFallbackWarner{now: func() time.Time { return now }, warn: func(count, _ int64) { warned = append(warned, count) }}
	w.note(1)
	w.note(1)
	w.note(2)
	now = now.Add(59 * time.Minute)
	w.note(1)
	require.Equal(t, []int64{1}, warned)
	now = now.Add(2 * time.Minute)
	w.note(3)
	require.Equal(t, []int64{1, 4}, warned)
}
