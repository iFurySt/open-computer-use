package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The first time an agent observes an app, the user approves it for this session, always, or denies it. "Always"
// is kept in a plain text file, one process name per line, which is also how users of clients that cannot show a
// prompt approve apps. Terminals, password managers, Windows Security and sign-in prompts are refused by the
// runtime before this gate is reached.
const approvalPromptTimeout = 100 * time.Second

type appApprovals struct {
	mu      sync.Mutex
	path    string
	session map[string]string // process name -> "allow" or "deny", for this server's lifetime
	// ask shows the approval prompt; nil when the client cannot show one. prompt is the client's prompt, used as
	// ask once the client says it can show forms.
	ask    func(message string, schema map[string]any) (map[string]any, error)
	prompt func(message string, schema map[string]any) (map[string]any, error)
}

func appApprovalsEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OPEN_COMPUTER_USE_APP_APPROVALS"))) {
	case "0", "false", "no", "off":
		return false
	}
	return true
}

func approvalsFilePath() string {
	if path := strings.TrimSpace(os.Getenv("OPEN_COMPUTER_USE_APPROVALS_FILE")); path != "" {
		return path
	}
	directory, err := os.UserConfigDir()
	if err != nil {
		directory = "."
	}
	return filepath.Join(directory, "open-computer-use", "approved-apps.txt")
}

func newAppApprovals(path string) *appApprovals {
	return &appApprovals{path: path, session: map[string]string{}}
}

func approvalKey(processName string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(processName)), ".exe")
}

func (a *appApprovals) fileAllows(key string) bool {
	data, err := os.ReadFile(a.path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") && approvalKey(line) == key {
			return true
		}
	}
	return false
}

func (a *appApprovals) remember(key string) error {
	if err := os.MkdirAll(filepath.Dir(a.path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	if info, statErr := file.Stat(); statErr == nil && info.Size() == 0 {
		if _, err := file.WriteString("# Apps open-computer-use may observe and control without asking, one process name per line.\n"); err != nil {
			return err
		}
	}
	_, err = file.WriteString(key + "\n")
	return err
}

// check returns "" when the app may be used, or why it may not.
func (a *appApprovals) check(processName, windowTitle string) string {
	key := approvalKey(processName)
	if key == "" {
		return "The app's process could not be identified, so it cannot be approved. Nothing was returned from it."
	}
	a.mu.Lock()
	decision := a.session[key]
	a.mu.Unlock()
	switch decision {
	case "allow":
		return ""
	case "deny":
		return fmt.Sprintf("The user denied access to %s for this session. Nothing was returned from it.", key)
	}
	if a.fileAllows(key) {
		return ""
	}
	if a.ask == nil {
		return fmt.Sprintf("open-computer-use asks the user before it uses an app for the first time, and this client cannot show that prompt. Nothing was returned from %s. To allow it, the user adds the line %q to %s.", key, key, a.path)
	}
	name := key + ".exe"
	if title := strings.TrimSpace(windowTitle); title != "" && !strings.EqualFold(title, key) {
		name = fmt.Sprintf("%s (%s.exe)", title, key)
	}
	result, err := a.ask(
		fmt.Sprintf("An AI agent wants to see and control %s through open-computer-use.", name),
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"decision": map[string]any{
					"type":  "string",
					"title": "Access to " + key,
					// Hosts that show only Approve/Decline (T3 Code) answer Approve with the value "allow".
					"enum":      []string{"allow", "always", "deny"},
					"enumNames": []string{"Allow for this session", "Always allow", "Deny"},
				},
			},
			"required": []string{"decision"},
		},
	)
	// Some hosts dismiss prompts without showing them, so every unanswered prompt also names the file.
	viaFile := fmt.Sprintf(" If no prompt appeared, the user can allow it by adding the line %q to %s.", key, a.path)
	if err != nil {
		if errors.Is(err, errClientRequestTimedOut) {
			return fmt.Sprintf("The user did not answer the approval prompt for %s in time. Nothing was returned from it.", key) + viaFile
		}
		return fmt.Sprintf("The approval prompt for %s could not be completed (%v). Nothing was returned from it.", key, err) + viaFile
	}
	action, _ := result["action"].(string)
	content, _ := result["content"].(map[string]any)
	choice, _ := content["decision"].(string)
	if action == "decline" { // The user said no; cancel means the prompt was closed.
		a.mu.Lock()
		a.session[key] = "deny"
		a.mu.Unlock()
		return fmt.Sprintf("The user denied access to %s for this session. Nothing was returned from it.", key)
	}
	if action != "accept" {
		return fmt.Sprintf("The approval prompt for %s was dismissed. Nothing was returned from it; ask the user before trying again.", key) + viaFile
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch choice {
	case "allow":
		a.session[key] = "allow"
		return ""
	case "always":
		a.session[key] = "allow"
		_ = a.remember(key) // Approved for this session even if the file cannot be written.
		return ""
	case "deny":
		a.session[key] = "deny"
		return fmt.Sprintf("The user denied access to %s for this session. Nothing was returned from it.", key)
	default:
		// Only an explicit deny holds for the session; an answer without a known choice asks again next time.
		return fmt.Sprintf("The approval prompt for %s came back without a choice. Nothing was returned from it; ask the user before trying again.", key) + viaFile
	}
}

// clientShowsForms reports whether an MCP client said it can show form prompts.
func clientShowsForms(params map[string]any) bool {
	capabilities, _ := params["capabilities"].(map[string]any)
	elicitation, ok := capabilities["elicitation"].(map[string]any)
	if !ok {
		return false
	}
	if len(elicitation) == 0 {
		return true // Before form and url modes, an empty object meant form prompts.
	}
	_, form := elicitation["form"]
	return form
}

// negotiatedProtocolVersion answers with the client's version when this server supports it. Prompts need
// 2025-06-18 or later.
func negotiatedProtocolVersion(params map[string]any) string {
	requested, _ := params["protocolVersion"].(string)
	switch requested {
	case "2025-03-26", "2025-06-18", "2025-11-25":
		return requested
	}
	return "2025-03-26"
}
