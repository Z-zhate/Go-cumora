// Admin waitlist + LLM observability (admin-router.ts/admin.ts
// parity). The existing /admin/ gate remains the only authorization
// boundary; these handlers are dispatched by handleAdmin.
package api

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/jackc/pgx/v5"
)

// handleAdminWaitlist dispatches GET list and POST approve/reject.
func (s *Server) handleAdminWaitlist(w http.ResponseWriter, r *http.Request, rest string) {
	if rest == "waitlist" && r.Method == http.MethodGet {
		s.listAdminWaitlist(w, r)
		return
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 3 && parts[0] == "waitlist" && r.Method == http.MethodPost {
		switch parts[2] {
		case "approve":
			s.approveAdminWaitlist(w, r, parts[1])
		case "reject":
			s.rejectAdminWaitlist(w, r, parts[1])
		default:
			writeErr(w, http.StatusNotFound, "not found")
		}
		return
	}
	writeErr(w, http.StatusNotFound, "not found")
}

func (s *Server) listAdminWaitlist(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status != "pending" && status != "approved" && status != "rejected" {
		status = ""
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	where := []string{}
	args := []any{}
	if status != "" {
		args = append(args, status)
		where = append(where, fmt.Sprintf("status = $%d", len(args)))
	}
	if q != "" {
		args = append(args, "%"+q+"%")
		i := len(args)
		where = append(where, fmt.Sprintf("(LOWER(email) LIKE $%d OR LOWER(display_name) LIKE $%d OR LOWER(provider) LIKE $%d OR LOWER(provider_id) LIKE $%d OR LOWER(COALESCE(note,'')) LIKE $%d)", i, i, i, i, i))
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.Auth.Pool.QueryRow(r.Context(), "SELECT COUNT(*) FROM waitlist"+whereSQL, args...).Scan(&total); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	listArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.Auth.Pool.Query(r.Context(), `
		SELECT id, provider, provider_id, email, display_name, avatar_url, status,
		       note, requested_at, decided_at, decided_by
		  FROM waitlist`+whereSQL+fmt.Sprintf(" ORDER BY requested_at DESC LIMIT $%d OFFSET $%d", len(listArgs)-1, len(listArgs)), listArgs...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, provider, providerID, email, displayName, state string
		var avatar, note, decidedBy *string
		var requestedAt time.Time
		var decidedAt *time.Time
		if err := rows.Scan(&id, &provider, &providerID, &email, &displayName, &avatar, &state, &note, &requestedAt, &decidedAt, &decidedBy); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		avatarURL := ""
		if avatar != nil {
			avatarURL = *avatar
		}
		if avatarURL == "" {
			avatarURL = "https://www.gravatar.com/avatar/" + gravatarHash(strings.ToLower(strings.TrimSpace(email)))
		}
		items = append(items, map[string]any{"id": id, "provider": provider, "providerId": providerID, "email": email, "displayName": displayName, "avatarUrl": avatarURL, "status": state, "note": note, "requestedAt": requestedAt, "decidedAt": decidedAt, "decidedBy": decidedBy})
	}
	if err := rows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset})
}

func (s *Server) approveAdminWaitlist(w http.ResponseWriter, r *http.Request, waitlistID string) {
	adminID := r.Context().Value(userKey).(string)
	ctx := r.Context()
	tx, err := s.Auth.Pool.Begin(ctx)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer tx.Rollback(ctx)
	var provider, providerID, email, displayName string
	var avatar *string
	var status string
	err = tx.QueryRow(ctx, `
		SELECT provider, provider_id, email, display_name, avatar_url, status
		  FROM waitlist WHERE id=$1 FOR UPDATE`, waitlistID).Scan(&provider, &providerID, &email, &displayName, &avatar, &status)
	if err == pgx.ErrNoRows {
		writeErr(w, 404, "waitlist entry not found")
		return
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if status != "pending" {
		writeErr(w, 409, "already "+status)
		return
	}
	var existing string
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(email)=$1 LIMIT 1`, strings.ToLower(email)).Scan(&existing); err == nil {
		writeErr(w, 409, "a user with this email already exists")
		return
	}
	var pendingInvitation bool
	_ = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM company_invitations WHERE LOWER(email)=$1 AND revoked_at IS NULL AND expires_at>NOW() AND use_count<max_uses)`, strings.ToLower(email)).Scan(&pendingInvitation)
	userID := "u-" + shortID()
	if _, err := tx.Exec(ctx, `
		INSERT INTO users (id,email,display_name,avatar_url,email_verified_at,is_admin)
		VALUES ($1,$2,$3,$4,NOW(),false)`, userID, email, displayName, avatar); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO user_identities (provider,provider_id,user_id,email_lower)
		VALUES ($1,$2,$3,$4)`, provider, providerID, userID, strings.ToLower(email)); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	companyID := ""
	if !pendingInvitation {
		companyID = "co-" + shortID()
		slug := slugify(strings.SplitN(email, "@", 2)[0])
		if slug == "" || slug == "-" {
			slug = "workspace"
		}
		createdCompany := false
		for range 5 {
			if _, err := tx.Exec(ctx, "SAVEPOINT company_ins"); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			_, err := tx.Exec(ctx, `INSERT INTO companies (id,name,slug,owner_user_id) VALUES ($1,$2,$3,$4)`, companyID, displayName+"'s workspace", slug, userID)
			if err == nil {
				_, _ = tx.Exec(ctx, "RELEASE SAVEPOINT company_ins")
				createdCompany = true
				break
			}
			if !strings.Contains(err.Error(), "duplicate key") {
				_ = tx.Rollback(ctx)
				writeErr(w, 500, err.Error())
				return
			}
			_, _ = tx.Exec(ctx, "ROLLBACK TO SAVEPOINT company_ins")
			slug = slug + "-" + shortID()[:4]
			companyID = "co-" + shortID()
		}
		if !createdCompany {
			_ = tx.Rollback(ctx)
			writeErr(w, 500, "failed to create company after retries")
			return
		}
		if _, err := tx.Exec(ctx, `INSERT INTO company_members (company_id,user_id,role) VALUES ($1,$2,'owner')`, companyID, userID); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		avatarValue := avatar
		if avatarValue == nil || *avatarValue == "" {
			v := "https://www.gravatar.com/avatar/" + gravatarHash(strings.ToLower(strings.TrimSpace(email)))
			avatarValue = &v
		}
		initial := ""
		if displayName != "" {
			initial = strings.ToUpper(displayName[:1])
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO participants (id,kind,name,initial,avatar_bg,avatar_url,status,company_id)
			VALUES ($1,'human',$2,$3,'#FF8870',$4,'avail',$5)`, userID, displayName, initial, avatarValue, companyID); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE waitlist SET status='approved', decided_at=NOW(), decided_by=$2 WHERE id=$1`, waitlistID, adminID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// Post-commit effects never roll back approval. New waitlist accounts are
	// free-tier, so Node defers managed starters until a BYOA computer exists.
	if companyID != "" && s.Agent != nil {
		_ = s.Agent.JoinAllHands(ctx, s.Redis, companyID, userID)
	}
	_, _ = agent.EmailSenderFromEnv().Send(ctx, "Cumora <noreply@cumora.ai>", "You're in — welcome to Cumora", "Your Cumora workspace is ready.", []string{email}, nil, "", "", "")
	if agent.Sub2apiConfigured() {
		if result, provisionErr := (&agent.Sub2apiClient{}).ProvisionUser(ctx, userID, email, displayName, agent.TierFree); provisionErr == nil {
			_, _ = s.Auth.Pool.Exec(ctx, `UPDATE users SET sub2api_user_id=$1, sub2api_api_key=$2 WHERE id=$3`, result.Sub2apiUserID, result.APIKey, userID)
		}
	}
	var companyValue any
	if companyID != "" {
		companyValue = companyID
	}
	writeJSON(w, 200, map[string]any{"userId": userID, "companyId": companyValue})
}

func (s *Server) rejectAdminWaitlist(w http.ResponseWriter, r *http.Request, waitlistID string) {
	adminID := r.Context().Value(userKey).(string)
	var body struct {
		Note string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	result, err := s.Auth.Pool.Exec(r.Context(), `
		UPDATE waitlist SET status='rejected', decided_at=NOW(), decided_by=$2, note=$3
		 WHERE id=$1 AND status='pending'`, waitlistID, adminID, nullableString(body.Note))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if result.RowsAffected() == 0 {
		writeErr(w, 404, "no pending waitlist entry")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleAdminLlmObservability serves /admin/observability/llm and
// /admin/observability/llm/calls (admin-router.ts:367/417 parity).
func (s *Server) handleAdminLlmObservability(w http.ResponseWriter, r *http.Request, calls bool) {
	days, _ := strconv.Atoi(r.URL.Query().Get("sinceDays"))
	if days < 1 || days > 365 {
		days = 30
	}
	if calls {
		s.handleAdminLlmCalls(w, r, days)
		return
	}
	company := strings.TrimSpace(r.URL.Query().Get("companyId"))
	modelFilter := strings.TrimSpace(r.URL.Query().Get("model"))
	rollup, err := s.adminLlmRollup(r.Context(), days, company, modelFilter)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	summaryRows, err := s.adminLlmSummary(r.Context(), days, company)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	var summary map[string]any
	if len(summaryRows) > 0 {
		summary = summaryRows[0]
	} else {
		summary = map[string]any{"sinceDays": days, "totalCalls": 0, "totalCostUsd": 0.0, "totalInputTokens": 0, "totalCachedInputTokens": 0, "totalOutputTokens": 0, "failureRate": 0.0, "rateLimitedCalls": 0, "activeTenants": 0, "cacheHitRate": nil}
	}
	byPurpose := map[string]float64{}
	savable := 0.0
	for _, row := range rollup {
		purpose, _ := row["purpose"].(string)
		cost, _ := row["costUsd"].(float64)
		byPurpose[purpose] += cost
		if v, ok := row["savableUsd"].(float64); ok {
			savable += v
		}
	}
	var topPurpose map[string]any
	for purpose, cost := range byPurpose {
		if topPurpose == nil || cost > topPurpose["costUsd"].(float64) {
			topPurpose = map[string]any{"purpose": purpose, "costUsd": cost}
		}
	}
	if topPurpose == nil {
		topPurpose = nil
	}
	summary["topPurpose"], summary["savableUsd"] = topPurpose, savable
	trend, err := s.adminLlmTrend(r.Context(), days, company)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	tenants, err := s.adminLlmTenants(r.Context(), days)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	topAgents, err := s.adminLlmTopAgents(r.Context(), days, company)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	versions, err := s.adminLlmVersions(r.Context(), days, company)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"summary": summary, "rollup": rollup, "trend": trend, "topAgents": topAgents, "tenants": tenants, "daemonVersions": versions})
}

func (s *Server) handleAdminLlmCalls(w http.ResponseWriter, r *http.Request, days int) {
	args := []any{days}
	where := []string{"l.created_at > NOW() - ($1::int * INTERVAL '1 day')"}
	add := func(query, value string) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(query, len(args)))
	}
	if v := strings.TrimSpace(r.URL.Query().Get("purpose")); v != "" {
		add("l.purpose=$%d", v)
	}
	if v := strings.TrimSpace(r.URL.Query().Get("model")); v != "" {
		add("l.model=$%d", v)
	}
	if v := strings.TrimSpace(r.URL.Query().Get("source")); v != "" {
		add("l.source=$%d", v)
	}
	if v := strings.TrimSpace(r.URL.Query().Get("runId")); v != "" {
		add("l.run_id=$%d", v)
	}
	if v := strings.TrimSpace(r.URL.Query().Get("agentId")); v != "" {
		add("l.agent_id=$%d", v)
	}
	if v := strings.TrimSpace(r.URL.Query().Get("companyId")); v != "" {
		add("l.company_id=$%d", v)
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	args = append(args, limit)
	order := "l.cost_usd DESC NULLS LAST"
	switch r.URL.Query().Get("sortBy") {
	case "latency":
		order = "l.latency_ms DESC NULLS LAST"
	case "hop":
		order = "(l.extras->>'hopIndex')::int ASC NULLS LAST, l.created_at ASC"
	case "created":
		order = "l.created_at ASC"
	}
	rows, err := s.Auth.Pool.Query(r.Context(), `SELECT l.id,l.created_at::text,l.company_id,l.agent_id,p.name,l.run_id,l.conversation_id,l.purpose,l.source,l.model,l.input_tokens,l.cached_input_tokens,l.cache_creation_tokens,l.output_tokens,l.reasoning_tokens,l.cost_usd,l.cost_estimated,l.measured,l.latency_ms,l.status,l.error,l.extras,l.daemon_version FROM llm_calls l LEFT JOIN participants p ON p.id=l.agent_id AND (p.company_id=l.company_id OR (p.company_id IS NULL AND l.company_id IS NULL)) WHERE `+strings.Join(where, " AND ")+` ORDER BY `+order+` LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, created, purpose, source, model, status string
		var companyID, agentID, agentName, runID, conversationID, callErr, daemonVersion *string
		var input, cached, creation, output, reasoning int64
		var cost float64
		var estimated, measured bool
		var latency *int
		var extras json.RawMessage
		if err := rows.Scan(&id, &created, &companyID, &agentID, &agentName, &runID, &conversationID, &purpose, &source, &model, &input, &cached, &creation, &output, &reasoning, &cost, &estimated, &measured, &latency, &status, &callErr, &extras, &daemonVersion); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, map[string]any{"id": id, "createdAt": created, "companyId": companyID, "agentId": agentID, "agentName": agentName, "runId": runID, "conversationId": conversationID, "purpose": purpose, "source": source, "model": model, "inputTokens": input, "cachedInputTokens": cached, "cacheCreationTokens": creation, "outputTokens": output, "reasoningTokens": reasoning, "costUsd": cost, "costEstimated": estimated, "measured": measured, "latencyMs": latency, "status": status, "error": callErr, "extras": extras, "daemonVersion": daemonVersion})
	}
	if err := rows.Err(); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminLlmScope(days int, company string) (string, []any) {
	where := "bucket_hour > ($1::int * INTERVAL '1 day') + NOW()"
	args := []any{days}
	if company != "" {
		args = append(args, company)
		where += fmt.Sprintf(" AND company_id=$%d", len(args))
	}
	return where, args
}

func (s *Server) adminLlmRollup(ctx context.Context, days int, company, model string) ([]map[string]any, error) {
	where, args := s.adminLlmScope(days, company)
	if model != "" {
		args = append(args, "%"+model+"%")
		where += fmt.Sprintf(" AND model ILIKE $%d", len(args))
	}
	rows, err := s.Auth.Pool.Query(ctx, `SELECT purpose,model,source,SUM(calls),SUM(ok_calls),SUM(failed_calls),SUM(rate_limited_calls),SUM(input_tokens),SUM(cached_input_tokens),SUM(cache_creation_tokens),SUM(output_tokens),SUM(reasoning_tokens),COALESCE(SUM(cost_usd),0),BOOL_OR(cost_estimated) FROM llm_calls_rollup WHERE `+where+` GROUP BY purpose,model,source ORDER BY SUM(cost_usd) DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var purpose, modelName, source string
		var calls, okCalls, failed, limited, input, cached, creation, output, reasoning int64
		var cost float64
		var estimated bool
		if err := rows.Scan(&purpose, &modelName, &source, &calls, &okCalls, &failed, &limited, &input, &cached, &creation, &output, &reasoning, &cost, &estimated); err != nil {
			return nil, err
		}
		price := agent.PriceFor(modelName)
		savable := float64(input) * (price.InPer1M - price.CachedInPer1M) / 1_000_000
		if savable < 0 {
			savable = 0
		}
		out = append(out, map[string]any{"purpose": purpose, "model": modelName, "source": source, "calls": calls, "okCalls": okCalls, "failedCalls": failed, "rateLimitedCalls": limited, "inputTokens": input, "cachedInputTokens": cached, "cacheCreationTokens": creation, "outputTokens": output, "reasoningTokens": reasoning, "costUsd": cost, "costEstimated": estimated, "savableUsd": savable})
	}
	return out, rows.Err()
}

func (s *Server) adminLlmSummary(ctx context.Context, days int, company string) ([]map[string]any, error) {
	where, args := s.adminLlmScope(days, company)
	row := s.Auth.Pool.QueryRow(ctx, `SELECT COALESCE(SUM(calls),0),COALESCE(SUM(cost_usd),0),COALESCE(SUM(input_tokens),0),COALESCE(SUM(cached_input_tokens),0),COALESCE(SUM(output_tokens),0),COALESCE(SUM(failed_calls),0),COALESCE(SUM(rate_limited_calls),0),COUNT(DISTINCT company_id) FILTER (WHERE company_id IS NOT NULL) FROM llm_calls_rollup WHERE `+where, args...)
	var calls, input, cached, output, failed, limited, active int64
	var cost float64
	if err := row.Scan(&calls, &cost, &input, &cached, &output, &failed, &limited, &active); err != nil {
		return nil, err
	}
	var hit any
	if input+cached > 0 {
		hit = float64(cached) / float64(input+cached)
	}
	return []map[string]any{{"sinceDays": days, "totalCalls": calls, "totalCostUsd": cost, "totalInputTokens": input, "totalCachedInputTokens": cached, "totalOutputTokens": output, "failureRate": func() float64 {
		if calls == 0 {
			return 0
		}
		return float64(failed) / float64(calls)
	}(), "rateLimitedCalls": limited, "activeTenants": active, "cacheHitRate": hit}}, nil
}

func (s *Server) adminLlmTrend(ctx context.Context, days int, company string) ([]map[string]any, error) {
	where, args := s.adminLlmScope(days, company)
	rows, err := s.Auth.Pool.Query(ctx, `SELECT to_char(date_trunc('day',bucket_hour AT TIME ZONE 'UTC'),'YYYY-MM-DD'),purpose,COALESCE(SUM(cost_usd),0),SUM(calls),SUM(input_tokens),SUM(cached_input_tokens) FROM llm_calls_rollup WHERE `+where+` GROUP BY 1,2 ORDER BY 1 ASC,3 DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var day, purpose string
		var cost float64
		var calls, input, cached int64
		if err := rows.Scan(&day, &purpose, &cost, &calls, &input, &cached); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"day": day, "purpose": purpose, "costUsd": cost, "calls": calls, "inputTokens": input, "cachedInputTokens": cached})
	}
	return out, rows.Err()
}

func (s *Server) adminLlmTenants(ctx context.Context, days int) ([]map[string]any, error) {
	rows, err := s.Auth.Pool.Query(ctx, `SELECT l.company_id,c.name,c.slug,COALESCE(SUM(l.cost_usd),0),SUM(l.calls),SUM(l.input_tokens),SUM(l.cached_input_tokens),SUM(l.output_tokens) FROM llm_calls_rollup l LEFT JOIN companies c ON c.id=l.company_id WHERE l.bucket_hour>NOW()-($1::int*INTERVAL '1 day') AND l.company_id IS NOT NULL GROUP BY l.company_id,c.name,c.slug ORDER BY SUM(l.cost_usd) DESC LIMIT 200`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id string
		var name, slug *string
		var cost float64
		var calls, input, cached, output int64
		if err := rows.Scan(&id, &name, &slug, &cost, &calls, &input, &cached, &output); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"companyId": id, "name": name, "slug": slug, "costUsd": cost, "calls": calls, "inputTokens": input, "cachedInputTokens": cached, "outputTokens": output})
	}
	return out, rows.Err()
}

func (s *Server) adminLlmTopAgents(ctx context.Context, days int, company string) ([]map[string]any, error) {
	where, args := s.adminLlmScope(days, company)
	rows, err := s.Auth.Pool.Query(ctx, `SELECT l.agent_id,l.company_id,p.name,p.avatar_url,p.avatar_bg,p.initial,c.name,COALESCE(SUM(l.cost_usd),0),SUM(l.calls),SUM(l.input_tokens),SUM(l.cached_input_tokens),SUM(l.output_tokens) FROM llm_calls_rollup l LEFT JOIN participants p ON p.id=l.agent_id AND (p.company_id=l.company_id OR (p.company_id IS NULL AND l.company_id IS NULL)) LEFT JOIN companies c ON c.id=l.company_id WHERE `+where+` GROUP BY l.agent_id,l.company_id,p.name,p.avatar_url,p.avatar_bg,p.initial,c.name ORDER BY SUM(l.cost_usd) DESC LIMIT 20`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var aid, cid, an, av, ab, ai, cn *string
		var cost float64
		var calls, input, cached, output int64
		if err := rows.Scan(&aid, &cid, &an, &av, &ab, &ai, &cn, &cost, &calls, &input, &cached, &output); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"agentId": aid, "companyId": cid, "agentName": an, "agentAvatarUrl": av, "agentAvatarBg": ab, "agentInitial": ai, "companyName": cn, "costUsd": cost, "calls": calls, "inputTokens": input, "cachedInputTokens": cached, "outputTokens": output})
	}
	return out, rows.Err()
}

func (s *Server) adminLlmVersions(ctx context.Context, days int, company string) ([]map[string]any, error) {
	where, args := s.adminLlmScope(days, company)
	where += " AND daemon_version IS NOT NULL"
	rows, err := s.Auth.Pool.Query(ctx, `SELECT daemon_version,source,SUM(calls),COALESCE(SUM(cost_usd),0),SUM(input_tokens),SUM(cached_input_tokens),SUM(output_tokens),SUM(ok_calls),MIN(bucket_hour)::text,MAX(bucket_hour)::text FROM llm_calls_rollup WHERE `+where+` GROUP BY daemon_version,source ORDER BY MAX(bucket_hour) DESC,SUM(cost_usd) DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var version, source, first, last string
		var calls, cost, input, cached, output, ok int64
		if err := rows.Scan(&version, &source, &calls, &cost, &input, &cached, &output, &ok, &first, &last); err != nil {
			return nil, err
		}
		failure := 0.0
		if calls > 0 {
			failure = float64(calls-ok) / float64(calls)
		}
		out = append(out, map[string]any{"daemonVersion": version, "source": source, "calls": calls, "costUsd": cost, "inputTokens": input, "cachedInputTokens": cached, "outputTokens": output, "failureRate": failure, "firstSeen": first, "lastSeen": last})
	}
	return out, rows.Err()
}

var _ = context.Background

func gravatarHash(v string) string {
	h := md5.Sum([]byte(v))
	return hex.EncodeToString(h[:])
}
