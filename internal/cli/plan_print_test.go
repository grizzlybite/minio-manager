package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/grizzlybite/minio-manager/internal/state"
)

func samplePlan() state.DiffResult {
	return state.DiffResult{
		BucketsToCreate: []state.BucketSpec{{Name: "new-bucket"}},
		BucketsToUpdate: []state.BucketUpdate{{
			Name:    "app-data",
			Changes: []state.Change{{Field: "quota_gb", From: "10", To: "20"}},
		}},
		BucketsToDelete: []string{"old-bucket"},
		Warnings:        []state.Warning{{Kind: "bucket", Name: "app-data", Message: "object_locking cannot change"}},
	}
}

func renderPlan(diff state.DiffResult, profile colorprofile.Profile) string {
	var buf bytes.Buffer
	printPlan(&colorprofile.Writer{Forward: &buf, Profile: profile}, diff)
	return buf.String()
}

func TestPrintPlanPlain(t *testing.T) {
	t.Parallel()

	got := renderPlan(samplePlan(), colorprofile.NoTTY)
	want := "Plan:\n" +
		"  Buckets:\n" +
		"    + new-bucket\n" +
		"    ~ app-data\n" +
		"        quota_gb: 10 → 20\n" +
		"  Warnings:\n" +
		"    ! bucket app-data: object_locking cannot change\n"
	if got != want {
		t.Errorf("plain plan:\n%s\nwant:\n%s", got, want)
	}
}

func TestPrintPlanPruneShowsDeletions(t *testing.T) {
	t.Parallel()

	diff := samplePlan()
	diff.Prune = true
	if got := renderPlan(diff, colorprofile.NoTTY); !strings.Contains(got, "    - old-bucket\n") {
		t.Errorf("deletion not shown with prune:\n%s", got)
	}
}

func TestPrintPlanNoChangesStillShowsWarnings(t *testing.T) {
	t.Parallel()

	diff := state.DiffResult{Warnings: []state.Warning{{Kind: "bucket", Name: "b", Message: "region differs"}}}
	got := renderPlan(diff, colorprofile.NoTTY)
	if !strings.Contains(got, "(no changes)") || !strings.Contains(got, "! bucket b: region differs") {
		t.Errorf("plan:\n%s", got)
	}
}

func TestPrintPlanColored(t *testing.T) {
	t.Parallel()

	got := renderPlan(samplePlan(), colorprofile.ANSI256)
	if !strings.Contains(got, "\x1b[") {
		t.Fatalf("no ANSI styling in colored output: %q", got)
	}
	if !strings.Contains(got, "208") { // orange warnings
		t.Errorf("warnings are not orange: %q", got)
	}
}

func TestIAMPlan(t *testing.T) {
	t.Parallel()
	d := state.Diff(state.DesiredState{Policies: []state.PolicySpec{{Name: "upload", Document: []byte(`{"Statement":[{"Effect":"Allow","Action":["s3:*"],"Resource":["arn:aws:s3:::data/*"]},{"Action":["s3:ListBucket"],"Resource":"arn:aws:s3:::data","Effect":"Allow"}]}`)}}},
		state.CurrentState{Policies: []state.PolicyInfo{{Name: "upload", Document: []byte(`{"Statement":[{"Action":"s3:ListBucket","Resource":"arn:aws:s3:::data","Effect":"Allow"},{"Effect":"Deny","Action":["s3:DeleteObject"],"Resource":"arn:aws:s3:::data/tmp/*"}]}`)}}})
	plan := renderPlan(d, colorprofile.NoTTY)
	for _, want := range []string{`- Effect="Deny"`, `+ Effect="Allow"`, "s3:DeleteObject", "s3:*", "data/tmp/*", "data/*"} {
		if !strings.Contains(plan, want) {
			t.Errorf("missing %s in %s", want, plan)
		}
	}
	if strings.Contains(plan, "ListBucket") {
		t.Fatal("unchanged statement rendered")
	}
}
