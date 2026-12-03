// Package searchdata generates the dataset the search is measured on
// (issue #121): files and folders in five spaces (two personal, two shared,
// one mounted), folders up to a given depth, access entries that close and
// hide folders, and queries taken from the names it made. The same seed
// gives the same dataset.
package searchdata

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"strings"
	"unicode/utf8"
)

// Config sizes the dataset. Default is the one of the issue.
type Config struct {
	Nodes      int // files and folders, all spaces together
	MaxDepth   int // folders inside folders, at most
	ACLEntries int // access entries on folders and space roots
	Queries    int // of each kind: 3 characters or more, and 2 characters
	Seed       uint64
}

// Default: 100,000 nodes, depth up to 8, 200 access entries, 50 queries.
var Default = Config{Nodes: 100_000, MaxDepth: 8, ACLEntries: 200, Queries: 50, Seed: 121}

// Spaces are the existing rows the dataset fills: the two personal spaces,
// the two shared ones, the mounted one, and the users and groups the access
// entries name.
type Spaces struct {
	Personal [2]int64
	Shared   [2]int64
	Mounted  int64
	Users    []int64
	Groups   []int64
}

// Dataset is what Generate made.
type Dataset struct {
	Nodes, Folders, Entries, Hidden int
	// Long are queries of 3 characters or more, Short of 2 characters,
	// each a piece of a name of the dataset.
	Long, Short []string
}

var (
	words = []string{"Rapport", "Facture", "École", "photo", "Vacances", "budget", "Réunion", "projet",
		"contrat", "notes", "Présentation", "devis", "planning", "Été", "archive", "compte-rendu",
		"invoice", "report", "draft", "final", "Noël", "maison", "voiture", "santé", "impôts", "banque",
		"recette", "musique", "film", "scan", "copie", "CV", "lettre", "données", "export", "backup"}
	exts    = []string{".pdf", ".jpg", ".png", ".docx", ".xlsx", ".txt", ".md", ".mp4", ".mp3", ".zip", ".odt", ""}
	levels  = []string{"none", "read", "read", "write", "drop"}
	folders = []string{"Documents", "Photos", "Projets", "Archives", "Clients", "Équipe", "Musique", "Vidéos", "Factures", "Divers"}
)

type node struct {
	id, parent, name, rel string
	space                 int64
	depth                 int
	isDir                 bool
}

// Generate inserts the dataset into db, in one transaction.
func Generate(ctx context.Context, db *sql.DB, cfg Config, sp Spaces) (Dataset, error) {
	r := rand.New(rand.NewPCG(cfg.Seed, 2026)) //nolint:gosec // G404: a fixed seed, for the same dataset each run
	all := []int64{sp.Personal[0], sp.Personal[1], sp.Shared[0], sp.Shared[1], sp.Mounted}
	var ds Dataset
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ds, err
	}
	defer func() { _ = tx.Rollback() }()
	ins, err := tx.PrepareContext(ctx, `INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, rel_path, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return ds, err
	}
	dirs := map[int64][]node{}
	taken := map[string]bool{}
	var made []node
	for i := range cfg.Nodes {
		spaceID := all[r.IntN(len(all))]
		var parent node
		if pool := dirs[spaceID]; len(pool) > 0 && r.IntN(8) > 0 {
			parent = pool[r.IntN(len(pool))]
		}
		depth := parent.depth + 1
		isDir := depth < cfg.MaxDepth && r.IntN(10) == 0
		n := node{id: fmt.Sprintf("sd%06d", i), parent: parent.id, space: spaceID, depth: depth, isDir: isDir}
		if isDir {
			n.name = folders[r.IntN(len(folders))] + " " + words[r.IntN(len(words))]
		} else {
			n.name = fmt.Sprintf("%s %s %d%s", words[r.IntN(len(words))], words[r.IntN(len(words))], r.IntN(3000), exts[r.IntN(len(exts))])
		}
		if spaceID == sp.Mounted && r.IntN(20) == 0 {
			n.name = "." + n.name
		}
		for key := fmt.Sprint(spaceID, "/", n.parent, "/", n.name); taken[key]; key = fmt.Sprint(spaceID, "/", n.parent, "/", n.name) {
			n.name += "~"
		}
		taken[fmt.Sprint(spaceID, "/", n.parent, "/", n.name)] = true
		var parentID, rel any
		if n.parent != "" {
			parentID = n.parent
		}
		if spaceID == sp.Mounted {
			n.rel = n.name
			if parent.id != "" {
				n.rel = parent.rel + "/" + n.name
			}
			rel = n.rel
		}
		at := int64(1_700_000_000 + r.IntN(50_000_000))
		size := 0
		if !isDir {
			size = r.IntN(5_000_000)
		}
		if _, err := ins.ExecContext(ctx, n.id, spaceID, parentID, n.name, isDir, size, rel, at, at); err != nil {
			return ds, fmt.Errorf("insert %s: %w", n.id, err)
		}
		if isDir {
			dirs[spaceID] = append(dirs[spaceID], n)
			ds.Folders++
		}
		made = append(made, n)
	}
	ds.Nodes = len(made)

	// Access entries: on the roots of the shared and mounted spaces, then
	// on folders of those spaces, now and then cutting inheritance and
	// hiding the folder from who has no access.
	principals := make([][2]any, 0, len(sp.Users)+len(sp.Groups))
	for _, u := range sp.Users {
		principals = append(principals, [2]any{"user", u})
	}
	for _, g := range sp.Groups {
		principals = append(principals, [2]any{"group", g})
	}
	used := map[string]bool{}
	team := []int64{sp.Shared[0], sp.Shared[1], sp.Mounted}
	for tries := 0; ds.Entries < cfg.ACLEntries && tries < cfg.ACLEntries*20; tries++ {
		spaceID := team[r.IntN(len(team))]
		var target any
		if ds.Entries >= 2*len(team) && len(dirs[spaceID]) > 0 {
			d := dirs[spaceID][r.IntN(len(dirs[spaceID]))]
			target = d.id
			if r.IntN(4) == 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = ? AND hidden_without_access = 0`, d.id); err != nil {
					return ds, err
				}
				ds.Hidden++
			}
		}
		pr := principals[r.IntN(len(principals))]
		level := levels[r.IntN(len(levels))]
		if target == nil {
			level = "read" // every team space is open to somebody at its root
		}
		key := fmt.Sprint(spaceID, target, pr)
		if used[key] {
			continue
		}
		used[key] = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, ?, ?, ?, ?)`,
			spaceID, target, pr[0], pr[1], level); err != nil {
			return ds, fmt.Errorf("access entry: %w", err)
		}
		ds.Entries++
	}
	if err := tx.Commit(); err != nil {
		return ds, err
	}

	// Queries: pieces of names of the dataset.
	for len(ds.Long) < cfg.Queries || len(ds.Short) < cfg.Queries {
		name := []rune(strings.TrimPrefix(made[r.IntN(len(made))].name, "."))
		if len(name) < 4 {
			continue
		}
		start := r.IntN(len(name) - 3)
		if len(ds.Long) < cfg.Queries {
			end := min(len(name), start+3+r.IntN(8))
			if q := strings.TrimSpace(string(name[start:end])); utf8.RuneCountInString(q) >= 3 {
				ds.Long = append(ds.Long, q)
			}
		}
		if len(ds.Short) < cfg.Queries {
			if q := string(name[start : start+2]); strings.TrimSpace(q) == q {
				ds.Short = append(ds.Short, q)
			}
		}
	}
	return ds, nil
}
