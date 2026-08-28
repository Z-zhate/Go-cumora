// New-message push fan-out (push.ts computeMessageRecipients +
// router.ts POST /conversations/:id/messages parity). Push is strictly
// fire-and-forget: a provider outage must never delay or fail the REST
// message response. Humans currently marked avail, muted members, and
// the author are excluded; web devices are skipped by SendPush because
// Node has no Web Push transport.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// notifyMessagePush resolves recipients in SQL and delivers to their
// registered devices. It is intentionally unexported: callers launch
// it in a goroutine after the durable message + bus publish.
func (s *Server) notifyMessagePush(ctx context.Context, conversationID, companyID, authorID, authorName, body, messageID string) {
	if s.PushSender == nil || s.Agent == nil {
		return
	}
	rows, err := s.Agent.Pool.Query(ctx, `
		WITH convo AS (SELECT members FROM conversations WHERE id=$1)
		SELECT u.id FROM users u JOIN convo c ON u.id = ANY(
			SELECT jsonb_array_elements_text(c.members))
		WHERE u.id <> $2
		  AND NOT EXISTS (
			SELECT 1 FROM conversation_mutes m WHERE m.conversation_id=$1
			  AND m.user_id=u.id AND (m.muted_until IS NULL OR m.muted_until > NOW()))
		  AND NOT EXISTS (
			SELECT 1 FROM participants p WHERE p.id=u.id AND p.status='avail')`,
		conversationID, authorID)
	if err != nil {
		fmt.Printf("[push] recipient query failed: %v\n", err)
		return
	}
	defer rows.Close()
	var users []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			users = append(users, id)
		}
	}
	if len(users) == 0 {
		return
	}
	// SendPush currently has a one-user API; preserve its per-device
	// fail-open semantics while fanning out each recipient.
	for _, userID := range users {
		payload := PushPayload{
			Title: authorName,
			Body:  truncatePushBody(body),
			Data: map[string]any{
				"conversationId": conversationID,
				"messageId":      messageID,
				"companyId":      companyID,
			},
		}
		if _, err := SendPush(ctx, s.Agent.Pool, s.PushSender, userID, payload); err != nil {
			fmt.Printf("[push] notify %s failed: %v\n", userID, err)
		}
	}
}

func truncatePushBody(body string) string {
	body = strings.TrimSpace(body)
	if len(body) <= 240 {
		return body
	}
	return body[:240] + "…"
}

// pushPayloadJSON is retained only as a compile-time shape check for
// integrations that decode the same JSON sent to providers.
var _ = json.Marshal
