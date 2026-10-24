package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tomasWade/octl/internal/daemon"
	"github.com/tomasWade/octl/internal/db"
	"github.com/tomasWade/octl/internal/manage"
	"github.com/tomasWade/octl/internal/paths"
	"github.com/tomasWade/octl/internal/plugins"
	"github.com/tomasWade/octl/internal/shadow"
	"github.com/tomasWade/octl/internal/tui"
)

// version 是 octl 自身版本号。默认 "dev"，发布时由构建脚本通过
// -ldflags "-X main.version=<UTC 时间戳>" 注入。
var version = "dev"

func main() {
	// 子命令 "install" 必须在标准 flag 解析前拦截：一条命令完成插件生成 +
	// tui.json 注册（教程主入口）。
	if len(os.Args) > 1 && os.Args[1] == "install" {
		os.Exit(runInstall(os.Args[2:]))
	}

	// 子命令 "plugins" 仅保留 "plugins install" 同义形态；旧 "plugins
	// --output" 用法已作废，打印新用法并以退出码 2 退出。
	if len(os.Args) > 1 && os.Args[1] == "plugins" {
		os.Exit(runPluginsCmd(os.Args[2:]))
	}

	// 子命令 "query" 同样在标准 flag 解析前拦截：一次性查询 daemon 后退出，不进入 TUI。
	if len(os.Args) > 1 && os.Args[1] == "query" {
		os.Exit(runQuery(os.Args[2:]))
	}

	// 子命令 "report" 在标准 flag 解析前拦截：请求 daemon 生成底片并落盘。
	if len(os.Args) > 1 && os.Args[1] == "report" {
		os.Exit(runReport(os.Args[2:]))
	}

	// 动作类子命令（delete/create/fork/send/purge）在标准 flag 解析前
	// 拦截：一次性向 daemon 发送 action 并等待 result 后退出，不进入 TUI。
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "delete", "create", "fork", "send", "purge":
			os.Exit(runActionCommand(os.Args[1], os.Args[2:]))
		}
	}

	daemonMode := flag.Bool("daemon", false, "Run the octl daemon service (foreground)")
	flag.Bool("tui", false, "Run the TUI (default)")
	socketPath := flag.String("socket", "", "Path to the octl daemon Unix socket")
	refreshTime := flag.Int("refresh-time", 5, "Dashboard auto-refresh interval in seconds (0 = disable)")
	retentionDays := flag.Int("retention-days", 180, "Shadow archive retention in days (0 = keep forever)")
	showVersion := flag.Bool("version", false, "Print version and exit")

	// 标准 flag 的默认 Usage 只列出主命令 flag，而 plugins 子命令在
	// flag 解析前就被拦截（见上方 os.Args[1] 判断），不会出现在帮助里，
	// 因此这里自定义 Usage 补全子命令说明（主体抽为 printMainUsage 供测试）。
	flag.Usage = func() { printMainUsage(flag.CommandLine.Output(), flag.CommandLine) }
	// "help" 不是任何子命令，落进 flag 解析会直接启动 TUI，非常反直觉；
	// 显式拦截为标准帮助入口（输出走 stdout）。
	if len(os.Args) > 1 && os.Args[1] == "help" {
		flag.CommandLine.SetOutput(os.Stdout)
		flag.Usage()
		os.Exit(0)
	}

	flag.Parse()

	if *showVersion {
		fmt.Printf("octl version %s (protocol %s)\n", version, plugins.ProtocolMD5())
		os.Exit(0)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Cannot get home directory: %v\n", err)
		os.Exit(1)
	}

	dbPath := filepath.Join(home, ".local/share/opencode/opencode.db")

	if *daemonMode {
		runDaemon(dbPath, *socketPath, *retentionDays)
		return
	}

	// Default and --tui both launch the TUI.
	runTUI(dbPath, *socketPath, *refreshTime)
}

// printMainUsage 输出主命令帮助。抽为独立函数供 flag.Usage 与
// "octl help" 复用，同时作为 help 回归测试的直接断言对象。
// FlagSet 作为参数注入而非硬编码 flag.CommandLine——测试环境下全局
// CommandLine 被 testing 框架注册了 -test.* flag，直接打印会串台。
func printMainUsage(out io.Writer, fs *flag.FlagSet) {
	fmt.Fprintf(out, "octl - opencode session manager\n\n")
	fmt.Fprintf(out, "Usage:\n")
	fmt.Fprintf(out, "  octl [flags]           Launch the TUI (default)\n")
	fmt.Fprintf(out, "  octl --daemon [flags]  Run the daemon service (foreground)\n")
	fmt.Fprintf(out, "  octl install [flags]   Generate opencode plugins and register the sidebar\n")
	fmt.Fprintf(out, "  octl query [flags]     One-shot daemon query: snaps | sessions | messages <id> | daily\n")
	fmt.Fprintf(out, "  octl report [flags]    Write the daily raw digest (daily factual base)\n")
	fmt.Fprintf(out, "  octl delete [flags]    Delete sessions (fuzzy id match, batch)\n")
	fmt.Fprintf(out, "  octl create [flags]    Create a session with an initial message\n")
	fmt.Fprintf(out, "  octl fork [flags]      Fork a session with a new message\n")
	fmt.Fprintf(out, "  octl send [flags]      Send a message to a session\n")
	fmt.Fprintf(out, "  octl purge [flags]     Destroy deleted sessions in the shadow archive\n\n")
	fmt.Fprintf(out, "Flags:\n")
	fs.SetOutput(out)
	fs.PrintDefaults()
	fmt.Fprintf(out, "\nSubcommands:\n")
	fmt.Fprintf(out, "  install    Generate octl-hook.js and octl-sidebar.tsx and register the sidebar\n")
	fmt.Fprintf(out, "             in ~/.config/opencode/tui.json\n")
	fmt.Fprintf(out, "             Usage: octl install [--output=<dir>]\n")
	fmt.Fprintf(out, "             --omarchy generates the omarchy bar-widget (octl.sessions) instead\n")
	fmt.Fprintf(out, "             Usage: octl install --omarchy [--output=<dir>]\n")
	fmt.Fprintf(out, "  plugins    Deprecated: use \"octl install\" (or \"octl plugins install\")\n")
	fmt.Fprintf(out, "  query      Query the daemon without a TUI and exit\n")
	fmt.Fprintf(out, "             Methods: snaps | sessions | messages <sessionId> | daily\n")
	fmt.Fprintf(out, "             Run `octl query` with no arguments for full help\n")
	fmt.Fprintf(out, "  report     Write the daily raw digest to disk (daemon-side, markdown)\n")
	fmt.Fprintf(out, "             Usage: octl report [--date <day> | --from <t> [--to <t>]] [--dir <path>]\n")
	fmt.Fprintf(out, "  delete     Delete sessions without a TUI (fuzzy match, batch, --yes)\n")
	fmt.Fprintf(out, "             Usage: octl delete <sessionId>... [--yes]\n")
	fmt.Fprintf(out, "  create     Create a session with an initial message\n")
	fmt.Fprintf(out, "             Usage: octl create <message> [--dir <path>]\n")
	fmt.Fprintf(out, "  fork       Fork an existing session with a new message\n")
	fmt.Fprintf(out, "             Usage: octl fork <sessionId> <message> [--dir <path>]\n")
	fmt.Fprintf(out, "  send       Send a message to an existing session\n")
	fmt.Fprintf(out, "             Usage: octl send <sessionId> <message> [--dir <path>]\n")
	fmt.Fprintf(out, "  purge      Destroy sessions in the shadow archive (irreversible; only\n")
	fmt.Fprintf(out, "             sessions already deleted from opencode are eligible)\n")
	fmt.Fprintf(out, "             Usage: octl purge <sessionId>... [--yes]\n")
}

// runInstall 处理 "octl install" 与 "octl plugins install" 子命令：默认
// 生成 opencode 插件文件并把 sidebar 注册进 ~/.config/opencode/tui.json
// （只追加不替换）；--omarchy 则生成 omarchy 状态栏 bar-widget
// （octl.sessions 三件套），不碰任何注册文件。
func runInstall(args []string) int {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	outputDir := fs.String("output", "", "Output directory for generated plugin files")
	omarchy := fs.Bool("omarchy", false, "Generate the omarchy bar-widget (octl.sessions) instead of the opencode plugins")
	_ = fs.Parse(args) // ExitOnError：出错时已 os.Exit(2)

	if fs.NArg() > 0 {
		printInstallUsage(os.Stderr)
		return 2
	}

	if *omarchy {
		return runInstallOmarchy(*outputDir)
	}

	defaultDir, err := plugins.DefaultOutputDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "install: resolve default output dir: %v\n", err)
		return 1
	}
	dir := *outputDir
	if dir == "" {
		dir = defaultDir
	}

	summary, err := plugins.Install(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "install: %v\n", err)
		return 1
	}
	for _, line := range summary {
		fmt.Println(line)
	}
	if plugins.SidebarDisabled() {
		fmt.Println("restart opencode for hook events to flow (sidebar disabled: OCTL_NO_SIDEBAR)")
	} else {
		fmt.Println("restart opencode for the sidebar panel to take effect")
	}
	return 0
}

// runInstallOmarchy 是 install --omarchy 的分流实现：生成三件套到
// ~/.config/omarchy/plugins/octl.sessions/（--output 可覆盖），随后打印
// 栏位注册与插件重扫提示（omarchy 保存 shell.json 热重载；新插件目录
// 未被发现时需手动 rescanPlugins）。
func runInstallOmarchy(outputDir string) int {
	defaultDir, err := plugins.DefaultOmarchyPluginDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "install: resolve default omarchy plugin dir: %v\n", err)
		return 1
	}
	dir := outputDir
	if dir == "" {
		dir = defaultDir
	}

	summary, err := plugins.InstallOmarchyWidget(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "install: %v\n", err)
		return 1
	}
	for _, line := range summary {
		fmt.Println(line)
	}
	fmt.Println("register it on the bar: omarchy bar put octl.sessions --section right")
	fmt.Println("(or edit ~/.config/omarchy/shell.json directly; saving hot-reloads)")
	fmt.Println("if the widget does not show up: omarchy-shell shell rescanPlugins")
	return 0
}

// runPluginsCmd 处理 "octl plugins ..."：仅接受 "plugins install" 同义
// 形态；其余（含已作废的旧 "plugins --output" 用法）打印新用法退出码 2。
func runPluginsCmd(args []string) int {
	if len(args) > 0 && args[0] == "install" {
		return runInstall(args[1:])
	}
	printInstallUsage(os.Stderr)
	return 2
}

// printInstallUsage 输出 install 子命令用法（含 plugins 旧用法的迁移提示
// 与 --omarchy 分流说明）。
func printInstallUsage(w io.Writer) {
	fmt.Fprintf(w, `"octl plugins --output=<dir>" is deprecated.`+"\n")
	fmt.Fprintf(w, "\nGenerate the opencode plugins and register the sidebar in tui.json:\n")
	fmt.Fprintf(w, "  octl install [--output=<dir>]\n")
	fmt.Fprintf(w, "  octl plugins install [--output=<dir>]   (same as above)\n")
	fmt.Fprintf(w, "\nGenerate the omarchy status bar widget (octl.sessions) instead:\n")
	fmt.Fprintf(w, "  octl install --omarchy [--output=<dir>]\n")
	fmt.Fprintf(w, "  octl plugins install --omarchy [--output=<dir>]   (same as above)\n")
	fmt.Fprintf(w, "\nThe default output directory is ~/.config/opencode/plugins\n")
	fmt.Fprintf(w, "(--omarchy: ~/.config/omarchy/plugins/octl.sessions).\n")
	fmt.Fprintf(w, "\nSet OCTL_NO_SIDEBAR=1 to keep only octl-hook.js: the sidebar\n")
	fmt.Fprintf(w, "plugin is neither generated nor auto-rewritten by the daemon.\n")
	fmt.Fprintf(w, "Run `octl --help` for the full command overview.\n")
}

// runDaemon starts the octl state manager and blocks until it exits.
// 影子库打开失败视为致命错误：它承载"删除不失史"的职责，静默降级会让
// 用户误以为历史有保障。
func runDaemon(dbPath, socketPath string, retentionDays int) {
	database, err := db.New(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "DB error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = database.Close() }()

	shadowPath, err := paths.ShadowDBPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "shadow db path: %v\n", err)
		os.Exit(1)
	}
	shadowDB, err := shadow.Open(shadowPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "shadow db error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = shadowDB.Close() }()

	mgr := manage.New(database)
	sm := daemon.NewStateManagerWithSocket(database, socketPath)
	sm.SetManager(mgr)
	sm.SetShadow(shadowDB, retentionDays)
	if err := sm.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "state manager: %v\n", err)
		os.Exit(1)
	}
}

// runTUI starts the Bubble Tea TUI. All data and management operations are
// handled by the daemon over the Unix socket.
func runTUI(dbPath, socketPath string, refreshTime int) {
	p := tea.NewProgram(tui.New(refreshTime, socketPath), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
