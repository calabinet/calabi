//go:build darwin

package session

import (
	"bufio"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

// darwinLoginWatcher reports the hand-over from the login window. The earliest sign that a
// password was submitted is SecurityAgent's "login button was pressed" log line;
// a user appearing at the
// console comes later and is the fallback.
type darwinLoginWatcher struct{}

func (darwinLoginWatcher) Watch(ctx context.Context) <-chan LoginEvent {
	out := make(chan LoginEvent, 4)
	go func() {
		defer close(out)
		send := func(ev LoginEvent) {
			select {
			case out <- ev:
			case <-ctx.Done():
			}
		}
		go func() {
			cmd := exec.CommandContext(ctx, "/usr/bin/log", "stream", "--style", "compact",
				"--predicate", `process == "SecurityAgent" AND (eventMessage CONTAINS "login button was pressed" OR eventMessage CONTAINS "Authentication failure type")`)
			pipe, err := cmd.StdoutPipe()
			if err != nil || cmd.Start() != nil {
				return
			}
			defer func() { _ = cmd.Wait() }()
			sc := bufio.NewScanner(pipe)
			for sc.Scan() {
				line := sc.Text()
				// log stream prints the filter first; only the log lines themselves count.
				if strings.Contains(line, "Filtering") || strings.Contains(line, "predicate") {
					continue
				}
				switch {
				case strings.Contains(line, "login button was pressed"):
					send(LoginEvent{Kind: "commit"})
				case strings.Contains(line, "Authentication failure type"):
					send(LoginEvent{Kind: "failed"})
				}
			}
		}()
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				uid, err := macremote.ConsoleUID()
				if err == nil {
					send(LoginEvent{Kind: "user", UID: uid})
					return
				}
				if !errors.Is(err, macremote.ErrNoConsoleUser) {
					continue
				}
			}
		}
	}()
	return out
}

// confirmLoginDialog asks the person at the Mac before the login window option is switched on.
func confirmLoginDialog(ctx context.Context) (bool, error) {
	return confirmWith(ctx, `允许在这台 Mac 停在登录窗口时远程登录吗？

开启后，如果这台 Mac 已注销、停在登录窗口，你的其他设备可以通过系统的「屏幕共享」远程输入账号密码登录。登录的那一瞬间，桌面可能会极短暂地露出（实测约一秒内），之后屏幕约十几秒是黑的，才能连上正常的远程控制。登录窗口期间屏幕上会显示系统的「你的屏幕正在被观察」。系统的「屏幕共享」也会在局域网上监听，靠账号密码保护。你可以随时在 Calabi 里关闭此选项。

Allow remote login while this Mac sits at the login window? Your other devices can then type the account password through the system's Screen Sharing. The desktop may flash briefly (about a second at most) during the login, and the screen stays black for about ten more seconds before a normal session can connect. The system shows "your screen is being observed" meanwhile. Screen Sharing also listens on the local network and is protected by the account password.`)
}
