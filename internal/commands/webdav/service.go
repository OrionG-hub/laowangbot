package webdav

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/OrionG-hub/laowangbot/internal/store"
	"github.com/gotd/td/tg"
)

const (
	headroom         int64 = 256 << 20
	maxQueuedUploads       = 5
	knownDirTTL            = 10 * time.Minute
)

type pageSession struct {
	ids     []int64
	page    int
	expires time.Time
	filter  string
	label   string
}

type uploadJob struct {
	ready    chan struct{}
	canceled bool
	cancel   context.CancelFunc
	done     chan struct{}
}

type service struct {
	root      string
	config    *store.Store[Config]
	records   *store.Store[Records]
	http      *http.Client
	now       func() time.Time
	space     func(string) (int64, error)
	mu        sync.Mutex
	active    *uploadJob
	queue     []*uploadJob
	closing   bool
	sessions  map[string]*pageSession
	knownDirs map[string]time.Time
}

type request struct {
	args             []string
	value            string
	chatID, prefix   string
	owner, saved     bool
	edit             func(context.Context, string) error
	hide             func(context.Context) error
	notice           func(context.Context)
	reply            func(context.Context) (*bot.Message, error)
	album            func(context.Context, *bot.Message) ([]*bot.Message, error)
	name             func(*bot.Message) string
	download         func(context.Context, *bot.MediaSource, *os.File) error
	downloadProgress func(context.Context, *bot.MediaSource, *os.File, *atomic.Int64) error
}

type uploadBatch struct {
	target   string
	folder   string
	chatName string
	db       Records
	listings map[string]*dirListing
	now      time.Time
}

type mediaItem struct {
	msg    *bot.Message
	source *bot.MediaSource
}

type artifactSpec struct {
	message        *bot.Message
	source         *bot.MediaSource
	payload        []byte
	date           string
	directory      string
	filename       string
	progressPrefix string
	linkedIDs      []int64
	silentProgress bool
}

type artifactResult struct {
	recordID int64
	filename string
	path     string
	bytes    int64
	sha256   string
	fresh    bool
	receipt  string
}

func newService(root string) *service {
	return &service{
		root:      root,
		config:    store.New(filepath.Join(root, "data", "webdav-config.json"), func() Config { return Config{MaxFileMiB: 1024} }),
		records:   store.New(filepath.Join(root, "data", "webdav-records.json"), func() Records { return Records{Chats: map[string]string{}, Uploads: []Record{}} }),
		http:      &http.Client{Timeout: 2 * time.Minute},
		now:       time.Now,
		space:     diskAvailable,
		sessions:  map[string]*pageSession{},
		knownDirs: map[string]time.Time{},
	}
}

func (s *service) ensureDirectory(ctx context.Context, d *davClient, target, directory string) error {
	key := target + "\x00" + directory
	now := s.now()
	s.mu.Lock()
	exp, ok := s.knownDirs[key]
	s.mu.Unlock()
	if ok && now.Before(exp) {
		return nil
	}
	if err := d.directory(ctx, directory); err != nil {
		return err
	}
	s.mu.Lock()
	if s.knownDirs == nil {
		s.knownDirs = map[string]time.Time{}
	}
	s.knownDirs[key] = now.Add(knownDirTTL)
	s.mu.Unlock()
	return nil
}

func (s *service) invalidateDirectory(target, directory string) {
	s.mu.Lock()
	delete(s.knownDirs, target+"\x00"+directory)
	s.mu.Unlock()
}

func (s *service) invalidateDirectoryPrefix(target, folder string) {
	prefix := target + "\x00" + folder
	s.mu.Lock()
	for key := range s.knownDirs {
		if key == prefix || strings.HasPrefix(key, prefix+"/") {
			delete(s.knownDirs, key)
		}
	}
	s.mu.Unlock()
}

func arg(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}

func (s *service) handle(ctx context.Context, r *request) error {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return errors.New("WebDAV 正在关闭")
	}
	s.mu.Unlock()
	if !r.owner {
		return errors.New("WebDAV 仅账号本人可用")
	}
	action := strings.ToLower(arg(r.args, 0))
	switch action {
	case "help":
		opCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return r.edit(opCtx, help(r.prefix))
	case "config":
		opCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return s.configure(opCtx, r)
	case "cancel":
		opCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		cancelAll := strings.EqualFold(arg(r.args, 1), "all")
		s.mu.Lock()
		active := s.active
		var queued []*uploadJob
		if cancelAll {
			queued = append([]*uploadJob(nil), s.queue...)
			s.queue = nil
			for _, job := range queued {
				job.canceled = true
				close(job.ready)
			}
		}
		remaining := len(s.queue)
		s.mu.Unlock()
		if active == nil && len(queued) == 0 {
			return r.edit(opCtx, "当前没有上传或排队任务。")
		}
		if active != nil && active.cancel != nil {
			active.cancel()
		}
		if cancelAll {
			return r.edit(opCtx, fmt.Sprintf("已请求取消当前任务并清空 %d 个排队任务；远端可能保留未完成文件。", len(queued)))
		}
		if remaining > 0 {
			return r.edit(opCtx, fmt.Sprintf("已请求取消当前任务，队列中仍有 %d 个任务等待执行（发送 .dav cancel all 可全部取消）。", remaining))
		}
		return r.edit(opCtx, "已请求取消当前上传；未完成的临时文件会尝试清理。")
	case "list", "next", "prev", "page":
		opCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return s.list(opCtx, r)
	case "info":
		opCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		id, err := strconv.ParseInt(arg(r.args, 1), 10, 64)
		if err != nil || id < 1 || len(r.args) != 2 {
			return errors.New("用法：.dav info 记录ID")
		}
		db, err := s.records.Read()
		if err != nil {
			return errors.New("无法读取 WebDAV 记录")
		}
		var targetRow *Record
		byID := make(map[int64]Record, len(db.Uploads))
		for i := range db.Uploads {
			row := db.Uploads[i]
			byID[row.ID] = row
			if row.ID == id {
				targetRow = &db.Uploads[i]
			}
		}
		if targetRow == nil {
			return errors.New("记录不存在")
		}
		linkedSet := map[int64]struct{}{}
		for _, lid := range targetRow.LinkedIDs {
			if lid != targetRow.ID {
				linkedSet[lid] = struct{}{}
			}
		}
		for _, other := range db.Uploads {
			if other.ID == targetRow.ID {
				continue
			}
			for _, lid := range other.LinkedIDs {
				if lid == targetRow.ID {
					linkedSet[other.ID] = struct{}{}
					break
				}
			}
			if other.Target == targetRow.Target && other.ChatID == targetRow.ChatID && other.MessageID == targetRow.MessageID {
				linkedSet[other.ID] = struct{}{}
			}
		}
		var linkedText string
		if len(linkedSet) > 0 {
			ids := make([]int64, 0, len(linkedSet))
			for lid := range linkedSet {
				ids = append(ids, lid)
			}
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			parts := make([]string, 0, len(ids))
			for _, lid := range ids {
				if other, ok := byID[lid]; ok {
					parts = append(parts, fmt.Sprintf("<code>#%d</code> %s", other.ID, command.Escape(truncate(other.Filename, 40))))
				}
			}
			if len(parts) > 0 {
				linkedText = "\n关联记录：" + strings.Join(parts, "、")
			}
		}
		kindLabel := "媒体"
		if targetRow.Kind == "text" {
			kindLabel = "消息 JSON"
		}
		return r.edit(opCtx, fmt.Sprintf("☁️ <b>记录 #%d</b>（%s）\n文件：%s\n时间：%s\n会话：%s · %s\n大小：%d 字节\n路径：%s\n本地文件 SHA256：%s%s", targetRow.ID, kindLabel, command.Escape(targetRow.Filename), command.Escape(targetRow.CreatedAt), command.Escape(targetRow.ChatName), command.Code(targetRow.ChatID), targetRow.Bytes, command.Code("/"+targetRow.RemotePath), command.Code(targetRow.SHA256), linkedText))
	case "test":
		c, err := s.loadConfig()
		if err != nil {
			return err
		}
		test, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		d := davClient{c, s.http}
		res, err := d.request(test, "PROPFIND", "", map[string]string{"Depth": "0"}, "", 0)
		if err != nil {
			return err
		}
		if res.status != 207 {
			return fmt.Errorf("WebDAV 连接检查失败：HTTP %d", res.status)
		}
		if c.UploadMode == "clouddrive" {
			if err := (cloudDriveClient{&d}).test(test); err != nil {
				return err
			}
			return r.edit(test, "✅ WebDAV 根目录可访问，服务端声明支持 HTTP 分片续写（只读检测；实际上传仍需写入、续写和移动权限）")
		}
		return r.edit(test, "✅ WebDAV 根目录可访问（只读检测；实际上传还需要创建、写入和移动权限）")
	case "":
		uploadCtx, release, err := s.acquireUploadSlot(ctx, r)
		if err != nil {
			return err
		}
		defer release()
		return s.upload(uploadCtx, r)
	default:
		opCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return r.edit(opCtx, help(r.prefix))
	}
}

func (s *service) acquireUploadSlot(ctx context.Context, r *request) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return nil, nil, errors.New("WebDAV 正在关闭")
	}
	if s.active == nil {
		uploadCtx, cancel := context.WithTimeout(ctx, time.Hour)
		job := &uploadJob{ready: make(chan struct{}), cancel: cancel, done: make(chan struct{})}
		close(job.ready)
		s.active = job
		s.mu.Unlock()
		return uploadCtx, func() { s.finishJob(job) }, nil
	}
	if len(s.queue) >= maxQueuedUploads {
		s.mu.Unlock()
		return nil, nil, fmt.Errorf("上传队列已满（最多 %d 个排队任务），请稍后再试或发送 .dav cancel all", maxQueuedUploads)
	}
	job := &uploadJob{ready: make(chan struct{}), done: make(chan struct{})}
	s.queue = append(s.queue, job)
	pos := len(s.queue)
	s.mu.Unlock()

	editCtx, editCancel := context.WithTimeout(ctx, 5*time.Second)
	_ = r.edit(editCtx, fmt.Sprintf("⏳ 排队中（第 %d 位）…\n发送 .dav cancel all 可取消全部排队任务。", pos))
	editCancel()

	select {
	case <-job.ready:
		s.mu.Lock()
		if job.canceled || s.closing || s.active != job {
			wasActive := s.active == job
			s.mu.Unlock()
			if wasActive {
				s.finishJob(job)
			}
			if s.closing {
				return nil, nil, errors.New("WebDAV 正在关闭")
			}
			return nil, nil, context.Canceled
		}
		uploadCtx, cancel := context.WithTimeout(ctx, time.Hour)
		job.cancel = cancel
		s.mu.Unlock()
		return uploadCtx, func() { s.finishJob(job) }, nil
	case <-ctx.Done():
		s.mu.Lock()
		if s.active == job {
			// Promoted concurrently with ctx cancellation; release slot cleanly.
			s.mu.Unlock()
			s.finishJob(job)
			return nil, nil, ctx.Err()
		}
		for i, queued := range s.queue {
			if queued == job {
				s.queue = append(s.queue[:i], s.queue[i+1:]...)
				break
			}
		}
		job.canceled = true
		s.mu.Unlock()
		return nil, nil, ctx.Err()
	}
}

func (s *service) finishJob(job *uploadJob) {
	if job.cancel != nil {
		job.cancel()
	}
	s.mu.Lock()
	if s.active == job {
		s.active = nil
		if !s.closing && len(s.queue) > 0 {
			next := s.queue[0]
			s.queue = s.queue[1:]
			s.active = next
			close(next.ready)
		}
	}
	close(job.done)
	s.mu.Unlock()
}

func (s *service) loadConfig() (Config, error) {
	c, err := s.config.Read()
	if err == nil {
		c, err = validateConfig(c)
	}
	if err != nil {
		return Config{}, errors.New("WebDAV 尚未配置或配置无效，请在收藏夹用 .dav config 配置")
	}
	return c, nil
}

func (s *service) configure(ctx context.Context, r *request) error {
	field := arg(r.args, 1)
	value := r.value
	if value == "" {
		value = strings.Join(r.args[min(2, len(r.args)):], " ")
	}
	if (field == "pass" || field == "cdtoken") && value != "" && r.hide != nil {
		if err := r.hide(ctx); err != nil {
			return errors.New("无法隐藏凭据配置命令，请先手动删除后重试")
		}
	}
	if !r.saved {
		return errors.New("为避免泄露配置，只能在收藏夹中配置 WebDAV")
	}
	s.mu.Lock()
	locked := true
	unlock := func() {
		if locked {
			locked = false
			s.mu.Unlock()
		}
	}
	defer unlock()
	if s.active != nil || len(s.queue) > 0 {
		return errors.New("上传或排队过程中不能修改配置，请等待完成")
	}
	c, err := s.config.Read()
	if err != nil {
		return errors.New("无法读取 WebDAV 配置")
	}
	if field == "" {
		password := "未设置"
		if c.Password != "" {
			password = "已设置（隐藏）"
		}
		mode := c.UploadMode
		if mode == "" {
			mode = "webdav"
		}
		verify := c.CloudDriveVerify
		if verify == "" {
			verify = "chunked"
		}
		limit := fmt.Sprintf("%d MiB", c.MaxFileMiB)
		if c.MaxFileMiB == 0 {
			limit = "不限（保留本机磁盘保护）"
		}
		summary := "🔐 <b>WebDAV 配置</b>\n地址：" + command.Escape(c.URL) + "\n用户名：" + command.Escape(c.Username) + "\n密码：" + password + "\n上传模式：" + command.Escape(mode) + "\nCloudDrive 校验：" + command.Escape(verify) + "\n单文件上限：" + limit + "\n\n" + command.Code(r.prefix+"dav config url https://example.com/dav") + "\n" + command.Code(r.prefix+"dav config user 用户名") + "\n" + command.Code(r.prefix+"dav config pass 密码") + "\n" + command.Code(r.prefix+"dav config limit 0") + "\n" + command.Code(r.prefix+"dav config verify chunked") + "（可选 chunked / off / on）\n\n" + command.Code(r.prefix+"dav config mode webdav") + "\n普通 WebDAV（默认）：整文件上传，受服务端及 CDN 大小限制。\n" + command.Code(r.prefix+"dav config mode clouddrive") + "\nCloudDrive：≤80 MB 走单次 PUT，>80 MB 按 80 MB HTTP 分片续写；无需 Token。\n两种模式均使用 WebDAV 账号密码；CDN 需放行 WebDAV 请求并关闭该路径的人机验证。\n" + command.Code(r.prefix+"dav test") + " 只读检查连接。\n保存立即生效；凭据经 Telegram 云聊天传输，隐藏命令不能保证清除其他客户端缓存。"
		unlock()
		return r.edit(ctx, summary)
	}
	if value == "" {
		return errors.New("配置值不能为空")
	}
	switch field {
	case "url":
		candidate := c
		candidate.URL = strings.TrimSpace(value)
		candidate.Username = "validate"
		candidate.Password = "validate"
		candidate, err = validateConfig(candidate)
		if err != nil {
			return err
		}
		c.URL = candidate.URL
	case "user":
		if strings.ContainsAny(value, ":\r\n") {
			return errors.New("用户名不能包含冒号或换行")
		}
		c.Username = value
	case "pass":
		c.Password = value
	case "mode", "cdtoken", "cdroot", "verify":
		candidate := c
		switch field {
		case "mode":
			candidate.UploadMode = strings.TrimSpace(value)
		case "cdtoken":
			candidate.CloudDriveToken = value
		case "cdroot":
			candidate.CloudDriveRoot = strings.TrimSpace(value)
		case "verify":
			candidate.CloudDriveVerify = strings.ToLower(strings.TrimSpace(value))
		}
		// Validate incremental settings before URL and DAV credentials are configured.
		check := candidate
		if check.URL == "" {
			check.URL = "https://config.invalid/dav"
		}
		check.Username, check.Password = "validate", "validate"
		checked, e := validateConfig(check)
		if e != nil {
			return e
		}
		c.UploadMode, c.CloudDriveToken, c.CloudDriveRoot, c.CloudDriveVerify = candidate.UploadMode, candidate.CloudDriveToken, checked.CloudDriveRoot, candidate.CloudDriveVerify
	case "limit":
		n, e := strconv.ParseInt(value, 10, 64)
		if e != nil || n < 0 || n > 4096 {
			return errors.New("上限需为 0–4096 MiB，0 表示不限")
		}
		c.MaxFileMiB = n
	default:
		return errors.New("支持 url / user / pass / limit / mode / verify / cdtoken / cdroot")
	}
	if err := s.config.Update(func(saved *Config) error { *saved = c; return nil }); err != nil {
		return errors.New("WebDAV 配置保存失败")
	}
	if field == "pass" {
		field = "密码（不回显）"
	}
	if field == "cdtoken" {
		field = "CloudDrive Token（不回显）"
	}
	unlock()
	return r.edit(ctx, "✅ 已保存 "+field+"，无需重启。")
}

func (s *service) list(ctx context.Context, r *request) error {
	db, err := s.records.Read()
	if err != nil {
		return errors.New("无法读取 WebDAV 记录")
	}
	s.mu.Lock()
	now := s.now()
	for key, session := range s.sessions {
		if !now.Before(session.expires) {
			delete(s.sessions, key)
		}
	}
	action := strings.ToLower(arg(r.args, 0))
	session := s.sessions[r.chatID]
	if action == "list" {
		filter := strings.TrimSpace(strings.Join(r.args[1:], " "))
		label := "全部"
		mode := "all"
		switch {
		case filter == "":
		case validDate(filter):
			mode = "date"
			label = filter
		case strings.EqualFold(filter, "here"):
			mode = "here"
			label = "当前会话"
		default:
			mode = "keyword"
			label = "搜索: " + filter
		}
		needle := strings.ToLower(filter)
		session = &pageSession{page: 1, expires: now.Add(5 * time.Minute), filter: filter, label: label}
		for _, row := range db.Uploads {
			match := false
			switch mode {
			case "all":
				match = true
			case "date":
				match = row.Date == filter
			case "here":
				match = row.ChatID == r.chatID
			case "keyword":
				match = strings.Contains(strings.ToLower(row.Filename), needle) ||
					strings.Contains(strings.ToLower(row.ChatName), needle) ||
					strings.Contains(strings.ToLower(row.RemotePath), needle)
			}
			if match {
				session.ids = append(session.ids, row.ID)
			}
		}
		sort.Slice(session.ids, func(i, j int) bool { return session.ids[i] > session.ids[j] })
		s.sessions[r.chatID] = session
	} else {
		if session == nil {
			s.mu.Unlock()
			return errors.New("当前聊天的列表已过期或尚未创建，请重新发送 .dav list")
		}
		page := session.page
		if action == "next" {
			page++
		} else if action == "prev" {
			page--
		} else {
			page, _ = strconv.Atoi(arg(r.args, 1))
		}
		pages := max(1, (len(session.ids)+9)/10)
		if page < 1 || page > pages {
			s.mu.Unlock()
			return fmt.Errorf("页码需在 1–%d 之间", pages)
		}
		session.page = page
	}
	copySession := *session
	copySession.ids = append([]int64(nil), session.ids...)
	s.mu.Unlock()
	start := (copySession.page - 1) * 10
	pageIDs := copySession.ids[start:min(start+10, len(copySession.ids))]
	want := make(map[int64]struct{}, len(pageIDs))
	for _, id := range pageIDs {
		want[id] = struct{}{}
	}
	records := make(map[int64]Record, len(pageIDs))
	for _, row := range db.Uploads {
		if _, ok := want[row.ID]; ok {
			records[row.ID] = row
			if len(records) == len(want) {
				break
			}
		}
	}
	var rows []string
	for _, id := range pageIDs {
		row, ok := records[id]
		if ok {
			icon := "📎"
			if row.Kind == "text" {
				icon = "📝"
			}
			rows = append(rows, fmt.Sprintf("%s <code>#%d</code> %s\n%s · %.2f MiB · %s", icon, row.ID, command.Escape(truncate(row.Filename, 70)), row.Date, float64(row.Bytes)/(1<<20), command.Escape(truncate(row.ChatName, 30))))
		}
	}
	if len(rows) == 0 {
		rows = []string{"暂无记录"}
	}
	label := copySession.label
	if label == "" {
		label = "全部"
	}
	return r.edit(ctx, fmt.Sprintf("☁️ <b>上传记录 · %s</b>\n共 %d 条 · 第 %d/%d 页 · 每页10条\n\n%s\n\n%s / %s / %s\n详情：%s\n剩余 %d 秒，翻页不续期。", command.Escape(label), len(copySession.ids), copySession.page, max(1, (len(copySession.ids)+9)/10), strings.Join(rows, "\n\n"), command.Code(r.prefix+"dav next"), command.Code(r.prefix+"dav prev"), command.Code(r.prefix+"dav page 页码"), command.Code(r.prefix+"dav info ID"), max(0, int(copySession.expires.Sub(now).Seconds()))))
}

func truncate(value string, n int) string { r := []rune(value); return string(r[:min(n, len(r))]) }

var mimeExtensions = map[string]string{
	"image/jpeg":               ".jpg",
	"image/png":                ".png",
	"image/webp":               ".webp",
	"image/gif":                ".gif",
	"video/mp4":                ".mp4",
	"video/webm":               ".webm",
	"video/quicktime":          ".mov",
	"video/x-matroska":         ".mkv",
	"audio/ogg":                ".ogg",
	"audio/opus":               ".opus",
	"audio/mpeg":               ".mp3",
	"audio/mp4":                ".m4a",
	"audio/x-m4a":              ".m4a",
	"audio/flac":               ".flac",
	"application/pdf":          ".pdf",
	"application/x-tgsticker":  ".tgs",
	"application/x-tg-sticker": ".tgs",
	"application/zip":          ".zip",
	"text/plain":               ".txt",
}

func fallbackFilename(message *bot.Message, source *bot.MediaSource) string {
	if source.FileName != "" {
		return safeName(source.FileName, 110)
	}
	ext := mimeExtensions[strings.ToLower(strings.TrimSpace(source.MimeType))]
	if ext == "" && source.MimeType != "" {
		if exts, err := mime.ExtensionsByType(source.MimeType); err == nil && len(exts) > 0 {
			ext = exts[0]
		}
	}
	if ext == "" {
		ext = ".bin"
	}
	fileKind := "media"
	if source.Photo {
		fileKind = "photo"
		ext = ".jpg"
	} else {
		for _, attr := range source.Attributes {
			switch a := attr.(type) {
			case *tg.DocumentAttributeAudio:
				if a.Voice {
					fileKind = "voice"
				} else {
					fileKind = "audio"
				}
			case *tg.DocumentAttributeVideo:
				if a.RoundMessage {
					fileKind = "videonote"
				} else {
					fileKind = "video"
				}
			case *tg.DocumentAttributeSticker:
				fileKind = "sticker"
			case *tg.DocumentAttributeAnimated:
				fileKind = "gif"
			}
		}
	}
	return safeName(fmt.Sprintf("%s_%d%s", fileKind, message.ID, ext), 110)
}

func (s *service) upload(ctx context.Context, r *request) error {
	c, err := s.loadConfig()
	if err != nil {
		return err
	}
	message, err := r.reply(ctx)
	if err != nil {
		return errors.New("无法读取回复的消息")
	}
	if message == nil || message.Raw == nil {
		return errors.New("请回复一条文本、图片、视频、语音或文件消息后发送 .dav")
	}

	members := []*bot.Message{message}
	var groupedID int64
	if gid, ok := message.Raw.GetGroupedID(); ok && gid != 0 {
		groupedID = gid
		if r.album != nil {
			if fetched, err := r.album(ctx, message); err == nil && len(fetched) > 0 {
				members = fetched
			}
		}
	}

	var mediaItems []mediaItem
	for _, m := range members {
		if src, ok := bot.SourceOf(m.Raw); ok {
			mediaItems = append(mediaItems, mediaItem{msg: m, source: src})
		}
	}
	if len(mediaItems) == 0 && !textMessageSupported(message) {
		return errors.New("请回复一条文本、图片、视频、语音或文件消息；不处理其他媒体")
	}

	target := fmt.Sprintf("%x", sha256.Sum256([]byte(c.URL+"\x00"+c.Username)))
	chatName := r.name(message)
	d := davClient{c, s.http}
	_, channel := message.Peer.(*tg.PeerChannel)
	_, group := message.Peer.(*tg.PeerChat)
	folder, db, err := s.chatFolder(ctx, &d, message.ChatID, chatName, target, channel || group)
	if err != nil {
		return err
	}
	if chatName == "" {
		chatName = "会话"
	}
	batch := &uploadBatch{
		target:   target,
		folder:   folder,
		chatName: chatName,
		db:       db,
		listings: map[string]*dirListing{},
		now:      s.now(),
	}

	if len(mediaItems) == 0 {
		date := dateKey(batch.now)
		directory := folder + "/" + strings.ReplaceAll(date, "-", "/") + "/messages"
		payload, err := messageJSON(message, message.Text, nil, 0, nil)
		if err != nil {
			return errors.New("无法生成消息 JSON")
		}
		res, err := s.uploadArtifact(ctx, r, c, &d, batch, artifactSpec{
			message:   message,
			payload:   payload,
			date:      date,
			directory: directory,
			filename:  textArchiveFilename(message),
		})
		if err != nil {
			return err
		}
		if err := r.edit(ctx, res.receipt); err != nil {
			return err
		}
		if res.fresh && r.notice != nil {
			r.notice(ctx)
		}
		return nil
	}

	// Shared directory across all items in this message/album: reuse existing
	// media record's date and directory so cross-midnight retries stay paired.
	date := dateKey(batch.now)
	directory := folder + "/" + strings.ReplaceAll(date, "-", "/")
	foundDir := false
	for _, item := range mediaItems {
		for i := len(batch.db.Uploads) - 1; i >= 0; i-- {
			row := batch.db.Uploads[i]
			if row.Target == target && row.ChatID == item.msg.ChatID && row.MessageID == item.msg.ID && row.Kind == "" {
				if dir := path.Dir(row.RemotePath); dir != "" && dir != "." {
					date = row.Date
					directory = dir
					foundDir = true
					break
				}
			}
		}
		if foundDir {
			break
		}
	}

	var (
		archived   []archivedMedia
		mediaTypes []string
		mediaIDs   []int64
		results    []artifactResult
		freshCount int
		existCount int
		totalBytes int64
	)
	for idx, item := range mediaItems {
		prefix := ""
		if len(mediaItems) > 1 {
			prefix = fmt.Sprintf("[%d/%d] ", idx+1, len(mediaItems))
		}
		res, err := s.uploadArtifact(ctx, r, c, &d, batch, artifactSpec{
			message:        item.msg,
			source:         item.source,
			date:           date,
			directory:      directory,
			filename:       fallbackFilename(item.msg, item.source),
			progressPrefix: prefix,
		})
		if err != nil {
			return err
		}
		results = append(results, res)
		mediaIDs = append(mediaIDs, res.recordID)
		mediaTypes = append(mediaTypes, mediaTypeOf(item.source))
		totalBytes += res.bytes
		if res.fresh {
			freshCount++
		} else {
			existCount++
		}
		archived = append(archived, archivedMedia{
			File:      path.Base(res.path),
			Size:      res.bytes,
			SHA256:    res.sha256,
			MessageID: item.msg.ID,
			RecordID:  res.recordID,
		})
	}

	// Combine distinct non-empty captions from the message / album.
	var (
		anchorMsg *bot.Message
		captions  []string
		seenText  = map[string]bool{}
	)
	for _, m := range members {
		if m.Text != "" {
			if anchorMsg == nil {
				anchorMsg = m
			}
			if !seenText[m.Text] {
				seenText[m.Text] = true
				captions = append(captions, m.Text)
			}
		}
	}

	uploaded := freshCount > 0
	if anchorMsg != nil {
		combinedText := strings.Join(captions, "\n\n")
		payload, err := messageJSON(anchorMsg, combinedText, mediaTypes, groupedID, archived)
		if err != nil {
			return errors.New("无法生成消息 JSON")
		}
		sidecarName := archived[0].File + ".json"
		jsonRes, err := s.uploadArtifact(ctx, r, c, &d, batch, artifactSpec{
			message:        anchorMsg,
			payload:        payload,
			date:           date,
			directory:      directory,
			filename:       sidecarName,
			linkedIDs:      mediaIDs,
			silentProgress: true,
		})
		if err != nil {
			return fmt.Errorf("媒体已有成功记录，消息 JSON 归档失败：%w；回复同一消息重试 .dav 可补传 JSON", err)
		}
		uploaded = uploaded || jsonRes.fresh
	}

	var output string
	if len(results) == 1 {
		output = results[0].receipt
	} else {
		var lines []string
		lines = append(lines, fmt.Sprintf("✅ 相册归档完成（新上传 %d / 已有 %d · 共 %.2f MiB）", freshCount, existCount, float64(totalBytes)/(1<<20)))
		for _, res := range results {
			mark := "新"
			if !res.fresh {
				mark = "已有"
			}
			lines = append(lines, fmt.Sprintf("• [%s] <code>#%d</code> %s", mark, res.recordID, command.Code("/"+res.path)))
		}
		output = strings.Join(lines, "\n")
	}
	if err := r.edit(ctx, output); err != nil {
		return err
	}
	if uploaded && r.notice != nil {
		r.notice(ctx)
	}
	return nil
}

// Each artifact is committed independently so a failed caption or album item
// can be retried without downloading or uploading already archived media again.
func (s *service) uploadArtifact(ctx context.Context, r *request, c Config, d *davClient, batch *uploadBatch, spec artifactSpec) (artifactResult, error) {
	kind := ""
	source := spec.source
	if spec.payload != nil {
		kind = "text"
		source = &bot.MediaSource{FileName: spec.filename, Size: int64(len(spec.payload))}
	}
	limit := int64(0)
	if c.MaxFileMiB > 0 {
		limit = c.MaxFileMiB << 20
	}
	for i := len(batch.db.Uploads) - 1; i >= 0; i-- {
		row := batch.db.Uploads[i]
		if row.Target == batch.target && row.ChatID == spec.message.ChatID && row.MessageID == spec.message.ID && row.Kind == kind {
			if len(spec.linkedIDs) > 0 {
				s.linkRecords(row.ID, spec.linkedIDs)
			}
			return artifactResult{
				recordID: row.ID,
				filename: row.Filename,
				path:     row.RemotePath,
				bytes:    row.Bytes,
				sha256:   row.SHA256,
				fresh:    false,
				receipt:  fmt.Sprintf("ℹ️ 此消息已有上传记录 #%d（未重新上传）。\n%s", row.ID, command.Code(row.RemotePath)),
			}, nil
		}
	}
	if source.Size < 0 || (limit > 0 && source.Size > limit) {
		return artifactResult{}, errors.New("文件超过配置上限")
	}
	basename := safeName(spec.filename, 120)

	reporter := newProgressReporter(r.edit, s.now)
	var (
		local  string
		size   int64
		digest []byte
	)
	inMemory := kind == "text"
	if inMemory {
		size = int64(len(spec.payload))
		if size == 0 || (limit > 0 && size > limit) {
			return artifactResult{}, errors.New("消息 JSON 大小校验失败")
		}
		sum := sha256.Sum256(spec.payload)
		digest = sum[:]
	} else {
		tempRoot := filepath.Join(s.root, "temp")
		if err := os.MkdirAll(tempRoot, 0700); err != nil {
			return artifactResult{}, errors.New("无法创建部署目录下的临时目录")
		}
		if err := s.checkSpace(tempRoot, max(source.Size, 64<<20)); err != nil {
			return artifactResult{}, err
		}
		temp, err := os.MkdirTemp(tempRoot, "webdav-")
		if err != nil {
			return artifactResult{}, errors.New("无法创建本地临时目录")
		}
		defer os.RemoveAll(temp)
		local = filepath.Join(temp, "media")
		file, err := os.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return artifactResult{}, errors.New("无法创建临时媒体文件")
		}
		defer file.Close()
		reporter.report(ctx, formatTransfer(spec.progressPrefix, "⬇️", "下载中", basename, 0, source.Size, 0, ""), true)
		if err := s.download(ctx, r, source, file, temp, limit, spec.progressPrefix, basename, reporter); err != nil {
			return artifactResult{}, err
		}
		stat, err := file.Stat()
		if err != nil {
			return artifactResult{}, errors.New("无法读取下载文件大小")
		}
		size = stat.Size()
		if size == 0 || (limit > 0 && size > limit) || (!source.Photo && source.Size > 0 && size != source.Size) {
			return artifactResult{}, errors.New("Telegram 下载文件大小校验失败")
		}
		if err := s.checkSpace(temp, 0); err != nil {
			return artifactResult{}, err
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return artifactResult{}, errors.New("无法读取下载文件")
		}
		if size > 1<<20 {
			reporter.report(ctx, formatTransfer(spec.progressPrefix, "⬇️", "下载完成", basename, size, size, 0, " · 校验中"), true)
		}
		hash := sha256.New()
		buffer := make([]byte, 256<<10)
		for {
			if ctx.Err() != nil {
				return artifactResult{}, ctx.Err()
			}
			n, e := file.Read(buffer)
			if n > 0 {
				_, _ = hash.Write(buffer[:n])
			}
			if e == io.EOF {
				break
			}
			if e != nil {
				return artifactResult{}, errors.New("下载文件校验失败")
			}
		}
		if err := file.Close(); err != nil {
			return artifactResult{}, errors.New("关闭临时文件失败")
		}
		digest = hash.Sum(nil)
	}

	if !spec.silentProgress {
		if kind == "text" {
			if err := r.edit(ctx, spec.progressPrefix+"⬆️ 正在创建目录并上传 WebDAV…"); err != nil {
				return artifactResult{}, err
			}
		} else {
			reporter.resetRate(0)
			reporter.report(ctx, formatTransfer(spec.progressPrefix, "⬆️", "上传中", basename, 0, size, 0, ""), true)
		}
	}
	if err := s.ensureDirectory(ctx, d, batch.target, spec.directory); err != nil {
		return artifactResult{}, err
	}
	listing := batch.listings[spec.directory]
	destination, listing, err := d.destination(ctx, spec.directory, basename, size, digest, batch.target, batch.db.Uploads, listing)
	if listing != nil {
		batch.listings[spec.directory] = listing
	}
	var duplicate *duplicateFileError
	recovered := kind == "text" && errors.As(err, &duplicate)
	if recovered {
		// destination verified the remote JSON size and SHA256. A previous
		// MOVE may have succeeded before confirmation failed.
		destination = duplicate.path
	} else if err != nil {
		return artifactResult{}, err
	}

	verifiedSHA := false
	if recovered {
		err = d.verify(ctx, destination, size)
	} else if inMemory {
		err = d.uploadBytes(ctx, spec.payload, destination)
	} else if c.UploadMode == "clouddrive" {
		verifiedSHA, err = (cloudDriveClient{d}).upload(ctx, local, destination, size, digest, c.CloudDriveVerify, func(done, total int64, rate float64) {
			if spec.silentProgress {
				return
			}
			parts := (total + cloudDriveChunkSize - 1) / cloudDriveChunkSize
			part := min(parts, max(1, (done+cloudDriveChunkSize-1)/cloudDriveChunkSize))
			if parts <= 1 {
				reporter.report(ctx, formatTransfer(spec.progressPrefix, "⬆️", "上传中", basename, done, total, rate, ""), false)
			} else if done >= total {
				reporter.report(ctx, formatTransfer(spec.progressPrefix, "⬆️", "上传完成", basename, total, total, 0, fmt.Sprintf(" · 核验中（%d/%d）", parts, parts)), true)
			} else {
				reporter.report(ctx, formatTransfer(spec.progressPrefix, "⬆️", "上传中", basename, done, total, rate, fmt.Sprintf(" · 分片 %d/%d", part, parts)), false)
			}
		})
	} else {
		err = d.upload(ctx, local, destination, size, func(done, total int64, rate float64) {
			if spec.silentProgress {
				return
			}
			reporter.report(ctx, formatTransfer(spec.progressPrefix, "⬆️", "上传中", basename, done, total, rate, ""), false)
		})
	}
	if err != nil {
		s.invalidateDirectory(batch.target, spec.directory)
		delete(batch.listings, spec.directory)
		return artifactResult{}, err
	}
	if ctx.Err() != nil {
		return artifactResult{}, ctx.Err()
	}

	if l := batch.listings[spec.directory]; l != nil {
		base := path.Base(destination)
		l.occupied[base] = true
		l.sizes[base] = size
	}

	hexSHA := fmt.Sprintf("%x", digest)
	row := Record{
		Date:       spec.date,
		ChatID:     spec.message.ChatID,
		ChatName:   batch.chatName,
		MessageID:  spec.message.ID,
		Filename:   path.Base(destination),
		RemotePath: destination,
		Bytes:      size,
		SHA256:     hexSHA,
		CreatedAt:  s.now().UTC().Format(time.RFC3339Nano),
		Target:     batch.target,
		Kind:       kind,
		LinkedIDs:  append([]int64(nil), spec.linkedIDs...),
	}
	if err := s.records.Update(func(db *Records) error {
		for _, prev := range db.Uploads {
			row.ID = max(row.ID, prev.ID)
		}
		row.ID++
		db.Uploads = append(db.Uploads, row)
		if len(spec.linkedIDs) > 0 {
			addLinks(db, row.ID, spec.linkedIDs)
		}
		return nil
	}); err != nil {
		if kind == "text" {
			return artifactResult{}, errors.New("消息 JSON 已上传并核验，但本地记录保存失败；请检查磁盘后重试 .dav 恢复记录")
		}
		return artifactResult{}, errors.New("远端已上传并核验，但本地记录保存失败，请检查磁盘；请勿直接重复上传")
	}
	batch.db.Uploads = append(batch.db.Uploads, row)

	verified := "远端文件大小"
	if verifiedSHA {
		verified = "远端文件大小及 SHA256"
	}
	return artifactResult{
		recordID: row.ID,
		filename: row.Filename,
		path:     destination,
		bytes:    size,
		sha256:   hexSHA,
		fresh:    true,
		receipt:  fmt.Sprintf("✅ 已上传并核验%s\n记录 <code>#%d</code> · %.2f MiB\n%s", verified, row.ID, float64(size)/(1<<20), command.Code("/"+destination)),
	}, nil
}

func appendUniqueID(ids []int64, id int64) []int64 {
	for _, existing := range ids {
		if existing == id {
			return ids
		}
	}
	return append(ids, id)
}

func addLinks(db *Records, id int64, linked []int64) {
	want := make(map[int64]struct{}, len(linked))
	for _, lid := range linked {
		if lid > 0 && lid != id {
			want[lid] = struct{}{}
		}
	}
	for i := range db.Uploads {
		row := &db.Uploads[i]
		if _, ok := want[row.ID]; ok {
			row.LinkedIDs = appendUniqueID(row.LinkedIDs, id)
		} else if row.ID == id {
			for lid := range want {
				row.LinkedIDs = appendUniqueID(row.LinkedIDs, lid)
			}
		}
	}
}

func (s *service) linkRecords(id int64, linked []int64) {
	_ = s.records.Update(func(db *Records) error {
		addLinks(db, id, linked)
		return nil
	})
}

func (s *service) checkSpace(path string, remaining int64) error {
	available, err := s.space(path)
	if err != nil {
		return err
	}
	if available < headroom+max(0, remaining) {
		return errors.New("磁盘空间不足，已停止下载（预留256 MiB）")
	}
	return nil
}

func (s *service) download(ctx context.Context, r *request, source *bot.MediaSource, file *os.File, temp string, limit int64, progressPrefix, filename string, reporter *progressReporter) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var written atomic.Int64
	done := make(chan error, 1)
	go func() {
		if r.downloadProgress != nil {
			done <- r.downloadProgress(ctx, source, file, &written)
		} else {
			done <- r.download(ctx, source, file)
		}
	}()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	check := func() (int64, error) {
		stat, err := file.Stat()
		if err != nil {
			return 0, errors.New("无法检查下载大小")
		}
		statSize := stat.Size()
		actual := written.Load()
		if r.downloadProgress == nil {
			actual = statSize
		}
		checked := max(statSize, actual)
		if limit > 0 && checked > limit {
			return actual, errors.New("文件超过配置上限")
		}
		if err := s.checkSpace(temp, max(0, source.Size-actual)); err != nil {
			return actual, err
		}
		return actual, nil
	}
	for {
		select {
		case err := <-done:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return errors.New("Telegram 下载失败")
			}
			_, err = check()
			return err
		case <-ctx.Done():
			cancel()
			<-done
			return ctx.Err()
		case <-ticker.C:
			bytesDone, err := check()
			if err != nil {
				cancel()
				<-done
				return err
			}
			if reporter != nil {
				rate := reporter.rate(s.now(), bytesDone)
				reporter.report(ctx, formatTransfer(progressPrefix, "⬇️", "下载中", filename, bytesDone, source.Size, rate, ""), false)
			}
		}
	}
}

// shutdown stops the active upload, aborts all queued jobs, and waits until the
// active uploader's downloader, file and HTTP streams have closed.
func (s *service) shutdown() {
	s.mu.Lock()
	if s.closing {
		active := s.active
		s.mu.Unlock()
		if active != nil {
			<-active.done
		}
		return
	}
	s.closing = true
	active := s.active
	queued := append([]*uploadJob(nil), s.queue...)
	s.queue = nil
	for _, job := range queued {
		job.canceled = true
		close(job.ready)
	}
	s.mu.Unlock()
	if active != nil {
		if active.cancel != nil {
			active.cancel()
		}
		<-active.done
	}
}
