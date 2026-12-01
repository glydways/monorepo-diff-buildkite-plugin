package main

import (
	"fmt"
	"io/ioutil"
	"os"
	"reflect"
	"strings"

	"github.com/bmatcuk/doublestar/v2"
	log "github.com/sirupsen/logrus"
	"golang.org/x/exp/slices"
	"gopkg.in/yaml.v2"
)

// WaitStep represents a Buildkite Wait Step
// https://buildkite.com/docs/pipelines/wait-step
// We can't use Step here since the value for Wait is always nil
// regardless of whether or not we want to include the key.
type WaitStep struct{}

func (WaitStep) MarshalYAML() (interface{}, error) {
	return map[string]interface{}{
		"wait": nil,
	}, nil
}

func (s Step) MarshalYAML() (interface{}, error) {
	if s.Group == "" {
		type Alias Step
		return (Alias)(s), nil
	}

	label := s.Group
	s.Group = ""
	return Group{Label: label, Steps: []Step{s}}, nil
}

func (g Group) MarshalYAML() (interface{}, error) {
	type Alias Group
	return (Alias)(g), nil
}

// groupSteps emits all steps sharing a group label as a single group step, at
// the position of the first one, since Buildkite does not merge same-label
// groups within one upload.
func groupSteps(steps []Step) []yaml.Marshaler {
	out := make([]yaml.Marshaler, 0, len(steps))
	groups := map[string]*Group{}

	for _, step := range steps {
		if step.Group == "" {
			out = append(out, step)
			continue
		}

		label := step.Group
		step.Group = ""
		if g, ok := groups[label]; ok {
			g.Steps = append(g.Steps, step)
			continue
		}

		g := &Group{Label: label, Steps: []Step{step}}
		groups[label] = g
		out = append(out, g)
	}

	return out
}

func (n PluginNotify) MarshalYAML() (interface{}, error) {
	return n, nil
}

// PipelineGenerator generates pipeline file
type PipelineGenerator func(steps []Step, plugin Plugin) (*os.File, error)

func uploadPipeline(plugin Plugin, generatePipeline PipelineGenerator) (string, []string, error) {
	var steps []Step

	if env("MONOREPO_DIFF_TRIGGER_ALL", "") == "true" {
		log.Info("MONOREPO_DIFF_TRIGGER_ALL=true — emitting every watched step, skipping diff")
		steps = make([]Step, 0, len(plugin.Watch))
		for _, w := range plugin.Watch {
			steps = append(steps, w.Step)
		}
	} else {
		diffOutput, err := diff(plugin.Diff)
		if err != nil {
			log.Fatal(err)
			return "", []string{}, err
		}

		if len(diffOutput) < 1 {
			log.Info("No changes detected. Skipping pipeline upload.")
			return "", []string{}, nil
		}

		log.Debug("Output from diff: \n" + strings.Join(diffOutput, "\n"))

		steps, err = stepsToTrigger(diffOutput, plugin.Watch)
		if err != nil {
			return "", []string{}, err
		}
	}

	pipeline, err := generatePipeline(steps, plugin)
	defer os.Remove(pipeline.Name())

	if err != nil {
		log.Error(err)
		return "", []string{}, err
	}

	cmd := "buildkite-agent"
	args := []string{"pipeline", "upload", pipeline.Name()}

	if !plugin.Interpolation {
		args = append(args, "--no-interpolation")
	}

	_, err = executeCommand("buildkite-agent", args)

	return cmd, args, err
}

func diff(command string) ([]string, error) {
	log.Infof("Running diff command: %s", command)

	output, err := executeCommand(
		env("SHELL", "bash"),
		[]string{"-c", strings.Replace(command, "\n", " ", -1)},
	)

	if err != nil {
		return nil, fmt.Errorf("diff command failed: %v", err)
	}

	return strings.Fields(strings.TrimSpace(output)), nil
}

// Remove an element from a slice by its value and return the resulting slice.
func removeByValue(s []string, value string) []string {
	result := []string{}
	for _, v := range s {
		if v != value {
			result = append(result, v)
		}
	}
	return result
}

func stepsToTrigger(files []string, watch []WatchConfig) ([]Step, error) {
	steps := []Step{}

	// Extract the includes and excludes
	for _, w := range watch {
		// Separate out excludes vs includes
		includes := []string{}
		excludes := []string{}
		for _, p := range w.Paths {
			if strings.HasPrefix(p, "!") {
				excludes = append(excludes, p)
			} else {
				includes = append(includes, p)
			}
		}

		if env("MONOREPO_DIFF_DEBUG", "") == "true" {
			fmt.Println("Exclude Patterns:\n", excludes)
		}

		include_files := []string{}
		exclude_files := []string{}
		// try to match the excludes
		if len(excludes) != 0 {
			for _, f := range files {
				for _, e := range excludes {
					// if the file has already been excluded, don't check it again.
					if env("MONOREPO_DIFF_DEBUG", "") == "true" {
						fmt.Println("Checking if this file is already in the list of excludes: ", f)
					}
					if slices.Contains(exclude_files, f) {
						if env("MONOREPO_DIFF_DEBUG", "") == "true" {
							fmt.Println("Excludes_files already contains this file, removing from include_files")
						}
						include_files = removeByValue(include_files, f)
						if env("MONOREPO_DIFF_DEBUG", "") == "true" {
							fmt.Println("Include_files: ", include_files)
						}
						break
					}

					// Strip the preceeding ! to try to match
					if strings.HasPrefix(e, "!") {
						e = e[1:]
					}
					// If the file matches an exclude, move on to the next file.
					if env("MONOREPO_DIFF_DEBUG", "") == "true" {
						fmt.Println("Checking if exclude pattern matches:")
						fmt.Println("Pattern:\n", e)
						fmt.Println("File:\n", f)
					}
					match, err := matchPath(e, f)
					if err != nil {
						return nil, err
					}
					if match {
						if env("MONOREPO_DIFF_DEBUG", "") == "true" {
							fmt.Println("Excluding file.\n", f)
						}
						exclude_files = append(exclude_files, f)
						include_files = removeByValue(include_files, f)
						if env("MONOREPO_DIFF_DEBUG", "") == "true" {
							fmt.Println("exlcued_files.\n", exclude_files)
							fmt.Println("include_files.\n", include_files)
						}
						break
					} else {
						if env("MONOREPO_DIFF_DEBUG", "") == "true" {
							fmt.Println("Pattern did not match.")
							fmt.Println("Adding file to include_files: ", f)
						}
						include_files = append(include_files, f)
					}
				}
			}
		} else {
			if env("MONOREPO_DIFF_DEBUG", "") == "true" {
				fmt.Println("Adding all files to include_files: ", files)
			}
			include_files = files
		}

		if env("MONOREPO_DIFF_DEBUG", "") == "true" {
			fmt.Println("Filtered Files:\n", include_files)
			fmt.Println("Searching for Include Patterns:\n", includes)
		}

		// Iterate over the filtered files for any matches
		for _, f := range include_files {
			for _, i := range includes {
				match, err := matchPath(i, f)
				if err != nil {
					return nil, err
				}
				// Add the step if an include was found
				if match {
					steps = append(steps, w.Step)
					if env("MONOREPO_DIFF_DEBUG", "") == "true" {
						fmt.Println("Found Match: \n", i)
						fmt.Println("Adding Step: \n", w.Step)
					}
					break
				}
			}
		}
	}

	if env("MONOREPO_DIFF_DEBUG", "") == "true" {
		fmt.Println("Matched Steps:\n", steps)
	}

	return dedupSteps(steps), nil
}

// matchPath checks if the file f matches the path p.
func matchPath(p string, f string) (bool, error) {
	// If the path contains a glob, the `doublestar.Match`
	// method is used to determine the match,
	// otherwise `strings.HasPrefix` is used.
	if strings.Contains(p, "*") {
		match, err := doublestar.Match(p, f)
		if err != nil {
			return false, fmt.Errorf("path matching failed: %v", err)
		}
		if match {
			return true, nil
		}
	}
	if strings.HasPrefix(f, p) {
		return true, nil
	}
	return false, nil
}

func dedupSteps(steps []Step) []Step {
	unique := []Step{}
	for _, p := range steps {
		duplicate := false
		for _, t := range unique {
			if reflect.DeepEqual(p, t) {
				duplicate = true
				break
			}
		}

		if !duplicate {
			unique = append(unique, p)
		}
	}

	return unique
}

func generatePipeline(steps []Step, plugin Plugin) (*os.File, error) {
	tmp, err := ioutil.TempFile(os.TempDir(), "bmrd-")
	if err != nil {
		return nil, fmt.Errorf("could not create temporary pipeline file: %v", err)
	}

	yamlSteps := groupSteps(steps)

	if plugin.Wait {
		yamlSteps = append(yamlSteps, WaitStep{})
	}

	for _, cmd := range plugin.Hooks {
		yamlSteps = append(yamlSteps, Step{Command: cmd.Command})
	}

	yamlNotify := make([]yaml.Marshaler, len(plugin.Notify))
	for i, n := range plugin.Notify {
		yamlNotify[i] = n
	}

	pipeline := map[string][]yaml.Marshaler{
		"steps": yamlSteps,
	}

	if len(yamlNotify) > 0 {
		pipeline["notify"] = yamlNotify
	}

	data, err := yaml.Marshal(&pipeline)
	if err != nil {
		return nil, fmt.Errorf("could not serialize the pipeline: %v", err)
	}

	// Disable logging in context of go tests.
	if env("TEST_MODE", "") != "true" {
		fmt.Printf("Generated Pipeline:\n%s\n", string(data))
	}

	if err = ioutil.WriteFile(tmp.Name(), data, 0644); err != nil {
		return nil, fmt.Errorf("could not write step to temporary file: %v", err)
	}

	return tmp, nil
}
