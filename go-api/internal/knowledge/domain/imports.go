package domain

import (
	"cmp"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

type WebsiteInfo struct {
	Provider string   `json:"provider"`
	Job      string   `json:"job_id"`
	URLs     []string `json:"urls"`
	Main     *bool    `json:"only_main_content"`
}
type SourceList struct {
	Notion  []NotionWorkspace `json:"notion_info_list"`
	Website WebsiteInfo       `json:"website_info_list"`
	Type    string            `json:"data_source_type"`
	Files   struct {
		IDs []string `json:"file_ids"`
	} `json:"file_info_list"`
}
type DataSource struct {
	Type string     `json:"type"`
	Info SourceList `json:"info_list"`
}
type DocumentWrite struct {
	Original     string           `json:"original_document_id"`
	Duplicate    *bool            `json:"duplicate"`
	Form         string           `json:"doc_form"`
	Language     string           `json:"doc_language"`
	Technique    string           `json:"indexing_technique"`
	Model        string           `json:"embedding_model"`
	Provider     string           `json:"embedding_model_provider"`
	Retrieval    Object           `json:"retrieval_model"`
	Summary      Object           `json:"summary_index_setting"`
	Rule         Object           `json:"process_rule"`
	Name         string           `json:"name"`
	Text         *string          `json:"text"`
	Source       *DataSource      `json:"data_source"`
	Input        *FileInput       `json:"-"`
	Sources      []DocumentSource `json:"-"`
	Config       DatasetChange    `json:"-"`
	MaxDocuments int64            `json:"-"`
}
type DocumentSource struct {
	Type, Name string
	Info       Object
}
type DocumentBatch struct {
	Dataset, Batch string
	Documents      []Object
}

func DocumentName(name string) error {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\x00\n\r") || utf8.RuneCountInString(name) > 255 {
		return Invalid("Invalid document name.")
	}
	return nil
}
func (d *DocumentWrite) Prepare(a Scope, current Object, limit int) error {
	if current["provider"] == "external" {
		return Invalid("External datasets are not supported.")
	}
	if d.Original != "" && (a.Dataset == "" || uuid.Validate(d.Original) != nil) {
		return ErrDocument
	}
	technique := Text(current["indexing_technique"])
	d.Technique = cmp.Or(technique, d.Technique)
	if d.Technique == "" {
		return Invalid("indexing_technique is required.")
	}
	form := Text(current["doc_form"])
	d.Form = cmp.Or(d.Form, form, "text_model")
	if form != "" && form != d.Form {
		return Invalid("doc_form is different from the dataset doc_form.")
	}
	switch d.Form {
	case "text_model", "qa_model", "hierarchical_model":
	default:
		return Invalid("Invalid doc_form.")
	}
	d.Language = cmp.Or(d.Language, "English")
	if utf8.RuneCountInString(d.Language) > 255 || strings.ContainsRune(d.Language, 0) {
		return Invalid("Invalid document language.")
	}
	if d.Name != "" {
		if err := DocumentName(d.Name); err != nil {
			return err
		}
	}
	if d.Rule != nil {
		normalized, err := NormalizeRule(d.Rule, limit)
		if err != nil {
			return err
		}
		d.Rule = normalized
	}
	if d.Input == nil && d.Source == nil && (d.Original == "" || d.Rule == nil && d.Name == "") {
		return Invalid("Data source or Process rule is required")
	}
	if d.Input != nil {
		d.Sources = []DocumentSource{{Type: "upload_file", Info: Object{}}}
	} else if d.Source != nil {
		if err := d.prepareSources(); err != nil {
			return err
		}
	}
	if d.Original != "" && len(d.Sources) > 1 {
		return Invalid("A document replacement requires one source.")
	}
	d.Config = DatasetChange{Technique: d.Technique, Model: d.Model, ModelProvider: d.Provider, Retrieval: d.Retrieval, Summary: d.Summary}
	if technique == "high_quality" {
		d.Config.Model = Text(current["embedding_model"])
		d.Config.ModelProvider = Text(current["embedding_model_provider"])
	}
	if a.Dataset == "" {
		if d.Technique == "high_quality" && (d.Model == "" || d.Provider == "") {
			return Invalid("embedding model and embedding model provider are required for high quality indexing.")
		}
		name := "Untitled"
		d.Config.Name = &name
	}
	return d.Config.Validate(a)
}
func (d *DocumentWrite) prepareSources() error {
	info := d.Source.Info
	if d.Source.Type != "" && d.Source.Type != info.Type {
		return Invalid("Data source type is invalid")
	}
	d.Sources = nil
	switch info.Type {
	case "notion_import":
		var err error
		d.Sources, err = NotionSources(info.Notion)
		return err
	case "website_crawl":
		w := info.Website
		for _, link := range w.URLs {
			if !ValidPageURL(link) {
				return Invalid("Invalid website URL.")
			}
			name := link
			if r := []rune(name); len(r) > 255 {
				name = string(r[:200]) + "..."
			}
			d.Sources = append(d.Sources, DocumentSource{Type: info.Type, Name: name, Info: Object{"url": link, "provider": w.Provider, "job_id": w.Job, "only_main_content": w.Main == nil || *w.Main, "mode": "crawl"}})
		}
	case "upload_file":
		ids, err := UniqueIDs(info.Files.IDs)
		if err != nil {
			return err
		}
		for _, id := range ids {
			d.Sources = append(d.Sources, DocumentSource{Type: info.Type, Info: Object{"upload_file_id": id}})
		}
	default:
		return Invalid("Data source type is invalid")
	}
	if len(d.Sources) == 0 {
		return Invalid("Data source info is required")
	}
	return nil
}

type CleanRule struct {
	ID      string `json:"id"`
	Enabled *bool  `json:"enabled"`
}
type Segmentation struct {
	Separator *string `json:"separator"`
	Delimiter *string `json:"delimiter,omitempty"`
	Tokens    int     `json:"max_tokens"`
	Overlap   int     `json:"chunk_overlap"`
}
type Rules struct {
	Pre    []CleanRule   `json:"pre_processing_rules"`
	Split  *Segmentation `json:"segmentation"`
	Parent string        `json:"parent_mode,omitempty"`
	Sub    *Segmentation `json:"subchunk_segmentation,omitempty"`
}

func (s *Segmentation) normalize(limit int, full bool) error {
	if s == nil {
		return Invalid("Process rule segmentation is required")
	}
	if s.Separator == nil {
		s.Separator = s.Delimiter
	}
	s.Delimiter = nil
	if s.Separator == nil {
		sep := "\n"
		s.Separator = &sep
	}
	if *s.Separator == "" {
		return Invalid("Process rule segmentation separator is required")
	}
	if s.Overlap < 0 || !full && (s.Tokens < 1 || s.Tokens > limit || s.Overlap >= s.Tokens) {
		return Invalid("Invalid max_tokens or chunk_overlap.")
	}
	return nil
}

func DecodeRules(raw any) (Rules, error) {
	var r Rules
	b, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(b, &r) != nil {
		return r, Invalid("Process rule rules is invalid")
	}
	return r, nil
}
func NormalizeRule(rule Object, limit int) (Object, error) {
	mode := Text(rule["mode"])
	switch mode {
	case "automatic":
		return DefaultProcessRule(true), nil
	case "custom", "hierarchical":
	default:
		return nil, Invalid("Process rule mode is invalid")
	}
	r, err := DecodeRules(rule["rules"])
	if err != nil {
		return nil, err
	}
	if r.Pre == nil {
		return nil, Invalid("Process rule pre_processing_rules is required")
	}
	seen := map[string]int{}
	pre := []CleanRule{}
	for _, p := range r.Pre {
		if p.Enabled == nil || p.ID != "remove_extra_spaces" && p.ID != "remove_urls_emails" && p.ID != "remove_stopwords" {
			return nil, Invalid("Invalid pre-processing rule.")
		}
		if i, ok := seen[p.ID]; ok {
			pre[i] = p
		} else {
			seen[p.ID] = len(pre)
			pre = append(pre, p)
		}
	}
	r.Pre = pre
	if mode == "hierarchical" {
		r.Parent = cmp.Or(r.Parent, "paragraph")
	}
	if r.Parent != "" && r.Parent != "full-doc" && r.Parent != "paragraph" {
		return nil, Invalid("Invalid parent mode.")
	}
	if err = r.Split.normalize(limit, mode == "hierarchical" && r.Parent == "full-doc"); err != nil {
		return nil, err
	}
	if r.Sub != nil {
		if err = r.Sub.normalize(limit, false); err != nil {
			return nil, err
		}
	}
	return Object{"mode": mode, "rules": r}, nil
}
