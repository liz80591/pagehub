package service

import (
	"testing"
	"time"

	"pagehub/internal/auth"
	"pagehub/internal/domain"
)

func init() { auth.Cost = 4 }

func TestBootstrapAndLogin(t *testing.T) {
	e := newEnv(t)
	acc, err := e.svc.BootstrapAdmin(ctx, "Boss", "老闆", "s3cret-pass")
	if err != nil || acc.Username != "boss" || acc.Role != domain.RoleAdmin || acc.MustChange {
		t.Fatalf("%+v %v", acc, err)
	}
	_, err = e.svc.BootstrapAdmin(ctx, "boss", "x", "s3cret-pass")
	wantCode(t, err, domain.CodeInvalidRequest)
	if _, err := e.svc.Login(ctx, "BOSS", "s3cret-pass"); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Login(ctx, "boss", "wrong")
	wantCode(t, err, domain.CodeUnauthorized)
	_, err = e.svc.Login(ctx, "nobody", "wrong")
	wantCode(t, err, domain.CodeUnauthorized)
	// 5 failures lock the account for 5 minutes, even with the right password.
	for i := 0; i < 4; i++ {
		e.svc.Login(ctx, "boss", "wrong")
	}
	_, err = e.svc.Login(ctx, "boss", "s3cret-pass")
	wantCode(t, err, domain.CodeRateLimited)
	e.now = e.now.Add(6 * time.Minute)
	if _, err := e.svc.Login(ctx, "boss", "s3cret-pass"); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action='login_fail'`); n < 6 {
		t.Fatalf("login_fail audits = %d", n)
	}
	names, _ := e.svc.AdminNames(ctx)
	if len(names) != 2 { // fixture admin + boss
		t.Fatalf("admin names = %v", names)
	}
}

func TestAccountLifecycle(t *testing.T) {
	e := newEnv(t)
	acc, pw, err := e.svc.CreateUser(ctx, e.admin, "mei", "小美", domain.RoleUser)
	if err != nil || !acc.MustChange || auth.ValidatePassword(pw) != nil {
		t.Fatalf("%+v %q %v", acc, pw, err)
	}
	_, _, err = e.svc.CreateUser(ctx, e.wang, "x", "x", domain.RoleUser)
	wantCode(t, err, domain.CodeForbidden)
	for _, bad := range [][2]string{{"Bad Name", "n"}, {"ok", ""}, {"mei", "dup"}} {
		_, _, err = e.svc.CreateUser(ctx, e.admin, bad[0], bad[1], domain.RoleUser)
		wantCode(t, err, domain.CodeInvalidRequest)
	}
	mei := domain.Actor{UserID: acc.ID, Role: domain.RoleUser, Source: domain.SourceWeb}
	got, err := e.svc.Login(ctx, "mei", pw)
	if err != nil || !got.MustChange {
		t.Fatal(err)
	}
	// Must change password before anything else.
	_, err = e.svc.CheckPath(ctx, mei, "x")
	wantCode(t, err, domain.CodeForbidden)
	_, _, err = e.svc.CreateToken(ctx, mei, "laptop")
	wantCode(t, err, domain.CodeForbidden)
	wantCode(t, e.svc.ChangePassword(ctx, mei, "", pw), domain.CodeInvalidRequest) // same as one-time password
	wantCode(t, e.svc.ChangePassword(ctx, mei, pw, "short"), domain.CodeInvalidRequest)
	tok1, _, _ := e.svc.CreateSession(ctx, acc.ID)
	if err := e.svc.ChangePassword(ctx, mei, pw, "new-password-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := e.svc.SessionUser(ctx, tok1); ok {
		t.Fatal("old session survived password change")
	}
	if _, err := e.svc.CheckPath(ctx, mei, "x"); err != nil {
		t.Fatal(err)
	}
	// A voluntary change needs the current password.
	wantCode(t, e.svc.ChangePassword(ctx, mei, "wrong-old", "new-password-9"), domain.CodeInvalidRequest)

	// Tokens.
	plain, info, err := e.svc.CreateToken(ctx, mei, "我的 MacBook")
	if err != nil || info.Name != "我的 MacBook" {
		t.Fatal(err)
	}
	a, _, err := e.svc.AuthenticateToken(ctx, plain)
	if err != nil || a.UserID != acc.ID || a.Source != domain.SourceAPI {
		t.Fatalf("%+v %v", a, err)
	}
	_, _, err = e.svc.AuthenticateToken(ctx, plain+"x")
	wantCode(t, err, domain.CodeUnauthorized)

	// Reset revokes sessions and tokens and forces a change.
	sess, _, _ := e.svc.CreateSession(ctx, acc.ID)
	pw2, err := e.svc.ResetPassword(ctx, e.admin, acc.ID)
	if err != nil || pw2 == "" {
		t.Fatal(err)
	}
	if _, _, ok, _ := e.svc.SessionUser(ctx, sess); ok {
		t.Fatal("session survived reset")
	}
	_, _, err = e.svc.AuthenticateToken(ctx, plain)
	wantCode(t, err, domain.CodeUnauthorized)

	// Disable revokes, and re-enable does not restore credentials.
	if err := e.svc.ChangePassword(ctx, mei, "", "new-password-2"); err != nil { // forced: no old password
		t.Fatal(err)
	}
	plain2, _, _ := e.svc.CreateToken(ctx, mei, "t2")
	sess2, _, _ := e.svc.CreateSession(ctx, acc.ID)
	if err := e.svc.SetDisabled(ctx, e.admin, acc.ID, true); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Login(ctx, "mei", "new-password-2")
	wantCode(t, err, domain.CodeUnauthorized)
	if err := e.svc.SetDisabled(ctx, e.admin, acc.ID, false); err != nil {
		t.Fatal(err)
	}
	_, _, err = e.svc.AuthenticateToken(ctx, plain2)
	wantCode(t, err, domain.CodeUnauthorized)
	if _, _, ok, _ := e.svc.SessionUser(ctx, sess2); ok {
		t.Fatal("session restored by enable")
	}
}

func TestAdminSafeguards(t *testing.T) {
	e := newEnv(t)
	wantCode(t, e.svc.SetDisabled(ctx, e.admin, e.admin.UserID, true), domain.CodeInvalidRequest) // self
	other, _, _ := e.svc.CreateUser(ctx, e.admin, "adm2", "Admin 2", domain.RoleAdmin)
	e.db.Exec(`UPDATE users SET must_change_password = 0 WHERE id = ?`, other.ID)
	adm2 := domain.Actor{UserID: other.ID, Role: domain.RoleAdmin, Source: domain.SourceWeb}
	if err := e.svc.SetDisabled(ctx, adm2, e.admin.UserID, true); err != nil {
		t.Fatal(err)
	}
	// adm2 is now the last active admin; nobody may disable them (self check aside).
	wantCode(t, e.svc.SetDisabled(ctx, adm2, adm2.UserID, true), domain.CodeInvalidRequest)
	wantCode(t, e.svc.SetDisabled(ctx, e.wang, e.lee.UserID, true), domain.CodeForbidden)
}

func TestSessionsSlideAndExpire(t *testing.T) {
	e := newEnv(t)
	tok, csrf, err := e.svc.CreateSession(ctx, e.wang.UserID)
	if err != nil || csrf == "" {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM sessions WHERE token_hash = ?`, tok) != 0 {
		t.Fatal("session stored in plaintext")
	}
	e.now = e.now.Add(6 * 24 * time.Hour)
	s, acc, ok, err := e.svc.SessionUser(ctx, tok)
	if !ok || err != nil || acc.ID != e.wang.UserID || s.CSRF != csrf {
		t.Fatal("session lost before expiry")
	}
	e.now = e.now.Add(6 * 24 * time.Hour) // slid at day 6, so still valid at day 12
	if _, _, ok, _ := e.svc.SessionUser(ctx, tok); !ok {
		t.Fatal("sliding renewal failed")
	}
	e.now = e.now.Add(8 * 24 * time.Hour)
	if _, _, ok, _ := e.svc.SessionUser(ctx, tok); ok {
		t.Fatal("expired session accepted")
	}
	tok2, _, _ := e.svc.CreateSession(ctx, e.wang.UserID)
	e.svc.DeleteSession(ctx, tok2)
	if _, _, ok, _ := e.svc.SessionUser(ctx, tok2); ok {
		t.Fatal("deleted session accepted")
	}
}

func TestTokenListAndRevoke(t *testing.T) {
	e := newEnv(t)
	plain, info, _ := e.svc.CreateToken(ctx, e.wang, "a")
	e.svc.CreateToken(ctx, e.lee, "b")
	list, _ := e.svc.ListTokens(ctx, e.wang)
	if len(list) != 1 || list[0].ID != info.ID {
		t.Fatalf("%+v", list)
	}
	wantCode(t, e.svc.RevokeToken(ctx, e.lee, info.ID), domain.CodeNotFound)
	if err := e.svc.RevokeToken(ctx, e.wang, info.ID); err != nil {
		t.Fatal(err)
	}
	_, _, err := e.svc.AuthenticateToken(ctx, plain)
	wantCode(t, err, domain.CodeUnauthorized)
	_, _, err = e.svc.CreateToken(ctx, e.wang, "")
	wantCode(t, err, domain.CodeInvalidRequest)
}

func TestListUsersCountsPages(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.wang, "a", "x")
	e.mustPublish(e.wang, "b", "x")
	users, err := e.svc.ListUsers(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if u.ID == e.wang.UserID && u.PageCount != 2 {
			t.Fatalf("page count %d", u.PageCount)
		}
	}
	_, err = e.svc.ListUsers(ctx, e.wang)
	wantCode(t, err, domain.CodeForbidden)
}
