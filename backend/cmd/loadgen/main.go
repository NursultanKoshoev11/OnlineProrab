// Command loadgen drives the API the way the app does, to find out how many
// people it serves at once before it degrades.
//
// It is not a benchmark of single requests: each virtual user has its own
// account, its own project and its own session, and it works through the same
// endpoints the app calls, including multipart uploads and the AI search. The
// point is to find the knee — the concurrency at which latency or errors
// change character — and which resource gives out first.
//
// Accounts are created directly in the database and a real session is obtained
// through /auth/session/refresh, so no signing key is ever needed here and the
// tokens are exactly the ones the server issues. Everything it creates carries
// a marker and is removed again by -phase teardown.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	mathrand "math/rand"
	"mime/multipart"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// loadTestMarker names every row this tool creates, so teardown can find them
// and a human looking at the database can tell what they are.
const loadTestMarker = "LOADGEN"

// phonePrefix is outside the range real accounts use. Phones are unique, so a
// collision would fail loudly rather than touch someone's account.
const phonePrefix = "+99677700"

type virtualUser struct {
	Phone        string `json:"phone"`
	UserID       string `json:"user_id"`
	ProjectID    string `json:"project_id"`
	RefreshToken string `json:"refresh_token"`

	accessToken string
}

type state struct {
	Users []*virtualUser `json:"users"`
}

type sample struct {
	op      string
	status  int
	latency time.Duration
	err     string
}

type collector struct {
	mu      sync.Mutex
	samples []sample
}

func (c *collector) add(s sample) {
	c.mu.Lock()
	c.samples = append(c.samples, s)
	c.mu.Unlock()
}

type opStats struct {
	op            string
	count         int
	errors        int
	statuses      map[int]int
	errorMessages map[string]int
	p50, p95, p99 time.Duration
	max           time.Duration
}

func (c *collector) summarize(window time.Duration) (map[string]*opStats, int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	byOp := map[string][]time.Duration{}
	stats := map[string]*opStats{}
	total, failed := 0, 0
	for _, s := range c.samples {
		total++
		st, ok := stats[s.op]
		if !ok {
			st = &opStats{op: s.op, statuses: map[int]int{}, errorMessages: map[string]int{}}
			stats[s.op] = st
		}
		st.count++
		st.statuses[s.status]++
		bad := s.err != "" || s.status == 0 || s.status >= 400
		if bad {
			st.errors++
			failed++
			if s.err != "" {
				st.errorMessages[s.err]++
			}
		}
		byOp[s.op] = append(byOp[s.op], s.latency)
	}
	for op, durations := range byOp {
		sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
		st := stats[op]
		st.p50 = percentile(durations, 50)
		st.p95 = percentile(durations, 95)
		st.p99 = percentile(durations, 99)
		st.max = durations[len(durations)-1]
	}
	_ = window
	return stats, total, failed
}

func percentile(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	index := (len(sorted) - 1) * p / 100
	return sorted[index]
}

func main() {
	var (
		dbURL       = flag.String("db", os.Getenv("DATABASE_URL"), "Postgres URL")
		baseURL     = flag.String("base", "http://127.0.0.1:8080", "API base URL")
		statePath   = flag.String("state", "/tmp/loadgen-state.json", "where the created accounts are recorded")
		phase       = flag.String("phase", "", "setup | run | upload | ai | sse | teardown")
		users       = flag.Int("users", 20, "how many accounts to create or use")
		concurrency = flag.Int("concurrency", 10, "virtual users acting at the same time")
		duration    = flag.Duration("duration", 30*time.Second, "how long a run lasts")
		count       = flag.Int("count", 0, "how many operations in total (upload, ai); 0 means one per worker")
		sizeKB      = flag.Int("size-kb", 1500, "size of the generated image, in KiB")
		timeout     = flag.Duration("timeout", 60*time.Second, "per-request timeout")
		rateKBs     = flag.Int("rate-kbs", 100, "slow-upload: KiB per second each client sends")
	)
	flag.Parse()

	ctx := context.Background()
	switch *phase {
	case "setup":
		mustDB(ctx, *dbURL, func(pool *pgxpool.Pool) error {
			return setup(ctx, pool, *statePath, *users)
		})
	case "teardown":
		mustDB(ctx, *dbURL, func(pool *pgxpool.Pool) error {
			return teardown(ctx, pool, *statePath)
		})
	case "run":
		runPhase(ctx, *statePath, *baseURL, *users, *concurrency, *duration, *timeout)
	case "upload":
		uploadPhase(ctx, *statePath, *baseURL, *concurrency, *count, *sizeKB, *timeout)
	case "ai":
		aiPhase(ctx, *statePath, *baseURL, *concurrency, *count, *timeout)
	case "sse":
		ssePhase(ctx, *statePath, *baseURL, *concurrency, *duration)
	case "slow-upload":
		slowUploadPhase(ctx, *statePath, *baseURL, *concurrency, *sizeKB, *rateKBs, *timeout)
	default:
		fmt.Fprintln(os.Stderr, "need -phase setup|run|upload|ai|sse|teardown")
		os.Exit(2)
	}
}

func mustDB(ctx context.Context, url string, fn func(*pgxpool.Pool) error) {
	if strings.TrimSpace(url) == "" {
		fatal(fmt.Errorf("-db (or DATABASE_URL) is required for this phase"))
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		fatal(err)
	}
	defer pool.Close()
	if err := fn(pool); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "loadgen:", err)
	os.Exit(1)
}

// setup creates the accounts, their paid subscriptions, one project each and a
// refresh session whose token this tool knows. Nothing here goes through the
// API: logging in would spend real SMS codes.
func setup(ctx context.Context, pool *pgxpool.Pool, statePath string, users int) error {
	created := &state{}
	for i := 0; i < users; i++ {
		user := &virtualUser{Phone: fmt.Sprintf("%s%04d", phonePrefix, i)}
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (phone, name) VALUES ($1, $2) RETURNING id::text
		`, user.Phone, loadTestMarker).Scan(&user.UserID); err != nil {
			return fmt.Errorf("create user %s: %w", user.Phone, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO account_subscriptions
				(user_id, plan_code, status, billing_period, started_at, trial_ends_at, current_period_end)
			VALUES ($1, 'max', 'active', 'month', now() - interval '1 day', now() - interval '1 day', now() + interval '7 days')
			ON CONFLICT (user_id) DO UPDATE
			SET plan_code = 'max', status = 'active', current_period_end = now() + interval '7 days'
		`, user.UserID); err != nil {
			return fmt.Errorf("create subscription for %s: %w", user.Phone, err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO projects (owner_id, name, budget_amount, currency)
			VALUES ($1, $2, 1000000, 'KGS') RETURNING id::text
		`, user.UserID, loadTestMarker+" объект "+fmt.Sprint(i)).Scan(&user.ProjectID); err != nil {
			return fmt.Errorf("create project for %s: %w", user.Phone, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'owner')
		`, user.ProjectID, user.UserID); err != nil {
			return fmt.Errorf("create membership for %s: %w", user.Phone, err)
		}
		token, err := newToken()
		if err != nil {
			return err
		}
		user.RefreshToken = token
		if _, err := pool.Exec(ctx, `
			INSERT INTO refresh_sessions (user_id, token_hash, expires_at, device_name)
			VALUES ($1, $2, now() + interval '1 day', $3)
		`, user.UserID, hashToken(token), loadTestMarker); err != nil {
			return fmt.Errorf("create session for %s: %w", user.Phone, err)
		}
		created.Users = append(created.Users, user)
	}
	payload, err := json.MarshalIndent(created, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(statePath, payload, 0o600); err != nil {
		return err
	}
	fmt.Printf("created %d accounts with projects and sessions\n", len(created.Users))
	return nil
}

// teardown removes every account this tool created. Deleting the user cascades
// to its projects, expenses, files rows and sessions. Objects already written
// to S3 are listed so they can be removed there too.
func teardown(ctx context.Context, pool *pgxpool.Pool, statePath string) error {
	rows, err := pool.Query(ctx, `
		SELECT f.storage_path
		FROM files f
		JOIN projects p ON p.id = f.project_id
		JOIN users u ON u.id = p.owner_id
		WHERE u.name = $1 AND u.phone LIKE $2
	`, loadTestMarker, phonePrefix+"%")
	if err != nil {
		return fmt.Errorf("list uploaded objects: %w", err)
	}
	paths := []string{}
	for rows.Next() {
		var path string
		if rows.Scan(&path) == nil {
			paths = append(paths, path)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read uploaded objects: %w", err)
	}

	tag, err := pool.Exec(ctx, `
		DELETE FROM users WHERE name = $1 AND phone LIKE $2
	`, loadTestMarker, phonePrefix+"%")
	if err != nil {
		return fmt.Errorf("delete accounts: %w", err)
	}
	// Login attempts are keyed by phone, not by user, so they survive the
	// cascade and would skew the SMS budget for a day.
	if _, err := pool.Exec(ctx, `DELETE FROM auth_attempts WHERE phone LIKE $1`, phonePrefix+"%"); err != nil {
		return fmt.Errorf("delete auth attempts: %w", err)
	}
	fmt.Printf("deleted %d accounts\n", tag.RowsAffected())
	for _, path := range paths {
		fmt.Println("s3-object", path)
	}
	_ = os.Remove(statePath)
	return nil
}

func newToken() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func loadState(path string) *state {
	payload, err := os.ReadFile(path)
	if err != nil {
		fatal(fmt.Errorf("read state (run -phase setup first): %w", err))
	}
	loaded := &state{}
	if err := json.Unmarshal(payload, loaded); err != nil {
		fatal(err)
	}
	if len(loaded.Users) == 0 {
		fatal(fmt.Errorf("state holds no accounts"))
	}
	statePathForSaving = path
	allUsers = loaded.Users
	return loaded
}

func newClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		MaxIdleConns:        512,
		MaxIdleConnsPerHost: 512,
		MaxConnsPerHost:     0,
		IdleConnTimeout:     90 * time.Second,
	}
	return &http.Client{Transport: transport, Timeout: timeout}
}

// signIn exchanges the refresh token for a real access token, the same way the
// app does on launch.
func signIn(ctx context.Context, client *http.Client, baseURL string, user *virtualUser) error {
	body, _ := json.Marshal(map[string]string{"refresh_token": user.RefreshToken})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/auth/session/refresh", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode >= 400 {
		return fmt.Errorf("refresh for %s: %d %s", user.Phone, response.StatusCode, strings.TrimSpace(string(payload)))
	}
	var decoded struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return err
	}
	if decoded.AccessToken == "" {
		return fmt.Errorf("refresh for %s returned no access token", user.Phone)
	}
	user.accessToken = decoded.AccessToken
	if decoded.RefreshToken != "" {
		user.RefreshToken = decoded.RefreshToken
	}
	return nil
}

// saveState writes the accounts back, because every sign-in rotates the refresh
// token: without this a second run presents a token the server has already
// replaced, which it accepts only inside its reuse grace and otherwise treats
// as theft, revoking the session.
func saveState(path string, users []*virtualUser) {
	payload, err := json.MarshalIndent(&state{Users: users}, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not serialize state:", err)
		return
	}
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "could not save state:", err)
	}
}

func signInAll(ctx context.Context, client *http.Client, baseURL string, users []*virtualUser) {
	var group sync.WaitGroup
	var failures atomic.Int64
	for _, user := range users {
		group.Add(1)
		go func(u *virtualUser) {
			defer group.Done()
			if err := signIn(ctx, client, baseURL, u); err != nil {
				fmt.Fprintln(os.Stderr, "sign-in failed:", err)
				failures.Add(1)
			}
		}(user)
	}
	group.Wait()
	if failures.Load() > 0 {
		fatal(fmt.Errorf("%d of %d accounts could not sign in", failures.Load(), len(users)))
	}
	if statePathForSaving != "" {
		saveState(statePathForSaving, allUsers)
	}
}

// statePathForSaving and allUsers let signInAll persist the rotated tokens
// without every phase threading them through.
var (
	statePathForSaving string
	allUsers           []*virtualUser
)

type call struct {
	op     string
	method string
	path   string
	body   []byte
}

func do(ctx context.Context, client *http.Client, baseURL string, user *virtualUser, c call, into *collector) {
	start := time.Now()
	var reader io.Reader
	if len(c.body) > 0 {
		reader = bytes.NewReader(c.body)
	}
	request, err := http.NewRequestWithContext(ctx, c.method, baseURL+c.path, reader)
	if err != nil {
		into.add(sample{op: c.op, latency: time.Since(start), err: err.Error()})
		return
	}
	request.Header.Set("Authorization", "Bearer "+user.accessToken)
	if len(c.body) > 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		into.add(sample{op: c.op, latency: time.Since(start), err: shortError(err)})
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 8<<20))
	response.Body.Close()
	into.add(sample{op: c.op, status: response.StatusCode, latency: time.Since(start)})
}

func shortError(err error) string {
	message := err.Error()
	switch {
	case strings.Contains(message, "context deadline exceeded"):
		return "timeout"
	case strings.Contains(message, "connection reset"):
		return "connection reset"
	case strings.Contains(message, "connection refused"):
		return "connection refused"
	case strings.Contains(message, "EOF"):
		return "EOF"
	}
	if len(message) > 90 {
		return message[:90]
	}
	return message
}

// runPhase is the mixed read-and-write load: the screens the app opens and the
// expenses people add, in roughly the proportion a working day produces.
func runPhase(ctx context.Context, statePath, baseURL string, users, concurrency int, duration, timeout time.Duration) {
	loaded := loadState(statePath)
	if users > len(loaded.Users) {
		users = len(loaded.Users)
	}
	pool := loaded.Users[:users]
	client := newClient(timeout)
	signInAll(ctx, client, baseURL, pool)

	into := &collector{}
	deadline := time.Now().Add(duration)
	var group sync.WaitGroup
	var operations atomic.Int64
	for worker := 0; worker < concurrency; worker++ {
		group.Add(1)
		go func(worker int) {
			defer group.Done()
			random := mathrand.New(mathrand.NewSource(time.Now().UnixNano() + int64(worker)))
			for time.Now().Before(deadline) {
				user := pool[worker%len(pool)]
				for _, c := range dayOfWork(user, random) {
					if !time.Now().Before(deadline) {
						return
					}
					do(ctx, client, baseURL, user, c, into)
					operations.Add(1)
				}
			}
		}(worker)
	}
	group.Wait()
	report(fmt.Sprintf("mixed load, %d workers over %d accounts", concurrency, users), into, duration)
}

// dayOfWork is one pass of what a person actually does: open the app, look at a
// project, add an expense, check the team and the plan. Reads outnumber writes,
// as they do in the app.
func dayOfWork(user *virtualUser, random *mathrand.Rand) []call {
	expense, _ := json.Marshal(map[string]any{
		"project_id": user.ProjectID,
		"title":      fmt.Sprintf("%s расход %d", loadTestMarker, random.Intn(1_000_000)),
		"category":   "material",
		"amount":     float64(random.Intn(50_000)) + 100,
		"currency":   "KGS",
		"vendor":     "Поставщик",
		"spent_at":   time.Now().UTC().Format("2006-01-02"),
	})
	calls := []call{
		{op: "GET /projects", method: http.MethodGet, path: "/api/v1/projects"},
		{op: "GET /cost-items", method: http.MethodGet, path: "/api/v1/cost-items?project_id=" + user.ProjectID},
		{op: "GET /subscriptions/status", method: http.MethodGet, path: "/api/v1/subscriptions/status"},
		{op: "GET /tasks", method: http.MethodGet, path: "/api/v1/tasks?project_id=" + user.ProjectID},
		{op: "POST /cost-items", method: http.MethodPost, path: "/api/v1/cost-items", body: expense},
		{op: "GET /cost-items", method: http.MethodGet, path: "/api/v1/cost-items?project_id=" + user.ProjectID},
		{op: "GET /project-members", method: http.MethodGet, path: "/api/v1/project-members?project_id=" + user.ProjectID},
		{op: "GET /files", method: http.MethodGet, path: "/api/v1/files?project_id=" + user.ProjectID},
	}
	// Every fourth pass also opens the reports and the audit log, the two
	// heaviest reads in the app.
	if random.Intn(4) == 0 {
		calls = append(calls,
			call{op: "GET /daily-reports", method: http.MethodGet, path: "/api/v1/daily-reports?project_id=" + user.ProjectID},
			call{op: "GET /audit-logs", method: http.MethodGet, path: "/api/v1/audit-logs?project_id=" + user.ProjectID},
		)
	}
	return calls
}

// uploadPhase has every worker send a real JPEG at the same moment, which is
// the case the owner asked about: a crew photographing receipts together.
func uploadPhase(ctx context.Context, statePath, baseURL string, concurrency, count, sizeKB int, timeout time.Duration) {
	loaded := loadState(statePath)
	client := newClient(timeout)
	pool := loaded.Users
	if concurrency > len(pool) {
		concurrency = len(pool)
	}
	pool = pool[:concurrency]
	signInAll(ctx, client, baseURL, pool)
	if count <= 0 {
		count = concurrency
	}

	image := generateJPEG(sizeKB)
	fmt.Printf("image is %d KiB\n", len(image)/1024)
	into := &collector{}
	start := time.Now()
	var group sync.WaitGroup
	// Release every worker at once: the point is simultaneity, not throughput.
	gate := make(chan struct{})
	perWorker := count / concurrency
	if perWorker < 1 {
		perWorker = 1
	}
	for worker := 0; worker < concurrency; worker++ {
		group.Add(1)
		go func(worker int) {
			defer group.Done()
			user := pool[worker%len(pool)]
			<-gate
			for i := 0; i < perWorker; i++ {
				uploadOne(ctx, client, baseURL, user, image, into)
			}
		}(worker)
	}
	close(gate)
	group.Wait()
	report(fmt.Sprintf("%d simultaneous uploads of %d KiB by %d accounts", perWorker*concurrency, len(image)/1024, concurrency), into, time.Since(start))
}

func uploadOne(ctx context.Context, client *http.Client, baseURL string, user *virtualUser, jpeg []byte, into *collector) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("project_id", user.ProjectID)
	_ = writer.WriteField("kind", "receipt")
	part, err := writer.CreateFormFile("file", loadTestMarker+".jpg")
	if err != nil {
		into.add(sample{op: "POST /files/upload", err: err.Error()})
		return
	}
	if _, err := part.Write(jpeg); err != nil {
		into.add(sample{op: "POST /files/upload", err: err.Error()})
		return
	}
	writer.Close()

	start := time.Now()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/files/upload", bytes.NewReader(body.Bytes()))
	if err != nil {
		into.add(sample{op: "POST /files/upload", latency: time.Since(start), err: err.Error()})
		return
	}
	request.Header.Set("Authorization", "Bearer "+user.accessToken)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response, err := client.Do(request)
	if err != nil {
		into.add(sample{op: "POST /files/upload", latency: time.Since(start), err: shortError(err)})
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	response.Body.Close()
	into.add(sample{op: "POST /files/upload", status: response.StatusCode, latency: time.Since(start)})
}

// generateJPEG builds a photo-like image of roughly the requested size. Noise
// rather than flat colour, so JPEG cannot compress it away and the bytes on the
// wire are what a phone camera would send.
func generateJPEG(sizeKB int) []byte {
	random := mathrand.New(mathrand.NewSource(1))
	// Noise at quality 92 costs roughly 1.5 bytes per pixel. Starting from that
	// estimate and growing 5% at a time keeps the result close to the requested
	// size, which matters when the point is to sit just under the server's cap.
	side := int(math.Sqrt(float64(sizeKB)*1024/1.5)) * 9 / 10
	if side < 200 {
		side = 200
	}
	for {
		canvas := image.NewRGBA(image.Rect(0, 0, side, side))
		for y := 0; y < side; y++ {
			for x := 0; x < side; x++ {
				canvas.Set(x, y, color.RGBA{
					R: uint8(random.Intn(256)),
					G: uint8(random.Intn(256)),
					B: uint8(random.Intn(256)),
					A: 255,
				})
			}
		}
		buffer := &bytes.Buffer{}
		if err := jpeg.Encode(buffer, canvas, &jpeg.Options{Quality: 92}); err != nil {
			fatal(err)
		}
		if buffer.Len() >= sizeKB*1024 || side >= 6000 {
			return buffer.Bytes()
		}
		side = side * 21 / 20
	}
}

// aiPhase exercises the expense search that calls an external model. Each call
// costs money and may take most of a minute, so the count stays small and is
// always given explicitly.
func aiPhase(ctx context.Context, statePath, baseURL string, concurrency, count int, timeout time.Duration) {
	loaded := loadState(statePath)
	if count <= 0 {
		count = concurrency
	}
	client := newClient(timeout)
	pool := loaded.Users
	if concurrency > len(pool) {
		concurrency = len(pool)
	}
	pool = pool[:concurrency]
	signInAll(ctx, client, baseURL, pool)

	into := &collector{}
	start := time.Now()
	var group sync.WaitGroup
	gate := make(chan struct{})
	for worker := 0; worker < concurrency && worker < count; worker++ {
		group.Add(1)
		go func(worker int) {
			defer group.Done()
			user := pool[worker%len(pool)]
			body, _ := json.Marshal(map[string]string{
				"project_id": user.ProjectID,
				"query":      "сколько всего потратили на материалы",
			})
			<-gate
			do(ctx, client, baseURL, user, call{
				op:     "POST /expense-ai/search",
				method: http.MethodPost,
				path:   "/api/v1/expense-ai/search",
				body:   body,
			}, into)
		}(worker)
	}
	close(gate)
	group.Wait()
	report(fmt.Sprintf("%d simultaneous AI searches", concurrency), into, time.Since(start))
}

// ssePhase holds open as many realtime streams as asked for, which is what the
// app does while someone has it in the foreground.
func ssePhase(ctx context.Context, statePath, baseURL string, connections int, duration time.Duration) {
	loaded := loadState(statePath)
	client := newClient(0)
	// Accounts are reused when more streams are asked for than there are
	// accounts, which is realistic: the server allows several devices per
	// person, up to its own per-user ceiling.
	pool := loaded.Users
	signInAll(ctx, client, baseURL, pool)

	streamCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	var connected, rejected, dropped atomic.Int64
	var group sync.WaitGroup
	for worker := 0; worker < connections; worker++ {
		group.Add(1)
		go func(worker int) {
			defer group.Done()
			user := pool[worker%len(pool)]
			request, err := http.NewRequestWithContext(streamCtx, http.MethodGet, baseURL+"/api/v1/realtime", nil)
			if err != nil {
				rejected.Add(1)
				return
			}
			request.Header.Set("Authorization", "Bearer "+user.accessToken)
			request.Header.Set("Accept", "text/event-stream")
			response, err := client.Do(request)
			if err != nil {
				rejected.Add(1)
				return
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				rejected.Add(1)
				return
			}
			connected.Add(1)
			buffer := make([]byte, 4096)
			for {
				if _, err := response.Body.Read(buffer); err != nil {
					if streamCtx.Err() == nil {
						dropped.Add(1)
					}
					return
				}
			}
		}(worker)
	}
	group.Wait()
	fmt.Printf("realtime: %d streams held, %d refused, %d dropped before the end\n",
		connected.Load(), rejected.Load(), dropped.Load())
}

// throttledReader hands out the body at a fixed rate, the way a phone on a weak
// mobile connection does. The server's read deadline applies to the whole
// request, so a large file sent slowly is the case most likely to be cut off.
type throttledReader struct {
	data      []byte
	offset    int
	bytesPerS int
	started   time.Time
}

func (t *throttledReader) Read(p []byte) (int, error) {
	if t.offset >= len(t.data) {
		return 0, io.EOF
	}
	if t.started.IsZero() {
		t.started = time.Now()
	}
	chunk := t.bytesPerS / 20
	if chunk < 1 {
		chunk = 1
	}
	if chunk > len(p) {
		chunk = len(p)
	}
	if t.offset+chunk > len(t.data) {
		chunk = len(t.data) - t.offset
	}
	// Sleep until this many bytes are "due" at the chosen rate.
	due := time.Duration(float64(t.offset+chunk) / float64(t.bytesPerS) * float64(time.Second))
	if wait := due - time.Since(t.started); wait > 0 {
		time.Sleep(wait)
	}
	copy(p, t.data[t.offset:t.offset+chunk])
	t.offset += chunk
	return chunk, nil
}

// slowUploadPhase answers what happens to someone uploading a photo over a weak
// connection: the server's ReadTimeout covers reading the request body, so the
// upload is cut off even though nothing is wrong with it.
func slowUploadPhase(ctx context.Context, statePath, baseURL string, concurrency, sizeKB, rateKBs int, timeout time.Duration) {
	loaded := loadState(statePath)
	client := newClient(timeout)
	pool := loaded.Users
	if concurrency > len(pool) {
		concurrency = len(pool)
	}
	pool = pool[:concurrency]
	signInAll(ctx, client, baseURL, pool)

	picture := generateJPEG(sizeKB)
	expected := time.Duration(float64(len(picture)) / float64(rateKBs*1024) * float64(time.Second))
	fmt.Printf("sending %d KiB at %d KiB/s, which should take about %s\n",
		len(picture)/1024, rateKBs, expected.Round(time.Second))

	into := &collector{}
	start := time.Now()
	var group sync.WaitGroup
	for worker := 0; worker < concurrency; worker++ {
		group.Add(1)
		go func(worker int) {
			defer group.Done()
			user := pool[worker%len(pool)]
			body := &bytes.Buffer{}
			writer := multipart.NewWriter(body)
			_ = writer.WriteField("project_id", user.ProjectID)
			_ = writer.WriteField("kind", "receipt")
			part, err := writer.CreateFormFile("file", loadTestMarker+".jpg")
			if err != nil {
				into.add(sample{op: "POST /files/upload (slow)", err: err.Error()})
				return
			}
			_, _ = part.Write(picture)
			writer.Close()

			callStart := time.Now()
			reader := &throttledReader{data: body.Bytes(), bytesPerS: rateKBs * 1024}
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/files/upload", reader)
			if err != nil {
				into.add(sample{op: "POST /files/upload (slow)", latency: time.Since(callStart), err: err.Error()})
				return
			}
			request.Header.Set("Authorization", "Bearer "+user.accessToken)
			request.Header.Set("Content-Type", writer.FormDataContentType())
			request.ContentLength = int64(body.Len())
			response, err := client.Do(request)
			if err != nil {
				into.add(sample{op: "POST /files/upload (slow)", latency: time.Since(callStart), err: shortError(err)})
				return
			}
			payload, _ := io.ReadAll(io.LimitReader(response.Body, 1<<16))
			response.Body.Close()
			if response.StatusCode >= 400 {
				fmt.Printf("  server said: %d %s\n", response.StatusCode, strings.TrimSpace(string(payload)))
			}
			into.add(sample{op: "POST /files/upload (slow)", status: response.StatusCode, latency: time.Since(callStart)})
		}(worker)
	}
	group.Wait()
	report(fmt.Sprintf("%d slow uploads of %d KiB at %d KiB/s", concurrency, len(picture)/1024, rateKBs), into, time.Since(start))
}

func report(title string, into *collector, window time.Duration) {
	stats, total, failed := into.summarize(window)
	fmt.Printf("\n=== %s ===\n", title)
	fmt.Printf("requests %d, failed %d (%.1f%%), wall %s, throughput %.1f req/s\n",
		total, failed, percent(failed, total), window.Round(time.Millisecond),
		float64(total)/window.Seconds())
	ops := make([]string, 0, len(stats))
	for op := range stats {
		ops = append(ops, op)
	}
	sort.Strings(ops)
	fmt.Printf("%-28s %7s %7s %9s %9s %9s %9s\n", "operation", "count", "errors", "p50", "p95", "p99", "max")
	for _, op := range ops {
		st := stats[op]
		fmt.Printf("%-28s %7d %7d %9s %9s %9s %9s\n", st.op, st.count, st.errors,
			st.p50.Round(time.Millisecond), st.p95.Round(time.Millisecond),
			st.p99.Round(time.Millisecond), st.max.Round(time.Millisecond))
	}
	for _, op := range ops {
		st := stats[op]
		for status, n := range st.statuses {
			if status >= 400 {
				fmt.Printf("  %s -> HTTP %d x%d\n", st.op, status, n)
			}
		}
		for message, n := range st.errorMessages {
			fmt.Printf("  %s -> %s x%d\n", st.op, message, n)
		}
	}
}

func percent(part, whole int) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) * 100 / float64(whole)
}
