// Package plugins provides generation of opencode plugin files from embedded templates.
package plugins

import (
	"crypto/md5"
	"embed"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tomasWade/octl/internal/paths"
)

//go:embed templates/octl-hook.js
var hookTemplate string

//go:embed templates/octl-sidebar.tsx
var sidebarTemplate string

//go:embed templates/omarchy-statusbar
var omarchyFS embed.FS

// placeholder 是模板内嵌的协议版本占位符文本。
const placeholder = "{{OCTL_MD5}}"

// hookFileName / sidebarFileName 是两个 opencode 插件的输出文件名；
// sidebarFileName 同时是 OCTL_NO_SIDEBAR 开关的跳过判定对象。
const (
	hookFileName    = "octl-hook.js"
	sidebarFileName = "octl-sidebar.tsx"
)

// SidebarDisabled 报告用户是否要求不落盘 sidebar 插件：环境变量
// OCTL_NO_SIDEBAR 取 1/true/yes/on（大小写不敏感、容忍空白）即视为开启。
// 面向「只要 hook、不要 sidebar」的部署——daemon 的启动对齐/版本对齐
// 兜底与 octl install 均尊重该开关，用户删除的 octl-sidebar.tsx 不会再
// 被自动写回；hook 照常生成与更新（session 事件上报依赖它）。
// 协议 MD5 口径不受开关影响：computeProtocolMD5 仍吃两个内嵌模板，hook
// 文件内嵌的版本常量与 daemon 侧 ProtocolMD5 永远一致，不会引入
// 「永远版本不符 → 订阅被拒」的坑。
func SidebarDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OCTL_NO_SIDEBAR"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// filterLines 剔除模板内容中含有 placeholder 的整行，返回剩余内容。
func filterLines(content string) string {
	lines := strings.Split(content, "\n")
	var b strings.Builder
	first := true
	for _, line := range lines {
		if strings.Contains(line, placeholder) {
			continue
		}
		if !first {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		first = false
	}
	return b.String()
}

// computeProtocolMD5 按照固定规则计算协议版本 MD5：
// 先剔除两个模板中的版本占位符行，再按 octl-hook.js、octl-sidebar.tsx 顺序拼接，
// 最后取拼接结果的 MD5 小写 hex 值。
func computeProtocolMD5() string {
	h := md5.New()
	h.Write([]byte(filterLines(hookTemplate)))
	h.Write([]byte(filterLines(sidebarTemplate)))
	return hex.EncodeToString(h.Sum(nil))
}

// ProtocolMD5 返回当前协议版本 MD5 字符串。
func ProtocolMD5() string {
	return computeProtocolMD5()
}

// renderedFile 是一份渲染完成的待写文件。
type renderedFile struct {
	Name    string
	Content string
}

// RenderedFiles 将内嵌模板中的版本占位符替换为 ProtocolMD5()，返回待写
// 文件列表。daemon 的启动对齐（alignPlugins）与 Generate 共用此渲染结果。
func RenderedFiles() []renderedFile {
	md5Value := ProtocolMD5()
	return []renderedFile{
		{Name: hookFileName, Content: strings.ReplaceAll(hookTemplate, placeholder, md5Value)},
		{Name: sidebarFileName, Content: strings.ReplaceAll(sidebarTemplate, placeholder, md5Value)},
	}
}

// writeIfChanged 在磁盘内容与 content 的 md5 不一致时才写盘（临时文件 +
// rename 原子替换）；文件不存在视为不一致直接写。内容相同时跳过写盘，
// 避免无谓的 mtime 变化。
func writeIfChanged(path, content string) error {
	b := []byte(content)
	if existing, err := os.ReadFile(path); err == nil {
		sumExisting := md5.Sum(existing)
		sumNew := md5.Sum(b)
		if sumExisting == sumNew {
			return nil
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	// CreateTemp 产物是 0600；对齐旧的 os.WriteFile 行为（0644），避免内容
	// 更新时把既有 0644 文件静默降权（备份工具等跨用户读取会受影响）。
	if err := os.Chmod(tmpName, 0o644); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

// Generate 将内嵌模板写入 outputDir，并把模板中的版本占位符替换为
// ProtocolMD5()；内容一致时跳过写盘（md5 比对，避免无谓 mtime bump）。
// OCTL_NO_SIDEBAR 开启时跳过 sidebar：缺失不创建、存在也不覆盖（用户
// 明确不要 sidebar，写回即违背意图）；hook 不受影响。协议 MD5 仍按双
// 模板计算，见 SidebarDisabled。
// outputDir 支持 ~ 前缀（shell 不会展开参数中的 ~，这里统一收口）。
func Generate(outputDir string) error {
	outputDir, err := paths.ExpandHome(outputDir)
	if err != nil {
		return fmt.Errorf("generate plugin: resolve output dir: %w", err)
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("generate plugin: %w", err)
	}

	for _, f := range RenderedFiles() {
		if f.Name == sidebarFileName && SidebarDisabled() {
			continue
		}
		path := filepath.Join(outputDir, f.Name)
		if err := writeIfChanged(path, f.Content); err != nil {
			return fmt.Errorf("generate plugin: %w", err)
		}
	}

	return nil
}

// RenderedOmarchyWidgetFiles 渲染 omarchy bar-widget 三件套
// （manifest.json / statusbar.qml / statusbar.js）。仅 statusbar.qml 注入
// 协议版本占位符——widget 的 subscribe 版本比对只取决于 qml 内嵌常量；
// manifest 与 js 不参与协议比对，也不影响 computeProtocolMD5（协议 MD5
// 仍只覆盖 opencode 双插件，omarchy widget 不改变既有升级语义）。
func RenderedOmarchyWidgetFiles() ([]renderedFile, error) {
	md5Value := ProtocolMD5()
	names := []string{"manifest.json", "statusbar.qml", "statusbar.js"}
	out := make([]renderedFile, 0, len(names))
	for _, name := range names {
		raw, err := omarchyFS.ReadFile("templates/omarchy-statusbar/" + name)
		if err != nil {
			return nil, fmt.Errorf("render omarchy widget: %w", err)
		}
		content := string(raw)
		if name == "statusbar.qml" {
			content = strings.ReplaceAll(content, placeholder, md5Value)
		}
		out = append(out, renderedFile{Name: name, Content: content})
	}
	return out, nil
}

// GenerateOmarchyWidget 把 omarchy bar-widget 三件套写入 outputDir
// （~ 前缀展开、内容一致跳过、原子替换），供 `octl install --omarchy`
// 与 daemon 的条件对齐共用。
func GenerateOmarchyWidget(outputDir string) error {
	outputDir, err := paths.ExpandHome(outputDir)
	if err != nil {
		return fmt.Errorf("generate omarchy widget: resolve output dir: %w", err)
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("generate omarchy widget: %w", err)
	}

	files, err := RenderedOmarchyWidgetFiles()
	if err != nil {
		return err
	}
	for _, f := range files {
		path := filepath.Join(outputDir, f.Name)
		if err := writeIfChanged(path, f.Content); err != nil {
			return fmt.Errorf("generate omarchy widget: %w", err)
		}
	}

	return nil
}

// DefaultOmarchyPluginDir 返回 omarchy bar-widget 的默认安装目录
// ~/.config/omarchy/plugins/octl.sessions（omarchy 的插件发现约定：
// ~/.config/omarchy/plugins/<插件 id>/）。
func DefaultOmarchyPluginDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "omarchy", "plugins", "octl.sessions"), nil
}

// DefaultOutputDir 返回插件默认输出目录 ~/.config/opencode/plugins
// （octl install 的 --output 缺省值，也是 daemon 启动对齐的目标目录）。
func DefaultOutputDir() (string, error) {
	return expandOpencodePath("plugins")
}

// TUIConfigPath 返回 opencode TUI 插件注册文件 ~/.config/opencode/tui.json。
func TUIConfigPath() (string, error) {
	return expandOpencodePath("tui.json")
}

// expandOpencodePath 展开 ~/.config/opencode 下的相对路径。
func expandOpencodePath(rel string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "opencode", rel), nil
}
