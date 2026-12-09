package indexer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/2945979144/PersonalAgent/internal/sandbox"
	"github.com/2945979144/PersonalAgent/internal/storage"
)

var (
	mdLinkRe   = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)
	wikiLinkRe = regexp.MustCompile(`\[\[([^\]|#]+)(?:#[^\]|]+)?(?:\|[^\]]+)?\]\]`)
)

type ParsedMarkdown struct {
	Title       string         `json:"title"`
	Tags        []string       `json:"tags"`
	Frontmatter map[string]any `json:"frontmatter"`
	Headings    []string       `json:"headings"`
	Links       []string       `json:"links"` // normalized workspace-relative paths or wikilink stems
	Body        string         `json:"-"`
}

// ParseMarkdown extracts YAML frontmatter, headings (ignoring fenced code blocks),
// and internal markdown/wikilink references.
func ParseMarkdown(relPath, content string) ParsedMarkdown {
	res := ParsedMarkdown{
		Frontmatter: map[string]any{},
		Tags:        []string{},
		Headings:    []string{},
		Links:       []string{},
	}

	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	body := normalized

	// Parse YAML frontmatter if document starts with ---
	if strings.HasPrefix(normalized, "---\n") {
		rest := normalized[4:]
		if idx := strings.Index(rest, "\n---\n"); idx >= 0 {
			fmRaw := rest[:idx]
			body = rest[idx+5:]
			var fm map[string]any
			if err := yaml.Unmarshal([]byte(fmRaw), &fm); err == nil && fm != nil {
				res.Frontmatter = fm
			}
		} else if strings.HasSuffix(rest, "\n---") {
			fmRaw := strings.TrimSuffix(rest, "\n---")
			body = ""
			var fm map[string]any
			if err := yaml.Unmarshal([]byte(fmRaw), &fm); err == nil && fm != nil {
				res.Frontmatter = fm
			}
		}
	}

	res.Body = body

	// Extract title and tags from frontmatter
	if t, ok := res.Frontmatter["title"].(string); ok && strings.TrimSpace(t) != "" {
		res.Title = strings.TrimSpace(t)
	}
	res.Tags = extractTags(res.Frontmatter["tags"])

	// Walk lines for headings and internal links while skipping fenced code blocks
	inFence := false
	linkSeen := map[string]struct{}{}
	docDir := path.Dir(relPath)
	if docDir == "." {
		docDir = ""
	}

	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}

		// Headings H1-H4
		if strings.HasPrefix(trimmed, "#") {
			hashes := 0
			for hashes < len(trimmed) && trimmed[hashes] == '#' {
				hashes++
			}
			if hashes >= 1 && hashes <= 4 && hashes < len(trimmed) && trimmed[hashes] == ' ' {
				headingText := strings.TrimSpace(trimmed[hashes+1:])
				if headingText != "" {
					res.Headings = append(res.Headings, trimmed)
					if hashes == 1 && res.Title == "" {
						res.Title = headingText
					}
				}
			}
		}

		// Standard markdown links: [label](target)
		for _, m := range mdLinkRe.FindAllStringSubmatch(line, -1) {
			target := strings.TrimSpace(m[1])
			if target == "" || strings.HasPrefix(target, "#") || isExternalURL(target) {
				continue
			}
			// Strip anchor fragment and optional title
			if sp := strings.IndexByte(target, ' '); sp >= 0 {
				target = target[:sp]
			}
			if hash := strings.IndexByte(target, '#'); hash >= 0 {
				target = target[:hash]
			}
			target = strings.Trim(target, "<>")
			if target == "" {
				continue
			}
			resolved := path.Clean(path.Join(docDir, target))
			if !strings.HasPrefix(resolved, "..") {
				if _, ok := linkSeen[resolved]; !ok {
					linkSeen[resolved] = struct{}{}
					res.Links = append(res.Links, resolved)
				}
			}
		}

		// WikiLinks: [[note]] or [[folder/note|alias]]
		for _, m := range wikiLinkRe.FindAllStringSubmatch(line, -1) {
			target := strings.TrimSpace(m[1])
			if target == "" {
				continue
			}
			key := "wikilink:" + target
			if _, ok := linkSeen[key]; !ok {
				linkSeen[key] = struct{}{}
				res.Links = append(res.Links, key)
			}
		}
	}

	if res.Title == "" {
		base := path.Base(relPath)
		res.Title = strings.TrimSuffix(base, path.Ext(base))
	}
	return res
}

func extractTags(raw any) []string {
	out := make([]string, 0)
	switch v := raw.(type) {
	case string:
		for _, p := range strings.Split(v, ",") {
			if t := strings.TrimSpace(p); t != "" {
				out = append(out, t)
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range v {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

func isExternalURL(s string) bool {
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "data:")
}

// Indexer synchronizes a local Markdown workspace with SQLite FTS5.
type Indexer struct {
	store *storage.Store
}

func New(store *storage.Store) *Indexer {
	return &Indexer{store: store}
}

type SyncStats struct {
	TotalFiles   int `json:"total_files"`
	IndexedFiles int `json:"indexed_files"`
	SkippedFiles int `json:"skipped_files"`
	RemovedFiles int `json:"removed_files"`
}

type fileEntry struct {
	relPath string
	absPath string
	mtime   int64
}

// SyncWorkspace incrementally scans all .md/.markdown files in rootPath using a bounded worker pool.
func (idx *Indexer) SyncWorkspace(ctx context.Context, workspaceID, rootPath string) (SyncStats, error) {
	jail, err := sandbox.NewPathJail(rootPath)
	if err != nil {
		return SyncStats{}, err
	}

	existingDocs, err := idx.store.ListMdDocuments(ctx, workspaceID)
	if err != nil {
		return SyncStats{}, fmt.Errorf("load existing index: %w", err)
	}
	existingMap := make(map[string]storage.MdDocument, len(existingDocs))
	for _, d := range existingDocs {
		existingMap[d.RelPath] = d
	}

	diskEntries := make([]fileEntry, 0)
	seenOnDisk := make(map[string]struct{})

	err = filepath.WalkDir(jail.Root(), func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name := d.Name()
		if d.IsDir() {
			if name != "." && (strings.HasPrefix(name, ".") || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".md" && ext != ".markdown" {
			return nil
		}
		rel, relErr := filepath.Rel(jail.Root(), p)
		if relErr != nil {
			return nil
		}
		rp, jailErr := jail.ResolveMarkdown(rel)
		if jailErr != nil {
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil {
			return nil
		}
		seenOnDisk[rp.RelPath] = struct{}{}
		diskEntries = append(diskEntries, fileEntry{
			relPath: rp.RelPath,
			absPath: rp.AbsPath,
			mtime:   info.ModTime().Unix(),
		})
		return nil
	})
	if err != nil {
		return SyncStats{}, fmt.Errorf("walk workspace: %w", err)
	}

	stats := SyncStats{TotalFiles: len(diskEntries)}
	toIndex := make([]fileEntry, 0)
	for _, fe := range diskEntries {
		if prev, ok := existingMap[fe.relPath]; ok && prev.MTimeUnix == fe.mtime {
			stats.SkippedFiles++
			continue
		}
		toIndex = append(toIndex, fe)
	}

	// Concurrent read + parse via bounded worker pool
	const workerCount = 4
	jobs := make(chan fileEntry, len(toIndex))
	results := make(chan storage.MdDocument, len(toIndex))
	var wg sync.WaitGroup

	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for fe := range jobs {
				if ctx.Err() != nil {
					return
				}
				raw, readErr := os.ReadFile(fe.absPath)
				if readErr != nil {
					continue
				}
				sum := sha256.Sum256(raw)
				parsed := ParseMarkdown(fe.relPath, string(raw))
				fmJSON, _ := json.Marshal(parsed.Frontmatter)
				hdJSON, _ := json.Marshal(parsed.Headings)
				lkJSON, _ := json.Marshal(parsed.Links)
				results <- storage.MdDocument{
					ID:              uuid.NewString(),
					WorkspaceID:     workspaceID,
					RelPath:         fe.relPath,
					Title:           parsed.Title,
					Tags:            strings.Join(parsed.Tags, ","),
					Body:            parsed.Body,
					ContentSHA256:   hex.EncodeToString(sum[:]),
					MTimeUnix:       fe.mtime,
					FrontmatterJSON: string(fmJSON),
					HeadingsJSON:    string(hdJSON),
					LinksJSON:       string(lkJSON),
				}
			}
		}()
	}

	for _, fe := range toIndex {
		jobs <- fe
	}
	close(jobs)

	go func() {
		wg.Wait()
		close(results)
	}()

	for doc := range results {
		if err := idx.store.UpsertMdDocument(ctx, doc); err != nil {
			return stats, fmt.Errorf("upsert index for %s: %w", doc.RelPath, err)
		}
		stats.IndexedFiles++
	}

	// Prune deleted files from index
	for relPath := range existingMap {
		if _, exists := seenOnDisk[relPath]; !exists {
			if err := idx.store.DeleteMdDocument(ctx, workspaceID, relPath); err == nil {
				stats.RemovedFiles++
			}
		}
	}

	return stats, nil
}

// FindBacklinks returns relative paths of all Markdown documents referencing targetRelPath.
func (idx *Indexer) FindBacklinks(ctx context.Context, workspaceID, targetRelPath string) ([]string, error) {
	docs, err := idx.store.ListMdDocuments(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	targetClean := path.Clean(strings.ReplaceAll(targetRelPath, `\`, "/"))
	targetNoExt := strings.TrimSuffix(targetClean, path.Ext(targetClean))
	targetBaseNoExt := path.Base(targetNoExt)

	refs := make([]string, 0)
	for _, doc := range docs {
		if doc.RelPath == targetClean {
			continue
		}
		var links []string
		if err := json.Unmarshal([]byte(doc.LinksJSON), &links); err != nil {
			continue
		}
		matched := false
		for _, lk := range links {
			if strings.HasPrefix(lk, "wikilink:") {
				wl := strings.TrimPrefix(lk, "wikilink:")
				wlNoExt := strings.TrimSuffix(wl, path.Ext(wl))
				if strings.EqualFold(wlNoExt, targetBaseNoExt) || strings.EqualFold(wlNoExt, targetNoExt) {
					matched = true
					break
				}
			} else if strings.EqualFold(path.Clean(lk), targetClean) {
				matched = true
				break
			}
		}
		if matched {
			refs = append(refs, doc.RelPath)
		}
	}
	return refs, nil
}
