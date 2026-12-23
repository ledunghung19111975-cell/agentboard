package model

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// 任务正文的三个固定小节标题。
const (
	SectionGoal   = "目标与范围"
	SectionCheck  = "验收清单"
	SectionReview = "验收与打回记录"
)

// frontmatter 是任务文件头部 YAML 的字段集，顺序即输出顺序。
type frontmatter struct {
	MainID       string   `yaml:"main_id,omitempty"`
	FromTaskID   string   `yaml:"from_task_id,omitempty"`
	ID           string   `yaml:"id"`
	Title        string   `yaml:"title"`
	Zone         string   `yaml:"zone"`
	ProjectDir   string   `yaml:"project_dir"`
	Status       Status   `yaml:"status"`
	Owner        Owner    `yaml:"owner"`
	Platform     string   `yaml:"platform,omitempty"`
	Next         string   `yaml:"next,omitempty"`
	Created      string   `yaml:"created"`
	Updated      string   `yaml:"updated"`
	Artifacts    []string `yaml:"artifacts,omitempty"`
	Voided       bool     `yaml:"voided,omitempty"`
	PausedReason string   `yaml:"paused_reason,omitempty"`
	ResumeWhen   string   `yaml:"resume_when,omitempty"`
}

var checkLineRe = regexp.MustCompile(`^- \[([ xX])\](?: (.*))?$`)

// MarshalTask 把任务编码为 Markdown 文件内容。
func MarshalTask(t *Task) ([]byte, error) {
	head, err := yaml.Marshal(frontmatter{
		ID:     t.ID,
		MainID: t.MainID, FromTaskID: t.FromTaskID,
		Title:        t.Title,
		Zone:         t.Zone,
		ProjectDir:   t.ProjectDir,
		Status:       t.Status,
		Owner:        t.Owner,
		Platform:     t.Platform,
		Next:         t.Next,
		Created:      t.Created,
		Updated:      t.Updated,
		Artifacts:    t.Artifacts,
		Voided:       t.Voided,
		PausedReason: t.PausedReason,
		ResumeWhen:   t.ResumeWhen,
	})
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.Write(head)
	b.WriteString("---\n")
	if p := strings.TrimSpace(t.Preamble); p != "" {
		b.WriteString(p)
		b.WriteString("\n")
	}
	// 每个小节标题前空一行，与手写 Markdown 的习惯一致。
	b.WriteString("\n## " + SectionGoal + "\n")
	if goal := strings.TrimSpace(t.Goal); goal != "" {
		b.WriteString(goal + "\n")
	}

	b.WriteString("\n## " + SectionCheck + "\n")
	for _, it := range t.Checklist {
		box := "[ ]"
		if it.Checked {
			box = "[x]"
		}
		line := "- " + box
		if it.Text != "" {
			line += " " + it.Text
		}
		b.WriteString(line + "\n")
	}
	for _, raw := range t.ChecklistExtra {
		b.WriteString(raw + "\n")
	}

	b.WriteString("\n## " + SectionReview + "\n")
	for _, ln := range t.ReviewLog {
		b.WriteString(ln + "\n")
	}
	for _, sec := range t.ExtraSections {
		b.WriteString("\n## " + sec.Title + "\n")
		for _, ln := range sec.Body {
			b.WriteString(ln + "\n")
		}
	}
	return []byte(b.String()), nil
}

// UnmarshalTask 解析任务文件。id 是文件名对应的任务编号，须与 frontmatter 的 id 一致。
func UnmarshalTask(data []byte, id string) (*Task, error) {
	t, body, err := decodeTaskHeader(data, id)
	if err != nil {
		return nil, err
	}
	t.parseBody(string(body))
	return t, nil
}

func UnmarshalTaskHeader(data []byte, id string) (*Task, error) {
	t, _, err := decodeTaskHeader(data, id)
	return t, err
}
func decodeTaskHeader(data []byte, id string) (*Task, []byte, error) {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(data, []byte("---\n")) {
		return nil, nil, E(CodeTaskFileInvalid, "任务文件缺少 frontmatter 起始行 ---")
	}
	rest := data[4:]
	end := closingDelim(rest)
	if end < 0 {
		return nil, nil, E(CodeTaskFileInvalid, "任务文件的 frontmatter 没有结束行 ---")
	}
	dec := yaml.NewDecoder(bytes.NewReader(rest[:end]))
	// 不认识的字段直接报错，避免下次写入时把手改的字段悄悄丢掉。
	dec.KnownFields(true)
	var fm frontmatter
	if err := dec.Decode(&fm); err != nil {
		return nil, nil, E(CodeTaskFileInvalid, "frontmatter 解析失败：%v", err)
	}
	t := &Task{
		ID:     fm.ID,
		MainID: fm.MainID, FromTaskID: fm.FromTaskID,
		Title:        fm.Title,
		Zone:         fm.Zone,
		ProjectDir:   fm.ProjectDir,
		Status:       fm.Status,
		Owner:        fm.Owner,
		Platform:     fm.Platform,
		Next:         fm.Next,
		Created:      fm.Created,
		Updated:      fm.Updated,
		Artifacts:    fm.Artifacts,
		Voided:       fm.Voided,
		PausedReason: fm.PausedReason,
		ResumeWhen:   fm.ResumeWhen,
	}
	if err := t.validate(id); err != nil {
		return nil, nil, err
	}
	nl := bytes.IndexByte(rest[end:], '\n')
	if nl >= 0 {
		return t, rest[end+nl+1:], nil
	}
	return t, nil, nil
}

// closingDelim 返回 frontmatter 结束行 --- 在 s 中的起始下标，找不到返回 -1。
func closingDelim(s []byte) int {
	for off := 0; off < len(s); {
		line, next := s, len(s)
		if nl := bytes.IndexByte(s[off:], '\n'); nl >= 0 {
			line, next = s[off:off+nl], off+nl+1
		}
		if strings.TrimRight(string(line), " \t") == "---" {
			return off
		}
		off = next
	}
	return -1
}

func (t *Task) validate(id string) error {
	switch {
	case t.ID != id:
		return E(CodeTaskFileInvalid, "frontmatter 的 id「%s」与文件名「%s」不一致", t.ID, id)
	case t.MainID != "" && !ValidMainID(t.MainID):
		return E(CodeTaskFileInvalid, "无效的 main_id")
	case t.FromTaskID != "" && (!ValidID(t.FromTaskID) || t.ID == t.FromTaskID):
		return E(CodeTaskFileInvalid, "无效的 from_task_id")
	case !t.Status.valid():
		return E(CodeTaskFileInvalid, "未知状态「%s」", string(t.Status))
	case !t.Owner.valid():
		return E(CodeTaskFileInvalid, "未知责任方「%s」", string(t.Owner))
	case strings.TrimSpace(t.Title) == "":
		return E(CodeTaskFileInvalid, "缺少 title")
	case t.Zone == "":
		return E(CodeTaskFileInvalid, "缺少 zone")
	case !filepath.IsAbs(t.ProjectDir):
		return E(CodeTaskFileInvalid, "project_dir 必须是绝对路径，现为「%s」", t.ProjectDir)
	}
	return nil
}

// parseBody 按二级标题切分正文。三个固定小节解析成结构化字段，其余小节原样保留。
func (t *Task) parseBody(body string) {
	var secs []Section
	t.Preamble, secs = splitSections(body)
	for _, sec := range secs {
		t.parseSection(sec)
	}
}
func splitSections(body string) (string, []Section) {
	pre, secs, _ := scanSections(body)
	return pre, secs
}

func scanSections(body string) (string, []Section, bool) {
	var pre []string
	var secs []Section
	cur := -1
	inFence := false
	for _, ln := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
		if isFence(ln) {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(ln, "## ") {
			secs = append(secs, Section{Title: strings.TrimSpace(ln[3:])})
			cur = len(secs) - 1
			continue
		}
		if cur < 0 {
			pre = append(pre, ln)
		} else {
			secs[cur].Body = append(secs[cur].Body, ln)
		}
	}
	return strings.TrimSpace(strings.Join(pre, "\n")), secs, inFence
}

func (t *Task) parseSection(sec Section) {
	switch sec.Title {
	case SectionGoal:
		t.Goal = strings.TrimSpace(strings.Join(sec.Body, "\n"))
	case SectionCheck:
		for _, ln := range sec.Body {
			if m := checkLineRe.FindStringSubmatch(strings.TrimRight(ln, " \t")); m != nil {
				t.Checklist = append(t.Checklist, CheckItem{
					Text:    strings.TrimRight(m[2], " \t"),
					Checked: m[1] != " ",
				})
			} else if strings.TrimSpace(ln) != "" {
				t.ChecklistExtra = append(t.ChecklistExtra, ln)
			}
		}
	case SectionReview:
		for _, ln := range sec.Body {
			if strings.TrimSpace(ln) != "" {
				t.ReviewLog = append(t.ReviewLog, strings.TrimRight(ln, " \t"))
			}
		}
	default:
		t.ExtraSections = append(t.ExtraSections, Section{Title: sec.Title, Body: trimBlankEdges(sec.Body)})
	}
}

// isFence 判断一行是否为 Markdown 围栏代码块的起止；围栏内的 ## 不是小节标题。
func isFence(ln string) bool {
	s := strings.TrimLeft(ln, " \t")
	return strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~")
}

func trimBlankEdges(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
