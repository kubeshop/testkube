package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/kubeshop/testkube/internal/config"
)

func TestWarnAboutLegacyJobSecretsAccess(t *testing.T) {
	tests := map[string]struct {
		cfg  config.Config
		want int
	}{
		"off": {},
		"on":  {cfg: config.Config{LegacyJobSecretsAccess: true}, want: 1},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			core, logs := observer.New(zapcore.WarnLevel)
			WarnAboutLegacyJobSecretsAccess(&tt.cfg, zap.New(core).Sugar())
			assert.Equal(t, tt.want, logs.Len())
		})
	}
}
