// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package spawn

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/controller"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
)

func TestBuildKubernetesWorkerConfig(t *testing.T) {
	cfg := &testworkflowconfig.InternalConfig{
		Worker: testworkflowconfig.WorkerConfig{
			Namespace:              "namespace",
			DefaultRegistry:        "registry",
			DefaultServiceAccount:  "service-account",
			ClusterID:              "cluster-id",
			RunnerID:               "runner-id",
			DisableResourceMetrics: true,
			EmptyDirSizeLimit:      "256Mi",

			AllowedServiceAccounts:       []string{"kube-tests"},
			ProtectedServiceAccount:      "agent",
			AllowPrivilegedContainers:    true,
			AllowHostPathVolumes:         true,
			AllowStepServiceAccountToken: true,
			APIServerAudiences:           []string{"https://kubernetes.default.svc"},
		},
	}

	workerCfg := buildKubernetesWorkerConfig(cfg, true)

	// The pods of parallel workers and services pass the same gate, and the toolkit has no rights on Secrets.
	assert.Equal(t, []string{"kube-tests"}, workerCfg.Cluster.Namespaces["namespace"].AllowedServiceAccountNames)
	assert.Equal(t, "agent", workerCfg.AgentServiceAccountName)
	assert.True(t, workerCfg.AllowPrivilegedContainers)
	assert.True(t, workerCfg.AllowHostPathVolumes)
	assert.True(t, workerCfg.AllowStepServiceAccountToken)
	assert.Equal(t, []string{"https://kubernetes.default.svc"}, workerCfg.APIServerAudiences)
	assert.True(t, workerCfg.SkipSecretsCleanup)

	assert.Equal(t, "cluster-id", workerCfg.Cluster.Id)
	assert.Equal(t, "namespace", workerCfg.Cluster.DefaultNamespace)
	assert.Equal(t, "service-account", workerCfg.Cluster.Namespaces["namespace"].DefaultServiceAccountName)
	assert.Equal(t, "runner-id", workerCfg.RunnerId)
	assert.True(t, workerCfg.LogAbortedDetails)
	assert.True(t, workerCfg.DisableResourceMetrics)
	assert.Equal(t, "256Mi", workerCfg.EmptyDirSizeLimit)
}

// TestBuildKubernetesWorkerConfig_TLSRetry guards that parallel workers use the kubelet TLS log retry
// configured for the runner, and keep the controller defaults when none is configured.
func TestBuildKubernetesWorkerConfig_TLSRetry(t *testing.T) {
	tests := []struct {
		name   string
		worker testworkflowconfig.WorkerConfig
		want   controller.TLSRetryConfig
	}{
		{
			name: "propagates the configured retry",
			worker: testworkflowconfig.WorkerConfig{
				LogsTLSRetryMaxAttempts:  12,
				LogsTLSRetryInitialDelay: 2 * time.Second,
				LogsTLSRetryMaxDelay:     time.Minute,
			},
			want: controller.TLSRetryConfig{MaxAttempts: 12, InitialDelay: 2 * time.Second, MaxDelay: time.Minute},
		},
		{
			// Zero values make the controller fall back to the LogTLSRetry* defaults.
			name:   "leaves the retry empty when none is configured",
			worker: testworkflowconfig.WorkerConfig{},
			want:   controller.TLSRetryConfig{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workerCfg := buildKubernetesWorkerConfig(&testworkflowconfig.InternalConfig{Worker: tt.worker}, false)

			assert.Equal(t, tt.want, workerCfg.TLSRetry)
		})
	}
}

func TestExecuteParallel(t *testing.T) {
	t.Run("all items run when context is not cancelled", func(t *testing.T) {
		items := []string{"a", "b", "c", "d"}
		namespaces := []string{"ns1", "ns1", "ns1", "ns1"}
		var executed atomic.Int64

		run := func(index int64, ns string, item *string) bool {
			executed.Add(1)
			return true
		}

		failed := ExecuteParallel(context.Background(), run, items, namespaces, 2)
		assert.Equal(t, int64(0), failed)
		assert.Equal(t, int64(4), executed.Load())
	})

	t.Run("cancelled context prevents queued items from starting", func(t *testing.T) {
		items := []string{"a", "b", "c", "d", "e", "f"}
		namespaces := []string{"ns1", "ns1", "ns1", "ns1", "ns1", "ns1"}
		var executed atomic.Int64

		ctx, cancel := context.WithCancel(context.Background())

		run := func(index int64, ns string, item *string) bool {
			executed.Add(1)
			if index == 0 {
				// First worker cancels the context, simulating fail-fast
				cancel()
				// Give a moment for cancellation to propagate
				time.Sleep(10 * time.Millisecond)
			}
			return index != 0 // first worker "fails"
		}

		// Parallelism of 1 ensures sequential execution so cancellation
		// prevents subsequent items from starting
		failed := ExecuteParallel(ctx, run, items, namespaces, 1)

		// Only the first worker should have executed
		assert.Equal(t, int64(1), executed.Load())
		// Failed count should only reflect actually-run workers that failed,
		// not skipped ones
		assert.Equal(t, int64(1), failed)
	})

	t.Run("counts failures correctly", func(t *testing.T) {
		items := []int{0, 1, 2, 3}
		namespaces := []string{"ns1", "ns1", "ns1", "ns1"}

		run := func(index int64, ns string, item *int) bool {
			return *item%2 == 0 // items 0 and 2 pass, 1 and 3 fail
		}

		failed := ExecuteParallel(context.Background(), run, items, namespaces, 4)
		assert.Equal(t, int64(2), failed)
	})

	t.Run("respects parallelism limit", func(t *testing.T) {
		items := []string{"a", "b", "c", "d"}
		namespaces := []string{"ns1", "ns1", "ns1", "ns1"}
		var concurrent atomic.Int64
		var maxConcurrent atomic.Int64

		run := func(index int64, ns string, item *string) bool {
			cur := concurrent.Add(1)
			// Track max concurrency
			for {
				max := maxConcurrent.Load()
				if cur <= max || maxConcurrent.CompareAndSwap(max, cur) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			concurrent.Add(-1)
			return true
		}

		failed := ExecuteParallel(context.Background(), run, items, namespaces, 2)
		assert.Equal(t, int64(0), failed)
		assert.LessOrEqual(t, maxConcurrent.Load(), int64(2))
	})

	t.Run("already cancelled context skips all items", func(t *testing.T) {
		items := []string{"a", "b", "c"}
		namespaces := []string{"ns1", "ns1", "ns1"}
		var executed atomic.Int64

		ctx, cancel := context.WithCancel(context.Background())
		cancel() // Cancel before execution

		run := func(index int64, ns string, item *string) bool {
			executed.Add(1)
			return true
		}

		failed := ExecuteParallel(ctx, run, items, namespaces, 2)
		assert.Equal(t, int64(0), executed.Load())
		assert.Equal(t, int64(0), failed) // skipped items don't count as failures
	})
}
