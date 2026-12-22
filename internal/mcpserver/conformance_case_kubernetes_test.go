package mcpserver

import (
	"fmt"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/kubernetes"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// kubernetesSourceTime is the newest event time of the normal event read. It
// stays within the default event retention and before the read time.
var kubernetesSourceTime = time.Now().UTC().Add(-time.Hour).Truncate(time.Second)

func kubernetesConformanceEvent(prefix, message, severity, reason string, count string, at time.Time) string {
	return `{"metadata":{"name":"` + prefix + `","namespace":"media","uid":"` + prefix + `-uid",` +
		`"creationTimestamp":"` + at.Add(time.Second).Format(time.RFC3339) + `"},` +
		`"involvedObject":{"kind":"Pod","name":"media-api-0","namespace":"media"},` +
		`"reason":"` + reason + `","message":"` + message + `","type":"` + severity + `",` +
		`"count":` + count + `,"eventTime":"` + at.Format(time.RFC3339) + `"}`
}

func kubernetesConformanceEventList(items ...string) string {
	body := `{"kind":"EventList","apiVersion":"v1","metadata":{},"items":[`
	for index, item := range items {
		if index > 0 {
			body += ","
		}
		body += item
	}
	return body + `]}`
}

func kubernetesConformanceEventPage(continueToken, name, message string, at time.Time) string {
	continued := `{}`
	if continueToken != "" {
		continued = `{"continue":"` + continueToken + `"}`
	}
	return `{"kind":"EventList","apiVersion":"v1","metadata":` + continued + `,"items":[` +
		kubernetesConformanceEvent(name, message, "Warning", "BackOff", "1", at) + `]}`
}

func kubernetesConformancePod(name, phase string, ready bool) string {
	readyText := "False"
	if ready {
		readyText = "True"
	}
	return `{"metadata":{"name":"` + name + `","namespace":"media","uid":"` + name + `-uid",` +
		`"creationTimestamp":"2026-12-22T08:00:00Z","labels":{"app":"media"},"annotations":{"owner.example.internal/team":"platform"}},` +
		`"status":{"phase":"` + phase + `","conditions":[{"type":"Ready","status":"` + readyText + `"}],` +
		`"containerStatuses":[{"name":"app","ready":` + fmt.Sprintf("%t", ready) + `,"restartCount":0,"state":{"running":{}},"lastState":{}}]}}`
}

func kubernetesConformancePodList(items ...string) string {
	body := `{"kind":"PodList","apiVersion":"v1","metadata":{},"items":[`
	for index, item := range items {
		if index > 0 {
			body += ","
		}
		body += item
	}
	return body + `]}`
}

func kubernetesConformanceManyEvents(records int) string {
	var items []string
	for index := 0; index < records; index++ {
		items = append(items, kubernetesConformanceEvent(fmt.Sprintf("media-event-many-%03d", index),
			"event many", "Normal", "Scheduled", "1", kubernetesSourceTime))
	}
	return kubernetesConformanceEventList(items...)
}

func kubernetesConformanceManyPods(records int) string {
	var items []string
	for index := 0; index < records; index++ {
		items = append(items, kubernetesConformancePod(fmt.Sprintf("media-pod-many-%03d", index), "Running", true))
	}
	return kubernetesConformancePodList(items...)
}

func init() {
	validEvent := kubernetesConformanceEvent("media-event-valid", "valid event message", "Warning", "BackOff", "1", kubernetesSourceTime)
	invalidEvent := kubernetesConformanceEvent("media-event-invalid", "invalid event message", "Warning", "BackOff", `"many"`, kubernetesSourceTime)
	validPod := kubernetesConformancePod("media-pod-valid", "Running", true)
	invalidPod := `{"metadata":{"name":"media-pod-invalid","namespace":"media","uid":"media-pod-invalid-uid"},` +
		`"status":{"phase":"Running","containerStatuses":[{"name":"app","ready":true,"restartCount":"many","state":{"running":{}}}]}}`

	registerConformanceCase(conformanceCase{
		Kind: kubernetes.Kind,
		Binding: func(source string) config.Binding {
			return config.KubernetesRef{
				Source:         source,
				Namespaces:     []string{"media"},
				PageLimit:      2,
				IncludeMessage: true,
				EventRetention: 168 * time.Hour,
			}
		},
		Path: "/api/v1/namespaces/media/events",
		Pages: []string{
			kubernetesConformanceEventPage("page-2", "media-event-page-1", "first page event", kubernetesSourceTime),
			kubernetesConformanceEventPage("", "media-event-page-2", "last-page-marker", kubernetesSourceTime),
		},
		LastPageText: "last-page-marker",
		SourceTime:   kubernetesSourceTime,
		Text: func(value string) string {
			event := kubernetesConformanceEvent("media-event-text", value, "Warning", "BackOff", "1", kubernetesSourceTime)
			return kubernetesConformanceEventList(event)
		},
		WrongTypes:      kubernetesConformanceEventList(validEvent, invalidEvent),
		Partial:         kubernetesConformanceEventList(validEvent, invalidEvent),
		ManyLimit:       200,
		Many:            kubernetesConformanceManyEvents,
		ErrorBodyReason: "the Kubernetes API reports an error with an HTTP status and no core v1 list returns an error object with HTTP 200",
		Reads: map[conformanceRead]func(*conformanceCase){
			readSnapshot: func(c *conformanceCase) {
				c.Path = "/api/v1/namespaces/media/pods"
				c.Pages = nil
				c.Fixture = conformanceFixture("kubernetes/pods-v1.36.8.json")
				c.LastPageText = ""
				c.PaginationReason = "the conformance window read covers the page walk; the pod snapshot uses the same walk and the adapter tests cover the multi-page path"
				c.NoSourceCacheReason = "a pod body holds the pod spec with environment values"
				c.SourceTime = time.Time{}
				c.CollectionTimeReason = "a pod list has no event time, so the adapter uses the collection time and reports collection-derived quality"
				c.Text = nil
				c.NoTextReason = "the pod evidence holds closed state values, counts, and flags only; labels, annotations, names, and free text stay out"
				c.WrongTypes = kubernetesConformancePodList(validPod, invalidPod)
				c.Partial = kubernetesConformancePodList(validPod, invalidPod)
				c.Many = kubernetesConformanceManyPods
			},
		},
		E2E: "TestStdioKubernetesEvidence",
	})
}
