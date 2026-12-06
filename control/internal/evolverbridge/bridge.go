package evolverbridge

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

const batchLimit = 100

var sourceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

// Config binds one platform database and tenant to one Evolver instance.
type Config struct {
	PlatformDB string
	Checkpoint string
	Tenant     string
	Source     string
	EvolverURL string
	IDKey      string
	Token      string
}

// Bridge should be polled by one goroutine. The receiver deduplicates retries
// using the same opaque trace ID, including after process or cursor recovery.
type Bridge struct {
	db       *sql.DB
	conn     *sql.Conn
	config   Config
	endpoint string
	client   *http.Client
}

func endpoint(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.Contains(origin, "#") || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("Evolver URL must be an HTTPS origin or an explicit loopback HTTP origin")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && (u.Scheme != "http" || ip == nil || !ip.IsLoopback() || u.Port() == "") {
		return "", errors.New("Evolver URL must be HTTPS or an explicit loopback HTTP origin")
	}
	u.Path = "/v1/traces"
	return u.String(), nil
}

func sqliteFile(path, mode string) string {
	name := filepath.ToSlash(path)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	return (&url.URL{Scheme: "file", Path: name, RawQuery: "mode=" + mode}).String()
}

func openCheckpoint(platform, checkpoint string) error {
	source, err := os.Stat(platform)
	if err != nil {
		return fmt.Errorf("inspect platform database: %w", err)
	}
	if !source.Mode().IsRegular() {
		return errors.New("platform database must be a regular SQLite file")
	}
	if err := os.MkdirAll(filepath.Dir(checkpoint), 0700); err != nil {
		return fmt.Errorf("create bridge checkpoint directory: %w", err)
	}
	file, err := os.OpenFile(checkpoint, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		return file.Close()
	}
	if !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create bridge checkpoint database: %w", err)
	}
	info, err := os.Lstat(checkpoint)
	if err != nil || !info.Mode().IsRegular() || os.SameFile(source, info) {
		return errors.New("checkpoint must be a separate, regular SQLite file")
	}
	return nil
}

func Open(ctx context.Context, cfg Config) (_ *Bridge, finalErr error) {
	if !filepath.IsAbs(cfg.PlatformDB) || !filepath.IsAbs(cfg.Checkpoint) || cfg.Tenant == "" ||
		len(cfg.Tenant) > 256 || strings.TrimSpace(cfg.Tenant) != cfg.Tenant || strings.IndexFunc(cfg.Tenant, unicode.IsControl) >= 0 ||
		!sourceName.MatchString(cfg.Source) || len(cfg.IDKey) < 32 || cfg.Token == cfg.IDKey ||
		(cfg.Token != "" && (len(cfg.Token) < 32 || strings.IndexFunc(cfg.Token, unicode.IsSpace) >= 0)) {
		return nil, errors.New("configure absolute database paths, a tenant, a source name and a dedicated trace ID key of at least 32 bytes")
	}
	address, err := endpoint(cfg.EvolverURL)
	if err != nil {
		return nil, err
	}
	cfg.PlatformDB = filepath.Clean(cfg.PlatformDB)
	cfg.Checkpoint = filepath.Clean(cfg.Checkpoint)
	if err = openCheckpoint(cfg.PlatformDB, cfg.Checkpoint); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqliteFile(cfg.Checkpoint, "rw"))
	if err != nil {
		return nil, err
	}
	defer func() {
		if finalErr != nil {
			_ = db.Close()
		}
	}()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if finalErr != nil {
			_ = conn.Close()
		}
	}()
	const schema = `PRAGMA busy_timeout=5000;
		PRAGMA journal_mode=WAL;
		PRAGMA synchronous=FULL;
		CREATE TABLE IF NOT EXISTS bridge_binding (singleton INTEGER PRIMARY KEY CHECK(singleton=1), fingerprint TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS delivered_tasks (task_id TEXT PRIMARY KEY) WITHOUT ROWID;`
	if _, err := conn.ExecContext(ctx, schema); err != nil {
		return nil, fmt.Errorf("initialize bridge checkpoint: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS platform", sqliteFile(cfg.PlatformDB, "ro")); err != nil {
		return nil, fmt.Errorf("attach platform task database read-only: %w", err)
	}
	// Do not rebind an existing cursor to a different tenant, source, or Evolver.
	bound := mac(cfg.IDKey, "checkpoint", cfg.PlatformDB, address, cfg.Source, cfg.Tenant)
	if _, err := conn.ExecContext(ctx, "INSERT OR IGNORE INTO bridge_binding VALUES(1,?)", bound); err != nil {
		return nil, err
	}
	var fingerprint string
	if err := conn.QueryRowContext(ctx, "SELECT fingerprint FROM bridge_binding WHERE singleton=1").Scan(&fingerprint); err != nil {
		return nil, err
	}
	if fingerprint != bound {
		return nil, errors.New("checkpoint belongs to another bridge configuration")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{
		Timeout:       5 * time.Second,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &Bridge{db: db, conn: conn, config: cfg, endpoint: address, client: client}, nil
}

func (b *Bridge) Close() error {
	b.client.CloseIdleConnections()
	return errors.Join(b.conn.Close(), b.db.Close())
}

func mac(key string, fields ...string) string {
	h := hmac.New(sha256.New, []byte(key))
	for _, field := range fields {
		fmt.Fprintf(h, "%d:%s", len(field), field)
	}
	return hex.EncodeToString(h.Sum(nil))
}

type terminalTask struct{ id, state string }

func (b *Bridge) pending(ctx context.Context) ([]terminalTask, error) {
	rows, err := b.conn.QueryContext(ctx, `SELECT t.id, t.state FROM platform.tasks t
		JOIN platform.agents a ON a.id=t.agent_id
		WHERE a.tenant_id=? AND t.state IN ('COMPLETED','FAILED','CANCELLED')
		AND NOT EXISTS (SELECT 1 FROM main.delivered_tasks d WHERE d.task_id=t.id)
		ORDER BY t.created_at,t.id LIMIT ?`, b.config.Tenant, batchLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []terminalTask
	for rows.Next() {
		var task terminalTask
		if err := rows.Scan(&task.id, &task.state); err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

type observation struct {
	ID        string `json:"id"`
	Category  string `json:"category"`
	Succeeded bool   `json:"succeeded"`
}

func (b *Bridge) send(ctx context.Context, task terminalTask) error {
	item := observation{ID: "platform-" + mac(b.config.IDKey, "task", b.config.Source, b.config.Tenant, task.id)}
	switch task.state {
	case "COMPLETED":
		item.Category, item.Succeeded = "success", true
	case "FAILED":
		item.Category = "execution"
	case "CANCELLED":
		item.Category = "cancelled"
	default:
		return errors.New("task is not terminal")
	}
	body, err := json.Marshal(item)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if b.config.Token != "" {
		request.Header.Set("Authorization", "Bearer "+b.config.Token)
	}
	response, err := b.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Evolver returned HTTP %d", response.StatusCode)
	}
	const maxReceipt = 4096
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxReceipt+1))
	if err != nil {
		return err
	}
	var receipt struct{ ID string }
	if len(payload) > maxReceipt || json.Unmarshal(payload, &receipt) != nil || receipt.ID != item.ID {
		return errors.New("Evolver acknowledgement did not match the trace")
	}
	return nil
}

// Poll reads at most one batch. An acknowledgement per task, rather than a
// timestamp watermark, also handles older tasks that enter a terminal state late.
func (b *Bridge) Poll(ctx context.Context) (int, error) {
	tasks, err := b.pending(ctx)
	if err != nil {
		return 0, err
	}
	for i, task := range tasks {
		if err := b.send(ctx, task); err != nil {
			return i, err
		}
		if _, err := b.conn.ExecContext(ctx, "INSERT OR IGNORE INTO main.delivered_tasks VALUES(?)", task.id); err != nil {
			return i, fmt.Errorf("checkpoint accepted observation: %w", err)
		}
	}
	return len(tasks), nil
}
