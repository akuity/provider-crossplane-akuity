package reason

import (
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Terminal classifies an Apply-side error that the user must fix in the
// spec or referenced Secret before reconciliation can make progress.
// Wrapping with Terminal lets call sites that want to distinguish
// "transient gateway error worth retrying" from "bad input" do so via
// IsTerminal without re-parsing the underlying gRPC status.
//
// The wrapper is load-bearing for: (a) the Synced=False condition
// message that surfaces the platform's reason to the user, and (b)
// controller-side write guards that short-circuit repeated writes for
// the same generation and effective payload.
type Terminal struct {
	error
}

func AsTerminal(err error) Terminal {
	return Terminal{err}
}

func IsTerminal(err error) bool {
	return errors.Is(err, Terminal{})
}

func (t Terminal) Is(err error) bool {
	return err == Terminal{}
}

func (t Terminal) Unwrap() error {
	return t.error
}

// ClassifyApplyError tags Apply-path gRPC errors so callers can
// distinguish transient retry-worthy failures from terminal "bad input"
// failures the user must fix on the spec / Secret. Non-gRPC errors and
// already-wrapped errors pass through unchanged.
//
// codes.InvalidArgument outside of the "still being provisioned" wait
// pattern is the canonical bad-input signal from the Akuity gateway
// (reserved keys in admin/server SecretRefs, malformed credentials,
// missing Kargo project namespaces). Without classification, every
// reconcile poll would keep firing Apply against the same bad payload
// and hot-loop write traffic against portal-server until the user
// mutates the spec.
func ClassifyApplyError(err error) error {
	if err == nil {
		return nil
	}
	if IsTerminal(err) || IsRetryable(err) {
		return err
	}
	s, ok := status.FromError(err)
	if !ok {
		return err
	}
	if s.Code() == codes.InvalidArgument || s.Code() == codes.PermissionDenied {
		if federationRejectionCanPass(s.Message()) {
			return AsRetryable(err)
		}
		return AsTerminal(err)
	}
	if s.Code() == codes.FailedPrecondition && isFederationImmutable(s) {
		return AsTerminal(err)
	}
	return err
}

// isFederationImmutable reports an edit to federation settings, or to the
// agent namespace, after federation was enabled. The platform never accepts
// it. FailedPrecondition is otherwise left to be retried: a pending
// credential rotation and an agent that has not connected yet use it too.
func isFederationImmutable(s *status.Status) bool {
	message := s.Message()
	return strings.Contains(message, "agent federation") && strings.Contains(message, "cannot be changed")
}

// federationRejectionCanPass reports a rejection of enabling agent federation
// that the same request can pass later: the feature is not turned on for the
// organization, an instance or agent is below the version federation needs,
// or the signing keys could not be fetched. Every other rejection needs a
// change to the spec.
//
// This and isFederationImmutable match the platform's wording, which a test
// on the platform side pins.
func federationRejectionCanPass(message string) bool {
	if strings.Contains(message, "agent federation feature is not enabled") {
		return true
	}
	// The platform puts the name of a cluster or agent in front of some
	// messages, so match what follows its own wording, not the whole message.
	if _, detail, ok := strings.Cut(message, "agent federation is not supported by this version: "); ok {
		for _, check := range []string{
			"agent version ",
			"the instance runs agent-server ",
			"the linked Argo CD instance runs agent-server ",
			"kargo version ",
		} {
			if strings.HasPrefix(detail, check) {
				return true
			}
		}
		return false
	}
	if _, detail, ok := strings.Cut(message, "invalid agent federation settings: invalid oidc issuer: "); ok {
		return detail == "jwks unreachable" || detail == "issuer discovery failed"
	}
	return false
}

// ClassifyManifestInstallError tags one-shot agent manifest install
// failures. Manifest fetches can race the platform reconciler immediately
// after Apply* creates the row; those wait states must retry instead of
// being cached as terminal writes. Other non-retryable failures are still
// terminal because a repeated Create would keep stamping and rolling back
// the same external row.
func ClassifyManifestInstallError(err error) error {
	if err == nil {
		return nil
	}
	if IsTerminal(err) || IsRetryable(err) {
		return err
	}
	if IsNotReconciled(err) || isManifestReconciliationWait(err) {
		return AsRetryable(err)
	}
	return AsTerminal(err)
}

func isManifestReconciliationWait(err error) bool {
	s, ok := status.FromError(err)
	if ok && s.Code() == codes.FailedPrecondition {
		return true
	}
	return strings.Contains(err.Error(), "has not yet been reconciled")
}
