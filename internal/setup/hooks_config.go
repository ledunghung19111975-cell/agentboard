package setup

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
)

// hookTimeoutSeconds 写进各平台 Hook 条目的宿主侧兜底超时；进程内另有 500ms 硬超时。
const hookTimeoutSeconds = 5

// agyHookGroupName 是写入 Antigravity ~/.gemini/config/hooks.json 的顶层命名键。
// Antigravity 官方约定顶层键为 hook 名，事件下为扁平 handler 数组：
// {"agentboard":{"SessionStart":[{"type":"command","command":"...","timeout":5}],...}}
const agyHookGroupName = "agentboard"

// hookEventDesc 是一个要注册的 Hook 事件及其完整命令。
type hookEventDesc struct {
	name    string // SessionStart / UserPromptSubmit / PreInvocation
	command string
}

// hookCommands 构造一个平台要注册的全部 Hook 命令；Antigravity 需要显式 --event 区分事件。
func hookCommands(bin, provider string, events []string) []hookEventDesc {
	out := make([]hookEventDesc, 0, len(events))
	for _, ev := range events {
		cmd := shellQuote(bin) + " hook --provider " + provider + " " + managedMarker
		if provider == ProviderAgy {
			cmd += " --event " + ev
		}
		out = append(out, hookEventDesc{name: ev, command: cmd})
	}
	return out
}

// shellQuote 用 POSIX 单引号包住路径，防路径含空格；内部单引号按 '\” 转义。
func shellQuote(p string) string {
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// hookHandlerJSON 构造单条命令 handler（扁平结构，Antigravity 直接用，Claude/Codex 嵌在 hooks 数组里）。
func hookHandlerJSON(command string) map[string]any {
	return map[string]any{"type": "command", "command": command, "timeout": hookTimeoutSeconds}
}

// hookEntryJSON 构造 Claude / Codex 的分组 Hook 注册条目：
// {"matcher":"","hooks":[{"type":"command","command":cmd,"timeout":5}]}
func hookEntryJSON(command string) map[string]any {
	return map[string]any{
		"matcher": "",
		"hooks":   []any{hookHandlerJSON(command)},
	}
}

// splitShellWords 做最小 POSIX shell 分词（支持单引号、双引号与反斜杠转义），用于精确校验受管命令。
func splitShellWords(cmd string) ([]string, bool) {
	var words []string
	var cur strings.Builder
	inWord := false
	inSingle := false
	inDouble := false
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case inSingle:
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
		case inDouble:
			if c == '"' {
				inDouble = false
			} else if c == '\\' && i+1 < len(cmd) && (cmd[i+1] == '"' || cmd[i+1] == '\\' || cmd[i+1] == '$' || cmd[i+1] == '`') {
				i++
				cur.WriteByte(cmd[i])
			} else {
				cur.WriteByte(c)
			}
		default:
			switch c {
			case ' ', '\t', '\r', '\n':
				if inWord {
					words = append(words, cur.String())
					cur.Reset()
					inWord = false
				}
			case '\'':
				inSingle = true
				inWord = true
			case '"':
				inDouble = true
				inWord = true
			case '\\':
				if i+1 < len(cmd) {
					i++
					cur.WriteByte(cmd[i])
					inWord = true
				}
			default:
				cur.WriteByte(c)
				inWord = true
			}
		}
	}
	if inSingle || inDouble {
		return nil, false
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, true
}

// isManagedHookCommand 精确校验一条命令是否属于 agentboard 受管 Hook：
// 1. 首词 basename 必须是 agentboard，次词必须是 hook；
// 2. 必须含精确的 --managed-by agentboard（排除 --managed-by agentboard-v2 等前缀误伤）；
// 3. 若指定 provider，必须匹配 --provider <provider>。
func isManagedHookCommand(cmd, provider string) bool {
	words, ok := splitShellWords(cmd)
	if !ok || len(words) < 4 {
		return false
	}
	if filepath.Base(words[0]) != "agentboard" || words[1] != "hook" {
		return false
	}
	hasManaged := false
	hasProvider := provider == ""
	for i := 2; i < len(words); i++ {
		w := words[i]
		switch {
		case w == "--managed-by" && i+1 < len(words):
			if words[i+1] == "agentboard" {
				hasManaged = true
			}
			i++
		case w == "--managed-by=agentboard":
			hasManaged = true
		case w == "--provider" && i+1 < len(words):
			if provider != "" && words[i+1] == provider {
				hasProvider = true
			}
			i++
		case provider != "" && w == "--provider="+provider:
			hasProvider = true
		}
	}
	return hasManaged && hasProvider
}

// isManagedFlatHandler 报告一条扁平 handler 对象是否是本工具受管的 agentboard Hook。
func isManagedFlatHandler(raw json.RawMessage, provider string) bool {
	var h struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return false
	}
	return isManagedHookCommand(h.Command, provider)
}

// filterGroupedEntry 从 Claude / Codex 的分组条目 {"matcher":...,"hooks":[...]} 里
// 按 handler 粒度剥离 agentboard 受管项，保留同组内其他工具（如 cross-ping）的 handler 与其余字段。
// 返回 (保留后的字节, 是否移除过受管 handler, 该分组是否还应保留)。
func filterGroupedEntry(raw json.RawMessage, provider string) (json.RawMessage, bool, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return raw, false, true
	}
	hooksRaw, ok := obj["hooks"]
	if !ok {
		return raw, false, true
	}
	var handlers []json.RawMessage
	if err := json.Unmarshal(hooksRaw, &handlers); err != nil {
		return raw, false, true
	}
	kept := make([]json.RawMessage, 0, len(handlers))
	removed := false
	for _, h := range handlers {
		if isManagedFlatHandler(h, provider) {
			removed = true
			continue
		}
		kept = append(kept, h)
	}
	if !removed {
		return raw, false, true
	}
	if len(kept) == 0 {
		return nil, true, false
	}
	nb, err := marshalCompact(kept)
	if err != nil {
		return raw, false, true
	}
	obj["hooks"] = nb
	out, err := marshalCompact(obj)
	if err != nil {
		return raw, false, true
	}
	return out, true, true
}

// hasManagedGroupedEntry 报告一条分组条目里是否包含至少一个 agentboard 受管 handler。
func hasManagedGroupedEntry(raw json.RawMessage, provider string) bool {
	_, removed, _ := filterGroupedEntry(raw, provider)
	return removed
}

// enableHooks 把 provider 的全部 Hook 事件写入 hook 文件：已有受管条目原地替换（幂等，绝不重复），
// 其他工具（如 cross-ping）的条目与同组 handler 原样保留。返回实际注册的事件名。
func enableHooks(path, bin, provider string, events []string) ([]string, error) {
	doc, err := loadJSONDoc(path)
	if err != nil {
		return nil, err
	}
	switch provider {
	case ProviderAgy:
		return enableAgyHooks(doc, bin, events)
	case ProviderZcode:
		return enableZcodeHooks(doc, bin, events)
	default:
		return enableGroupedHooks(doc, []string{"hooks"}, bin, provider, events)
	}
}

// enableGroupedHooks 把分组 Hook 条目写入 prefix 下各事件键（Claude/Codex 用 ["hooks"]，ZCode 用 ["hooks","events"]）。
func enableGroupedHooks(doc *jsonDoc, prefix []string, bin, provider string, events []string) ([]string, error) {
	var registered []string
	for _, he := range hookCommands(bin, provider, events) {
		entry, err := marshalCompact(hookEntryJSON(he.command))
		if err != nil {
			return nil, err
		}
		pathKeys := append(append([]string(nil), prefix...), he.name)
		if err := doc.updateArray(pathKeys, func(arr []json.RawMessage) ([]json.RawMessage, bool, error) {
			out := make([]json.RawMessage, 0, len(arr)+1)
			placed := false
			for _, raw := range arr {
				kept, removed, keepGroup := filterGroupedEntry(raw, provider)
				if !removed {
					out = append(out, raw)
					continue
				}
				if keepGroup {
					// 混合分组：先保留剥离后的其他工具 handler，绝不连带抹掉。
					out = append(out, kept)
					continue
				}
				if !placed {
					// 纯受管分组原地替换，保持数组里其他条目的相对位置。
					out = append(out, entry)
					placed = true
				}
			}
			if !placed {
				out = append(out, entry)
			}
			return out, !rawArrayEqual(arr, out), nil
		}); err != nil {
			return nil, err
		}
		registered = append(registered, he.name)
	}
	return registered, doc.save()
}

// enableZcodeHooks 按 ZCode ~/.zcode/cli/config.json 的 hooks.enabled + hooks.events.<Event> 写入：
// 若 hooks.enabled 尚未设置则置为 true（ZCode 默认关闭）；若用户显式设过 false 则保留原值绝不强改。
func enableZcodeHooks(doc *jsonDoc, bin string, events []string) ([]string, error) {
	if _, ok := lookup(doc.root, []string{"hooks", "enabled"}); !ok {
		if err := doc.setValue(true, "hooks", "enabled"); err != nil {
			return nil, err
		}
	}
	return enableGroupedHooks(doc, []string{"hooks", "events"}, bin, ProviderZcode, events)
}

// isZcodeHooksDisabled 检查 ZCode 配置文件里的 hooks.enabled 是否被用户显式设为 false。
func isZcodeHooksDisabled(path string) bool {
	doc, err := loadJSONDoc(path)
	if err != nil || !doc.existed {
		return false
	}
	raw, ok := lookup(doc.root, []string{"hooks", "enabled"})
	if !ok {
		return false
	}
	var enabled bool
	return json.Unmarshal(raw, &enabled) == nil && !enabled
}

// enableAgyHooks 按 Antigravity 官方 hooks.json 格式写入：
// 顶层 "agentboard" 下每个事件是扁平 handler 数组，同时顺带清理历史旧格式 "hooks" 下的残留受管条目。
func enableAgyHooks(doc *jsonDoc, bin string, events []string) ([]string, error) {
	var registered []string
	for _, he := range hookCommands(bin, ProviderAgy, events) {
		handler, err := marshalCompact(hookHandlerJSON(he.command))
		if err != nil {
			return nil, err
		}
		if err := doc.updateArray([]string{agyHookGroupName, he.name}, func(arr []json.RawMessage) ([]json.RawMessage, bool, error) {
			out := make([]json.RawMessage, 0, len(arr)+1)
			placed := false
			for _, raw := range arr {
				if !isManagedFlatHandler(raw, ProviderAgy) {
					out = append(out, raw)
					continue
				}
				if !placed {
					out = append(out, handler)
					placed = true
				}
			}
			if !placed {
				out = append(out, handler)
			}
			return out, !rawArrayEqual(arr, out), nil
		}); err != nil {
			return nil, err
		}
		registered = append(registered, he.name)
	}
	// 若曾写过旧的顶层 "hooks" 容器，顺带只清其中的 agy 受管残留，不惊动其他工具。
	if _, err := stripManagedFromPrefix(doc, []string{"hooks"}, ProviderAgy, events, true); err != nil {
		return nil, err
	}
	return registered, doc.save()
}

func rawArrayEqual(a, b []json.RawMessage) bool {
	ab, err1 := marshalCompact(a)
	bb, err2 := marshalCompact(b)
	return err1 == nil && err2 == nil && bytes.Equal(ab, bb)
}

// disableHooks 从 hook 文件精准移除全部受管条目，返回被移除的事件名。
// 保留同一事件数组与同一 matcher 分组下其他工具的 handler；专用 Hook 文件撤空后复核并发修改再删除，通用设置文件绝不删除。
func disableHooks(path, provider string, events []string, dedicated bool) ([]string, error) {
	doc, err := loadJSONDoc(path)
	if err != nil {
		return nil, err
	}
	if !doc.existed {
		return nil, nil
	}
	var removed []string
	switch provider {
	case ProviderAgy:
		r1, err := stripManagedFromPrefix(doc, []string{agyHookGroupName}, ProviderAgy, events, false)
		if err != nil {
			return nil, err
		}
		r2, err := stripManagedFromPrefix(doc, []string{"hooks"}, ProviderAgy, events, true)
		if err != nil {
			return nil, err
		}
		removed = mergeUniqueStrings(r1, r2)
	case ProviderZcode:
		var err error
		removed, err = stripManagedFromPrefix(doc, []string{"hooks", "events"}, ProviderZcode, events, true)
		if err != nil {
			return nil, err
		}
	default:
		var err error
		removed, err = stripManagedFromPrefix(doc, []string{"hooks"}, provider, events, true)
		if err != nil {
			return nil, err
		}
	}
	if len(removed) == 0 {
		// 未删掉任何受管条目：绝不清理用户原本就存在的空容器或空 hooks.json。
		return nil, nil
	}
	if doc.dirty && dedicated && doc.emptyObject() {
		// 专用 Hook 文件因本次撤回而整体变空：复核未被并发改动后删除（绝不删通用设置文件）。
		return removed, doc.removeIfUnchanged()
	}
	return removed, doc.save()
}

// stripManagedFromPrefix 从 prefix（["hooks"]、["agentboard"] 或 ["hooks","events"]）中剥离受管条目。
// grouped=true 时按分组条目剥离（同时兼容扁平 handler），grouped=false 时按扁平 handler 剥离。
// 只有真正移除过受管条目时，才会把撤空的该 prefix 容器一起清理（不动其外层的其他字段如 ZCode 的 hooks.enabled）。
func stripManagedFromPrefix(doc *jsonDoc, prefix []string, provider string, events []string, grouped bool) ([]string, error) {
	var removed []string
	for _, ev := range events {
		keys := append(append([]string(nil), prefix...), ev)
		arr, ok, err := doc.arrayAt(keys...)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		kept := make([]json.RawMessage, 0, len(arr))
		hadManaged := false
		for _, raw := range arr {
			if grouped {
				if isManagedFlatHandler(raw, provider) {
					hadManaged = true
					continue
				}
				next, rem, keepGroup := filterGroupedEntry(raw, provider)
				if rem {
					hadManaged = true
					if keepGroup {
						kept = append(kept, next)
					}
					continue
				}
				kept = append(kept, raw)
				continue
			}
			if isManagedFlatHandler(raw, provider) {
				hadManaged = true
				continue
			}
			kept = append(kept, raw)
		}
		if !hadManaged {
			continue
		}
		removed = append(removed, ev)
		if len(kept) == 0 {
			if _, err := doc.removeKey(keys...); err != nil {
				return nil, err
			}
			continue
		}
		if err := doc.updateArray(keys, func([]json.RawMessage) ([]json.RawMessage, bool, error) {
			return kept, true, nil
		}); err != nil {
			return nil, err
		}
	}
	if len(removed) > 0 {
		if raw, ok := lookup(doc.root, prefix); ok {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(raw, &m); err == nil && len(m) == 0 {
				if _, err := doc.removeKey(prefix...); err != nil {
					return nil, err
				}
			}
		}
	}
	return removed, nil
}

func mergeUniqueStrings(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, s := range b {
		if !contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// hookManagedEvents 读出 hook 文件里受管条目覆盖的事件名，供 status 使用。
func hookManagedEvents(path, provider string, events []string) ([]string, error) {
	doc, err := loadJSONDoc(path)
	if err != nil {
		return nil, err
	}
	if !doc.existed {
		return nil, nil
	}
	prefixes := [][]string{{"hooks"}}
	switch provider {
	case ProviderAgy:
		prefixes = [][]string{{agyHookGroupName}, {"hooks"}}
	case ProviderZcode:
		prefixes = [][]string{{"hooks", "events"}}
	}
	var managed []string
	for _, ev := range events {
		found := false
		for _, prefix := range prefixes {
			keys := append(append([]string(nil), prefix...), ev)
			arr, ok, err := doc.arrayAt(keys...)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			for _, raw := range arr {
				if isManagedFlatHandler(raw, provider) || hasManagedGroupedEntry(raw, provider) {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if found {
			managed = append(managed, ev)
		}
	}
	return managed, nil
}
