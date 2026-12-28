package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// runMacRemote is `calabi mac-remote status|enable|disable`: the Mac's unattended remote
// control, switched by the person at the Mac.
func runMacRemote(args []string) int {
	if len(args) == 1 && args[0] == "check" {
		return macRemoteCheck()
	}
	if len(args) == 1 && args[0] == "grant" {
		return macRemoteGrant()
	}
	if len(args) != 1 || (args[0] != "status" && args[0] != "enable" && args[0] != "disable" && args[0] != "enable-login" && args[0] != "disable-login") {
		fmt.Fprintln(os.Stderr, "usage: calabi mac-remote status|enable|disable|enable-login|disable-login|check|grant")
		return 2
	}
	var resp *http.Response
	var err error
	var tried string
	client := &http.Client{Timeout: 150 * time.Second} // enabling waits for the confirmation box
	for _, base := range meshConsoleCandidates() {
		tried = base
		method, path := http.MethodGet, "/v1/mac-remote"
		if args[0] != "status" {
			method, path = http.MethodPost, "/v1/mac-remote/"+args[0]
		}
		req, rerr := http.NewRequest(method, base+path, nil)
		if rerr != nil {
			fmt.Fprintln(os.Stderr, "calabi mac-remote:", friendlyCLIError(rerr))
			return 1
		}
		if method == http.MethodPost {
			req.Header.Set("X-Local-Token", localTokenFor(base))
		}
		if resp, err = client.Do(req); err == nil {
			break
		}
	}
	if err != nil || resp == nil {
		fmt.Fprintf(os.Stderr, "calabi mac-remote: no daemon answered (last tried %s: %v)\n", tried, friendlyCLIError(err))
		return 1
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound {
		fmt.Fprintln(os.Stderr, "calabi mac-remote: this daemon does not offer remote control of this device (macOS platform daemon only)")
		return 1
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			fmt.Fprintln(os.Stderr, "calabi mac-remote:", e.Error)
		} else {
			fmt.Fprintf(os.Stderr, "calabi mac-remote: %s %s\n", resp.Status, strings.TrimSpace(string(body)))
		}
		return 1
	}
	var st struct {
		Enabled    bool   `json:"enabled"`
		State      string `json:"state"`
		LastEnd    string `json:"last_end"`
		Problem    string `json:"problem"`
		Controller *struct {
			Name string `json:"name"`
			Addr string `json:"addr"`
		} `json:"controller"`
	}
	if json.Unmarshal(body, &st) != nil {
		fmt.Println(strings.TrimSpace(string(body)))
		return 0
	}
	fmt.Printf("unattended remote control: %s", st.State)
	if st.Controller != nil {
		fmt.Printf(" (controlled from %s, %s)", st.Controller.Name, st.Controller.Addr)
	}
	fmt.Println()
	if st.LastEnd != "" {
		fmt.Println("last session ended:", st.LastEnd)
	}
	if st.Problem != "" {
		fmt.Println("problem:", st.Problem)
	}
	return 0
}

// macRemoteDo calls the daemon's mac-remote API and returns the body of a successful answer.
func macRemoteDo(method, path string, timeout time.Duration) ([]byte, int) {
	client := &http.Client{Timeout: timeout}
	var lastErr error
	var tried string
	for _, base := range meshConsoleCandidates() {
		tried = base
		req, err := http.NewRequest(method, base+path, nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, "calabi mac-remote:", friendlyCLIError(err))
			return nil, 1
		}
		if method == http.MethodPost {
			req.Header.Set("X-Local-Token", localTokenFor(base))
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode == http.StatusNotFound {
			fmt.Fprintln(os.Stderr, "calabi mac-remote: this daemon does not offer remote control of this device (macOS platform daemon only)")
			return nil, 1
		}
		if resp.StatusCode != http.StatusOK {
			var e struct {
				Error string `json:"error"`
			}
			if json.Unmarshal(body, &e) == nil && e.Error != "" {
				fmt.Fprintln(os.Stderr, "calabi mac-remote:", e.Error)
			} else {
				fmt.Fprintf(os.Stderr, "calabi mac-remote: %s %s\n", resp.Status, strings.TrimSpace(string(body)))
			}
			return nil, 1
		}
		return body, 0
	}
	fmt.Fprintf(os.Stderr, "calabi mac-remote: no daemon answered (last tried %s: %v)\n", tried, friendlyCLIError(lastErr))
	return nil, 1
}

type macPerms struct {
	ScreenRecording string `json:"screen_recording"`
	InputMonitoring string `json:"input_monitoring"`
	Accessibility   string `json:"accessibility"`
}

// Accessibility comes before Input Monitoring on purpose: switching Accessibility on also
// satisfies Input Monitoring, and the Input
// Monitoring list often has no entry for the agent to switch on.
var macPermNames = []struct{ key, label string }{
	{"screen-recording", "Screen Recording / 屏幕录制"},
	{"accessibility", "Accessibility (设备控制和数据访问)"},
	{"input-monitoring", "Input Monitoring / 输入监控"},
}

func (p macPerms) state(key string) string {
	switch key {
	case "screen-recording":
		return p.ScreenRecording
	case "input-monitoring":
		return p.InputMonitoring
	}
	return p.Accessibility
}

func macRemoteCheck() int {
	body, rc := macRemoteDo(http.MethodGet, "/v1/mac-remote/permissions", 30*time.Second)
	if rc != 0 {
		return rc
	}
	var p macPerms
	if json.Unmarshal(body, &p) != nil {
		fmt.Println(strings.TrimSpace(string(body)))
		return 0
	}
	missing := 0
	for _, n := range macPermNames {
		st := p.state(n.key)
		fmt.Printf("%-40s %s\n", n.label, st)
		if st != "granted" {
			missing++
		}
	}
	if missing > 0 {
		fmt.Println("\nSome permissions are missing; run `calabi mac-remote grant` on this Mac.")
		return 1
	}
	return 0
}

// macRemoteGrant registers the agent in System Settings, opens each missing pane and waits
// for the person at the Mac to switch it on.
func macRemoteGrant() int {
	body, rc := macRemoteDo(http.MethodPost, "/v1/mac-remote/permissions/request", 60*time.Second)
	if rc != 0 {
		return rc
	}
	deadline := time.Now().Add(5 * time.Minute)
	opened := map[string]bool{}
	for {
		var p macPerms
		if json.Unmarshal(body, &p) != nil {
			fmt.Fprintln(os.Stderr, "calabi mac-remote: unreadable answer from the daemon")
			return 1
		}
		missing := 0
		for _, n := range macPermNames {
			if p.state(n.key) == "granted" {
				continue
			}
			missing++
			if !opened[n.key] {
				opened[n.key] = true
				// The agent lives inside Calabi.app, and macOS lists its Screen Recording
				// permission under the outer application.
				app := "Calabi Remote Agent"
				if n.key == "screen-recording" {
					app = "Calabi"
				}
				fmt.Printf("Opening System Settings: switch on \"%s\" under %s\n", app, n.label)
				fmt.Println("If it is not in the list, click + and add /Applications/Calabi.app (Screen Recording) or /Applications/Calabi.app/Contents/MacOS/CalabiRemoteAgent.app (the others).")
				macRemoteDo(http.MethodPost, "/v1/mac-remote/permissions/open?pane="+n.key, 10*time.Second)
				break // one pane at a time
			}
		}
		if missing == 0 {
			fmt.Println("All permissions granted.")
			return 0
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(os.Stderr, "calabi mac-remote: gave up waiting; run `calabi mac-remote check` to see what is still missing")
			return 1
		}
		time.Sleep(2 * time.Second)
		if body, rc = macRemoteDo(http.MethodGet, "/v1/mac-remote/permissions", 30*time.Second); rc != 0 {
			return rc
		}
	}
}
