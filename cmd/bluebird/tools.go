package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/seip25/bluebird-go/config"
)

// isInteractiveTerminal reports whether stdin is connected to an interactive terminal.
func isInteractiveTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// ─── bluebird doctor ─────────────────────────────────────────────────────────

type doctorCheck struct {
	Name    string
	OK      bool
	Warning bool
	Detail  string
}

func runDoctorChecks(dir string) []doctorCheck {
	var checks []doctorCheck

	// 1. Go version
	checks = append(checks, doctorCheck{
		Name:   "Go runtime",
		OK:     true,
		Detail: runtime.Version(),
	})

	// 2. go.mod
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		checks = append(checks, doctorCheck{Name: "go.mod", OK: true, Detail: "found"})
	} else {
		checks = append(checks, doctorCheck{Name: "go.mod", OK: false, Detail: "not found in current directory"})
	}

	// 3. .env and APP_KEY
	envPath := filepath.Join(dir, ".env")
	if raw, err := os.ReadFile(envPath); err == nil {
		kv, _ := config.Parse(string(raw), nil)
		key := strings.TrimPrefix(strings.TrimSpace(kv["APP_KEY"]), "base64:")
		if len(key) >= 32 {
			checks = append(checks, doctorCheck{Name: ".env / APP_KEY", OK: true, Detail: fmt.Sprintf("present (%d chars)", len(key))})
		} else {
			checks = append(checks, doctorCheck{Name: ".env / APP_KEY", OK: false, Detail: "APP_KEY missing or < 32 chars (run: bluebird key:generate --write)"})
		}
	} else {
		checks = append(checks, doctorCheck{Name: ".env", OK: false, Warning: true, Detail: ".env not found (copy from .env.example)"})
	}

	// 4. database/ writable
	dbDir := filepath.Join(dir, "database")
	if st, err := os.Stat(dbDir); err == nil && st.IsDir() {
		probe := filepath.Join(dbDir, ".bb-doctor-probe")
		if err := os.WriteFile(probe, []byte("ok"), 0o600); err == nil {
			_ = os.Remove(probe)
			checks = append(checks, doctorCheck{Name: "database/ permissions", OK: true, Detail: "writable"})
		} else {
			checks = append(checks, doctorCheck{Name: "database/ permissions", OK: false, Detail: err.Error()})
		}
	} else {
		checks = append(checks, doctorCheck{Name: "database/ directory", OK: true, Warning: true, Detail: "not created yet"})
	}

	// 5. Default port availability
	port := config.Get("PORT", config.Get("APP_PORT", "8000"))
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err == nil {
		_ = ln.Close()
		checks = append(checks, doctorCheck{Name: "Port " + port, OK: true, Detail: "available"})
	} else {
		checks = append(checks, doctorCheck{Name: "Port " + port, OK: true, Warning: true, Detail: "already in use (app may be running)"})
	}

	// 6. React / Node toolchain if React is initialized
	if _, err := os.Stat(filepath.Join(dir, "package.json")); err == nil {
		if nodePath, err := exec.LookPath("node"); err == nil {
			out, _ := exec.Command(nodePath, "-v").Output()
			checks = append(checks, doctorCheck{Name: "Node.js (React)", OK: true, Detail: strings.TrimSpace(string(out))})
		} else {
			checks = append(checks, doctorCheck{Name: "Node.js (React)", OK: false, Detail: "package.json found but `node` is not in PATH"})
		}
	}

	// 7. SSH client check for deploys
	if _, err := exec.LookPath("ssh"); err == nil {
		checks = append(checks, doctorCheck{Name: "OpenSSH client", OK: true, Detail: "available for `bluebird deploy`"})
	} else {
		checks = append(checks, doctorCheck{Name: "OpenSSH client", OK: true, Warning: true, Detail: "not found in PATH (needed for SSH deploys)"})
	}

	return checks
}

func cmdDoctor(args []string) error {
	fmt.Println("BlueBird Doctor — Project & Environment Diagnostics")
	fmt.Println()
	checks := runDoctorChecks(".")
	failed := 0
	for _, c := range checks {
		icon := "✓"
		if !c.OK {
			icon = "✗"
			failed++
		} else if c.Warning {
			icon = "!"
		}
		fmt.Printf("  %s %-24s %s\n", icon, c.Name, c.Detail)
	}
	fmt.Println()
	if failed > 0 {
		return fmt.Errorf("%d check(s) failed", failed)
	}
	fmt.Println("✓ All checks passed.")
	return nil
}

// ─── bluebird i18n:check ─────────────────────────────────────────────────────

type i18nReport struct {
	Languages     []string
	MissingByLang map[string][]string
	UndefinedRefs []string
}

var (
	tCallGoRE   = regexp.MustCompile(`\.T\(\s*"([a-zA-Z0-9_.\-]+)"`)
	tCallHTMLRE = regexp.MustCompile(`(?:\$?\.T|(?:\{\{-?\s*|\(\s*)t)\s+"([a-zA-Z0-9_.\-]+)"`)
)

func checkI18n(dir string) (*i18nReport, error) {
	langDir := filepath.Join(dir, "resources", "lang")
	entries, err := os.ReadDir(langDir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", langDir, err)
	}

	dicts := map[string]map[string]string{}
	allKeys := map[string]bool{}
	var langs []string

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		lang := strings.TrimSuffix(e.Name(), ".json")
		raw, err := os.ReadFile(filepath.Join(langDir, e.Name()))
		if err != nil {
			return nil, err
		}
		var parsed map[string]any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("invalid JSON in %s: %w", e.Name(), err)
		}
		flat := map[string]string{}
		flattenJSON("", parsed, flat)
		dicts[lang] = flat
		langs = append(langs, lang)
		for k := range flat {
			allKeys[k] = true
		}
	}
	sort.Strings(langs)

	rep := &i18nReport{
		Languages:     langs,
		MissingByLang: map[string][]string{},
	}

	for _, lang := range langs {
		var missing []string
		for k := range allKeys {
			if _, ok := dicts[lang][k]; !ok {
				missing = append(missing, k)
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 {
			rep.MissingByLang[lang] = missing
		}
	}

	// Scan templates and Go handlers for referenced keys missing from all lang files.
	referenced := map[string]bool{}
	scanDirs := []string{filepath.Join(dir, "resources", "views"), filepath.Join(dir, "app")}
	for _, sd := range scanDirs {
		_ = filepath.WalkDir(sd, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			ext := filepath.Ext(p)
			if ext != ".html" && ext != ".go" {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			if ext == ".go" {
				for _, m := range tCallGoRE.FindAllSubmatch(b, -1) {
					referenced[string(m[1])] = true
				}
			} else {
				for _, m := range tCallHTMLRE.FindAllSubmatch(b, -1) {
					referenced[string(m[1])] = true
				}
			}
			return nil
		})
	}
	for k := range referenced {
		if strings.HasPrefix(k, "bluebird.") {
			continue
		}
		if !allKeys[k] {
			rep.UndefinedRefs = append(rep.UndefinedRefs, k)
		}
	}
	sort.Strings(rep.UndefinedRefs)
	return rep, nil
}

func flattenJSON(prefix string, m map[string]any, dst map[string]string) {
	for k, v := range m {
		full := k
		if prefix != "" {
			full = prefix + "." + k
		}
		if sub, ok := v.(map[string]any); ok {
			flattenJSON(full, sub, dst)
		} else {
			dst[full] = fmt.Sprint(v)
		}
	}
}

func cmdI18nCheck(args []string) error {
	rep, err := checkI18n(".")
	if err != nil {
		return err
	}
	fmt.Printf("Checked languages: %s\n", strings.Join(rep.Languages, ", "))
	issues := 0
	for _, lang := range rep.Languages {
		if miss := rep.MissingByLang[lang]; len(miss) > 0 {
			issues += len(miss)
			fmt.Printf("\n✗ %s.json is missing %d key(s):\n", lang, len(miss))
			for _, k := range miss {
				fmt.Println("  -", k)
			}
		}
	}
	if len(rep.UndefinedRefs) > 0 {
		issues += len(rep.UndefinedRefs)
		fmt.Printf("\n✗ Referenced in code/templates but missing from all lang files (%d):\n", len(rep.UndefinedRefs))
		for _, k := range rep.UndefinedRefs {
			fmt.Println("  -", k)
		}
	}
	if issues > 0 {
		return fmt.Errorf("found %d i18n issue(s)", issues)
	}
	fmt.Println("✓ All translation keys are in sync.")
	return nil
}

// ─── bluebird bench ──────────────────────────────────────────────────────────

type benchResult struct {
	Total      int
	Errors     int
	Duration   time.Duration
	ReqPerSec  float64
	Min, Avg   time.Duration
	P50, P95   time.Duration
	P99, Max   time.Duration
	StatusCode map[int]int
}

func runBench(targetURL string, total, concurrency int, client *http.Client) (*benchResult, error) {
	if total <= 0 {
		total = 200
	}
	if concurrency <= 0 {
		concurrency = 10
	}
	if concurrency > total {
		concurrency = total
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	jobsCh := make(chan struct{}, total)
	for i := 0; i < total; i++ {
		jobsCh <- struct{}{}
	}
	close(jobsCh)

	var (
		mu        sync.Mutex
		latencies = make([]time.Duration, 0, total)
		statuses  = map[int]int{}
		errCount  int
	)

	startAll := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range jobsCh {
				t0 := time.Now()
				resp, err := client.Get(targetURL)
				if err == nil { // reading the body is part of the request
					_, err = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
				d := time.Since(t0)
				mu.Lock()
				if err != nil {
					errCount++
				} else {
					statuses[resp.StatusCode]++
					latencies = append(latencies, d)
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(startAll)

	res := &benchResult{
		Total:      total,
		Errors:     errCount,
		Duration:   elapsed,
		ReqPerSec:  float64(total) / elapsed.Seconds(),
		StatusCode: statuses,
	}
	if len(latencies) > 0 {
		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
		var sum time.Duration
		for _, l := range latencies {
			sum += l
		}
		res.Min = latencies[0]
		res.Max = latencies[len(latencies)-1]
		res.Avg = sum / time.Duration(len(latencies))
		res.P50 = percentile(latencies, 50)
		res.P95 = percentile(latencies, 95)
		res.P99 = percentile(latencies, 99)
	}
	return res, nil
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int((p / 100.0) * float64(len(sorted)-1))
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func cmdBench(args []string) error {
	fset := flag.NewFlagSet("bench", flag.ContinueOnError)
	n := fset.Int("n", 200, "total number of requests")
	c := fset.Int("c", 10, "concurrent workers")
	var target string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		target, args = args[0], args[1:]
	}
	if err := fset.Parse(args); err != nil {
		return err
	}
	if target == "" && fset.NArg() > 0 {
		target = fset.Arg(0)
	}
	if target == "" {
		port := config.Get("PORT", config.Get("APP_PORT", "8000"))
		target = "http://127.0.0.1:" + port + "/"
	}
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		return errors.New("bench URL must start with http:// or https://")
	}
	fmt.Printf("Benchmarking %s (%d requests, concurrency %d)…\n", target, *n, *c)
	res, err := runBench(target, *n, *c, nil)
	if err != nil {
		return err
	}
	fmt.Printf(`
  Requests/sec:  %.1f req/s
  Total time:    %s
  Errors:        %d
  Latency min:   %s
  Latency avg:   %s
  Latency p50:   %s
  Latency p95:   %s
  Latency p99:   %s
  Latency max:   %s
`, res.ReqPerSec, res.Duration.Round(time.Millisecond), res.Errors,
		res.Min.Round(time.Microsecond), res.Avg.Round(time.Microsecond),
		res.P50.Round(time.Microsecond), res.P95.Round(time.Microsecond),
		res.P99.Round(time.Microsecond), res.Max.Round(time.Microsecond))
	fmt.Print("  Status codes: ")
	for code, cnt := range res.StatusCode {
		fmt.Printf("[%d]=%d ", code, cnt)
	}
	fmt.Println()
	return nil
}

// ─── bluebird desktop:clean ──────────────────────────────────────────────────

func cmdDesktopClean(args []string) error {
	targets := []string{
		filepath.Join(".bluebird", "build"),
		filepath.Join(".bluebird", "tmp"),
	}
	removed := 0
	for _, t := range targets {
		if _, err := os.Stat(t); err == nil {
			if err := os.RemoveAll(t); err != nil {
				return err
			}
			fmt.Println("  - removed", t)
			removed++
		}
	}
	if removed == 0 {
		fmt.Println("Nothing to clean (.bluebird/build and .bluebird/tmp are already clean).")
	} else {
		fmt.Println("✓ Desktop build cache cleaned.")
	}
	return nil
}
