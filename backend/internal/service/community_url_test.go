//go:build unit

package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

// communitySettingsRepo is a plain in-memory settings table.
type communitySettingsRepo struct {
	SettingRepository
	values map[string]string
}

func (r *communitySettingsRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *communitySettingsRepo) GetAll(context.Context) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range r.values {
		out[k] = v
	}
	return out, nil
}

func (r *communitySettingsRepo) SetMultiple(_ context.Context, values map[string]string) error {
	for k, v := range values {
		r.values[k] = v
	}
	return nil
}

func TestNormalizeCommunityURL(t *testing.T) {
	ok := map[string]string{
		"":                               "",
		"   ":                            "",
		"https://t.me/ccyou_dev":         "https://t.me/ccyou_dev",
		"  https://t.me/+AbC-dEf_123  ":  "https://t.me/+AbC-dEf_123",
		"https://t.me/ccyou?start=x#top": "https://t.me/ccyou?start=x#top",
		"https://example.com:8443/group": "https://example.com:8443/group",
		"https://" + strings.Repeat("a", CommunityURLMaxBytes-len("https://")): "https://" + strings.Repeat("a", CommunityURLMaxBytes-len("https://")),
	}
	for in, want := range ok {
		got, err := NormalizeCommunityURL(in)
		require.NoError(t, err, "%q", in)
		require.Equal(t, want, got, "%q", in)
	}

	bad := []string{
		"http://t.me/ccyou",
		"HTTPS://t.me/ccyou",
		"javascript:alert(1)",
		"javascript://t.me/%0aalert(1)",
		"data:text/html,<script>alert(1)</script>",
		"mailto:a@b.c",
		"t.me/ccyou",
		"//t.me/ccyou",
		"https://user@t.me/ccyou",
		"https://user:pw@t.me/ccyou",
		"https://t.me\\@evil.example/x",
		"https:///ccyou",
		"https://",
		"https://:443/x",
		"https://t.me/cc you",
		"https://t.me/cc\tyou",
		"https://t.me/cc\nyou",
		"https://t.me/cc\u00a0you",
		"https://t.me/cc\u200byou",
		"https://t.me/cc\x00you",
		"https://t.me/\xff",
		"https://" + strings.Repeat("a", CommunityURLMaxBytes-len("https://")+1),
	}
	for _, in := range bad {
		got, err := NormalizeCommunityURL(in)
		require.Error(t, err, "%q must be rejected", in)
		require.Empty(t, got)
		require.Equal(t, 400, infraerrors.Code(err), "%q", in)
		require.Equal(t, "INVALID_COMMUNITY_URL", infraerrors.Reason(err), "%q", in)
	}
}

func TestCommunityURLIsPublicAndInjected(t *testing.T) {
	cases := map[string]string{
		"":                       "",
		"https://t.me/ccyou_dev": "https://t.me/ccyou_dev",
		"  https://t.me/ccyou  ": "https://t.me/ccyou",
		"javascript:alert(1)":    "", // written outside the admin API: never served
		"http://t.me/ccyou":      "",
		"https://u@t.me/ccyou":   "",
	}
	for raw, want := range cases {
		repo := &communitySettingsRepo{values: map[string]string{}}
		if raw != "" {
			repo.values[SettingKeyCommunityURL] = raw
		}
		svc := NewSettingService(repo, &config.Config{})
		pub, err := svc.GetPublicSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, want, pub.CommunityURL, "%q", raw)

		all, err := svc.GetAllSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, want, all.CommunityURL, "%q", raw)

		injected, err := svc.GetPublicSettingsForInjection(context.Background())
		require.NoError(t, err)
		data, err := json.Marshal(injected)
		require.NoError(t, err)
		var got map[string]any
		require.NoError(t, json.Unmarshal(data, &got))
		v, present := got["community_url"]
		require.True(t, present, "window.__APP_CONFIG__ always carries community_url (%q)", raw)
		require.Equal(t, want, v, "%q", raw)
	}
}

func TestUpdateSettingsCommunityURLWrite(t *testing.T) {
	repo := &communitySettingsRepo{values: map[string]string{SettingKeyCommunityURL: "https://t.me/old"}}
	svc := NewSettingService(repo, &config.Config{})
	ctx := context.Background()

	// Not carried: the stored link is not in the update set.
	require.NoError(t, svc.UpdateSettings(ctx, &SystemSettings{CommunityURL: ""}))
	require.Equal(t, "https://t.me/old", repo.values[SettingKeyCommunityURL])

	require.NoError(t, svc.UpdateSettings(ctx, &SystemSettings{CommunityURL: " https://t.me/new ", CommunityURLWrite: true}))
	require.Equal(t, "https://t.me/new", repo.values[SettingKeyCommunityURL])

	// Defense in depth: the service refuses what the handler would refuse.
	err := svc.UpdateSettings(ctx, &SystemSettings{CommunityURL: "javascript:alert(1)", CommunityURLWrite: true})
	require.Error(t, err)
	require.Equal(t, "https://t.me/new", repo.values[SettingKeyCommunityURL])

	require.NoError(t, svc.UpdateSettings(ctx, &SystemSettings{CommunityURL: "", CommunityURLWrite: true}))
	require.Equal(t, "", repo.values[SettingKeyCommunityURL])
}
