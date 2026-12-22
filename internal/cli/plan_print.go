package cli

import (
	"fmt"
	"io"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/grizzlybite/minio-manager/internal/state"
)

// Plan styles. Rendering always emits full ANSI; the stdout writer (see
// newStdout) downsamples or strips it for the terminal, NO_COLOR and --color.
var (
	styleTitle  = lipgloss.NewStyle().Bold(true)
	styleCreate = lipgloss.NewStyle().Foreground(lipgloss.Green)
	styleUpdate = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	styleDelete = lipgloss.NewStyle().Foreground(lipgloss.Red)
	styleWarn   = lipgloss.NewStyle().Foreground(lipgloss.Color("208")) // orange
	styleState  = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	styleDetail = lipgloss.NewStyle().Faint(true)
)

// planEntry is one resource line of the plan with its attribute changes.
type planEntry struct {
	name       string
	changes    []state.Change
	statements []string
}

// printPlan writes a human-readable summary of the diff to w: "+" create,
// "~" update with per-attribute "from → to" lines, "-" delete (only with
// prune), and "!" warnings for differences apply cannot fix. Secrets are never
// printed.
func printPlan(w io.Writer, diff state.DiffResult) {
	fmt.Fprintln(w, styleTitle.Render("Plan:"))
	if diff.Empty() {
		fmt.Fprintln(w, "  (no changes)")
	} else {
		printSection(w, "Policies",
			names(diff.PoliciesToCreate, func(p state.PolicySpec) planEntry { return planEntry{name: p.Name} }),
			names(diff.PoliciesToUpdate, func(p state.PolicyUpdate) planEntry { return planEntry{name: p.Name, statements: p.StatementDiff()} }),
			diff.PoliciesToDelete, diff.Prune)

		printSection(w, "Buckets",
			names(diff.BucketsToCreate, func(b state.BucketSpec) planEntry { return planEntry{name: b.Name} }),
			names(diff.BucketsToUpdate, func(b state.BucketUpdate) planEntry { return planEntry{name: b.Name, changes: b.Changes} }),
			diff.BucketsToDelete, diff.Prune)

		printSection(w, "Users",
			names(diff.UsersToCreate, func(u state.UserSpec) planEntry { return planEntry{name: u.Name} }),
			names(diff.UsersToUpdate, func(u state.UserUpdate) planEntry { return planEntry{name: u.Name, changes: u.Changes} }),
			diff.UsersToDelete, diff.Prune)
	}

	printManaged(w, styleState, "Adopt (record as managed by minio-manager):", diff.Adopt)
	if diff.Prune {
		printManaged(w, styleDetail, "Not created by minio-manager, kept (use --adopt to manage):", diff.Unmanaged)
	}

	if len(diff.Warnings) > 0 {
		fmt.Fprintf(w, "  %s\n", styleWarn.Render("Warnings:"))
		for _, wn := range diff.Warnings {
			fmt.Fprintln(w, "    "+styleWarn.Render(fmt.Sprintf("! %s %s: %s", wn.Kind, wn.Name, wn.Message)))
		}
	}
}

// printSection prints one resource kind's create (+), update (~) and, when
// prune is enabled, delete (-) entries. Nothing is printed for an empty kind.
func printSection(w io.Writer, title string, create, update []planEntry, del []string, prune bool) {
	showDel := prune && len(del) > 0
	if len(create) == 0 && len(update) == 0 && !showDel {
		return
	}

	fmt.Fprintf(w, "  %s:\n", title)
	for _, e := range create {
		fmt.Fprintln(w, "    "+styleCreate.Render("+ "+e.name))
	}
	for _, e := range update {
		fmt.Fprintln(w, "    "+styleUpdate.Render("~ "+e.name))
		for _, line := range e.statements {
			style := styleDetail
			if strings.HasPrefix(line, "+ ") {
				style = styleCreate
			} else if strings.HasPrefix(line, "- ") {
				style = styleDelete
			}
			fmt.Fprintln(w, "        "+style.Render(line))
		}
		for _, ch := range e.changes {
			fmt.Fprintln(w, "        "+styleDetail.Render(fmt.Sprintf("%s: %s → %s", ch.Field, ch.From, ch.To)))
		}
	}
	if showDel {
		for _, n := range del {
			fmt.Fprintln(w, "    "+styleDelete.Render("- "+n))
		}
	}
}

// printManaged prints a titled per-kind list of resource names; nothing when m
// is empty.
func printManaged(w io.Writer, style lipgloss.Style, title string, m state.Managed) {
	if m.Len() == 0 {
		return
	}
	fmt.Fprintln(w, "  "+style.Render(title))
	for _, kind := range []struct {
		name  string
		items []string
	}{{"policies", m.Policies}, {"buckets", m.Buckets}, {"users", m.Users}} {
		if len(kind.items) > 0 {
			fmt.Fprintln(w, "    "+style.Render(kind.name+": "+strings.Join(kind.items, ", ")))
		}
	}
}

// names projects a slice into plan entries.
func names[T any](items []T, entry func(T) planEntry) []planEntry {
	out := make([]planEntry, len(items))
	for i, it := range items {
		out[i] = entry(it)
	}
	return out
}
