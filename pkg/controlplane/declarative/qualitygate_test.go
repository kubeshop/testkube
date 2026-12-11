package declarative

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	commonv1 "github.com/kubeshop/testkube/api/common/v1"
	qualitygatesv1 "github.com/kubeshop/testkube/api/qualitygates/v1alpha1"
	"github.com/kubeshop/testkube/pkg/expressions"
)

func newQualityGate(name string, spec qualitygatesv1.QualityGateSpec) *qualitygatesv1.QualityGate {
	return &qualitygatesv1.QualityGate{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: spec}
}

func workflowCheck(name, workflow string) qualitygatesv1.QualityGateCheck {
	return qualitygatesv1.QualityGateCheck{Name: name, WorkflowRef: &qualitygatesv1.QualityGateWorkflowRef{Name: workflow}}
}

func TestQualityGateKind(t *testing.T) {
	kind, ok := LookupName("qualitygates")
	require.True(t, ok)
	assert.Equal(t, qualitygatesv1.QualityGateKind, kind.Kind)
	assert.Equal(t, qualitygatesv1.QualityGateResource, kind.Resource)
	assert.Equal(t, ScopeEnvironment, kind.Scope)
	looked, err := LookupKind("qualitygates.testkube.io/v1alpha1", "QualityGate")
	require.NoError(t, err)
	assert.Equal(t, kind.Resource, looked.Resource)

	g := newQualityGate("release", qualitygatesv1.QualityGateSpec{Checks: []qualitygatesv1.QualityGateCheck{workflowCheck("e2e", "cloud-ui-e2e")}})
	g.Status = commonv1.ControlPlaneResourceStatus{ID: "abc"}
	g.ResourceVersion = "3"
	prepared, err := PrepareForApply(g)
	require.NoError(t, err)
	assert.Empty(t, prepared.(*qualitygatesv1.QualityGate).Status)
	assert.Empty(t, prepared.GetResourceVersion())
	assert.Equal(t, "abc", StatusOf(g).ID)

	payload, err := ApplyPayload(g)
	require.NoError(t, err)
	assert.JSONEq(t, `{"apiVersion":"qualitygates.testkube.io/v1alpha1","kind":"QualityGate","metadata":{"name":"release"},"spec":{"checks":[{"name":"e2e","workflowRef":{"name":"cloud-ui-e2e"}}]}}`, string(payload))
}

// A gate is normalized to what the Control Plane exports, so an export applies
// without a diff: every check says whether it is required, and an empty
// subject, where, decisions, inputs or approvers list is left out.
func TestNormalize_QualityGateDefaults(t *testing.T) {
	manual := qualitygatesv1.QualityGateCheck{
		Name:     "signoff",
		Required: ptr.To(false),
		Manual: &qualitygatesv1.QualityGateManualCheck{
			Inputs:    map[string]qualitygatesv1.QualityGateManualInput{},
			Approvers: []qualitygatesv1.QualityGateCollaborator{},
		},
	}
	g := newQualityGate("release", qualitygatesv1.QualityGateSpec{
		Subject:   []string{},
		Where:     &qualitygatesv1.QualityGateWhere{Tags: map[string]string{}},
		Checks:    []qualitygatesv1.QualityGateCheck{workflowCheck("e2e", "cloud-ui-e2e"), manual},
		Decisions: &qualitygatesv1.QualityGateDecisions{},
	})
	require.NoError(t, Normalize(g))

	assert.Nil(t, g.Spec.Subject)
	assert.Nil(t, g.Spec.Where)
	assert.Nil(t, g.Spec.Decisions)
	assert.Equal(t, ptr.To(true), g.Spec.Checks[0].Required, "a check is required unless it says otherwise")
	assert.Equal(t, ptr.To(false), g.Spec.Checks[1].Required)
	assert.Nil(t, g.Spec.Checks[1].Manual.Inputs)
	assert.Nil(t, g.Spec.Checks[1].Manual.Approvers)
}

// Checks keep their order, which is the order the dashboard shows them in.
func TestNormalize_QualityGateKeepsCheckOrder(t *testing.T) {
	g := newQualityGate("release", qualitygatesv1.QualityGateSpec{Checks: []qualitygatesv1.QualityGateCheck{
		workflowCheck("zeta", "z"), workflowCheck("alpha", "a"),
	}})
	require.NoError(t, Normalize(g))
	assert.Equal(t, "zeta", g.Spec.Checks[0].Name)
	assert.Equal(t, "alpha", g.Spec.Checks[1].Name)
}

func TestNormalize_QualityGateLimits(t *testing.T) {
	cases := map[string]struct {
		spec qualitygatesv1.QualityGateSpec
		name string
		want string
	}{
		"name too long": {
			name: strings.Repeat("a", 64),
			spec: qualitygatesv1.QualityGateSpec{Checks: []qualitygatesv1.QualityGateCheck{workflowCheck("e2e", "e2e")}},
			want: "metadata.name: Too long",
		},
		"no checks": {
			spec: qualitygatesv1.QualityGateSpec{},
			want: "spec.checks: Required value",
		},
		"too many subject keys": {
			spec: qualitygatesv1.QualityGateSpec{
				Subject: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"},
				Checks:  []qualitygatesv1.QualityGateCheck{workflowCheck("e2e", "e2e")},
			},
			want: "spec.subject: Too many: 11",
		},
		"pass too long": {
			spec: qualitygatesv1.QualityGateSpec{Checks: []qualitygatesv1.QualityGateCheck{{
				Name:        "e2e",
				WorkflowRef: &qualitygatesv1.QualityGateWorkflowRef{Name: "e2e"},
				Pass:        strings.Repeat("1", 1001),
			}}},
			want: "spec.checks[0].pass: Too long",
		},
		"both name and selector": {
			spec: qualitygatesv1.QualityGateSpec{Checks: []qualitygatesv1.QualityGateCheck{{
				Name: "e2e",
				WorkflowRef: &qualitygatesv1.QualityGateWorkflowRef{
					Name:     "e2e",
					Selector: &qualitygatesv1.QualityGateLabelSelector{MatchLabels: map[string]string{"a": "b"}},
				},
			}}},
			want: "spec.checks[0].workflowRef.selector: Forbidden: set only one of name and selector",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			gateName := tc.name
			if gateName == "" {
				gateName = "release"
			}
			err := Normalize(newQualityGate(gateName, tc.spec))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// A pass is checked without running it, so a constant call costs nothing however much it would
// ask for. int("abc") fails when run: a check that ran the expression would refuse it.
func TestNormalize_QualityGatePassIsNotRun(t *testing.T) {
	_, err := expressions.Compile(`int("abc") == 0`)
	require.Error(t, err, "precondition: running the call fails")

	gate := newQualityGate("release", qualitygatesv1.QualityGateSpec{
		Checks: []qualitygatesv1.QualityGateCheck{{
			Name:        "unit",
			WorkflowRef: &qualitygatesv1.QualityGateWorkflowRef{Name: "unit-tests"},
			Pass:        `int("abc") == 0 && execution.status == "passed"`,
		}},
	})
	assert.NoError(t, Normalize(gate))
}

// eval, map and filter compile a string when they run: what it reads is checked as the rest of the
// pass is, and a string built at run time, which cannot be checked, is refused.
func TestNormalize_QualityGatePassReadsInStrings(t *testing.T) {
	cases := map[string]string{
		`eval("secrets.token != ''")`:                                  `reads "secrets"`,
		`len(map(list(1), "env.FOO")) > 0`:                             `reads "env"`,
		`len(filter(executions, "_.value.passed && config.x")) > 0`:    `reads "config"`,
		`eval("secrets." + "token")`:                                   "fixed string",
		`len(map(executions, "_.value.status")) > 0`:                   "map() is not one of",
		`len(filter(executions, "_.value.passed")) == len(executions)`: "",
		`len(executions.*.status) > 0`:                                 "",
		// The check uses a selector, so it may not read execution, which the spread would hide.
		`len(map([[1], "execution.status"]...)) > 0`: "spread",
	}
	for pass, want := range cases {
		t.Run(pass, func(t *testing.T) {
			gate := newQualityGate("release", qualitygatesv1.QualityGateSpec{
				Checks: []qualitygatesv1.QualityGateCheck{{
					Name:        "unit",
					WorkflowRef: &qualitygatesv1.QualityGateWorkflowRef{Selector: &qualitygatesv1.QualityGateLabelSelector{MatchLabels: map[string]string{"suite": "unit"}}},
					Pass:        pass,
				}},
			})
			err := Normalize(gate)
			if want == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), want)
		})
	}
}

// An integer input's default and enum values are compared with its bounds as integers: as
// float64, 9007199254740993 and 9007199254740992 are the same number.
func TestNormalize_QualityGateIntegerBeyondFloatPrecision(t *testing.T) {
	const maximum = int64(9007199254740992) // 2^53
	cases := map[string]struct {
		value string
		want  string
	}{
		"the maximum":           {value: "9007199254740992"},
		"one above the maximum": {value: "9007199254740993", want: "above the maximum"},
		"one below the minimum": {value: "-9007199254740993", want: "below the minimum"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			gate := newQualityGate("release", qualitygatesv1.QualityGateSpec{
				Checks: []qualitygatesv1.QualityGateCheck{{
					Name: "signoff",
					Manual: &qualitygatesv1.QualityGateManualCheck{Inputs: map[string]qualitygatesv1.QualityGateManualInput{
						"count": {
							Type:    qualitygatesv1.ManualInputTypeInteger,
							Minimum: ptr.To(-maximum),
							Maximum: ptr.To(maximum),
							Default: ptr.To(tc.value),
						},
					}},
				}},
			})
			err := Normalize(gate)
			if tc.want == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// A pass calls only the functions whose cost its own length bounds: range and jq can ask for
// unbounded memory or time when the Control Plane evaluates the gate, inside an eval string too.
func TestNormalize_QualityGatePassFunctions(t *testing.T) {
	cases := map[string]string{
		`len(range(1000000000000)) > 0 && execution.status == "passed"`:                    "range() is not one of",
		`eval("len(range(1000000000000)) > 0")`:                                            "range() is not one of",
		`len(jq(execution, "[range(1000000000000)]")) > 0`:                                 "jq() is not one of",
		`relpath("a") == "a"`:                                                              "relpath() is not one of",
		`len(filter(executions, "string(_.value.status) == 'passed'")) == len(executions)`: "",
		`execution.status == "passed" && float(execution.outputs.x) > 0.5`:                 "",
	}
	for pass, want := range cases {
		t.Run(pass, func(t *testing.T) {
			gate := newQualityGate("release", qualitygatesv1.QualityGateSpec{
				Checks: []qualitygatesv1.QualityGateCheck{{
					Name:        "unit",
					WorkflowRef: &qualitygatesv1.QualityGateWorkflowRef{Name: "unit-tests"},
					Pass:        pass,
				}},
			})
			err := Normalize(gate)
			if want == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), want)
		})
	}
}

// Every function a pass may call is one the expressions library has, so the list names nothing
// that would fail when the gate is evaluated.
func TestQualityGatePassFunctionsExist(t *testing.T) {
	for _, fn := range qualityGatePassFunctions {
		assert.True(t, expressions.IsStdFunction(fn), fn)
	}
}

// A pass stays in the subset whose values never grow past a small multiple of what it reads,
// because the Control Plane runs it on every evaluation: no function that escapes, repeats or
// makes values (tojson, map, split, join), filter reading only its item without going through a
// list again, _wc given only a path, and a bounded number of joins: each + and each argument of
// string() or hash() after the first.
func TestNormalize_QualityGatePassDoesNotExpand(t *testing.T) {
	nested := `"\""`
	for range 32 {
		nested = "tojson(" + nested + ")"
	}
	cases := map[string]string{
		"len(" + nested + ") > 0": "tojson() is not one of",
		`len(map(map(list("a"), "_.value + _.value"), "_.value + _.value")) > 0`: "map() is not one of",
		`len(join(split(execution.name, ""), "xxxxxxxx")) > 0`:                   "split() is not one of",
		`eval("true")`: "eval() is not one of",
		`len(filter(executions, "_.value.status == execution.status")) > 0`:           "may read only its item",
		`len(filter(executions, "len(filter(_.value.steps, '_.value.ok')) > 0")) > 0`: "goes through a list again",
		`len(filter(executions, "len(_.value.steps.*.ok) > 0")) > 0`:                  "goes through a list again",
		`len(_wc(executions, "_.value.name + _.value.name")) > 0`:                     "_wc() takes only a path",
		strings.Repeat(`execution.name + `, 17) + `"" != ""`:                          "joins values 17 times",
		// string() and hash() join their arguments, so each after the first counts as a +.
		"hash(string(executions" + strings.Repeat(", executions", 17) + `)) != ""`:                    "joins values 17 times",
		"hash(executions" + strings.Repeat(", executions", 17) + `) != ""`:                            "joins values 17 times",
		`string(executions, executions) + "" + "" != ""` + strings.Repeat(` + ""`, 14):                "joins values 17 times",
		`len(filter(executions, "string(_.value` + strings.Repeat(", _.value", 17) + `) != ''")) > 0`: "joins values 17 times",
		// Inside the subset.
		strings.Repeat(`execution.name + `, 16) + `"" != ""`:                                       "",
		"string(executions" + strings.Repeat(", executions", 16) + `) != ""`:                       "",
		`len(filter(executions, "_.value.status == 'passed' && _.value.name != ''")) > 0`:          "",
		`string(execution.status) == "passed" && hash(execution.name) != "" && trim(" a ") == "a"`: "",
		`at(executions, 0).status == "passed" && any(execution.status, "x") == "passed"`:           "",
		`len(executions.*.status) == int(floor(1.5))`:                                              "",
	}
	for pass, want := range cases {
		t.Run(pass, func(t *testing.T) {
			gate := newQualityGate("release", qualitygatesv1.QualityGateSpec{
				Checks: []qualitygatesv1.QualityGateCheck{{
					Name:        "unit",
					WorkflowRef: &qualitygatesv1.QualityGateWorkflowRef{Name: "unit-tests"},
					Pass:        pass,
				}},
			})
			err := Normalize(gate)
			if want == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), want)
		})
	}
}
