package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

type ShadowCompletionInput struct {
	Tenant   string          `json:"tenant_id"`
	Version  int64           `json:"expected_cas_version"`
	Producer string          `json:"producer"`
	Operator string          `json:"completed_by_operator"`
	Actor    string          `json:"completed_by_account_id"`
	At       time.Time       `json:"completed_at"`
	Zero     bool            `json:"traffic_zero"`
	Start    time.Time       `json:"window_started_at"`
	End      time.Time       `json:"window_ended_at"`
	Evidence json.RawMessage `json:"traffic_zero_evidence"`
}

func (in *ShadowCompletionInput) validate() error {
	if bytes.Equal(in.Evidence, []byte("null")) {
		in.Evidence = nil
	}
	if in.Producer != shadowProducer || in.Operator != shadowOperator {
		return errors.New("untrusted shadow completion producer or operator")
	}
	if in.Zero {
		if len(in.Evidence) == 0 || !in.Start.IsZero() || !in.End.IsZero() {
			return errors.New("zero traffic requires evidence without a window")
		}
	} else if len(in.Evidence) > 0 || in.Start.IsZero() || in.End.IsZero() || !in.End.After(in.Start) || in.End.After(in.At) {
		return errors.New("invalid shadow completion window")
	}
	return nil
}

type ShadowEvidence struct {
	Producer, Digest string
	At               time.Time
	Revision         Watermark
}

func (w Watermark) Max(v Watermark) Watermark {
	return Watermark{max(w.Membership, v.Membership), max(w.SpaceACL, v.SpaceACL), max(w.External, v.External), max(w.Policy, v.Policy)}
}

func (in ShadowCompletionInput) Summarize(start time.Time, baseline Watermark, observations []ShadowEvidence) (string, *Watermark, error) {
	if in.At.Before(start) || in.At.After(time.Now()) {
		return "", nil, errors.New("invalid shadow completion timestamp")
	}
	if in.Zero != (len(observations) == 0) {
		return "", nil, errors.New("traffic declaration conflicts with persisted observations")
	}
	if in.Zero {
		digest, err := EvidenceDigest(Record{"completed_at": isoTimestamp(in.At), "completed_by_account_id": in.Actor, "completed_by_operator": in.Operator, "producer": in.Producer, "traffic_zero_evidence": in.Evidence})
		return digest, nil, err
	}
	if in.Start.Before(start) {
		return "", nil, errors.New("window predates the start of shadow authorization")
	}
	latest := Watermark{}
	hashes := make([]string, 0, len(observations))
	for _, o := range observations {
		if o.Producer != in.Producer || o.At.Before(in.Start) || o.At.After(in.End) {
			return "", nil, errors.New("shadow window does not cover all recorded observations from the producer")
		}
		hashes = append(hashes, o.Digest)
		latest = latest.Max(o.Revision)
	}
	if !latest.Covers(baseline) {
		return "", nil, errors.New("shadow window does not cover the required authorization revisions")
	}
	slices.Sort(hashes)
	return evidenceHash(strings.Join(hashes, "\n")), &latest, nil
}
