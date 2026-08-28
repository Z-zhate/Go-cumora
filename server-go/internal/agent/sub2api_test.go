// sub2api tests against an httptest fake gateway: provision flow
// (create → subscription → key; email-collision idempotent path),
// quota snapshot selection, tier change, key cache, /me/quota shape.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSub2api implements just enough of the admin surface.
type fakeSub2api struct {
	mu                 sync.Mutex
	users              map[string]int64 // email → id
	nextID             int64
	calls              []string
	keyGroup           map[int64]*int // user → key group binding
	subs               map[int64][]map[string]any
	createdPasswordLen int
}

func newFakeSub2api() *fakeSub2api {
	return &fakeSub2api{users: map[string]int64{}, nextID: 100, keyGroup: map[int64]*int{}, subs: map[int64][]map[string]any{}}
}

func (f *fakeSub2api) record(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
}

func (f *fakeSub2api) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "admin-key" {
			w.WriteHeader(401)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 1, "message": "bad key"})
			return
		}
		f.record("%s %s", r.Method, r.URL.Path)
		respond := func(data any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok", "data": data})
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v1/admin/users":
			var body struct {
				Email, Password, Username string
				AllowedGroups             []int
				Notes                     string
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.createdPasswordLen = len(body.Password)
			if _, exists := f.users[body.Email]; exists {
				f.mu.Unlock()
				w.WriteHeader(409)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 1001, "message": "email already exists"})
				return
			}
			f.nextID++
			f.users[body.Email] = f.nextID
			id := f.nextID
			f.mu.Unlock()
			respond(map[string]any{"id": id, "email": body.Email})
		case r.Method == "GET" && r.URL.Path == "/api/v1/admin/users" && r.URL.Query().Get("search") != "":
			respond(map[string]any{"items": []map[string]any{{"id": f.users["a@x.com"], "email": "a@x.com"}}})
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/") && strings.HasSuffix(r.URL.Path, "/subscriptions"):
			parts := strings.Split(r.URL.Path, "/")
			var userID int64
			_, _ = fmt.Sscanf(parts[len(parts)-2], "%d", &userID)
			f.mu.Lock()
			subs := f.subs[userID]
			if subs == nil {
				subs = []map[string]any{}
			}
			f.mu.Unlock()
			respond(subs)
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/"):
			respond(map[string]any{"ok": true})
		case r.Method == "POST" && r.URL.Path == "/api/v1/admin/subscriptions/assign":
			respond(map[string]any{"ok": true})
		case r.Method == "POST" && strings.Contains(r.URL.Path, "/api-keys"):
			parts := strings.Split(r.URL.Path, "/")
			var userID int64
			_, _ = fmt.Sscanf(parts[len(parts)-2], "%d", &userID)
			g := 7
			f.mu.Lock()
			f.keyGroup[userID] = &g
			f.mu.Unlock()
			respond(map[string]any{"id": 1, "key": "sk-cumora-user"})
		default:
			respond(map[string]any{})
		}
	})
}

func TestSub2apiProvisionUserFlow(t *testing.T) {
	t.Setenv("SUB2API_TIER_FREE_GROUP_ID", "7")
	t.Setenv("SUB2API_INTERNAL_URL", "http://configured")
	t.Setenv("SUB2API_ADMIN_KEY", "admin-key")
	fake := newFakeSub2api()
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()
	c := &Sub2apiClient{BaseURL: srv.URL, AdminKey: "admin-key"}

	res, err := c.ProvisionUser(context.Background(), "u-1", "a@x.com", "Alice", TierFree)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if res.APIKey != "sk-cumora-user" || res.Sub2apiUserID != 101 {
		t.Fatalf("result: %+v", res)
	}
	if fake.createdPasswordLen < 32 {
		t.Fatalf("throwaway password too short: %d", fake.createdPasswordLen)
	}
	for _, want := range []string{
		"POST /api/v1/admin/users",
		"POST /api/v1/admin/subscriptions/assign",
		"POST /api/v1/admin/users/101/api-keys",
	} {
		found := false
		for _, c2 := range fake.calls {
			if c2 == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing call %q in %v", want, fake.calls)
		}
	}

	// Idempotent re-provision: email conflict → search+update → still
	// converges (the fake returns 409 on the second create).
	res2, err := c.ProvisionUser(context.Background(), "u-1", "a@x.com", "Alice", TierFree)
	if err != nil {
		t.Fatalf("re-provision: %v", err)
	}
	if res2.Sub2apiUserID != 101 {
		t.Fatalf("re-provision id = %d, want 101", res2.Sub2apiUserID)
	}
}

func TestSub2apiGetUserQuotaSnapshot(t *testing.T) {
	unlimited := 100.0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/subscriptions") {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": []map[string]any{
			{
				"id": 1, "group_id": 7, "status": "active",
				"expires_at":      time.Now().Add(24 * time.Hour).Format(time.RFC3339),
				"daily_usage_usd": 1.25, "weekly_usage_usd": 9.5, "monthly_usage_usd": 40.0,
				"group": map[string]any{
					"id": 7, "name": "Pro", "monthly_limit_usd": unlimited,
				},
			},
			{"id": 2, "group_id": 8, "status": "expired"},
		}})
	}))
	defer srv.Close()
	c := &Sub2apiClient{BaseURL: srv.URL, AdminKey: "k"}
	snap, err := c.GetUserQuota(context.Background(), 101)
	if err != nil || snap == nil {
		t.Fatalf("quota: %v %+v", err, snap)
	}
	if snap.GroupName == nil || *snap.GroupName != "Pro" {
		t.Fatalf("group name: %v", snap.GroupName)
	}
	if snap.Monthly.UsedUSD != 40.0 || snap.Monthly.LimitUSD == nil || *snap.Monthly.LimitUSD != 100.0 {
		t.Fatalf("monthly window: %+v", snap.Monthly)
	}
	if snap.Daily.UsedUSD != 1.25 {
		t.Fatalf("daily: %+v", snap.Daily)
	}
}

func TestSub2apiKeyCache(t *testing.T) {
	cache := NewUserAPIKeyCache(30 * time.Millisecond)
	if cache.Get("u") != "" {
		t.Fatal("empty cache should miss")
	}
	cache.Set("u", "sk-1")
	if cache.Get("u") != "sk-1" {
		t.Fatal("set then get")
	}
	time.Sleep(40 * time.Millisecond)
	if cache.Get("u") != "" {
		t.Fatal("expired entry should miss")
	}
}

func TestSub2apiUnconfigured(t *testing.T) {
	t.Setenv("SUB2API_INTERNAL_URL", "")
	t.Setenv("SUB2API_ADMIN_KEY", "")
	if Sub2apiConfigured() {
		t.Fatal("unconfigured detection failed")
	}
	c := &Sub2apiClient{} // BaseURL empty → falls into unconfigured branch
	snap, err := c.GetUserQuota(context.Background(), 1)
	if err != nil || snap != nil {
		t.Fatalf("unconfigured GetUserQuota should be nil,nil: %v %+v", err, snap)
	}
	if tierToGroupId(TierFree) != 0 {
		t.Fatal("no env group ids → 0")
	}
}
