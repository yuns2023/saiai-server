//go:build integration

package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/announcementread"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Marking a notice read twice (second tab, stale banner) used to surface
// "sql: no rows in result set" from ON CONFLICT DO NOTHING as a 500.
func TestAnnouncementReadRepository_MarkReadTwice(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	user := mustCreateUser(t, client, &service.User{Email: "mark-read-" + uuid.NewString() + "@example.invalid"})
	ann, err := client.Announcement.Create().SetTitle("t").SetContent("c").SetStatus("active").Save(ctx)
	require.NoError(t, err)

	repo := &announcementReadRepository{client: client}
	first := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, repo.MarkRead(ctx, ann.ID, user.ID, first))
	require.NoError(t, repo.MarkRead(ctx, ann.ID, user.ID, first.Add(time.Minute)))

	rows, err := client.AnnouncementRead.Query().
		Where(announcementread.AnnouncementIDEQ(ann.ID), announcementread.UserIDEQ(user.ID)).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, rows)
	got, err := repo.GetReadMapByUser(ctx, user.ID, []int64{ann.ID})
	require.NoError(t, err)
	require.True(t, got[ann.ID].Equal(first), "the first read time is kept")

	// Any other failure still returns an error (foreign key: no such notice).
	require.Error(t, repo.MarkRead(ctx, ann.ID+1_000_000, user.ID, first))
}

// api_keys.name is VARCHAR(100) characters: 100 CJK characters (300 bytes)
// must be stored, 101 rejected by the ent validator before the database.
func TestAPIKeyName_RuneLimitMatchesColumn(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	user := mustCreateUser(t, client, &service.User{Email: "key-name-" + uuid.NewString() + "@example.invalid"})

	name := strings.Repeat("中", 100)
	k, err := client.APIKey.Create().SetUserID(user.ID).SetKey("sk-name-" + uuid.NewString()).SetName(name).Save(ctx)
	require.NoError(t, err)
	require.Equal(t, name, k.Name)

	_, err = client.APIKey.Create().SetUserID(user.ID).SetKey("sk-name-" + uuid.NewString()).SetName(name + "中").Save(ctx)
	require.ErrorContains(t, err, `validator failed for field "APIKey.name"`)

	// users.username is VARCHAR(100) too; proxies.username/password are
	// VARCHAR(100) with a 255-byte cap (85 CJK characters).
	_, err = client.User.UpdateOneID(user.ID).SetUsername(name).Save(ctx)
	require.NoError(t, err)
	cred := strings.Repeat("中", 85)
	p, err := client.Proxy.Create().SetName("p").SetProtocol("http").SetHost("127.0.0.1").SetPort(8080).
		SetUsername(cred).SetPassword(strings.Repeat("a", 100)).Save(ctx)
	require.NoError(t, err)
	require.Equal(t, cred, *p.Username)
}
