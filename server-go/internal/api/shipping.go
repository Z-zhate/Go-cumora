package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

var shippingTransitions = map[string]map[string]bool{
	"draft":     {"contract": true, "paused": true, "archived": true},
	"contract":  {"building": true, "draft": true, "paused": true, "archived": true},
	"building":  {"verifying": true, "paused": true, "archived": true},
	"verifying": {"building": true, "ready": true, "paused": true, "archived": true},
	"ready":     {"releasing": true, "building": true, "paused": true, "archived": true},
	"releasing": {"watching": true, "ready": true, "paused": true, "archived": true},
	"watching":  {"learned": true, "releasing": true, "paused": true, "archived": true},
	"learned":   {"building": true, "archived": true},
	"paused":    {"draft": true, "contract": true, "building": true, "verifying": true, "ready": true, "archived": true},
	"archived":  {},
}

func (s *Server) shippingTenant(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	userID := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return "", "", false
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), userID, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return "", "", false
	}
	return userID, companyID, true
}

func (s *Server) handleShipping(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/shipping/"), "/")
	parts := strings.Split(path, "/")
	known := (path == "overview" && r.Method == http.MethodGet) ||
		(path == "features" && r.Method == http.MethodPost) ||
		(path == "friction" && (r.Method == http.MethodGet || r.Method == http.MethodPost)) ||
		(len(parts) == 2 && parts[0] == "features" && (r.Method == http.MethodGet || r.Method == http.MethodPatch)) ||
		(len(parts) == 3 && parts[0] == "features" && (parts[2] == "transition" || parts[2] == "invariants" || parts[2] == "verifications" || parts[2] == "regressions" || parts[2] == "releases") && r.Method == http.MethodPost) ||
		(len(parts) == 4 && parts[0] == "features" && (parts[2] == "invariants" || parts[2] == "verifications" || parts[2] == "regressions") && r.Method == http.MethodPatch) ||
		(len(parts) == 5 && parts[0] == "features" && parts[2] == "releases" && parts[4] == "action" && r.Method == http.MethodPost) ||
		(len(parts) == 2 && parts[0] == "friction" && r.Method == http.MethodPatch)
	if !known {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if _, ok := r.Context().Value(userKey).(string); !ok {
		s.withAuth(s.handleShipping)(w, r)
		return
	}
	userID, companyID, ok := s.shippingTenant(w, r)
	if !ok {
		return
	}
	if path == "overview" {
		s.shippingOverview(w, r, companyID)
		return
	}
	if path == "features" {
		s.shippingCreateFeature(w, r, userID, companyID)
		return
	}
	if path == "friction" && r.Method == http.MethodGet {
		s.shippingFrictionList(w, r, companyID)
		return
	}
	if path == "friction" && r.Method == http.MethodPost {
		s.shippingFrictionCreate(w, r, userID, companyID)
		return
	}
	if len(parts) >= 2 && parts[0] == "features" {
		featureID := parts[1]
		if len(parts) == 2 && r.Method == http.MethodGet {
			s.shippingFeatureDetail(w, r, companyID, featureID)
			return
		}
		if len(parts) == 2 {
			s.shippingPatchFeature(w, r, userID, companyID, featureID)
			return
		}
		if len(parts) == 3 {
			switch parts[2] {
			case "transition":
				s.shippingTransition(w, r, userID, companyID, featureID)
			case "invariants":
				s.shippingCreateInvariant(w, r, userID, companyID, featureID)
			case "verifications":
				s.shippingCreateVerification(w, r, userID, companyID, featureID)
			case "regressions":
				s.shippingCreateRegression(w, r, userID, companyID, featureID)
			case "releases":
				s.shippingCreateRelease(w, r, userID, companyID, featureID)
			}
			return
		}
		if len(parts) == 4 {
			switch parts[2] {
			case "invariants":
				s.shippingPatchInvariant(w, r, userID, companyID, featureID, parts[3])
			case "verifications":
				s.shippingPatchVerification(w, r, userID, companyID, featureID, parts[3])
			case "regressions":
				s.shippingPatchRegression(w, r, userID, companyID, featureID, parts[3])
			}
			return
		}
		if len(parts) == 5 {
			s.shippingReleaseAction(w, r, userID, companyID, featureID, parts[3])
			return
		}
	}
	if len(parts) == 2 && parts[0] == "friction" {
		s.shippingPatchFriction(w, r, userID, companyID, parts[1])
		return
	}
	http.Error(w, "not found", http.StatusNotFound)
}

func writeRawJSON(w http.ResponseWriter, status int, raw []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (s *Server) shippingFeatureJSON(r *http.Request, companyID, featureID string) ([]byte, error) {
	var raw []byte
	err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT jsonb_build_object(
			'id', f.id, 'title', f.title, 'problem', f.problem,
			'desiredOutcome', f.desired_outcome, 'contractSummary', f.contract_summary,
			'status', f.status, 'priority', f.priority, 'riskLevel', f.risk_level,
			'releaseTarget', f.release_target, 'builderIds', f.builder_ids,
			'projectId', f.project_id, 'conversationId', f.conversation_id,
			'documentId', f.document_id, 'boardCardId', f.board_card_id,
			'createdBy', f.created_by, 'updatedBy', f.updated_by,
			'createdAt', f.created_at, 'updatedAt', f.updated_at, 'archivedAt', f.archived_at,
			'invariants', COALESCE((SELECT jsonb_agg(jsonb_build_object('id',i.id,'title',i.title,'description',i.description,'kind',i.kind,'required',i.required,'position',i.position,'createdBy',i.created_by,'createdAt',i.created_at,'updatedAt',i.updated_at) ORDER BY i.position,i.created_at) FROM shipping_invariants i WHERE i.feature_id=f.id),'[]'::jsonb),
			'verifications', COALESCE((SELECT jsonb_agg(jsonb_build_object('id',v.id,'invariantId',v.invariant_id,'title',v.title,'description',v.description,'method',v.method,'required',v.required,'status',v.status,'ownerId',v.owner_id,'verifiedById',v.verified_by_id,'builderIds',v.builder_ids,'evidence',v.evidence,'notes',v.notes,'position',v.position,'dueAt',v.due_at,'completedAt',v.completed_at,'createdBy',v.created_by,'createdAt',v.created_at,'updatedAt',v.updated_at) ORDER BY v.position,v.created_at) FROM shipping_verifications v WHERE v.feature_id=f.id),'[]'::jsonb),
			'releases', COALESCE((SELECT jsonb_agg(jsonb_build_object('id',x.id,'environment',x.environment,'status',x.status,'version',x.version,'commitSha',x.commit_sha,'startedBy',x.started_by,'approvedBy',x.approved_by,'releaseNotes',x.release_notes,'rollbackPlan',x.rollback_plan,'knownGaps',x.known_gaps,'baseline',x.baseline,'smokeEvidence',x.smoke_evidence,'readbackDueAt',x.readback_due_at,'readbackStatus',x.readback_status,'readbackEvidence',x.readback_evidence,'startedAt',x.started_at,'completedAt',x.completed_at,'rolledBackAt',x.rolled_back_at,'rollbackReason',x.rollback_reason,'createdAt',x.created_at,'updatedAt',x.updated_at) ORDER BY x.created_at DESC) FROM shipping_releases x WHERE x.feature_id=f.id),'[]'::jsonb),
			'frictions', COALESCE((SELECT jsonb_agg(jsonb_build_object('id',q.id,'title',q.title,'description',q.description,'source',q.source,'severity',q.severity,'frequency',q.frequency,'status',q.status,'reporterId',q.reporter_id,'conversationId',q.conversation_id,'messageId',q.message_id,'evidence',q.evidence,'occurrenceCount',q.occurrence_count,'firstSeenAt',q.first_seen_at,'lastSeenAt',q.last_seen_at) ORDER BY q.last_seen_at DESC) FROM shipping_friction_reports q WHERE q.feature_id=f.id),'[]'::jsonb),
			'regressions', COALESCE((SELECT jsonb_agg(jsonb_build_object('id',g.id,'invariantId',g.invariant_id,'sourceVerificationId',g.source_verification_id,'title',g.title,'kind',g.kind,'command',g.command,'expected',g.expected,'status',g.status,'lastResult',g.last_result,'lastEvidence',g.last_evidence,'lastRunAt',g.last_run_at,'createdBy',g.created_by,'createdAt',g.created_at,'updatedAt',g.updated_at) ORDER BY g.updated_at DESC) FROM shipping_regressions g WHERE g.feature_id=f.id),'[]'::jsonb),
			'events', COALESCE((SELECT jsonb_agg(jsonb_build_object('id',e.id,'actorId',e.actor_id,'kind',e.kind,'data',e.data,'createdAt',e.created_at) ORDER BY e.created_at) FROM shipping_events e WHERE e.feature_id=f.id),'[]'::jsonb)
		)
		  FROM shipping_features f WHERE f.id=$1 AND f.company_id=$2`, featureID, companyID).Scan(&raw)
	return raw, err
}

func (s *Server) shippingOverview(w http.ResponseWriter, r *http.Request, companyID string) {
	var raw []byte
	err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT jsonb_build_object(
			'features', COALESCE((SELECT jsonb_agg(jsonb_build_object('id',f.id,'title',f.title,'status',f.status,'priority',f.priority,'riskLevel',f.risk_level,'releaseTarget',f.release_target,'builderIds',f.builder_ids,'projectId',f.project_id,'updatedAt',f.updated_at,'requiredSquares',(SELECT count(*) FROM shipping_verifications v WHERE v.feature_id=f.id AND v.required),'passedSquares',(SELECT count(*) FROM shipping_verifications v WHERE v.feature_id=f.id AND v.required AND v.status='passed'),'failedSquares',(SELECT count(*) FROM shipping_verifications v WHERE v.feature_id=f.id AND v.status='failed')) ORDER BY CASE f.priority WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 ELSE 3 END,f.updated_at DESC) FROM shipping_features f WHERE f.company_id=$1 AND f.status<>'archived'),'[]'::jsonb),
			'friction', COALESCE((SELECT jsonb_agg(jsonb_build_object('id',q.id,'featureId',q.feature_id,'title',q.title,'description',q.description,'source',q.source,'severity',q.severity,'frequency',q.frequency,'status',q.status,'occurrenceCount',q.occurrence_count,'lastSeenAt',q.last_seen_at) ORDER BY q.last_seen_at DESC) FROM shipping_friction_reports q WHERE q.company_id=$1 AND q.status IN ('open','triaged','planned')),'[]'::jsonb),
			'dueReadbacks', COALESCE((SELECT jsonb_agg(jsonb_build_object('id',x.id,'featureId',x.feature_id,'featureTitle',f.title,'readbackDueAt',x.readback_due_at,'readbackStatus',x.readback_status) ORDER BY x.readback_due_at) FROM shipping_releases x JOIN shipping_features f ON f.id=x.feature_id WHERE f.company_id=$1 AND x.environment='production' AND x.status='succeeded' AND x.readback_status IN ('pending','overdue') AND (x.readback_status='overdue' OR x.readback_due_at<=NOW())),'[]'::jsonb)
		)`, companyID).Scan(&raw)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeRawJSON(w, 200, raw)
}

func (s *Server) shippingFeatureDetail(w http.ResponseWriter, r *http.Request, companyID, featureID string) {
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	writeRawJSON(w, 200, raw)
}

func decodeShippingBody(r *http.Request) map[string]any {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	return body
}
func textField(body map[string]any, key string, max int) string {
	v, _ := body[key].(string)
	v = strings.TrimSpace(v)
	if len(v) > max {
		v = v[:max]
	}
	return v
}
func stringList(body map[string]any, key string) []string {
	arr, _ := body[key].([]any)
	out := []string{}
	seen := map[string]bool{}
	for _, v := range arr {
		if x, ok := v.(string); ok && strings.TrimSpace(x) != "" && !seen[x] {
			out = append(out, strings.TrimSpace(x))
			seen[x] = true
		}
	}
	return out
}
func validShipping(v string, allowed map[string]bool, fallback string) string {
	if allowed[v] {
		return v
	}
	return fallback
}

func (s *Server) shippingCreateFeature(w http.ResponseWriter, r *http.Request, userID, companyID string) {
	body := decodeShippingBody(r)
	title := textField(body, "title", 300)
	if title == "" {
		writeErr(w, 400, "title required")
		return
	}
	builders := stringList(body, "builderIds")
	id := "ship-" + shortID() + shortID()[:6]
	if _, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO shipping_features (id,company_id,title,problem,desired_outcome,contract_summary,priority,risk_level,release_target,builder_ids,created_by,updated_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11,$11)`, id, companyID, title, textField(body, "problem", 20000), textField(body, "desiredOutcome", 20000), textField(body, "contractSummary", 20000), validShipping(textField(body, "priority", 20), map[string]bool{"critical": true, "high": true, "medium": true, "low": true}, "medium"), validShipping(textField(body, "riskLevel", 20), map[string]bool{"critical": true, "high": true, "medium": true, "low": true}, "medium"), textField(body, "releaseTarget", 2000), mustJSONString(builders), userID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defaults := []struct {
		title, method string
		pos           float64
	}{{"Walk the critical user path", "user_path", 10}, {"Prove trace coverage and diagnostic evidence", "trace", 20}, {"Verify release notes and known gaps", "release_note", 30}}
	for _, v := range defaults {
		_, _ = s.Auth.Pool.Exec(r.Context(), `INSERT INTO shipping_verifications (id,feature_id,title,method,required,builder_ids,position,created_by) VALUES ($1,$2,$3,$4,TRUE,$5::jsonb,$6,$7)`, `sv-`+shortID()+shortID()[:4], id, v.title, v.method, mustJSONString(builders), v.pos, userID)
	}
	_, _ = s.Auth.Pool.Exec(r.Context(), `INSERT INTO shipping_events (id,company_id,feature_id,actor_id,kind,data) VALUES ($1,$2,$3,$4,'feature.created',$5::jsonb)`, `se-`+shortID()+shortID()[:4], companyID, id, userID, `{"title":"`+strings.ReplaceAll(title, `"`, `\"`)+`"}`)
	raw, err := s.shippingFeatureJSON(r, companyID, id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeRawJSON(w, 201, raw)
}

func mustJSONString(v any) string { b, _ := json.Marshal(v); return string(b) }

func (s *Server) shippingPatchFeature(w http.ResponseWriter, r *http.Request, userID, companyID, featureID string) {
	body := decodeShippingBody(r)
	if _, err := s.Auth.Pool.Exec(r.Context(), `UPDATE shipping_features SET title=COALESCE(NULLIF($1,''),title),problem=COALESCE($2,problem),desired_outcome=COALESCE($3,desired_outcome),contract_summary=COALESCE($4,contract_summary),priority=COALESCE(NULLIF($5,''),priority),risk_level=COALESCE(NULLIF($6,''),risk_level),release_target=COALESCE($7,release_target),updated_by=$8,updated_at=NOW() WHERE id=$9 AND company_id=$10 AND status<>'archived'`, textField(body, "title", 300), bodyStringOrNil(body, "problem"), bodyStringOrNil(body, "desiredOutcome"), bodyStringOrNil(body, "contractSummary"), bodyStringOrNil(body, "priority"), bodyStringOrNil(body, "riskLevel"), bodyStringOrNil(body, "releaseTarget"), userID, featureID, companyID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	writeRawJSON(w, 200, raw)
}
func bodyStringOrNil(b map[string]any, k string) any {
	if v, ok := b[k]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return nil
}

func (s *Server) shippingTransition(w http.ResponseWriter, r *http.Request, userID, companyID, featureID string) {
	body := decodeShippingBody(r)
	to := textField(body, "status", 20)
	var from string
	var problem, desired, summary string
	var builders []string
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT status,problem,desired_outcome,contract_summary,builder_ids FROM shipping_features WHERE id=$1 AND company_id=$2`, featureID, companyID).Scan(&from, &problem, &desired, &summary, &builders); err != nil {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	if !shippingTransitions[from][to] {
		writeErr(w, 409, fmt.Sprintf("invalid feature transition: %s → %s", from, to))
		return
	}
	if to == "contract" && (strings.TrimSpace(problem) == "" || strings.TrimSpace(desired) == "" || strings.TrimSpace(summary) == "") {
		writeErr(w, 409, "problem, desired outcome, and contract summary are required before contract")
		return
	}
	if to == "building" && len(builders) == 0 {
		writeErr(w, 409, "at least one builder is required before building")
		return
	}
	if _, err := s.Auth.Pool.Exec(r.Context(), `UPDATE shipping_features SET status=$1,updated_by=$2,updated_at=NOW(),archived_at=CASE WHEN $1='archived' THEN NOW() ELSE archived_at END WHERE id=$3 AND company_id=$4`, to, userID, featureID, companyID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeRawJSON(w, 200, raw)
}

func (s *Server) shippingCreateInvariant(w http.ResponseWriter, r *http.Request, userID, companyID, featureID string) {
	if !s.shippingFeatureExists(r, companyID, featureID) {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	body := decodeShippingBody(r)
	title := textField(body, "title", 300)
	if title == "" {
		writeErr(w, 400, "title required")
		return
	}
	var pos float64
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT COALESCE(max(position),0)+10 FROM shipping_invariants WHERE feature_id=$1`, featureID).Scan(&pos)
	id := "si-" + shortID() + shortID()[:4]
	_, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO shipping_invariants(id,feature_id,title,description,kind,required,position,created_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, id, featureID, title, textField(body, "description", 20000), validShipping(textField(body, "kind", 30), map[string]bool{"behavior": true, "architecture": true, "data": true, "security": true, "performance": true, "ux": true, "operability": true}, "behavior"), bodyBool(body, "required", true), pos, userID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeRawJSON(w, 201, raw)
}
func (s *Server) shippingPatchInvariant(w http.ResponseWriter, r *http.Request, userID, companyID, featureID, invID string) {
	if !s.shippingFeatureExists(r, companyID, featureID) {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	body := decodeShippingBody(r)
	_, err := s.Auth.Pool.Exec(r.Context(), `UPDATE shipping_invariants SET title=COALESCE(NULLIF($1,''),title),description=COALESCE($2,description),required=COALESCE($3,required),updated_at=NOW() WHERE id=$4 AND feature_id=$5`, textField(body, "title", 300), bodyStringOrNil(body, "description"), bodyBoolPtr(body, "required"), invID, featureID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 404, "invariant not found")
		return
	}
	writeRawJSON(w, 200, raw)
}
func (s *Server) shippingCreateVerification(w http.ResponseWriter, r *http.Request, userID, companyID, featureID string) {
	if !s.shippingFeatureExists(r, companyID, featureID) {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	body := decodeShippingBody(r)
	title := textField(body, "title", 300)
	if title == "" {
		writeErr(w, 400, "title required")
		return
	}
	var pos float64
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT COALESCE(max(position),0)+10 FROM shipping_verifications WHERE feature_id=$1`, featureID).Scan(&pos)
	id := "sv-" + shortID() + shortID()[:4]
	owner := bodyStringOrNil(body, "ownerId")
	builders := stringList(body, "builderIds")
	_, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO shipping_verifications(id,feature_id,invariant_id,title,description,method,required,owner_id,builder_ids,position,due_at,created_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11,$12)`, id, featureID, bodyStringOrNil(body, "invariantId"), title, textField(body, "description", 20000), validShipping(textField(body, "method", 40), map[string]bool{"user_path": true, "property": true, "trace": true, "data_reconciliation": true, "design_qa": true, "security": true, "performance": true, "release_note": true}, "user_path"), bodyBool(body, "required", true), owner, mustJSONString(builders), pos, nil, userID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeRawJSON(w, 201, raw)
}

func (s *Server) shippingPatchVerification(w http.ResponseWriter, r *http.Request, userID, companyID, featureID, verificationID string) {
	if !s.shippingFeatureExists(r, companyID, featureID) {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	body := decodeShippingBody(r)
	status := textField(body, "status", 20)
	if status != "pending" && status != "running" && status != "passed" && status != "failed" && status != "waived" {
		status = "pending"
	}
	evidence := bodyArrayJSON(body, "evidence")
	if (status == "passed" || status == "failed") && evidence == "[]" {
		writeErr(w, 409, "passed/failed verification requires evidence")
		return
	}
	_, err := s.Auth.Pool.Exec(r.Context(), `UPDATE shipping_verifications SET status=$1,evidence=$2::jsonb,notes=COALESCE($3,notes),verified_by_id=CASE WHEN $1 IN ('passed','failed','waived') THEN $4 ELSE verified_by_id END,completed_at=CASE WHEN $1 IN ('passed','failed','waived') THEN NOW() ELSE completed_at END,updated_at=NOW() WHERE id=$5 AND feature_id=$6`, status, evidence, bodyStringOrNil(body, "notes"), userID, verificationID, featureID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 404, "verification not found")
		return
	}
	writeRawJSON(w, 200, raw)
}

func (s *Server) shippingCreateRelease(w http.ResponseWriter, r *http.Request, userID, companyID, featureID string) {
	if !s.shippingFeatureExists(r, companyID, featureID) {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	body := decodeShippingBody(r)
	env := textField(body, "environment", 20)
	if !map[string]bool{"development": true, "staging": true, "canary": true, "production": true}[env] {
		writeErr(w, 400, "valid environment required")
		return
	}
	id := "sr-" + shortID() + shortID()[:4]
	_, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO shipping_releases(id,feature_id,environment,version,commit_sha,release_notes,rollback_plan,known_gaps,baseline,readback_due_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9::jsonb,$10)`, id, featureID, env, bodyStringOrNil(body, "version"), bodyStringOrNil(body, "commitSha"), textField(body, "releaseNotes", 20000), textField(body, "rollbackPlan", 20000), bodyArrayJSON(body, "knownGaps"), bodyArrayJSON(body, "baseline"), nil)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeRawJSON(w, 201, raw)
}
func (s *Server) shippingReleaseAction(w http.ResponseWriter, r *http.Request, userID, companyID, featureID, releaseID string) {
	if !s.shippingFeatureExists(r, companyID, featureID) {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	body := decodeShippingBody(r)
	action := textField(body, "action", 30)
	var status, env string
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT status,environment FROM shipping_releases WHERE id=$1 AND feature_id=$2`, releaseID, featureID).Scan(&status, &env); err != nil {
		writeErr(w, 404, "release not found")
		return
	}
	switch action {
	case "approve":
		if status != "planned" {
			writeErr(w, 409, "only planned releases can be approved")
			return
		}
		status = "approved"
	case "start":
		if status != "planned" && status != "approved" {
			writeErr(w, 409, "release is not approved to start")
			return
		}
		status = "running"
	case "succeed":
		if status != "running" {
			writeErr(w, 409, "only a running release can succeed")
			return
		}
		if bodyArrayJSON(body, "evidence") == "[]" {
			writeErr(w, 409, "a successful release requires smoke evidence")
			return
		}
		status = "succeeded"
	case "fail":
		if status != "running" {
			writeErr(w, 409, "only a running release can fail")
			return
		}
		if bodyArrayJSON(body, "evidence") == "[]" {
			writeErr(w, 409, "a failed release requires diagnostic evidence")
			return
		}
		status = "failed"
	case "readback_pass", "readback_fail":
		// Readback applies ONLY to successful production releases and
		// requires production evidence (shipping-router.ts parity).
		if env != "production" || status != "succeeded" {
			writeErr(w, 409, "readback applies only to successful production releases")
			return
		}
		evidence := bodyArrayJSON(body, "evidence")
		if evidence == "[]" {
			writeErr(w, 409, "readback requires production evidence")
			return
		}
		readbackStatus := "passed"
		if action == "readback_fail" {
			readbackStatus = "failed"
		}
		if _, err := s.Auth.Pool.Exec(r.Context(), `
			UPDATE shipping_releases SET readback_status=$1, readback_evidence=$2::jsonb, updated_at=NOW() WHERE id=$3`,
			readbackStatus, evidence, releaseID); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if action == "readback_fail" {
			// Promote the failed readback into the friction inbox (source_key
			// upsert: occurrence_count bumps rather than duplicating).
			if _, err := s.Auth.Pool.Exec(r.Context(), `
				INSERT INTO shipping_friction_reports
				  (id, company_id, feature_id, reporter_id, source, source_key, title, description, severity, frequency, status, evidence)
				VALUES ($1,$2,$3,$4,'production-readback',$5,$6,$7,'critical','frequent','open',$8::jsonb)
				ON CONFLICT (company_id, source_key) WHERE source_key IS NOT NULL
				DO UPDATE SET occurrence_count=shipping_friction_reports.occurrence_count+1,
				              last_seen_at=NOW(), updated_at=NOW(), status='open', evidence=EXCLUDED.evidence`,
				"fr-"+shortID()+shortID()[:4], companyID, featureID, userID, "readback:"+releaseID,
				"Production readback failed", "Observed production behavior diverged from the release baseline; investigate and add a replayable regression.",
				evidence); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			if _, err := s.Auth.Pool.Exec(r.Context(), `
				UPDATE shipping_features SET status='building', updated_by=$1, updated_at=NOW() WHERE id=$2`,
				userID, featureID); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
		}
		raw, err := s.shippingFeatureJSON(r, companyID, featureID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeRawJSON(w, 200, raw)
		return
	case "rollback":
		if status != "running" && status != "succeeded" && status != "failed" {
			writeErr(w, 409, "only an active or completed release can be rolled back")
			return
		}
		if textField(body, "reason", 4000) == "" {
			writeErr(w, 409, "rollback requires a reason")
			return
		}
		status = "rolled_back"
	default:
		writeErr(w, 400, "invalid release action")
		return
	}
	var err error
	if action == "succeed" {
		_, err = s.Auth.Pool.Exec(r.Context(), `UPDATE shipping_releases SET status=$1,smoke_evidence=$2::jsonb,completed_at=NOW(),readback_due_at=CASE WHEN environment='production' THEN COALESCE(readback_due_at,NOW()+INTERVAL '24 hours') ELSE readback_due_at END,updated_at=NOW() WHERE id=$3`, status, bodyArrayJSON(body, "evidence"), releaseID)
	} else {
		_, err = s.Auth.Pool.Exec(r.Context(), `UPDATE shipping_releases SET status=$1,approved_by=CASE WHEN $1='approved' THEN $2 ELSE approved_by END,started_by=CASE WHEN $1='running' THEN $2 ELSE started_by END,started_at=CASE WHEN $1='running' THEN NOW() ELSE started_at END,rolled_back_at=CASE WHEN $1='rolled_back' THEN NOW() ELSE rolled_back_at END,rollback_reason=CASE WHEN $1='rolled_back' THEN $3 ELSE rollback_reason END,updated_at=NOW() WHERE id=$4`, status, userID, textField(body, "reason", 4000), releaseID)
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if action == "start" {
		_, _ = s.Auth.Pool.Exec(r.Context(), `UPDATE shipping_features SET status='releasing',updated_by=$1,updated_at=NOW() WHERE id=$2`, userID, featureID)
	}
	if action == "succeed" && env == "production" {
		_, _ = s.Auth.Pool.Exec(r.Context(), `UPDATE shipping_features SET status='watching',updated_by=$1,updated_at=NOW() WHERE id=$2`, userID, featureID)
	}
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeRawJSON(w, 200, raw)
}

func (s *Server) shippingFeatureExists(r *http.Request, companyID, id string) bool {
	var one int
	return s.Auth.Pool.QueryRow(r.Context(), `SELECT 1 FROM shipping_features WHERE id=$1 AND company_id=$2`, id, companyID).Scan(&one) == nil
}
func bodyBool(b map[string]any, k string, fallback bool) bool {
	v, ok := b[k].(bool)
	if !ok {
		return fallback
	}
	return v
}
func bodyBoolPtr(b map[string]any, k string) any {
	if v, ok := b[k].(bool); ok {
		return v
	}
	return nil
}
func bodyArrayJSON(b map[string]any, k string) string {
	v, ok := b[k]
	if !ok {
		return "[]"
	}
	if arr, ok := v.([]any); ok {
		raw, _ := json.Marshal(arr)
		return string(raw)
	}
	return "[]"
}

func (s *Server) shippingFrictionList(w http.ResponseWriter, r *http.Request, companyID string) {
	rows, err := s.Auth.Pool.Query(r.Context(), `SELECT id,feature_id,title,description,source,severity,frequency,status,occurrence_count,last_seen_at FROM shipping_friction_reports WHERE company_id=$1 AND status IN ('open','triaged','planned') ORDER BY last_seen_at DESC`, companyID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id string
		var featureID *string
		var title, description, source, severity, frequency, status string
		var count int
		var last any
		if err := rows.Scan(&id, &featureID, &title, &description, &source, &severity, &frequency, &status, &count, &last); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, map[string]any{"id": id, "featureId": featureID, "title": title, "description": description, "source": source, "severity": severity, "frequency": frequency, "status": status, "occurrenceCount": count, "lastSeenAt": last})
	}
	writeJSON(w, 200, out)
}
func (s *Server) shippingFrictionCreate(w http.ResponseWriter, r *http.Request, userID, companyID string) {
	body := decodeShippingBody(r)
	title := textField(body, "title", 300)
	if title == "" {
		writeErr(w, 400, "title required")
		return
	}
	id := "fr-" + shortID() + shortID()[:4]
	_, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO shipping_friction_reports(id,company_id,feature_id,reporter_id,source,title,description,severity,frequency,status,evidence) VALUES($1,$2,$3,$4,'manual',$5,$6,$7,$8,'open',$9::jsonb)`, id, companyID, bodyStringOrNil(body, "featureId"), userID, title, textField(body, "description", 20000), validShipping(textField(body, "severity", 20), map[string]bool{"critical": true, "high": true, "medium": true, "low": true}, "medium"), validShipping(textField(body, "frequency", 20), map[string]bool{"once": true, "occasional": true, "frequent": true, "constant": true}, "once"), bodyArrayJSON(body, "evidence"))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "title": title, "status": "open"})
}
func (s *Server) shippingPatchFriction(w http.ResponseWriter, r *http.Request, userID, companyID, frictionID string) {
	body := decodeShippingBody(r)
	featureID := bodyStringOrNil(body, "featureId")
	var occurrence int
	if body["incrementOccurrence"] == true {
		occurrence = 1
	}
	_, err := s.Auth.Pool.Exec(r.Context(), `UPDATE shipping_friction_reports SET feature_id=CASE WHEN $1 THEN $2 ELSE feature_id END,title=COALESCE($3,title),description=COALESCE($4,description),severity=COALESCE($5,severity),frequency=COALESCE($6,frequency),status=COALESCE($7,status),evidence=COALESCE($8::jsonb,evidence),occurrence_count=occurrence_count+$9,last_seen_at=CASE WHEN $9>0 THEN NOW() ELSE last_seen_at END,updated_at=NOW() WHERE id=$10 AND company_id=$11`, body["featureId"] != nil, featureID, bodyStringOrNil(body, "title"), bodyStringOrNil(body, "description"), bodyStringOrNil(body, "severity"), bodyStringOrNil(body, "frequency"), bodyStringOrNil(body, "status"), nullableJSON(body, "evidence"), occurrence, frictionID, companyID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	var one int
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT 1 FROM shipping_friction_reports WHERE id=$1 AND company_id=$2`, frictionID, companyID).Scan(&one); err != nil {
		writeErr(w, 404, "friction report not found")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "actorId": userID})
}

func (s *Server) shippingCreateRegression(w http.ResponseWriter, r *http.Request, userID, companyID, featureID string) {
	if !s.shippingFeatureExists(r, companyID, featureID) {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	body := decodeShippingBody(r)
	title := textField(body, "title", 300)
	if title == "" {
		writeErr(w, 400, "title required")
		return
	}
	id := "rg-" + shortID() + shortID()[:4]
	_, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO shipping_regressions(id,feature_id,invariant_id,source_verification_id,title,kind,command,expected,status,created_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, id, featureID, bodyStringOrNil(body, "invariantId"), bodyStringOrNil(body, "sourceVerificationId"), title, validShipping(textField(body, "kind", 30), map[string]bool{"automated": true, "benchmark": true, "manual_replay": true, "monitor": true}, "automated"), bodyStringOrNil(body, "command"), textField(body, "expected", 20000), validShipping(textField(body, "status", 20), map[string]bool{"active": true, "passing": true, "failing": true, "disabled": true}, "active"), userID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeRawJSON(w, 201, raw)
}

func (s *Server) shippingPatchRegression(w http.ResponseWriter, r *http.Request, userID, companyID, featureID, regressionID string) {
	if !s.shippingFeatureExists(r, companyID, featureID) {
		writeErr(w, 404, "shipping feature not found")
		return
	}
	body := decodeShippingBody(r)
	evidence := nullableJSON(body, "lastEvidence")
	_, err := s.Auth.Pool.Exec(r.Context(), `UPDATE shipping_regressions SET title=COALESCE($1,title),kind=COALESCE($2,kind),command=COALESCE($3,command),expected=COALESCE($4,expected),status=COALESCE($5,status),last_result=COALESCE($6,last_result),last_evidence=COALESCE($7::jsonb,last_evidence),last_run_at=CASE WHEN $6 IS NOT NULL OR $7 IS NOT NULL THEN NOW() ELSE last_run_at END,updated_at=NOW() WHERE id=$8 AND feature_id=$9`, bodyStringOrNil(body, "title"), bodyStringOrNil(body, "kind"), bodyStringOrNil(body, "command"), bodyStringOrNil(body, "expected"), bodyStringOrNil(body, "status"), bodyStringOrNil(body, "lastResult"), evidence, regressionID, featureID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	raw, err := s.shippingFeatureJSON(r, companyID, featureID)
	if err != nil {
		writeErr(w, 404, "regression not found")
		return
	}
	_ = userID
	writeRawJSON(w, 200, raw)
}

func nullableJSON(body map[string]any, key string) any {
	if v, ok := body[key]; ok {
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	return nil
}
