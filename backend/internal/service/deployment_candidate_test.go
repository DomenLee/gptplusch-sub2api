//go:build unit

package service

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestDeploymentCandidateKeepsPeerSlots(t *testing.T) {
	for _, candidate := range []bool{false, true} {
		cache := &trackingConcurrencyCache{}
		cfg := &config.Config{DeploymentCandidate: candidate}
		ProvideConcurrencyService(cache, nil, cfg)
		if candidate {
			require.Empty(t, cache.cleanupPrefix, "a live peer's slots must survive candidate startup")
		} else {
			require.Equal(t, RequestIDPrefix(), cache.cleanupPrefix, "single-instance startup keeps its cleanup")
		}
	}
}

func TestDeploymentCandidateSkipsScheduledTests(t *testing.T) {
	for _, candidate := range []bool{false, true} {
		svc := NewScheduledTestRunnerService(nil, nil, nil, nil, &config.Config{DeploymentCandidate: candidate})
		svc.Start()
		if candidate {
			require.Nil(t, svc.cron)
		} else {
			require.NotNil(t, svc.cron, "retained ingress instance still runs the existing schedule")
		}
		svc.Stop()
	}
}
