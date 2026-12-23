package model

import (
	"bytes"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

type MainStatus string

const (
	MainStatusActive MainStatus = "进行中"
	MainStatusDone   MainStatus = "已完成"
	MaxMainGoalRunes            = 2000
	mainGoalSection             = "目标与说明"
)

type MainLine struct {
	ID            string     `yaml:"id"`
	Title         string     `yaml:"title"`
	Zone          string     `yaml:"zone"`
	ProjectDir    string     `yaml:"project_dir"`
	Status        MainStatus `yaml:"status"`
	Created       string     `yaml:"created"`
	Updated       string     `yaml:"updated"`
	Goal          string     `yaml:"-"`
	ExtraSections []Section  `yaml:"-"`
	Preamble      string     `yaml:"-"`
}
type CreateMainInput struct{ Title, Goal, ProjectDir, Zone string }
type EditMainInput struct {
	Title string
	Goal  *string // nil 保留现值，空串清空。
}

func (m *MainLine) Edit(in EditMainInput, now time.Time) (bool, error) {
	title, goal := oneLine(in.Title), m.Goal
	if in.Goal != nil {
		goal = strings.TrimSpace(*in.Goal)
	}
	if err := checkText("title", title, MaxTitleRunes); err != nil {
		return false, err
	}
	if err := validateGoal(goal); err != nil {
		return false, err
	}
	if m.Title == title && m.Goal == goal {
		return false, nil
	}
	m.Title, m.Goal, m.Updated = title, goal, now.Format(dateLayout)
	return true, nil
}

func (m *MainLine) validate(id string) error {
	if !ValidMainID(m.ID) || m.ID != id || !filepath.IsAbs(m.ProjectDir) || strings.TrimSpace(m.Zone) == "" ||
		(m.Status != MainStatusActive && m.Status != MainStatusDone) || strings.TrimSpace(m.Title) == "" ||
		strings.ContainsAny(m.Title, "\r\n") || utf8.RuneCountInString(m.Title) > MaxTitleRunes || utf8.RuneCountInString(m.Goal) > MaxMainGoalRunes {
		return E(CodeMainFileInvalid, "主线 %s 编号、路径或字段无效", id)
	}
	return nil
}

func MarshalMain(m *MainLine) ([]byte, error) {
	if err := m.validate(m.ID); err != nil {
		return nil, err
	}
	head, err := yaml.Marshal(m)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.Write(head)
	b.WriteString("---\n")
	if p := strings.TrimSpace(m.Preamble); p != "" {
		b.WriteString(p + "\n")
	}
	b.WriteString("\n## " + mainGoalSection + "\n")
	if goal := strings.TrimSpace(m.Goal); goal != "" {
		b.WriteString(goal + "\n")
	}
	for _, s := range m.ExtraSections {
		b.WriteString("\n## " + s.Title + "\n")
		for _, line := range s.Body {
			b.WriteString(line + "\n")
		}
	}
	return []byte(b.String()), nil
}

func UnmarshalMain(data []byte, id string) (*MainLine, error) {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	rest, ok := bytes.CutPrefix(data, []byte("---\n"))
	end := closingDelim(rest)
	if !ok || end < 0 || !utf8.Valid(data) {
		return nil, E(CodeMainFileInvalid, "主线 %s 文件格式无效", id)
	}
	dec := yaml.NewDecoder(bytes.NewReader(rest[:end]))
	dec.KnownFields(true)
	var m MainLine
	if err := dec.Decode(&m); err != nil {
		return nil, E(CodeMainFileInvalid, "主线 %s 文件头无效：%v", id, err)
	}
	_, body, _ := bytes.Cut(rest[end:], []byte("\n"))
	pre, secs := splitSections(string(body))
	m.Preamble = pre
	seenGoal := false
	for _, s := range secs {
		if s.Title == mainGoalSection {
			if seenGoal {
				return nil, E(CodeMainFileInvalid, "主线 %s 目标小节重复", id)
			}
			seenGoal = true
			m.Goal = strings.TrimSpace(strings.Join(s.Body, "\n"))
		} else {
			s.Body = trimBlankEdges(s.Body)
			m.ExtraSections = append(m.ExtraSections, s)
		}
	}
	if err := m.validate(id); err != nil {
		return nil, err
	}
	return &m, nil
}
