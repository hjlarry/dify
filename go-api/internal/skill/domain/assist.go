package domain

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

type AssistModel struct {
	Provider string         `json:"provider"`
	Model    string         `json:"model"`
	Plugin   *string        `json:"plugin_id"`
	Settings map[string]any `json:"model_settings"`
}

type Attachment struct {
	Tool string  `json:"tool_file_id"`
	Name string  `json:"name"`
	Mime *string `json:"mime_type"`
	Size *int64  `json:"size"`
}
type Suggestion struct {
	Name    *string `json:"suggested_name"`
	Display *string `json:"suggested_display_name"`
}

type Turn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Suggestion
}

type Assist struct {
	Message     string       `json:"message"`
	Attachments []Attachment `json:"attachments"`
	History     []Turn       `json:"history"`
	Model       *AssistModel `json:"model"`
	Target      *string      `json:"target_path"`
}

func validText(s string, max int) bool { return s != "" && utf8.RuneCountInString(s) <= max }
func optional(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
func (s Suggestion) valid() bool {
	return utf8.RuneCountInString(optional(s.Name)) <= 128 && utf8.RuneCountInString(optional(s.Display)) <= 128
}
func (s Suggestion) present() bool { return optional(s.Name) != "" || optional(s.Display) != "" }

func (a *Assist) Validate() error {
	if !validText(a.Message, 8000) || len(a.Attachments) > 10 || len(a.History) > 20 {
		return invalid("Invalid skill assistant request.")
	}
	for _, v := range a.Attachments {
		if v.Tool == "" || !validText(v.Name, 255) || v.Size != nil && *v.Size < 0 || v.Mime != nil && !validText(*v.Mime, 255) {
			return invalid("Invalid skill assistant attachment.")
		}
	}
	for _, turn := range a.History {
		if (turn.Role != "assistant" && turn.Role != "user") || !validText(turn.Content, 8000) || !turn.Suggestion.valid() {
			return invalid("Invalid skill assistant history.")
		}
	}
	if m := a.Model; m != nil && (!validText(m.Provider, 255) || !validText(m.Model, 255) || m.Plugin != nil && !validText(*m.Plugin, 255)) {
		return invalid("Invalid skill assistant model.")
	}
	if a.Target != nil {
		name, err := Path(*a.Target)
		if err != nil {
			return err
		}
		a.Target = &name
	}
	return nil
}

const untitledBody = "# Untitled skill\n\nDescribe what this Skill does, when an Agent should use it, and any step-by-step instructions it must follow."

var declined = regexp.MustCompile(`\b(?:no|none|not needed|don't)\b`)

func containsAny(s string, terms ...string) bool {
	for _, term := range terms {
		if strings.Contains(s, term) {
			return true
		}
	}
	return false
}

func (a Assist) declinedResources() bool {
	for i := len(a.History) - 1; i > 0; i-- {
		prev, next := a.History[i-1], a.History[i]
		if next.Role != "user" || prev.Role != "assistant" {
			continue
		}
		asked := containsAny(strings.ToLower(prev.Content), "resource", "script", "template", "reference", "资源", "脚本", "模板", "参考")
		reply := strings.ToLower(next.Content)
		if asked && (declined.MatchString(reply) || containsAny(reply, "无需", "不需要", "不用", "没有")) {
			return true
		}
	}
	return false
}

func (a Assist) Stage(d Draft) string {
	if d.Manual || d.Published != nil {
		return "existing_skill"
	}
	if desc := strings.TrimSpace(d.Description); desc == "" || desc == DefaultDescription {
		return "scenario"
	}
	md, _ := d.readme()
	body := strings.TrimSpace(frontmatter.ReplaceAllString(md, ""))
	if body == "" || body == strings.TrimSpace(EmptyDraft) || body == untitledBody {
		return "workflow"
	}
	for _, f := range d.Files {
		if f.Path != Readme && f.Content != nil {
			return "finalize"
		}
	}
	if a.declinedResources() {
		return "finalize"
	}
	return "resources"
}

func trimmedContext(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return truncate(s, limit) + "\n[TRUNCATED]"
}

func (d Draft) authoringContext() string {
	sections := []string{"Skill name: " + d.Name, "Display name: " + d.Display, "Description: " + d.Description, "Files:"}
	left := 60000
	for _, s := range sections {
		left -= utf8.RuneCountInString(s) + 1
	}
	for _, f := range d.Files {
		if f.Content == nil {
			continue
		}
		header := "\n--- " + f.Path + " ---\n"
		n := utf8.RuneCountInString(header)
		if left <= n {
			break
		}
		content := *f.Content
		if f.Path == Readme && strings.TrimSpace(content) == strings.TrimSpace(EmptyDraft) {
			content = "[empty draft; SKILL.md has no content yet]"
		}
		content = trimmedContext(content, left-n)
		sections = append(sections, header+content)
		left -= n + utf8.RuneCountInString(content)
	}
	return strings.Join(sections, "\n")
}

func (a Assist) Prompt(d Draft, attachments string) string {
	sections := []string{"<skill_draft>\n" + d.authoringContext() + "\n</skill_draft>", "<authoring_stage>" + a.Stage(d) + "</authoring_stage>"}
	if a.Target != nil {
		sections = append(sections, "<current_editor_path>"+*a.Target+"</current_editor_path>")
	}
	if len(a.History) > 0 {
		var history []string
		for _, turn := range a.History[max(0, len(a.History)-12):] {
			line := turn.Role + ": " + turn.Content
			if turn.present() {
				show := func(p *string) string {
					if p == nil {
						return "None"
					}
					return *p
				}
				line += fmt.Sprintf(" [suggested_name=%s, suggested_display_name=%s]", show(turn.Name), show(turn.Display))
			}
			history = append(history, line)
		}
		sections = append(sections, "<conversation_history>\n"+strings.Join(history, "\n")+"\n</conversation_history>")
	}
	if attachments != "" {
		sections = append(sections, "<uploaded_context>\n"+attachments+"\n</uploaded_context>")
	}
	return strings.Join(append(sections, "User request:\n"+a.Message), "\n\n")
}
