//go:build unit

package service

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
)

type settingPublicRepoStub struct {
	values map[string]string
}

func (s *settingPublicRepoStub) Get(ctx context.Context, key string) (*Setting, error) {
	panic("unexpected Get call")
}

func (s *settingPublicRepoStub) GetValue(ctx context.Context, key string) (string, error) {
	panic("unexpected GetValue call")
}

func (s *settingPublicRepoStub) Set(ctx context.Context, key, value string) error {
	panic("unexpected Set call")
}

func (s *settingPublicRepoStub) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := s.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (s *settingPublicRepoStub) SetMultiple(ctx context.Context, settings map[string]string) error {
	return nil
}

func (s *settingPublicRepoStub) GetAll(ctx context.Context) (map[string]string, error) {
	panic("unexpected GetAll call")
}

func (s *settingPublicRepoStub) Delete(ctx context.Context, key string) error {
	panic("unexpected Delete call")
}

func TestSettingService_GetPublicSettings_ExposesRegistrationEmailSuffixWhitelist(t *testing.T) {
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyRegistrationEnabled:              "true",
			SettingKeyEmailVerifyEnabled:               "true",
			SettingKeyRegistrationEmailSuffixWhitelist: `["@EXAMPLE.com"," @foo.bar ","@invalid_domain",""]`,
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"@example.com", "@foo.bar"}, settings.RegistrationEmailSuffixWhitelist)
}

func TestSettingService_GetPublicSettings_AntigravityUserVisibleUsesRuntimeGate(t *testing.T) {
	prev := domain.CurrentAntigravitySwitches()
	t.Cleanup(func() { domain.SetAntigravitySwitches(prev) })

	// Put conflicting "true" values in the DB stub to prove public settings
	// strictly follow the fail-closed runtime gate (B1), never raw DB rows.
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyAntigravityPlatformEnabled:    "true",
			SettingKeyAntigravityUserVisibleEnabled: "true",
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	cases := []struct {
		name string
		sw   domain.AntigravitySwitches
		want bool
	}{
		{"all_off", domain.AntigravitySwitches{}, false},
		{"platform_only", domain.AntigravitySwitches{PlatformEnabled: true}, false},
		{"user_visible_without_platform", domain.AntigravitySwitches{UserVisibleEnabled: true}, false},
		{"platform_and_user_visible", domain.AntigravitySwitches{PlatformEnabled: true, UserVisibleEnabled: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			domain.SetAntigravitySwitches(tc.sw)
			pub, err := svc.GetPublicSettings(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.want, pub.AntigravityUserVisibleEnabled)

			inj, err := svc.GetPublicSettingsForInjection(context.Background())
			require.NoError(t, err)
			raw, err := json.Marshal(inj)
			require.NoError(t, err)
			var decoded map[string]any
			require.NoError(t, json.Unmarshal(raw, &decoded))
			val, present := decoded["antigravity_user_visible_enabled"]
			require.True(t, present, "antigravity_user_visible_enabled must always be serialized in HTML injection")
			require.Equal(t, tc.want, val)
		})
	}
}

func TestSettingService_CallbacksThreadSafe(t *testing.T) {
	svc := NewSettingService(&settingPublicRepoStub{values: map[string]string{}}, &config.Config{})
	var htmlCalls, updateCalls atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				svc.SetOnHTMLCacheInvalidateCallback(func() { htmlCalls.Add(1) })
				svc.SetOnUpdateCallback(func() { updateCalls.Add(1) })
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				svc.InvalidateHTMLCache()
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = svc.UpdateSettings(context.Background(), &SystemSettings{SiteName: "test"})
			}
		}()
	}
	wg.Wait()
	// Deterministic final invocations ensure assertions never depend on goroutine scheduling.
	svc.SetOnHTMLCacheInvalidateCallback(func() { htmlCalls.Add(1) })
	svc.SetOnUpdateCallback(func() { updateCalls.Add(1) })
	svc.InvalidateHTMLCache()
	require.NoError(t, svc.UpdateSettings(context.Background(), &SystemSettings{SiteName: "test"}))
	require.Greater(t, htmlCalls.Load(), int64(0))
	require.Greater(t, updateCalls.Load(), int64(0))
}
