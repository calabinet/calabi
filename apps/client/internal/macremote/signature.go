package macremote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// AgentIdentifier is the code-signing identifier of every executable in CalabiRemoteAgent.app.
const AgentIdentifier = "net.calabi.remote-agent"

// DevRequirementEnv lets a development build, whose daemon has no Team ID, name the code
// requirement the agent must satisfy (a full `codesign -R` requirement string). Read from the
// daemon's own environment, so only root can set it.
const DevRequirementEnv = "CALABI_MAC_REMOTE_DEV_REQUIREMENT"

var teamIDPattern = regexp.MustCompile(`^[A-Z0-9]{10}$`)

// RequirementFor is the code requirement for an agent signed by the Apple Developer team
// teamID with a Developer ID or Apple-issued certificate. A malformed Team ID is refused, so
// the value can never alter the requirement's structure.
func RequirementFor(teamID string) (string, error) {
	if !teamIDPattern.MatchString(teamID) {
		return "", fmt.Errorf("not a Team ID: %q", teamID)
	}
	return `identifier "` + AgentIdentifier + `" and anchor apple generic and certificate leaf[subject.OU] = "` + teamID + `"`, nil
}

// TeamIDFromCodesign extracts the Team ID from `codesign -dv` output. A binary without one
// ("not set", ad-hoc or self-signed) reports false.
func TeamIDFromCodesign(output string) (string, bool) {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "TeamIdentifier="); ok {
			if teamIDPattern.MatchString(v) {
				return v, true
			}
			return "", false
		}
	}
	return "", false
}

// CommandRunner runs a command and returns its combined output.
type CommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

// PIDVerifier checks that a running process satisfies a code-signing requirement.
type PIDVerifier interface {
	Verify(pid int) error
}

// SignatureVerifier verifies a running process with `codesign --verify -R`.
type SignatureVerifier struct {
	Requirement string
	Run         CommandRunner // default: runs the command
}

// Verify implements PIDVerifier. Any failure, including codesign not running, refuses.
func (v SignatureVerifier) Verify(pid int) error {
	if pid <= 0 {
		return errors.New("no process to verify")
	}
	if v.Requirement == "" {
		return errors.New("no code requirement to verify against")
	}
	run := v.Run
	if run == nil {
		run = execRunner
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := run(ctx, "/usr/bin/codesign", "--verify", "-R="+v.Requirement, strconv.Itoa(pid))
	if err != nil {
		return fmt.Errorf("process %d does not satisfy the agent's code requirement: %v: %s", pid, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// VerifierMode says how the agent's signature is checked, for the log.
type VerifierMode string

const (
	ModeTeam     VerifierMode = "team"      // the daemon's own Team ID
	ModeDev      VerifierMode = "dev"       // requirement from the environment
	ModePathOnly VerifierMode = "path-only" // nothing to check against: development builds only
)

// ChooseVerifier decides how to check the agent. daemonCodesignInfo is the output of
// `codesign -dv` on the running daemon, getenv reads the daemon's environment. A daemon that
// has a Team ID always checks against it, whatever the environment says.
func ChooseVerifier(daemonCodesignInfo string, getenv func(string) string, run CommandRunner) (PIDVerifier, VerifierMode, error) {
	if team, ok := TeamIDFromCodesign(daemonCodesignInfo); ok {
		req, err := RequirementFor(team)
		if err != nil {
			return nil, "", err
		}
		return SignatureVerifier{Requirement: req, Run: run}, ModeTeam, nil
	}
	if req := strings.TrimSpace(getenv(DevRequirementEnv)); req != "" {
		return SignatureVerifier{Requirement: req, Run: run}, ModeDev, nil
	}
	return nil, ModePathOnly, nil
}
