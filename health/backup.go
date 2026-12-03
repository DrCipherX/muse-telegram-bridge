package health

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// BackupTestInterval is the monthly cadence for the automatic
// dry-run restore test: a test runs when the last one is older
// than this (the runner checks hourly, so the run lands within
// an hour of the month boundary).
const BackupTestInterval = 30 * 24 * time.Hour

// BackupCheck is one verification inside the restore test.
type BackupCheck struct {
	Name   string // e.g. "state.json معتبر است"
	OK     bool
	Detail string // short, never a secret (token contents are never shown)
}

// BackupReport is the result of a dry-run restore test.
type BackupReport struct {
	Archive  string // archive file name tested
	SizeMB   float64
	Files    int
	Duration time.Duration
	Checks   []BackupCheck
	OK       bool // every required check passed
}

// requiredFiles are the entries a restored bridge cannot run
// without. token.txt must exist and be non-empty (its contents
// are never read into the report); state.json must also parse as
// JSON, or the restore is useless.
// tasks.json and reminders.json are NOT required: the bot creates
// them lazily (bot.go), so a healthy bridge may legitimately have
// neither — the Dec 1 archives have no tasks.json either. When
// present they must still parse (see optionalJSONFiles).
var requiredFiles = []string{"state.json", "token.txt", "transcript.md"}

// optionalJSONFiles are validated only when present in the
// archive: absent is fine, corrupt is a failure.
var optionalJSONFiles = []string{"tasks.json", "reminders.json"}

// TestBackup runs a dry-run restore of the newest bridge archive:
// integrity-list it, extract it into a temp dir, and verify the
// files a live bridge needs. The temp dir is always removed; the
// live bridge dir is never touched.
//
// The archive under test is the newest file in backup/ whose
// listing contains the bridge brain (state.json): a foreign tar
// that merely landed in the dir (a source-tree backup, say) is
// skipped, not mistaken for the bridge's backup. But a newest
// file that cannot even be listed is a real failure — the newest
// restore point is unreadable — so it fails the report even when
// an older archive restores fine.
func TestBackup(dir string) BackupReport {
	start := time.Now()
	rep := BackupReport{}
	candidates := archiveCandidates(dir)
	if len(candidates) == 0 {
		rep.Checks = []BackupCheck{{Name: "بک‌آپ پیدا شد", OK: false, Detail: "پوشهٔ backup خالی است"}}
		return rep
	}
	// 1. Find the newest bridge archive; integrity-list it.
	var listing string
	var newestErr string
	for i, cand := range candidates {
		out, err := exec.Command("tar", "-tzf", cand).Output()
		if err != nil {
			if i == 0 {
				newestErr = strings.TrimSpace(err.Error())
			}
			continue
		}
		if !archiveListingHasState(string(out)) {
			continue
		}
		rep.Archive = filepath.Base(cand)
		if info, err := os.Stat(cand); err == nil {
			rep.SizeMB = float64(info.Size()) / (1024 * 1024)
		}
		lines := 0
		for _, ln := range strings.Split(string(out), "\n") {
			if strings.TrimSpace(ln) != "" {
				lines++
			}
		}
		rep.Files = lines
		listing = string(out)
		_ = listing
		break
	}
	if rep.Archive == "" {
		if newestErr != "" {
			rep.Checks = []BackupCheck{{Name: "سلامت آرشیو (tar -tzf)", OK: false, Detail: "تازه‌ترین فایل خوانا نیست: " + newestErr}}
		} else {
			rep.Checks = []BackupCheck{{Name: "بک‌آپ بریج پیدا شد", OK: false, Detail: "فایل‌های backup/ هیچ‌کدام بک‌آپ بریج نیستند"}}
		}
		rep.Duration = time.Since(start)
		return rep
	}
	rep.Checks = append(rep.Checks, BackupCheck{Name: "سلامت آرشیو (tar -tzf)", OK: true, Detail: fmt.Sprintf("%d فایل", rep.Files)})
	if newestErr != "" {
		// The newest file is unreadable, so the newest restore
		// point is broken even though an older one works.
		rep.Checks = append(rep.Checks, BackupCheck{Name: "تازه‌ترین فایل بک‌آپ خوانا نیست", OK: false, Detail: newestErr})
	}
	// 2. Extract to a temp dir (removed afterwards).
	newest := ""
	for _, cand := range candidates {
		if filepath.Base(cand) == rep.Archive {
			newest = cand
			break
		}
	}
	tmp, err := os.MkdirTemp("", "bridge-backup-test-*")
	if err != nil {
		rep.Checks = append(rep.Checks, BackupCheck{Name: "استخراج آزمایشی", OK: false, Detail: err.Error()})
		rep.Duration = time.Since(start)
		return rep
	}
	defer os.RemoveAll(tmp)
	if err := exec.Command("tar", "-xzf", newest, "-C", tmp).Run(); err != nil {
		rep.Checks = append(rep.Checks, BackupCheck{Name: "استخراج آزمایشی", OK: false, Detail: err.Error()})
		rep.Duration = time.Since(start)
		return rep
	}
	rep.Checks = append(rep.Checks, BackupCheck{Name: "استخراج آزمایشی", OK: true, Detail: "در پوشهٔ موقت، بعدش پاک شد"})
	// 3. Required files.
	rep.OK = true
	for _, c := range rep.Checks {
		if !c.OK {
			rep.OK = false
		}
	}
	for _, name := range requiredFiles {
		p := filepath.Join(tmp, name)
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			rep.Checks = append(rep.Checks, BackupCheck{Name: name + " هست", OK: false, Detail: "در آرشیو نیست"})
			rep.OK = false
			continue
		}
		switch name {
		case "token.txt":
			if info.Size() == 0 {
				rep.Checks = append(rep.Checks, BackupCheck{Name: "token.txt هست و خالی نیست", OK: false, Detail: "فایل خالی است"})
				rep.OK = false
			} else {
				rep.Checks = append(rep.Checks, BackupCheck{Name: "token.txt هست و خالی نیست", OK: true, Detail: "موجود است (محتواش خوانده نشد)"})
			}
		case "state.json":
			raw, err := os.ReadFile(p)
			if err != nil {
				rep.Checks = append(rep.Checks, BackupCheck{Name: name + " خوانا است", OK: false, Detail: err.Error()})
				rep.OK = false
				continue
			}
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				rep.Checks = append(rep.Checks, BackupCheck{Name: name + " معتبر است", OK: false, Detail: "JSON خراب است"})
				rep.OK = false
			} else {
				rep.Checks = append(rep.Checks, BackupCheck{Name: name + " معتبر است", OK: true, Detail: "JSON سالم است"})
			}
		default:
			rep.Checks = append(rep.Checks, BackupCheck{Name: name + " هست", OK: true, Detail: fmt.Sprintf("%d بایت", info.Size())})
		}
	}
	// 4. Lazily-created JSON stores: absent is normal, corrupt
	// is a failure (the bridge would come up with a broken store).
	for _, name := range optionalJSONFiles {
		p := filepath.Join(tmp, name)
		raw, err := os.ReadFile(p)
		if err != nil {
			rep.Checks = append(rep.Checks, BackupCheck{Name: name + " هست", OK: true, Detail: "نیست — حیاتی نیست"})
			continue
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			rep.Checks = append(rep.Checks, BackupCheck{Name: name + " معتبر است", OK: false, Detail: "JSON خراب است"})
			rep.OK = false
		} else {
			rep.Checks = append(rep.Checks, BackupCheck{Name: name + " معتبر است", OK: true, Detail: "JSON سالم است"})
		}
	}
	rep.Duration = time.Since(start)
	return rep
}

// NewestBridgeArchive returns the path of the newest bridge
// archive in dir/backup (same selection as TestBackup: the
// newest *.tar.gz whose listing holds state.json), or "" when
// there is none. The nightly backup send (v0.6.20) uses it so
// the file the owner receives is always a real restore point,
// never a foreign tar that merely landed in the dir.
func NewestBridgeArchive(dir string) string {
	for _, cand := range archiveCandidates(dir) {
		out, err := exec.Command("tar", "-tzf", cand).Output()
		if err != nil {
			continue
		}
		if archiveListingHasState(string(out)) {
			return cand
		}
	}
	return ""
}

// archiveCandidates returns every *.tar.gz in dir/backup,
// newest first. The bridge-archive prefixes are preferred but
// not required: a foreign tar is recognised by its listing, not
// its name (the monthly test skips listings without state.json).
func archiveCandidates(dir string) []string {
	ents, err := os.ReadDir(filepath.Join(dir, "backup"))
	if err != nil {
		return nil
	}
	type arch struct {
		path string
		mod  time.Time
	}
	var all []arch
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".tar.gz") {
			continue
		}
		if info, err := e.Info(); err == nil {
			all = append(all, arch{filepath.Join(dir, "backup", e.Name()), info.ModTime()})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mod.After(all[j].mod) })
	out := make([]string, 0, len(all))
	for _, a := range all {
		out = append(out, a.path)
	}
	return out
}

// archiveListingHasState reports whether a tar listing holds the
// bridge brain: state.json at the top level, either as
// "state.json" or "./state.json" (archives made with `-C dir .`
// prefix every entry with ./).
func archiveListingHasState(listing string) bool {
	for _, ln := range strings.Split(listing, "\n") {
		if ln == "state.json" || ln == "./state.json" {
			return true
		}
	}
	return false
}
