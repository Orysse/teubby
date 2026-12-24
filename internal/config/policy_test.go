package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPolicyDefaults(t *testing.T) {
	setRequired(t)
	c, err := Load()
	if err != nil || !reflect.DeepEqual(c.Policy, Policy{}) {
		t.Fatalf("no file: %+v %v", c.Policy, err)
	}
	// Every key absent: same behaviour as no file.
	p, err := ParsePolicy([]byte(`{"auth":{"oidc":{}},"rooms":{}}`))
	want := Policy{GroupsClaim: "groups"}
	if err != nil || !reflect.DeepEqual(p, want) || !p.AccountInvites() {
		t.Fatalf("empty file: %+v %v", p, err)
	}
}

func TestPolicyFile(t *testing.T) {
	setRequired(t)
	f := filepath.Join(t.TempDir(), "teubby.json")
	os.WriteFile(f, []byte(`{
	  "auth": {"local_accounts": false, "account_invites": false,
	    "oidc": {"groups_claim": "roles", "access_groups": ["lab"], "admin_groups": ["lab-admins"]}},
	  "rooms": {"mode": "declarative", "room_invites": false, "achievements": false,
	    "declared": [{"slug": "kb01", "name": "  Lab KB01 ", "member_groups": ["lab-kb01"], "manager_groups": ["lab-kb01-leads"]}]}
	}`), 0o600)
	t.Setenv("TEUBBY_CONFIG_FILE", f)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	p := c.Policy
	if !p.LocalAccountsOff || p.AccountInvites() || p.GroupsClaim != "roles" || !p.Declarative || !p.RoomInvitesOff || !p.AchievementsOff ||
		p.AccessGroups[0] != "lab" || p.AdminGroups[0] != "lab-admins" || len(p.Declared) != 1 || p.Declared[0].Name != "Lab KB01" ||
		!p.IsDeclared("kb01") || p.IsDeclared("default") {
		t.Fatalf("%+v", p)
	}
	t.Setenv("TEUBBY_CONFIG_FILE", f+".missing")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "TEUBBY_CONFIG_FILE") {
		t.Fatalf("missing file: %v", err)
	}
}

func TestPolicyValidation(t *testing.T) {
	room := func(slug, name string) string { return `{"slug":"` + slug + `","name":"` + name + `"}` }
	for name, c := range map[string]struct{ json, want string }{
		"unknown key":      {`{"auth":{"local_acounts":false}}`, "unknown field"},
		"bad json":         {`{"auth":`, "unexpected EOF"},
		"trailing":         {`{} {}`, "trailing"},
		"mode":             {`{"rooms":{"mode":"auto"}}`, "rooms.mode"},
		"declared in ui":   {`{"rooms":{"declared":[` + room("kb01", "A") + `]}}`, "rooms.declared"},
		"invites w/o loc":  {`{"auth":{"local_accounts":false}}`, "auth.account_invites"},
		"claim chars":      {`{"auth":{"oidc":{"groups_claim":"gr oups"}}}`, "groups_claim"},
		"claim empty":      {`{"auth":{"oidc":{"groups_claim":""}}}`, "groups_claim"},
		"claim long":       {`{"auth":{"oidc":{"groups_claim":"` + strings.Repeat("g", 65) + `"}}}`, "groups_claim"},
		"slug":             {`{"rooms":{"mode":"declarative","declared":[` + room("KB", "A") + `]}}`, "invalid slug"},
		"reserved slug":    {`{"rooms":{"mode":"declarative","declared":[` + room("admin", "A") + `]}}`, "invalid slug"},
		"name":             {`{"rooms":{"mode":"declarative","declared":[` + room("kb01", " ") + `]}}`, "invalid name"},
		"name control":     {`{"rooms":{"mode":"declarative","declared":[` + room("kb01", `a\u0007`) + `]}}`, "invalid name"},
		"duplicate":        {`{"rooms":{"mode":"declarative","declared":[` + room("kb01", "A") + `,` + room("kb01", "B") + `]}}`, "duplicate slug"},
		"bool type":        {`{"auth":{"local_accounts":"no"}}`, "cannot unmarshal"},
		"groups not array": {`{"auth":{"oidc":{"admin_groups":"x"}}}`, "cannot unmarshal"},
	} {
		if _, err := ParsePolicy([]byte(c.json)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
	if _, err := ParsePolicy([]byte(`{"auth":{"local_accounts":false,"account_invites":false},"rooms":{"mode":"declarative"}}`)); err != nil {
		t.Errorf("valid: %v", err)
	}
}
