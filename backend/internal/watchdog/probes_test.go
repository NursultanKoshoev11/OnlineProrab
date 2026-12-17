package watchdog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHTTPProbeAcceptsTheExpectedStatusOnly(t *testing.T) {
	var code int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
	}))
	defer server.Close()

	probe := HTTPProbe{CheckName: "API", URL: server.URL}

	code = http.StatusOK
	if res := probe.Probe(context.Background()); !res.OK {
		t.Fatalf("200 must pass, got %+v", res)
	}
	code = http.StatusInternalServerError
	res := probe.Probe(context.Background())
	if res.OK {
		t.Fatalf("500 must fail, got %+v", res)
	}
	if !strings.Contains(res.Detail, "500") {
		t.Fatalf("detail should carry the status code: %q", res.Detail)
	}
}

func TestHTTPProbeFailsWhenNobodyAnswers(t *testing.T) {
	// A port nothing listens on stands in for a dead service.
	probe := HTTPProbe{CheckName: "API", URL: "http://127.0.0.1:1/health", Timeout: time.Second}
	if res := probe.Probe(context.Background()); res.OK {
		t.Fatalf("an unreachable service must fail, got %+v", res)
	}
}

func TestMemoryProbeComparesAvailableAgainstTheFloor(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "meminfo")
	// 2 GB total, 100 MB available: 5%.
	contents := "MemTotal:        2097152 kB\nMemFree:          40000 kB\nMemAvailable:     102400 kB\nBuffers:           1000 kB\n"
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}

	tight := MemoryProbe{MeminfoPath: path, MinAvailablePercent: 10}
	if res := tight.Probe(context.Background()); res.OK {
		t.Fatalf("5%% available must fail a 10%% floor, got %+v", res)
	}
	loose := MemoryProbe{MeminfoPath: path, MinAvailablePercent: 1}
	if res := loose.Probe(context.Background()); !res.OK {
		t.Fatalf("5%% available must pass a 1%% floor, got %+v", res)
	}
}

func TestMemoryProbeReportsAnUnreadableFile(t *testing.T) {
	probe := MemoryProbe{MeminfoPath: filepath.Join(t.TempDir(), "missing")}
	res := probe.Probe(context.Background())
	if res.OK || !strings.Contains(res.Detail, "Не удалось прочитать") {
		t.Fatalf("want a readable complaint, got %+v", res)
	}
}

func TestDiskUsagePercent(t *testing.T) {
	u := DiskUsage{TotalBytes: 200, UsedBytes: 50}
	if got := u.UsedPercent(); got != 25 {
		t.Fatalf("UsedPercent() = %v, want 25", got)
	}
	if got := (DiskUsage{}).UsedPercent(); got != 0 {
		t.Fatalf("an empty usage must not divide by zero, got %v", got)
	}
}

func TestBackupProbeFailsOnAStaleMarker(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "last-success")
	if err := os.WriteFile(marker, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(marker, now, now.Add(-9*time.Hour)); err != nil {
		t.Fatal(err)
	}

	probe := BackupProbe{MarkerPath: marker, MaxAge: 8 * time.Hour, Now: func() time.Time { return now }}
	if res := probe.Probe(context.Background()); res.OK {
		t.Fatalf("a 9-hour-old backup must fail an 8-hour limit, got %+v", res)
	}

	if err := os.Chtimes(marker, now, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if res := probe.Probe(context.Background()); !res.OK {
		t.Fatalf("a one-hour-old backup must pass, got %+v", res)
	}
}

func TestBackupProbeFailsWhenTheMarkerIsMissing(t *testing.T) {
	probe := BackupProbe{MarkerPath: filepath.Join(t.TempDir(), "never-written"), MaxAge: time.Hour}
	if res := probe.Probe(context.Background()); res.OK {
		t.Fatalf("no marker means no proven backup, got %+v", res)
	}
}

// dockerServer stands in for the Docker daemon's /containers/json.
func dockerServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/containers/json") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestDockerProbeChecksTheExpectedContainers(t *testing.T) {
	body := `[
		{"Names":["/stroy-api"],"State":"running","Status":"Up 5 days (healthy)"},
		{"Names":["/stroy-postgres"],"State":"running","Status":"Up 5 days (healthy)"}
	]`
	server := dockerServer(t, body)
	probe := DockerProbe{BaseURL: server.URL, Client: server.Client(), Expect: []string{"stroy-api", "stroy-postgres"}}

	if res := probe.Probe(context.Background()); !res.OK {
		t.Fatalf("both containers are up, got %+v", res)
	}

	probe.Expect = append(probe.Expect, "stroy-caddy")
	res := probe.Probe(context.Background())
	if res.OK || !strings.Contains(res.Detail, "stroy-caddy") {
		t.Fatalf("a missing container must be named in the failure, got %+v", res)
	}
}

func TestDockerProbeNoticesStoppedAndUnhealthyContainers(t *testing.T) {
	body := `[
		{"Names":["/stroy-api"],"State":"running","Status":"Up 2 minutes (unhealthy)"},
		{"Names":["/stroy-postgres"],"State":"exited","Status":"Exited (0) 1 hour ago"}
	]`
	server := dockerServer(t, body)
	probe := DockerProbe{BaseURL: server.URL, Client: server.Client(), Expect: []string{"stroy-api", "stroy-postgres"}}

	res := probe.Probe(context.Background())
	if res.OK {
		t.Fatalf("want a failure, got %+v", res)
	}
	if !strings.Contains(res.Detail, "unhealthy") || !strings.Contains(res.Detail, "exited") {
		t.Fatalf("both problems must appear: %q", res.Detail)
	}
}

func TestDockerProbeListIsSortedAndStripsSlashes(t *testing.T) {
	body := `[
		{"Names":["/stroy-website"],"State":"running","Status":"Up 1 day"},
		{"Names":["/stroy-api"],"State":"running","Status":"Up 5 days (healthy)"}
	]`
	server := dockerServer(t, body)
	probe := DockerProbe{BaseURL: server.URL, Client: server.Client()}

	list, err := probe.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "stroy-api" || list[1].Name != "stroy-website" {
		t.Fatalf("want a sorted, slash-free list, got %+v", list)
	}
}

func TestContainerSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "containers.json")
	probe := DockerProbe{SnapshotPath: path, Expect: []string{"api"}}
	if probe.Probe(context.Background()).OK {
		t.Fatal("missing snapshot accepted")
	}
	if err := os.WriteFile(path, []byte(`[{"Names":["api"],"State":"running","Status":"healthy"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if result := probe.Probe(context.Background()); !result.OK {
		t.Fatal(result)
	}
	old := time.Now().Add(-3 * time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if probe.Probe(context.Background()).OK {
		t.Fatal("stale snapshot accepted")
	}
}

func TestDockerProbeReportsADeadSocket(t *testing.T) {
	probe := DockerProbe{SocketPath: filepath.Join(t.TempDir(), "docker.sock"), Expect: []string{"stroy-api"}}
	res := probe.Probe(context.Background())
	if res.OK || !strings.Contains(res.Detail, "Docker") {
		t.Fatalf("want a Docker complaint, got %+v", res)
	}
}

func TestHumanBytes(t *testing.T) {
	cases := map[uint64]string{
		512:                    "512 Б",
		2048:                   "2.0 КБ",
		5 * 1024 * 1024:        "5.0 МБ",
		3 * 1024 * 1024 * 1024: "3.0 ГБ",
	}
	for in, want := range cases {
		if got := humanBytes(in); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestContainersWord(t *testing.T) {
	cases := map[int]string{
		1: "контейнер", 2: "контейнера", 4: "контейнера",
		5: "контейнеров", 11: "контейнеров", 21: "контейнер", 22: "контейнера",
	}
	for n, want := range cases {
		if got := containersWord(n); got != want {
			t.Errorf("containersWord(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestDockerProbeCountsContainersInWords(t *testing.T) {
	body := `[{"Names":["/stroy-api"],"State":"running","Status":"Up 1 day (healthy)"}]`
	server := dockerServer(t, body)
	probe := DockerProbe{BaseURL: server.URL, Client: server.Client(), Expect: []string{"stroy-api"}}

	res := probe.Probe(context.Background())
	if !res.OK || !strings.Contains(res.Detail, "1 контейнер на месте") {
		t.Fatalf("detail = %q", res.Detail)
	}
}
