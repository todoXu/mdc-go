package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// 新演员入库时自动刮削头像（「设置 → 头像 → 新演员入库时自动刮削」）。
// 后台按「检查周期」读取 Emby 演员列表，和数据库里记录过的演员比较，没有记录的演员按配置处理一次并记录下来，
// 之后不再处理。第一次开启时 Emby 里的演员都没有记录，会全部按配置处理一遍。

const (
	newActorCheckTimeout = 20 * time.Minute
	newActorMaxAttempts  = 3
	newActorTick         = 30 * time.Second
)

// 数据库里每位演员的处理结果。
const (
	newActorUpdated    = "updated"     // 已上传 Gfriends 头像
	newActorHasImage   = "has_image"   // Emby 已有头像，按覆盖模式跳过
	newActorNoGfriends = "no_gfriends" // Gfriends 没有收录
	newActorSkipped    = "skipped"     // 「演员图片」关闭，不刮削
	newActorPending    = "pending"     // 下载或上传失败，下次检查重试
	newActorFailed     = "failed"      // 重试 newActorMaxAttempts 次仍失败
)

type newActorState struct {
	mu        sync.Mutex
	running   bool
	lastRun   time.Time // 上次开始检查的时间，用于判断是否到了检查周期
	lastCheck string
	lastError string
	lastNew   int
}

type newActorSettings struct {
	Enabled   bool
	Interval  int // 分钟
	Pics      bool
	Overwrite bool // 覆盖模式为「覆盖图片」或「覆盖全部」时替换 Emby 已有头像
}

func parseNewActorSettings(raw []byte) newActorSettings {
	var actress struct {
		Pics      bool    `json:"scrape_pics"`
		Overwrite float64 `json:"overwrite_mode"`
		Emby      struct {
			Auto     bool    `json:"auto_scrape_new_actors"`
			Interval float64 `json:"new_actor_check_interval"`
		} `json:"emby_config"`
	}
	if json.Unmarshal(raw, &actress) != nil {
		return newActorSettings{}
	}
	interval := int(actress.Emby.Interval)
	if interval < 1 {
		interval = 10
	}
	return newActorSettings{Enabled: actress.Emby.Auto, Interval: interval, Pics: actress.Pics, Overwrite: actress.Overwrite == 2 || actress.Overwrite == 3}
}

func (s *Server) newActorSettings() newActorSettings {
	s.mu.RLock()
	raw := append([]byte(nil), s.configs["actress"]...)
	s.mu.RUnlock()
	return parseNewActorSettings(raw)
}

// newActorConfigSaved 在保存头像设置后调用（持有 s.mu，不能读配置）：让后台立即检查一次。
func (s *Server) newActorConfigSaved() {
	s.newActors.mu.Lock()
	s.newActors.lastRun = time.Time{}
	s.newActors.mu.Unlock()
	select {
	case s.newActorWake <- struct{}{}:
	default:
	}
}

// StartNewActorWatcher 启动后台检查。开关关闭时只等待，不请求 Emby。
func (s *Server) StartNewActorWatcher(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(newActorTick)
		defer ticker.Stop()
		for {
			settings := s.newActorSettings()
			s.newActors.mu.Lock()
			due := s.newActors.lastRun.IsZero() || time.Since(s.newActors.lastRun) >= time.Duration(settings.Interval)*time.Minute
			s.newActors.mu.Unlock()
			if settings.Enabled && due {
				s.checkNewActors(ctx, settings)
			}
			select {
			case <-ctx.Done():
				return
			case <-s.newActorWake:
			case <-ticker.C:
			}
		}
	}()
}

type newActorRecord struct {
	status   string
	attempts int
}

func (s *Server) openNewActorDB() (*sql.DB, error) {
	db, err := s.openScrapeHistoryDB()
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS emby_new_actors (
			server TEXT NOT NULL,
			actor_id TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			error TEXT NOT NULL DEFAULT '',
			first_seen TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (server, actor_id)
		)`); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func (s *Server) finishNewActorCheck(found int, errMsg string) {
	s.newActors.mu.Lock()
	s.newActors.running = false
	s.newActors.lastCheck = time.Now().Format(time.RFC3339)
	s.newActors.lastNew = found
	s.newActors.lastError = errMsg
	s.newActors.mu.Unlock()
	if errMsg != "" {
		slog.Warn("[actors] 新演员检查失败", "error", errMsg)
	}
}

// checkNewActors 检查一次新演员并刮削头像。
func (s *Server) checkNewActors(parent context.Context, settings newActorSettings) {
	// 补头像正在运行时跳过，不记录检查时间，下一轮（30 秒后）再试。
	s.avatarFill.mu.Lock()
	filling := s.avatarFill.running
	s.avatarFill.mu.Unlock()
	if filling {
		slog.Debug("[actors] 补头像正在进行，新演员检查稍后再试")
		return
	}
	s.newActors.mu.Lock()
	s.newActors.running = true
	s.newActors.lastRun = time.Now()
	s.newActors.mu.Unlock()

	conn, err := s.embyConnection()
	if err != nil {
		s.finishNewActorCheck(0, err.Error())
		return
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(parent, newActorCheckTimeout)
	defer cancel()
	timedOut := func() bool {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			slog.Warn("[actors] 新演员检查超时", "limit", newActorCheckTimeout.String(), "elapsed", time.Since(started).Round(time.Second).String())
			return true
		}
		return false
	}
	actors, _, err := s.actorDir.load(ctx, conn, true)
	if err != nil {
		if timedOut() {
			err = errors.New("读取 Emby 演员超时")
		}
		s.finishNewActorCheck(0, "读取 Emby 演员失败："+err.Error())
		return
	}
	db, err := s.openNewActorDB()
	if err != nil {
		s.finishNewActorCheck(0, "打开数据库失败："+err.Error())
		return
	}
	defer db.Close()
	server := conn.base.String()

	known := map[string]newActorRecord{}
	rows, err := db.Query(`SELECT actor_id, status, attempts FROM emby_new_actors WHERE server = ?`, server)
	if err != nil {
		s.finishNewActorCheck(0, "读取数据库失败："+err.Error())
		return
	}
	for rows.Next() {
		var id string
		var record newActorRecord
		if err := rows.Scan(&id, &record.status, &record.attempts); err != nil {
			rows.Close()
			s.finishNewActorCheck(0, "读取数据库失败："+err.Error())
			return
		}
		known[id] = record
	}
	rows.Close()

	var todo []embyActor
	found := 0
	for _, actor := range actors {
		record, ok := known[actor.ID]
		if !ok {
			found++
			todo = append(todo, actor)
		} else if record.status == newActorPending {
			todo = append(todo, actor)
		}
	}
	if len(todo) == 0 {
		s.finishNewActorCheck(0, "")
		return
	}
	save := func(actor embyActor, status string, attempts int, message string) {
		now := time.Now().Format(time.RFC3339)
		_, err := db.Exec(`
			INSERT INTO emby_new_actors (server, actor_id, name, status, attempts, error, first_seen, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(server, actor_id) DO UPDATE SET name = excluded.name, status = excluded.status,
				attempts = excluded.attempts, error = excluded.error, updated_at = excluded.updated_at`,
			server, actor.ID, actor.Name, status, attempts, message, now, now)
		if err != nil {
			slog.Warn("[actors] 保存新演员处理结果失败", "name", actor.Name, "error", err)
		}
	}
	if !settings.Pics {
		for _, actor := range todo {
			save(actor, newActorSkipped, known[actor.ID].attempts, "")
		}
		slog.Info("[actors] 发现新演员，「演员图片」已关闭，不刮削头像", "count", len(todo))
		s.finishNewActorCheck(found, "")
		return
	}

	// 先记下 Emby 已有头像的演员（不需要 Gfriends），剩下的才需要刮削。
	var need []embyActor
	skipped := 0
	for _, actor := range todo {
		if actor.ImageTag != "" && !settings.Overwrite {
			save(actor, newActorHasImage, known[actor.ID].attempts, "")
			skipped++
			continue
		}
		need = append(need, actor)
	}
	if len(need) == 0 {
		slog.Info("[actors] 新演员检查完成", "new", found, "has_image", skipped)
		s.finishNewActorCheck(found, "")
		return
	}
	// Gfriends 不可用时不记录这些演员，下次检查再处理。
	if err := s.gallery.require(ctx, s, galleryGfriends); err != nil {
		timedOut()
		s.finishNewActorCheck(found, "Gfriends 不可用："+err.Error())
		return
	}
	mapping, _, _ := s.actorMappingState()
	gallery := s.gallery.snapshot()
	updated, noImage, failed := 0, 0, 0
	for _, actor := range need {
		if ctx.Err() != nil {
			// 剩下的演员不记录，下次检查再处理。
			break
		}
		attempts := known[actor.ID].attempts
		images := gallery.gfriendsImages(actorNames(actor.Name, mapping))
		if len(images) == 0 {
			noImage++
			save(actor, newActorNoGfriends, attempts, "")
			continue
		}
		data, err := s.gallery.image(ctx, s, galleryGfriends, images[len(images)-1].Path)
		if err == nil {
			_, err = s.uploadEmbyAvatar(ctx, conn, actor.ID, data)
		}
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			attempts++
			status := newActorPending
			if attempts >= newActorMaxAttempts {
				status, failed = newActorFailed, failed+1
			}
			slog.Warn("[actors] 新演员刮削头像失败", "name", actor.Name, "attempts", attempts, "error", err)
			save(actor, status, attempts, err.Error())
			continue
		}
		updated++
		slog.Info("[actors] 已为新演员刮削头像", "name", actor.Name)
		save(actor, newActorUpdated, attempts, "")
	}
	errMsg := ""
	if timedOut() {
		errMsg = "检查超时，未处理完的演员下次继续"
	}
	slog.Info("[actors] 新演员检查完成", "new", found, "has_image", skipped, "updated", updated, "no_gfriends", noImage, "failed", failed)
	s.finishNewActorCheck(found, errMsg)
}

type newActorFailure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
	Time  string `json:"time"`
}

// newActorStatus 提供 GET /api/actor-tools/new-actors：上次检查的情况和当前服务器的累计处理结果。
func (s *Server) newActorStatus(w http.ResponseWriter, r *http.Request) {
	s.newActors.mu.Lock()
	result := object{
		"running": s.newActors.running, "last_check": s.newActors.lastCheck,
		"last_error": s.newActors.lastError, "last_new": s.newActors.lastNew,
	}
	s.newActors.mu.Unlock()
	counts := map[string]int{newActorUpdated: 0, newActorHasImage: 0, newActorNoGfriends: 0, newActorSkipped: 0, newActorPending: 0, newActorFailed: 0}
	failures := []newActorFailure{}
	if conn, err := s.embyConnection(); err == nil {
		if db, err := s.openNewActorDB(); err == nil {
			defer db.Close()
			server := conn.base.String()
			if rows, err := db.Query(`SELECT status, COUNT(*) FROM emby_new_actors WHERE server = ? GROUP BY status`, server); err == nil {
				for rows.Next() {
					var status string
					var count int
					if rows.Scan(&status, &count) == nil {
						if _, ok := counts[status]; ok {
							counts[status] = count
						}
					}
				}
				rows.Close()
			}
			if rows, err := db.Query(`SELECT name, error, updated_at FROM emby_new_actors WHERE server = ? AND status IN (?, ?) ORDER BY updated_at DESC LIMIT 10`, server, newActorPending, newActorFailed); err == nil {
				for rows.Next() {
					var item newActorFailure
					if rows.Scan(&item.Name, &item.Error, &item.Time) == nil {
						failures = append(failures, item)
					}
				}
				rows.Close()
			}
		}
	}
	result["counts"], result["failures"] = counts, failures
	writeJSON(w, 200, result)
}
