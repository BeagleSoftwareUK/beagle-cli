package tui

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/parse"
)

// target is what a write key would act on, read from the row under the
// cursor and the record the screen is about.
type target struct {
	task *api.Task
	// The project time is logged on and a new task joins.
	projectID, projectName string
	customerID             string
	// Where a note goes: the record the screen is about, or the row.
	noteKind, noteID, noteOn string
}

func (m *Model) target() target {
	var t target
	s := m.top()

	// What the screen is about is known from the moment it opens, before its
	// record has loaded, so a note or a new task never goes astray on a slow
	// link.
	switch s.kind {
	case "project":
		t.projectID, t.projectName = s.about, s.title
		t.noteKind, t.noteID, t.noteOn = "project", s.about, s.title
	case "customer":
		t.customerID = s.about
		t.noteKind, t.noteID, t.noteOn = "customer", s.about, s.title
	case "task":
		if task, ok := s.record.(api.Task); ok {
			t.task = &task
		}
	}

	// Then the row under the cursor fills in whatever the screen left open:
	// on a customer's project list, `a` writes on the customer and `t` logs
	// time on the project.
	if r, ok := s.pane().selected(); ok {
		switch v := r.data.(type) {
		case api.Task:
			if t.task == nil {
				t.task = &v
			}
		case api.Project:
			name := joinNonEmpty(" ", str(v.Reference), v.Name)
			if t.projectID == "" {
				t.projectID, t.projectName = v.ID, name
			}
			if t.noteKind == "" {
				t.noteKind, t.noteID, t.noteOn = "project", v.ID, name
			}
		case api.Customer:
			if t.noteKind == "" {
				t.customerID = v.ID
				t.noteKind, t.noteID, t.noteOn = "customer", v.ID, customerName(v)
			}
		}
	}
	if t.projectID == "" && t.task != nil && str(t.task.ProjectID) != "" {
		t.projectID, t.projectName = str(t.task.ProjectID), "the project of "+str(t.task.TaskNumber)
	}
	return t
}

func (m *Model) toggleTask() tea.Cmd {
	t := m.target()
	if t.task == nil {
		m.warn("Move to a task first.")
		return nil
	}
	task, client, ctx := *t.task, m.client, m.ctx
	label := joinNonEmpty(" ", str(task.TaskNumber), str(task.Name))
	return func() tea.Msg {
		if task.Completed != nil && *task.Completed {
			_, err := client.ReopenTask(ctx, task.ID)
			return doneMsg{text: "Reopened " + label + ".", err: err}
		}
		_, err := client.CompleteTask(ctx, task.ID)
		return doneMsg{text: "Completed " + label + ".", err: err}
	}
}

func (m *Model) newTask() tea.Cmd {
	t := m.target()
	title := "New task"
	// A task made on a project or customer screen belongs to it.
	onProject, onCustomer := m.top().kind == "project", m.top().kind == "customer"
	switch {
	case onProject:
		title += " on " + t.projectName
	case onCustomer:
		title += " for " + t.noteOn
	}
	client, ctx, now := m.client, m.ctx, m.now
	m.overlay = newForm(title, func(v []string) (tea.Cmd, error) {
		task := api.NewTask{Name: v[0], Status: "todo", Description: v[2]}
		if v[1] != "" {
			due, err := parse.Date(v[1], now())
			if err != nil {
				return nil, err
			}
			task.DueDate = due
		}
		if onProject {
			task.ProjectID = t.projectID
		}
		if onCustomer {
			task.CustomerID = t.customerID
		}
		return func() tea.Msg {
			made, err := client.CreateTask(ctx, task)
			return doneMsg{text: "Added " + joinNonEmpty(" ", str(made.TaskNumber), str(made.Name)) + ".", err: err}
		}, nil
	}, field("Name", "what needs doing", true), field("Due", "DD/MM/YYYY, today, tomorrow (optional)", false), field("Details", "optional", false))
	return nil
}

const noNoteTarget = "Open a customer or a project to add a note to it."

func (m *Model) addNote() tea.Cmd {
	t := m.target()
	if t.noteKind == "" {
		m.warn(noNoteTarget)
		return nil
	}
	m.overlay = newForm("Note on "+t.noteOn, func(v []string) (tea.Cmd, error) {
		return m.saveNote(t, v[0]), nil
	}, field("Note", "one line; press e instead for your editor", true))
	return nil
}

func (m *Model) saveNote(t target, text string) tea.Cmd {
	client, ctx := m.client, m.ctx
	return func() tea.Msg {
		_, err := client.CreateNote(ctx, t.noteKind, t.noteID, text)
		return doneMsg{text: "Note added to " + t.noteOn + ".", err: err}
	}
}

// editedMsg is the editor closing.
type editedMsg struct {
	path string
	to   target
	err  error
}

func (editedMsg) app() {}

// editNote writes the note in $EDITOR, for anything longer than a line.
func (m *Model) editNote() tea.Cmd {
	t := m.target()
	if t.noteKind == "" {
		m.warn(noNoteTarget)
		return nil
	}
	file, err := os.CreateTemp("", "beagle-note-*.md")
	if err != nil {
		m.warn(err.Error())
		return nil
	}
	path := file.Name()
	file.Close()
	return m.runEditor(path, func(err error) tea.Msg { return editedMsg{path: path, to: t, err: err} })
}

func (m *Model) edited(msg editedMsg) tea.Cmd {
	defer os.Remove(msg.path)
	if msg.err != nil {
		m.warn("The editor did not finish: " + msg.err.Error())
		return nil
	}
	raw, err := os.ReadFile(msg.path)
	if err != nil {
		m.warn(err.Error())
		return nil
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		m.say("Nothing was written, so no note was added.")
		return nil
	}
	return m.saveNote(msg.to, text)
}

func (m *Model) logTime() tea.Cmd {
	t := m.target()
	if t.projectID == "" {
		m.warn("Time is logged on a project. Open one, or move to one of its tasks.")
		return nil
	}
	title := "Log time on " + t.projectName
	taskID := ""
	if t.task != nil && str(t.task.ProjectID) == t.projectID {
		taskID = t.task.ID
		title = fmt.Sprintf("Log time on %s (%s)", joinNonEmpty(" ", str(t.task.TaskNumber), str(t.task.Name)), t.projectName)
	}
	client, ctx, now := m.client, m.ctx, m.now
	date := field("Date", "DD/MM/YYYY, today, yesterday", true)
	date.input.SetValue("today")
	m.overlay = newForm(title, func(v []string) (tea.Cmd, error) {
		minutes, err := parse.Minutes(v[0])
		if err != nil {
			return nil, err
		}
		day, err := parse.Date(v[1], now())
		if err != nil {
			return nil, err
		}
		entry := api.NewTimeEntry{EntryDate: day, Minutes: minutes, Note: v[2], TaskID: taskID}
		return func() tea.Msg {
			made, err := client.CreateTimeEntry(ctx, t.projectID, entry)
			return doneMsg{text: fmt.Sprintf("Logged %s on %s.", parse.FormatMinutes(made.Minutes), parse.ShowDate(made.EntryDate)), err: err}
		}, nil
	}, field("Time", "90, 45m, 1h30m, 1.5h", true), date, field("Note", "optional", false))
	return nil
}
