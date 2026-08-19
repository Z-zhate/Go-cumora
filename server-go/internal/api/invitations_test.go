package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInvitationPreviewAndAccept(t *testing.T) {
	pool, _, ctx := testStack(t)
	ownerID, companyID, _, _ := seedRestFixture(t, pool, ctx)
	joinerID := "joiner-" + companyID
	joinerToken := "joiner-token-" + companyID
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,email,display_name) VALUES ($1,$2,'Joiner')`, joinerID, joinerID+"@poc.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sessions (token_hash,user_id,expires_at,last_used_at) VALUES ($1,$2,NOW()+INTERVAL '7 days',NOW())`, HashToken(joinerToken), joinerID); err != nil {
		t.Fatal(err)
	}
	rawToken := "invite-" + companyID
	if _, err := pool.Exec(ctx, `INSERT INTO company_invitations (token_hash,company_id,invited_by,email,role,note,expires_at) VALUES ($1,$2,$3,$4,'member','welcome',NOW()+INTERVAL '7 days')`, hashInvitationToken(rawToken), companyID, ownerID, joinerID+"@poc.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM company_invitations WHERE token_hash=$1`, hashInvitationToken(rawToken))
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id=$1 AND company_id=$2`, joinerID, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM company_members WHERE user_id=$1 AND company_id=$2`, joinerID, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, joinerID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, joinerID)
	})

	srv := &Server{Auth: &Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/invitations/" + rawToken)
	if err != nil {
		t.Fatal(err)
	}
	var preview map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&preview)
	resp.Body.Close()
	if resp.StatusCode != 200 || preview["status"] != "valid" {
		t.Fatalf("preview: %d %#v", resp.StatusCode, preview)
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/invitations/"+rawToken+"/accept", nil)
	req.Header.Set("Authorization", "Bearer "+joinerToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var accepted map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&accepted)
	resp.Body.Close()
	if resp.StatusCode != 200 || accepted["alreadyMember"] != false {
		t.Fatalf("accept: %d %#v", resp.StatusCode, accepted)
	}
	var role string
	if err := pool.QueryRow(ctx, `SELECT role FROM company_members WHERE company_id=$1 AND user_id=$2`, companyID, joinerID).Scan(&role); err != nil || role != "member" {
		t.Fatalf("membership role: %q %v", role, err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT use_count FROM company_invitations WHERE token_hash=$1`, hashInvitationToken(rawToken)).Scan(&count); err != nil || count != 1 {
		t.Fatalf("use count: %d %v", count, err)
	}

	// Single-use token is now consumed; accept must return the stable 410 path.
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/invitations/"+rawToken+"/accept", nil)
	req.Header.Set("Authorization", "Bearer "+joinerToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 410 {
		t.Fatalf("consumed accept: %d", resp.StatusCode)
	}

	_ = ownerID
}
