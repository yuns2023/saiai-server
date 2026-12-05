//go:build unit

package service

import (
	"context"
	"encoding/json"
	"os"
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

// communityURLCasesFile is the case list shared with frontend-aog's
// safeCommunityUrl test: both sides must give the same answer for each input.
const communityURLCasesFile = "../../../frontend-aog/src/lib/__tests__/communityUrlCases.json"

func TestNormalizeCommunityURL(t *testing.T) {
	raw, err := os.ReadFile(communityURLCasesFile)
	require.NoError(t, err)
	var cases struct {
		Accept []struct {
			In   string `json:"in"`
			Want string `json:"want"`
		} `json:"accept"`
		Reject []string `json:"reject"`
	}
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.NotEmpty(t, cases.Accept)
	require.NotEmpty(t, cases.Reject)

	accept := map[string]string{
		"":    "",
		"   ": "",
		// Exactly 512 bytes.
		"https://t.me/" + strings.Repeat("a", CommunityURLMaxBytes-len("https://t.me/")): "https://t.me/" + strings.Repeat("a", CommunityURLMaxBytes-len("https://t.me/")),
	}
	for _, c := range cases.Accept {
		accept[c.In] = c.Want
	}
	for in, want := range accept {
		got, err := NormalizeCommunityURL(in)
		require.NoError(t, err, "%q", in)
		require.Equal(t, want, got, "%q", in)
	}

	reject := append([]string{
		// 513 bytes; and 263 characters that are 513 bytes (counted in bytes, not characters).
		"https://t.me/" + strings.Repeat("a", CommunityURLMaxBytes-len("https://t.me/")+1),
		"https://t.me/" + strings.Repeat("é", 250),
		"https://t.me/\xff",
	}, cases.Reject...)
	for _, in := range reject {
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
