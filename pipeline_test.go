package main

import (
	"io/ioutil"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mockGeneratePipeline(steps []Step, plugin Plugin) (*os.File, error) {
	mockFile, _ := os.Create("pipeline.txt")
	defer mockFile.Close()

	return mockFile, nil
}

func TestUploadPipelineCallsBuildkiteAgentCommand(t *testing.T) {
	plugin := Plugin{Diff: "echo ./foo-service", Interpolation: true}
	cmd, args, err := uploadPipeline(plugin, mockGeneratePipeline)

	assert.Equal(t, "buildkite-agent", cmd)
	assert.Equal(t, []string{"pipeline", "upload", "pipeline.txt"}, args)
	assert.Equal(t, err.Error(), "command `buildkite-agent` failed: exec: \"buildkite-agent\": executable file not found in $PATH")
}

func TestUploadPipelineCallsBuildkiteAgentCommandWithInterpolation(t *testing.T) {
	plugin := Plugin{Diff: "echo ./foo-service", Interpolation: false}
	cmd, args, err := uploadPipeline(plugin, mockGeneratePipeline)

	assert.Equal(t, "buildkite-agent", cmd)
	assert.Equal(t, []string{"pipeline", "upload", "pipeline.txt", "--no-interpolation"}, args)
	assert.Equal(t, err.Error(), "command `buildkite-agent` failed: exec: \"buildkite-agent\": executable file not found in $PATH")
}

func TestUploadPipelineCancelsIfThereIsNoDiffOutput(t *testing.T) {
	plugin := Plugin{Diff: "echo"}
	cmd, args, err := uploadPipeline(plugin, mockGeneratePipeline)

	assert.Equal(t, "", cmd)
	assert.Equal(t, []string{}, args)
	assert.Equal(t, err, nil)
}

func TestUploadPipelineTriggerAllSkipsDiffAndEmitsAllWatches(t *testing.T) {
	t.Setenv("MONOREPO_DIFF_TRIGGER_ALL", "true")

	var captured []Step
	gen := func(steps []Step, plugin Plugin) (*os.File, error) {
		captured = steps
		f, _ := os.Create("pipeline.txt")
		defer f.Close()
		return f, nil
	}

	plugin := Plugin{
		Diff: "false", // would fail if executed; proves we skip diff
		Watch: []WatchConfig{
			{Paths: []string{"a/"}, Step: Step{Trigger: "svc-a"}},
			{Paths: []string{"b/"}, Step: Step{Trigger: "svc-b"}},
		},
	}

	_, _, err := uploadPipeline(plugin, gen)

	// Only error expected is from missing buildkite-agent binary, not from diff.
	require.Error(t, err)
	assert.Contains(t, err.Error(), "buildkite-agent")
	require.Len(t, captured, 2)
	assert.Equal(t, "svc-a", captured[0].Trigger)
	assert.Equal(t, "svc-b", captured[1].Trigger)
}

func TestDiff(t *testing.T) {
	want := []string{
		"services/foo/serverless.yml",
		"services/bar/config.yml",
		"ops/bar/config.yml",
		"README.md",
	}

	got, err := diff(`echo services/foo/serverless.yml
services/bar/config.yml

ops/bar/config.yml
README.md`)

	assert.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestDiffWithSubshell(t *testing.T) {
	want := []string{
		"user-service/infrastructure/cloudfront.yaml",
		"user-service/serverless.yaml",
	}
	got, err := diff("echo $(cat e2e/multiple-paths)")
	assert.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestPipelinesToTriggerGetsListOfPipelines(t *testing.T) {
	want := []string{"service-1", "service-2", "service-4"}

	watch := []WatchConfig{
		{
			Paths: []string{"watch-path-1"},
			Step:  Step{Trigger: "service-1"},
		},
		{
			Paths: []string{"watch-path-2/", "watch-path-3/", "watch-path-4"},
			Step:  Step{Trigger: "service-2"},
		},
		{
			Paths: []string{"watch-path-5"},
			Step:  Step{Trigger: "service-3"},
		},
		{
			Paths: []string{"watch-path-2"},
			Step:  Step{Trigger: "service-4"},
		},
	}

	changedFiles := []string{
		"watch-path-1/text.txt",
		"watch-path-2/.gitignore",
		"watch-path-2/src/index.go",
		"watch-path-4/test/index_test.go",
	}

	pipelines, err := stepsToTrigger(changedFiles, watch)
	assert.NoError(t, err)
	var got []string

	for _, v := range pipelines {
		got = append(got, v.Trigger)
	}

	assert.Equal(t, want, got)
}

func TestPipelinesStepsToTrigger(t *testing.T) {

	testCases := map[string]struct {
		ChangedFiles []string
		WatchConfigs []WatchConfig
		Expected     []Step
	}{
		"service-1": {
			ChangedFiles: []string{
				"watch-path-1/text.txt",
				"watch-path-2/.gitignore",
			},
			WatchConfigs: []WatchConfig{{
				Paths: []string{"watch-path-1"},
				Step:  Step{Trigger: "service-1"},
			}},
			Expected: []Step{
				{Trigger: "service-1"},
			},
		},
		"service-1-2": {
			ChangedFiles: []string{
				"watch-path-1/text.txt",
				"watch-path-2/.gitignore",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"watch-path-1"},
					Step:  Step{Trigger: "service-1"},
				},
				{
					Paths: []string{"watch-path-2"},
					Step:  Step{Trigger: "service-2"},
				},
			},
			Expected: []Step{
				{Trigger: "service-1"},
				{Trigger: "service-2"},
			},
		},
		"extension wildcard": {
			ChangedFiles: []string{
				"text.txt",
				".gitignore",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"*.txt"},
					Step:  Step{Trigger: "txt"},
				},
			},
			Expected: []Step{
				{Trigger: "txt"},
			},
		},
		"extension wildcard in subdir": {
			ChangedFiles: []string{
				"docs/text.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"docs/*.txt"},
					Step:  Step{Trigger: "txt"},
				},
			},
			Expected: []Step{
				{Trigger: "txt"},
			},
		},
		"directory wildcard": {
			ChangedFiles: []string{
				"docs/text.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"**/text.txt"},
					Step:  Step{Trigger: "txt"},
				},
			},
			Expected: []Step{
				{Trigger: "txt"},
			},
		},
		"directory and extension wildcard": {
			ChangedFiles: []string{
				"package/other.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"*/*.txt"},
					Step:  Step{Trigger: "txt"},
				},
			},
			Expected: []Step{
				{Trigger: "txt"},
			},
		},
		"double directory and extension wildcard": {
			ChangedFiles: []string{
				"package/docs/other.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"**/*.txt"},
					Step:  Step{Trigger: "txt"},
				},
			},
			Expected: []Step{
				{Trigger: "txt"},
			},
		},
		"exclude extension wildcard in subdir": {
			ChangedFiles: []string{
				"docs/text.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"!docs/*.txt"},
					Step:  Step{Trigger: "txt"},
				},
			},
			Expected: []Step{},
		},
		"exclude double directory and extension wildcard": {
			ChangedFiles: []string{
				"package/docs/other.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"!**/*.txt"},
					Step:  Step{Trigger: "txt"},
				},
			},
			Expected: []Step{},
		},
		"excluded file changed": {
			ChangedFiles: []string{
				"watch-path-1/text2.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"watch-path-1/*", "!watch-path-1/text2.txt"},
					Step:  Step{Trigger: "service-1"},
				},
			},
			Expected: []Step{},
		},
		"included and excluded files changed": {
			ChangedFiles: []string{
				"watch-path-1/text1.txt",
				"watch-path-1/text2.txt",
				"watch-path-1/text3.txt",
				"watch-path-1/text4.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"watch-path-1/*", "!watch-path-1/text2.txt"},
					Step:  Step{Trigger: "service-1"},
				},
				{
					Paths: []string{"watch-path-1/*"},
					Step:  Step{Trigger: "service-2"},
				},
			},
			Expected: []Step{
				{Trigger: "service-1"},
				{Trigger: "service-2"},
			},
		},
		"only excluded files changed": {
			ChangedFiles: []string{
				"watch-path-1/text2.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"watch-path-1/*", "!watch-path-1/text2.txt"},
					Step:  Step{Trigger: "service-1"},
				},
				{
					Paths: []string{"watch-path-1/*"},
					Step:  Step{Trigger: "service-2"},
				},
			},
			Expected: []Step{
				{Trigger: "service-2"},
			},
		},
		"included and excluded subdirectories changed": {
			ChangedFiles: []string{
				"watch-path-1/subdir1/text1.txt",
				"watch-path-1/subdir2/text2.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"watch-path-1/**", "!watch-path-1/subdir2/**"},
					Step:  Step{Trigger: "service-1"},
				},
				{
					Paths: []string{"watch-path-1/**"},
					Step:  Step{Trigger: "service-2"},
				},
			},
			Expected: []Step{
				{Trigger: "service-1"},
				{Trigger: "service-2"},
			},
		},
		"only excluded subdirectories changed": {
			ChangedFiles: []string{
				"watch-path-1/subdir2/text2.txt",
			},
			WatchConfigs: []WatchConfig{
				{
					Paths: []string{"watch-path-1/**", "!watch-path-1/subdir2/**"},
					Step:  Step{Trigger: "service-1"},
				},
				{
					Paths: []string{"watch-path-1/**"},
					Step:  Step{Trigger: "service-2"},
				},
			},
			Expected: []Step{
				{Trigger: "service-2"},
			},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			steps, err := stepsToTrigger(tc.ChangedFiles, tc.WatchConfigs)
			assert.NoError(t, err)
			assert.Equal(t, tc.Expected, steps)
		})
	}
}

func TestGeneratePipeline(t *testing.T) {
	steps := []Step{
		{
			Trigger:  "foo-service-pipeline",
			Build:    Build{Message: "build message", MetaData: map[string]string{"build_number": "123"}},
			SoftFail: true,
			Notify: []StepNotify{
				{Slack: "@adikari"},
			},
		},
		{
			Trigger: "notification-test",
			Command: "command-to-run",
			Notify: []StepNotify{
				{Basecamp: "https://basecamp-url"},
				{GithubStatus: GithubStatusNotification{Context: "my-custom-status"}},
				{Slack: "@someuser", Condition: "build.state === \"passed\""},
			},
			Concurrency:       2,
			ConcurrencyGroup:  "payments/deploy",
			ConcurrencyMethod: "eager",
		},
		{
			Group:   "my group",
			Trigger: "foo-service-pipeline",
			Build:   Build{Message: "build message"},
		},
		{
			Trigger:   "conditional-service-pipeline",
			Condition: `build.pull_request.base_branch == "main"`,
			Branches:  []string{"main", "release/*"},
		},
		{
			Trigger:  "branch-string-pipeline",
			Branches: "main",
		},
	}

	plugin := Plugin{
		Wait: true,
		Notify: []PluginNotify{
			{Email: "foo@gmail.com"},
			{Email: "bar@gmail.com"},
			{Basecamp: "https://basecamp"},
			{Webhook: "https://webhook"},
			{Slack: "@adikari"},
			{GithubStatus: GithubStatusNotification{Context: "github-context"}},
		},
		Hooks: []HookConfig{
			{Command: "echo \"hello world\""},
			{Command: "cat ./file.txt"},
		},
	}

	pipeline, err := generatePipeline(steps, plugin)

	require.NoError(t, err)
	defer os.Remove(pipeline.Name())

	got, err := ioutil.ReadFile(pipeline.Name())
	require.NoError(t, err)

	want :=
		`notify:
- email: foo@gmail.com
- email: bar@gmail.com
- basecamp_campfire: https://basecamp
- webhook: https://webhook
- slack: '@adikari'
- github_commit_status:
    context: github-context
steps:
- trigger: foo-service-pipeline
  build:
    message: build message
    meta_data:
      build_number: "123"
  soft_fail: true
  notify:
  - slack: '@adikari'
- trigger: notification-test
  command: command-to-run
  notify:
  - basecamp_campfire: https://basecamp-url
  - github_commit_status:
      context: my-custom-status
  - slack: '@someuser'
    if: build.state === "passed"
  concurrency: 2
  concurrency_group: payments/deploy
  concurrency_method: eager
- group: my group
  steps:
  - trigger: foo-service-pipeline
    build:
      message: build message
- trigger: conditional-service-pipeline
  if: build.pull_request.base_branch == "main"
  branches:
  - main
  - release/*
- trigger: branch-string-pipeline
  branches: main
- wait: null
- command: echo "hello world"
- command: cat ./file.txt
`

	assert.Equal(t, want, string(got))
}

func TestGeneratePipelineMergesStepsWithSameGroup(t *testing.T) {
	steps := []Step{
		{Group: "tests", Label: "unit", Command: "make unit"},
		{Label: "lint", Command: "make lint"},
		{Group: "deploy", Label: "staging", Command: "make staging"},
		{Group: "tests", Label: "integration", Command: "make integration"},
		{Group: "deploy", Trigger: "prod-deploy", Build: Build{Message: "deploy"}},
	}

	plugin := Plugin{
		Wait:  true,
		Hooks: []HookConfig{{Command: "echo done"}},
	}

	pipeline, err := generatePipeline(steps, plugin)

	require.NoError(t, err)
	defer os.Remove(pipeline.Name())

	got, err := ioutil.ReadFile(pipeline.Name())
	require.NoError(t, err)

	want :=
		`steps:
- group: tests
  steps:
  - label: unit
    command: make unit
  - label: integration
    command: make integration
- label: lint
  command: make lint
- group: deploy
  steps:
  - label: staging
    command: make staging
  - trigger: prod-deploy
    build:
      message: deploy
- wait: null
- command: echo done
`

	assert.Equal(t, want, string(got))
}

func TestGeneratePipelineWithNoSteps(t *testing.T) {
	steps := []Step{}

	want :=
		`steps:
- wait: null
- command: echo "hello world"
- command: cat ./file.txt
`

	plugin := Plugin{
		Wait: true,
		Hooks: []HookConfig{
			{Command: "echo \"hello world\""},
			{Command: "cat ./file.txt"},
		},
	}

	pipeline, err := generatePipeline(steps, plugin)
	require.NoError(t, err)
	defer os.Remove(pipeline.Name())

	got, err := ioutil.ReadFile(pipeline.Name())
	require.NoError(t, err)

	assert.Equal(t, want, string(got))
}
