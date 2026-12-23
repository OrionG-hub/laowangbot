package webdav

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"time"

	"github.com/OrionG-hub/laowangbot/internal/app"
	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/command"
	"github.com/gotd/td/tg"
)

const albumRadius = 30

func help(prefix string) string {
	p := command.Escape(prefix)
	return "☁️ <b>WebDAV 文件归档</b>\n回复单条文本、图片、视频、文件或相册：<code>" + p + "dav</code>\n媒体附带文字时同目录保存 <code>原文件名.json</code>；纯文本存 <code>messages/时间_前8字_ID.json</code>。\n<code>" + p + "dav list</code> 全部记录（每页10条）\n<code>" + p + "dav list YYYY-MM-DD</code> 按上传日期查询\n<code>" + p + "dav list here</code> 仅看当前会话\n<code>" + p + "dav list 关键词</code> 按文件名/群名/路径搜索\n<code>" + p + "dav next</code> / <code>" + p + "dav prev</code> / <code>" + p + "dav page 3</code>\n<code>" + p + "dav info 记录ID</code> 查看完整路径与关联记录\n<code>" + p + "dav test</code> 只读检查连接\n<code>" + p + "dav config</code> 配置方式（仅收藏夹）\n支持 <code>verify chunked|off|on</code> 控制 CloudDrive 回读校验。\n支持最多 5 个上传排队；<code>" + p + "dav cancel</code> 取消当前，<code>cancel all</code> 清空队列。\n仅账号本人可用；日期为北京时间，群组/频道改名后，下次上传同步重命名目录。"
}

var configValue = regexp.MustCompile(`(?s)^\S+\s+config\s+\S+\s+(.+)$`)

// Register installs the owner-only .dav command; per-action timeouts live in service.
func Register(a *app.App) {
	s := newService(a.Root)
	a.OnClose(s.shutdown)
	a.Registry.Register(&command.Command{Name: "dav", Description: "WebDAV 文件归档", Usage: "[list|next|prev|page|info|test|config|cancel|help]", Help: help, Timeout: -1, Handle: func(ctx context.Context, inv *command.Invocation) error {
		r := &request{
			args:             inv.Args,
			chatID:           inv.Message.ChatID,
			prefix:           inv.Prefix,
			owner:            inv.Trigger == nil && (inv.Message.Out || inv.Message.SenderID() == inv.Client.SelfID()),
			saved:            inv.Message.Saved,
			edit:             inv.Edit,
			reply:            func(ctx context.Context) (*bot.Message, error) { return inv.Client.GetReply(ctx, inv.Message) },
			download:         inv.Client.DownloadTo,
			downloadProgress: inv.Client.DownloadToProgress,
			album: func(ctx context.Context, message *bot.Message) ([]*bot.Message, error) {
				grouped, ok := message.Raw.GetGroupedID()
				if !ok || grouped == 0 {
					return []*bot.Message{message}, nil
				}
				peer, err := inv.Client.InputPeer(message.Peer)
				if err != nil {
					return []*bot.Message{message}, nil
				}
				ids := make([]int, 0, 2*albumRadius+1)
				for id := message.ID - albumRadius; id <= message.ID+albumRadius; id++ {
					if id > 0 {
						ids = append(ids, id)
					}
				}
				found, err := inv.Client.GetMessages(ctx, peer, ids)
				if err != nil {
					return []*bot.Message{message}, nil
				}
				var members []*bot.Message
				for _, candidate := range found {
					if id, ok := candidate.GetGroupedID(); ok && id == grouped {
						if env, ok := bot.Envelope(candidate, inv.Client.SelfID(), false, inv.Client.Peers()); ok {
							members = append(members, env)
						}
					}
				}
				if len(members) == 0 {
					return []*bot.Message{message}, nil
				}
				sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })
				return members, nil
			},
		}
		if match := configValue.FindStringSubmatch(inv.Text); len(match) > 1 {
			r.value = match[1]
		}
		r.hide = func(ctx context.Context) error { return inv.EditText(ctx, "🔐 凭据配置命令已隐藏") }
		r.name = func(message *bot.Message) string {
			switch p := message.Peer.(type) {
			case *tg.PeerChannel:
				if c, ok := inv.Client.Peers().Channel(p.ChannelID); ok {
					return c.Title
				}
			case *tg.PeerChat:
				if c, ok := inv.Client.Peers().Chat(p.ChatID); ok {
					return c.Title
				}
			case *tg.PeerUser:
				if u, ok := inv.Client.Peers().User(p.UserID); ok {
					if u.Username != "" {
						return u.Username
					}
					return u.DisplayName()
				}
			}
			return ""
		}
		r.notice = func(ctx context.Context) {
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			cleanup, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_ = inv.Client.DeleteMessage(cleanup, inv.Message)
		}
		if err := s.handle(ctx, r); err != nil {
			text := err.Error()
			if errors.Is(err, context.Canceled) {
				text = "任务已取消；未完成的临时文件会尝试清理"
			} else if errors.Is(err, context.DeadlineExceeded) {
				text = "任务或网络请求超时；远端可能保留未完成文件"
			}
			// All transport and storage errors above are deliberately replaced with safe messages.
			// Never return raw errors into the dispatcher log or expose URL credentials.
			reply, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			return inv.EditText(reply, "❌ "+text)
		}
		return nil
	}})
}
