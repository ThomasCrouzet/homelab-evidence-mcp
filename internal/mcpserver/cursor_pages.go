package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// This file serves cursor pages from the process-local page store. A cursor
// page reads no upstream source: it returns a slice of the omitted items that
// the original call stored, with the same source outcomes and coverage flags.

// serveServiceStatusCursorPage serves one service_status page from the store.
func (a *App) serveServiceStatusCursorPage(ctx context.Context, serviceID, cursor string, start time.Time) (*mcp.CallToolResult, any, error) {
	if err := ctx.Err(); err != nil {
		return a.toolErrorWithReason("service_status", serviceID, "canceled", err)
	}
	req, err := a.validateCursor(cursor, "service_status", serviceScope(serviceID))
	if err != nil {
		return a.toolErrorWithReason("service_status", serviceID, cursorErrorReason(err), err)
	}
	// The verified payload names the scope when the caller omitted it.
	serviceID = pageServiceID(serviceID, req.payload)
	meta, ok := req.entry.meta.(*serviceStatusPageMeta)
	if !ok {
		return a.toolErrorWithReason("service_status", serviceID, reasonInvalidCursor, errInvalidCursor)
	}

	out := ServiceStatusOut{
		ServiceID:        meta.ServiceID,
		DisplayName:      meta.DisplayName,
		Sources:          req.entry.sources,
		Complete:         meta.Complete,
		SourceComplete:   meta.SourceComplete,
		DeliveryComplete: false,
		Truncated:        true,
		ByteBudget:       a.Cfg.Limits.MaxIncidentBytes,
		Reason:           meta.Reason,
		RetrievedAt:      time.Now().UTC().Format(time.RFC3339Nano),
		Note:             meta.Note,
		// The page keeps the byte budget flag of the original call. Its own
		// trim defers items to a later page, so it drops nothing and must not
		// raise the flag.
		ByteBudgetTruncated: meta.ByteBudgetTruncated,
	}

	// Take the next page of omitted items. The byte budget trims from the end,
	// so the returned items stay a prefix of the remaining omitted items.
	off := req.payload.Offset
	end := off + a.Cfg.Limits.MaxEvidenceItems
	if end > len(req.entry.items) {
		end = len(req.entry.items)
	}
	if off < end {
		out.Items = slices.Clone(req.entry.items[off:end])
	} else {
		out.Items = []evidence.Item{}
	}
	// The pagination fields join the measured payload before the trim, so
	// the reported byte_size describes the final page and the page never
	// exceeds the byte budget. The loop signs the real next cursor of each
	// candidate page, so the measurement is exact. The trim defers the
	// newest items of the page to a later page: they stay in the store
	// entry, and the next cursor serves them.
	for {
		consumed := off + len(out.Items)
		out.OmittedItems = len(req.entry.items) - consumed
		out.OrderConfidence, out.ApproximateOrderPairs = evidence.OrderConfidence(out.Items)
		hasMore := consumed < len(req.entry.items)
		out.HasMore = boolPtr(hasMore)
		if hasMore {
			out.NextCursor = a.nextPageCursor(req.entry.binding, req.payload.StoreID, consumed, req.payload.Page+1)
		} else {
			out.NextCursor = ""
		}
		if finalizeServiceStatusSize(&out) <= out.ByteBudget {
			break
		}
		if len(out.Items) == 0 {
			return a.toolErrorWithReason("service_status", serviceID, "response_budget_exceeded",
				fmt.Errorf("response budget %d bytes cannot hold the source metadata", out.ByteBudget))
		}
		out.Items = out.Items[:len(out.Items)-1]
	}
	if len(out.Items) == 0 && off < len(req.entry.items) {
		// The page cannot deliver one more item, so a cursor would repeat
		// this page forever.
		return a.toolErrorWithReason("service_status", serviceID, "response_budget_exceeded",
			fmt.Errorf("response budget %d bytes cannot hold one more item with the source metadata", out.ByteBudget))
	}
	a.Cache.PutAll(out.Items)
	a.Audit.Log(audit.Event{
		Action: "tool", Tool: "service_status", ServiceID: serviceID, Status: meta.Status,
		DurationMS: time.Since(start).Milliseconds(),
		Detail:     fmt.Sprintf("items=%d cursor_page=%d", len(out.Items), req.payload.Page),
	})
	return textResult(out), out, nil
}

// serveSearchLogsCursorPage serves one search_logs page from the store.
func (a *App) serveSearchLogsCursorPage(ctx context.Context, serviceID, cursor string) (*mcp.CallToolResult, any, error) {
	if err := ctx.Err(); err != nil {
		return a.toolErrorWithReason("search_logs", serviceID, "canceled", err)
	}
	req, err := a.validateCursor(cursor, "search_logs", serviceScope(serviceID))
	if err != nil {
		return a.toolErrorWithReason("search_logs", serviceID, cursorErrorReason(err), err)
	}
	// The verified payload names the scope when the caller omitted it.
	serviceID = pageServiceID(serviceID, req.payload)
	meta, ok := req.entry.meta.(*searchLogsPageMeta)
	if !ok {
		return a.toolErrorWithReason("search_logs", serviceID, reasonInvalidCursor, errInvalidCursor)
	}

	// Clone the stored sources before the per-page count derivation, so a
	// page never mutates the stored entry. Concurrent replays of one cursor
	// must not race on a shared slice.
	sources := slices.Clone(req.entry.sources)
	out := SearchLogsOut{
		ServiceID:        meta.ServiceID,
		EffectiveStart:   meta.EffectiveStart,
		EffectiveEnd:     meta.EffectiveEnd,
		Complete:         meta.Complete,
		SourceComplete:   meta.SourceComplete,
		DeliveryComplete: false,
		ByteBudget:       a.Cfg.Limits.MaxIncidentBytes,
		Note:             meta.Note,
		// The page keeps the byte budget flag of the original call. Its own
		// trim defers items to a later page, so it drops nothing and must not
		// raise the flag.
		ByteBudgetTruncated: meta.ByteBudgetTruncated,
	}
	if len(sources) > 0 {
		out.Source = sources[0]
	}
	if len(sources) > 1 {
		out.Sources = sources
	}

	off := req.payload.Offset
	// A page holds at most the line limit of the original call, which the
	// cursor binds.
	pageSize := meta.Limit
	if pageSize <= 0 {
		pageSize = a.Cfg.Limits.MaxLogLines
	}
	end := off + pageSize
	if end > len(req.entry.items) {
		end = len(req.entry.items)
	}
	if off < end {
		out.Items = slices.Clone(req.entry.items[off:end])
	} else {
		out.Items = []evidence.Item{}
	}
	// The pagination fields join the measured payload before the trim, so
	// the reported byte_size describes the final page and the page never
	// exceeds the byte budget. The loop signs the real next cursor of each
	// candidate page, so the measurement is exact. The trim defers the
	// newest items of the page to a later page: they stay in the store
	// entry, and the next cursor serves them.
	for {
		// The retained items are the report of each source.
		if len(out.Sources) > 1 {
			retained := make(map[evidence.SourceKind]int, len(out.Sources))
			for _, item := range out.Items {
				retained[item.Source]++
			}
			for index := range out.Sources {
				out.Sources[index].ItemCount = retained[out.Sources[index].Kind]
			}
			out.Source = out.Sources[0]
		} else {
			out.Source.ItemCount = len(out.Items)
		}
		consumed := off + len(out.Items)
		out.OmittedItems = len(req.entry.items) - consumed
		hasMore := consumed < len(req.entry.items)
		out.HasMore = boolPtr(hasMore)
		if hasMore {
			out.NextCursor = a.nextPageCursor(req.entry.binding, req.payload.StoreID, consumed, req.payload.Page+1)
		} else {
			out.NextCursor = ""
		}
		if finalizeSearchLogsSize(&out) <= out.ByteBudget {
			break
		}
		if len(out.Items) == 0 {
			return a.toolErrorWithReason("search_logs", serviceID, "response_budget_exceeded",
				fmt.Errorf("response budget %d bytes cannot hold the source metadata", out.ByteBudget))
		}
		out.Items = out.Items[:len(out.Items)-1]
	}
	if len(out.Items) == 0 && off < len(req.entry.items) {
		// The page cannot deliver one more item, so a cursor would repeat
		// this page forever.
		return a.toolErrorWithReason("search_logs", serviceID, "response_budget_exceeded",
			fmt.Errorf("response budget %d bytes cannot hold one more item with the source metadata", out.ByteBudget))
	}
	a.Cache.PutAll(out.Items)
	status := "ok"
	if !meta.Complete {
		status = "partial"
	}
	a.Audit.Log(audit.Event{
		Action: "tool", Tool: "search_logs", ServiceID: serviceID, Status: status,
		Detail: fmt.Sprintf("items=%d cursor_page=%d", len(out.Items), req.payload.Page),
	})
	return textResult(out), out, nil
}

// serveFailedCronsCursorPage serves one failed_crons page from the store.
func (a *App) serveFailedCronsCursorPage(ctx context.Context, serviceID, cursor string) (*mcp.CallToolResult, any, error) {
	if err := ctx.Err(); err != nil {
		return a.toolErrorWithReason("failed_crons", serviceID, "canceled", err)
	}
	req, err := a.validateCursor(cursor, "failed_crons", serviceScope(serviceID))
	if err != nil {
		return a.toolErrorWithReason("failed_crons", serviceID, cursorErrorReason(err), err)
	}
	// The verified payload names the scope when the caller omitted it.
	serviceID = pageServiceID(serviceID, req.payload)
	meta, ok := req.entry.meta.(*failedCronsPageMeta)
	if !ok {
		return a.toolErrorWithReason("failed_crons", serviceID, reasonInvalidCursor, errInvalidCursor)
	}

	out := FailedCronsOut{
		EffectiveStart:   meta.EffectiveStart,
		EffectiveEnd:     meta.EffectiveEnd,
		Sources:          req.entry.sources,
		Complete:         meta.Complete,
		SourceComplete:   meta.SourceComplete,
		DeliveryComplete: false,
		Truncated:        true,
		ByteBudget:       a.Cfg.Limits.MaxIncidentBytes,
		Reason:           meta.Reason,
		Note:             meta.Note,
		// The page keeps the byte budget flag of the original call. Its own
		// trim defers items to a later page, so it drops nothing and must not
		// raise the flag.
		ByteBudgetTruncated: meta.ByteBudgetTruncated,
	}

	off := req.payload.Offset
	end := off + a.Cfg.Limits.MaxEvidenceItems
	if end > len(req.entry.items) {
		end = len(req.entry.items)
	}
	if off < end {
		out.Items = slices.Clone(req.entry.items[off:end])
	} else {
		out.Items = []evidence.Item{}
	}
	// The pagination fields join the measured payload before the trim, so
	// the reported byte_size describes the final page and the page never
	// exceeds the byte budget. The loop signs the real next cursor of each
	// candidate page, so the measurement is exact. The trim defers the
	// newest items of the page to a later page: they stay in the store
	// entry, and the next cursor serves them.
	for {
		out.TimeBasis = failedCronsTimeBasis(out.Items)
		consumed := off + len(out.Items)
		out.OmittedItems = len(req.entry.items) - consumed
		hasMore := consumed < len(req.entry.items)
		out.HasMore = boolPtr(hasMore)
		if hasMore {
			out.NextCursor = a.nextPageCursor(req.entry.binding, req.payload.StoreID, consumed, req.payload.Page+1)
		} else {
			out.NextCursor = ""
		}
		if finalizeFailedCronsSize(&out) <= out.ByteBudget {
			break
		}
		if len(out.Items) == 0 {
			return a.toolErrorWithReason("failed_crons", serviceID, "response_budget_exceeded",
				fmt.Errorf("response budget %d bytes cannot hold the source metadata", out.ByteBudget))
		}
		out.Items = out.Items[:len(out.Items)-1]
	}
	if len(out.Items) == 0 && off < len(req.entry.items) {
		// The page cannot deliver one more item, so a cursor would repeat
		// this page forever.
		return a.toolErrorWithReason("failed_crons", serviceID, "response_budget_exceeded",
			fmt.Errorf("response budget %d bytes cannot hold one more item with the source metadata", out.ByteBudget))
	}
	a.Cache.PutAll(out.Items)
	a.Audit.Log(audit.Event{
		Action: "tool", Tool: "failed_crons", ServiceID: serviceID, Status: meta.Status,
		Detail: fmt.Sprintf("items=%d cursor_page=%d", len(out.Items), req.payload.Page),
	})
	return textResult(out), out, nil
}

// serveIncidentContextCursorPage serves one incident_context page from the
// store.
func (a *App) serveIncidentContextCursorPage(ctx context.Context, serviceID, cursor string) (*mcp.CallToolResult, any, error) {
	if err := ctx.Err(); err != nil {
		return a.toolErrorWithReason("incident_context", serviceID, "canceled", err)
	}
	req, err := a.validateCursor(cursor, "incident_context", serviceScope(serviceID))
	if err != nil {
		return a.toolErrorWithReason("incident_context", serviceID, cursorErrorReason(err), err)
	}
	// The verified payload names the scope when the caller omitted it.
	serviceID = pageServiceID(serviceID, req.payload)
	meta, ok := req.entry.meta.(*incidentContextPageMeta)
	if !ok {
		return a.toolErrorWithReason("incident_context", serviceID, reasonInvalidCursor, errInvalidCursor)
	}

	bundle := evidence.Bundle{
		ServiceID:        meta.ServiceID,
		RequestedStart:   meta.RequestedStart,
		RequestedEnd:     meta.RequestedEnd,
		EffectiveStart:   meta.EffectiveStart,
		EffectiveEnd:     meta.EffectiveEnd,
		Sources:          req.entry.sources,
		Complete:         meta.Complete,
		SourceComplete:   meta.SourceComplete,
		DeliveryComplete: false,
		Reason:           meta.Reason,
		Truncated:        true,
		Compact:          meta.Compact,
		ByteBudget:       a.Cfg.Limits.MaxIncidentBytes,
		RetrievedAt:      time.Now().UTC(),
		// The page keeps the coverage flags of the original call. Its own
		// trim defers items to a later page, so it drops nothing and must not
		// raise the byte budget flag.
		SelectionTruncated:  meta.SelectionTruncated,
		ByteBudgetTruncated: meta.ByteBudgetTruncated,
	}
	if bundle.Sources == nil {
		bundle.Sources = []evidence.SourceOutcome{}
	}

	off := req.payload.Offset
	end := off + meta.MaxItems
	if end > len(req.entry.items) {
		end = len(req.entry.items)
	}
	if off < end {
		bundle.Items = slices.Clone(req.entry.items[off:end])
	} else {
		bundle.Items = []evidence.Item{}
	}

	// Enforce the byte budget from the end, so the returned items stay a
	// prefix of the remaining omitted items. The pagination fields join the
	// measured payload before the trim, so the reported byte_size describes
	// the final page and the page never exceeds the byte budget. The loop
	// signs the real next cursor of each candidate page, so the measurement
	// is exact. The trim defers the newest items of the page to a later
	// page: they stay in the store entry, and the next cursor serves them.
	for {
		consumed := off + len(bundle.Items)
		remaining := len(req.entry.items) - consumed
		hasMore := consumed < len(req.entry.items)
		bundle.HasMore = boolPtr(hasMore)
		if hasMore {
			bundle.NextCursor = a.nextPageCursor(req.entry.binding, req.payload.StoreID, consumed, req.payload.Page+1)
		} else {
			bundle.NextCursor = ""
		}
		// The loss warnings state the loss of the original call, not the
		// remaining count of the page. Derive them with the stored total,
		// then restore the page rule for the omitted_items field before the
		// byte size is measured. The stale evidence warnings keep describing
		// the items of the page.
		bundle.OmittedItems = meta.OmittedItems
		RebuildCompactDerived(a.catalog, &bundle, meta.MaxItems)
		bundle.OmittedItems = remaining
		// Every page states the omitted source kinds of the original call.
		// The rebuild derives the field from the items of the page, so
		// restore the stored value and measure the byte size again.
		bundle.OmittedSources = slices.Clone(meta.OmittedSources)
		if bundle.OmittedSources == nil {
			bundle.OmittedSources = []string{}
		}
		finalizeIncidentByteSize(&bundle)
		if bundle.ByteSize <= bundle.ByteBudget {
			break
		}
		if len(bundle.Items) == 0 {
			return a.toolErrorWithReason("incident_context", serviceID, "response_budget_exceeded",
				fmt.Errorf("response budget %d bytes cannot hold the source metadata", bundle.ByteBudget))
		}
		bundle.Items = bundle.Items[:len(bundle.Items)-1]
	}
	if len(bundle.Items) == 0 && off < len(req.entry.items) {
		// The page cannot deliver one more item, so a cursor would repeat
		// this page forever.
		return a.toolErrorWithReason("incident_context", serviceID, "response_budget_exceeded",
			fmt.Errorf("response budget %d bytes cannot hold one more item with the source metadata", bundle.ByteBudget))
	}
	a.Cache.PutAll(bundle.Items)
	a.Audit.Log(audit.Event{
		Action: "tool", Tool: "incident_context", ServiceID: serviceID, Status: meta.Status,
		Detail: fmt.Sprintf("items=%d cursor_page=%d", len(bundle.Items), req.payload.Page),
	})
	out := IncidentContextOut(bundle)
	return textResult(out), out, nil
}
