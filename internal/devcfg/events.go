package devcfg

import (
	"context"
	"strconv"
	"strings"

	"hs2-pilot/internal/protocol"
)

type EventOpts struct {
	After string
	Limit int
	Types []string
}

func (m *Manager) Inventory(ctx context.Context) (map[string]any, error) {
	st, err := m.fetchStatus(ctx)
	if err != nil {
		return map[string]any{
			"available": false, "error": redact(err.Error()), "resources": []any{},
			"counts":   map[string]int{"hotkey": 0, "watcher": 0, "timer": 0},
			"coverage": "instrumented resources only",
		}, nil
	}
	inv := inventoryFromStatus(st)
	m.recordObservation(asString(buildIDOf(st)), observationFromStatus(st))
	return inv, nil
}

func (m *Manager) Events(ctx context.Context, opts EventOpts) (map[string]any, error) {
	if opts.Limit == 0 {
		opts.Limit = 20
	}
	if opts.Limit < 1 || opts.Limit > 100 {
		return nil, protocol.E("INVALID_ARGUMENT", "limit must be in [1,100]", "")
	}
	if len(opts.Types) > 10 {
		return nil, protocol.E("INVALID_ARGUMENT", "types filter must contain at most 10 entries", "")
	}
	for _, t := range opts.Types {
		if strings.TrimSpace(t) == "" || len(t) > 40 || strings.ContainsAny(t, "\r\n\t") {
			return nil, protocol.E("INVALID_ARGUMENT", "each event type must be a non-empty string up to 40 characters", "")
		}
	}
	var afterRT string
	var afterSeq int
	if opts.After != "" {
		if len(opts.After) > 120 {
			return nil, protocol.E("INVALID_ARGUMENT", "after cursor too long", "")
		}
		mt := diagCursorRe.FindStringSubmatch(opts.After)
		if mt == nil {
			return nil, protocol.E("INVALID_ARGUMENT", "after cursor is not a valid opaque event cursor", "")
		}
		afterRT = mt[1]
		afterSeq, _ = strconv.Atoi(mt[2])
	}
	st, err := m.fetchStatus(ctx)
	if err != nil {
		return map[string]any{
			"available": false, "source": "instrumented business events only", "error": redact(err.Error()),
			"items": []any{}, "nextCursor": opts.After, "dropped": 0, "reset": false,
		}, nil
	}
	return buildBizEventPage(st, opts, afterRT, afterSeq), nil
}

func buildBizEventPage(st *statusPayload, opts EventOpts, afterRT string, afterSeq int) map[string]any {
	if st == nil {
		return map[string]any{
			"available": false, "source": "instrumented business events only", "runtimeId": "",
			"items": []map[string]any{}, "nextCursor": opts.After, "dropped": 0, "reset": false,
		}
	}
	allowed := map[string]bool{}
	for _, t := range opts.Types {
		allowed[t] = true
	}
	all := st.BizEvents
	latestSeq := 0
	oldestSeq := 0
	if len(all) > 0 {
		latestSeq = toInt(all[len(all)-1]["seq"], 0)
		oldestSeq = toInt(all[0]["seq"], 0)
	}
	var filtered []map[string]any
	examinedMax := afterSeq
	for _, e := range all {
		seq := toInt(e["seq"], 0)
		if opts.After != "" && afterRT == st.RuntimeID {
			if seq <= afterSeq {
				continue
			}
			if seq > examinedMax {
				examinedMax = seq
			}
		}
		if len(allowed) > 0 && !allowed[asString(e["type"])] {
			continue
		}
		filtered = append(filtered, e)
	}

	reset := false
	var selected []map[string]any
	if opts.After == "" || afterRT != st.RuntimeID {
		if opts.After != "" && afterRT != st.RuntimeID {
			reset = true
		}
		if len(filtered) > opts.Limit {
			selected = filtered[len(filtered)-opts.Limit:]
		} else {
			selected = filtered
		}
	} else {
		if len(filtered) > opts.Limit {
			selected = filtered[:opts.Limit]
			examinedMax = toInt(selected[len(selected)-1]["seq"], afterSeq)
		} else {
			selected = filtered
		}
	}

	items := make([]map[string]any, 0, len(selected))
	for _, e := range selected {
		items = append(items, formatBizEventItem(e, st.RuntimeID))
	}
	nextCursor := ""
	if len(items) > 0 {
		nextCursor = asString(items[len(items)-1]["cursor"])
	} else if opts.After != "" && !reset && afterRT == st.RuntimeID {
		nextCursor = st.RuntimeID + ":" + strconv.Itoa(examinedMax)
	} else {
		nextCursor = st.RuntimeID + ":" + strconv.Itoa(latestSeq)
	}
	droppedSince := 0
	if opts.After != "" && !reset && oldestSeq > 0 && afterSeq < oldestSeq-1 {
		droppedSince = oldestSeq - 1 - afterSeq
	}
	return map[string]any{
		"available": true, "source": "instrumented business events only", "runtimeId": st.RuntimeID,
		"reset": reset, "items": items, "nextCursor": nextCursor, "dropped": st.BizDropped, "droppedSinceAfter": droppedSince,
	}
}

func formatBizEventItem(e map[string]any, rt string) map[string]any {
	seq := toInt(e["seq"], 0)
	cursor := asString(e["cursor"])
	if cursor == "" && rt != "" {
		cursor = rt + ":" + strconv.Itoa(seq)
	}
	item := map[string]any{
		"cursor": cursor, "seq": seq, "ts": e["ts"], "runtimeId": asStringDefault(e["runtimeId"], rt),
		"buildId": e["buildId"], "type": asString(e["type"]), "name": redact(asString(e["name"])),
		"data": redactData(e["data"]), "source": asStringDefault(e["source"], "script"),
	}
	if tid := asString(e["traceId"]); tid != "" {
		item["traceId"] = redact(tid)
	}
	if rid := asString(e["resourceId"]); rid != "" {
		item["resourceId"] = redact(rid)
	}
	return item
}
