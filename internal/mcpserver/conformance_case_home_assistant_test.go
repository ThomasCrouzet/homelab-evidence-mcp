package mcpserver

import (
	"fmt"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/homeassistant"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

const conformanceHomeAssistantEntity = "sensor.boiler_room_temperature"

func init() {
	sourceTime := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	stamp := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000+00:00") }
	fullRow := func(stateEscaped string, at time.Time) string {
		return fmt.Sprintf(`{"entity_id":%q,"state":"%s","attributes":{},"last_changed":%q,"last_updated":%q}`,
			conformanceHomeAssistantEntity, stateEscaped, stamp(at), stamp(at))
	}
	reducedRow := func(stateEscaped string, at time.Time) string {
		return fmt.Sprintf(`{"state":"%s","last_changed":%q}`, stateEscaped, stamp(at))
	}
	historyBody := func(rows ...string) string {
		return "[[" + strings.Join(rows, ",") + "]]"
	}
	logbookBody := func(entries ...string) string {
		return "[" + strings.Join(entries, ",") + "]"
	}
	logbookEntry := func(at time.Time, label string) string {
		return fmt.Sprintf(`{"when":%q,"state":"%s","entity_id":%q,"name":"Boiler Room","message":%q}`,
			stamp(at), label, conformanceHomeAssistantEntity, label)
	}
	stateBody := func(entity, stateEscaped string) string {
		return fmt.Sprintf(`{"entity_id":%q,"state":"%s","attributes":{},"last_changed":"2026-12-20T08:30:00+00:00"}`, entity, stateEscaped)
	}
	baseline := sourceTime.Add(-time.Hour)
	middle := sourceTime.Add(-30 * time.Minute)
	normalHistory := historyBody(fullRow("off", baseline), reducedRow("on", middle), reducedRow("unavailable", sourceTime))
	normalLogbook := logbookBody(logbookEntry(sourceTime.Add(-20*time.Minute), "21.5"))

	registerConformanceCase(conformanceCase{
		Kind: homeassistant.Kind,
		Binding: func(source string) config.Binding {
			return config.HomeAssistantRef{
				Source:           source,
				Entities:         []string{conformanceHomeAssistantEntity},
				History:          true,
				Logbook:          true,
				HistoryRetention: 24 * time.Hour,
				MaxWindow:        6 * time.Hour,
				LogbookLimit:     100,
			}
		},
		Path:            "/api/states/",
		Fixture:         conformanceFixture("homeassistant/state-available-2026.12.3.json"),
		RequestsPerRead: 1,
		Text: func(value string) string {
			return stateBody(conformanceHomeAssistantEntity, value)
		},
		NoSourceCacheReason:  "each body holds personal data, so the adapter stores no response body",
		CollectionTimeReason: "an entity state has no source time; observed_at is the collection time",
		WrongTypes:           `{"entity_id":"sensor.boiler_room_temperature","state":42,"attributes":{},"last_changed":"2026-12-20T08:30:00+00:00"}`,
		PartialReason:        "the case binds one entity, so a malformed state leaves no valid record to keep",
		ManyReason:           "the binding selects one entity, so the snapshot has one state record",
		ErrorBodyReason:      "a route failure uses the HTTP status, and no route returns an error object with HTTP 200",
		PaginationReason:     "the adapter reads one entity state per allowlisted entity and does not page",
		E2E:                  "TestStdioHomeAssistantEvidence",
		Reads: map[conformanceRead]func(*conformanceCase){
			readWindow: func(c *conformanceCase) {
				c.Path = "/api/history/period/"
				c.Routes = map[string]string{
					"/api/logbook/": normalLogbook,
				}
				c.Fixture = normalHistory
				c.RequestsPerRead = 2
				c.Text = func(value string) string {
					return historyBody(fullRow("off", baseline), reducedRow("on", middle), reducedRow(value, sourceTime))
				}
				c.SourceTime = sourceTime
				c.CollectionTimeReason = ""
				c.WrongTypes = historyBody(`{"state":42,"last_changed":"` + stamp(sourceTime) + `"}`)
				c.Partial = historyBody(fullRow("on", middle), `{"state":42,"last_changed":"`+stamp(sourceTime)+`"}`)
				c.PartialReason = ""
				c.Many = func(records int) string {
					rows := make([]string, 0, records+1)
					// The first row of a list is a full state object, and it
					// carries the entity id of that list.
					rows = append(rows, fullRow("off", baseline))
					for index := records - 1; index >= 0; index-- {
						rows = append(rows, reducedRow("on", sourceTime.Add(-time.Duration(index)*time.Minute)))
					}
					return historyBody(rows...)
				}
				c.ManyLimit = 3
				c.ManyReason = ""
				c.ErrorBodyReason = "the history and logbook routes do not return an error object with HTTP 200"
				c.PaginationReason = "the adapter sends one bounded history request and one bounded logbook request and does not page"
			},
		},
	})
}
