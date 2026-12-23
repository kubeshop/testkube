package orchestration

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/constants"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/data"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/obfuscator"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/output"
	"github.com/kubeshop/testkube/pkg/controlplaneclient"
	"github.com/kubeshop/testkube/pkg/credentials"
	"github.com/kubeshop/testkube/pkg/executiondata"
)

func TestSetup(t *testing.T) {
	// Read the test data from files
	rawConfig, err := os.ReadFile("testdata/config.json")
	require.NoError(t, err)
	rawSignature, err := os.ReadFile("testdata/signature.json")
	require.NoError(t, err)
	rawSpec, err := os.ReadFile("testdata/spec.json")
	require.NoError(t, err)

	// Set the environment variables and defer their cleanup
	assert.NoError(t, os.Setenv("_03_TKI_C", string(rawConfig)))
	t.Cleanup(func() {
		assert.NoError(t, os.Unsetenv("_03_TKI_C"))
	})
	assert.NoError(t, os.Setenv("_03_TKI_G", string(rawSignature)))
	t.Cleanup(func() {
		assert.NoError(t, os.Unsetenv("_03_TKI_G"))
	})
	assert.NoError(t, os.Setenv("_01_TKI_I", string(rawSpec)))
	t.Cleanup(func() {
		assert.NoError(t, os.Unsetenv("_01_TKI_I"))
	})
	assert.NoError(t, os.Setenv("_04_TKI_R_R_C", "128m"))
	t.Cleanup(func() {
		assert.NoError(t, os.Unsetenv("_04_TKI_R_R_C"))
	})
	assert.NoError(t, os.Setenv("_04_TKI_R_R_M", "1024"))
	t.Cleanup(func() {
		assert.NoError(t, os.Unsetenv("_04_TKI_R_R_M"))
	})
	assert.NoError(t, os.Setenv("_04_TKI_R_L_C", "256m"))
	t.Cleanup(func() {
		assert.NoError(t, os.Unsetenv("_04_TKI_R_L_C"))
	})
	assert.NoError(t, os.Setenv("_04_TKI_R_L_M", "2048"))
	t.Cleanup(func() {
		assert.NoError(t, os.Unsetenv("_04_TKI_R_L_M"))
	})

	// Create a new setup instance
	setup := newSetup()
	setup.initialize()
	setup.UseBaseEnv()

	// Validate the data gets loaded correctly
	config := setup.GetInternalConfig()
	assert.Equal(t, "k6-sample", config.Workflow.Name)
	signature := setup.GetSignature()
	assert.Len(t, signature, 2)
	resources := setup.GetContainerResources()
	assert.Equal(t, "1024", resources.Requests.Memory)
	assert.Equal(t, "128m", resources.Requests.CPU)
	assert.Equal(t, "2048", resources.Limits.Memory)
	assert.Equal(t, "256m", resources.Limits.CPU)
}

func TestGetSensitiveWords(t *testing.T) {
	t.Run("keeps a short word added at runtime", func(t *testing.T) {
		// This set is the only thing deciding whether a step output may be published, so
		// dropping a word for being short would publish the credential it stands for
		// verbatim into the execution record - and mask it nowhere in the logs either.
		// Production sets the minimum to 4, which must not reach these words.
		setup := newSetup()
		setup.SetSensitiveWordMinimumLength(4)
		setup.AddSensitiveWords("a", "abc", "s3cr3t-value")

		words := setup.GetSensitiveWords()
		assert.Contains(t, words, "s3cr3t-value")
		assert.Contains(t, words, "abc", "a three-character credential is still a credential")
		assert.Contains(t, words, "a")
	})

	t.Run("a short output value is withheld from the record", func(t *testing.T) {
		// The end of the path the previous case guards: a short credential written to the
		// outputs directory must not leave the workflow.
		setup := newSetup()
		setup.SetSensitiveWordMinimumLength(4)
		setup.AddSensitiveWords("ab")

		publishable, withheld := data.PartitionSensitiveOutputs(
			map[string]string{"token": "ab", "count": "42"}, setup.GetSensitiveValues())
		assert.Equal(t, map[string]string{"count": "42"}, publishable)
		assert.Equal(t, []string{"token"}, withheld)
	})
}

// Masking and classification read different sets. A value too short to mask usefully in
// the logs is still a secret that may not be published into the execution record, where
// another workflow could read it back through execution().outputs.
func TestGetSensitiveValues_EnvironmentSecrets(t *testing.T) {
	keepProcessEnv(t)

	os.Clearenv()
	require.NoError(t, os.Setenv("_01S_TOKEN", "ab"))
	require.NoError(t, os.Setenv("_01S_PASSWORD", "long-enough"))

	setup := newSetup()
	setup.initialize()
	setup.SetSensitiveWordMinimumLength(4)
	require.NoError(t, setup.UseEnv(context.Background(), "01"))

	t.Run("masking skips a value too short to mask usefully", func(t *testing.T) {
		words := setup.GetSensitiveWords()
		assert.Contains(t, words, "long-enough")
		assert.NotContains(t, words, "ab")
	})

	t.Run("classification keeps it", func(t *testing.T) {
		values := setup.GetSensitiveValues()
		assert.Contains(t, values, "long-enough")
		assert.Contains(t, values, "ab")
	})

	t.Run("so a short environment secret is withheld from the record", func(t *testing.T) {
		publishable, withheld := data.PartitionSensitiveOutputs(
			map[string]string{"token": "ab", "greeting": "hello"}, setup.GetSensitiveValues())
		assert.Equal(t, map[string]string{"greeting": "hello"}, publishable)
		assert.Equal(t, []string{"token"}, withheld)
	})
}

// A computed environment variable is resolved and installed by UseEnv, which no later
// guard inspects - the command guard only sees arguments. So a withheld output reaching
// a variable has to stop the step here, rather than arrive at the tool as its value.
func TestUseEnv_WithheldOutput(t *testing.T) {
	keepProcessEnv(t)

	marker := executiondata.WithheldMarker("producer", "token")

	t.Run("a computed variable resolving to a marker stops the step", func(t *testing.T) {
		require.NoError(t, os.Setenv("_01C_TOKEN", marker))
		require.NoError(t, os.Setenv("_01C_GREETING", "hello"))

		setup := newSetup()
		setup.initialize()

		err := setup.UseEnv(context.Background(), "01")
		require.Error(t, err)
		assert.ErrorContains(t, err, `the "TOKEN" environment variable`)
		assert.ErrorContains(t, err, "was not published outside the workflow that produced it")
		assert.ErrorContains(t, err, marker)
		assert.Empty(t, os.Getenv("TOKEN"), "the marker must not reach the environment")
	})

	t.Run("a plain variable holding a marker stops the step too", func(t *testing.T) {
		// A step that spawns workers resolves their specification itself, so the marker
		// reaches the worker as a literal rather than as something to compute.
		os.Clearenv()
		require.NoError(t, os.Setenv("_02_TOKEN", marker))

		setup := newSetup()
		setup.initialize()

		err := setup.UseEnv(context.Background(), "02")
		require.Error(t, err)
		assert.ErrorContains(t, err, `the "TOKEN" environment variable`)
		assert.Empty(t, os.Getenv("TOKEN"), "the marker must not reach the environment")
	})
}

// The token an identity_token() variable resolves to only exists at runtime, so UseEnv
// is the one place that can mark it sensitive. Without that, the token would be printed
// in the logs and could be published as a step output.
func TestUseEnv_IdentityToken(t *testing.T) {
	keepProcessEnv(t)
	originalStd := output.Std
	t.Cleanup(func() {
		output.Std = originalStd
		data.ClearState()
	})

	const token = "eyJhbGciOiJSUzI1NiJ9.fake-identity-token.signature"
	ctrl := gomock.NewController(t)
	client := controlplaneclient.NewMockClient(ctrl)
	client.EXPECT().
		GetIdentityToken(gomock.Any(), "env-id", "exec-id", "sts.amazonaws.com").
		Return(token, nil).
		Times(1)

	var logs bytes.Buffer
	output.Std = output.NewStream(&logs)

	os.Clearenv()
	require.NoError(t, os.Setenv("_01C_AWS_WEB_IDENTITY_TOKEN", `{{ identity_token("sts.amazonaws.com") }}`))

	setup := newSetup()
	setup.initialize()
	setup.SetSensitiveWordMinimumLength(4)
	setup.identityTokens = credentials.NewIdentityTokenRepository(func() controlplaneclient.Client {
		return client
	}, "env-id", "exec-id")
	require.NoError(t, setup.UseEnv(context.Background(), "01"))

	t.Run("installs the minted token", func(t *testing.T) {
		assert.Equal(t, token, os.Getenv("AWS_WEB_IDENTITY_TOKEN"))
	})

	t.Run("masks it in the logs", func(t *testing.T) {
		output.Std.Printf("token: %s\n", os.Getenv("AWS_WEB_IDENTITY_TOKEN"))
		output.Std.Flush()
		assert.NotContains(t, logs.String(), token)
		assert.Contains(t, logs.String(), "token: *****")
	})

	t.Run("tracks it as a sensitive word and value", func(t *testing.T) {
		assert.Contains(t, setup.GetSensitiveWords(), token)
		assert.Contains(t, setup.GetSensitiveValues(), token)
	})
}

// A step can save a resolved token as an output that a later container reads. That container runs its own init
// process, so the token is sensitive there only if the state says so.
func TestRuntimeSensitiveWords_NextContainer(t *testing.T) {
	const token = "eyJhbGciOiJSUzI1NiJ9.fake-identity-token.signature"
	originalStd := output.Std
	t.Cleanup(func() {
		output.Std = originalStd
		data.ClearState()
	})
	data.ClearState()
	output.Std = output.NewStream(&bytes.Buffer{})

	resolving := newSetup()
	resolving.AddRuntimeSensitiveWords(token)
	require.Equal(t, []string{token}, data.GetState().GetSensitiveValues())

	next := newSetup()
	next.SetSensitiveWordMinimumLength(4)
	require.NotContains(t, next.GetSensitiveValues(), token)
	next.RestoreRuntimeSensitiveWords()

	t.Run("masks it in the logs", func(t *testing.T) {
		var logs bytes.Buffer
		stream := output.NewStream(&logs)
		stream.SetSensitiveWords(next.GetSensitiveWords())
		stream.Printf("token: %s\n", token)
		stream.Flush()
		assert.NotContains(t, logs.String(), token)
	})

	t.Run("withholds an output holding it", func(t *testing.T) {
		publishable, withheld := data.PartitionSensitiveOutputs(map[string]string{"token": token}, next.GetSensitiveValues())
		assert.Empty(t, publishable)
		assert.Equal(t, []string{"token"}, withheld)
	})
}

func TestSetupInitialize_TableDriven(t *testing.T) {
	tests := []struct {
		name              string
		envVars           map[string]string
		expectedEnvGroups map[string]map[string]string
	}{
		{
			name:    "validate expected env groups",
			envVars: map[string]string{"_00_TKI_N": "node1", "_04_TKI_R_R_C": "123m"},
			expectedEnvGroups: map[string]map[string]string{
				"00": {"TKI_N": "node1"},
				"04": {"TKI_R_R_C": "123m"},
			},
		},
	}

	// Now we do sub-tests to verify each entry
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for envName, envValue := range tc.envVars {
				assert.NoError(t, os.Setenv(envName, envValue))
			}
			t.Cleanup(func() {
				for envName := range tc.envVars {
					assert.NoError(t, os.Unsetenv(envName))
				}
			})

			setup := newSetup()
			setup.initialize()

			assert.Equal(t, tc.expectedEnvGroups, setup.envGroups)
		})
	}
}

func TestUseEnv_StepValues(t *testing.T) {
	keepProcessEnv(t)
	t.Cleanup(data.ClearState)

	tests := []struct {
		name string
		expr string
		want string
	}{
		{name: "an output of an earlier step", expr: "{{ step.produce.outputs.word }}", want: "hello"},
		{name: "an output with shell text stays one literal value", expr: "{{ step.produce.outputs.untrusted }}", want: `go"; $(id) #`},
		{name: "the status of an earlier step", expr: "{{ step.produce.status }}", want: "timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data.ClearState()
			timeout := constants.StepStatusTimeout
			step := data.GetState().GetStep("rproduce")
			step.Id = "produce"
			step.Status = &timeout
			data.GetState().SetStepOutput("produce", "word", "hello")
			data.GetState().SetStepOutput("produce", "untrusted", `go"; $(id) #`)
			t.Setenv("_01C_VALUE", tt.expr)

			setup := newSetup()
			setup.initialize()
			require.NoError(t, setup.UseEnv(context.Background(), "01"))
			assert.Equal(t, tt.want, os.Getenv("VALUE"))
		})
	}
}

// keepProcessEnv puts the whole process environment back after the test. UseEnv clears the
// environment, so t.Setenv is not sufficient: it restores only the keys that it set.
func keepProcessEnv(t *testing.T) {
	t.Helper()
	original := os.Environ()
	t.Cleanup(func() {
		os.Clearenv()
		for _, item := range original {
			key, value, _ := strings.Cut(item, "=")
			assert.NoError(t, os.Setenv(key, value))
		}
	})
}

func TestAppendSensitiveForms(t *testing.T) {
	key := "-----BEGIN KEY-----\r\nMIIEvQIBADANBg\n  abc\n-----END KEY-----\n"
	lines := "-----BEGIN KEY-----\nMIIEvQIBADANBg\n  abc\n-----END KEY-----"
	tests := map[string]struct {
		log  string
		want string
	}{
		"masks the value as it is": {log: key, want: "*"},
		"masks the value in AI Agent text, with the prefix after each line": {log: "│ " + strings.ReplaceAll(lines, "\n", "\n│ ") + "\n", want: "│ *\n"},
		"masks the value in a step line, with each line break as \\n":       {log: "failed: " + strings.ReplaceAll(lines, "\n", `\n`) + `\n`, want: "failed: *"},
		"masks each line of at least four characters after another change":  {log: strings.ReplaceAll(lines, "\n", "\n> "), want: "*\n> *\n>   abc\n> *"},
		"masks a value with no line break only as it is":                    {log: "token-123 token-12", want: "* token-12"},
		"masks a value on one line without its hidden characters":           {log: "token-456", want: "*"},
		"masks a multiline value without its hidden characters":             {log: "│ line-one\n│ line-two\n", want: "│ *\n"},
		"adds no form without hidden characters below the minimum length":   {log: "ab", want: "ab"},
	}
	words := appendSensitiveForms([]string{key, "token-123", "\ufefftoken-456", "line-one\u200b\nline-two", "\u200bab"}, 4)
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o := obfuscator.New(&out, obfuscator.FullReplace("*"), words)
			_, err := o.Write([]byte(tt.log))
			require.NoError(t, err)
			require.NoError(t, o.Flush())
			assert.Equal(t, tt.want, out.String())
		})
	}
}
