package domain

import (
	"fmt"
	"strings"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// ValidatePublish applies only the rules that are independent of a deployment.
// The validate action also reports live provider issues without changing drafts.
func (c AgentComposer) ValidatePublish() error {
	if c.Soul != nil {
		missing := []string{}
		for _, item := range c.Config.Skills {
			if item.Missing {
				missing = append(missing, "skill:"+item.Name)
			}
		}
		for _, item := range c.Config.Files {
			if item.Missing {
				missing = append(missing, "file:"+item.Name)
			}
		}
		if len(missing) > 0 {
			return ComposerError("config_asset_missing: upload the missing Agent config assets before publishing: " + strings.Join(missing, ", "))
		}
		if err := c.knowledgeReady(); err != nil {
			return err
		}
		if err := rejectSecret(c.Soul, "agent_soul"); err != nil {
			return err
		}
		if err := c.Config.ValidateShell(); err != nil {
			return ComposerError(err.Error())
		}
	}
	job := obj(c.Input["node_job"])
	if err := rejectSecret(job, "node_job"); err != nil {
		return err
	}
	if c.Soul != nil {
		if err := validateMentions(c.Config.Prompt.System, entries(c.Config.Human["contacts"]), false); err != nil {
			return err
		}
	}
	if job != nil {
		return validateMentions(text(job["workflow_prompt"]), entries(job["human_contacts"]), true)
	}
	return nil
}

func (c AgentComposer) knowledgeReady() error {
	for _, space := range c.Config.Knowledge.Spaces {
		if space["is_missing"] == true {
			return ComposerError("knowledge_fs_rebind_required: reselect unavailable or imported Agent Knowledge Bases before publishing")
		}
	}
	for _, set := range c.Config.Knowledge.Sets {
		query, retrieval, filter := obj(set["query"]), obj(set["retrieval"]), obj(set["metadata_filtering"])
		switch {
		case query["mode"] == "user_query" && strings.TrimSpace(text(query["value"])) == "":
			return ComposerError("knowledge query.value is required for user_query mode")
		case retrieval["mode"] == "multiple" && retrieval["top_k"] == nil:
			return ComposerError("knowledge retrieval.top_k is required for multiple mode")
		case retrieval["mode"] == "single" && retrieval["model"] == nil:
			return ComposerError("knowledge retrieval.model is required for single mode")
		case filter["mode"] == "automatic" && filter["model_config"] == nil:
			return ComposerError("metadata_filtering.model_config is required for automatic mode")
		case filter["mode"] == "manual" && len(entries(obj(filter["conditions"])["conditions"])) == 0:
			return ComposerError("metadata_filtering.conditions is required for manual mode")
		}
	}
	return nil
}

func validateMentions(prompt string, contacts []any, job bool) error {
	surface := "agent soul prompt"
	if job {
		surface = "workflow job prompt"
	}
	mentions, _ := run.PromptMentions(prompt)
	if len(mentions) > 200 {
		return ComposerError(fmt.Sprintf("mention_limit_exceeded: %s has %d mentions, exceeding the limit of 200.", surface, len(mentions)))
	}
	humans := map[string]bool{}
	for _, m := range mentions {
		if m.Kind == "human" {
			humans[m.ID] = true
			continue
		}
		output := m.Kind == "output" || m.Kind == "node_output"
		if output != job {
			return ComposerError(fmt.Sprintf("mention_kind_not_allowed: %s cannot reference %s (id=%s).", surface, m.Kind, m.ID))
		}
	}
	for _, raw := range contacts {
		contact := obj(raw)
		named, found := false, false
		display := "human involvement"
		for _, k := range []string{"contact_id", "human_id", "id", "email", "name"} {
			alias := text(contact[k])
			if alias == "" {
				continue
			}
			named = true
			if humans[alias] {
				found = true
			}
			if k == "id" || k == "email" || k == "name" {
				display = alias
			}
		}
		if named && !found {
			return ComposerError(fmt.Sprintf("human_involvement_not_referenced: configured human involvement '%s' must be referenced in the %s via the slash menu.", display, surface))
		}
	}
	return nil
}

// CheckNodePublication applies snapshot-specific checks. A missing entry
// differs from a successful lookup with no findings.
func (c AgentComposer) CheckNodePublication(node, version string, checks map[string][]AgentToolIssue) error {
	if c.Soul["model"] == nil {
		return Invalid("Workflow Agent node " + node + " requires Agent Soul model config.")
	}
	if err := c.ValidatePublish(); err != nil {
		return err
	}
	if len(c.Config.Tools.Dify) == 0 {
		return nil
	}
	issues, ok := checks[version]
	if !ok {
		return Invalid("Agent tools changed during validation. Retry publication.")
	}
	for _, issue := range issues {
		if issue.Severity != "error" {
			continue
		}
		tool := "provider"
		if issue.Tool != nil && *issue.Tool != "" {
			tool = *issue.Tool
		}
		return Invalid(fmt.Sprintf("Agent node %s: %s (%s). %s", node, issue.Code, tool, issue.Remediation))
	}
	return nil
}

func (c AgentComposer) CheckMentionAssets(node string, workspaceSkills func() ([]string, error)) error {
	mentions, _ := run.PromptMentions(c.Config.Prompt.System)
	if len(mentions) == 0 {
		return nil
	}
	files, skills := map[string]bool{}, map[string]bool{}
	for _, a := range c.Config.Files {
		files[a.Name] = !a.Missing
	}
	for _, a := range c.Config.Skills {
		skills[a.Name] = !a.Missing
	}
	loaded := false
	var missing []string
	for _, m := range mentions {
		if m.Kind == "skill" && !skills[m.ID] && !loaded {
			names, err := workspaceSkills()
			if err != nil {
				return err
			}
			for _, name := range names {
				skills[name] = true
			}
			loaded = true
		}
		if m.Kind == "file" && !files[m.ID] || m.Kind == "skill" && !skills[m.ID] {
			label := m.Label
			if label == "" {
				label = m.ID
			}
			missing = append(missing, fmt.Sprintf("%s_ref_dangling: %s '%s' is not configured.", m.Kind, m.Kind, label))
		}
	}
	if len(missing) > 0 {
		return Invalid("Workflow Agent node " + node + " has invalid Agent Soul config refs: " + strings.Join(missing, "; "))
	}
	return nil
}
