// Cron management the engine answers instantly: the list,
// detail, enable toggle, archive/restore and daily creation
// (Python's scan_crons / crons_text_kb / cron_detail_text_kb /
// _cron_set_enabled / _cron_archive / _cron_restore /
// create_cron_daily). Definitions are .md files with a ---
// frontmatter (id/title/enabled/mode/kind/time/every/dow/
// timezone) and a body; they live in ~/workspace/cron.d/** and
// ~/workspace/goals/**/crons/**, archived ones in
// ~/workspace/cron.d/_archive. Only the file text is touched —
// the scheduler picks changes up on its own scan.
package bot

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"musebridge/panels"
	"musebridge/shared"
)

// cronJob is one parsed cron definition file.
type cronJob struct {
	ID       string
	Title    string
	Enabled  bool
	Mode     string // "heartbeat" jobs are system-owned, read-only here
	Kind     string
	Time     string
	Every    string
	Dow      string
	Timezone string
	Sched    string
	Body     string
	Paths    []string
	File     string // archive file name (scanArchive only)
}

// cronRootDirs returns the definition roots (tests override via
// the cronRoots field). Named distinctly from the field: a method
// and a field cannot share a name.
func (b *Bot) cronRootDirs() []string {
	if len(b.cronRoots) > 0 {
		return b.cronRoots
	}
	home, _ := os.UserHomeDir()
	return []string{
		filepath.Join(home, "workspace", "cron.d"),
		filepath.Join(home, "workspace", "goals"),
	}
}

// cronArchiveRoot returns the archive dir (tests override).
func (b *Bot) cronArchiveRoot() string {
	if b.cronArchiveDir != "" {
		return b.cronArchiveDir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "workspace", "cron.d", "_archive")
}

// cronFieldRes holds the precompiled frontmatter field matchers
// (built once at init: a lazily-filled map would race between
// the dispatch and jobs goroutines).
var cronFieldRes = map[string]*regexp.Regexp{}

func init() {
	for _, key := range []string{"id", "title", "enabled", "mode", "kind",
		"time", "every", "dow", "timezone"} {
		cronFieldRes[key] = regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(key) + `: (.+)$`)
	}
}

func cronField(front, key string) string {
	re, ok := cronFieldRes[key]
	if !ok {
		return ""
	}
	m := re.FindStringSubmatch(front)
	if m == nil {
		return ""
	}
	v := strings.TrimSpace(m[1])
	if len(v) >= 2 && v[0] == v[len(v)-1] && (v[0] == '"' || v[0] == '\'') {
		v = v[1 : len(v)-1]
	}
	return v
}

// parseCronFile parses one cron definition file (nil when it is
// not a cron: no `id:` in the frontmatter).
func parseCronFile(path string) *cronJob {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	parts := strings.SplitN(string(raw), "---", 3)
	front := string(raw)
	body := ""
	if len(parts) > 2 {
		front = parts[1]
		body = strings.TrimSpace(parts[2])
	} else if len(front) > 2000 {
		front = front[:2000]
	}
	cid := cronField(front, "id")
	if cid == "" {
		return nil
	}
	kind := cronField(front, "kind")
	tm := cronField(front, "time")
	every := cronField(front, "every")
	sched := strings.TrimSpace(kind + " " + firstNonEmpty(tm, every))
	if sched == "" {
		sched = "؟"
	}
	title := cronField(front, "title")
	if title == "" {
		title = cid
	}
	return &cronJob{
		ID: cid, Title: title,
		Enabled: cronField(front, "enabled") == "true",
		Mode:    cronField(front, "mode"),
		Kind:    kind, Time: tm, Every: every,
		Dow:      cronField(front, "dow"),
		Timezone: cronField(front, "timezone"),
		Sched:    sched, Body: body, Paths: []string{path},
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// scanCrons lists all live jobs, deduped by id, sorted by id
// (Python's scan_crons). A job defined in two places merges
// (all paths kept); _archive/_invalid never count as live.
func (b *Bot) scanCrons() []*cronJob {
	byID := map[string]*cronJob{}
	for _, root := range b.cronRootDirs() {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "_archive" || d.Name() == "_invalid" {
					return filepath.SkipDir
				}
				return nil
			}
			parts := strings.Split(p, string(os.PathSeparator))
			inCronD, inCrons := false, false
			for _, part := range parts {
				if part == "cron.d" {
					inCronD = true
				}
				if part == "crons" {
					inCrons = true
				}
				if part == "_archive" || part == "_invalid" {
					return nil
				}
			}
			if !inCronD && !inCrons {
				return nil
			}
			if !strings.HasSuffix(p, ".md") {
				return nil
			}
			job := parseCronFile(p)
			if job == nil {
				return nil
			}
			if prev, ok := byID[job.ID]; ok {
				prev.Paths = append(prev.Paths, job.Paths...)
			} else {
				byID[job.ID] = job
			}
			return nil
		})
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*cronJob, 0, len(ids))
	for _, id := range ids {
		out = append(out, byID[id])
	}
	return out
}

// scanCronArchive lists archived definition files.
func (b *Bot) scanCronArchive() []*cronJob {
	out := []*cronJob{}
	names, err := os.ReadDir(b.cronArchiveRoot())
	if err != nil {
		return out
	}
	for _, e := range names {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		if job := parseCronFile(filepath.Join(b.cronArchiveRoot(), e.Name())); job != nil {
			job.File = e.Name()
			out = append(out, job)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out
}

// cronSource renders the job's origin (Python's _cron_source).
func cronSource(job *cronJob) string {
	for _, p := range job.Paths {
		if m := regexp.MustCompile(`/goals/([^/]+)/`).FindStringSubmatch(p); m != nil {
			return "🎯 هدف: " + m[1]
		}
	}
	return "🗂 cron.d"
}

// cronNextRun returns the next run epoch for a daily/weekly job
// (Python's _cron_next_run; Tehran is a fixed +3:30, no DST).
func cronNextRun(job *cronJob, now int64) int64 {
	if job.Kind != "daily" && job.Kind != "weekly" {
		return 0
	}
	if job.Time == "" {
		return 0
	}
	parts := strings.Split(job.Time, ":")
	if len(parts) < 2 {
		return 0
	}
	hh, err1 := strconv.Atoi(parts[0])
	mm, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0
	}
	nowTeh := now + shared.TehranOffset
	dayStart := nowTeh - nowTeh%86400
	if job.Kind == "daily" {
		run := dayStart + int64(hh*3600+mm*60) - shared.TehranOffset
		if run <= now {
			run += 86400
		}
		return run
	}
	wdays := map[string]int{"Mon": 0, "Tue": 1, "Wed": 2, "Thu": 3, "Fri": 4, "Sat": 5, "Sun": 6}
	dows := map[int]bool{}
	for _, tok := range regexp.MustCompile(`[A-Za-z]{3}`).FindAllString(job.Dow, -1) {
		if wd, ok := wdays[strings.ToUpper(tok[:1])+strings.ToLower(tok[1:])]; ok {
			dows[wd] = true
		}
	}
	if len(dows) == 0 {
		return 0
	}
	for delta := 0; delta < 8; delta++ {
		cand := dayStart + int64(delta*86400+hh*3600+mm*60)
		wd := time.Unix(cand, 0).UTC().Weekday()
		// time.Weekday: Sunday=0; Python's tm_wday: Monday=0.
		pyWD := (int(wd) + 6) % 7
		if dows[pyWD] && cand-shared.TehranOffset > now {
			return cand - shared.TehranOffset
		}
	}
	return 0
}

// cronAt returns the live job at index i of scanCrons (the panel
// order the cr:show:/cr:toggle:/… callbacks use), or nil.
func (b *Bot) cronAt(i int) *cronJob {
	jobs := b.scanCrons()
	if i < 0 || i >= len(jobs) {
		return nil
	}
	return jobs[i]
}

// cronsPanel renders the ⏱ کارهای زمان‌بندی‌شده list.
func (b *Bot) cronsPanel() panels.Panel {
	jobs := b.scanCrons()
	lines := []string{fmt.Sprintf("%s<b>⏱ کارهای زمان‌بندی‌شده (%d)</b>", shared.RLM, len(jobs))}
	kb := [][]panels.Button{}
	for i, job := range jobs {
		dot := "🟢"
		if !job.Enabled {
			dot = "🔴"
		}
		lock := ""
		if job.Mode == "heartbeat" {
			lock = " 🔒"
		}
		lines = append(lines, fmt.Sprintf("%s <b>%s</b> — %s%s",
			dot, shared.Esc(job.Title), shared.Code(job.Sched), lock))
		kb = append(kb, []panels.Button{{Text: fmt.Sprintf("%s %s", dot, shared.Truncate(job.Title, 30)),
			CallbackData: fmt.Sprintf("cr:show:%d", i)}})
	}
	arch := len(b.scanCronArchive())
	if arch > 0 {
		lines = append(lines, fmt.Sprintf("\n<i>📦 %d کرون آرشیوشده.</i>", arch))
	}
	kb = append(kb, []panels.Button{{Text: "➕ کرون روزانه جدید", CallbackData: "cr:new"}})
	if arch > 0 {
		kb = append(kb, []panels.Button{{Text: "📦 آرشیو کرون‌ها", CallbackData: "cr:arch"}})
	}
	return panels.Panel{Text: strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:sys:health")}
}

// cronDetailPanel renders one job's detail (Python's
// cron_detail_text_kb).
func (b *Bot) cronDetailPanel(job *cronJob, idx int, now int64) panels.Panel {
	dot := "🟢 فعال"
	if !job.Enabled {
		dot = "🔴 خاموش"
	}
	lines := []string{
		fmt.Sprintf("%s<b>⏱ %s</b>", shared.RLM, shared.Esc(job.Title)),
		"آیدی: " + shared.Code(job.ID),
		"وضعیت: <b>" + dot + "</b>",
		"زمان‌بندی: " + shared.Code(job.Sched) +
			func() string {
				if job.Timezone != "" {
					return " (" + shared.Esc(job.Timezone) + ")"
				}
				return ""
			}(),
		"منبع: " + shared.Esc(cronSource(job)),
	}
	if nxt := cronNextRun(job, now); nxt != 0 && job.Enabled {
		lines = append(lines, "اجرای بعدی: "+shared.Code(shared.JalaliStr(nxt, "%Y/%m/%d")+" "+shared.TehranStr(nxt, "%H:%M"))+" (تهران)")
	}
	if job.Body != "" {
		lines = append(lines, "\n"+shared.Esc(shared.Truncate(job.Body, 400)))
	}
	kb := [][]panels.Button{}
	if job.Mode == "heartbeat" {
		lines = append(lines, "\n<i>این کرون سیستمیه (ضربان‌سنج مویز) و از اینجا قابل تغییر نیست.</i>")
	} else {
		toggle := "⏸ خاموش کن"
		if !job.Enabled {
			toggle = "▶️ روشن کن"
		}
		kb = append(kb, []panels.Button{
			{Text: toggle, CallbackData: fmt.Sprintf("cr:toggle:%d", idx)},
			{Text: "▶️ همین الان اجرا کن", CallbackData: fmt.Sprintf("cr:run:%d", idx)},
		})
		kb = append(kb, []panels.Button{{Text: "🗑 حذف کرون", CallbackData: fmt.Sprintf("cr:del:%d", idx)}})
	}
	return panels.Panel{Text: strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cr:list")}
}

// cronArchivePanel renders the 📦 آرشیو کرون‌ها list.
func (b *Bot) cronArchivePanel() panels.Panel {
	jobs := b.scanCronArchive()
	if len(jobs) == 0 {
		return panels.Panel{Text: shared.RLM + "<b>📦 آرشیو کرون‌ها</b>\nچیزی آرشیو نشده.",
			Keyboard: panels.Foot(panels.BackMainKB, "cr:list")}
	}
	lines := []string{fmt.Sprintf("%s<b>📦 آرشیو کرون‌ها (%d)</b>", shared.RLM, len(jobs))}
	kb := [][]panels.Button{}
	for i, job := range jobs {
		dot := "🟢"
		if !job.Enabled {
			dot = "🔴"
		}
		lines = append(lines, fmt.Sprintf("%s <b>%s</b> — %s", dot, shared.Esc(job.Title), shared.Code(job.Sched)))
		kb = append(kb, []panels.Button{{Text: "↩️ برگردون: " + shared.Truncate(job.Title, 30),
			CallbackData: fmt.Sprintf("cr:rest:%d", i)}})
	}
	return panels.Panel{Text: strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cr:list")}
}

// setCronEnabled flips `enabled:` in every definition file of a
// job (Python's _cron_set_enabled: atomic tmp+replace per file).
func setCronEnabled(job *cronJob, enabled bool) int {
	done := 0
	newval := "enabled: true"
	if !enabled {
		newval = "enabled: false"
	}
	for _, path := range job.Paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		lines := strings.Split(string(raw), "\n")
		end := -1
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				end = i
				break
			}
		}
		if end < 0 {
			continue
		}
		changed := false
		for i := 1; i < end; i++ {
			if strings.HasPrefix(lines[i], "enabled:") {
				lines[i] = newval
				changed = true
				break
			}
		}
		if !changed {
			lines = append(lines[:1], append([]string{newval}, lines[1:]...)...)
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			continue
		}
		if err := os.Rename(tmp, path); err != nil {
			continue
		}
		done++
	}
	return done
}

// archiveCron moves every definition file of a job to the archive
// dir (timestamp suffix on name clash).
func (b *Bot) archiveCron(job *cronJob) int {
	_ = os.MkdirAll(b.cronArchiveRoot(), 0o755)
	done := 0
	for _, path := range job.Paths {
		base := filepath.Base(path)
		dest := filepath.Join(b.cronArchiveRoot(), base)
		if _, err := os.Stat(dest); err == nil {
			dest = filepath.Join(b.cronArchiveRoot(),
				fmt.Sprintf("%s.%d", base, time.Now().Unix()))
		}
		if err := os.Rename(path, dest); err == nil {
			done++
		}
	}
	return done
}

var cronKindDirs = map[string]string{
	"daily": "daily", "weekly": "weekly", "monthly": "monthly",
	"hourly": "hourly", "interval": "minutely",
}

// restoreCron moves one archived definition back to
// cron.d/<kind>/ (Python's _cron_restore). Refuses while a live
// job with the same id exists.
func (b *Bot) restoreCron(archJob *cronJob) (bool, string) {
	for _, j := range b.scanCrons() {
		if j.ID == archJob.ID {
			return false, "کرونی با همین آیدی فعاله"
		}
	}
	src := filepath.Join(b.cronArchiveRoot(), archJob.File)
	fn := archJob.File
	fn = regexp.MustCompile(`\.\d+$`).ReplaceAllString(fn, "")
	sub := "daily"
	if m := regexp.MustCompile(`__([a-z]+)@`).FindStringSubmatch(fn); m != nil {
		if d, ok := cronKindDirs[m[1]]; ok {
			sub = d
		}
	}
	home, _ := os.UserHomeDir()
	destDir := filepath.Join(home, "workspace", "cron.d", sub)
	if len(b.cronRoots) > 0 {
		// Tests point cronRoots at a temp tree: restore into
		// its cron.d/<kind>/ instead of the real home dir.
		destDir = filepath.Join(b.cronRoots[0], sub)
	}
	dest := filepath.Join(destDir, fn)
	if _, err := os.Stat(dest); err == nil {
		dest = filepath.Join(destDir, fmt.Sprintf("%s.%d", fn, time.Now().Unix()))
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return false, "ساخت پوشه ناموفق بود"
	}
	if err := os.Rename(src, dest); err != nil {
		return false, "برگردوندن فایل ناموفق بود"
	}
	return true, ""
}

// slugCronID slugifies a cron name (Python's _slug_cron_id);
// Persian-only names fall back to a millisecond stamp id.
func slugCronID(name string, nowMs int64) string {
	slug := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(
		strings.ToLower(strings.TrimSpace(name)), "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return fmt.Sprintf("cron-%d", nowMs)
	}
	return slug
}

// newCronHint is the exact creation-format hint (Python's
// NEWCRON_HINT).
const newCronHint = "فرمت: «نام | ساعت | متن کار» — مثلاً:\n" +
	"گزارش شبانه | 22:00 | هر شب خلاصه تسک‌های باز رو بفرست"

// createCronDaily writes a new daily cron definition under
// cron.d/daily/ (Python's create_cron_daily). Returns the job
// or an error message in Persian.
func (b *Bot) createCronDaily(name, hhmm, body string) (*cronJob, string) {
	parts := strings.Split(hhmm, ":")
	if len(parts) != 2 {
		return nil, "ساعت باید HH:MM باشه (مثلاً 08:30)"
	}
	hh, err1 := strconv.Atoi(parts[0])
	mm, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return nil, "ساعت باید HH:MM باشه (مثلاً 08:30)"
	}
	if len([]rune(name)) > 60 {
		name = string([]rune(name)[:60])
	}
	cid := slugCronID(name, b.nowUnix()*1000)
	taken := func(id string) bool {
		for _, j := range b.scanCrons() {
			if j.ID == id {
				return true
			}
		}
		return false
	}
	// Persian-only names fall back to a timestamp id: two crons
	// created in the same second would collide, so disambiguate
	// with a suffix instead of erroring. A Latin slug clash is
	// still an error — the user picked the same name twice.
	if !strings.ContainsAny(strings.ToLower(name), "abcdefghijklmnopqrstuvwxyz0123456789") {
		base := cid
		for i := 2; taken(cid); i++ {
			cid = fmt.Sprintf("%s-%d", base, i)
		}
	} else if taken(cid) {
		return nil, "کرونی با همین آیدی هست"
	}
	fn := fmt.Sprintf("%s__daily@%02d:%02d:00.md", cid, hh, mm)
	destDir := filepath.Join(b.cronRootDirs()[0], "daily")
	path := filepath.Join(destDir, fn)
	safeName := strings.ReplaceAll(strings.ReplaceAll(name, `\`, `\\`), `"`, `\"`)
	text := "---\n" +
		"id: " + cid + "\n" +
		"title: \"" + safeName + "\"\n" +
		"enabled: true\n" +
		"mode: task\n" +
		"schedule:\n" +
		"  kind: daily\n" +
		"  timezone: Asia/Tehran\n" +
		fmt.Sprintf("  time: %02d:%02d:00\n", hh, mm) +
		"delivery: []\n" +
		"metadata:\n" +
		"  presentation_locale: fa-IR\n" +
		"---\n" + body + "\n"
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, "نوشتن فایل کرون ناموفق بود"
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return nil, "نوشتن فایل کرون ناموفق بود"
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, "نوشتن فایل کرون ناموفق بود"
	}
	return parseCronFile(path), ""
}

// handleNewCronText parses «نام | HH:MM | متن کار» and creates
// the daily cron (Python's handle_newcron_text). It always
// consumes the message: bad input gets the hint, not silence.
func (b *Bot) handleNewCronText(chatID int64, raw string) Reply {
	parts := strings.Split(raw, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return textReply(chatID, shared.RLM+"فرمت رو درست متوجه نشدم 👇\n"+newCronHint)
	}
	name, hhmm, body := parts[0], parts[1], parts[2]
	if ok, _ := regexp.MatchString(`^([01]\d|2[0-3]):([0-5]\d)$`, hhmm); !ok {
		return textReply(chatID, shared.RLM+"ساعت باید HH:MM باشه (مثلاً 08:30) 👇\n"+newCronHint)
	}
	job, errMsg := b.createCronDaily(name, hhmm, body)
	if job == nil {
		return textReply(chatID, fmt.Sprintf("%sساخته نشد: %s — یه نام دیگه بده 👇", shared.RLM, shared.Esc(errMsg)))
	}
	r := htmlReply(chatID, b.cronsPanel())
	r.Text = fmt.Sprintf("✅ <b>کرون «%s» ساخته شد</b> — هر روز ساعت %s به وقت تهران اجرا می‌شه.\n\n%s",
		shared.Esc(name), shared.Code(hhmm), r.Text)
	return r
}
