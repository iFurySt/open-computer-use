package main

import (
	"fmt"
	"strings"
	"time"
)

const (
	maxBatchSteps  = 20
	maxBatchWaitMS = 5000
)

var batchStepTools = []string{"click", "hover", "type_text", "press_key", "set_value", "select_text", "scroll", "drag", "perform_secondary_action", "wait"}

type batchStep struct {
	tool string
	args map[string]any
	wait time.Duration
}

// parseBatchSteps validates every step before any of them runs.
func parseBatchSteps(app string, raw any) ([]batchStep, error) {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil, fmt.Errorf("actions must be a non-empty array of steps")
	}
	if len(items) > maxBatchSteps {
		return nil, fmt.Errorf("actions has %d steps; at most %d are allowed", len(items), maxBatchSteps)
	}
	steps := make([]batchStep, 0, len(items))
	for index, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("step %d must be an object with a tool", index+1)
		}
		tool, _ := object["tool"].(string)
		if !containsString(batchStepTools, tool) {
			return nil, fmt.Errorf("step %d: tool must be one of %s", index+1, strings.Join(batchStepTools, ", "))
		}
		if other, ok := object["app"].(string); ok && other != "" && !strings.EqualFold(other, app) {
			return nil, fmt.Errorf("step %d names app %q; every step acts on %q", index+1, other, app)
		}
		args := map[string]any{}
		for key, value := range object {
			if key != "tool" {
				args[key] = value
			}
		}
		args["app"] = app
		step := batchStep{tool: tool, args: args}
		if tool == "wait" {
			ms := optionalFloat(object, "ms")
			if ms == nil || *ms < 0 || *ms > maxBatchWaitMS {
				return nil, fmt.Errorf("step %d: wait needs ms between 0 and %d", index+1, maxBatchWaitMS)
			}
			step.wait = time.Duration(*ms) * time.Millisecond
		}
		steps = append(steps, step)
	}
	return steps, nil
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// performActions runs steps in order against the observation made before the call: element indexes and
// screenshot coordinates keep the meaning they had there. Only the last action observes the window again.
// The first failure stops the batch; steps before it were delivered and are never repeated.
func (s *service) performActions(app string, raw any) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	steps, err := parseBatchSteps(app, raw)
	if err != nil {
		return textResult(err.Error(), true)
	}
	start := s.currentSnapshot(app)
	if start == nil {
		return textResult("No app state is available for "+app+". Run get_app_state before action tools.", true)
	}
	last := -1
	for index, step := range steps {
		if step.tool != "wait" {
			last = index
		}
	}
	if last < 0 {
		return textResult("actions has no step other than wait", true)
	}

	var report []string
	var final toolCallResult
	for index, step := range steps {
		label := fmt.Sprintf("Step %d %s", index+1, step.tool)
		if step.tool == "wait" {
			time.Sleep(step.wait)
			report = append(report, fmt.Sprintf("%s: waited %d ms.", label, step.wait.Milliseconds()))
			continue
		}
		// Every step resolves its element_index and coordinates against the starting observation.
		s.rememberSnapshot(app, start)
		s.skipObservation = index != last
		result := s.callTool(step.tool, step.args)
		s.skipObservation = false
		text := ""
		if len(result.Content) > 0 {
			text = result.Content[0].Text
		}
		if result.IsError {
			s.invalidateSnapshot(app)
			report = append(report, fmt.Sprintf("%s failed: %s", label, text))
			if index > 0 {
				report = append(report, fmt.Sprintf("Steps 1-%d were delivered. The remaining steps were not run.", index))
			} else {
				report = append(report, "No step was delivered.")
			}
			report = append(report, "Run get_app_state before continuing.")
			return textResult(strings.Join(report, "\n"), true)
		}
		if index != last {
			report = append(report, label+": "+text)
			continue
		}
		final = result
		report = append(report, label+": done.")
	}
	final.Content[0].Text = strings.Join(report, "\n") + "\n\n" + final.Content[0].Text
	return final
}
