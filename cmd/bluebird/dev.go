package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/seip25/bluebird-go/assets"
)

// ─── dev ─────────────────────────────────────────────────────────────────────

// cmdDev rebuilds and restarts the app when .go files, go.mod or .env change.
// Templates and public files are reloaded by the app itself (APP_DEBUG=true)
// and the browser refreshes automatically.
func cmdDev(args []string) error {
	if _, err := projectModule(); err != nil {
		return err
	}
	bin := filepath.Join(".bluebird", "tmp", "app")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	var proc *exec.Cmd
	build := func() bool {
		start := time.Now()
		cmd := exec.Command("go", "build", "-o", bin, ".")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Println("✗ build failed, waiting for changes…")
			return false
		}
		fmt.Printf("✓ built in %s\n", time.Since(start).Round(time.Millisecond))
		return true
	}
	stop := func() {
		if proc == nil || proc.Process == nil {
			return
		}
		if runtime.GOOS == "windows" {
			_ = proc.Process.Kill()
		} else {
			_ = proc.Process.Signal(os.Interrupt)
		}
		done := make(chan struct{})
		go func() { _ = proc.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = proc.Process.Kill()
			<-done
		}
		proc = nil
	}
	start := func() {
		proc = exec.Command(bin, append([]string{"serve"}, args...)...)
		proc.Env = append(os.Environ(), "APP_DEBUG=true")
		proc.Stdout, proc.Stderr, proc.Stdin = os.Stdout, os.Stderr, os.Stdin
		if err := proc.Start(); err != nil {
			fmt.Println("✗", err)
			proc = nil
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	if build() {
		start()
	}
	last := goSnapshot()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-sig:
			stop()
			return nil
		case <-ticker.C:
			cur := goSnapshot()
			if cur == last {
				continue
			}
			last = cur
			fmt.Println("↻ change detected, rebuilding…")
			if build() {
				stop()
				start()
			}
		}
	}
}

func goSnapshot() string {
	var b strings.Builder
	_ = filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			n := d.Name()
			if p != "." && (strings.HasPrefix(n, ".") || n == "node_modules" || n == "storage" || n == "dist" || n == "vendor" || n == "public" || n == "resources") {
				return filepath.SkipDir
			}
			return nil
		}
		n := d.Name()
		if strings.HasSuffix(n, ".go") || n == "go.mod" || n == "go.sum" || n == ".env" || strings.HasSuffix(p, string(filepath.Separator)+"migrations"+string(filepath.Separator)+n) {
			if info, err := d.Info(); err == nil {
				fmt.Fprintf(&b, "%s:%d;", p, info.ModTime().UnixNano())
			}
		}
		return nil
	})
	if info, err := os.Stat(".env"); err == nil {
		fmt.Fprintf(&b, ".env:%d", info.ModTime().UnixNano())
	}
	return b.String()
}

// ─── css ─────────────────────────────────────────────────────────────────────

const tailwindVersion = "v4.3.2"

func tailwindAsset() (string, error) {
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	if arch == "" {
		return "", fmt.Errorf("tailwind standalone is not available for %s", runtime.GOARCH)
	}
	switch runtime.GOOS {
	case "linux":
		return "tailwindcss-linux-" + arch, nil
	case "darwin":
		return "tailwindcss-macos-" + arch, nil
	case "windows":
		return "tailwindcss-windows-" + arch + ".exe", nil
	}
	return "", fmt.Errorf("tailwind standalone is not available for %s", runtime.GOOS)
}

// tailwindBinary downloads (once) the Tailwind standalone CLI to the user cache.
func tailwindBinary() (string, error) {
	if p := os.Getenv("TAILWIND_BIN"); p != "" {
		return p, nil
	}
	version := os.Getenv("TAILWIND_VERSION")
	if version == "" {
		version = tailwindVersion
	}
	asset, err := tailwindAsset()
	if err != nil {
		return "", err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = os.TempDir()
	}
	dir := filepath.Join(cache, "bluebird", "tailwind-"+version)
	bin := filepath.Join(dir, asset)
	if st, err := os.Stat(bin); err == nil && st.Size() > 0 {
		return bin, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	base := "https://github.com/tailwindlabs/tailwindcss/releases/download/" + version + "/"
	fmt.Println("Downloading", base+asset)
	return bin, downloadVerified(base, asset, bin)
}

// downloadVerified downloads base+asset to dst checking it against the
// sha256sums.txt of the release, so a truncated or altered file is never run.
func downloadVerified(base, asset, dst string) error {
	client := &http.Client{Timeout: 10 * time.Minute}
	get := func(name string) (io.ReadCloser, error) {
		res, err := client.Get(base + name)
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return nil, fmt.Errorf("downloading %s: %s", name, res.Status)
		}
		return res.Body, nil
	}
	sums, err := get("sha256sums.txt")
	if err != nil {
		return err
	}
	list, err := io.ReadAll(io.LimitReader(sums, 1<<20))
	sums.Close()
	if err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(list), "\n") {
		if f := strings.Fields(line); len(f) == 2 && strings.TrimPrefix(strings.TrimPrefix(f[1], "*"), "./") == asset {
			want = strings.ToLower(f[0])
		}
	}
	if want == "" {
		return fmt.Errorf("no checksum for %s in the release", asset)
	}
	body, err := get(asset)
	if err != nil {
		return err
	}
	defer body.Close()
	f, err := os.CreateTemp(filepath.Dir(dst), asset+".*.part")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%s: wrong checksum (got %s, want %s)", asset, got, want)
	}
	if err := os.Chmod(f.Name(), 0o755); err != nil {
		return err
	}
	return os.Rename(f.Name(), dst)
}

// writeFrameworkSources copies the framework JS and views to .bluebird/framework
// so Tailwind sees the classes used by bluebird.js and the UI components.
func writeFrameworkSources() error {
	dir := filepath.Join(".bluebird", "framework")
	_ = os.RemoveAll(dir)
	return fs.WalkDir(assets.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, "tailwind.js") || strings.HasSuffix(p, ".go") {
			return err
		}
		data, err := fs.ReadFile(assets.FS, p)
		if err != nil {
			return err
		}
		out := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o644)
	})
}

func cmdCSS(args []string) error {
	mode := "build"
	if len(args) > 0 {
		mode = args[0]
	}
	if mode != "build" && mode != "watch" {
		return fmt.Errorf("usage: bluebird css build | css watch")
	}
	input := filepath.Join("resources", "css", "app.css")
	if _, err := os.Stat(input); err != nil {
		return fmt.Errorf("%s not found", input)
	}
	if err := writeFrameworkSources(); err != nil {
		return err
	}
	bin, err := tailwindBinary()
	if err != nil {
		return err
	}
	cmdArgs := []string{"-i", input, "-o", filepath.Join("public", "css", "app.css"), "--minify"}
	if mode == "watch" {
		cmdArgs = append(cmdArgs, "--watch")
	}
	return run(bin, cmdArgs...)
}

// ─── build ───────────────────────────────────────────────────────────────────

func cmdBuild(args []string) error {
	name := projectName()
	targets := []string{runtime.GOOS + "/" + runtime.GOARCH}
	out := "dist"
	desktopBuild, noCSS, installer := false, false, false
	version := "1.0.0"
	goos, goarch := "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--all":
			targets = []string{"linux/amd64", "linux/arm64", "windows/amd64", "darwin/arm64", "darwin/amd64"}
		case "--desktop":
			desktopBuild = true
		case "--installer":
			installer, desktopBuild = true, true // only desktop applications have one
		case "--version":
			i++
			version = argAt(args, i)
		case "--no-css":
			noCSS = true
		case "--os":
			i++
			goos = argAt(args, i)
		case "--arch":
			i++
			goarch = argAt(args, i)
		case "--out":
			i++
			out = argAt(args, i)
		default:
			return fmt.Errorf("unknown flag %s", args[i])
		}
	}
	if goos != "" || goarch != "" {
		if goos == "" {
			goos = runtime.GOOS
		}
		if goarch == "" {
			goarch = runtime.GOARCH
		}
		targets = []string{goos + "/" + goarch}
	}
	if !noCSS {
		if _, err := os.Stat(filepath.Join("resources", "css", "app.css")); err == nil {
			if err := cmdCSS([]string{"build"}); err != nil {
				fmt.Println("! css build skipped:", err)
			}
		}
	}
	if hasReactProject() {
		if _, err := os.Stat(filepath.Join("public", "build", "manifest.json")); err != nil {
			fmt.Println("! public/build has no React bundle: run `bluebird react:build` first")
		}
	}
	for _, t := range targets {
		osName, arch, _ := strings.Cut(t, "/")
		file := filepath.Join(out, fmt.Sprintf("%s-%s-%s", name, osName, arch))
		if desktopBuild {
			file = filepath.Join(out, fmt.Sprintf("%s-desktop-%s-%s", name, osName, arch))
		}
		if osName == "windows" {
			file += ".exe"
		}
		ldflags := "-s -w"
		if desktopBuild {
			ldflags += " -X github.com/seip25/bluebird-go.DefaultCommand=desktop"
			if osName == "windows" {
				ldflags += " -H windowsgui"
			}
		}
		cmd := exec.Command("go", "build", "-trimpath", "-ldflags", ldflags, "-o", file, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+osName, "GOARCH="+arch)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("build %s: %w", t, err)
		}
		if st, err := os.Stat(file); err == nil {
			fmt.Printf("✓ %s (%.1f MB)\n", file, float64(st.Size())/(1<<20))
		}
		if installer {
			res, err := buildDesktopInstaller(installerSpec{
				Name:    name,
				Version: version,
				GOOS:    osName,
				GOARCH:  arch,
				BinPath: file,
				OutDir:  out,
			})
			if err != nil {
				return fmt.Errorf("installer %s: %w", t, err)
			}
			if res.PackagePath != "" {
				fmt.Printf("✓ installer: %s\n", res.PackagePath)
			} else {
				fmt.Printf("✓ installer staged in %s (%s)\n", res.StagedPath, res.Note)
			}
		}
	}
	return nil
}

func argAt(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}
