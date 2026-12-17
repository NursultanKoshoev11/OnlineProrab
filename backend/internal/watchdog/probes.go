package watchdog

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// HTTPProbe asks an endpoint whether it is alive. It is deliberately dumb:
// anything other than the expected status is a failure, because that is what
// a phone in somebody's hand would see.
type HTTPProbe struct {
	CheckName string
	URL       string
	Expect    int
	Client    *http.Client
	Timeout   time.Duration
}

// Name reports the check's identity.
func (p HTTPProbe) Name() string { return p.CheckName }

// Probe performs the request and classifies the outcome.
func (p HTTPProbe) Probe(ctx context.Context) Status {
	expect := p.Expect
	if expect == 0 {
		expect = http.StatusOK
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	client := p.Client
	if client == nil {
		client = &http.Client{}
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	started := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.URL, nil)
	if err != nil {
		return Status{Name: p.CheckName, Detail: fmt.Sprintf("Неверный адрес %s: %v", p.URL, err)}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Status{Name: p.CheckName, Detail: fmt.Sprintf("%s не отвечает: %v", p.URL, err)}
	}
	defer func() { _ = resp.Body.Close() }()

	took := time.Since(started).Round(time.Millisecond)
	if resp.StatusCode != expect {
		return Status{
			Name:   p.CheckName,
			Detail: fmt.Sprintf("%s ответил %d вместо %d", p.URL, resp.StatusCode, expect),
		}
	}
	return Status{
		Name:   p.CheckName,
		OK:     true,
		Detail: fmt.Sprintf("%s — %d за %s", p.URL, resp.StatusCode, took),
	}
}

// MemoryProbe watches how much memory the host has left. It reads
// MemAvailable, not MemFree: the kernel's cache is free for the taking, and
// counting it as used would cry wolf on every healthy Linux box.
type MemoryProbe struct {
	// MeminfoPath defaults to /proc/meminfo; tests point it at a fixture.
	MeminfoPath string
	// MinAvailablePercent is the floor, below which the probe fails.
	MinAvailablePercent float64
}

// Name reports the check's identity.
func (p MemoryProbe) Name() string { return "Память" }

// Probe reads /proc/meminfo and compares what is available with the floor.
func (p MemoryProbe) Probe(context.Context) Status {
	path := p.MeminfoPath
	if path == "" {
		path = "/proc/meminfo"
	}
	total, available, err := readMeminfo(path)
	if err != nil {
		return Status{Name: p.Name(), Detail: fmt.Sprintf("Не удалось прочитать %s: %v", path, err)}
	}
	if total == 0 {
		return Status{Name: p.Name(), Detail: fmt.Sprintf("В %s нет MemTotal", path)}
	}

	percent := float64(available) / float64(total) * 100
	floor := p.MinAvailablePercent
	if floor <= 0 {
		floor = 10
	}
	detail := fmt.Sprintf("Свободно %s из %s (%.0f%%)",
		humanBytes(available*1024), humanBytes(total*1024), percent)
	if percent < floor {
		return Status{Name: p.Name(), Detail: detail + fmt.Sprintf(", порог %.0f%%", floor)}
	}
	return Status{Name: p.Name(), OK: true, Detail: detail}
}

func readMeminfo(path string) (totalKB, availableKB uint64, err error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = file.Close() }()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, found := strings.Cut(scanner.Text(), ":")
		if !found {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		parsed, convErr := strconv.ParseUint(fields[0], 10, 64)
		if convErr != nil {
			continue
		}
		switch key {
		case "MemTotal":
			totalKB = parsed
		case "MemAvailable":
			availableKB = parsed
		}
	}
	return totalKB, availableKB, scanner.Err()
}

// DiskProbe watches free space on a filesystem. A full disk is the failure
// that takes everything down at once — Postgres stops writing, uploads fail,
// logs stop — so it is worth knowing about while there is still room to act.
type DiskProbe struct {
	Path string
	// MaxUsedPercent is the ceiling, above which the probe fails.
	MaxUsedPercent float64
}

// Name reports the check's identity.
func (p DiskProbe) Name() string { return "Диск" }

// Probe measures usage of the filesystem holding Path.
func (p DiskProbe) Probe(context.Context) Status {
	path := p.Path
	if path == "" {
		path = "/"
	}
	usage, err := diskUsage(path)
	if err != nil {
		return Status{Name: p.Name(), Detail: fmt.Sprintf("Не удалось измерить %s: %v", path, err)}
	}
	ceiling := p.MaxUsedPercent
	if ceiling <= 0 {
		ceiling = 85
	}
	detail := fmt.Sprintf("%s: занято %s из %s (%.0f%%), свободно %s",
		path, humanBytes(usage.UsedBytes), humanBytes(usage.TotalBytes),
		usage.UsedPercent(), humanBytes(usage.FreeBytes))
	if usage.UsedPercent() > ceiling {
		return Status{Name: p.Name(), Detail: detail + fmt.Sprintf(", порог %.0f%%", ceiling)}
	}
	return Status{Name: p.Name(), OK: true, Detail: detail}
}

// DiskUsage is what a filesystem reports about itself.
type DiskUsage struct {
	TotalBytes uint64
	FreeBytes  uint64
	UsedBytes  uint64
}

// UsedPercent is how full the filesystem is, 0 when it has no size.
func (u DiskUsage) UsedPercent() float64 {
	if u.TotalBytes == 0 {
		return 0
	}
	return float64(u.UsedBytes) / float64(u.TotalBytes) * 100
}

// BackupProbe checks that a backup finished recently. The backup script
// writes a marker when it succeeds; a stale marker means backups have been
// failing quietly, which is the worst way for them to fail.
type BackupProbe struct {
	MarkerPath string
	MaxAge     time.Duration
	Now        func() time.Time
}

// Name reports the check's identity.
func (p BackupProbe) Name() string { return "Бэкап" }

// Probe compares the marker's timestamp with the allowed age.
func (p BackupProbe) Probe(context.Context) Status {
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	maxAge := p.MaxAge
	if maxAge <= 0 {
		maxAge = 8 * time.Hour
	}

	info, err := os.Stat(p.MarkerPath)
	if err != nil {
		if os.IsNotExist(err) {
			return Status{Name: p.Name(), Detail: "Отметки об успешном бэкапе нет совсем"}
		}
		return Status{Name: p.Name(), Detail: fmt.Sprintf("Не удалось прочитать отметку: %v", err)}
	}

	age := now().Sub(info.ModTime())
	detail := fmt.Sprintf("Последний успешный бэкап %s назад", humanDuration(age))
	if age > maxAge {
		return Status{Name: p.Name(), Detail: detail + fmt.Sprintf(", допустимо %s", humanDuration(maxAge))}
	}
	return Status{Name: p.Name(), OK: true, Detail: detail}
}

// DockerProbe reads a sanitized snapshot produced on the production host.
// Direct daemon access is only used for standalone development.
type DockerProbe struct {
	SnapshotPath string
	// SocketPath defaults to /var/run/docker.sock.
	SocketPath string
	// Expect names the containers that must be running. A container that is
	// present but not expected is reported, never alerted on.
	Expect []string
	// Client lets tests substitute a server over a different transport.
	Client *http.Client
	// BaseURL defaults to the fake host Docker's socket transport expects.
	BaseURL string
}

// Name reports the check's identity.
func (p DockerProbe) Name() string { return "Контейнеры" }

type dockerContainer struct {
	Names  []string `json:"Names"`
	State  string   `json:"State"`
	Status string   `json:"Status"`
}

func (c dockerContainer) name() string {
	if len(c.Names) == 0 {
		return "(без имени)"
	}
	return strings.TrimPrefix(c.Names[0], "/")
}

func (c dockerContainer) unhealthy() bool {
	return strings.Contains(c.Status, "(unhealthy)")
}

// Probe lists the containers and checks the expected ones are up and healthy.
func (p DockerProbe) Probe(ctx context.Context) Status {
	containers, err := p.list(ctx)
	if err != nil {
		return Status{Name: p.Name(), Detail: fmt.Sprintf("Не удалось опросить Docker: %v", err)}
	}

	byName := make(map[string]dockerContainer, len(containers))
	for _, c := range containers {
		byName[c.name()] = c
	}

	var problems []string
	for _, want := range p.Expect {
		c, ok := byName[want]
		switch {
		case !ok:
			problems = append(problems, want+" — контейнера нет")
		case c.State != "running":
			problems = append(problems, fmt.Sprintf("%s — %s", want, c.State))
		case c.unhealthy():
			problems = append(problems, want+" — unhealthy")
		}
	}
	sort.Strings(problems)

	if len(problems) > 0 {
		return Status{Name: p.Name(), Detail: strings.Join(problems, "\n")}
	}
	return Status{
		Name:   p.Name(),
		OK:     true,
		Detail: fmt.Sprintf("Все %d %s на месте и здоровы", len(p.Expect), containersWord(len(p.Expect))),
	}
}

// List returns every container the daemon knows about, for /containers.
func (p DockerProbe) List(ctx context.Context) ([]ContainerInfo, error) {
	containers, err := p.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ContainerInfo, 0, len(containers))
	for _, c := range containers {
		out = append(out, ContainerInfo{Name: c.name(), State: c.State, Status: c.Status})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ContainerInfo is one container as the operator wants to read about it.
type ContainerInfo struct {
	Name   string
	State  string
	Status string
}

func (p DockerProbe) list(ctx context.Context) ([]dockerContainer, error) {
	if p.SnapshotPath != "" {
		f, err := os.Open(p.SnapshotPath)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if age := time.Since(info.ModTime()); age > 2*time.Minute || age < -time.Minute {
			return nil, fmt.Errorf("устаревшие данные о контейнерах, проверьте таймер на сервере")
		}
		var containers []dockerContainer
		if err := json.NewDecoder(f).Decode(&containers); err != nil {
			return nil, err
		}
		return containers, nil
	}
	client := p.Client
	if client == nil {
		socket := p.SocketPath
		if socket == "" {
			socket = "/var/run/docker.sock"
		}
		client = &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(ctx, "unix", socket)
				},
			},
		}
	}
	base := p.BaseURL
	if base == "" {
		base = "http://docker"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/containers/json?all=1", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("docker ответил %d", resp.StatusCode)
	}

	var containers []dockerContainer
	if err := json.NewDecoder(resp.Body).Decode(&containers); err != nil {
		return nil, err
	}
	return containers, nil
}

// humanBytes renders a byte count the way a person reads it.
func humanBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d Б", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit && exp < 3; n /= unit {
		div *= unit
		exp++
	}
	suffix := []string{"КБ", "МБ", "ГБ", "ТБ"}[exp]
	return fmt.Sprintf("%.1f %s", float64(b)/float64(div), suffix)
}
