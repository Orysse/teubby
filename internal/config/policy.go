package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"

	"teubby/internal/store"
)

// Policy is TEUBBY_CONFIG_FILE, flattened. Its zero value is the behaviour
// without the file, hence the negative booleans.
type Policy struct {
	LocalAccountsOff  bool
	AccountInvitesOff bool
	GroupsClaim       string   // "": "groups"
	AccessGroups      []string // empty: every authenticated OIDC user may log in
	AdminGroups       []string // TEUBBY_ADMIN_GROUP is checked as well
	Declarative       bool
	RoomInvitesOff    bool
	AchievementsOff   bool
	Declared          []DeclaredRoom
}

type DeclaredRoom struct {
	Slug          string   `json:"slug"`
	Name          string   `json:"name"`
	MemberGroups  []string `json:"member_groups"`
	ManagerGroups []string `json:"manager_groups"`
}

// AccountInvites: account invites need local accounts.
func (p Policy) AccountInvites() bool { return !p.LocalAccountsOff && !p.AccountInvitesOff }

// IsDeclared reports whether slug is a declared room (declarative mode only).
func (p Policy) IsDeclared(slug string) bool {
	return slices.ContainsFunc(p.Declared, func(d DeclaredRoom) bool { return d.Slug == slug })
}

var groupsClaimRE = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{1,64}$`)

// LoadPolicy reads and validates the JSON policy file ("" : defaults).
func LoadPolicy(path string) (Policy, error) {
	if path == "" {
		return Policy{}, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Policy{}, fmt.Errorf("TEUBBY_CONFIG_FILE: %w", err)
	}
	p, err := ParsePolicy(b)
	if err != nil {
		return Policy{}, fmt.Errorf("TEUBBY_CONFIG_FILE: %w", err)
	}
	return p, nil
}

// ParsePolicy decodes the file over the defaults: an absent key keeps its default.
func ParsePolicy(b []byte) (Policy, error) {
	var f struct {
		Auth struct {
			LocalAccounts  bool `json:"local_accounts"`
			AccountInvites bool `json:"account_invites"`
			OIDC           struct {
				GroupsClaim  string   `json:"groups_claim"`
				AccessGroups []string `json:"access_groups"`
				AdminGroups  []string `json:"admin_groups"`
			} `json:"oidc"`
		} `json:"auth"`
		Rooms struct {
			Mode         string         `json:"mode"`
			RoomInvites  bool           `json:"room_invites"`
			Achievements bool           `json:"achievements"`
			Declared     []DeclaredRoom `json:"declared"`
		} `json:"rooms"`
	}
	f.Auth.LocalAccounts, f.Auth.AccountInvites, f.Rooms.RoomInvites, f.Rooms.Achievements = true, true, true, true
	f.Auth.OIDC.GroupsClaim, f.Rooms.Mode = "groups", "ui"
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return Policy{}, err
	}
	if dec.More() {
		return Policy{}, errors.New("trailing data after the JSON object")
	}
	var errs []error
	if f.Rooms.Mode != "ui" && f.Rooms.Mode != "declarative" {
		errs = append(errs, fmt.Errorf("rooms.mode: %q is not ui or declarative", f.Rooms.Mode))
	}
	if len(f.Rooms.Declared) > 0 && f.Rooms.Mode != "declarative" {
		errs = append(errs, errors.New("rooms.declared: only allowed with rooms.mode declarative"))
	}
	if f.Auth.AccountInvites && !f.Auth.LocalAccounts {
		errs = append(errs, errors.New("auth.account_invites: needs auth.local_accounts (set account_invites to false)"))
	}
	if !groupsClaimRE.MatchString(f.Auth.OIDC.GroupsClaim) {
		errs = append(errs, fmt.Errorf("auth.oidc.groups_claim: %q must match %s", f.Auth.OIDC.GroupsClaim, groupsClaimRE))
	}
	seen := map[string]bool{}
	for i := range f.Rooms.Declared {
		d := &f.Rooms.Declared[i]
		var ok bool
		switch d.Name, ok = store.CleanRoomName(d.Name); {
		case !store.ValidSlug(d.Slug):
			errs = append(errs, fmt.Errorf("rooms.declared[%d]: invalid slug %q (2 to 32 of a-z, 0-9 and -, not reserved)", i, d.Slug))
		case seen[d.Slug]:
			errs = append(errs, fmt.Errorf("rooms.declared[%d]: duplicate slug %q", i, d.Slug))
		case !ok:
			errs = append(errs, fmt.Errorf("rooms.declared[%d]: invalid name (1 to 40 characters, no control characters)", i))
		}
		seen[d.Slug] = true
	}
	if err := errors.Join(errs...); err != nil {
		return Policy{}, err
	}
	return Policy{
		LocalAccountsOff: !f.Auth.LocalAccounts, AccountInvitesOff: !f.Auth.AccountInvites,
		GroupsClaim: f.Auth.OIDC.GroupsClaim, AccessGroups: f.Auth.OIDC.AccessGroups, AdminGroups: f.Auth.OIDC.AdminGroups,
		Declarative: f.Rooms.Mode == "declarative", RoomInvitesOff: !f.Rooms.RoomInvites, AchievementsOff: !f.Rooms.Achievements, Declared: f.Rooms.Declared,
	}, nil
}

// InAnyGroup reports whether one of groups is in set.
func InAnyGroup(groups, set []string) bool {
	return slices.ContainsFunc(groups, func(g string) bool { return slices.Contains(set, g) })
}
