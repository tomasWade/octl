// main_test.go 锁定 help 文本的回归测试：新增子命令或方法时必须同步
// 主帮助与 query 帮助，漏改点位在这里直接失败（含 flag 列表完整性）。
package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newMainFlagSet 构建与 main() 相同业务 flag 的独立 FlagSet——不碰全局
// flag.CommandLine（测试二进制里它被 testing 框架注入 -test.* flag）。
func newMainFlagSet() *flag.FlagSet {
	fs := flag.NewFlagSet("octl", flag.ContinueOnError)
	fs.Bool("daemon", false, "Run the octl daemon service (foreground)")
	fs.Bool("tui", false, "Run the TUI (default)")
	fs.String("socket", "", "Path to the octl daemon Unix socket")
	fs.Int("refresh-time", 5, "Dashboard auto-refresh interval in seconds (0 = disable)")
	fs.Bool("version", false, "Print version and exit")
	return fs
}

// TestMainUsage_ListsAllSubcommands 断言主帮助覆盖全部子命令与
// query 方法枚举（含 daily），防止"子命令存在但帮助没写"的漂移。
func TestMainUsage_ListsAllSubcommands(t *testing.T) {
	var b bytes.Buffer
	printMainUsage(&b, newMainFlagSet())
	out := b.String()

	for _, want := range []string{
		"octl --daemon [flags]", // daemon 模式
		"octl install [flags]",  // install 子命令
		"octl delete [flags]",   // 动作子命令
		"octl create [flags]",
		"octl fork [flags]",
		"octl send [flags]",
		"octl purge [flags]", // 影子库真删除出口
		// query 方法枚举与 query 子命令说明各出现一次 daily
		"octl query [flags]     One-shot daemon query: snaps | sessions | messages <id> | daily",
		"Methods: snaps | sessions | messages <sessionId> | daily",
		"octl report [flags]    Write the daily raw digest (daily factual base)",
		"octl report [--date <day> | --from <t> [--to <t>]] [--dir <path>]",
		// install 用法与 plugins 作废说明
		"Usage: octl install [--output=<dir>]",
		"Usage: octl install --omarchy [--output=<dir>]",
		`plugins    Deprecated: use "octl install" (or "octl plugins install")`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("主帮助缺少 %q:\n%s", want, out)
		}
	}
}

// TestMainUsage_PrintsFlagDefaults 断言 Flags 段完整输出注入 FlagSet 的
// 业务 flag（PrintDefaults 走 printMainUsage 的 out，不串台全局状态）。
func TestMainUsage_PrintsFlagDefaults(t *testing.T) {
	var b bytes.Buffer
	printMainUsage(&b, newMainFlagSet())
	out := b.String()

	for _, want := range []string{"-daemon", "-tui", "-socket", "-refresh-time", "-version"} {
		if !strings.Contains(out, want) {
			t.Errorf("主帮助 Flags 段缺少 %q:\n%s", want, out)
		}
	}
	// testing 注入的 flag 不应出现在输出里。
	if strings.Contains(out, "-test.") {
		t.Errorf("主帮助混入了 testing 框架 flag:\n%s", out)
	}
}

// TestPrintInstallUsage_MentionsNoSidebarSwitch 断言 install 帮助覆盖
// OCTL_NO_SIDEBAR 开关（只生成 hook、不写回 sidebar），防止开关成为
// 「代码存在但文档没写」的隐藏特性。
func TestPrintInstallUsage_MentionsNoSidebarSwitch(t *testing.T) {
	var b bytes.Buffer
	printInstallUsage(&b)
	out := b.String()
	if !strings.Contains(out, "OCTL_NO_SIDEBAR=1") {
		t.Errorf("install usage missing OCTL_NO_SIDEBAR switch:\n%s", out)
	}
}

// TestRunPluginsCmd_OldUsageExits2 验证旧 "octl plugins --output" 用法打
// 新用法并返回退出码 2（runPlugins 已删除，plugins 仅保留 install 形态）。
func TestRunPluginsCmd_OldUsageExits2(t *testing.T) {
	for _, args := range [][]string{
		{"--output", "/tmp/x"},
		{},
		{"bogus"},
	} {
		if code := runPluginsCmd(args); code != 2 {
			t.Errorf("runPluginsCmd(%q) = %d, want 2", args, code)
		}
	}
}

// TestRunPluginsCmd_InstallRoutesToRunInstall 验证 "plugins install" 形态
// 与 "install" 等价（HOME 指到临时目录，不碰真实 ~/.config/opencode）。
func TestRunPluginsCmd_InstallRoutesToRunInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	code := runPluginsCmd([]string{"install"})
	if code != 0 {
		t.Fatalf("runPluginsCmd(install) = %d, want 0", code)
	}
	for _, name := range []string{"octl-hook.js", "octl-sidebar.tsx"} {
		if _, err := os.Stat(filepath.Join(home, ".config/opencode/plugins", name)); err != nil {
			t.Errorf("plugin %s not generated: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".config/opencode/tui.json")); err != nil {
		t.Errorf("tui.json not written: %v", err)
	}
}

// TestRunInstall_CorruptTUIJSON_Exits1 验证 tui.json 损坏时 runInstall 返回 1
// 且不覆盖用户文件。
func TestRunInstall_CorruptTUIJSON_Exits1(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	tuiJSON := filepath.Join(home, ".config/opencode/tui.json")
	if err := os.MkdirAll(filepath.Dir(tuiJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	corrupt := `{"plugin": [broken`
	if err := os.WriteFile(tuiJSON, []byte(corrupt), 0o644); err != nil {
		t.Fatal(err)
	}

	if code := runInstall(nil); code != 1 {
		t.Fatalf("runInstall with corrupt tui.json = %d, want 1", code)
	}
	b, err := os.ReadFile(tuiJSON)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != corrupt {
		t.Error("corrupt tui.json was modified")
	}
}

// TestRunInstall_Omarchy 验证 install --omarchy 生成三件套到默认 omarchy
// 插件目录，且对 opencode 侧零副作用（不写 tui.json、不写 opencode
// plugins 目录）。
func TestRunInstall_Omarchy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if code := runInstall([]string{"--omarchy"}); code != 0 {
		t.Fatalf("runInstall(--omarchy) = %d, want 0", code)
	}
	widgetDir := filepath.Join(home, ".config", "omarchy", "plugins", "octl.sessions")
	for _, name := range []string{"manifest.json", "statusbar.qml", "statusbar.js"} {
		if _, err := os.Stat(filepath.Join(widgetDir, name)); err != nil {
			t.Errorf("widget file %s missing: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "opencode", "tui.json")); err == nil {
		t.Error("install --omarchy must not touch tui.json")
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "opencode", "plugins")); err == nil {
		t.Error("install --omarchy must not touch the opencode plugins dir")
	}
}

// TestRunInstall_OmarchyOutputOverride 验证 --output 覆盖默认目录。
func TestRunInstall_OmarchyOutputOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	out := filepath.Join(t.TempDir(), "widgets")

	if code := runInstall([]string{"--omarchy", "--output", out}); code != 0 {
		t.Fatalf("runInstall(--omarchy --output) = %d, want 0", code)
	}
	for _, name := range []string{"manifest.json", "statusbar.qml", "statusbar.js"} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Errorf("widget file %s missing in override dir: %v", name, err)
		}
	}
	// HOME 下的默认 omarchy 目录不应被创建。
	if _, err := os.Stat(filepath.Join(home, ".config", "omarchy")); err == nil {
		t.Error("default omarchy dir created despite --output override")
	}
}

// TestRunPluginsCmd_InstallOmarchyRoutes 验证 "plugins install --omarchy"
// 与 "install --omarchy" 同义。
func TestRunPluginsCmd_InstallOmarchyRoutes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if code := runPluginsCmd([]string{"install", "--omarchy"}); code != 0 {
		t.Fatalf("runPluginsCmd(install --omarchy) = %d, want 0", code)
	}
	widgetDir := filepath.Join(home, ".config", "omarchy", "plugins", "octl.sessions")
	if _, err := os.Stat(filepath.Join(widgetDir, "statusbar.qml")); err != nil {
		t.Errorf("statusbar.qml missing: %v", err)
	}
}
