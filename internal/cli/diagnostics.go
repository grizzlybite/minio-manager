package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
	"github.com/grizzlybite/minio-manager/internal/state"
	"github.com/spf13/viper"
)

type applyFailure struct {
	summary string
	err     error
}

func (e *applyFailure) Error() string { return e.err.Error() }
func (e *applyFailure) Unwrap() error { return e.err }

type targetError struct {
	name string
	err  error
}

func (e *targetError) Error() string { return e.name + ": " + e.err.Error() }
func (e *targetError) Unwrap() error { return e.err }

type errorDetail struct {
	Target  string `json:"target,omitempty"`
	Message string `json:"msg"`
	Bucket  string `json:"bucket,omitempty"`
	User    string `json:"user,omitempty"`
	Policy  string `json:"policy,omitempty"`
}

// ReportErrors emits one final log containing every error collected by the command.
func ReportErrors(ctx context.Context, message string, err error) {
	if strings.EqualFold(viper.GetString("log-format"), "text") && printConfigErrors(err) {
		return
	}
	var details []errorDetail
	appendErrorDetails(&details, "", err)
	var summaries []string
	collectSummaries(err, &summaries)
	if len(summaries) > 0 {
		message += ": " + strings.Join(summaries, ", ")
	}
	slog.ErrorContext(ctx, message, "errors", details)
}

func collectSummaries(err error, out *[]string) {
	switch e := err.(type) {
	case *applyFailure:
		*out = append(*out, e.summary)
	case interface{ Unwrap() []error }:
		for _, child := range e.Unwrap() {
			collectSummaries(child, out)
		}
	default:
		if child := errors.Unwrap(err); child != nil {
			collectSummaries(child, out)
		}
	}
}

func appendErrorDetails(details *[]errorDetail, prefix string, err error) {
	switch value := err.(type) {
	case *targetError:
		start := len(*details)
		appendErrorDetails(details, prefix, value.err)
		for i := start; i < len(*details); i++ {
			(*details)[i].Target = value.name
		}
	case *state.PolicyConflict:
		*details = append(*details, errorDetail{User: value.User, Policy: value.Policy, Message: prefix + "policy differs from config, assignment blocked (create-only)"})
	case *apperrors.MinioError:
		detail := errorDetail{Message: prefix + value.Op}
		if value.Cause != nil {
			detail.Message += ": " + value.Cause.Error()
		}
		switch value.Kind {
		case apperrors.ResourceBucket:
			detail.Bucket = value.Resource
		case apperrors.ResourceUser:
			detail.User = value.Resource
		case apperrors.ResourcePolicy:
			detail.Policy = value.Resource
		}
		*details = append(*details, detail)
	case interface{ Unwrap() []error }:
		for _, child := range value.Unwrap() {
			appendErrorDetails(details, prefix, child)
		}
	case *apperrors.ConfigError:
		*details = append(*details, errorDetail{Message: prefix + value.Error()})
	default:
		if child := errors.Unwrap(err); child != nil {
			if added, ok := strings.CutSuffix(err.Error(), child.Error()); ok {
				appendErrorDetails(details, prefix+added, child)
				return
			}
		}
		*details = append(*details, errorDetail{Message: prefix + err.Error()})
	}
}

// printConfigErrors prints config diagnostics individually in text mode.
func printConfigErrors(err error) bool {
	var diagnostics []*apperrors.ConfigError
	if !collectConfigErrors(err, &diagnostics) {
		return false
	}
	out := newOutput(os.Stderr, strings.ToLower(viper.GetString("color")))
	for _, diagnostic := range diagnostics {
		location := diagnostic.File
		if diagnostic.Line > 0 {
			location = fmt.Sprintf("%s:%d", location, diagnostic.Line)
		}
		fmt.Fprintf(out, "%s  %s — %s\n", styleDelete.Bold(true).Render(location), diagnostic.Field, diagnostic.Message)
	}
	return true
}

func collectConfigErrors(err error, diagnostics *[]*apperrors.ConfigError) bool {
	switch value := err.(type) {
	case *apperrors.ConfigError:
		*diagnostics = append(*diagnostics, value)
		return true
	case interface{ Unwrap() []error }:
		for _, child := range value.Unwrap() {
			if !collectConfigErrors(child, diagnostics) {
				return false
			}
		}
		return len(value.Unwrap()) > 0
	default:
		if child := errors.Unwrap(err); child != nil {
			return collectConfigErrors(child, diagnostics)
		}
		return false
	}
}
