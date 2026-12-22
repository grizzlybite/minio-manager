package minio

import (
	"encoding/xml"
	"strings"
	"testing"

	"github.com/minio/minio-go/v7/pkg/lifecycle"
)

// MinIO rejects a lifecycle rule without a Filter (or Prefix) element; guard
// against a minio-go downgrade or a change that drops it.
func TestExpirationRuleHasFilter(t *testing.T) {
	t.Parallel()

	out, err := xml.Marshal(withExpiration(nil, 7))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got := string(out)
	for _, want := range []string{"<Filter>", "<Days>7</Days>", "<ID>" + lifecycleRuleID + "</ID>", "<Status>Enabled</Status>"} {
		if !strings.Contains(got, want) {
			t.Errorf("lifecycle XML lacks %s:\n%s", want, got)
		}
	}
}

// Rules set outside minio-manager must survive any change of lifecycle_days.
func TestWithExpirationKeepsForeignRules(t *testing.T) {
	t.Parallel()

	foreign := lifecycle.Rule{ID: "team-archive", Status: "Enabled", Expiration: lifecycle.Expiration{Days: 365}}
	cur := &lifecycle.Configuration{Rules: []lifecycle.Rule{foreign, expirationRule(30)}}

	tests := []struct {
		name     string
		days     int
		wantIDs  []string
		wantDays int // of the minio-manager rule; 0 = absent
	}{
		{name: "change days", days: 7, wantIDs: []string{"team-archive", lifecycleRuleID}, wantDays: 7},
		{name: "remove managed rule", days: 0, wantIDs: []string{"team-archive"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := withExpiration(cur, tt.days)
			var ids []string
			for _, r := range got.Rules {
				ids = append(ids, r.ID)
			}
			if strings.Join(ids, ",") != strings.Join(tt.wantIDs, ",") {
				t.Errorf("rule IDs = %v, want %v", ids, tt.wantIDs)
			}
			if d, drift := managedExpiration(got); d != tt.wantDays || drift != "" {
				t.Errorf("managed days = %d, want %d", d, tt.wantDays)
			}
		})
	}
	if len(cur.Rules) != 2 {
		t.Error("withExpiration modified its input")
	}
}

func TestManagedLifecycleDrift(t *testing.T) {
	t.Parallel()
	rule := expirationRule(30)
	rule.Status = "Disabled"
	if _, d := managedExpiration(&lifecycle.Configuration{Rules: []lifecycle.Rule{rule}}); d != "not enabled" {
		t.Fatal(d)
	}
	rule.Status = "Enabled"
	rule.RuleFilter.ObjectSizeGreaterThan = 50
	if _, d := managedExpiration(&lifecycle.Configuration{Rules: []lifecycle.Rule{rule}}); d != "filtered" {
		t.Fatal(d)
	}
}
