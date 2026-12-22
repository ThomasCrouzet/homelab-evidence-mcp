package mcpserver

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/proxmox"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// proxmoxStartTime is the newest starttime of the task-list fixture.
var proxmoxStartTime = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func init() {
	registerConformanceCase(conformanceCase{
		Kind: proxmox.Kind,
		Binding: func(source string) config.Binding {
			return config.ProxmoxRef{
				Source:      source,
				Nodes:       []string{"example-a"},
				Guests:      []int{101, 102},
				Storages:    []string{"local"},
				MaxGuests:   500,
				MaxStorages: 128,
				TaskLimit:   200,
				// The fixture times are fixed. A finite retention would drop
				// them at a later date.
				TaskRetention: 0,
			}
		},
		Path: "/cluster/resources",
		Routes: map[string]string{
			"/nodes/example-a/status":  conformanceFixture("proxmox/node-status-9.x.json"),
			"/nodes/example-a/storage": conformanceFixture("proxmox/node-storage-9.x.json"),
		},
		Fixture:              conformanceFixture("proxmox/cluster-resources-9.x.json"),
		RequestsPerRead:      3,
		NoTextReason:         "the snapshot shows closed state words and numeric identifiers only; the task read carries the task type text",
		CollectionTimeReason: "the cluster resources list gives no event time; the state is computed at read time",
		WrongTypes:           `{"data":42}`,
		Partial: `{"data":[{"type":"node","node":"example-a","status":"online"},` +
			`{"type":"node","node":"bad node","status":"online"},` +
			`{"type":"qemu","node":"example-a","vmid":101,"status":"running"},` +
			`{"type":"lxc","node":"example-a","vmid":102,"status":"stopped"},` +
			`{"type":"storage","node":"example-a","storage":"local","status":"available"}]}`,
		Many: func(records int) string {
			rows := []map[string]any{{"type": "node", "node": "example-a", "status": "online"}}
			for i := 1; i < records; i++ {
				// The binding names two guests, so the records repeat them.
				rows = append(rows, map[string]any{"type": "qemu", "vmid": 101 + i%2, "node": "example-a", "status": "running"})
			}
			raw, _ := json.Marshal(map[string]any{"data": rows})
			return string(raw)
		},
		ManyLimit:        200,
		ErrorBodyReason:  "Proxmox VE reports a failed call with a non-200 status; a 200 body always holds the data field",
		PaginationReason: "the adapter does not use the start offset of the task list; it sends one bounded request per node and reports truncation",
		Reads: map[conformanceRead]func(*conformanceCase){
			readWindow: func(c *conformanceCase) {
				c.Path = "/nodes/example-a/tasks"
				c.Routes = nil
				c.Fixture = conformanceFixture("proxmox/task-list-9.x.json")
				c.RequestsPerRead = 1
				c.SourceTime = proxmoxStartTime
				c.CollectionTimeReason = ""
				c.MayBeIncompleteReason = "the task history retention is not published; the adapter marks a task window retention limited"
				c.NoTextReason = ""
				c.Partial = `{"data":[{"upid":"UPID:example-a:1:","node":"example-a","type":"vzsnapshot","id":"101","status":"OK","starttime":1797760800,"endtime":1797760830},` +
					`{"upid":"UPID:example-a:2:","node":"example-a","type":"vzsnapshot","id":"102","status":"OK","starttime":"bad","endtime":1797760830}]}`
				c.Text = func(value string) string {
					return `{"data":[{"upid":"UPID:example-a:0000A1B6:0001C2D6:6B27A720:vzsnapshot:101:root@pam:","node":"example-a","type":"` +
						value + `","id":"101","status":"OK","starttime":1797760800,"endtime":1797760830}]}`
				}
				c.Many = func(records int) string {
					rows := make([]map[string]any, 0, records)
					for i := 0; i < records; i++ {
						rows = append(rows, map[string]any{
							"upid":      fmt.Sprintf("UPID:example-a:%04X:%04X:6B27A720:vzdump:%d:root@pam:", i+1, i+1, 101+i),
							"node":      "example-a",
							"type":      "vzdump",
							"id":        "101",
							"status":    "OK",
							"starttime": 1797760800,
							"endtime":   1797760860,
						})
					}
					raw, _ := json.Marshal(map[string]any{"data": rows})
					return string(raw)
				}
			},
		},
		E2E: "TestStdioProxmoxEvidence",
	})
}
