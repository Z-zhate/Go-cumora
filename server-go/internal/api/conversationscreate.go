// Conversation create + topic REST surface (router.ts parity):
//   POST /conversations          — create a group (members validated in
//                                  tenant, caller always included, ≥2)
//   POST /conversations/:id/topic — set/clear topic (any member)
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// CreatedConversation echoes id/members/projectId.
type CreatedConversation struct {
	ID        string   `json:"id"`
	Members   []string `json:"members"`
	ProjectID *string  `json:"projectId"`
}

// Create makes a group conversation. Title ≤80; every member must exist
// in the tenant; an optional projectId must be in-tenant.
func (s *ConversationStore) Create(ctx context.Context, companyID, userID, title, topic string, projectID *string, rawMembers []string) (*CreatedConversation, error) {
	title = strings.TrimSpace(title)
	if len(title) > 80 {
		title = title[:80]
	}
	if title == "" {
		return nil, fmt.Errorf("title required")
	}
	var topicPtr *string
	if t := strings.TrimSpace(topic); t != "" {
		if len(t) > 200 {
			t = t[:200]
		}
		topicPtr = &t
	}
	// Dedupe members, always include the caller, drop blanks.
	seen := map[string]bool{}
	members := []string{}
	for _, m := range rawMembers {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		members = append(members, m)
	}
	if !seen[userID] {
		seen[userID] = true
		members = append(members, userID)
	}
	if len(members) < 2 {
		return nil, fmt.Errorf("pick at least one teammate")
	}
	// Every member must be a participant in this tenant.
	rows, err := s.Pool.Query(ctx,
		`SELECT id FROM participants WHERE id = ANY($1::text[]) AND company_id = $2`,
		members, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	valid := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		valid[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var missing []string
	for _, m := range members {
		if !valid[m] {
			missing = append(missing, m)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("unknown participant(s): %s", strings.Join(missing, ", "))
	}
	if projectID != nil && *projectID != "" {
		var one int
		if err := s.Pool.QueryRow(ctx,
			`SELECT 1 FROM projects WHERE id = $1 AND company_id = $2 LIMIT 1`,
			*projectID, companyID).Scan(&one); err != nil {
			return nil, fmt.Errorf("unknown project")
		}
	}
	id := fmt.Sprintf("g-%x", time.Now().UnixNano()%0xffffffff)
	membersJSON, _ := json.Marshal(members)
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversations (id, kind, title, topic, members, pinned, tag, pulled_by, company_id, project_id)
		VALUES ($1, 'group', $2, $3, $4::jsonb, FALSE, NULL, NULL, $5, $6)`,
		id, title, topicPtr, string(membersJSON), companyID, projectID); err != nil {
		return nil, err
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 1)`, id); err != nil {
		return nil, err
	}
	return &CreatedConversation{ID: id, Members: members, ProjectID: projectID}, nil
}

// SetTopic updates (or clears) the topic — any member; publishes
// CH_CONVO_UPDATED conversation.updated.
func (s *ConversationStore) SetTopic(ctx context.Context, redis agent.RedisAccess, companyID, userID, convoID, topic string) (*string, error) {
	var members []string
	if err := s.Pool.QueryRow(ctx,
		`SELECT members FROM conversations WHERE id = $1 AND company_id = $2`,
		convoID, companyID).Scan(&members); err != nil {
		return nil, fmt.Errorf("not found")
	}
	inMembers := false
	for _, m := range members {
		if m == userID {
			inMembers = true
			break
		}
	}
	if !inMembers {
		return nil, fmt.Errorf("only members can change the topic")
	}
	var topicPtr *string
	if t := strings.TrimSpace(topic); t != "" {
		if len(t) > 200 {
			t = t[:200]
		}
		topicPtr = &t
	}
	if _, err := s.Pool.Exec(ctx,
		`UPDATE conversations SET topic = $2, updated_at = NOW() WHERE id = $1 AND company_id = $3`,
		convoID, topicPtr, companyID); err != nil {
		return nil, err
	}
	if redis != nil {
		payload, _ := json.Marshal(map[string]any{
			"type": "conversation.updated", "conversationId": convoID,
			"companyId": companyID, "patch": map[string]any{"topic": topicPtr},
		})
		_ = redis.Publish(ctx, "cumora:convo.updated", string(payload))
	}
	return topicPtr, nil
}
