package mcpserver

import (
	"fmt"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/proxmoxbackup"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

func init() {
	const pbsT0 = 1795089600
	sourceTime := time.Unix(pbsT0, 0).UTC()

	task := func(upid, status string) string {
		return fmt.Sprintf(`{"upid":%q,"node":"localhost","pid":1,"pstart":2,"starttime":%d,"worker_type":"backup","worker_id":"store-a:vm/101","user":"reader@pbs!audit","endtime":%d,"status":%q}`,
			upid, pbsT0, pbsT0+60, status)
	}
	tasksBody := func(records ...string) string {
		return `{"data":[` + strings.Join(records, ",") + `]}`
	}
	manyTasks := func(status string) func(int) string {
		return func(records int) string {
			entries := make([]string, 0, records)
			for index := 0; index < records; index++ {
				entries = append(entries, task(fmt.Sprintf("UPID:node-a:fixture:%012d:backup:store-a:101:reader@pbs!audit:", index), status))
			}
			return tasksBody(entries...)
		}
	}

	registerConformanceCase(conformanceCase{
		Kind: proxmoxbackup.Kind,
		Binding: func(source string) config.Binding {
			return config.ProxmoxBackupRef{
				Source:     source,
				Datastore:  "store-a",
				Node:       "node-a",
				TaskLimit:  100,
				TaskWindow: 168 * time.Hour,
			}
		},
		Path: "/status/datastore-usage",
		Routes: map[string]string{
			"/admin/datastore": conformanceFixture("proxmox-backup/datastore-admin-4.2.15-1.json"),
		},
		Fixture:              conformanceFixture("proxmox-backup/datastore-usage-4.2.15-1.json"),
		RequestsPerRead:      2,
		CollectionTimeReason: "datastore usage has no event time, so observed_at is the collection time",
		NoTextReason:         "the adapter emits fixed labels and allowlisted state values only, not free text of the source",
		WrongTypes:           `{"data":[{"store":42}]}`,
		PartialReason:        "a malformed datastore row fails the read; the adapter keeps no partial datastore state",
		ManyReason:           "the binding selects one datastore, so the snapshot has one state record",
		ErrorBodyReason:      "a route failure uses the HTTP status, and no route returns an error object with HTTP 200",
		PaginationReason:     "the adapter does not use the start offset of the task list; it sends one bounded request and reports truncation",
		E2E:                  "TestStdioProxmoxBackupEvidence",
		Reads: map[conformanceRead]func(*conformanceCase){
			readWindow: func(c *conformanceCase) {
				c.Path = "/nodes/node-a/tasks"
				c.Routes = nil
				c.Fixture = conformanceFixture("proxmox-backup/tasks-success-4.2.15-1.json")
				c.RequestsPerRead = 1
				c.SourceTime = sourceTime
				c.CollectionTimeReason = ""
				c.MayBeIncompleteReason = "a task read covers one bounded window only"
				c.WrongTypes = `{"data":[{"upid":"fixture","starttime":"not-a-number","worker_type":"backup","status":"OK"}]}`
				c.Partial = tasksBody(
					task("UPID:node-a:fixture:000000000001:backup:store-a:101:reader@pbs!audit:", "OK"),
					`{"node":"localhost","starttime":1795089600,"worker_type":"backup","endtime":1795089660,"status":"OK"}`,
				)
				c.PartialReason = ""
				c.Many = manyTasks("OK")
				c.ManyLimit = 3
				c.ManyReason = ""
				c.NoTextReason = "the adapter emits fixed labels and allowlisted state values only, not free text of the source"
			},
			readCrons: func(c *conformanceCase) {
				c.Path = "/nodes/node-a/tasks"
				c.Routes = nil
				c.Fixture = conformanceFixture("proxmox-backup/tasks-failed-4.2.15-1.json")
				c.RequestsPerRead = 1
				c.SourceTime = sourceTime
				c.CollectionTimeReason = ""
				c.MayBeIncompleteReason = "a task read covers one bounded window only"
				c.WrongTypes = `{"data":[{"upid":"fixture","starttime":"not-a-number","worker_type":"backup","status":"failure"}]}`
				c.Partial = tasksBody(
					task("UPID:node-a:fixture:000000000001:backup:store-a:101:reader@pbs!audit:", "fixture failure"),
					`{"node":"localhost","starttime":1795089600,"worker_type":"backup","endtime":1795089660,"status":"OK"}`,
				)
				c.PartialReason = ""
				c.Many = manyTasks("fixture failure")
				c.ManyLimit = 3
				c.ManyReason = ""
				c.NoTextReason = "the adapter emits fixed labels and allowlisted state values only, not free text of the source"
			},
		},
	})
}
