package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/kubeshop/testkube/internal/config"
)

func TestWarnAboutExecutionSecurity(t *testing.T) {
	tests := map[string]struct {
		cfg  config.Config
		want int
	}{
		"installed":           {cfg: config.Config{ExecutionAdmissionPolicy: "installed"}},
		"turned off":          {cfg: config.Config{ExecutionAdmissionPolicy: "disabled"}},
		"not rendered":        {cfg: config.Config{ExecutionAdmissionPolicy: "missing"}, want: 1},
		"shared account":      {cfg: config.Config{ExecutionAdmissionPolicy: "shared-account"}, want: 1},
		"unknown":             {want: 1},
		"legacy Secrets role": {cfg: config.Config{ExecutionAdmissionPolicy: "installed", LegacyJobSecretsAccess: true}, want: 1},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			core, logs := observer.New(zapcore.WarnLevel)
			WarnAboutExecutionSecurity(&tt.cfg, zap.New(core).Sugar())
			assert.Equal(t, tt.want, logs.Len())
		})
	}
}
