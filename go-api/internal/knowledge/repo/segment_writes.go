package repo

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func bindAttachments(ctx context.Context, q *sqlc.Queries, r domain.SegmentRef, ids []string) error {
	if ids == nil {
		return nil
	}
	if err := q.ClearSegmentAttachments(ctx, sqlc.ClearSegmentAttachmentsParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: r.Segment}); err != nil {
		return err
	}
	for _, id := range ids {
		n, err := q.AddSegmentAttachment(ctx, sqlc.AddSegmentAttachmentParams{Binding: uuid.NewString(), Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: r.Segment, FileID: id})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrFile
		}
	}
	return nil
}

func insertSegments(ctx context.Context, q *sqlc.Queries, r domain.SegmentRef, inputs []domain.SegmentInput) ([]string, int32, error) {
	pos, err := q.NextSegmentPosition(ctx, sqlc.NextSegmentPositionParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document})
	if err != nil {
		return nil, 0, err
	}
	ids := make([]string, 0, len(inputs))
	var delta int32
	for _, item := range inputs {
		keywords, err := json.Marshal(item.Keywords)
		if err != nil {
			return nil, 0, err
		}
		content, answer := *item.Content, value(item.Answer)
		words := int32(utf8.RuneCountInString(content) + utf8.RuneCountInString(answer))
		r.Segment = uuid.NewString()
		err = q.InsertDocumentSegment(ctx, sqlc.InsertDocumentSegmentParams{Segment: r.Segment, Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document,
			Position: pos, Content: content, Answer: answer, Words: words, Tokens: int32(item.Tokens), Keywords: keywords, Node: uuid.NewString(), Hash: domain.TextHash(content), Actor: r.Account})
		if err != nil {
			return nil, 0, err
		}
		if err = bindAttachments(ctx, q, r, item.Attachments); err != nil {
			return nil, 0, err
		}
		ids = append(ids, r.Segment)
		delta += words
		pos++
	}
	return ids, delta, nil
}

func setSegmentEnabled(ctx context.Context, q *sqlc.Queries, r domain.SegmentRef, id string, enabled bool) error {
	return q.SetSegmentEnabled(ctx, sqlc.SetSegmentEnabledParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: id, Actor: r.Account, Enabled: enabled})
}
func updateSegment(ctx context.Context, q *sqlc.Queries, r domain.SegmentRef, row sqlc.LockDocumentSegmentsRow, c domain.SegmentChange) (int32, error) {
	v := c.Inputs[0]
	if c.PreviousHash != "" && domain.TextHash(row.Content+"\x00"+row.Answer) != c.PreviousHash {
		return 0, domain.Invalid("Segment content changed. Retry the update.")
	}
	if v.Enabled != nil && !*v.Enabled {
		if !row.Enabled {
			return 0, nil
		}
		return 0, setSegmentEnabled(ctx, q, r, r.Segment, false)
	}
	if !row.Enabled && !value(v.Enabled) {
		return 0, domain.Invalid("Can't update disabled segment")
	}
	content, answer, tokens, keywords := row.Content, row.Answer, row.Tokens, row.Keywords
	if v.Content != nil {
		content = *v.Content
	}
	if v.Answer != nil {
		answer = *v.Answer
	}
	if v.Keywords != nil {
		var err error
		if keywords, err = json.Marshal(v.Keywords); err != nil {
			return 0, err
		}
	}
	if content != row.Content && v.Keywords == nil && c.Parent.Technique == "economy" {
		keywords = []byte("null")
	}
	changed := content != row.Content || answer != row.Answer
	if changed {
		tokens = int32(v.Tokens)
	}
	words := int32(utf8.RuneCountInString(content) + utf8.RuneCountInString(answer))
	err := q.EditDocumentSegment(ctx, sqlc.EditDocumentSegmentParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: r.Segment, Actor: r.Account,
		TextChanged: changed, Content: content, Answer: answer, Words: words, Tokens: tokens, Keywords: keywords, Hash: domain.TextHash(content)})
	if err != nil {
		return 0, err
	}
	if err = bindAttachments(ctx, q, r, v.Attachments); err != nil {
		return 0, err
	}
	if c.Parent.Technique == "high_quality" && (v.Summary != nil || content != row.Content) {
		summary := value(v.Summary)
		err = q.ReplaceSegmentSummary(ctx, sqlc.ReplaceSegmentSummaryParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: r.Segment,
			ID: uuid.NewString(), Summary: summary, Node: uuid.NewString(), Hash: domain.TextHash(summary)})
	}
	return words - row.WordCount, err
}

func (s *Store) segmentChanges(ctx context.Context, q *sqlc.Queries, r domain.SegmentRef, c domain.SegmentChange, rows []sqlc.LockDocumentSegmentsRow) ([]object, error) {
	var delta int32
	var ids, removed, files []string
	var err error
	switch c.Kind {
	case "create":
		ids, delta, err = insertSegments(ctx, q, r, c.Inputs)
	case "update":
		delta, err = updateSegment(ctx, q, r, rows[0], c)
		ids = []string{r.Segment}
		if c.Inputs[0].Attachments != nil {
			files = rows[0].Attachments
		}
		removed = append(removed, rows[0].Related...)
	case "enable", "disable":
		enabled := c.Kind == "enable"
		for _, row := range rows {
			if row.Enabled == enabled {
				continue
			}
			if err = setSegmentEnabled(ctx, q, r, row.ID, enabled); err != nil {
				return nil, err
			}
			ids = append(ids, row.ID)
		}
	case "delete":
		for _, row := range rows {
			delta -= row.WordCount
			ids = append(ids, row.ID)
			if row.Node != "" {
				removed = append(removed, row.Node)
			}
			removed = append(removed, row.Related...)
			files = append(files, row.Attachments...)
		}
		_, err = q.RemoveSegments(ctx, sqlc.RemoveSegmentsParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Ids: ids})
	}
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	if delta != 0 {
		if err = q.AdjustDocumentWords(ctx, sqlc.AdjustDocumentWordsParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Delta: delta}); err != nil {
			return nil, err
		}
		if err = refreshMetadata(ctx, q, r.Scope, []string{r.Document}); err != nil {
			return nil, err
		}
	}
	if len(c.Automatic) > 0 {
		if len(c.Automatic) != len(ids) {
			return nil, domain.ErrIndexChanged
		}
		for i, children := range c.Automatic {
			ref := r
			ref.Segment = ids[i]
			if c.Kind == "update" {
				previous, e := childrenOf(ctx, q, ref)
				if e != nil {
					return nil, e
				}
				old := make([]string, len(previous))
				for next, ch := range previous {
					old[next] = ch.ID
				}
				if e = q.RemoveSegmentChildren(ctx, sqlc.RemoveSegmentChildrenParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: ref.Segment, Ids: old}); e != nil {
					return nil, e
				}
			}
			for n, text := range children {
				if _, e := addChild(ctx, q, ref, text, "automatic", int32(n+1)); e != nil {
					return nil, e
				}
			}
		}
	}
	k, err := s.index(ctx, q, r.Tenant, r.Dataset)
	if err != nil {
		return nil, err
	}
	details := object{"segments": ids, "nodes": removed, "files": files, "collection": k.Collection, "backend": k.Backend, "multimodal": k.Multimodal}
	if c.CSV != nil {
		details["job_id"] = c.CSV.Job.Details["job_id"]
		details["report"] = c.CSV.Report
		return nil, promote(ctx, q, c.CSV.Job, "refresh", details)
	}
	if err = queue(ctx, q, r.Scope, r.Document, "refresh", details); err != nil {
		return nil, err
	}
	if c.Kind == "create" || c.Kind == "update" {
		return segmentViews(ctx, q, r, ids)
	}
	return nil, nil
}

func (s *Store) MutateSegments(ctx context.Context, r domain.SegmentRef, c domain.SegmentChange) ([]object, error) {
	var out []object
	err := s.change(ctx, r.Scope, false, func(q *sqlc.Queries) error {
		docs, err := q.LockDocuments(ctx, sqlc.LockDocumentsParams{Tenant: r.Tenant, Dataset: r.Dataset, Ids: []string{r.Document}})
		if err != nil {
			return err
		}
		if len(docs) != 1 {
			return domain.ErrDocument
		}
		if c.CSV != nil {
			job := c.CSV.Job
			if job.Kind != "csv" || job.Tenant != r.Tenant || job.Dataset != r.Dataset || job.Document != r.Document || job.Details["actor"] != r.Account {
				return domain.ErrLease
			}
			if err = lockJob(ctx, q, job); err != nil {
				return err
			}
			role, err := q.KnowledgeJobActor(ctx, sqlc.KnowledgeJobActorParams{Tenant: r.Tenant, Actor: r.Account})
			if err != nil {
				return missing(err, domain.ErrForbidden)
			}
			if role != r.Role {
				return domain.ErrForbidden
			}
		}
		parent, err := segmentParent(ctx, q, r)
		if err != nil {
			return err
		}
		if err = parent.Writable(r.Service() && c.Kind == "create"); err != nil {
			return err
		}
		if parent != c.Parent {
			return domain.Invalid("Document settings changed. Retry the update.")
		}
		ids := c.IDs
		if r.Segment != "" {
			ids = []string{r.Segment}
		}
		var rows []sqlc.LockDocumentSegmentsRow
		if len(ids) > 0 {
			rows, err = q.LockDocumentSegments(ctx, sqlc.LockDocumentSegmentsParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Ids: ids})
			if err != nil {
				return err
			}
		}
		if r.Segment != "" && len(rows) != 1 {
			return domain.ErrSegment
		}
		if strings.HasPrefix(c.Kind, "child-") {
			out, err = s.mutateChildren(ctx, q, r, c)
		} else {
			out, err = s.segmentChanges(ctx, q, r, c, rows)
		}
		return err
	})
	return out, err
}
