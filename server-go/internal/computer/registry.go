package computer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/runtime"
	"github.com/jackc/pgx/v5"
)

const agentTokenTTL = 2 * time.Hour

var pairableEngines = map[string]bool{"claude": true, "codex": true}

// Computer is the GET /computers row shape expected by the web client.
type Computer struct {
	ID                  string     `json:"id"`
	CompanyID           string     `json:"company_id"`
	OwnerUserID         *string    `json:"owner_user_id"`
	Name                string     `json:"name"`
	Kind                string     `json:"kind"`
	AvailableEngines    []string   `json:"available_engines"`
	Status              string     `json:"status"`
	LastSeenAt          *time.Time `json:"last_seen_at"`
	PairedAt            *time.Time `json:"paired_at"`
	DaemonVersion       *string    `json:"daemon_version,omitempty"`
	DaemonSupervised    *bool      `json:"daemon_supervised,omitempty"`
	LatestDaemonVersion *string    `json:"latest_daemon_version,omitempty"`
	DaemonOutdated      bool       `json:"daemon_outdated,omitempty"`
}

// PairResult is the daemon bootstrap response body.
type PairResult struct {
	ComputerID  string `json:"computerId"`
	CompanyID   string `json:"companyId"`
	DeviceToken string `json:"deviceToken"`
}

// ComputerAgent is the daemon discovery payload.
type ComputerAgent struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Role      *string `json:"role"`
	Engine    *string `json:"engine"`
	Model     *string `json:"model"`
	FastModel *string `json:"fastModel"`
}

// AssignResult is the UI response when an agent is moved between hosts.
type AssignResult struct {
	Kind   string `json:"kind"`
	Engine string `json:"engine"`
}

// CloudComputerID mirrors registry.ts cloudComputerId.
func CloudComputerID(companyID string) string {
	return "cloud-" + companyID
}

// EnsureCloudComputer idempotently creates the managed cloud host row.
func (r *Registry) EnsureCloudComputer(ctx context.Context, companyID string) error {
	_, err := r.Store.Pool.Exec(ctx, `
		INSERT INTO computers (id, company_id, name, kind, available_engines, status)
		VALUES ($1, $2, '全能个人企业云', 'cloud', '["managed"]'::jsonb, 'online')
		ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name
		 WHERE computers.name = 'Cumora Cloud'`, CloudComputerID(companyID), companyID)
	return err
}

func (r *Registry) ListComputers(ctx context.Context, companyID string) ([]Computer, error) {
	rows, err := r.Store.Pool.Query(ctx, `
		SELECT id, company_id, owner_user_id, name, kind, available_engines, status,
		       last_seen_at, paired_at, daemon_version, daemon_supervised
		  FROM computers
		 WHERE company_id = $1 AND revoked_at IS NULL
		 ORDER BY (kind = 'cloud') DESC, created_at ASC`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Computer{}
	for rows.Next() {
		var c Computer
		if err := rows.Scan(&c.ID, &c.CompanyID, &c.OwnerUserID, &c.Name, &c.Kind, &c.AvailableEngines,
			&c.Status, &c.LastSeenAt, &c.PairedAt, &c.DaemonVersion, &c.DaemonSupervised); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *Registry) IssuePairingCode(ctx context.Context, req PairingRequest) (string, error) {
	var token *string
	if err := r.Store.Pool.QueryRow(ctx, `SELECT pair_token FROM companies WHERE id = $1`, req.CompanyID).Scan(&token); err != nil {
		return "", err
	}
	if token != nil && *token != "" {
		return *token, nil
	}
	fresh := randomToken(24)
	if _, err := r.Store.Pool.Exec(ctx,
		`UPDATE companies SET pair_token = $1 WHERE id = $2 AND pair_token IS NULL`, fresh, req.CompanyID); err != nil {
		return "", err
	}
	if err := r.Store.Pool.QueryRow(ctx, `SELECT pair_token FROM companies WHERE id = $1`, req.CompanyID).Scan(&token); err != nil {
		return "", err
	}
	if token == nil || *token == "" {
		return fresh, nil
	}
	return *token, nil
}

func (r *Registry) IssueRepairCode(ctx context.Context, companyID, computerID string) (string, bool, error) {
	var token *string
	err := r.Store.Pool.QueryRow(ctx, `
		SELECT pair_token FROM computers
		 WHERE id = $1 AND company_id = $2 AND kind <> 'cloud' AND revoked_at IS NULL
		 LIMIT 1`, computerID, companyID).Scan(&token)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", false, nil
		}
		return "", false, err
	}
	if token != nil && *token != "" {
		return *token, true, nil
	}
	fresh := randomToken(24)
	if _, err := r.Store.Pool.Exec(ctx,
		`UPDATE computers SET pair_token = $1 WHERE id = $2 AND company_id = $3 AND pair_token IS NULL`,
		fresh, computerID, companyID); err != nil {
		return "", false, err
	}
	if err := r.Store.Pool.QueryRow(ctx,
		`SELECT pair_token FROM computers WHERE id = $1 AND company_id = $2`, computerID, companyID).Scan(&token); err != nil {
		return "", false, err
	}
	if token == nil || *token == "" {
		return fresh, true, nil
	}
	return *token, true, nil
}

func (r *Registry) Pair(ctx context.Context, code, hostName string, engines []string, version string, supervised *bool) (*PairResult, error) {
	filtered := advertisedEngines(engines)
	deviceToken := randomToken(32)
	name := hostName
	if name == "" {
		name = "My computer"
	}
	versionVal := clippedNullable(version, 32)

	var exactID, exactCompanyID string
	err := r.Store.Pool.QueryRow(ctx, `
		SELECT id, company_id FROM computers
		 WHERE pair_token = $1 AND kind <> 'cloud' AND revoked_at IS NULL
		 LIMIT 1`, code).Scan(&exactID, &exactCompanyID)
	if err == nil {
		_, err = r.Store.Pool.Exec(ctx, `
			UPDATE computers
			   SET credential_hash = $1,
			       available_engines = $2::jsonb,
			       name = COALESCE(NULLIF($3, ''), name),
			       daemon_version = COALESCE($5, daemon_version),
			       daemon_supervised = COALESCE($6, daemon_supervised),
			       status = 'online',
			       last_seen_at = NOW(),
			       paired_at = NOW()
			 WHERE id = $4`,
			hashToken(deviceToken), mustJSON(filtered), hostName, exactID, versionVal, supervised)
		if err != nil {
			return nil, err
		}
		r.broadcastStatus(ctx, exactID, exactCompanyID, "online")
		return &PairResult{ComputerID: exactID, CompanyID: exactCompanyID, DeviceToken: deviceToken}, nil
	}
	if err != nil && err != pgx.ErrNoRows {
		return nil, err
	}

	var companyID string
	var ownerUserID *string
	err = r.Store.Pool.QueryRow(ctx,
		`SELECT id, owner_user_id FROM companies WHERE pair_token = $1 LIMIT 1`, code).Scan(&companyID, &ownerUserID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}

	var existingID string
	err = r.Store.Pool.QueryRow(ctx, `
		SELECT id FROM computers
		 WHERE company_id = $1 AND kind <> 'cloud' AND revoked_at IS NULL AND name = $2
		 ORDER BY paired_at DESC NULLS LAST LIMIT 1`, companyID, name).Scan(&existingID)
	if err == nil {
		_, err = r.Store.Pool.Exec(ctx, `
			UPDATE computers
			   SET credential_hash = $1,
			       available_engines = $2::jsonb,
			       daemon_version = COALESCE($4, daemon_version),
			       daemon_supervised = COALESCE($5, daemon_supervised),
			       status = 'online',
			       last_seen_at = NOW(),
			       paired_at = NOW(),
			       revoked_at = NULL
			 WHERE id = $3`,
			hashToken(deviceToken), mustJSON(filtered), existingID, versionVal, supervised)
		if err != nil {
			return nil, err
		}
		r.broadcastStatus(ctx, existingID, companyID, "online")
		return &PairResult{ComputerID: existingID, CompanyID: companyID, DeviceToken: deviceToken}, nil
	}
	if err != nil && err != pgx.ErrNoRows {
		return nil, err
	}

	computerID := "comp-" + randomHex(6)
	_, err = r.Store.Pool.Exec(ctx, `
		INSERT INTO computers
		  (id, company_id, owner_user_id, name, kind, available_engines, status, credential_hash, paired_at, last_seen_at, daemon_version, daemon_supervised)
		VALUES ($1, $2, $3, $4, 'local', $5::jsonb, 'online', $6, NOW(), NOW(), $7, $8)`,
		computerID, companyID, ownerUserID, name, mustJSON(filtered), hashToken(deviceToken), versionVal, supervised)
	if err != nil {
		return nil, err
	}
	r.broadcastStatus(ctx, computerID, companyID, "online")
	return &PairResult{ComputerID: computerID, CompanyID: companyID, DeviceToken: deviceToken}, nil
}

func (r *Registry) ResolveDevice(ctx context.Context, token string) (computerID, companyID string, ok bool, err error) {
	if strings.TrimSpace(token) == "" {
		return "", "", false, nil
	}
	err = r.Store.Pool.QueryRow(ctx, `
		UPDATE computers
		   SET last_seen_at = NOW()
		 WHERE credential_hash = $1 AND revoked_at IS NULL
		 RETURNING id, company_id`, hashToken(token)).Scan(&computerID, &companyID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", "", false, nil
		}
		return "", "", false, err
	}
	return computerID, companyID, true, nil
}

func (r *Registry) ListAgentsForComputer(ctx context.Context, computerID string) ([]ComputerAgent, error) {
	rows, err := r.Store.Pool.Query(ctx, `
		SELECT id, name, role, engine, model, fast_model
		  FROM participants
		 WHERE computer_id = $1 AND kind = 'agent' AND departed_at IS NULL
		 ORDER BY name ASC`, computerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	claudeDefault := trimmedEnv("CGPOOL_DEFAULT_CLAUDE_MODEL")
	codexDefault := trimmedEnv("CGPOOL_DEFAULT_CODEX_MODEL")
	out := []ComputerAgent{}
	for rows.Next() {
		var a ComputerAgent
		if err := rows.Scan(&a.ID, &a.Name, &a.Role, &a.Engine, &a.Model, &a.FastModel); err != nil {
			return nil, err
		}
		if a.Model == nil && a.Engine != nil {
			switch *a.Engine {
			case "claude":
				if claudeDefault != nil {
					a.Model = claudeDefault
				}
			case "codex":
				if codexDefault != nil {
					a.Model = codexDefault
				}
			}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *Registry) Heartbeat(ctx context.Context, computerID string, version string, supervised *bool) error {
	versionVal := clippedNullable(version, 32)
	ct, err := r.Store.Pool.Exec(ctx, `
		UPDATE computers
		   SET last_seen_at = NOW(),
		       daemon_version = COALESCE($2, daemon_version),
		       daemon_supervised = COALESCE($3, daemon_supervised)
		 WHERE id = $1 AND revoked_at IS NULL AND status = 'online'`, computerID, versionVal, supervised)
	if err != nil {
		return err
	}
	if ct.RowsAffected() > 0 {
		return nil
	}
	var companyID string
	if err := r.Store.Pool.QueryRow(ctx, `
		UPDATE computers
		   SET status = 'online',
		       last_seen_at = NOW(),
		       daemon_version = COALESCE($2, daemon_version),
		       daemon_supervised = COALESCE($3, daemon_supervised)
		 WHERE id = $1 AND revoked_at IS NULL
		 RETURNING company_id`, computerID, versionVal, supervised).Scan(&companyID); err != nil {
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	}
	r.broadcastStatus(ctx, computerID, companyID, "online")
	return nil
}

func (r *Registry) AssignAgent(ctx context.Context, companyID, agentID, computerID string, requestedEngine *string) (*AssignResult, bool, error) {
	var kind string
	var available []string
	err := r.Store.Pool.QueryRow(ctx, `
		SELECT kind, available_engines FROM computers
		 WHERE id = $1 AND company_id = $2 AND revoked_at IS NULL LIMIT 1`, computerID, companyID).Scan(&kind, &available)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, false, nil
		}
		return nil, false, err
	}
	engine := "managed"
	if kind != "cloud" {
		pick := ""
		if requestedEngine != nil && pairableEngines[*requestedEngine] {
			for _, v := range available {
				if v == *requestedEngine {
					pick = *requestedEngine
					break
				}
			}
		}
		if pick == "" && len(available) > 0 {
			pick = available[0]
		}
		if pick == "" {
			return nil, false, nil
		}
		engine = pick
	}
	ct, err := r.Store.Pool.Exec(ctx, `
		UPDATE participants SET computer_id = $1, engine = $2
		 WHERE id = $3 AND company_id = $4 AND kind = 'agent'`, computerID, engine, agentID, companyID)
	if err != nil {
		return nil, false, err
	}
	if ct.RowsAffected() == 0 {
		return nil, false, nil
	}
	return &AssignResult{Kind: kind, Engine: engine}, true, nil
}

func (r *Registry) RevokeComputer(ctx context.Context, companyID, computerID string) (bool, error) {
	ct, err := r.Store.Pool.Exec(ctx, `
		UPDATE computers
		   SET revoked_at = NOW(), status = 'offline', credential_hash = NULL
		 WHERE id = $1 AND company_id = $2 AND kind <> 'cloud' AND revoked_at IS NULL`, computerID, companyID)
	if err != nil {
		return false, err
	}
	if ct.RowsAffected() == 0 {
		return false, nil
	}
	r.broadcastStatus(ctx, computerID, companyID, "offline")
	return true, nil
}

func (r *Registry) MintRuntimeToken(ctx context.Context, secret, computerID, agentID string) (string, bool, error) {
	var companyID *string
	err := r.Store.Pool.QueryRow(ctx, `
		SELECT company_id FROM participants
		 WHERE id = $1 AND kind = 'agent' AND computer_id = $2 LIMIT 1`, agentID, computerID).Scan(&companyID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", false, nil
		}
		return "", false, err
	}
	tok, err := runtime.SignAgentToken(secret, agentID, deref(companyID), agentTokenTTL)
	if err != nil {
		return "", false, err
	}
	return tok, true, nil
}

func (r *Registry) broadcastStatus(ctx context.Context, computerID, companyID, status string) {
	if r.Redis == nil {
		return
	}
	body, _ := json.Marshal(map[string]any{
		"type":       "computers.status",
		"computerId": computerID,
		"companyId":  companyID,
		"status":     status,
	})
	_ = r.Redis.Publish(ctx, "cgpool:status", string(body))
}

func advertisedEngines(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if !pairableEngines[v] || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func clippedNullable(s string, limit int) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if len(s) > limit {
		s = s[:limit]
	}
	return s
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	const hex = "0123456789abcdef"
	out := make([]byte, n*2)
	for i, v := range b {
		out[i*2] = hex[v>>4]
		out[i*2+1] = hex[v&0x0f]
	}
	return string(out)
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func trimmedEnv(k string) *string {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return nil
	}
	return &v
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
