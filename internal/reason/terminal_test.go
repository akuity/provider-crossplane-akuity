package reason_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/akuityio/provider-crossplane-akuity/internal/reason"
)

func TestAsTerminal(t *testing.T) {
	err := errors.New("bad input")
	tw := reason.AsTerminal(err)
	assert.Equal(t, err.Error(), tw.Error())
	assert.True(t, reason.IsTerminal(tw))
	assert.ErrorIs(t, tw, err)
}

func TestIsTerminal_NotWrapped(t *testing.T) {
	assert.False(t, reason.IsTerminal(errors.New("plain")))
	assert.False(t, reason.IsTerminal(nil))
}

func TestClassifyApplyError_BadInputWrapsAsTerminal(t *testing.T) {
	got := reason.ClassifyApplyError(status.Error(codes.InvalidArgument, "reserved key admin.password"))
	require.Error(t, got)
	assert.True(t, reason.IsTerminal(got))
}

func TestClassifyApplyError_PermissionDeniedWrapsAsTerminal(t *testing.T) {
	got := reason.ClassifyApplyError(status.Error(codes.PermissionDenied, "Access to instance shared-inst is denied"))
	require.Error(t, got)
	assert.True(t, reason.IsTerminal(got))
}

func TestClassifyApplyError_FederationRejection(t *testing.T) {
	// The messages the platform returns when it rejects agent federation.
	testCases := map[string]struct {
		code      codes.Code
		message   string
		retryable bool
	}{
		"feature not enabled": {
			code: codes.PermissionDenied, message: "agent federation feature is not enabled", retryable: true,
		},
		"agent below the minimum": {
			code:      codes.InvalidArgument,
			message:   `agent federation is not supported by this version: agent version "0.5.1" is below 0.5.107`,
			retryable: true,
		},
		"agent-server below the minimum": {
			code:      codes.InvalidArgument,
			message:   `agent federation is not supported by this version: the instance runs agent-server "0.5.1", below 0.5.107`,
			retryable: true,
		},
		"linked agent-server below the minimum": {
			code:      codes.InvalidArgument,
			message:   `agent federation is not supported by this version: the linked Argo CD instance runs agent-server "0.5.1", below 0.5.107`,
			retryable: true,
		},
		"kargo below the minimum": {
			code:      codes.InvalidArgument,
			message:   `agent federation is not supported by this version: kargo version "1.10.1" is below 1.10.17-ak.1`,
			retryable: true,
		},
		"keys unreachable": {
			code:      codes.InvalidArgument,
			message:   "invalid agent federation settings: invalid oidc issuer: jwks unreachable",
			retryable: true,
		},
		"discovery failed": {
			code:      codes.InvalidArgument,
			message:   "invalid agent federation settings: invalid oidc issuer: issuer discovery failed",
			retryable: true,
		},
		"federated agent moved to an older version": {
			code:    codes.InvalidArgument,
			message: "agent federation is not supported by this version: federated agents need agent 0.5.107 or later",
		},
		"agent pinned to an older version": {
			code:    codes.InvalidArgument,
			message: "agent federation is not supported by this version: one or more clusters of this instance have agent federation enabled, so pin agent 0.5.107 or later",
		},
		"kargo moved to an older version": {
			code:    codes.InvalidArgument,
			message: "agent kargo-agent: agent federation is not supported by this version: federated agents need kargo 1.10.17-ak.1 or later",
		},
		"kargo moved to an older version, agent named below-prod": {
			code:    codes.InvalidArgument,
			message: "agent below-prod: agent federation is not supported by this version: federated agents need kargo 1.10.17-ak.1 or later",
		},
		"agent pinned to an older version, cluster named below": {
			code:    codes.InvalidArgument,
			message: "cluster below: agent federation is not supported by this version: federated agents need agent 0.5.107 or later",
		},
		"jwks and jwks url both set": {
			code:    codes.InvalidArgument,
			message: "invalid agent federation settings: set at most one of jwks and jwks url",
		},
		"invalid issuer": {
			code:    codes.InvalidArgument,
			message: "invalid agent federation settings: issuer: must use https",
		},
		"no usable keys": {
			code:    codes.InvalidArgument,
			message: "invalid agent federation settings: invalid oidc issuer: jwks has no usable keys",
		},
		"reserved promotion account": {
			code:    codes.InvalidArgument,
			message: `invalid agent federation settings: promotion service accounts: "default" is reserved`,
		},
		"akuity-managed agent": {
			code: codes.InvalidArgument, message: "agent federation is not available for Akuity-managed agents",
		},
		"integration cluster": {
			code: codes.InvalidArgument, message: "agent federation is not available for integration clusters",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			got := reason.ClassifyApplyError(status.Error(tc.code, tc.message))
			require.Error(t, got)
			assert.Equal(t, tc.retryable, reason.IsRetryable(got))
			assert.Equal(t, !tc.retryable, reason.IsTerminal(got))
		})
	}
}

func TestClassifyApplyError_FederationFailedPrecondition(t *testing.T) {
	// The messages the platform returns with FailedPrecondition.
	testCases := map[string]struct {
		message  string
		terminal bool
	}{
		"settings changed": {
			message:  "agent federation cannot be changed or disabled once enabled; delete the cluster and register it again",
			terminal: true,
		},
		"namespace changed": {
			message:  "the agent namespace cannot be changed once agent federation is enabled, because the agent's tokens are only trusted from that namespace; delete the cluster and register it again",
			terminal: true,
		},
		"rotation pending": {
			message: "credential rotation in progress; enable agent federation once the agent has applied it",
		},
		"agent not connected": {
			message: "the agent has not connected yet; enable agent federation once it has, or re-create the cluster with agent federation enabled",
		},
		"not about federation": {
			message: "the instance cannot be changed while it is being deleted",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			got := reason.ClassifyApplyError(status.Error(codes.FailedPrecondition, tc.message))
			require.Error(t, got)
			assert.Equal(t, tc.terminal, reason.IsTerminal(got))
		})
	}
}

func TestClassifyApplyError_NilPassthrough(t *testing.T) {
	assert.NoError(t, reason.ClassifyApplyError(nil))
}

func TestClassifyApplyError_ProvisioningWaitStaysRetryable(t *testing.T) {
	got := reason.ClassifyApplyError(status.Error(codes.InvalidArgument, "instance is still being provisioned"))
	require.Error(t, got)
	assert.False(t, reason.IsTerminal(got))
	assert.True(t, reason.IsRetryable(got))
}

func TestClassifyApplyError_TransientStaysRetryable(t *testing.T) {
	got := reason.ClassifyApplyError(status.Error(codes.Unavailable, "transient"))
	require.Error(t, got)
	assert.False(t, reason.IsTerminal(got))
	assert.True(t, reason.IsRetryable(got))
}

func TestClassifyApplyError_NonGRPCPassesThrough(t *testing.T) {
	plain := errors.New("plain")
	got := reason.ClassifyApplyError(plain)
	assert.Same(t, plain, got)
}

func TestClassifyApplyError_AlreadyTerminalIsIdempotent(t *testing.T) {
	tw := reason.AsTerminal(errors.New("already classified"))
	got := reason.ClassifyApplyError(tw)
	assert.True(t, reason.IsTerminal(got))
}

func TestClassifyManifestInstallError_NotReconciledStaysRetryable(t *testing.T) {
	got := reason.ClassifyManifestInstallError(reason.AsNotReconciled(errors.New("cluster has not yet been reconciled")))
	require.Error(t, got)
	assert.False(t, reason.IsTerminal(got))
	assert.True(t, reason.IsRetryable(got))
}

func TestClassifyManifestInstallError_FailedPreconditionStaysRetryable(t *testing.T) {
	got := reason.ClassifyManifestInstallError(status.Error(codes.FailedPrecondition, "cluster has not yet been reconciled"))
	require.Error(t, got)
	assert.False(t, reason.IsTerminal(got))
	assert.True(t, reason.IsRetryable(got))
}

func TestClassifyManifestInstallError_OtherwiseTerminal(t *testing.T) {
	got := reason.ClassifyManifestInstallError(errors.New("bad kubeconfig"))
	require.Error(t, got)
	assert.True(t, reason.IsTerminal(got))
}

// A FailedPrecondition from Apply is never terminal. The agent version
// pin conflict is the motivating case: it is cleared on the parent
// Instance or KargoInstance, which the child's per-resource write guard
// cannot observe, so caching it would leave the child Synced=False until
// its spec changes or the process restarts. The platform also answers
// FailedPrecondition for transient states such as "Resource is still in
// use", which must keep retrying for the same reason.
func TestClassifyApplyError_FailedPreconditionNotTerminal(t *testing.T) {
	for _, msg := range []string{
		"agent version is pinned to 0.5.88 in the instance settings, unpin it to change agent versions",
		"Resource is still in use",
	} {
		got := reason.ClassifyApplyError(status.Error(codes.FailedPrecondition, msg))
		require.Error(t, got, msg)
		assert.False(t, reason.IsTerminal(got), msg)
	}
}
