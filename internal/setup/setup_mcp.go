package setup

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// enableMCP 托管写入一个平台的 MCP 配置，返回给用户的摘要。
func enableMCP(o *Options, p paths, bin string) (string, error) {
	target, _ := mcpTargetFile(p)
	if p.toml {
		changed, skipped, err := applyCodexTOML(target, bin, true)
		if err != nil {
			return "", err
		}
		if skipped {
			return fmt.Sprintf("检测到手工配置的 [%s]，已保留原配置不覆盖；MCP 未改动", codexTableID), nil
		}
		_ = changed
		return fmt.Sprintf("MCP 已托管 %s（受管注释块）", displayPath(o.Home, target)), nil
	}
	doc, err := loadJSONDoc(target)
	if err != nil {
		return "", err
	}
	keys := mcpKeys(p)
	if raw, ok := lookup(doc.root, keys); ok && !managedMCPShape(raw, p.zcodeStyle) {
		return "检测到手工配置的 agentboard MCP，已保留原配置不覆盖；MCP 未改动", nil
	}
	if p.zcodeStyle {
		err = doc.setValue(map[string]any{
			"type":    "stdio",
			"command": bin,
			"args":    []string{"mcp", "--auto-zone"},
			"enabled": true,
		}, keys...)
	} else {
		err = doc.setValue(map[string]any{
			"command": bin,
			"args":    []string{"mcp", "--auto-zone"},
		}, keys...)
	}
	if err != nil {
		return "", err
	}
	if err := doc.save(); err != nil {
		return "", err
	}
	note := fmt.Sprintf("MCP 已托管 %s", displayPath(o.Home, target))
	// 旧候选位置若残留本工具的受管条目（如配置目录切换过），一并清掉，避免双份注册。
	for _, other := range p.mcpTargets {
		if other == target || !fileExists(other) {
			continue
		}
		removed, err := removeManagedEntry(other, keys, p.zcodeStyle)
		if err != nil {
			return "", err
		}
		if removed {
			note += fmt.Sprintf("（已清理旧位置 %s 的受管条目）", displayPath(o.Home, other))
		}
	}
	return note, nil
}

// removeManagedEntry 从一个 JSON 配置里移除受管形状的 agentboard 条目；手工形状绝不动。
func removeManagedEntry(path string, keys []string, zcodeStyle bool) (bool, error) {
	doc, err := loadJSONDoc(path)
	if err != nil {
		return false, err
	}
	if !doc.existed {
		return false, nil
	}
	raw, ok := lookup(doc.root, keys)
	if !ok || !managedMCPShape(raw, zcodeStyle) {
		return false, nil
	}
	removed, err := doc.removeKey(keys...)
	if err != nil {
		return false, err
	}
	if !removed {
		return false, nil
	}
	return true, doc.save()
}

// disableMCP 撤回受管 MCP 条目；手工配置绝不删。
// JSON 平台遍历全部候选文件（如 agy 的 config/ 与 antigravity/ 两个位置），受管条目逐一清理，不留孤儿。
func disableMCP(o *Options, p paths) (string, error) {
	if p.toml {
		target, _ := mcpTargetFile(p)
		changed, _, err := applyCodexTOML(target, "", false)
		if err != nil {
			return "", err
		}
		if changed {
			return fmt.Sprintf("已移除受管 MCP 块（%s）", displayPath(o.Home, target)), nil
		}
		return "未发现受管配置", nil
	}
	keys := mcpKeys(p)
	var cleaned []string
	manual := false
	for _, target := range p.mcpTargets {
		if !fileExists(target) {
			continue
		}
		doc, err := loadJSONDoc(target)
		if err != nil {
			return "", err
		}
		raw, ok := lookup(doc.root, keys)
		if !ok {
			continue
		}
		if !managedMCPShape(raw, p.zcodeStyle) {
			manual = true
			continue
		}
		removed, err := doc.removeKey(keys...)
		if err != nil {
			return "", err
		}
		if removed {
			// 通用设置文件绝不删除；mcpServers/mcp 容器即使变空也保留，不惊动客户端其他配置。
			if err := doc.save(); err != nil {
				return "", err
			}
			cleaned = append(cleaned, displayPath(o.Home, target))
		}
	}
	switch {
	case len(cleaned) > 0:
		return fmt.Sprintf("已撤回 MCP（%s）", strings.Join(cleaned, "、")), nil
	case manual:
		return "检测到手工配置的 agentboard MCP，按约定不删除", nil
	default:
		return "未发现受管配置", nil
	}
}

// mcpKeys 是各平台 MCP 条目的 JSON 键路径。
func mcpKeys(p paths) []string {
	if p.zcodeStyle {
		return []string{"mcp", "servers", "agentboard"}
	}
	return []string{"mcpServers", "agentboard"}
}

// lookup 只读沿 keys 取 JSON 值。逐层解码必须用全新 map：
// json.Unmarshal 对非 nil 的 map 目标是「合并进现有 map」，直接复用 d.root 会把嵌套键泄漏到顶层。
func lookup(obj map[string]json.RawMessage, keys []string) (json.RawMessage, bool) {
	cur := obj
	for i, key := range keys {
		raw, ok := cur[key]
		if !ok {
			return nil, false
		}
		if i == len(keys)-1 {
			return raw, true
		}
		var next map[string]json.RawMessage
		if err := json.Unmarshal(raw, &next); err != nil || next == nil {
			return nil, false
		}
		cur = next
	}
	return nil, false
}

// managedMCPShape 报告 MCP 条目是否为本工具写入的受管形状：
// claude/agy 恰为 {command, args}；zcode 恰为 {type, command, args, enabled}。
// 多出 env 等任何自定义字段都视为手工配置。
func managedMCPShape(raw json.RawMessage, zcodeStyle bool) bool {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return false
	}
	want := 2
	if zcodeStyle {
		want = 4
	}
	if len(m) != want {
		return false
	}
	var cmd string
	if err := json.Unmarshal(m["command"], &cmd); err != nil || cmd == "" || filepath.Base(cmd) != "agentboard" {
		return false
	}
	var args []string
	if err := json.Unmarshal(m["args"], &args); err != nil || len(args) != 2 || args[0] != "mcp" || args[1] != "--auto-zone" {
		return false
	}
	if !zcodeStyle {
		return true
	}
	var typ string
	if err := json.Unmarshal(m["type"], &typ); err != nil || typ != "stdio" {
		return false
	}
	var enabled bool
	if err := json.Unmarshal(m["enabled"], &enabled); err != nil || !enabled {
		return false
	}
	return true
}

// displayPath 把用户主目录前缀缩写为 ~，输出更可读；主目录之外的路径原样返回。
func displayPath(home, path string) string {
	if home == "" {
		return path
	}
	rel, err := filepath.Rel(home, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return path
	}
	return "~/" + rel
}
