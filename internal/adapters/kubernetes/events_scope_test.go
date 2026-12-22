package kubernetes

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// scopeBinding is one selector binding of the media namespace.
func scopeBinding() Binding {
	return Binding{Namespaces: []string{"media"}, LabelSelector: "app=media", EventRetention: 2 * time.Hour}
}

// podOwnedBy builds one selected pod with one owner reference.
func podOwnedBy(name, ownerKind, ownerName string) string {
	return `{"metadata":{"name":"` + name + `","namespace":"media","uid":"urn:kubernetes:pod:` + name + `",` +
		`"creationTimestamp":"2026-12-20T08:00:00Z","labels":{"app":"media"},` +
		`"ownerReferences":[{"kind":"` + ownerKind + `","name":"` + ownerName + `","controller":true}]},` +
		`"status":{"phase":"Running",` + runningStatus + `}}`
}

// replicaSetBody builds one ReplicaSet object with one owner and a pod
// template that holds an environment value.
func replicaSetBody(name, ownerKind, ownerName string) string {
	return `{"apiVersion":"apps/v1","kind":"ReplicaSet","metadata":{"name":"` + name + `","namespace":"media",` +
		`"uid":"urn:kubernetes:replicaset:` + name + `","creationTimestamp":"2026-12-20T08:00:00Z",` +
		`"ownerReferences":[{"kind":"` + ownerKind + `","name":"` + ownerName + `","controller":true}]},` +
		`"spec":{"template":{"spec":{"containers":[{"name":"app","env":[{"name":"TOKEN","value":"example.invalid/secret"}]}]}}},` +
		`"status":{"replicas":1}}`
}

// countReplicaSetGets counts the recorded ReplicaSet calls.
func countReplicaSetGets(calls []string) int {
	count := 0
	for _, call := range calls {
		if strings.Contains(call, "/replicasets/") {
			count++
		}
	}
	return count
}

// TestWindowAttributesTheOwningDeployment detects a Deployment event that the
// pod scope cannot link to the service.
func TestWindowAttributesTheOwningDeployment(t *testing.T) {
	const replicaSet = "media-api-7d9f8c6b5"
	const deployment = "media-api"
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = w.Write([]byte(podList("", podOwnedBy("media-api-7d9f8c6b5-x2k4q", "ReplicaSet", replicaSet))))
		case strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/"):
			if r.URL.RawQuery != "" {
				t.Errorf("the ReplicaSet read carries the query %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(replicaSetBody(replicaSet, "Deployment", deployment)))
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(eventList("",
				eventFor("pod", "Pod", "media-api-7d9f8c6b5-x2k4q"),
				eventFor("set", "ReplicaSet", replicaSet),
				eventFor("deploy", "Deployment", deployment))))
		default:
			http.NotFound(w, r)
		}
	})
	res, err := f.client.Window(context.Background(), "svc", scopeBinding(), readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if got := reasons(res); got != "pod set deploy" || res.Unattributed != 0 {
		t.Fatalf("reasons %q unattributed %d, want the pod, its ReplicaSet, and the owning Deployment", got, res.Unattributed)
	}
	calls := f.requests()
	if got := countReplicaSetGets(calls); got != 1 {
		t.Fatalf("ReplicaSet reads = %d, want one get of the owning ReplicaSet: %v", got, calls)
	}
	for _, call := range calls {
		if strings.Contains(call, "/replicasets") && !strings.HasPrefix(call, "GET /apis/apps/v1/namespaces/media/replicasets/"+replicaSet) {
			t.Fatalf("the ReplicaSet read is %s, want one get by name", call)
		}
		if strings.Contains(call, "/replicasets") && strings.Contains(call, "limit=") {
			t.Fatalf("the ReplicaSet read lists the namespace: %s", call)
		}
	}
}

// TestWindowKeepsTheIdentityUnverifiedForAnotherWorkload detects a read that
// claims full coverage while a second workload of the selector can hold no pod.
func TestWindowKeepsTheIdentityUnverifiedForAnotherWorkload(t *testing.T) {
	const replicaSet = "media-api-5c8f7b9d4"
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = w.Write([]byte(podList("", podOwnedBy("media-api-5c8f7b9d4-q7w2m", "ReplicaSet", replicaSet))))
		case strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/"):
			_, _ = w.Write([]byte(replicaSetBody(replicaSet, "Deployment", "media-api")))
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(eventList("",
				eventFor("other-workload", "Deployment", "media-other"),
				eventFor("other-pod", "Pod", "database-0"),
				eventFor("node", "Node", "node-a"))))
		default:
			http.NotFound(w, r)
		}
	})
	res, err := f.client.Window(context.Background(), "svc", scopeBinding(), readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 {
		t.Fatalf("items = %d, want no item", len(res.Items))
	}
	if res.Unattributed != 2 {
		t.Fatalf("unattributed = %d, want the Deployment of another workload and the other pod", res.Unattributed)
	}
	if res.OtherObjects != 1 {
		t.Fatalf("other objects = %d, want the node event", res.OtherObjects)
	}
}

// TestWindowDropsAWorkloadOfAnotherWorkloadWithTheBinding detects a binding
// statement that the adapter does not use.
func TestWindowDropsAWorkloadOfAnotherWorkloadWithTheBinding(t *testing.T) {
	const replicaSet = "media-api-6b4d9c2f7"
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = w.Write([]byte(podList("", podOwnedBy("media-api-6b4d9c2f7-t8v3k", "ReplicaSet", replicaSet))))
		case strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/"):
			status(w, http.StatusForbidden)
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(eventList("",
				eventFor("deploy", "Deployment", "media-api"),
				eventFor("other-workload", "Deployment", "media-other"))))
		default:
			http.NotFound(w, r)
		}
	})
	binding := scopeBinding()
	binding.Workloads = []string{"Deployment/media-api"}
	res, err := f.client.Window(context.Background(), "svc", binding, readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if got := reasons(res); got != "deploy" {
		t.Fatalf("reasons %q, want the named workload without the ReplicaSet permission", got)
	}
	if res.Unattributed != 0 || res.OtherObjects != 1 {
		t.Fatalf("unattributed = %d other = %d, want the other workload dropped", res.Unattributed, res.OtherObjects)
	}
}

// TestWindowKeepsThePresentScopeWhenTheReplicaSetGetIsForbidden detects a read
// that fails or claims a full scope without the optional permission.
func TestWindowKeepsThePresentScopeWhenTheReplicaSetGetIsForbidden(t *testing.T) {
	const replicaSet = "media-api-9f2c4e6a1"
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = w.Write([]byte(podList("", podOwnedBy("media-api-9f2c4e6a1-h5j8s", "ReplicaSet", replicaSet))))
		case strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/"):
			status(w, http.StatusForbidden)
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(eventList("",
				eventFor("deploy", "Deployment", "media-api"),
				eventFor("pod", "Pod", "media-api-9f2c4e6a1-h5j8s"))))
		default:
			http.NotFound(w, r)
		}
	})
	res, err := f.client.Window(context.Background(), "svc", scopeBinding(), readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatalf("a refused optional permission must not fail the read: %v", err)
	}
	if got := reasons(res); got != "pod" {
		t.Fatalf("reasons %q, want the pod and the ReplicaSet of the pod only", got)
	}
	if res.ReplicaSetForbidden != 1 {
		t.Fatalf("forbidden ReplicaSet reads = %d, want 1", res.ReplicaSetForbidden)
	}
	if res.Unattributed != 1 {
		t.Fatalf("unattributed = %d, want the Deployment event", res.Unattributed)
	}
	if res.Partial {
		t.Fatal("a refused optional permission is not a failed fetch")
	}
}

// TestWindowBoundsTheReplicaSetGets detects an unbounded number of ReplicaSet
// get requests.
func TestWindowBoundsTheReplicaSetGets(t *testing.T) {
	var pods []string
	for index := 0; index < 12; index++ {
		name := "media-api-rs-" + string(rune('a'+index))
		pods = append(pods, podOwnedBy("media-api-"+string(rune('a'+index))+"-x1y2z", "ReplicaSet", name))
	}
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = w.Write([]byte(podList("", pods...)))
		case strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/"):
			name := strings.TrimPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/")
			_, _ = w.Write([]byte(replicaSetBody(name, "Deployment", "media-api")))
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(eventList("")))
		default:
			http.NotFound(w, r)
		}
	})
	if _, err := f.client.Window(context.Background(), "svc", scopeBinding(), readTime.Add(-time.Hour), readTime); err != nil {
		t.Fatal(err)
	}
	if got := countReplicaSetGets(f.requests()); got != replicaSetGetsMaxPerRead {
		t.Fatalf("ReplicaSet reads = %d, want the fixed bound of %d", got, replicaSetGetsMaxPerRead)
	}
}

// TestWindowKeepsAChildOfWorkloadUncertain detects an event of an old
// ReplicaSet of a named Deployment that the read drops as another workload.
func TestWindowKeepsAChildOfWorkloadUncertain(t *testing.T) {
	const live = "media-api-7c9f8b6d5"
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = w.Write([]byte(podList("", podOwnedBy("media-api-7c9f8b6d5-x2k4q", "ReplicaSet", live))))
		case strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/"):
			_, _ = w.Write([]byte(replicaSetBody(live, "Deployment", "media-api")))
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(eventList("", eventFor("old-set", "ReplicaSet", "media-api-5b8d4c3a2"))))
		default:
			http.NotFound(w, r)
		}
	})
	binding := scopeBinding()
	binding.Workloads = []string{"Deployment/media-api"}
	res, err := f.client.Window(context.Background(), "svc", binding, readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 || res.Unattributed != 1 || res.OtherObjects != 0 {
		t.Fatalf("items %d unattributed %d other %d, want an uncertain ReplicaSet of the named Deployment",
			len(res.Items), res.Unattributed, res.OtherObjects)
	}
}

// TestWindowKeepsAJobOfANamedCronJobUncertain detects a Job event of a named
// CronJob that the read drops.
func TestWindowKeepsAJobOfANamedCronJobUncertain(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = w.Write([]byte(podList("", podOwnedBy("media-report-29123-k8x2p", "Job", "media-report-29123"))))
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(eventList("", eventFor("old-job", "Job", "media-report-29001"))))
		default:
			http.NotFound(w, r)
		}
	})
	binding := scopeBinding()
	binding.Workloads = []string{"CronJob/media-report"}
	res, err := f.client.Window(context.Background(), "svc", binding, readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 || res.Unattributed != 1 || res.OtherObjects != 0 {
		t.Fatalf("items %d unattributed %d other %d, want an uncertain Job of the named CronJob",
			len(res.Items), res.Unattributed, res.OtherObjects)
	}
}

// TestWindowKeepsAnUnknownKindUncertain detects a kind outside the known
// workload set that the read drops as another object.
func TestWindowKeepsAnUnknownKindUncertain(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = w.Write([]byte(podList("", podOwnedBy("media-api-9a8b7c6d5", "ReplicaSet", "media-api-rs"))))
		case strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/"):
			_, _ = w.Write([]byte(replicaSetBody("media-api-rs", "Deployment", "media-api")))
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(eventList("",
				eventFor("scale", "HorizontalPodAutoscaler", "media-api"),
				eventFor("service", "Service", "media-api"),
				eventFor("claim", "PersistentVolumeClaim", "media-cache"),
				eventFor("node", "Node", "node-a"))))
		default:
			http.NotFound(w, r)
		}
	})
	res, err := f.client.Window(context.Background(), "svc", scopeBinding(), readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 || res.Unattributed != 3 || res.OtherObjects != 1 {
		t.Fatalf("items %d unattributed %d other %d, want three uncertain kinds and one node event",
			len(res.Items), res.Unattributed, res.OtherObjects)
	}
}

// TestWindowKeepsAWorkloadUncertainWhenTheReplicaSetReadFails detects a
// Deployment event that the read drops after a failed ReplicaSet read.
func TestWindowKeepsAWorkloadUncertainWhenTheReplicaSetReadFails(t *testing.T) {
	serveFailing := func(t *testing.T) *fixture {
		return serve(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/pods"):
				_, _ = w.Write([]byte(podList("", podOwnedBy("media-api-4d5e6f7a8-x2k4q", "ReplicaSet", "media-api-rs"))))
			case strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/"):
				status(w, http.StatusInternalServerError)
			case strings.HasSuffix(r.URL.Path, "/events"):
				_, _ = w.Write([]byte(eventList("",
					eventFor("named", "Deployment", "media-api"),
					eventFor("other", "Deployment", "media-other"),
					eventFor("pod", "Pod", "media-api-4d5e6f7a8-x2k4q"))))
			default:
				http.NotFound(w, r)
			}
		})
	}
	t.Run("without the workloads list", func(t *testing.T) {
		f := serveFailing(t)
		res, err := f.client.Window(context.Background(), "svc", scopeBinding(), readTime.Add(-time.Hour), readTime)
		if err != nil {
			t.Fatal(err)
		}
		if got := reasons(res); got != "pod" || res.Unattributed != 2 || res.OtherObjects != 0 {
			t.Fatalf("reasons %q unattributed %d other %d, want the pod and two uncertain Deployments",
				got, res.Unattributed, res.OtherObjects)
		}
	})
	t.Run("with the workloads list", func(t *testing.T) {
		f := serveFailing(t)
		binding := scopeBinding()
		binding.Workloads = []string{"Deployment/media-api"}
		res, err := f.client.Window(context.Background(), "svc", binding, readTime.Add(-time.Hour), readTime)
		if err != nil {
			t.Fatal(err)
		}
		if got := reasons(res); got != "named pod" || res.Unattributed != 1 || res.OtherObjects != 0 {
			t.Fatalf("reasons %q unattributed %d other %d, want the unnamed Deployment to stay uncertain",
				got, res.Unattributed, res.OtherObjects)
		}
	})
}

// TestWindowKeepsAWorkloadUncertainWhenTheBoundStopsTheReads detects a
// Deployment event that the read drops after the ReplicaSet bound.
func TestWindowKeepsAWorkloadUncertainWhenTheBoundStopsTheReads(t *testing.T) {
	var pods []string
	for index := 0; index < 12; index++ {
		pods = append(pods, podOwnedBy("media-api-"+string(rune('a'+index))+"-x1y2z", "ReplicaSet", "media-api-rs-"+string(rune('a'+index))))
	}
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = w.Write([]byte(podList("", pods...)))
		case strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/"):
			name := strings.TrimPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/")
			_, _ = w.Write([]byte(replicaSetBody(name, "Deployment", "media-api")))
		case strings.HasSuffix(r.URL.Path, "/events"):
			_, _ = w.Write([]byte(eventList("", eventFor("other", "Deployment", "media-other"))))
		default:
			http.NotFound(w, r)
		}
	})
	binding := scopeBinding()
	binding.Workloads = []string{"Deployment/media-api"}
	res, err := f.client.Window(context.Background(), "svc", binding, readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 || res.Unattributed != 1 || res.OtherObjects != 0 {
		t.Fatalf("items %d unattributed %d other %d, want an uncertain Deployment after the bound",
			len(res.Items), res.Unattributed, res.OtherObjects)
	}
}

// TestWindowAfterAForbiddenReplicaSetGet detects a complete read when the
// workload list misses the Deployment of a selected pod, and a partial read
// when the list names each one.
func TestWindowAfterAForbiddenReplicaSetGet(t *testing.T) {
	cases := map[string]struct {
		workloads           []string
		replicaSets         []string
		unattributed, other int
	}{
		"the list names the owner":            {[]string{"Deployment/media-api"}, []string{"media-api-6b4d9c2f7"}, 0, 1},
		"the list misses the owner":           {[]string{"Deployment/media-web"}, []string{"media-api-6b4d9c2f7"}, 1, 0},
		"the list misses a second owner":      {[]string{"Deployment/media-api"}, []string{"media-api-6b4d9c2f7", "media-job-5c8f7b9d4"}, 1, 0},
		"a longer name is not the owner":      {[]string{"Deployment/media-api"}, []string{"media-api-worker-5c8f7b9d4"}, 1, 0},
		"a cut name does not give the owner":  {[]string{"Deployment/" + strings.Repeat("a", 242)}, []string{strings.Repeat("a", 242) + "-6b4d9c2f7f"}, 1, 0},
		"the kind of the named object counts": {[]string{"StatefulSet/media-api"}, []string{"media-api-6b4d9c2f7"}, 1, 0},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			f := serve(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/pods"):
					var pods []string
					for _, set := range test.replicaSets {
						pods = append(pods, podOwnedBy(set+"-t8v3k", "ReplicaSet", set))
					}
					_, _ = w.Write([]byte(podList("", pods...)))
				case strings.HasSuffix(r.URL.Path, "/events"):
					_, _ = w.Write([]byte(eventList("", eventFor("other", "Deployment", "media-other"))))
				default:
					status(w, http.StatusForbidden)
				}
			})
			binding := scopeBinding()
			binding.Workloads = test.workloads
			res, err := f.client.Window(context.Background(), "svc", binding, readTime.Add(-time.Hour), readTime)
			if err != nil {
				t.Fatal(err)
			}
			if res.Unattributed != test.unattributed || res.OtherObjects != test.other || res.ReplicaSetForbidden != 1 {
				t.Fatalf("unattributed = %d other = %d forbidden = %d, want %d, %d, and 1",
					res.Unattributed, res.OtherObjects, res.ReplicaSetForbidden, test.unattributed, test.other)
			}
		})
	}
}
