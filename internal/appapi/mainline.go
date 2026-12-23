//go:build appapi

package appapi

import (
	"encoding/json"
	"strings"

	"agentboard/internal/board"
	"agentboard/internal/model"
)

type MainLineJSON struct {
	ID         string           `json:"id"`
	Title      string           `json:"title"`
	Zone       string           `json:"zone"`
	ProjectDir string           `json:"project_dir"`
	Status     model.MainStatus `json:"status"`
	Created    string           `json:"created"`
	Updated    string           `json:"updated"`
	Goal       string           `json:"goal"`
	SHA256     string           `json:"sha256"`
}

type MainLineSummaryJSON struct {
	MainLineJSON
	DoneCount   int `json:"done_count"`
	VoidedCount int `json:"voided_count"`
	ReviewCount int `json:"review_count"`
	DoingCount  int `json:"doing_count"`
	TodoCount   int `json:"todo_count"`
	PausedCount int `json:"paused_count"`
}
type AcceptResult struct {
	ID                   string    `json:"id"`
	Status               string    `json:"status"`
	Spawned              *TaskJSON `json:"spawned,omitempty"`
	InheritedMainDropped bool      `json:"inherited_main_dropped"`
}

func mainJSON(e board.MainEntry) MainLineJSON {
	m := e.Main
	return MainLineJSON{m.ID, m.Title, m.Zone, m.ProjectDir, m.Status, m.Created, m.Updated, m.Goal, e.SHA256}
}
func mainSummaryJSON(m board.MainSummary) MainLineSummaryJSON {
	return MainLineSummaryJSON{mainJSON(m.MainEntry), m.DoneCount, m.VoidedCount, m.ReviewCount, m.DoingCount, m.TodoCount, m.PausedCount}
}
func taskList(entries []board.Entry) []TaskJSON {
	tasks := make([]TaskJSON, 0, len(entries))
	for _, e := range entries {
		tasks = append(tasks, toTaskJSON(e))
	}
	return tasks
}

type mainWrite struct {
	ID  string `json:"id"`
	SHA string `json:"expected_sha256"`
}

func (s *Server) mainOperation(op string, raw json.RawMessage) (any, error) {
	var entry board.MainEntry
	var err error
	switch op {
	case "main_create":
		var p struct {
			Title      string `json:"title"`
			ProjectDir string `json:"project_dir"`
			Goal       string `json:"goal"`
			Zone       string `json:"zone"`
		}
		if err := decodeParams(raw, &p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.ProjectDir) == "" {
			return nil, model.E(model.CodeMissingField, "project_dir 必填")
		}
		entry, err = s.b.CreateMainEntry(model.CreateMainInput{Title: p.Title, ProjectDir: p.ProjectDir, Goal: p.Goal, Zone: p.Zone})
	case "main_edit":
		var p struct {
			mainWrite
			Title string  `json:"title"`
			Goal  *string `json:"goal"`
		}
		if err := decodeParams(raw, &p); err != nil {
			return nil, err
		}
		if err := requireSHA(p.SHA); err != nil {
			return nil, err
		}
		entry, err = s.b.EditMainEntry(p.ID, p.SHA, model.EditMainInput{Title: p.Title, Goal: p.Goal})
	case "main_finish", "main_reopen":
		var p mainWrite
		if err := decodeParams(raw, &p); err != nil {
			return nil, err
		}
		if err := requireSHA(p.SHA); err != nil {
			return nil, err
		}
		if op == "main_finish" {
			entry, err = s.b.FinishMainEntry(p.ID, p.SHA)
		} else {
			entry, err = s.b.ReopenMainEntry(p.ID, p.SHA)
		}
	case "set_main":
		var p struct {
			mainWrite
			MainID *string `json:"main_id"`
		}
		if err := decodeParams(raw, &p); err != nil {
			return nil, err
		}
		if err := requireSHA(p.SHA); err != nil {
			return nil, err
		}
		if p.MainID == nil {
			return nil, model.E(model.CodeMissingField, "main_id 必填，解绑请传空字符串")
		}
		e, err := s.b.SetTaskMainEntry(p.ID, p.SHA, *p.MainID)
		if err != nil {
			return nil, err
		}
		return toTaskJSON(e), nil
	case "main_timeline":
		var p struct {
			ID string `json:"id"`
		}
		if err := decodeParams(raw, &p); err != nil {
			return nil, err
		}
		t, err := s.b.GetMainTimeline(p.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"main": mainSummaryJSON(t.Main), "active_tasks": taskList(t.ActiveTasks), "history_tasks": taskList(t.HistoryTasks), "warnings": append([]string{}, t.Warnings...)}, nil
	default:
		return nil, model.E(model.CodeInvalidArgument, "未知主线操作")
	}
	if err != nil {
		return nil, err
	}
	return mainJSON(entry), nil
}
