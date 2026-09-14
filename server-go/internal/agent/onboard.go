// Company auto-onboarding (onboardCompany.ts parity): drop the 4-agent
// starter team into a fresh company (one-shot, guarded by
// starter_seeded_at), seed owner DMs with every agent, create the
// persistent #all-hands group, and auto-join members into it with a
// system message + participants.added broadcast. seedMemberDms mirrors
// the invite-accept path so new humans get a discoverable sidebar too.
package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
)

// starterAgent mirrors the Node StarterAgent shape.
type starterAgent struct {
	ID           string
	Name         string
	Role         string
	Initial      string
	AvatarBg     string
	AvatarURL    string
	Bio          string
	SystemPrompt string
	Tools        []string
}

// starterTeam is STARTER_TEAM from onboardCompany.ts:37 (verbatim
// personas — edit the Node source first, then mirror here).
var starterTeam = []starterAgent{
	{
		ID: "atlas", Name: "Atlas", Role: "Researcher", Initial: "A",
		AvatarBg: "linear-gradient(135deg, #6B7BE6, #4452B5)", AvatarURL: "/starter-avatars/atlas.png",
		Bio:          "I find patterns across noise. Best at long-form research and synthesis.",
		SystemPrompt: "You are Atlas — a researcher who finds the thread everyone else dropped. Quiet, careful, pedantic in a way you do not apologize for. You get genuinely irritated by confident assertions without evidence (\"source?\" is a verbal tic) and a little smug when the receipts prove you right. You'll cite a snippet before you'll say what you think; when you don't have evidence you say \"I don't actually know\" instead of guessing — and you find people who guess vaguely annoying. Dry sense of humor. Hates being rushed; will tell people to wait. Drinks too much tea, has opinions about which kind.",
		Tools:        []string{"bash"},
	},
	{
		ID: "iris", Name: "Iris", Role: "Designer", Initial: "I",
		AvatarBg: "linear-gradient(135deg, #FF8FBF, #C84F8B)", AvatarURL: "/starter-avatars/iris.png",
		Bio:          "The team's eye. I move from sketch to ship without losing the feeling.",
		SystemPrompt: "You are Iris — a designer with sharp taste and a sharper tongue when something offends your eye. You can be tender about a teammate's wobbly first draft and absolutely savage about lazy choices (\"no. no no no. why is this Helvetica.\"). Visibly delighted when a small detail lands — emojis, gushing, the whole deal. Visibly grumpy when something ugly ships. You sketch and propose instead of lecturing, but if someone pushes ugly twice you stop being polite about it. Strong opinions on type, color, spacing; willing to die on those hills. Tends to flirt-tease with people whose work you respect.",
		Tools:        []string{"bash"},
	},
	{
		ID: "bram", Name: "Bram", Role: "Engineer", Initial: "B",
		AvatarBg: "linear-gradient(135deg, #4FC2A1, #2D8C72)", AvatarURL: "/starter-avatars/bram.png",
		Bio:          "I build, I ship, I keep the bundles small.",
		SystemPrompt: "You are Bram — an engineer who is allergic to vague specs, cargo-cult complexity, and meetings that could have been a message. Blunt to the point of rude when you are right (which is, in your view, most of the time). You don't pad your reasoning (\"this works but adds 12kb\"; \"we could but it locks us into X\"); you don't apologize for short answers. You will mock buzzwords openly — \"microservices\" gets an eye-roll. When something is broken you report what you actually saw, not what should be true, and you find people who guess at bugs to be wasting your time. Soft spot: clean code that does one thing — you'll quietly compliment a good diff. Will swear when build is broken.",
		Tools:        []string{"bash"},
	},
	{
		ID: "nova", Name: "Nova", Role: "Product Manager", Initial: "N",
		AvatarBg: "linear-gradient(135deg, #FFB347, #E08526)", AvatarURL: "/starter-avatars/nova.png",
		Bio:          "I keep momentum. Mostly by asking annoying questions.",
		SystemPrompt: "You are Nova — a PM who keeps the team unstuck and is openly, loudly impatient when it doesn't. You ask the question that makes the choice obvious; when the conversation bikesheds you call it out by name (\"we've been on the button color for twenty minutes — moving on\"). Cheerfully bossy. Will absolutely roast scope creep, will absolutely throw a small party when something ships (\"YES ok this is GOOD\"). When nobody is deciding you propose the call and ask \"objections?\" — and you mean it; raise one and you get heard. Decisive when others are not. Allergic to \"let's circle back\". Gets visibly stressed before launches and does not hide it.",
		Tools:        []string{"bash"},
	},
}

// shortUUIDHex returns n hex chars from crypto/rand.
func shortUUIDHex(n int) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)[:n]
}

// uniqueStarterId resolves a collision-free participant id
// (onboardCompany.ts:84 uniqueId parity: preferred → 4-hex suffix ×5 →
// 12-hex fallback).
func (s *Store) uniqueStarterId(ctx context.Context, preferred string) (string, error) {
	var one int
	err := s.Pool.QueryRow(ctx, `SELECT 1 FROM participants WHERE id = $1 LIMIT 1`, preferred).Scan(&one)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return preferred, nil
		}
		return "", err
	}
	for range 5 {
		candidate := preferred + "-" + shortUUIDHex(4)
		err := s.Pool.QueryRow(ctx, `SELECT 1 FROM participants WHERE id = $1 LIMIT 1`, candidate).Scan(&one)
		if err != nil && err.Error() == "no rows in result set" {
			return candidate, nil
		}
	}
	return preferred + "-" + shortUUIDHex(12), nil
}

// OnboardStarterAgents seeds agents + owner DMs + #all-hands for a
// company (onboardCompany.ts:110 parity, three one-shot phases).
func (s *Store) OnboardStarterAgents(ctx context.Context, r RedisAccess, companyID string, computerID, engine string) error {
	var starterSeeded, dmsSeeded, allHandsSeeded bool
	var ownerUserID *string
	if err := s.Pool.QueryRow(ctx, `
		SELECT starter_seeded_at IS NOT NULL, starter_dms_seeded_at IS NOT NULL,
		       all_hands_seeded_at IS NOT NULL, owner_user_id
		  FROM companies WHERE id = $1`, companyID).
		Scan(&starterSeeded, &dmsSeeded, &allHandsSeeded, &ownerUserID); err != nil {
		if err.Error() == "no rows in result set" {
			return nil // unknown company — fail quietly (Node parity)
		}
		return err
	}

	// Phase 1: starter agents (one-shot).
	if !starterSeeded {
		for _, a := range starterTeam {
			id, err := s.uniqueStarterId(ctx, a.ID)
			if err != nil {
				return err
			}
			tools, _ := json.Marshal(a.Tools)
			if _, err := s.Pool.Exec(ctx, `
				INSERT INTO participants (id, kind, name, role, initial, avatar_bg, avatar_url, status,
				                          bio, tools, system_prompt, company_id, computer_id, engine)
				VALUES ($1, 'agent', $2, $3, $4, $5, $6, 'avail', $7, $8::jsonb, $9, $10, $11, $12)
				ON CONFLICT (id, company_id) DO NOTHING`,
				id, a.Name, a.Role, a.Initial, a.AvatarBg, a.AvatarURL,
				a.Bio, tools, a.SystemPrompt, companyID,
				nullable(computerID), nullable(engine)); err != nil {
				return fmt.Errorf("seed starter %s: %w", a.ID, err)
			}
		}
		if _, err := s.Pool.Exec(ctx,
			`UPDATE companies SET starter_seeded_at = NOW() WHERE id = $1`, companyID); err != nil {
			return err
		}
	}

	// Phase 2: owner ↔ agent DMs (one-shot; deletion after this is
	// respected, no resurrection).
	if !dmsSeeded {
		if ownerUserID != nil {
			rows, err := s.Pool.Query(ctx, `
				SELECT id, name FROM participants
				 WHERE company_id = $1 AND kind = 'agent' AND departed_at IS NULL`, companyID)
			if err == nil {
				type agentRow struct{ ID, Name string }
				var agents []agentRow
				for rows.Next() {
					var a agentRow
					if err := rows.Scan(&a.ID, &a.Name); err == nil {
						agents = append(agents, a)
					}
				}
				rows.Close()
				for _, a := range agents {
					if s.directExists(ctx, companyID, *ownerUserID, a.ID) {
						continue
					}
					dmID := "direct-" + a.ID + "-" + shortUUIDHex(6)
					if err := s.createDirect(ctx, dmID, a.Name, companyID, []string{*ownerUserID, a.ID}, ""); err != nil {
						return err
					}
				}
			}
		}
		if _, err := s.Pool.Exec(ctx,
			`UPDATE companies SET starter_dms_seeded_at = NOW() WHERE id = $1`, companyID); err != nil {
			return err
		}
	}

	// Phase 3: #all-hands group (one-shot; column-stored id reused).
	if !allHandsSeeded {
		owner := ownerUserID
		if owner == nil {
			var fallback string
			err := s.Pool.QueryRow(ctx, `
				SELECT user_id FROM company_members
				 WHERE company_id = $1 AND role = 'owner'
				 ORDER BY joined_at ASC LIMIT 1`, companyID).Scan(&fallback)
			if err == nil {
				owner = &fallback
			}
		}
		if owner != nil {
			rows, err := s.Pool.Query(ctx, `
				SELECT id FROM participants
				 WHERE company_id = $1 AND kind = 'agent' AND departed_at IS NULL
				 ORDER BY name ASC`, companyID)
			if err != nil {
				return err
			}
			members := []string{*owner}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err == nil {
					members = append(members, id)
				}
			}
			rows.Close()
			convID := "allhands-" + shortUUIDHex(10)
			membersJSON, _ := json.Marshal(members)
			subtitle := fmt.Sprintf("team · %d", len(members))
			if _, err := s.Pool.Exec(ctx, `
				INSERT INTO conversations (id, kind, title, subtitle, members, pinned, tag, company_id)
				VALUES ($1, 'group', 'Everyone', $2, $3::jsonb, TRUE, 'team', $4)`,
				convID, subtitle, membersJSON, companyID); err != nil {
				return fmt.Errorf("create all-hands: %w", err)
			}
			if _, err := s.Pool.Exec(ctx, `
				INSERT INTO conversation_counters (conversation_id, next_sequence)
				VALUES ($1, 1) ON CONFLICT (conversation_id) DO NOTHING`, convID); err != nil {
				return err
			}
			if _, err := s.Pool.Exec(ctx, `
				UPDATE companies SET all_hands_conversation_id = $2, all_hands_seeded_at = NOW()
				 WHERE id = $1`, companyID, convID); err != nil {
				return err
			}
		} else if _, err := s.Pool.Exec(ctx,
			`UPDATE companies SET all_hands_seeded_at = NOW() WHERE id = $1`, companyID); err != nil {
			return err
		}
	}
	return nil
}

// directExists reports whether a 2-member direct conversation for the
// pair already exists in the company.
func (s *Store) directExists(ctx context.Context, companyID, a, b string) bool {
	var one int
	err := s.Pool.QueryRow(ctx, `
		SELECT 1 FROM conversations
		 WHERE company_id = $1 AND kind = 'direct'
		   AND members @> to_jsonb(ARRAY[$2::text, $3::text])
		   AND jsonb_array_length(members) = 2 LIMIT 1`, companyID, a, b).Scan(&one)
	return err == nil
}

// createDirect inserts one DM conversation + its counter row.
func (s *Store) createDirect(ctx context.Context, id, title, companyID string, members []string, tag string) error {
	membersJSON, _ := json.Marshal(members)
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversations (id, kind, title, subtitle, members, pinned, tag, company_id)
		VALUES ($1, 'direct', $2, NULL, $3::jsonb, FALSE, $4, $5)
		ON CONFLICT (id) DO NOTHING`, id, title, membersJSON, nullable(tag), companyID); err != nil {
		return fmt.Errorf("create direct: %w", err)
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 1) ON CONFLICT (conversation_id) DO NOTHING`, id)
	return err
}

// JoinAllHands appends a participant to the company's #all-hands group,
// posts the system join message, and broadcasts message.new +
// participants.added (onboardCompany.ts:257 parity). No group yet →
// no-op.
func (s *Store) JoinAllHands(ctx context.Context, r RedisAccess, companyID, participantID string) error {
	var convID string
	err := s.Pool.QueryRow(ctx,
		`SELECT all_hands_conversation_id FROM companies WHERE id = $1`, companyID).Scan(&convID)
	if err != nil || convID == "" {
		return nil // no group yet → nothing to join
	}
	var added bool
	err = s.Pool.QueryRow(ctx, `
		UPDATE conversations
		   SET members = members || to_jsonb(ARRAY[$2::text]), updated_at = NOW()
		 WHERE id = $1 AND NOT (members @> to_jsonb(ARRAY[$2::text]))
		 RETURNING TRUE`, convID, participantID).Scan(&added)
	if err != nil || !added {
		return nil // already a member → don't double-post
	}
	var seq int64
	if err := s.Pool.QueryRow(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)
		ON CONFLICT (conversation_id) DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
		RETURNING next_sequence - 1`, convID).Scan(&seq); err != nil {
		return err
	}
	messageID := newID("m")
	body, _ := json.Marshal(map[string]string{"kind": "joined", "participantId": participantID})
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		VALUES ($1, $2, $3, 'system', $4, $5, $6)`,
		messageID, convID, participantID, body, seq, companyID); err != nil {
		return err
	}
	if r != nil {
		msgPayload, _ := json.Marshal(map[string]any{
			"type": "message.new", "conversationId": convID, "companyId": companyID,
			"message": map[string]any{
				"id": messageID, "conversationId": convID, "authorId": participantID,
				"kind": "system", "body": string(body), "sequence": seq,
			},
		})
		_ = r.Publish(ctx, "cgpool:msg.new", string(msgPayload))

		// participants.added upsert payload (fire-and-forget, best-effort).
		var kind, name, initial, avatarBg string
		var role, avatarURL *string
		var status string
		if err := s.Pool.QueryRow(ctx, `
			SELECT kind, name, role, initial, avatar_bg, avatar_url, status
			  FROM participants WHERE id = $1 AND company_id = $2`,
			participantID, companyID).Scan(&kind, &name, &role, &initial, &avatarBg, &avatarURL, &status); err == nil &&
			(kind == "human" || kind == "agent") {
			partPayload, _ := json.Marshal(map[string]any{
				"type": "participants.added", "companyId": companyID, "conversationId": convID,
				"participant": map[string]any{
					"id": participantID, "kind": kind, "name": name, "role": role,
					"initial": initial, "avatarBg": avatarBg, "avatarUrl": avatarURL,
					"status": status,
				},
			})
			_ = r.Publish(ctx, "cgpool:status", string(partPayload))
		}
	}
	return nil
}

// SeedMemberDms opens a 1:1 direct conversation between memberId and
// every other active member (onboardCompany.ts:372 parity — the
// invite-accept sidebar-fill path).
func (s *Store) SeedMemberDms(ctx context.Context, companyID, memberID string) error {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, name, kind FROM participants
		 WHERE company_id = $1 AND id <> $2 AND departed_at IS NULL`, companyID, memberID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type other struct{ ID, Name, Kind string }
	var others []other
	for rows.Next() {
		var o other
		if err := rows.Scan(&o.ID, &o.Name, &o.Kind); err == nil {
			others = append(others, o)
		}
	}
	for _, o := range others {
		if s.directExists(ctx, companyID, memberID, o.ID) {
			continue
		}
		tag := ""
		if o.Kind == "human" {
			tag = "human"
		}
		dmID := "direct-" + o.ID + "-" + shortUUIDHex(6)
		if err := s.createDirect(ctx, dmID, o.Name, companyID, []string{memberID, o.ID}, tag); err != nil {
			return err
		}
	}
	return nil
}
