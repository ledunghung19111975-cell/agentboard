package model

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var zoneNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// Zone 是一个分区的路径沙箱：落在 allow_roots 之内且不在 deny_roots 之内，才属于该分区。
type Zone struct {
	Name       string
	AllowRoots []string
	DenyRoots  []string
}

// Allows 报告已解析的绝对路径 p 是否属于该分区。拒绝范围优先于允许范围。
func (z Zone) Allows(p string) bool {
	return WithinAny(z.AllowRoots, p) && !WithinAny(z.DenyRoots, p)
}

// WithinAny 报告 p 是否落在 roots 当中任意一个之内。
func WithinAny(roots []string, p string) bool {
	for _, root := range roots {
		if Within(root, p) {
			return true
		}
	}
	return false
}

// Within 报告 p 是否等于 root 或位于 root 之内。先清洗两边：filepath.Rel 不会替调用方处理 `..`。
func Within(root, p string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Zones 是分区表。
type Zones []Zone

// ByName 按名称取分区。
func (zs Zones) ByName(name string) (*Zone, error) {
	for i := range zs {
		if zs[i].Name == name {
			return &zs[i], nil
		}
	}
	return nil, E(CodeZoneNotFound, "未配置分区「%s」", name)
}

// Resolve 按真实路径匹配唯一分区；命中 0 个或多个都拒绝。
func (zs Zones) Resolve(p string) (*Zone, error) {
	z, err := zs.match(p)
	if err != nil {
		return nil, err
	}
	if z == nil {
		return nil, E(CodeZoneNotFound, "路径不在任何分区的允许范围内：%s", p)
	}
	return z, nil
}

// MatchLexical 按未解析符号链接的字面路径匹配分区，用来识别跨区软链。
// 字面路径不落在任何分区时返回 (nil, nil)，交由真实路径判定。
func (zs Zones) MatchLexical(p string) (*Zone, error) {
	return zs.match(p)
}

func (zs Zones) match(p string) (*Zone, error) {
	var hits []string
	var zone *Zone
	for i := range zs {
		if zs[i].Allows(p) {
			hits = append(hits, zs[i].Name)
			zone = &zs[i]
		}
	}
	if len(hits) > 1 {
		return nil, E(CodeZoneAmbiguous, "路径同时命中多个分区（%s），拒绝执行：%s", strings.Join(hits, "、"), p)
	}
	return zone, nil
}

// Validate 检查分区表：名称合法且唯一，每个分区至少有一个允许根目录。
func (zs Zones) Validate() error {
	if len(zs) == 0 {
		return E(CodeInvalidField, "至少需要配置一个 [[zones]]")
	}
	seen := make(map[string]bool, len(zs))
	for i, z := range zs {
		switch {
		case !zoneNameRe.MatchString(z.Name):
			return E(CodeInvalidField, "zones[%d].name 只能由 1~32 个字母、数字、_、- 组成，现为「%s」", i, z.Name)
		case seen[z.Name]:
			return E(CodeInvalidField, "分区名「%s」重复", z.Name)
		case len(z.AllowRoots) == 0:
			return E(CodeInvalidField, "zones[%d]（%s）至少需要一个 allow_roots", i, z.Name)
		}
		seen[z.Name] = true
	}
	return nil
}

func expandTilde(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", E(CodeInvalidField, "无法确定用户主目录：%v", err)
		}
		return filepath.Join(home, strings.TrimPrefix(p, "~")), nil
	}
	return p, nil
}

// AbsPath 展开 ~ 并转为绝对路径。不解析符号链接，也不要求路径存在。
func AbsPath(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", E(CodeInvalidField, "路径为空")
	}
	expanded, err := expandTilde(p)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", E(CodeInvalidField, "无法转为绝对路径：%s", p)
	}
	return filepath.Clean(abs), nil
}

// ResolvePath 在 AbsPath 基础上解析符号链接；路径必须已经存在。
// 分区匹配、project_dir 与产物校验都用它的结果，字面路径不参与比较。
func ResolvePath(p string) (string, error) {
	abs, err := AbsPath(p)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", E(CodeInvalidField, "路径不存在或无法解析：%s", abs)
	}
	return filepath.Clean(resolved), nil
}

// LexicalPath 返回 abs 的字面位置：从最深处往上找到路径上最深的一个符号链接分量，
// 只解析它之上的祖先，再拼回它以下的字面尾巴。系统级软链（如 /tmp → /private/tmp）不会改变归属，
// 而分区内指向别处的软链会保留字面形式，供跨区检查使用。abs 必须已经存在。
func LexicalPath(abs string) string {
	full, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	var tail []string
	cur, curResolved := abs, filepath.Clean(full)
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		parentResolved, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return abs
		}
		if filepath.Join(parentResolved, filepath.Base(cur)) != curResolved {
			return filepath.Join(append([]string{parentResolved, filepath.Base(cur)}, tail...)...)
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur, curResolved = parent, parentResolved
	}
}

// CheckLexicalPath 在唯一真实分区确定后复核软链。除最深字面位置外，还要检查
// 每一次跳转前的路径，防止内层软链掩盖外层禁区。未命中分区的系统别名仍可用。
func (zs Zones) CheckLexicalPath(abs, resolved string, zone *Zone) error {
	if abs == resolved {
		return nil
	}
	check := func(path string) error {
		for _, z := range zs {
			if WithinAny(z.DenyRoots, path) {
				return E(CodeZoneDenied, "软链位于禁止范围内")
			}
		}
		other, err := zs.MatchLexical(path)
		if err != nil {
			return err
		}
		if other != nil && other.Name != zone.Name {
			return E(CodeZoneDenied, "不允许通过符号链接跨区选择项目目录")
		}
		return nil
	}
	if err := check(LexicalPath(abs)); err != nil {
		return err
	}
	// 从根开始展开第一个软链，再用它的目标与剩余路径重新核验。
	for hops := 0; abs != resolved; hops++ {
		if hops >= 255 {
			return E(CodeZoneDenied, "软链跳转过多")
		}
		if err := check(abs); err != nil {
			return err
		}
		parts := strings.Split(strings.TrimPrefix(abs, "/"), "/")
		cur := "/"
		found := false
		for i, part := range parts {
			cur = filepath.Join(cur, part)
			fi, err := os.Lstat(cur)
			if err != nil {
				return E(CodeZoneDenied, "无法复核软链路径")
			}
			if fi.Mode()&os.ModeSymlink == 0 {
				continue
			}
			next, err := os.Readlink(cur)
			if err != nil {
				return E(CodeZoneDenied, "无法复核软链目标")
			}
			if !filepath.IsAbs(next) {
				next = filepath.Join(filepath.Dir(cur), next)
			}
			abs = filepath.Join(next, filepath.Join(parts[i+1:]...))
			found = true
			break
		}
		if !found {
			return E(CodeZoneDenied, "软链路径在校验中发生变化")
		}
	}
	return nil
}

// NormalizeArtifact 把绝对或相对 projectDir 的产物路径规范为相对 projectDir 的路径。
// 产物必须真实存在，解析符号链接后仍在 projectDir 内，并通过分区沙箱。
func NormalizeArtifact(projectDir, raw string, z *Zone) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n") {
		return "", E(CodeArtifactRejected, "产物路径为空或含换行等非法字符")
	}
	expanded, err := expandTilde(raw)
	if err != nil {
		return "", err
	}
	var rel, resolved string
	if filepath.IsAbs(expanded) {
		// projectDir 是解析过符号链接的真实路径，绝对入参也要先解析才能比较，
		// 否则 /tmp 与 /private/tmp 这类系统软链会被误判成越界。
		if resolved, err = ResolvePath(expanded); err != nil {
			return "", E(CodeArtifactNotFound, "产物不存在：%s", raw)
		}
		if rel, err = filepath.Rel(projectDir, resolved); err != nil || rel == "." || escapes(rel) {
			return "", E(CodeArtifactRejected, "产物必须位于任务项目目录内：%s", raw).
				WithHint("也可以传相对 project_dir 的路径")
		}
	} else {
		if rel = filepath.Clean(expanded); rel == "." || escapes(rel) {
			return "", E(CodeArtifactRejected, "产物必须位于任务项目目录内：%s", raw)
		}
		if resolved, err = ResolvePath(filepath.Join(projectDir, rel)); err != nil {
			return "", E(CodeArtifactNotFound, "产物不存在：%s", raw)
		}
	}
	if !Within(projectDir, resolved) {
		return "", E(CodeArtifactRejected, "产物经符号链接指向项目目录之外：%s", raw)
	}
	if z != nil && !z.Allows(resolved) {
		return "", E(CodeArtifactRejected, "产物未通过分区「%s」的路径沙箱：%s", z.Name, raw).
			WithHint("产物不能落在 deny_roots 之内")
	}
	return rel, nil
}

// escapes 报告相对路径是否越出其基准目录。
func escapes(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
