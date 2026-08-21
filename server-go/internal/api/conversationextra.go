// Conversation mutation surfaces (router.ts parity): rename/title, direct
// find-or-create, pin, per-user mute, group member add, and leave.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/jackc/pgx/v5/pgxpool"
)

func (s *ConversationStore) Rename(ctx context.Context, redis agent.RedisAccess, companyID, userID, convoID, title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", fmt.Errorf("title required")
	}
	if len(title) > 80 {
		title = title[:80]
	}
	var kind string
	var members []string
	if err := s.Pool.QueryRow(ctx, `SELECT kind,members FROM conversations WHERE id=$1 AND company_id=$2`, convoID, companyID).Scan(&kind, &members); err != nil {
		return "", fmt.Errorf("not found")
	}
	if kind != "group" {
		return "", fmt.Errorf("only group chats can be renamed")
	}
	if !contains(members, userID) {
		return "", fmt.Errorf("only members can rename the group")
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE conversations SET title=$1,updated_at=NOW() WHERE id=$2 AND company_id=$3`, title, convoID, companyID); err != nil {
		return "", err
	}
	publishConversation(redis, ctx, companyID, convoID, map[string]any{"title": title})
	return title, nil
}

func (s *ConversationStore) Direct(ctx context.Context, companyID, userID, otherID string) (id string, created bool, err error) {
	otherID = strings.TrimSpace(otherID)
	if otherID == "" {
		return "", false, fmt.Errorf("otherId required")
	}
	if otherID == userID {
		return "", false, fmt.Errorf("cannot DM yourself")
	}
	var kind string
	if err = s.Pool.QueryRow(ctx, `SELECT kind FROM participants WHERE id=$1 AND company_id=$2`, otherID, companyID).Scan(&kind); err != nil {
		return "", false, fmt.Errorf("unknown participant")
	}
	err = s.Pool.QueryRow(ctx, `SELECT id FROM conversations WHERE kind='direct' AND company_id=$3 AND members @> to_jsonb(ARRAY[$1::text]) AND members @> to_jsonb(ARRAY[$2::text]) AND jsonb_array_length(members)=2 ORDER BY updated_at DESC LIMIT 1`, userID, otherID, companyID).Scan(&id)
	if err == nil {
		return id, false, nil
	}
	id = fmt.Sprintf("direct-%s-%x", otherID, time.Now().UnixNano()%0xffffff)
	var name string
	_ = s.Pool.QueryRow(ctx, `SELECT name FROM participants WHERE id=$1 AND company_id=$2`, otherID, companyID).Scan(&name)
	if name == "" {
		name = otherID
	}
	tag := any(nil)
	if kind == "human" {
		tag = "human"
	}
	members, _ := json.Marshal([]string{userID, otherID})
	if _, err = s.Pool.Exec(ctx, `INSERT INTO conversations(id,kind,title,subtitle,members,pinned,tag,company_id) VALUES($1,'direct',$2,NULL,$3::jsonb,FALSE,$4,$5)`, id, name, string(members), tag, companyID); err != nil {
		return "", false, err
	}
	if _, err = s.Pool.Exec(ctx, `INSERT INTO conversation_counters(conversation_id,next_sequence) VALUES($1,1)`, id); err != nil {
		return "", false, err
	}
	return id, true, nil
}

func (s *ConversationStore) Pin(ctx context.Context, companyID, userID, convoID string, pinned *bool) (bool, error) {
	var members []string
	var current bool
	if err := s.Pool.QueryRow(ctx, `SELECT members,pinned FROM conversations WHERE id=$1 AND company_id=$2`, convoID, companyID).Scan(&members, &current); err != nil {
		return false, fmt.Errorf("not found")
	}
	if !contains(members, userID) {
		return false, fmt.Errorf("not found")
	}
	next := !current
	if pinned != nil {
		next = *pinned
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE conversations SET pinned=$1,updated_at=NOW() WHERE id=$2 AND company_id=$3`, next, convoID, companyID); err != nil {
		return false, err
	}
	return next, nil
}

func (s *ConversationStore) Mute(ctx context.Context, companyID, userID, convoID string, mute bool, until *time.Time) (*time.Time, error) {
	var members []string
	if err := s.Pool.QueryRow(ctx, `SELECT members FROM conversations WHERE id=$1 AND company_id=$2`, convoID, companyID).Scan(&members); err != nil {
		return nil, fmt.Errorf("not found")
	}
	if !contains(members, userID) {
		return nil, fmt.Errorf("not a member")
	}
	if !mute {
		_, err := s.Pool.Exec(ctx, `DELETE FROM conversation_mutes WHERE user_id=$1 AND conversation_id=$2`, userID, convoID)
		return nil, err
	}
	if until != nil && !until.After(time.Now()) {
		return nil, fmt.Errorf("until must be in the future")
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO conversation_mutes(user_id,conversation_id,muted_at,muted_until) VALUES($1,$2,NOW(),$3) ON CONFLICT(user_id,conversation_id) DO UPDATE SET muted_at=NOW(),muted_until=EXCLUDED.muted_until`, userID, convoID, until)
	return until, err
}

func (s *ConversationStore) AddMember(ctx context.Context, companyID, userID, convoID, newMember string) ([]string, bool, error) {
	var kind string
	var members []string
	if err := s.Pool.QueryRow(ctx, `SELECT kind,members FROM conversations WHERE id=$1 AND company_id=$2`, convoID, companyID).Scan(&kind, &members); err != nil {
		return nil, false, fmt.Errorf("not found")
	}
	if kind != "group" {
		return nil, false, fmt.Errorf("cannot add to a %s conversation", kind)
	}
	if !contains(members, userID) {
		return nil, false, fmt.Errorf("only members can add others")
	}
	if contains(members, newMember) {
		return members, true, nil
	}
	var one int
	if err := s.Pool.QueryRow(ctx, `SELECT 1 FROM participants WHERE id=$1 AND company_id=$2`, newMember, companyID).Scan(&one); err != nil {
		return nil, false, fmt.Errorf("unknown participant: %s", newMember)
	}
	members = append(members, newMember)
	b, _ := json.Marshal(members)
	// System message BEFORE the members update so the departing/added
	// member is still in the array when CH_MESSAGE_NEW fans out
	// (membership.ts parity).
	postMembershipSystemMsg(ctx, s.Pool, companyID, convoID, userID,
		fmt.Sprintf("%s added %s to the conversation", userID, newMember))
	if _, err := s.Pool.Exec(ctx, `UPDATE conversations SET members=$1::jsonb,updated_at=NOW() WHERE id=$2 AND company_id=$3`, string(b), convoID, companyID); err != nil {
		return nil, false, err
	}
	return members, false, nil
}

// postMembershipSystemMsg drops a kind='system' row into the convo and
// publishes message.new so the scheduler wakes members at message-creation
// time (agents/membership.ts parity).
func postMembershipSystemMsg(ctx context.Context, pool *pgxpool.Pool, companyID, convoID, authorID, text string) {
	var seq int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)
		ON CONFLICT (conversation_id) DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
		RETURNING next_sequence - 1`, convoID).Scan(&seq); err != nil {
		return
	}
	msgID := "m-" + shortAPIID()
	if _, err := pool.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		VALUES ($1,$2,$3,'system',$4,$5,$6)`,
		msgID, convoID, authorID, text, seq, companyID); err != nil {
		return
	}
	if membershipPublisher != nil {
		membershipPublisher(ctx, companyID, convoID, msgID, authorID, text, seq)
	}
}

// shortAPIID / publishRaw are tiny local helpers (avoid import cycles).
func shortAPIID() string {
	const hexdigits = "0123456789abcdef"
	b := make([]byte, 12)
	now := time.Now().UnixNano()
	for i := range b {
		b[i] = hexdigits[(now>>uint(i%13))&0xf]
	}
	return string(b)
}

func (s *ConversationStore) Leave(ctx context.Context, companyID, userID, convoID string) ([]string, error) {
	var kind string
	var members []string
	if err := s.Pool.QueryRow(ctx, `SELECT kind,members FROM conversations WHERE id=$1 AND company_id=$2`, convoID, companyID).Scan(&kind, &members); err != nil {
		return nil, fmt.Errorf("not found")
	}
	if kind == "direct" {
		return nil, fmt.Errorf("cannot leave a direct conversation")
	}
	if !contains(members, userID) {
		return nil, fmt.Errorf("not a member")
	}
	next := []string{}
	for _, m := range members {
		if m != userID {
			next = append(next, m)
		}
	}
	b, _ := json.Marshal(next)
	// System audit row posted BEFORE the members update so the leaver is
	// still in the array for the CH_MESSAGE_NEW fan-out.
	postMembershipSystemMsg(ctx, s.Pool, companyID, convoID, userID,
		fmt.Sprintf("%s left the conversation", userID))
	if _, err := s.Pool.Exec(ctx, `UPDATE conversations SET members=$1::jsonb,updated_at=NOW() WHERE id=$2 AND company_id=$3`, string(b), convoID, companyID); err != nil {
		return nil, err
	}
	return next, nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
func publishConversation(r agent.RedisAccess, ctx context.Context, companyID, convoID string, patch map[string]any) {
	if r == nil {
		return
	}
	b, _ := json.Marshal(map[string]any{"type": "conversation.updated", "conversationId": convoID, "companyId": companyID, "patch": patch})
	_ = r.Publish(ctx, "cumora:convo.updated", string(b))
}

// SetProject attaches (projectID != nil) or detaches (nil) a
// conversation to a project. Member-only; publishes convo.updated
// (router.ts POST /conversations/:id/project parity).
func (s *ConversationStore) SetProject(ctx context.Context, redis agent.RedisAccess, companyID, userID, convoID string, projectID *string) (*string, error) {
	var members []string
	if err := s.Pool.QueryRow(ctx,
		`SELECT members FROM conversations WHERE id=$1 AND company_id=$2 LIMIT 1`, convoID, companyID).Scan(&members); err != nil {
		return nil, fmt.Errorf("not found")
	}
	if !contains(members, userID) {
		return nil, fmt.Errorf("only members can change the project")
	}
	if projectID != nil && *projectID != "" {
		var ok bool
		if err := s.Pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM projects WHERE id=$1 AND company_id=$2)`,
			*projectID, companyID).Scan(&ok); err != nil || !ok {
			return nil, fmt.Errorf("unknown project %s", *projectID)
		}
	}
	tag, err := s.Pool.Exec(ctx,
		`UPDATE conversations SET project_id=$3, updated_at=NOW() WHERE id=$1 AND company_id=$2`,
		convoID, companyID, projectID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, fmt.Errorf("not found")
	}
	publishConversation(redis, ctx, companyID, convoID, map[string]any{"projectId": projectID})
	return projectID, nil
}


// membershipPublisher is wired by the API server at boot so
// postMembershipSystemMsg can fan out message.new without dragging the
// Redis dependency into every store method.
var membershipPublisher func(ctx context.Context, companyID, convoID, messageID, authorID, body string, seq int64)

// SetMembershipPublisher wires the message.new fan-out used by
// postMembershipSystemMsg (called once at server boot).
func SetMembershipPublisher(fn func(ctx context.Context, companyID, convoID, messageID, authorID, body string, seq int64)) {
	membershipPublisher = fn
}
