package service

import (
	"os"
	"os/signal"
	"syscall"
)

// launchdConfig 是 launchd 的 plist 模板（改自 kardianos/service 内置模板）：
// KeepAlive 只在异常退出时重新拉起（SuccessfulExit=false），这样「lemuni-drive stop」正常退出后不会被立刻拉起。
const launchdConfig = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Disabled</key>
	<false/>
	{{if EnvVars}}<key>EnvironmentVariables</key>
	<dict>
{{range EnvVars}}{{.}}
{{end}}	</dict>
	{{end}}<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>Label</key>
	<string>{{Name | html}}</string>
	<key>ProcessType</key>
	<string>Background</string>
	<key>ProgramArguments</key>
	<array>
		<string>{{Path | html}}</string>
{{range Arguments}}		<string>{{. | html}}</string>
{{end}}	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	{{if UserName}}<key>UserName</key>
	<string>{{UserName | html}}</string>
	{{end}}{{if WorkingDirectory}}<key>WorkingDirectory</key>
	<string>{{WorkingDirectory | html}}</string>
	{{end}}</dict>
</plist>
`

// systemdUserScript 是 systemd --user 单元模板：用户管理器里没有 multi-user.target，要挂在 default.target 上。
const systemdUserScript = `[Unit]
Description={{Description}}
ConditionFileIsExecutable={{Path | cmdEscape}}

[Service]
ExecStart={{Path | cmdEscape}}{{range Arguments}} {{. | cmd}}{{end}}
{{if WorkingDirectory}}WorkingDirectory={{WorkingDirectory | cmdEscape}}
{{end}}Restart=on-failure
RestartSec=10
{{if LimitNOFILE}}LimitNOFILE={{LimitNOFILE}}
{{end}}
{{range EnvVars}}{{.}}
{{end}}[Install]
WantedBy=default.target
`

// waitSignalOr 等 SIGINT / SIGTERM，或 done 关闭（守护进程自己退出）。
func waitSignalOr(done <-chan struct{}) {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(ch)
	select {
	case <-ch:
	case <-done:
	}
}
