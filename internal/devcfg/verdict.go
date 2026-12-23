package devcfg

import "time"

// Verdict values shared by MCP, CLI, test reports and evidence bundles.
const (
	VerdictPass         = "pass"
	VerdictFail         = "fail"
	VerdictBlocked      = "blocked"
	VerdictInconclusive = "inconclusive"
)

type AssertionResult struct {
	Type     string `json:"type"`
	Passed   bool   `json:"passed"`
	Expected any    `json:"expected,omitempty"`
	Actual   any    `json:"actual,omitempty"`
	Evidence []any  `json:"evidence"`
	Message  string `json:"message,omitempty"`
}

type RestoreResult struct {
	Passed  bool     `json:"passed"`
	Details []string `json:"details"`
}

type AttemptResult struct {
	Attempt       int               `json:"attempt"`
	TraceID       string            `json:"traceId,omitempty"`
	Verdict       string            `json:"verdict"`
	Reason        string            `json:"reason,omitempty"`
	BuildID       string            `json:"buildId,omitempty"`
	RuntimeID     string            `json:"runtimeId,omitempty"`
	DurationMS    int64             `json:"durationMs"`
	Assertions    []AssertionResult `json:"assertions"`
	StateReadback map[string]any    `json:"stateReadback,omitempty"`
	Restore       RestoreResult     `json:"restore"`
	Stages        []string          `json:"stages,omitempty"`
	Evidence      map[string]any    `json:"evidence,omitempty"`
}

type TestReport struct {
	RunID        string          `json:"runId"`
	TraceID      string          `json:"traceId"`
	Suite        string          `json:"suite"`
	Scenario     string          `json:"scenario,omitempty"`
	Verdict      string          `json:"verdict"`
	Attempts     int             `json:"attempts"`
	Passed       int             `json:"passed"`
	Failed       int             `json:"failed"`
	Blocked      int             `json:"blocked"`
	Inconclusive int             `json:"inconclusive"`
	Results      []AttemptResult `json:"results"`
	DebugBundle  string          `json:"debugBundle,omitempty"`
	Missing      []string        `json:"missingEvidence,omitempty"`
}

// ComputeVerdict aggregates per-attempt verdicts. Any fail (or restore failure) makes the run fail;
// otherwise any inconclusive yields inconclusive; otherwise any blocked yields blocked; only all-pass yields pass.
func ComputeVerdict(results []AttemptResult) (verdict string, passed, failed, blocked, inconclusive int) {
	for _, r := range results {
		switch r.Verdict {
		case VerdictPass:
			if !r.Restore.Passed {
				failed++
			} else {
				passed++
			}
		case VerdictBlocked:
			blocked++
		case VerdictInconclusive:
			inconclusive++
		default:
			failed++
		}
	}
	switch {
	case failed > 0:
		return VerdictFail, passed, failed, blocked, inconclusive
	case inconclusive > 0:
		return VerdictInconclusive, passed, failed, blocked, inconclusive
	case blocked > 0:
		return VerdictBlocked, passed, failed, blocked, inconclusive
	case len(results) > 0 && passed == len(results):
		return VerdictPass, passed, failed, blocked, inconclusive
	default:
		return VerdictInconclusive, passed, failed, blocked, inconclusive
	}
}

func NewRunID(prefix string) string {
	if prefix == "" {
		prefix = "run"
	}
	return prefix + "-" + time.Now().UTC().Format("20060102T150405") + "-" + randHexSuffix(4)
}

func NewTraceID() string {
	return NewRunID("trace")
}
