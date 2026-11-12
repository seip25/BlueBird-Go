package migrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Seed runs the seeds (SQL files in SeedsDir and RegisterSeed functions)
// that did not run yet. With force every seed runs again.
func (m *Migrator) Seed(ctx context.Context, force bool, only ...string) ([]string, error) {
	type seed struct {
		name string
		sql  string
		fn   Func
	}
	var seeds []seed
	if m.FS != nil {
		entries, err := fs.ReadDir(m.FS, m.SeedsDir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
				continue
			}
			data, err := fs.ReadFile(m.FS, path.Join(m.SeedsDir, e.Name()))
			if err != nil {
				return nil, err
			}
			up, _ := ParseSQL(string(data))
			seeds = append(seeds, seed{name: strings.TrimSuffix(e.Name(), ".sql"), sql: up})
		}
	}
	regMu.Lock()
	for name, fn := range goSeeds {
		seeds = append(seeds, seed{name: name, fn: fn})
	}
	regMu.Unlock()
	sort.Slice(seeds, func(i, j int) bool { return seeds[i].name < seeds[j].name })

	if err := m.ensure(ctx, m.SeedsTable); err != nil {
		return nil, err
	}
	rows, err := m.DB.Query(ctx, "SELECT name FROM "+m.DB.Quote(m.SeedsTable))
	if err != nil {
		return nil, err
	}
	done := map[string]bool{}
	for _, r := range rows {
		done[fmt.Sprint(r["name"])] = true
	}
	filter := map[string]bool{}
	for _, o := range only {
		filter[o] = true
	}
	var ran []string
	for _, s := range seeds {
		if len(filter) > 0 && !filter[s.name] && !filter[strings.SplitN(s.name, "_", 2)[len(strings.SplitN(s.name, "_", 2))-1]] {
			continue
		}
		if done[s.name] && !force {
			continue
		}
		err := m.DB.Tx(ctx, func(ctx context.Context) error {
			if s.fn != nil {
				if err := s.fn(ctx); err != nil {
					return err
				}
			} else if err := m.execSQL(ctx, s.sql); err != nil {
				return err
			}
			if done[s.name] {
				_, err := m.DB.Exec(ctx, "UPDATE "+m.DB.Quote(m.SeedsTable)+" SET applied_at = ? WHERE name = ?", time.Now().UTC().Format(time.RFC3339), s.name)
				return err
			}
			_, err := m.DB.Exec(ctx, "INSERT INTO "+m.DB.Quote(m.SeedsTable)+" (name, batch, applied_at) VALUES (?, 1, ?)", s.name, time.Now().UTC().Format(time.RFC3339))
			return err
		})
		if err != nil {
			return ran, fmt.Errorf("seed %s: %w", s.name, err)
		}
		m.logf("  ✓ %s", s.name)
		ran = append(ran, s.name)
	}
	return ran, nil
}

// WriteSeed creates database/seeds/<timestamp>_<name>.sql.
func WriteSeed(dir, name string) (string, error) {
	slug := strings.Trim(nameRe.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if slug == "" {
		slug = "seed"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	file := filepath.Join(dir, time.Now().Format("20060102150405")+"_"+slug+".sql")
	content := "-- Seed: " + slug + "\n-- Se ejecuta una sola vez (usa `seed --force` para repetir).\n\n-- INSERT INTO users (name, email, password, role, created_at, updated_at)\n-- VALUES ('Admin', 'admin@example.com', '<hash>', 'admin', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP);\n"
	return file, os.WriteFile(file, []byte(content), 0o644)
}
