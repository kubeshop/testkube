package formatters

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The gate list carries the outcome of each gate's newest evaluation, without
// the members of its checks, and leaves it out for a gate without one.
func TestFormatQualityGateList_LatestEvaluation(t *testing.T) {
	raw := `{"elements":[
		{"id":"g1","name":"release","spec":{"subject":["release"],"checks":[{"name":"e2e"}]},"updatedAt":"2026-12-10T10:00:00Z","gitOpsRunner":"prod-sync",
		 "latestEvaluation":{"id":"e1","gateId":"g1","subject":{"release":"2.1"},"computedResult":"failed","verdict":"blocked","waived":false,
		  "blockingChecks":["e2e"],"checks":[{"name":"e2e","required":true,"status":"failed","members":[{"workflow":"w","status":"failed"}]}],
		  "createdAt":"2026-12-10T09:00:00Z","evaluatedAt":"2026-12-10T09:30:00Z","stale":true}},
		{"id":"g2","name":"nightly","spec":{"checks":[{"name":"smoke"}]}}
	],"hasNextPage":false}`

	out, err := FormatQualityGateList(raw, 0)

	require.NoError(t, err)
	assert.JSONEq(t, `{"qualityGates":[
		{"id":"g1","name":"release","subject":["release"],"checks":["e2e"],"updatedAt":"2026-12-10T10:00:00Z","gitOpsRunner":"prod-sync",
		 "latestEvaluation":{"id":"e1","subject":{"release":"2.1"},"verdict":"blocked","computedResult":"failed","blockingChecks":["e2e"],"stale":true,"evaluatedAt":"2026-12-10T09:30:00Z"}},
		{"id":"g2","name":"nightly","subject":[],"checks":["smoke"]}
	],"page":0,"hasMore":false}`, out)
}

// The history keeps what changed between outcomes: the verdict and each
// check's status, not the evaluation's ID and subject, which never change.
func TestFormatQualityGateEvaluationHistory(t *testing.T) {
	raw := `{"elements":[
		{"id":"e1","gateId":"g1","subject":{"release":"2.1"},"computedResult":"passed","verdict":"passed","waived":false,"blockingChecks":[],
		 "checks":[{"name":"e2e","required":true,"status":"passed","members":[{"workflow":"w","status":"passed","executionId":"x2"}]}],
		 "createdAt":"2026-12-10T09:00:00Z","evaluatedAt":"2026-12-10T11:00:00Z"},
		{"id":"e1","gateId":"g1","subject":{"release":"2.1"},"computedResult":"failed","verdict":"passed","waived":true,"blockingChecks":["e2e"],
		 "checks":[{"name":"e2e","required":true,"status":"error","error":"The pass expression is not valid.","members":[]}],
		 "createdAt":"2026-12-10T09:00:00Z","evaluatedAt":"2026-12-10T10:00:00Z"}
	],"hasNextPage":true}`

	out, err := FormatQualityGateEvaluationHistory(raw, 2)

	require.NoError(t, err)
	assert.JSONEq(t, `{"history":[
		{"verdict":"passed","computedResult":"passed","evaluatedAt":"2026-12-10T11:00:00Z","checks":[{"name":"e2e","status":"passed"}]},
		{"verdict":"passed","computedResult":"failed","waived":true,"blockingChecks":["e2e"],"evaluatedAt":"2026-12-10T10:00:00Z",
		 "checks":[{"name":"e2e","status":"error","error":"The pass expression is not valid."}]}
	],"page":2,"hasMore":true}`, out)
}

func TestFormatQualityGateEvaluationHistory_Empty(t *testing.T) {
	out, err := FormatQualityGateEvaluationHistory(`{"elements":[]}`, 0)

	require.NoError(t, err)
	assert.JSONEq(t, `{"history":[],"page":0,"hasMore":false}`, out)
}
