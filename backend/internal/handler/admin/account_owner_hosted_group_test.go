package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestParseOwnerBodyExpectHostedGroup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	parse := func(body string) (*int64, int64, error) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/1/owner", strings.NewReader(body))
		return parseOwnerBody(c)
	}

	owner, expect, err := parse(`{"owner_user_id": 5, "expect_hosted_group_id": 9}`)
	require.NoError(t, err)
	require.Equal(t, int64(5), *owner)
	require.Equal(t, int64(9), expect)

	owner, expect, err = parse(`{"owner_user_id": 5}`)
	require.NoError(t, err)
	require.Equal(t, int64(5), *owner)
	require.Zero(t, expect, "absent key: the manual assignment")
	owner, expect, err = parse(`{"owner_user_id": null}`)
	require.NoError(t, err)
	require.Nil(t, owner)
	require.Zero(t, expect)

	for _, body := range []string{
		`{"owner_user_id": 5, "expect_hosted_group_id": 0}`,
		`{"owner_user_id": 5, "expect_hosted_group_id": -3}`,
		`{"owner_user_id": 5, "expect_hosted_group_id": "9"}`,
		`{"owner_user_id": 5, "expect_hosted_group_id": 9.0}`,
		`{"owner_user_id": 5, "expect_hosted_group_id": 9e0}`,
		`{"owner_user_id": 5, "expect_hosted_group_id": true}`,
		`{"owner_user_id": 5, "expect_hosted_group_id": [9]}`,
		`{"owner_user_id": null, "expect_hosted_group_id": 9}`,
		// An explicit null never drops the guard.
		`{"owner_user_id": 5, "expect_hosted_group_id": null}`,
		`{"owner_user_id": null, "expect_hosted_group_id": null}`,
	} {
		_, _, err := parse(body)
		require.ErrorIs(t, err, service.ErrHostedOwnerInvalidExpectGroup, body)
	}
	// The owner rules are unchanged (the owner is validated first).
	_, _, err = parse(`{"owner_user_id": "5", "expect_hosted_group_id": 9}`)
	require.ErrorIs(t, err, service.ErrHostedOwnerInvalidOwnerID)
	_, _, err = parse(`{"expect_hosted_group_id": 9}`)
	require.ErrorIs(t, err, service.ErrHostedOwnerInvalidOwnerID)
}

type guardedOwnerRepoStub struct {
	service.HostedOwnerRepository
	guardErr     error
	guardCalls   [][4]int64
	plainCalls   int
	plainOwner   *int64
	groupOwners  map[int64]service.HostedGroupOwner
	groupErr     error
	groupLookups [][]int64
}

func (r *guardedOwnerRepoStub) UserExists(context.Context, int64) (bool, error) { return true, nil }
func (r *guardedOwnerRepoStub) GetUserEmails(_ context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	for _, id := range ids {
		out[id] = "owner@example.invalid"
	}
	return out, nil
}
func (r *guardedOwnerRepoStub) SetAccountOwner(_ context.Context, _ int64, owner *int64, _ int64) (bool, error) {
	r.plainCalls++
	r.plainOwner = owner
	return true, nil
}
func (r *guardedOwnerRepoStub) SetAccountOwnerForHostedGroup(_ context.Context, accountID, ownerUserID, groupID, adminUserID int64) (bool, error) {
	r.guardCalls = append(r.guardCalls, [4]int64{accountID, ownerUserID, groupID, adminUserID})
	return r.guardErr == nil, r.guardErr
}
func (r *guardedOwnerRepoStub) ListHostedGroupOwners(_ context.Context, ids []int64) (map[int64]service.HostedGroupOwner, error) {
	r.groupLookups = append(r.groupLookups, ids)
	return r.groupOwners, r.groupErr
}

func TestSetOwnerRoutesExpectHostedGroup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &guardedOwnerRepoStub{}
	handler := NewAccountHandler(newStubAdminService(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	handler.SetHostedOwnerService(service.NewHostedOwnerService(repo, nil))
	router := gin.New()
	router.PUT("/api/v1/admin/accounts/:id/owner", handler.SetOwner)
	put := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/12/owner", strings.NewReader(body)))
		return rec
	}

	rec := put(`{"owner_user_id": 5, "expect_hosted_group_id": 9}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, [][4]int64{{12, 5, 9, 0}}, repo.guardCalls)
	require.Zero(t, repo.plainCalls)
	require.JSONEq(t, `{"account_id":12,"owner_user_id":5,"owner_email":"owner@example.invalid"}`, dataOf(t, rec))

	repo.guardErr = service.ErrHostedGroupOwnerMismatch
	rec = put(`{"owner_user_id": 5, "expect_hosted_group_id": 9}`)
	require.Equal(t, http.StatusConflict, rec.Code)
	var envelope struct {
		Code   int    `json:"code"`
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	require.Equal(t, "HOSTED_GROUP_OWNER_MISMATCH", envelope.Reason)
	require.Zero(t, repo.plainCalls, "a mismatch never falls back to the unguarded write")

	// Without the parameter: the original manual assignment, unguarded.
	rec = put(`{"owner_user_id": 5}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, repo.plainCalls)
	require.Equal(t, int64(5), *repo.plainOwner)
	require.Len(t, repo.guardCalls, 2)

	for _, body := range []string{
		`{"owner_user_id": null, "expect_hosted_group_id": 9}`,
		`{"owner_user_id": 5, "expect_hosted_group_id": null}`,
		`{"owner_user_id": null, "expect_hosted_group_id": null}`,
		`{"owner_user_id": 5, "expect_hosted_group_id": 0}`,
	} {
		rec = put(body)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		require.Contains(t, rec.Body.String(), "INVALID_EXPECT_HOSTED_GROUP_ID", body)
	}
	require.Len(t, repo.guardCalls, 2)
	require.Equal(t, 1, repo.plainCalls, "an invalid precondition never falls back to the unguarded write")
}

func dataOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	return string(envelope.Data)
}

// Admin group responses carry the hosted group owner (null for other
// groups); the public Group projection never does.
func TestAdminGroupsCarryHostedOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adminSvc := newStubAdminService()
	adminSvc.groups = []service.Group{
		{ID: 2, Name: "amanda 的托管组", Platform: service.PlatformAnthropic, Status: service.StatusActive},
		{ID: 3, Name: "ordinary", Platform: service.PlatformAnthropic, Status: service.StatusActive},
	}
	repo := &guardedOwnerRepoStub{groupOwners: map[int64]service.HostedGroupOwner{2: {UserID: 7, Email: "amanda@example.invalid"}}}
	handler := NewGroupHandler(adminSvc, nil, nil, nil)
	handler.SetHostedOwnerService(service.NewHostedOwnerService(repo, nil))
	router := gin.New()
	router.GET("/api/v1/admin/groups", handler.List)
	router.GET("/api/v1/admin/groups/all", handler.GetAll)
	router.GET("/api/v1/admin/groups/:id", handler.GetByID)
	get := func(path string) string {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		return dataOf(t, rec)
	}
	owners := func(raw string) []map[string]json.RawMessage {
		var items []map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(raw), &items))
		return items
	}
	check := func(items []map[string]json.RawMessage) {
		require.Len(t, items, 2)
		require.JSONEq(t, `7`, string(items[0]["hosted_owner_user_id"]))
		require.JSONEq(t, `"amanda@example.invalid"`, string(items[0]["hosted_owner_email"]))
		for _, item := range items {
			require.JSONEq(t, `true`, string(item["hosted_owner_loaded"]))
		}
		for _, key := range []string{"hosted_owner_user_id", "hosted_owner_email"} {
			raw, ok := items[1][key]
			require.True(t, ok, "%s must be present (null) on other groups", key)
			require.Equal(t, "null", string(raw))
		}
	}
	check(owners(get("/api/v1/admin/groups/all")))
	var page struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	require.NoError(t, json.Unmarshal([]byte(get("/api/v1/admin/groups?page=1&page_size=20")), &page))
	check(page.Items)
	var one map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(get("/api/v1/admin/groups/2")), &one))
	require.JSONEq(t, `7`, string(one["hosted_owner_user_id"]))
	require.Equal(t, []int64{2, 3}, repo.groupLookups[0], "one lookup per list")

	// A failed lookup: the list still loads, marked "owners unknown".
	repo.groupErr = errors.New("db down")
	items := owners(get("/api/v1/admin/groups/all"))
	require.Equal(t, "null", string(items[0]["hosted_owner_user_id"]))
	require.JSONEq(t, `false`, string(items[0]["hosted_owner_loaded"]))
	require.JSONEq(t, `false`, string(items[1]["hosted_owner_loaded"]))

	// Public projection: no owner keys.
	raw, err := json.Marshal(dto.GroupFromService(&adminSvc.groups[0]))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "hosted_owner")
}
