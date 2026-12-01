package cron

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hasayone/empataso-tds/internal/atomicfile"
	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/store"
)

// Paths — the files the service reads and writes.
type Paths struct {
	Config  string // cron config (JSON), edited by the admin panel
	DataDir string // .dat lists
	KeysDir string // collected keywords
	Groups  string // groups config (for VirusTotal: hosts to check, streams to disable)
	CityDB  string // target of geo source "city"
	ASNDB   string // target of geo source "asn"
	DBIPASN string // target of geo source "dbip_asn"
}

// StatusPath is where the service keeps its state, next to the config.
func StatusPath(config string) string { return config + ".status.json" }

// TriggerPath is the "run now" queue: one job name per line.
func TriggerPath(config string) string { return config + ".run" }

// JobStatus is the last run of one job.
// Message is the result that job reported and may be empty. Error is the
// failure text when the run did not succeed. A status file with no error
// field reads back with Error empty.
type JobStatus struct {
	LastRun    time.Time `json:"last_run"`
	OK         bool      `json:"ok"`
	Message    string    `json:"message"`
	Error      string    `json:"error,omitempty"`
	DurationMS int64     `json:"duration_ms"`
	NextRun    time.Time `json:"next_run"`
	Running    bool      `json:"running"`
}

// Status is the persisted state of the service.
type Status struct {
	Heartbeat time.Time            `json:"heartbeat"` // the service is alive if this is recent
	Jobs      map[string]JobStatus `json:"jobs"`

	// Memory the jobs need across runs.
	Flagged     map[string]int `json:"flagged,omitempty"`      // virustotal: domain → verdicts when last alerted
	DiskAlerted map[string]int `json:"disk_alerted,omitempty"` // disk: path → free percent when last alerted
	ConvSince   time.Time      `json:"conv_since,omitempty"`   // conversions: announced up to here
	GeoBuilt    map[string]int `json:"geo_built,omitempty"`    // geo: kind → build epoch installed
	// geo: kind → what the source said about the file last downloaded
	GeoSeen      map[string]GeoSeen `json:"geo_seen,omitempty"`
	DisabledByVT []string           `json:"disabled_by_vt,omitempty"` // "group/stream" switched off by the last check
	// Redis is the last Redis memory check; nil until the first one.
	Redis *RedisMemState `json:"redis_memory,omitempty"`
	// Loss is the last event loss check over the engine metrics files; nil until the first one.
	Loss *LossState `json:"event_loss,omitempty"`
	// Spool is the last check of the engines' disk queues; nil until the first one.
	Spool *SpoolState `json:"event_spool,omitempty"`
	// BotSigs is the bot signature database after the last run; nil until the first one.
	BotSigs *BotSigState `json:"bot_signatures,omitempty"`
	// GeoCity is the last check of the city database by the guard; nil until the first one.
	GeoCity *GeoCityState `json:"geo_city,omitempty"`

	// Version and Commit are the build metadata of the running binary.
	// Written on every save so the updater can read them via -probe.
	Version string `json:"version,omitempty"`
	Commit  string `json:"commit,omitempty"`
	// Env is the environment of the cron process, production or development (config.Environment).
	Env string `json:"env,omitempty"`
}

// GeoSeen remembers a download well enough to ask "anything newer?" next time.
type GeoSeen struct {
	URL          string `json:"url"`
	LastModified string `json:"last_modified"`
}

// ReadStatus loads the status file; a missing file is an empty status.
func ReadStatus(path string) (Status, error) {
	var st Status
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Status{Jobs: map[string]JobStatus{}}, nil
		}
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return Status{Jobs: map[string]JobStatus{}}, err
	}
	if st.Jobs == nil {
		st.Jobs = map[string]JobStatus{}
	}
	return st, nil
}

// RequestRun asks the running service to execute a job at its next tick.
func RequestRun(config, job string) error {
	if job != JobTelegramTest && !known(job) {
		return fmt.Errorf("unknown job %q", job)
	}
	f, err := os.OpenFile(TriggerPath(config), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(job + "\n")
	return err
}

func known(job string) bool {
	for _, j := range Jobs {
		if j == job {
			return true
		}
	}
	return false
}

// PostbackSource is the part of the statistics store the conversions job uses.
//
// PostbacksExcluding returns the newest conversions and the payout of the whole
// match. PostbackBreakdowns sums the payout of the whole match by dimension,
// with the same filters, so a breakdown and the payout come from one source.
type PostbackSource interface {
	PostbacksExcluding(ctx context.Context, from, to time.Time, group string, limit int, excludeDomain string) ([]store.PostbackRow, float64, error)
	PostbackBreakdowns(ctx context.Context, q store.PostbackQuery, dims []string, top int) (map[string]store.DimBreakdown, error)
}

// Runner executes the jobs on schedule.
type Runner struct {
	paths Paths
	log   *slog.Logger
	http  *http.Client
	pb    PostbackSource // nil: the conversions job reports that it has no store

	// Endpoints and pauses, replaceable in tests.
	telegramBase string
	vtBase       string
	vtPause      time.Duration
	now          func() time.Time
	disk         func(path string) (free, total uint64, err error)

	// Geo database download rules, replaceable in tests.
	dbipAllowed func(*url.URL) bool // addresses a dbip_asn source may use, redirects included
	dbipLimit   int64               // size cap of a dbip_asn download and of its unpacked database
	probeIP     net.IP              // address every downloaded ASN database must be able to answer for

	// City database guard, see geoensure.go.
	dbipCityLimit int64     // size cap of a DB-IP City Lite download and of its unpacked database
	dbipCityURL   string    // URL template of the database the guard installs
	cityGuard     bool      // the guard is on (WatchCityDB)
	cityNext      time.Time // next guard check (under mu)
	cityBusy      bool      // a guard check is running (under mu)
	cityFails     int       // failed downloads of a missing database in a row (under mu)

	cfgErr string // the config problem last reported (Tick runs on one goroutine)

	mu              sync.Mutex
	saveMu          sync.Mutex // orders writes of the status file, see save
	st              Status
	running         map[string]bool
	wg              sync.WaitGroup
	scheduleRepair  bool      // first Tick after a corrupt status file (under mu)
	manifestMod     time.Time // cached keitaro-import.json mod time
	manifestHost    string    // host from manifest at manifestMod
	manifestWarnMod time.Time // last mod time a manifest read warning referred to

	redisSrc   RedisMemSource // nil: no Redis memory check
	redisAlert RedisAlert
	redisNext  time.Time // next Redis check (under mu)
	redisBusy  bool      // a Redis check is running (under mu)

	lossOn    bool // the event loss check is on
	lossAlert LossAlert
	lossNext  time.Time // next event loss check (under mu)
	lossBusy  bool      // an event loss check is running (under mu)

	updateNext time.Time // next update-notification check (under mu)
	updateBusy bool      // an update-notification check is running (under mu)
}

// New builds a runner. pb may be nil.
func New(paths Paths, pb PostbackSource, log *slog.Logger) *Runner {
	if log == nil {
		log = slog.Default()
	}
	st, scheduleRepair := loadStatus(StatusPath(paths.Config), log)
	// A job cannot have survived the process that was running it.
	for k, j := range st.Jobs {
		j.Running = false
		st.Jobs[k] = j
	}
	if st.GeoCity != nil {
		st.GeoCity.Running = false
	}
	return &Runner{
		paths: paths, log: log, pb: pb,
		http:           &http.Client{Timeout: 5 * time.Minute},
		telegramBase:   "https://api.telegram.org",
		vtBase:         "https://www.virustotal.com",
		vtPause:        16 * time.Second, // the public API allows 4 requests a minute
		now:            time.Now,
		disk:           DiskFree,
		dbipAllowed:    dbipURLAllowed,
		dbipLimit:      dbipMaxBytes,
		dbipCityLimit:  dbipCityMaxBytes,
		dbipCityURL:    DBIPCityURL,
		probeIP:        net.IPv4(8, 8, 8, 8),
		st:             st,
		running:        map[string]bool{},
		scheduleRepair: scheduleRepair,
	}
}

// loadStatus reads the status file. A missing file yields an empty status.
// Invalid JSON is archived to path.bad (overwritten) and scheduleRepair is set
// so the first Tick staggers zero next_run times. Other read errors log a
// warning and start clean without archiving.
func loadStatus(path string, log *slog.Logger) (Status, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Status{Jobs: map[string]JobStatus{}}, false
		}
		log.Warn("cron: status file unreadable, starting clean", "err", err)
		return Status{Jobs: map[string]JobStatus{}}, false
	}
	var st Status
	if err := json.Unmarshal(b, &st); err != nil {
		if isJSONCorrupt(err) {
			bad := path + ".bad"
			_ = os.Remove(bad)
			if renameErr := os.Rename(path, bad); renameErr != nil {
				_ = os.WriteFile(bad, b, 0o644)
				_ = os.Remove(path)
			}
			log.Warn("cron: status file corrupt, archived and reset", "err", err, "archived", bad)
			return Status{Jobs: map[string]JobStatus{}}, true
		}
		log.Warn("cron: status file unreadable, starting clean", "err", err)
		return Status{Jobs: map[string]JobStatus{}}, false
	}
	if st.Jobs == nil {
		st.Jobs = map[string]JobStatus{}
	}
	return st, false
}

// Run ticks until ctx is done, then waits for the jobs in flight.
func (r *Runner) Run(ctx context.Context, tick time.Duration) {
	if tick <= 0 {
		tick = 5 * time.Second
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	r.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			r.wg.Wait()
			return
		case <-t.C:
			r.Tick(ctx)
		}
	}
}

// Tick starts every job that is due or was requested. Jobs run in their own
// goroutines, one instance of each at a time, so a slow VirusTotal pass does
// not hold up the disk check.
func (r *Runner) Tick(ctx context.Context) {
	cfg, err := Load(r.paths.Config)
	if err == nil {
		err = cfg.Validate()
	}
	if err != nil {
		// Said once per distinct problem, not once per tick.
		if msg := err.Error(); msg != r.cfgErr {
			r.cfgErr = msg
			r.log.Error("cron: config not usable, nothing runs until it is fixed", "err", err)
		}
		// The country database does not depend on the config: it is still kept.
		r.maybeGuardCityDB(ctx, Config{})
		r.heartbeat()
		return
	}
	r.cfgErr = ""
	now := r.now()
	r.mu.Lock()
	repair := r.scheduleRepair
	if repair {
		r.scheduleRepair = false
	}
	r.mu.Unlock()
	if repair {
		cap10 := 10 * time.Minute
		for _, job := range Jobs {
			js := r.st.Jobs[job]
			if !js.NextRun.IsZero() {
				continue
			}
			d := cfg.Interval(job)
			if d > cap10 {
				d = cap10
			}
			js.NextRun = now.Add(d)
			r.st.Jobs[job] = js
		}
		r.save()
	}
	requested := r.takeRequests()
	for _, job := range Jobs {
		r.mu.Lock()
		js := r.st.Jobs[job]
		busy := r.running[job]
		r.mu.Unlock()
		if job == JobConversions && !busy {
			if placed, changed := cfg.placeConversions(now, js); changed {
				js = placed
				r.mu.Lock()
				cur := r.st.Jobs[job]
				cur.NextRun = js.NextRun
				r.st.Jobs[job] = cur
				r.mu.Unlock()
				r.save()
			}
		}
		summary := convSummaryFollow
		due := cfg.Enabled(job) && !now.Before(js.NextRun)
		if job == JobConversions && cfg.Conversions.Daily() {
			iv := cfg.Interval(job)
			lastEnd := js.LastRun.Add(time.Duration(js.DurationMS) * time.Millisecond)
			convDue := js.LastRun.IsZero() || !now.Before(lastEnd.Add(iv))
			slotDue := !js.NextRun.IsZero() && !now.Before(js.NextRun)
			due = cfg.Enabled(job) && (convDue || slotDue)
			if slotDue {
				summary = convSummaryForce
			} else {
				summary = convSummarySkip
			}
		}
		if requested[job] && job == JobConversions {
			summary = convSummaryForce
		}
		if busy || !(due || requested[job]) {
			continue
		}
		r.start(ctx, cfg, job, summary)
	}
	if requested[JobTelegramTest] {
		r.start(ctx, cfg, JobTelegramTest, convSummaryFollow)
	}
	r.maybeGuardCityDB(ctx, cfg)
	r.maybeCheckRedis(ctx, cfg.Telegram)
	r.maybeCheckLoss(ctx, cfg.Telegram)
	r.maybeCheckUpdates(ctx, cfg.Telegram)
	r.heartbeat()
}

// Wait blocks until the jobs started so far have finished.
func (r *Runner) Wait() { r.wg.Wait() }

func (r *Runner) takeRequests() map[string]bool {
	out := map[string]bool{}
	// Rename first, read second: a request appended while the file is being
	// read would otherwise be deleted unread.
	p := TriggerPath(r.paths.Config)
	taken := p + ".taken"
	if err := os.Rename(p, taken); err != nil {
		return out
	}
	b, err := os.ReadFile(taken)
	_ = os.Remove(taken)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n") {
		if j := strings.TrimSpace(line); j != "" {
			out[j] = true
		}
	}
	return out
}

func (r *Runner) start(ctx context.Context, cfg Config, job string, summary int) {
	r.mu.Lock()
	if r.running[job] {
		r.mu.Unlock()
		return
	}
	r.running[job] = true
	prev := r.st.Jobs[job]
	js := prev
	js.Running = true
	r.st.Jobs[job] = js
	r.mu.Unlock()
	r.save()

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		began := r.now()
		msg, err := r.exec(ctx, cfg, job, summary)
		took := r.now().Sub(began)

		r.mu.Lock()
		// A run cut short by shutdown did not happen as far as the schedule
		// is concerned: recording it would push the next attempt a whole
		// interval away — days, for the geo databases.
		if ctx.Err() != nil {
			r.st.Jobs[job] = prev
			delete(r.running, job)
			r.mu.Unlock()
			r.save()
			r.log.Info("cron: job interrupted by shutdown, it keeps its place in the schedule", "job", job)
			return
		}
		js := JobStatus{LastRun: began, OK: err == nil, Message: msg, DurationMS: took.Milliseconds()}
		if err != nil {
			js.Error = err.Error()
		}
		// The interval counts from the end of a run. Counted from its start, a
		// job that takes longer than its interval — a VirusTotal pass over many
		// domains — would be due again the moment it finished and would spend
		// the whole day at the API's rate limit. Conversions use the summary
		// schedule: the interval, or the next daily clock. A manual run does
		// not change which of those is switched on.
		if job != JobTelegramTest {
			js.NextRun = cfg.nextFire(job, r.now())
		}
		r.st.Jobs[job] = js
		delete(r.running, job)
		r.mu.Unlock()
		r.save()

		if err != nil {
			r.log.Error("cron: job failed", "job", job, "err", err, "took", took.String())
		} else {
			r.log.Info("cron: job done", "job", job, "result", msg, "took", took.String())
		}
	}()
}

func (r *Runner) exec(ctx context.Context, cfg Config, job string, summary int) (msg string, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	switch job {
	case JobIPLists:
		return r.runIPLists(ctx, cfg.IPLists)
	case JobBotSignatures:
		return r.runBotSignatures(ctx, cfg.BotSignatures)
	case JobGeoDB:
		return r.runGeoDB(ctx, cfg.GeoDB)
	case JobVirusTotal:
		return r.runVirusTotal(ctx, cfg)
	case JobDisk:
		return r.runDisk(ctx, cfg)
	case JobCleanup:
		return r.runCleanup(cfg.Cleanup)
	case JobConversions:
		return r.announceConversions(ctx, cfg, summary)
	case JobTelegramTest:
		if !cfg.Telegram.Configured() {
			return "", errors.New("telegram is not configured: set the bot token and the chat id")
		}
		return "test message sent", r.notify(ctx, cfg.Telegram, "✅ EmTDS: Telegram notifications work.")
	}
	return "", fmt.Errorf("unknown job %q", job)
}

func (r *Runner) heartbeat() {
	r.mu.Lock()
	r.st.Heartbeat = r.now()
	r.mu.Unlock()
	r.save()
}

// state runs f with the persisted state locked.
func (r *Runner) state(f func(*Status)) {
	r.mu.Lock()
	f(&r.st)
	r.mu.Unlock()
}

// save writes the state to the status file. Snapshot and write happen under
// one lock of their own: the ticker's heartbeat and a finishing job both save,
// and without it the one that took its snapshot first could rename last,
// leaving the file a step behind the state — "still running" on a finished
// job, or, across a restart, a job that runs again because its next-run time
// was never written.
func (r *Runner) save() {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	r.mu.Lock()
	bi := config.Build()
	r.st.Version, r.st.Commit, r.st.Env = bi.Version, bi.Commit, bi.Env
	b, err := json.MarshalIndent(r.st, "", "  ")
	r.mu.Unlock()
	if err == nil {
		err = atomicfile.Write(StatusPath(r.paths.Config), b, 0o644)
	}
	if err != nil {
		r.log.Warn("cron: status not saved", "err", err)
	}
}
