// Railway start for Owlee: check the variables, run the migrations, create the
// owner from ADMIN_EMAIL and ADMIN_PASSWORD on a fresh database (so nobody can
// claim the instance from the setup URL), then run `owlee serve`.
// Anything that would stop Owlee shows a notice page on $PORT instead of a
// crash loop.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// owlee is the upstream binary; tests point it elsewhere.
var owlee = envOr("OWLEE_BINARY", "/owlee")

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// minMemory is the smallest cgroup limit Owlee starts under. Measured on
// Railway: about 50 MB at rest, at most 160 MB under load with parallel sign-ins.
const minMemory = 192 << 20

var (
	child   *exec.Cmd
	stopped = make(chan os.Signal, 1)
)

func logf(format string, args ...any) { fmt.Fprintf(os.Stderr, "railway: "+format+"\n", args...) }

func main() {
	signal.Notify(stopped, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		sig := <-stopped
		if child != nil && child.Process != nil {
			child.Process.Signal(sig)
			done := make(chan struct{})
			go func() { child.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(25 * time.Second):
			}
		}
		os.Exit(0)
	}()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		notice(port, "PORT must be a number, such as 8080.")
	}
	os.Setenv("OWLEE_PORT", port)
	os.Setenv("OWLEE_BIND", "0.0.0.0")

	for {
		problem, retry := start(port)
		if !retry {
			// A variable is wrong: changing it redeploys, so wait for that.
			notice(port, problem)
		}
		// The database or Owlee itself failed: show the notice for a minute,
		// then try again, so a database that comes back recovers alone.
		logf("%s", problem)
		noticeFor(port, problem, 60*time.Second)
	}
}

// start returns a problem to show and whether trying again can help. It does
// not return while Owlee runs.
func start(port string) (string, bool) {
	origin := strings.TrimRight(strings.TrimSpace(os.Getenv("OWLEE_PUBLIC_ORIGIN")), "/")
	if origin == "" || origin == "https://" || origin == "http://" {
		if domain := os.Getenv("RAILWAY_PUBLIC_DOMAIN"); domain != "" {
			origin = "https://" + domain
		}
	}
	parsed, err := url.Parse(origin)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" ||
		(parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" {
		return "OWLEE_PUBLIC_ORIGIN must be the address people open, such as https://owlee.example.com " +
			"(no path). Generate a domain in Settings > Networking, or set the variable, then redeploy.", false
	}
	os.Setenv("OWLEE_PUBLIC_ORIGIN", origin)

	key := strings.TrimSpace(os.Getenv("OWLEE_APP_KEY"))
	if raw, err := base64.StdEncoding.Strict().DecodeString(key); err != nil || len(raw) != 32 {
		return "OWLEE_APP_KEY must be base64 of 32 bytes (make one with `openssl rand -base64 32`). " +
			"If Owlee already saved secrets, restore the old key instead: a new one cannot read them.", false
	}
	dbURL := strings.TrimSpace(os.Getenv("OWLEE_DATABASE_URL"))
	if !strings.HasPrefix(dbURL, "postgres://") && !strings.HasPrefix(dbURL, "postgresql://") {
		return "OWLEE_DATABASE_URL must point at the template's Postgres service " +
			"(postgres://…). Restore it from the template, then redeploy.", false
	}
	if limit := memoryLimit(); limit > 0 && limit < minMemory {
		return fmt.Sprintf("This service has %d MB of memory; Owlee needs at least %d MB. "+
			"Raise the limit in Settings > Resources (the Free plan's 0.5 GB is enough), then redeploy.",
			limit>>20, minMemory>>20), false
	}

	// Postgres may still be starting on the first deploy.
	var out string
	for attempt := 1; ; attempt++ {
		var ok bool
		out, ok = run(owlee, "migrate")
		if ok {
			break
		}
		if strings.Contains(out, "is invalid") || strings.Contains(out, "must be") {
			return "Owlee refused a variable: " + lastLine(out) + " Fix it in Railway, then redeploy.", false
		}
		if attempt == 30 {
			return "Owlee could not prepare its database: " + lastLine(out) +
				" Check the Postgres service and OWLEE_DATABASE_URL in Railway.", true
		}
		time.Sleep(4 * time.Second)
	}

	token, complete, problem := setupToken()
	if problem != "" {
		return problem, true
	}
	email := strings.TrimSpace(os.Getenv("ADMIN_EMAIL"))
	password := os.Getenv("ADMIN_PASSWORD")
	if !complete {
		if !strings.Contains(email, "@") || strings.ContainsAny(email, " \t") {
			return "Set ADMIN_EMAIL to the owner's email address, then redeploy. " +
				"It is only used to create the owner on the first start.", false
		}
		if n := len([]rune(password)); n < 12 || n > 128 {
			return "ADMIN_PASSWORD needs 12 to 128 characters. Set it, then redeploy. " +
				"It is only used to create the owner on the first start.", false
		}
	}

	child = exec.Command(owlee, "serve")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		return "Owlee could not start: " + err.Error(), true
	}
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()

	if !complete {
		if problem := createOwner(port, origin, token, email, password, exited); problem != "" {
			child.Process.Signal(syscall.SIGTERM)
			select {
			case <-exited:
			case <-time.After(20 * time.Second):
				child.Process.Kill()
				<-exited
			}
			child = nil
			return problem, !strings.Contains(problem, "refused to create the owner")
		}
	}
	err = <-exited
	child = nil
	return fmt.Sprintf("Owlee stopped (%v). It will be started again in a minute; the deploy logs say why.", err), true
}

// setupToken makes a fresh one-time setup token, never printed, or reports
// that the owner already exists.
func setupToken() (string, bool, string) {
	cmd := exec.Command(owlee, "setup-token", "rotate")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		if strings.Contains(stderr.String()+stdout.String(), "already complete") {
			return "", true, ""
		}
		return "", false, "Owlee could not open its database for setup: " + lastLine(stderr.String()) +
			" Check the deploy logs, then redeploy."
	}
	// Owlee logs to stdout too; the URL is the line with the token.
	var line string
	for _, l := range strings.Split(stdout.String(), "\n") {
		if strings.Contains(l, "/setup?token=") {
			line = strings.TrimSpace(l)
		}
	}
	setup, err := url.Parse(line)
	if err != nil || setup.Query().Get("token") == "" {
		return "", false, "Owlee printed no setup token. Check the deploy logs, then redeploy."
	}
	return setup.Query().Get("token"), false, ""
}

func createOwner(port, origin, token, email, password string, exited chan error) string {
	base := "http://127.0.0.1:" + port
	client := &http.Client{Timeout: 30 * time.Second}
	for deadline := time.Now().Add(3 * time.Minute); ; {
		select {
		case err := <-exited:
			exited <- err
			return fmt.Sprintf("Owlee stopped during its first start (%v). Check the deploy logs.", err)
		default:
		}
		if res, err := client.Get(base + "/api/health/ready"); err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			return "Owlee did not become ready within 3 minutes. Check the deploy logs."
		}
		time.Sleep(500 * time.Millisecond)
	}
	name := strings.TrimSpace(os.Getenv("ADMIN_NAME"))
	if name == "" {
		name = "Owner"
	}
	body, _ := json.Marshal(map[string]any{"token": token, "email": email, "password": password, "display_name": name})
	req, _ := http.NewRequest("POST", base+"/api/setup/complete", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	res, err := client.Do(req)
	if err != nil {
		return "Owner setup failed: " + err.Error()
	}
	defer res.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if res.StatusCode/100 != 2 {
		return fmt.Sprintf("Owlee refused to create the owner (%d): %s Fix ADMIN_EMAIL or ADMIN_PASSWORD "+
			"(12 or more characters, not a common password), then redeploy.", res.StatusCode, problemText(answer))
	}
	logf("created the owner %s; sign in at %s", email, origin)
	return ""
}

func problemText(body []byte) string {
	var p struct {
		Detail string            `json:"detail"`
		Fields map[string]string `json:"fields"`
	}
	if json.Unmarshal(body, &p) != nil {
		return strings.TrimSpace(string(body))
	}
	parts := []string{}
	for field, message := range p.Fields {
		parts = append(parts, field+": "+message+".")
	}
	if len(parts) == 0 {
		parts = append(parts, p.Detail)
	}
	return strings.Join(parts, " ")
}

func run(name string, args ...string) (string, bool) {
	cmd := exec.Command(name, args...)
	var out bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stdout, &out)
	cmd.Stderr = io.MultiWriter(os.Stderr, &out)
	err := cmd.Run()
	return out.String(), err == nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if len(line) > 300 {
		line = line[:300]
	}
	return line
}

func memoryLimit() int64 {
	raw, err := os.ReadFile("/sys/fs/cgroup/memory.max")
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func page(problem string) http.Handler {
	body := `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width">` +
		`<title>Owlee setup</title><main style="font:18px/1.5 system-ui;margin:10vh auto;max-width:36em;padding:0 1em">` +
		`<h1>Owlee needs attention</h1><p>` + html.EscapeString(problem) + `</p>` +
		`<p>Open the service's Variables and deploy logs in Railway.</p></main>`
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Connection", "close")
		io.WriteString(w, body)
	})
}

// notice serves the page for good.
func notice(port, problem string) {
	logf("%s", problem)
	http.ListenAndServe(":"+port, page(problem))
	select {}
}

// noticeFor serves the page for a while, then frees the port.
func noticeFor(port, problem string, d time.Duration) {
	ln, err := net.Listen("tcp", ":"+port)
	if err != nil {
		time.Sleep(d)
		return
	}
	srv := &http.Server{Handler: page(problem)}
	go srv.Serve(ln)
	time.Sleep(d)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
}
