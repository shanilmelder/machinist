package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAuthAndProxyConfigDefaultsAndValidation(t *testing.T) {
	t.Setenv(GitHubOAuthClientIDEnv, "")
	t.Setenv(GitHubOAuthClientSecretEnv, "")
	t.Setenv(BootstrapAdminEnv, "")

	// Quickstart config: token sign-in enabled by default, trusted_proxy_hops=0.
	path := writeTempConfig(t, `
server:
  listen: 127.0.0.1:7331
github:
  handle: machinist-bot
`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Auth.TokenSigninEnabled() || cfg.Auth.GitHub.Enabled || cfg.Server.TrustedProxyHops != 0 {
		t.Fatalf("quickstart cfg = %+v", cfg)
	}

	// GitHub OAuth enabled: LoadConfig succeeds without env vars (so CLI works),
	// TokenSigninEnabled defaults to false, and CheckCredentials catches missing env.
	path = writeTempConfig(t, `
server:
  listen: 0.0.0.0:8080
  public_url: https://machinist.example.com
  trusted_proxy_hops: 1
auth:
  bootstrap_admin: GitHub:OwainLewis
  github:
    enabled: true
github:
  handle: machinist-bot
`)
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig failed without OAuth env: %v", err)
	}
	if cfg.Auth.TokenSigninEnabled() {
		t.Fatal("TokenSigninEnabled should default to false when auth.github.enabled is true")
	}
	if cfg.Auth.BootstrapAdmin != "github:owainlewis" || cfg.Server.TrustedProxyHops != 1 {
		t.Fatalf("cfg = %+v", cfg)
	}
	if err := cfg.Auth.CheckCredentials(); err == nil || !strings.Contains(err.Error(), GitHubOAuthClientIDEnv) {
		t.Fatalf("CheckCredentials without env = %v", err)
	}

	// Env vars populate credentials and override bootstrap_admin.
	t.Setenv(GitHubOAuthClientIDEnv, "cid")
	t.Setenv(GitHubOAuthClientSecretEnv, "csec")
	t.Setenv(BootstrapAdminEnv, "github:AdminTwo")
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Auth.CheckCredentials(); err != nil {
		t.Fatalf("CheckCredentials with env = %v", err)
	}
	if cfg.Auth.BootstrapAdmin != "github:admintwo" || cfg.Auth.GitHub.ClientID != "cid" || cfg.Auth.GitHub.ClientSecret != "csec" {
		t.Fatalf("cfg.Auth = %+v", cfg.Auth)
	}

	// Explicit disable_token_signin: false overrides the GitHub OAuth default.
	path = writeTempConfig(t, `
auth:
  disable_token_signin: false
  github:
    enabled: true
`)
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Auth.TokenSigninEnabled() {
		t.Fatal("explicit disable_token_signin: false should enable token sign-in")
	}

	// Invalid trusted_proxy_hops and invalid bootstrap_admin are rejected.
	for _, bad := range []struct {
		name string
		yaml string
		want string
	}{
		{"negative hops", "server:\n  trusted_proxy_hops: -1\n", "trusted_proxy_hops"},
		{"excessive hops", "server:\n  trusted_proxy_hops: 11\n", "trusted_proxy_hops"},
		{"bad bootstrap format", "auth:\n  bootstrap_admin: owainlewis\n", "bootstrap_admin"},
		{"empty bootstrap login", "auth:\n  bootstrap_admin: \"github:\"\n", "bootstrap_admin"},
	} {
		t.Run(bad.name, func(t *testing.T) {
			t.Setenv(BootstrapAdminEnv, "")
			p := writeTempConfig(t, bad.yaml)
			if _, err := LoadConfig(p); err == nil || !strings.Contains(err.Error(), bad.want) {
				t.Fatalf("LoadConfig = %v, want error containing %q", err, bad.want)
			}
		})
	}
}

func TestAuth0ConfigIsTheOnlySignInAndMapsRoles(t *testing.T) {
	t.Setenv(Auth0ClientIDEnv, "")
	t.Setenv(Auth0ClientSecretEnv, "")
	t.Setenv(BootstrapAdminEnv, "")
	path := writeTempConfig(t, `
server:
  public_url: https://machinist.example.com
auth:
  bootstrap_admin: Email:Ada@Example.com
  auth0:
    enabled: true
    domain: https://Acme.EU.auth0.com/
    roles:
      Machinist-Admin: Admin
      engineer: member
    teams_claim: https://machinist/teams
`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.Auth.Auth0
	if a.Domain != "acme.eu.auth0.com" || a.RolesClaim != DefaultAuth0RolesClaim || !a.ManagesRoles() || !a.ManagesTeams() || cfg.Auth.BootstrapAdmin != "email:ada@example.com" {
		t.Fatalf("auth0 = %+v, bootstrap %q", a, cfg.Auth.BootstrapAdmin)
	}
	if !cfg.Auth.PeopleSignIn() || cfg.Auth.TokenSigninEnabled() {
		t.Fatalf("people sign-in = %v, token sign-in = %v", cfg.Auth.PeopleSignIn(), cfg.Auth.TokenSigninEnabled())
	}
	for _, c := range []struct {
		roles []string
		want  string
	}{
		{nil, ""},
		{[]string{"contractor"}, ""},
		{[]string{"engineer"}, "member"},
		{[]string{"ENGINEER", "machinist-admin"}, "admin"},
		{[]string{"admin"}, ""}, // only the mapped names count once roles is set
	} {
		if got := a.Role(c.roles); got != c.want {
			t.Errorf("Role(%v) = %q, want %q", c.roles, got, c.want)
		}
	}
	if got := (AuthAuth0{}).Role([]string{"viewer", "Member"}); got != "member" {
		t.Errorf("unmapped Role = %q, want member", got)
	}
	if err := cfg.Auth.CheckCredentials(); err == nil || !strings.Contains(err.Error(), Auth0ClientIDEnv) {
		t.Fatalf("CheckCredentials without env = %v", err)
	}
	t.Setenv(Auth0ClientIDEnv, "cid")
	t.Setenv(Auth0ClientSecretEnv, "csec")
	if cfg, err = LoadConfig(path); err != nil || cfg.Auth.CheckCredentials() != nil || cfg.Auth.Auth0.ClientID != "cid" {
		t.Fatalf("with env = %+v, %v", cfg.Auth.Auth0, err)
	}

	for _, bad := range []struct {
		name string
		yaml string
		want string
	}{
		{"with GitHub", "auth:\n  github:\n    enabled: true\n  auth0:\n    enabled: true\n    domain: acme.auth0.com\n", "only through Auth0"},
		{"with passwords", "auth:\n  password:\n    enabled: true\n  auth0:\n    enabled: true\n    domain: acme.auth0.com\n", "only through Auth0"},
		{"no domain", "auth:\n  auth0:\n    enabled: true\n", "auth.auth0.domain"},
		{"path in domain", "auth:\n  auth0:\n    enabled: true\n    domain: acme.auth0.com/authorize\n", "auth.auth0.domain"},
		{"unknown role", "auth:\n  auth0:\n    enabled: true\n    domain: acme.auth0.com\n    roles:\n      boss: owner\n", "auth.auth0.roles"},
		{"same claim", "auth:\n  auth0:\n    enabled: true\n    domain: acme.auth0.com\n    roles_claim: x\n    teams_claim: x\n", "different claims"},
		{"bad bootstrap email", "auth:\n  bootstrap_admin: \"email:ada\"\n", "bootstrap_admin"},
	} {
		t.Run(bad.name, func(t *testing.T) {
			if _, err := LoadConfig(writeTempConfig(t, bad.yaml)); err == nil || !strings.Contains(err.Error(), bad.want) {
				t.Fatalf("LoadConfig = %v, want error containing %q", err, bad.want)
			}
		})
	}
}

func TestAuth0CanKeepMachinistsPeople(t *testing.T) {
	t.Setenv(Auth0ClientIDEnv, "")
	t.Setenv(Auth0ClientSecretEnv, "")
	t.Setenv(BootstrapAdminEnv, "")
	path := writeTempConfig(t, `
server:
  public_url: https://machinist.example.com
auth:
  auth0:
    enabled: true
    domain: login.example.com
    management_domain: https://Acme.EU.auth0.com/
    manage_users: true
    roles: { machinist-admin: admin, engineer: member, guest: viewer }
    teams_claim: https://machinist/teams
`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.Auth.Auth0
	if !a.KeepsUsers() || a.ManagesRoles() || a.TeamsReadOnly() || !a.ManagesTeams() || a.Connection != DefaultAuth0Connection || a.ManagementDomain != "acme.eu.auth0.com" {
		t.Fatalf("auth0 = %+v", a)
	}
	if a.AuthRole("member") != "engineer" || a.AuthRole("viewer") != "guest" || strings.Join(a.AuthRoles(), ",") != "engineer,guest,machinist-admin" {
		t.Fatalf("roles = %q %q %v", a.AuthRole("member"), a.AuthRole("viewer"), a.AuthRoles())
	}
	if unmapped := (AuthAuth0{}); unmapped.AuthRole("admin") != "admin" || len(unmapped.AuthRoles()) != 3 {
		t.Fatalf("unmapped roles = %v", unmapped.AuthRoles())
	}
	twice := writeTempConfig(t, "auth:\n  auth0:\n    enabled: true\n    domain: acme.auth0.com\n    manage_users: true\n    roles: { lead: admin, owner: admin }\n")
	if _, err := LoadConfig(twice); err == nil || !strings.Contains(err.Error(), `"lead" and "owner" both give admin`) {
		t.Fatalf("two Auth0 roles for admin = %v", err)
	}
	// Without manage_users, several Auth0 roles may give one Machinist role.
	plain := writeTempConfig(t, "auth:\n  auth0:\n    enabled: true\n    domain: acme.auth0.com\n    roles: { lead: admin, owner: admin }\n")
	if _, err := LoadConfig(plain); err != nil {
		t.Fatal(err)
	}
}
