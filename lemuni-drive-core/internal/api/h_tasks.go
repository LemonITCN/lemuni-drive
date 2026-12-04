package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/jobs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

// ---------- 传输任务 ----------

func (s *Server) tasks(w http.ResponseWriter, r *http.Request) (engine.Tasks, bool) {
	if s.opt.Tasks == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "传输任务未启用"))
		return nil, false
	}
	return s.opt.Tasks, true
}

func (s *Server) hTasks(w http.ResponseWriter, r *http.Request) {
	t, okT := s.tasks(w, r)
	if !okT {
		return
	}
	limit, err := qLimit(r, 100)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, next, err := t.List(r.Context(), principal(r), r.URL.Query().Get("state"), limit, r.URL.Query().Get("cursor"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, items(list, next))
}

func (s *Server) hTaskCreate(w http.ResponseWriter, r *http.Request) {
	t, okT := s.tasks(w, r)
	if !okT {
		return
	}
	var spec engine.TaskSpec
	if err := decode(r, &spec); err != nil {
		s.fail(w, r, err)
		return
	}
	task, err := t.Create(r.Context(), principal(r), spec)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, task)
}

func (s *Server) hTaskGet(w http.ResponseWriter, r *http.Request) {
	t, okT := s.tasks(w, r)
	if !okT {
		return
	}
	task, err := t.Get(r.Context(), principal(r), urlParam(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, task)
}

// hTaskWait 等待任务结束（?timeout=秒，默认 60，最多 600，spec §13.2 wait_task）。超时返回当前状态。
func (s *Server) hTaskWait(w http.ResponseWriter, r *http.Request) {
	t, okT := s.tasks(w, r)
	if !okT {
		return
	}
	sec, err := qInt(r, "timeout", 60)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if sec <= 0 {
		sec = 60
	}
	if sec > 600 {
		sec = 600
	}
	task, err := t.Wait(r.Context(), principal(r), urlParam(r, "id"), time.Duration(sec)*time.Second)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, task)
}

func (s *Server) hTaskCancel(w http.ResponseWriter, r *http.Request) {
	t, okT := s.tasks(w, r)
	if !okT {
		return
	}
	if err := t.Cancel(r.Context(), principal(r), urlParam(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	noContent(w)
}

func (s *Server) hTaskRetry(w http.ResponseWriter, r *http.Request) {
	t, okT := s.tasks(w, r)
	if !okT {
		return
	}
	task, err := t.Retry(r.Context(), principal(r), urlParam(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, task)
}

// ---------- 回收站 ----------

func (s *Server) hTrash(w http.ResponseWriter, r *http.Request) {
	limit, err := qLimit(r, 100)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	list, next, err := s.eng.Trash().List(r.Context(), principal(r), q.Get("storage"), limit, q.Get("cursor"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, items(list, next))
}

func (s *Server) hTrashRestore(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conflict string `json:"conflict"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := parseConflict(in.Conflict, engine.ConflictRename)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.eng.Trash().Restore(r.Context(), principal(r), urlParam(r, "id"), c)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, e)
}

func (s *Server) hTrashPurge(w http.ResponseWriter, r *http.Request) {
	if err := s.eng.Trash().Purge(r.Context(), principal(r), urlParam(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	noContent(w)
}

// ---------- 定时任务 ----------

// jobView 是 jobs.Job 加上界面使用的扁平字段（src、dst、cron / interval 等，见 lemuni-drive-web 的 Job 类型）。
type jobView struct {
	jobs.Job
	Src                 string          `json:"src"`
	Dst                 string          `json:"dst"`
	Cron                string          `json:"cron,omitempty"`
	Interval            int64           `json:"interval,omitempty"` // 秒
	Conflict            engine.Conflict `json:"conflict,omitempty"`
	Include             []string        `json:"include,omitempty"`
	Exclude             []string        `json:"exclude,omitempty"`
	MinSize             int64           `json:"min_size,omitempty"`
	MaxSize             int64           `json:"max_size,omitempty"`
	ModifiedWithinHours int64           `json:"modified_within_hours,omitempty"`
	Mirror              bool            `json:"mirror"`
	KeepCount           int             `json:"keep_count,omitempty"`
	KeepDays            int             `json:"keep_days,omitempty"`
	DeleteSource        bool            `json:"delete_source,omitempty"`
}

func viewJob(j jobs.Job) jobView {
	v := jobView{Job: j, Src: j.Spec.Src, Dst: j.Spec.Dst, Conflict: j.Spec.Conflict, Include: j.Spec.Include, Exclude: j.Spec.Exclude,
		MinSize: j.Spec.MinSize, MaxSize: j.Spec.MaxSize, Mirror: j.Kind == "sync" && !j.Spec.KeepExtra, KeepCount: j.Spec.Keep,
		KeepDays: j.Spec.KeepDays, DeleteSource: j.Spec.DeleteSource}
	if rest, found := strings.CutPrefix(j.Schedule, "@every "); found {
		if d, err := time.ParseDuration(strings.TrimSpace(rest)); err == nil {
			v.Interval = int64(d / time.Second)
		}
	} else {
		v.Cron = j.Schedule
	}
	if j.Spec.ModifiedWithin != "" {
		if d, err := jobs.ParseWithin(j.Spec.ModifiedWithin); err == nil {
			v.ModifiedWithinHours = int64(d / time.Hour)
		}
	}
	return v
}

// jobBody 同时接受 jobs.Input 的原生格式（spec / schedule）与界面的扁平格式。
type jobBody struct {
	jobs.Input
	Src                 *string          `json:"src,omitempty"`
	Dst                 *string          `json:"dst,omitempty"`
	Cron                *string          `json:"cron,omitempty"`
	Interval            *int64           `json:"interval,omitempty"`
	Conflict            *engine.Conflict `json:"conflict,omitempty"`
	Include             *[]string        `json:"include,omitempty"`
	Exclude             *[]string        `json:"exclude,omitempty"`
	MinSize             *int64           `json:"min_size,omitempty"`
	MaxSize             *int64           `json:"max_size,omitempty"`
	ModifiedWithinHours *int64           `json:"modified_within_hours,omitempty"`
	Mirror              *bool            `json:"mirror,omitempty"`
	KeepCount           *int             `json:"keep_count,omitempty"`
	KeepDays            *int             `json:"keep_days,omitempty"`
	DeleteSource        *bool            `json:"delete_source,omitempty"`
}

func (b *jobBody) flat() bool {
	return b.Src != nil || b.Dst != nil || b.Conflict != nil || b.Include != nil || b.Exclude != nil || b.MinSize != nil ||
		b.MaxSize != nil || b.ModifiedWithinHours != nil || b.Mirror != nil || b.KeepCount != nil || b.KeepDays != nil || b.DeleteSource != nil
}

// toInput 合成 jobs.Input；base 是修改前的定义（新建时为零值）。
func (b *jobBody) toInput(base jobs.Spec) (jobs.Input, error) {
	in := b.Input
	if in.Spec == nil && b.flat() {
		sp := base
		set := func(dst *string, v *string) {
			if v != nil {
				*dst = *v
			}
		}
		set(&sp.Src, b.Src)
		set(&sp.Dst, b.Dst)
		if b.Conflict != nil {
			sp.Conflict = *b.Conflict
		}
		if b.Include != nil {
			sp.Include = *b.Include
		}
		if b.Exclude != nil {
			sp.Exclude = *b.Exclude
		}
		if b.MinSize != nil {
			sp.MinSize = *b.MinSize
		}
		if b.MaxSize != nil {
			sp.MaxSize = *b.MaxSize
		}
		if b.ModifiedWithinHours != nil {
			sp.ModifiedWithin = ""
			if *b.ModifiedWithinHours > 0 {
				sp.ModifiedWithin = strconv.FormatInt(*b.ModifiedWithinHours, 10) + "h"
			}
		}
		if b.Mirror != nil {
			sp.KeepExtra = !*b.Mirror
		}
		if b.KeepCount != nil {
			sp.Keep = *b.KeepCount
		}
		if b.KeepDays != nil {
			sp.KeepDays = *b.KeepDays
		}
		if b.DeleteSource != nil {
			sp.DeleteSource = *b.DeleteSource
		}
		in.Spec = &sp
	}
	if in.Schedule == nil {
		switch {
		case b.Cron != nil && strings.TrimSpace(*b.Cron) != "":
			c := strings.TrimSpace(*b.Cron)
			in.Schedule = &c
		case b.Interval != nil:
			if *b.Interval < 60 {
				return in, apierr.BadRequest("间隔不能小于 60 秒")
			}
			c := fmt.Sprintf("@every %ds", *b.Interval)
			in.Schedule = &c
		}
	}
	return in, nil
}

func (s *Server) jobsSvc(w http.ResponseWriter, r *http.Request) (*jobs.Service, bool) {
	if s.opt.Jobs == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "定时任务未启用"))
		return nil, false
	}
	return s.opt.Jobs, true
}

func (s *Server) jobID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := pathID(urlParam(r, "id"))
	if err != nil {
		s.fail(w, r, apierr.NotFound("定时任务"))
		return 0, false
	}
	return id, true
}

func (s *Server) hJobs(w http.ResponseWriter, r *http.Request) {
	js, okJ := s.jobsSvc(w, r)
	if !okJ {
		return
	}
	list, err := js.List(r.Context(), principal(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]jobView, 0, len(list))
	for _, j := range list {
		out = append(out, viewJob(j))
	}
	ok(w, items(out, ""))
}

func (s *Server) hJobGet(w http.ResponseWriter, r *http.Request) {
	js, okJ := s.jobsSvc(w, r)
	if !okJ {
		return
	}
	id, okID := s.jobID(w, r)
	if !okID {
		return
	}
	j, err := js.Get(r.Context(), principal(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, viewJob(j))
}

func (s *Server) hJobCreate(w http.ResponseWriter, r *http.Request) {
	js, okJ := s.jobsSvc(w, r)
	if !okJ {
		return
	}
	var b jobBody
	if err := decode(r, &b); err != nil {
		s.fail(w, r, err)
		return
	}
	in, err := b.toInput(jobs.Spec{})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	j, err := js.Create(r.Context(), principal(r), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, viewJob(j))
}

func (s *Server) hJobUpdate(w http.ResponseWriter, r *http.Request) {
	js, okJ := s.jobsSvc(w, r)
	if !okJ {
		return
	}
	id, okID := s.jobID(w, r)
	if !okID {
		return
	}
	var b jobBody
	if err := decode(r, &b); err != nil {
		s.fail(w, r, err)
		return
	}
	cur, err := js.Get(r.Context(), principal(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in, err := b.toInput(cur.Spec)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	j, err := js.Update(r.Context(), principal(r), id, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, viewJob(j))
}

func (s *Server) hJobDelete(w http.ResponseWriter, r *http.Request) {
	js, okJ := s.jobsSvc(w, r)
	if !okJ {
		return
	}
	id, okID := s.jobID(w, r)
	if !okID {
		return
	}
	if err := js.Delete(r.Context(), principal(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	noContent(w)
}

func (s *Server) hJobRun(w http.ResponseWriter, r *http.Request) {
	js, okJ := s.jobsSvc(w, r)
	if !okJ {
		return
	}
	id, okID := s.jobID(w, r)
	if !okID {
		return
	}
	run, err := js.Run(r.Context(), principal(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

// jobRunView 给界面加上 failed（= files_failed）与可为空的 finished。
type jobRunView struct {
	*store.JobRun
	Failed int64 `json:"failed"`
}

func (s *Server) hJobRuns(w http.ResponseWriter, r *http.Request) {
	js, okJ := s.jobsSvc(w, r)
	if !okJ {
		return
	}
	id, okID := s.jobID(w, r)
	if !okID {
		return
	}
	limit, err := qLimit(r, 50)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	cur, err := qInt(r, "cursor", 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, next, err := js.Runs(r.Context(), principal(r), id, limit, cur)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]jobRunView, 0, len(list))
	for _, x := range list {
		out = append(out, jobRunView{JobRun: x, Failed: x.FilesFailed})
	}
	nc := ""
	if next > 0 {
		nc = strconv.FormatInt(next, 10)
	}
	ok(w, items(out, nc))
}
