// Package config 读取 agentboard 的配置文件，并解析其中的分区路径沙箱。
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"agentboard/internal/model"
)

// FileName 是配置文件名。
const FileName = "config.toml"

// DefaultZone 是无配置文件时唯一分区的名字。
const DefaultZone = "personal"

// Config 是生效配置。
type Config struct {
	// DataDir 是数据目录的绝对路径。
	DataDir string
	// Zones 的根目录都已解析符号链接，可直接与 ResolvePath 的结果比较。
	Zones model.Zones
	// SwiftBarPlugin 是要跟随写盘刷新的 SwiftBar 插件名；空串表示关闭。
	SwiftBarPlugin string
}

// DefaultPath 返回默认配置文件路径：$XDG_CONFIG_HOME/agentboard/config.toml，缺省在 ~/.config 下。
func DefaultPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "agentboard", FileName), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法确定用户主目录: %w", err)
	}
	return filepath.Join(home, ".config", "agentboard", FileName), nil
}

// Default 返回无配置文件时的配置：数据目录 ~/.local/share/agentboard，单一分区 personal 覆盖用户主目录。
func Default() *Config {
	home, err := os.UserHomeDir()
	if err == nil {
		if resolved, err := model.ResolvePath(home); err == nil {
			home = resolved
		}
	}
	return &Config{
		DataDir: defaultDataDir(),
		Zones:   model.Zones{{Name: DefaultZone, AllowRoots: []string{home}}},
	}
}

func defaultDataDir() string {
	base := filepath.Join("~", ".local", "share")
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		base = dir
	}
	abs, err := model.AbsPath(base)
	if err != nil {
		return base
	}
	return filepath.Join(abs, "agentboard")
}

// Load 读取配置文件。文件不存在时返回 Default()；文件存在则必须完整合法，不回退默认值。
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取配置 %s: %w", path, err)
	}
	doc, err := parseTOML(string(data))
	if err != nil {
		return nil, fmt.Errorf("配置 %s %v", path, err)
	}
	cfg, err := fromDoc(doc)
	if err != nil {
		return nil, fmt.Errorf("配置 %s：%v", path, err)
	}
	return cfg, nil
}

func fromDoc(doc *tomlDoc) (*Config, error) {
	for _, key := range doc.vals.keys {
		switch key {
		case "data_dir", "swiftbar_plugin":
		default:
			return nil, fmt.Errorf("未知配置项 %s", key)
		}
	}
	for name := range doc.subs {
		return nil, fmt.Errorf("未知配置节 [%s]", name)
	}
	for name := range doc.arrs {
		if name != "zones" {
			return nil, fmt.Errorf("未知配置节 [[%s]]", name)
		}
	}

	cfg := &Config{DataDir: defaultDataDir()}
	if v, ok := doc.vals.get("data_dir"); ok {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("data_dir 必须是字符串")
		}
		dir, err := model.AbsPath(s)
		if err != nil {
			return nil, err
		}
		cfg.DataDir = dir
	}
	// 数据目录可能尚未创建；已存在时解析符号链接，和其他路径保持同一口径。
	if resolved, err := model.ResolvePath(cfg.DataDir); err == nil {
		cfg.DataDir = resolved
	}
	if v, ok := doc.vals.get("swiftbar_plugin"); ok {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("swiftbar_plugin 必须是字符串")
		}
		if err := validPluginName(s); err != nil {
			return nil, err
		}
		cfg.SwiftBarPlugin = s
	}

	for i, zt := range doc.arrs["zones"] {
		for _, key := range zt.keys {
			if key != "name" && key != "allow_roots" && key != "deny_roots" {
				if key == "data_dir" || key == "swiftbar_plugin" {
					return nil, fmt.Errorf("zones[%d] 不支持配置项 %s（顶层配置项要写在 [[zones]] 之前）", i, key)
				}
				return nil, fmt.Errorf("zones[%d] 不支持配置项 %s", i, key)
			}
		}
		name := ""
		if v, ok := zt.get("name"); ok {
			name, ok = v.(string)
			if !ok {
				return nil, fmt.Errorf("zones[%d].name 必须是字符串", i)
			}
		}
		allow, err := stringList(zt, "allow_roots", true)
		if err != nil {
			return nil, fmt.Errorf("zones[%d]（%s）%v", i, name, err)
		}
		deny, err := stringList(zt, "deny_roots", false)
		if err != nil {
			return nil, fmt.Errorf("zones[%d]（%s）%v", i, name, err)
		}
		zone := model.Zone{Name: strings.TrimSpace(name)}
		// 根目录必须真实存在：写错的 allow_roots 会让分区永远匹配不上，写错的 deny_roots 则等于没有防护。
		for _, key := range []struct {
			name string
			src  []string
			dst  *[]string
		}{{"allow_roots", allow, &zone.AllowRoots}, {"deny_roots", deny, &zone.DenyRoots}} {
			for _, root := range key.src {
				resolved, err := model.ResolvePath(root)
				if err != nil {
					return nil, fmt.Errorf("zones[%d]（%s）%s %s", i, zone.Name, key.name, err)
				}
				*key.dst = append(*key.dst, resolved)
			}
		}
		cfg.Zones = append(cfg.Zones, zone)
	}
	// 配置文件里没写分区时沿用默认的单一分区，与「没有配置文件」保持一致，而不是拒绝启动。
	if len(cfg.Zones) == 0 {
		cfg.Zones = Default().Zones
	}
	if err := cfg.Zones.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func stringList(t *tomlTable, key string, required bool) ([]string, error) {
	v, ok := t.get(key)
	if !ok {
		if required {
			return nil, fmt.Errorf("%s 必填", key)
		}
		return nil, nil
	}
	arr, ok := v.([]tomlValue)
	if !ok {
		return nil, fmt.Errorf("%s 必须是字符串数组", key)
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		s, ok := item.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, fmt.Errorf("%s[%d] 必须是非空字符串", key, i)
		}
		out = append(out, s)
	}
	return out, nil
}

// validPluginName 校验 swiftbar_plugin：只放行单段文件名，字符集限定为字母、数字、点、下划线、连字符，
// 天然排除路径分隔符、空白、控制字符与 URL 分隔符。短插件名（agentboard）与完整文件名（agentboard.1h.sh）都合法。
func validPluginName(s string) error {
	if s == "" {
		return nil
	}
	if s == "." || s == ".." {
		return fmt.Errorf("swiftbar_plugin 不能是 %q", s)
	}
	if len(s) > 128 {
		return fmt.Errorf("swiftbar_plugin 过长（%d 字节，上限 128）", len(s))
	}
	for _, r := range s {
		if !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '.' || r == '_' || r == '-') {
			return fmt.Errorf("swiftbar_plugin 含不支持的字符 %q（只允许字母、数字、点、下划线、连字符）", r)
		}
	}
	return nil
}
