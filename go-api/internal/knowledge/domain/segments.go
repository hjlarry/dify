package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrSegment          = identity.Reject(404, "not_found", "Segment not found.")
	ErrChild            = identity.Reject(404, "not_found", "Child chunk not found.")
	ErrIncomplete       = identity.Reject(404, "not_found", "Document is not completed.")
	ErrDisabledDocument = identity.Reject(404, "not_found", "Document is disabled.")
)

type SegmentRef struct {
	Scope
	Document, Segment, Child string
}

func (r SegmentRef) Validate() error {
	if uuid.Validate(r.Document) != nil {
		return ErrDocument
	}
	if r.Segment != "" && uuid.Validate(r.Segment) != nil {
		return ErrSegment
	}
	if r.Child != "" && uuid.Validate(r.Child) != nil {
		return ErrChild
	}
	return nil
}

type SegmentFilter struct {
	FilterPage
	Statuses []string
	Hits     int32
	Enabled  string
}
type SegmentPage struct {
	Page
	Form string
}

func (p SegmentPage) Console() Object {
	return Object{"data": p.Data, "total": p.Total, "total_pages": (p.Total + int64(p.Limit) - 1) / int64(p.Limit), "page": p.Page.Page, "limit": p.Limit}
}

type SegmentParent struct {
	Form, Status, Technique, Provider, Model, RuleID string
	Enabled, Archived                                bool
}

func (p SegmentParent) Writable(serviceCreate bool) error {
	if serviceCreate {
		if p.Status != "completed" {
			return ErrIncomplete
		}
		if !p.Enabled {
			return ErrDisabledDocument
		}
	}
	switch p.Status {
	case "waiting", "parsing", "cleaning", "splitting", "indexing":
		return IndexingError("Document is being indexed, please try again later")
	}
	return nil
}

type SegmentInput struct {
	Content     *string  `json:"content"`
	Answer      *string  `json:"answer"`
	Keywords    []string `json:"keywords"`
	Attachments []string `json:"attachment_ids"`
	Regenerate  bool     `json:"regenerate_child_chunks"`
	Enabled     *bool    `json:"enabled"`
	Summary     *string  `json:"summary"`
	Tokens      int      `json:"-"`
}

func (p *SegmentInput) Validate(form string, create bool, attachments int) error {
	if create && p.Content == nil || p.Content != nil && (strings.TrimSpace(*p.Content) == "" || strings.ContainsRune(*p.Content, 0)) {
		return Invalid("Content is empty")
	}
	if form != "qa_model" {
		p.Answer = nil
	} else {
		if create && p.Answer == nil {
			return Invalid("Answer is required")
		}
		if p.Answer != nil && (strings.TrimSpace(*p.Answer) == "" || strings.ContainsRune(*p.Answer, 0)) {
			return Invalid("Answer is empty")
		}
	}
	if len(p.Attachments) > attachments {
		return Invalid(fmt.Sprintf("Exceeded maximum attachment limit of %d", attachments))
	}
	if p.Attachments != nil {
		ids, err := UniqueIDs(p.Attachments)
		if err != nil {
			return err
		}
		p.Attachments = ids
	}
	if create {
		p.Enabled = nil
		p.Summary = nil
	}
	return nil
}

func TextHash(text string) string {
	digest := sha256.Sum256([]byte(text + "None"))
	return hex.EncodeToString(digest[:])
}

type ChildInput struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}
type SegmentChange struct {
	Automatic    [][]string
	CSV          *CSVBatch
	PreviousHash string
	Kind         string
	Parent       SegmentParent
	Inputs       []SegmentInput
	IDs          []string
	Children     []ChildInput
}
