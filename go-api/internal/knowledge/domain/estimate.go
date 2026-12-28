package domain

import (
	"cmp"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var ErrAlreadyProcessed = identity.Reject(400, "document_already_finished", "The document has been processed. Please refresh the page or go to the document details.")
var ErrEstimate = identity.Reject(500, "indexing_estimate_error", "Knowledge indexing estimate failed.")
var ErrEstimateProvider = identity.Reject(400, "provider_not_initialize", "No valid model provider credentials found. Please go to Settings -> Model Provider to complete your provider credentials.")

type IndexSource struct {
	Document, Actor, Batch, Status, RuleID            string
	Enabled, Archived, Completed, Paused, NeedSummary bool
	Form, Language, Technique, Model, ModelProvider   string
	Source                                            DocumentSource
	Rule, Summary                                     Object
}

type Estimate struct {
	Dataset   string            `json:"dataset_id"`
	Technique string            `json:"indexing_technique"`
	Form      string            `json:"doc_form"`
	Language  string            `json:"doc_language"`
	Sources   SourceList        `json:"info_list"`
	Notion    []NotionWorkspace `json:"notion_info_list"`
	Rule      Object            `json:"process_rule"`
}

func (e *Estimate) NewSources(notion bool) ([]DocumentSource, error) {
	if notion {
		e.Sources = SourceList{Type: "notion_import", Notion: e.Notion}
		e.Technique = "economy"
	}
	if e.Technique != "economy" && e.Technique != "high_quality" {
		return nil, Invalid("indexing_technique is required.")
	}
	e.Form = cmp.Or(e.Form, "text_model")
	if e.Form != "text_model" && e.Form != "qa_model" && e.Form != "hierarchical_model" {
		return nil, Invalid("Invalid doc_form.")
	}
	e.Language = cmp.Or(e.Language, "English")
	if e.Sources.Website.Main == nil {
		e.Sources.Website.Main = new(bool)
	}
	summary := Child(e.Rule["summary_index_setting"])
	if summary["enable"] == true && (Text(summary["model_name"]) == "" || Text(summary["model_provider_name"]) == "") {
		return nil, Invalid("Invalid summary index setting.")
	}
	switch mode := Text(e.Rule["mode"]); mode {
	case "automatic":
		e.Rule = Object{"mode": mode, "rules": Object{}}
	case "custom", "hierarchical":
		r, err := DecodeRules(e.Rule["rules"])
		if err != nil {
			return nil, err
		}
		if mode == "hierarchical" {
			r.Parent = cmp.Or(r.Parent, "paragraph")
			if r.Sub == nil {
				return nil, Invalid("Process rule subchunk_segmentation is required")
			}
			if r.Parent != "paragraph" && r.Parent != "full-doc" {
				return nil, Invalid("Invalid parent mode.")
			}
		}
		if r.Split == nil && r.Parent != "full-doc" {
			return nil, Invalid("Process rule segmentation is required")
		}
		byID := map[string]int{}
		pre := []CleanRule{}
		for _, rule := range r.Pre {
			if rule.Enabled == nil || rule.ID != "remove_extra_spaces" && rule.ID != "remove_urls_emails" {
				return nil, Invalid("Invalid pre-processing rule.")
			}
			if pos, ok := byID[rule.ID]; ok {
				pre[pos] = rule
			} else {
				byID[rule.ID] = len(pre)
				pre = append(pre, rule)
			}
		}
		r.Pre = pre
		e.Rule = Object{"mode": mode, "rules": r}
	default:
		return nil, Invalid("Process rule mode is invalid")
	}
	if summary["enable"] == true {
		e.Rule["summary_index_setting"] = summary
	}
	if e.Sources.Type == "upload_file" && len(e.Sources.Files.IDs) == 0 || e.Sources.Type == "website_crawl" && len(e.Sources.Website.URLs) == 0 {
		return nil, nil
	}
	d := DocumentWrite{Source: &DataSource{Info: e.Sources}}
	if err := d.prepareSources(); err != nil {
		return nil, err
	}
	return d.Sources, nil
}
