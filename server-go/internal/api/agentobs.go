package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func (s *Server) handleAgentObservability(w http.ResponseWriter, r *http.Request) {
	state, ok := s.requireDevtools(w, r)
	if !ok {
		return
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/agents/observability/"), "/")
	if path == "runs" && r.Method == http.MethodGet {
		s.agentRuns(w, r, state.CompanyID)
		return
	}
	if strings.HasPrefix(path, "runs/") && strings.HasSuffix(path, "/events") && r.Method == http.MethodGet {
		s.agentRunEvents(w, r, state.CompanyID, strings.TrimSuffix(strings.TrimPrefix(path, "runs/"), "/events"))
		return
	}
	if strings.HasPrefix(path, "runs/") && r.Method == http.MethodGet {
		// Single run detail (composes run row + first N events +
		// aggregated llm_calls usage). Path form: runs/:id.
		s.agentRunDetail(w, r, state.CompanyID, strings.TrimPrefix(path, "runs/"))
		return
	}
	if path == "triage" && r.Method == http.MethodGet {
		s.agentTriage(w, r, state.CompanyID)
		return
	}
	if path == "llm-spend" && r.Method == http.MethodGet {
		s.agentLlmSpend(w, r, state.CompanyID)
		return
	}
	writeErr(w, 404, "not found")
}

func (s *Server) agentRuns(w http.ResponseWriter, r *http.Request, companyID string) {
	limit := 50
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		if n > 100 {
			n = 100
		}
		limit = n
	}
	args := []any{companyID}
	where := "r.company_id=$1"
	if agentID := strings.TrimSpace(r.URL.Query().Get("agentId")); agentID != "" {
		args = append(args, agentID)
		where += " AND r.agent_id=$" + strconv.Itoa(len(args))
	}
	if status := strings.TrimSpace(r.URL.Query().Get("status")); status != "" && (status == "running" || status == "completed" || status == "failed" || status == "skipped") {
		args = append(args, status)
		where += " AND r.status=$" + strconv.Itoa(len(args))
	}
	args = append(args, limit)
	rows, err := s.Auth.Pool.Query(r.Context(), `SELECT r.id,r.agent_id,COALESCE(p.name,r.agent_id),p.role,p.avatar_url,r.company_id,r.status,r.stage,r.summary,r.error,r.trigger,r.input_message_ids,r.inbox_count,r.tool_call_count,r.token_count,r.fingerprint,r.started_at,r.updated_at,r.finished_at,ROUND(EXTRACT(EPOCH FROM (COALESCE(r.finished_at,NOW())-r.started_at))*1000)::int FROM agent_runs r LEFT JOIN participants p ON p.id=r.agent_id AND p.company_id=r.company_id WHERE `+where+` ORDER BY r.started_at DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, agentID, agentName, status string
		var role, avatar *string
		var cid string
		var stage, summary, runErr, fingerprint *string
		var trigger, inputIDs any
		var inbox, tools, tokens int
		var started, updated, finished, duration any
		if err := rows.Scan(&id, &agentID, &agentName, &role, &avatar, &cid, &status, &stage, &summary, &runErr, &trigger, &inputIDs, &inbox, &tools, &tokens, &fingerprint, &started, &updated, &finished, &duration); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, map[string]any{"id": id, "agentId": agentID, "agentName": agentName, "agentRole": role, "agentAvatarUrl": avatar, "companyId": cid, "status": status, "stage": stage, "summary": summary, "error": runErr, "trigger": trigger, "inputMessageIds": inputIDs, "inboxCount": inbox, "toolCallCount": tools, "tokenCount": tokens, "fingerprint": fingerprint, "startedAt": started, "updatedAt": updated, "finishedAt": finished, "durationMs": duration})
	}
	writeJSON(w, 200, out)
}

func (s *Server) agentRunEvents(w http.ResponseWriter, r *http.Request, companyID, runID string) {
	var one int
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT 1 FROM agent_runs WHERE id=$1 AND company_id=$2`, runID, companyID).Scan(&one); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	rows, err := s.Auth.Pool.Query(r.Context(), `SELECT id,run_id,agent_id,kind,level,title,data,created_at FROM agent_events WHERE run_id=$1 AND company_id=$2 ORDER BY created_at,id`, runID, companyID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, rid, aid, kind, level, title string
		var data, created any
		if err := rows.Scan(&id, &rid, &aid, &kind, &level, &title, &data, &created); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, map[string]any{"id": id, "runId": rid, "agentId": aid, "kind": kind, "level": level, "title": title, "data": data, "createdAt": created})
	}
	writeJSON(w, 200, out)
}

func (s *Server) agentTriage(w http.ResponseWriter, r *http.Request, companyID string) {
	hours := 24
	if n, err := strconv.Atoi(r.URL.Query().Get("sinceHours")); err == nil && n > 0 {
		if n > 720 {
			n = 720
		}
		hours = n
	}
	var (
		triageCount, triageSkip, triageWake, triageMeasured int
		triageCost, triageOverhead                          float64
	)
	row := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT COUNT(*)::int,
		       COUNT(*) FILTER (WHERE NOT actionable)::int,
		       COUNT(*) FILTER (WHERE actionable)::int,
		       COUNT(*) FILTER (WHERE measured)::int,
		       COALESCE(SUM(CASE WHEN measured THEN cost_usd ELSE 0 END),0)::double precision,
		       COALESCE(SUM(CASE WHEN actionable AND measured THEN cost_usd ELSE 0 END),0)::double precision
		  FROM agent_triages
		 WHERE company_id=$1 AND created_at > NOW() - ($2::int * INTERVAL '1 hour')`, companyID, hours)
	if err := row.Scan(&triageCount, &triageSkip, &triageWake, &triageMeasured, &triageCost, &triageOverhead); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	empty := func() []map[string]any { return []map[string]any{} }
	writeJSON(w, 200, map[string]any{
		"sinceHours": hours, "triageCount": triageCount, "triageSkipCount": triageSkip,
		"triageWakeCount": triageWake, "triageMeasuredCount": triageMeasured,
		"triageCostUsd": triageCost, "triageOverheadUsd": triageOverhead,
		"triageInputTokens": 0, "triageCachedInputTokens": 0, "triageOutputTokens": 0,
		"turnCount": 0, "turnCostUsd": 0, "avgTurnCostUsd": 0, "turnCacheHitRate": 0,
		"estimatedAvoidedUsd": 0, "estimatedNetSavingsUsd": -triageCost,
		"costEstimated": true, "byoaShare": 0,
		"unitPrices": empty(), "priceTable": agent.ModelPriceTable(),
		"perAgent": empty(), "recent": empty(),
	})
}

func (s *Server) agentLlmSpend(w http.ResponseWriter, r *http.Request, companyID string) {
	days := 30
	if n, err := strconv.Atoi(r.URL.Query().Get("sinceDays")); err == nil && n > 0 {
		if n > 365 {
			n = 365
		}
		days = n
	}
	rows, err := s.Auth.Pool.Query(r.Context(), `SELECT purpose,model,source,SUM(calls)::bigint,SUM(input_tokens)::bigint,SUM(output_tokens)::bigint,SUM(reasoning_tokens)::bigint,SUM(cost_usd)::double precision FROM llm_calls_rollup WHERE company_id=$1 AND bucket_hour>NOW()-($2::int*INTERVAL '1 day') GROUP BY purpose,model,source ORDER BY SUM(cost_usd) DESC`, companyID, days)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var purpose, model, source string
		var calls, inTok, outTok, reason int64
		var cost float64
		if err := rows.Scan(&purpose, &model, &source, &calls, &inTok, &outTok, &reason, &cost); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, map[string]any{"purpose": purpose, "model": model, "source": source, "calls": calls, "inputTokens": inTok, "outputTokens": outTok, "reasoningTokens": reason, "costUsd": cost})
	}
	writeJSON(w, 200, out)
}

// agentRunDetail composes a single run view: the agent_runs row, the
// first N agent_events for the run, and the aggregate llm_calls usage
// (by purpose/model) for the run. This is the natural devtools drill-
// down: list → run summary → events + ledger entries.
func (s *Server) agentRunDetail(w http.ResponseWriter, r *http.Request, companyID, runID string) {
	if runID == "" {
		writeErr(w, 400, "run id required")
		return
	}
	row := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT r.id, r.agent_id, COALESCE(p.name, r.agent_id), p.role, p.avatar_url,
		       r.company_id, r.status, r.stage, r.summary, r.error, r.trigger,
		       r.input_message_ids, r.inbox_count, r.tool_call_count, r.token_count,
		       r.fingerprint, r.started_at, r.updated_at, r.finished_at,
		       ROUND(EXTRACT(EPOCH FROM (COALESCE(r.finished_at, NOW())-r.started_at))*1000)::int
		  FROM agent_runs r
		  LEFT JOIN participants p ON p.id = r.agent_id AND p.company_id = r.company_id
		 WHERE r.id = $1 AND r.company_id = $2`, runID, companyID)
	var (
		id, agentID, agentName, status, stage string
		role, avatar                          *string
		companyIDOut                          string
		summary, errStr                       *string
		trigger                               *string
		inputMsgs                             []byte
		inboxCount, toolCount                 int
		tokens                                int
		fingerprint                           *string
		startedAt, updatedAt                  any
		finishedAt                            any
		durationMS                            *int
	)
	if err := row.Scan(&id, &agentID, &agentName, &role, &avatar, &companyIDOut, &status, &stage, &summary, &errStr, &trigger, &inputMsgs, &inboxCount, &toolCount, &tokens, &fingerprint, &startedAt, &updatedAt, &finishedAt, &durationMS); err != nil {
		writeErr(w, 404, "run not found")
		return
	}

	// First 50 events for the run.
	events, err := s.agentRunEventsRows(r.Context(), companyID, runID, 50)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// Aggregate llm_calls by purpose/model.
	llmRows, err := s.Auth.Pool.Query(r.Context(), `
		SELECT purpose, model, source, COUNT(*)::bigint, COALESCE(SUM(input_tokens),0)::bigint,
		       COALESCE(SUM(output_tokens),0)::bigint, COALESCE(SUM(reasoning_tokens),0)::bigint,
		       COALESCE(SUM(cost_usd),0)::double precision, COALESCE(SUM(latency_ms),0)::bigint
		  FROM llm_calls WHERE run_id = $1 AND company_id = $2
		 GROUP BY purpose, model, source
		 ORDER BY SUM(cost_usd) DESC`, runID, companyID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer llmRows.Close()
	llm := []map[string]any{}
	for llmRows.Next() {
		var purpose, model, source string
		var calls, inTok, outTok, reason, lat int64
		var cost float64
		if err := llmRows.Scan(&purpose, &model, &source, &calls, &inTok, &outTok, &reason, &cost, &lat); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		llm = append(llm, map[string]any{
			"purpose": purpose, "model": model, "source": source,
			"calls": calls, "inputTokens": inTok, "outputTokens": outTok,
			"reasoningTokens": reason, "costUsd": cost, "latencyMs": lat,
		})
	}
	writeJSON(w, 200, map[string]any{
		"id":              id,
		"agentId":         agentID,
		"agentName":       agentName,
		"role":            role,
		"avatarUrl":       avatar,
		"companyId":       companyIDOut,
		"status":          status,
		"stage":           stage,
		"summary":         summary,
		"error":           errStr,
		"trigger":         trigger,
		"inputMessageIds": inputMsgs,
		"inboxCount":      inboxCount,
		"toolCallCount":   toolCount,
		"tokenCount":      tokens,
		"fingerprint":     fingerprint,
		"startedAt":       startedAt,
		"updatedAt":       updatedAt,
		"finishedAt":      finishedAt,
		"durationMs":      durationMS,
		"events":          events,
		"llmCalls":        llm,
	})
}

// agentRunEventsRows returns up to limit events for the run (used both
// by the dedicated /runs/:id/events endpoint and the /runs/:id detail
// composition).
func (s *Server) agentRunEventsRows(ctx context.Context, companyID, runID string, limit int) ([]map[string]any, error) {
	rows, err := s.Auth.Pool.Query(ctx, `
		SELECT id, run_id, agent_id, kind, level, title, data, created_at
		  FROM agent_events
		 WHERE run_id = $1 AND company_id = $2
		 ORDER BY created_at, id
		 LIMIT $3`, runID, companyID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, rid, aid, kind, level, title string
		var data, created any
		if err := rows.Scan(&id, &rid, &aid, &kind, &level, &title, &data, &created); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"id": id, "runId": rid, "agentId": aid, "kind": kind,
			"level": level, "title": title, "data": data, "createdAt": created,
		})
	}
	return out, nil
}
