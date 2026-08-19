package api

import (
	"net/http"
	"strconv"
	"strings"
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
	var raw any
	err := s.Auth.Pool.QueryRow(r.Context(), `SELECT jsonb_build_object('sinceHours',$2,'total',COUNT(*)::int,'actionable',COUNT(*) FILTER (WHERE actionable)::int,'skipped',COUNT(*) FILTER (WHERE NOT actionable)::int,'costUsd',COALESCE(SUM(cost_usd),0)) FROM agent_triages WHERE company_id=$1 AND created_at>NOW()-($2::int*INTERVAL '1 hour')`, companyID, hours).Scan(&raw)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, raw)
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
	writeJSON(w, 200, map[string]any{"sinceDays": days, "rows": out})
}
