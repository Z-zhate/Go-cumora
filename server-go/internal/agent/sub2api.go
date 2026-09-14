// sub2api gateway — thin admin SDK + provisioning helpers
// (sub2api.ts parity). Env: SUB2API_INTERNAL_URL + SUB2API_ADMIN_KEY
// gate everything; absent → callers fall back to the legacy global
// OPENAI_API_KEY path. Every response is wrapped {code, message,
// data}; code 0 = success.
package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Tier is the soft tier label (users.tier).
type Tier string

const (
	TierFree Tier = "free"
	TierPro  Tier = "pro"
	TierMax  Tier = "max"
)

// tierToGroupId maps the soft label to sub2api's numeric group
// (0 = unmapped — create the user but with no group access).
func tierToGroupId(t Tier) int {
	switch t {
	case TierFree:
		return envPositiveInt("SUB2API_TIER_FREE_GROUP_ID")
	case TierPro:
		return envPositiveInt("SUB2API_TIER_PRO_GROUP_ID")
	case TierMax:
		return envPositiveInt("SUB2API_TIER_MAX_GROUP_ID")
	}
	return 0
}

func envPositiveInt(key string) int {
	v := 0
	_, _ = fmt.Sscanf(strings.TrimSpace(os.Getenv(key)), "%d", &v)
	if v > 0 {
		return v
	}
	return 0
}

// Sub2apiConfigured reports whether the env is wired enough to talk
// to the gateway (false → legacy single-key path).
func Sub2apiConfigured() bool {
	return os.Getenv("SUB2API_INTERNAL_URL") != "" && os.Getenv("SUB2API_ADMIN_KEY") != ""
}

// Sub2apiOpenAIBaseURL is the OpenAI-compatible base for backend agent
// traffic (sub2apiOpenAIBaseURL parity: internal URL preferred, public
// URL fallback). The official gateway serves the OpenAI surface at /v1
// (aliases /openai/v1); appending /chat/completions to this base must
// hit the JSON API, not the SPA.
//
// SUB2API_POD_OPENAI_BASE overrides the base injected into agent-pod
// manifests. The server reaches the gateway over 127.0.0.1, but Pods run
// inside k8s where loopback is the Pod itself — they need the
// host.docker.internal form.
func Sub2apiOpenAIBaseURL() string {
	if p := strings.TrimRight(os.Getenv("SUB2API_POD_OPENAI_BASE"), "/"); p != "" {
		return p
	}
	if u := strings.TrimRight(os.Getenv("SUB2API_INTERNAL_URL"), "/"); u != "" {
		return u + "/v1"
	}
	if p := strings.TrimRight(os.Getenv("SUB2API_PUBLIC_URL"), "/"); p != "" {
		return p + "/v1"
	}
	return ""
}

// Sub2apiClient is the admin SDK.
type Sub2apiClient struct {
	// BaseURL / AdminKey override env (tests).
	BaseURL  string
	AdminKey string
	Client   *http.Client
}

func (c *Sub2apiClient) baseURL() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return strings.TrimRight(os.Getenv("SUB2API_INTERNAL_URL"), "/")
}

func (c *Sub2apiClient) adminKey() string {
	if c.AdminKey != "" {
		return c.AdminKey
	}
	return os.Getenv("SUB2API_ADMIN_KEY")
}

// adminFetch performs one admin call and unwraps {code, message, data}.
func (c *Sub2apiClient) adminFetch(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL()+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("x-api-key", c.adminKey())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("sub2api %s: %w", path, err)
	}
	defer resp.Body.Close()
	var wrapped struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&wrapped); err != nil {
		return fmt.Errorf("sub2api %s %d: %v", path, resp.StatusCode, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || wrapped.Code != 0 {
		return fmt.Errorf("sub2api %s %d/%d: %s", path, resp.StatusCode, wrapped.Code, wrapped.Message)
	}
	if out != nil && len(wrapped.Data) > 0 {
		return json.Unmarshal(wrapped.Data, out)
	}
	return nil
}

// ProvisionResult is what provisionUser persists on the users row.
type ProvisionResult struct {
	Sub2apiUserID int64
	APIKey        string
	GroupID       int
}

// ProvisionUser creates the sub2api user + subscription + API key
// (provisionUser parity, idempotent on email collision).
func (c *Sub2apiClient) ProvisionUser(ctx context.Context, cgpoolUserID, email, displayName string, tier Tier) (*ProvisionResult, error) {
	groupID := tierToGroupId(tier)
	// 24 bytes base64url = 32 chars, above sub2api's min. Never stored
	// or used to authenticate — keys are minted via the admin API.
	throwaway := make([]byte, 24)
	_, _ = rand.Read(throwaway)
	pw := base64.RawURLEncoding.EncodeToString(throwaway)

	var created struct {
		ID    int64  `json:"id"`
		Email string `json:"email"`
	}
	createBody := map[string]any{
		"email": email, "password": pw, "username": displayName,
		"allowed_groups": []int{}, "notes": fmt.Sprintf("cgpool user %s", cgpoolUserID),
	}
	if groupID > 0 {
		createBody["allowed_groups"] = []int{groupID}
	}
	err := c.adminFetch(ctx, http.MethodPost, "/api/v1/admin/users", createBody, &created)
	if err != nil {
		if !strings.Contains(err.Error(), "email already exists") && !strings.Contains(err.Error(), "409") {
			return nil, err
		}
		// Idempotent path: find + re-assert password/group in-place.
		var list struct {
			Items []struct {
				ID    int64  `json:"id"`
				Email string `json:"email"`
			} `json:"items"`
		}
		if err := c.adminFetch(ctx, http.MethodGet,
			"/api/v1/admin/users?search="+url.QueryEscape(email)+"&page=1&page_size=1", nil, &list); err != nil {
			return nil, err
		}
		found := false
		for _, u := range list.Items {
			if strings.EqualFold(u.Email, email) {
				created.ID, created.Email, found = u.ID, u.Email, true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("sub2api claims %s exists but admin search can't find it", email)
		}
		updateBody := map[string]any{"password": pw, "allowed_groups": []int{}}
		if groupID > 0 {
			updateBody["allowed_groups"] = []int{groupID}
		}
		if err := c.adminFetch(ctx, http.MethodPut,
			fmt.Sprintf("/api/v1/admin/users/%d", created.ID), updateBody, nil); err != nil {
			return nil, err
		}
	}

	// Subscription groups refuse key binding without an active record —
	// assign ~10y validity so it never expires in practice.
	if groupID > 0 {
		err := c.adminFetch(ctx, http.MethodPost, "/api/v1/admin/subscriptions/assign", map[string]any{
			"user_id": created.ID, "group_id": groupID,
			"validity_days": 3650, "notes": "cgpool auto-provision",
		}, nil)
		if err != nil && !conflictish(err) {
			return nil, err
		}
	}

	var apiKey struct {
		Key string `json:"key"`
	}
	keyBody := map[string]any{"name": "cgpool · " + displayName, "group_id": nil}
	if groupID > 0 {
		keyBody["group_id"] = groupID
	}
	if err := c.adminFetch(ctx, http.MethodPost,
		fmt.Sprintf("/api/v1/admin/users/%d/api-keys", created.ID), keyBody, &apiKey); err != nil {
		return nil, err
	}
	return &ProvisionResult{Sub2apiUserID: created.ID, APIKey: apiKey.Key, GroupID: groupID}, nil
}

func conflictish(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "already") || strings.Contains(m, "exists") || strings.Contains(m, "active")
}

// QuotaWindow is one usage window in USD (nil limit = unlimited tier).
type QuotaWindow struct {
	UsedUSD     float64  `json:"usedUsd"`
	LimitUSD    *float64 `json:"limitUsd"`
	WindowStart *string  `json:"windowStart"`
}

// QuotaSnapshot is /me/quota's subscription view.
type QuotaSnapshot struct {
	GroupID   int         `json:"groupId"`
	GroupName *string     `json:"groupName"`
	Status    string      `json:"status"`
	ExpiresAt *string     `json:"expiresAt"`
	Daily     QuotaWindow `json:"daily"`
	Weekly    QuotaWindow `json:"weekly"`
	Monthly   QuotaWindow `json:"monthly"`
}

type adminSubscriptionRow struct {
	ID                 int64   `json:"id"`
	GroupID            int     `json:"group_id"`
	Status             string  `json:"status"`
	ExpiresAt          *string `json:"expires_at"`
	DailyWindowStart   *string `json:"daily_window_start"`
	WeeklyWindowStart  *string `json:"weekly_window_start"`
	MonthlyWindowStart *string `json:"monthly_window_start"`
	DailyUsageUSD      float64 `json:"daily_usage_usd"`
	WeeklyUsageUSD     float64 `json:"weekly_usage_usd"`
	MonthlyUsageUSD    float64 `json:"monthly_usage_usd"`
	Group              *struct {
		ID              int      `json:"id"`
		Name            string   `json:"name"`
		DailyLimitUSD   *float64 `json:"daily_limit_usd"`
		WeeklyLimitUSD  *float64 `json:"weekly_limit_usd"`
		MonthlyLimitUSD *float64 `json:"monthly_limit_usd"`
	} `json:"group"`
}

// GetUserQuota reads the active subscription's usage + limits
// (getUserQuota parity: most-generous monthly limit wins; nil when
// unconfigured or no active subscription).
func (c *Sub2apiClient) GetUserQuota(ctx context.Context, sub2apiUserID int64) (*QuotaSnapshot, error) {
	if !Sub2apiConfigured() && c.BaseURL == "" {
		return nil, nil
	}
	var rows []adminSubscriptionRow
	if err := c.adminFetch(ctx, http.MethodGet,
		fmt.Sprintf("/api/v1/admin/users/%d/subscriptions", sub2apiUserID), nil, &rows); err != nil {
		return nil, err
	}
	var active []adminSubscriptionRow
	for _, r := range rows {
		if r.Status == "active" {
			active = append(active, r)
		}
	}
	if len(active) == 0 {
		return nil, nil
	}
	sort.SliceStable(active, func(i, j int) bool {
		var li, lj float64
		if active[i].Group != nil && active[i].Group.MonthlyLimitUSD != nil {
			li = *active[i].Group.MonthlyLimitUSD
		}
		if active[j].Group != nil && active[j].Group.MonthlyLimitUSD != nil {
			lj = *active[j].Group.MonthlyLimitUSD
		}
		return li > lj
	})
	r := active[0]
	snap := &QuotaSnapshot{
		GroupID: r.GroupID, Status: r.Status, ExpiresAt: r.ExpiresAt,
		Daily:   QuotaWindow{UsedUSD: r.DailyUsageUSD, WindowStart: r.DailyWindowStart},
		Weekly:  QuotaWindow{UsedUSD: r.WeeklyUsageUSD, WindowStart: r.WeeklyWindowStart},
		Monthly: QuotaWindow{UsedUSD: r.MonthlyUsageUSD, WindowStart: r.MonthlyWindowStart},
	}
	if r.Group != nil {
		name := r.Group.Name
		snap.GroupName = &name
		snap.Daily.LimitUSD = r.Group.DailyLimitUSD
		snap.Weekly.LimitUSD = r.Group.WeeklyLimitUSD
		snap.Monthly.LimitUSD = r.Group.MonthlyLimitUSD
	}
	return snap, nil
}

// SetUserTier moves a user between tier groups (setUserTier parity:
// revoke stale target subs → assign target subscription → repoint keys
// → revoke stale tier subs). Idempotent.
func (c *Sub2apiClient) SetUserTier(ctx context.Context, sub2apiUserID int64, tier Tier) error {
	groupID := tierToGroupId(tier)
	if groupID <= 0 {
		fmt.Printf("[sub2api] tier=%s has no group_id mapped; skip\n", tier)
		return nil
	}
	tierGroups := map[int]bool{
		tierToGroupId(TierFree): true, tierToGroupId(TierPro): true, tierToGroupId(TierMax): true,
	}
	var subs []adminSubscriptionRow
	if err := c.adminFetch(ctx, http.MethodGet,
		fmt.Sprintf("/api/v1/admin/users/%d/subscriptions", sub2apiUserID), nil, &subs); err != nil {
		return err
	}
	isActive := func(s adminSubscriptionRow) bool {
		if s.Status != "active" || s.ExpiresAt == nil {
			return false
		}
		t, err := time.Parse(time.RFC3339, *s.ExpiresAt)
		return err == nil && t.After(time.Now())
	}
	hasActiveTarget := false
	for _, s := range subs {
		if s.GroupID == groupID && !isActive(s) {
			// Stale target sub — revoke so the fresh assign works.
			if err := c.adminFetch(ctx, http.MethodDelete,
				fmt.Sprintf("/api/v1/admin/subscriptions/%d", s.ID), nil, nil); err != nil {
				return err
			}
		}
		if s.GroupID == groupID && isActive(s) {
			hasActiveTarget = true
		}
	}
	if !hasActiveTarget {
		if err := c.adminFetch(ctx, http.MethodPost, "/api/v1/admin/subscriptions/assign", map[string]any{
			"user_id": sub2apiUserID, "group_id": groupID,
			"validity_days": 3650, "notes": "cgpool auto-provision",
		}, nil); err != nil {
			return err
		}
	}
	var keys struct {
		Items []struct {
			ID      int64 `json:"id"`
			GroupID *int  `json:"group_id"`
		} `json:"items"`
	}
	if err := c.adminFetch(ctx, http.MethodGet,
		fmt.Sprintf("/api/v1/admin/users/%d/api-keys?page=1&page_size=1000", sub2apiUserID), nil, &keys); err != nil {
		return err
	}
	for _, k := range keys.Items {
		if k.GroupID != nil && *k.GroupID == groupID {
			continue
		}
		if err := c.adminFetch(ctx, http.MethodPut,
			fmt.Sprintf("/api/v1/admin/api-keys/%d", k.ID),
			map[string]any{"group_id": groupID}, nil); err != nil {
			return err
		}
	}
	for _, s := range subs {
		if s.GroupID != groupID && tierGroups[s.GroupID] && isActive(s) {
			if err := c.adminFetch(ctx, http.MethodDelete,
				fmt.Sprintf("/api/v1/admin/subscriptions/%d", s.ID), nil, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// UserAPIKeyCache maps cgpool user id → sub2api user-scoped key with a
// TTL (getLlmClient per-tenant key caching parity). Zero value is
// ready to use.
type UserAPIKeyCache struct {
	mu   sync.RWMutex
	data map[string]userAPIKeyEntry
	ttl  time.Duration
}

type userAPIKeyEntry struct {
	key     string
	expires time.Time
}

// NewUserAPIKeyCache builds a cache with the given TTL.
func NewUserAPIKeyCache(ttl time.Duration) *UserAPIKeyCache {
	return &UserAPIKeyCache{data: map[string]userAPIKeyEntry{}, ttl: ttl}
}

// Get returns the cached key ("" when absent/expired).
func (c *UserAPIKeyCache) Get(userID string) string {
	c.mu.RLock()
	e, ok := c.data[userID]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.expires) {
		return ""
	}
	return e.key
}

// Set stores the key for the TTL.
func (c *UserAPIKeyCache) Set(userID, key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.data == nil {
		c.data = map[string]userAPIKeyEntry{}
	}
	if c.ttl == 0 {
		c.ttl = 5 * time.Minute
	}
	c.data[userID] = userAPIKeyEntry{key: key, expires: time.Now().Add(c.ttl)}
}

// LookupUserKey resolves the per-user gateway key: users.sub2api_api_key
// (cached in-memory), falling back to the legacy global OPENAI_API_KEY
// when the row has none and sub2api is unconfigured.
func LookupUserKey(ctx context.Context, s *Store, cache *UserAPIKeyCache, userID string) string {
	if cache != nil {
		if k := cache.Get(userID); k != "" {
			return k
		}
	}
	var key *string
	if s != nil && s.Pool != nil {
		_ = s.Pool.QueryRow(ctx,
			`SELECT sub2api_api_key FROM users WHERE id=$1`, userID).Scan(&key)
	}
	if key != nil && *key != "" {
		if cache != nil {
			cache.Set(userID, *key)
		}
		return *key
	}
	return os.Getenv("OPENAI_API_KEY")
}
