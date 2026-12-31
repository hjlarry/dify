package domain

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

const mib = 1 << 20

var ErrVectorUsage = errtext.New("Unable to verify vector storage usage right now. Please try again later.")
var ErrVectorReservation = errtext.New("Unable to reserve estimated vector storage right now. Please try again later.")

type VectorLimit struct{ Estimated, Limit int64 }

func (e VectorLimit) Error() string {
	return fmt.Sprintf("Vector storage is estimated to reach %d MB after this upload, exceeding the %d MB limit of the current plan.", e.Estimated, e.Limit)
}

var estimatePattern = regexp.MustCompile(`^Vector storage is estimated to reach ([0-9]+) MB after this upload, exceeding the ([0-9]+) MB limit of the current plan\.$`)

func VectorErrorFields(message string) (code, estimated, limit any) {
	m := estimatePattern.FindStringSubmatch(message)
	if len(m) == 0 {
		return nil, nil, nil
	}
	a, e := strconv.ParseInt(m[1], 10, 64)
	b, f := strconv.ParseInt(m[2], 10, 64)
	if e != nil || f != nil {
		return nil, nil, nil
	}
	return "vector_space_estimate_exceeded", a, b
}

// VectorWorkload matches Cloud's TiDB estimator. Parent chunks contribute
// children, and optional summaries contribute one point per parent.
func VectorWorkload(form string, summary bool, chunks []IndexChunk) (int, string) {
	n := 0
	sample := ""
	add := func(text string) {
		if strings.TrimSpace(text) == "" {
			return
		}
		if sample == "" {
			sample = text
		}
		n++
	}
	for _, v := range chunks {
		if form == "hierarchical_model" {
			for _, child := range v.Children {
				add(child)
			}
		} else if v.Content != nil {
			add(*v.Content)
		}
		if summary && form != "qa_model" && v.Content != nil && strings.TrimSpace(*v.Content) != "" {
			n++
		}
	}
	return n, sample
}

type VectorBudget struct {
	Current, Estimate, Threshold, PlanLimitMB int64
}

func VectorThreshold(config, plan string) (int64, error) {
	if config == "" {
		config = "sandbox:60,professional:6400,team:25600"
	}
	limits := map[string]int64{}
	for _, item := range strings.Split(config, ",") {
		key, raw, found := strings.Cut(strings.TrimSpace(item), ":")
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if !found || err != nil || n < 1 || n > math.MaxInt64/mib || limits[key] != 0 {
			return 0, ErrVectorUsage
		}
		limits[key] = n
	}
	if len(limits) != 3 || limits["sandbox"] == 0 || limits["professional"] == 0 || limits["team"] == 0 {
		return 0, ErrVectorUsage
	}
	return limits[plan] * mib, nil
}

func NewVectorBudget(usage float64, planMB, threshold int64, points, dimension int) (VectorBudget, error) {
	var b VectorBudget
	if math.IsNaN(usage) || usage < 0 || usage >= float64(math.MaxInt64)/mib || planMB < -1 || threshold <= 0 || points < 1 || dimension < 1 || int64(dimension) > (math.MaxInt64-3584)/8 {
		return b, ErrVectorUsage
	}
	perPoint := int64(dimension)*8 + 3584 // two float32 copies, plus TiDB overhead
	if int64(points) > math.MaxInt64/perPoint {
		return b, ErrVectorUsage
	}
	return VectorBudget{Current: int64(math.Ceil(usage * mib)), Estimate: int64(points) * perPoint, Threshold: threshold, PlanLimitMB: planMB}, nil
}
func (b VectorBudget) Project(previous int64, alreadyReserved bool) (int64, error) {
	next := max(b.Current, previous)
	if !alreadyReserved {
		if b.Estimate > math.MaxInt64-next {
			return 0, ErrVectorReservation
		}
		next += b.Estimate
	}
	if next > b.Threshold {
		return 0, VectorLimit{Estimated: 1 + (next-1)/mib, Limit: b.PlanLimitMB}
	}
	return next, nil
}
